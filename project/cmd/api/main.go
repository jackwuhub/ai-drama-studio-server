package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"ai-drama-studio-server/internal/activation"
	"ai-drama-studio-server/internal/adminview"
	"ai-drama-studio-server/internal/aicost"
	"ai-drama-studio-server/internal/aicosttest"
	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/config"
	"ai-drama-studio-server/internal/creatorinsights"
	"ai-drama-studio-server/internal/creatorstats"
	"ai-drama-studio-server/internal/database"
	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/hostmetrics"
	"ai-drama-studio-server/internal/httpapi"
	"ai-drama-studio-server/internal/jobs"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/modeltemplate"
	"ai-drama-studio-server/internal/operatortest"
	"ai-drama-studio-server/internal/opsruntime"
	"ai-drama-studio-server/internal/opsstats"
	"ai-drama-studio-server/internal/skills"
	"ai-drama-studio-server/internal/tempassets"
	"ai-drama-studio-server/internal/textstream"
	"ai-drama-studio-server/internal/upstream"
	"ai-drama-studio-server/internal/wallet"
	"ai-drama-studio-server/internal/workermetrics"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		logger.Error("configuration invalid", "error", err)
		os.Exit(1)
	}

	startupCtx, startupCancel := context.WithTimeout(context.Background(), cfg.DatabaseTimeout)
	pool, err := database.Open(startupCtx, cfg)
	startupCancel()
	if err != nil {
		logger.Error("database startup failed", "error", err)
		os.Exit(1)
	}
	defer pool.Close()
	authentication, err := auth.New(pool, os.Getenv("APP_AUTH_SECRET"))
	if err != nil {
		logger.Error("authentication startup failed", "error", err)
		os.Exit(1)
	}
	activationService, err := activation.NewWithSecret(pool, os.Getenv("APP_ACTIVATION_CODE_SECRET"))
	if err != nil {
		logger.Error("activation/key secret configuration invalid; APP_ACTIVATION_CODE_SECRET must be standard Base64 encoding of 32 random bytes")
		os.Exit(1)
	}
	keyService, err := apikey.NewWithRecovery(pool, os.Getenv("APP_ACTIVATION_CODE_SECRET"))
	if err != nil {
		logger.Error("API Key service startup failed")
		os.Exit(1)
	}
	temporaryAssets, err := tempassets.FromEnv(os.Getenv)
	if err != nil {
		logger.Error("temporary input hosting configuration invalid")
		os.Exit(1)
	}
	generationService := &generation.Service{DB: pool, CredentialScope: generation.PrimaryCredentialScope, OperatorProbeQuotaPerUSD: cfg.AICostQuotaPerUSD}
	generationService.EnableSettledLedgerAdjustments = os.Getenv("APP_AICOST_SETTLED_LEDGER_ADJUSTMENTS") == "1"
	generationService.TemporaryAssets = temporaryAssets
	apiPressure := httpapi.NewAPIPressure()
	if token := os.Getenv("AICOST_TOKEN"); token != "" {
		clients, catalogClient, err := newUpstreamClients(token, apiPressure)
		if err != nil {
			logger.Error("upstream configuration invalid")
			os.Exit(1)
		}
		generationService.Media = catalogClient
		generationService.Exits = map[string]generation.UpstreamClients{generation.PrimaryCredentialScope: clients}
	}
	exits, catalogExits, err := loadUpstreamExits(os.Getenv, apiPressure)
	if err != nil {
		logger.Error("AICost exit configuration invalid", "error", err)
		os.Exit(1)
	}
	connections, err := loadChannelConnections(os.Getenv, exits, catalogExits, apiPressure)
	if err != nil {
		logger.Error("channel connections configuration invalid", "error", err)
		os.Exit(1)
	}
	for scope, clients := range exits {
		if generationService.Exits == nil {
			generationService.Exits = make(map[string]generation.UpstreamClients)
		}
		generationService.Exits[scope] = clients
	}

	manualStore := skills.NewManualStore(pool)
	generationService.Manuals = &manualStore
	skillPreviews, err := skills.LoadWailsPreviews(os.Getenv("APP_SKILL_PREVIEW_DIR"))
	if err != nil {
		logger.Error("Skill previews unavailable", "error", err)
		os.Exit(1)
	}
	catalogStore := models.NewCatalogStore(pool).WithAICostPriceMultiplier(cfg.AICostPriceMultiplier).
		WithAICostBillingDefaults(cfg.AICostPointsPerUSD, cfg.AICostQuotaPerUSD, cfg.AICostCNYPerUSD)
	var operatorTests *operatortest.Service
	dir := os.Getenv("APP_OPERATOR_TEST_DIR")
	if dir == "" && strings.HasPrefix(cfg.HTTPAddr, "127.0.0.1:") {
		dir = ".local/operator-model-tests"
	}
	if dir != "" {
		operatorTests, err = operatortest.New(dir, generationService)
		if err != nil {
			logger.Error("operator test journal unavailable")
			os.Exit(1)
		}
	}
	modelMetrics := &httpapi.PublicModelMetrics{}
	overview, host := opsstats.New(pool), &hostmetrics.Sampler{}
	creator := creatorstats.New(pool)
	worker := &workermetrics.Reconciliation{}
	workerControl := generation.NewReconciliationController(generationService, logger, worker)
	disableModelImports := os.Getenv("APP_DISABLE_MODEL_IMPORTS") == "1"
	repriceOperator := os.Getenv("APP_AICOST_REPRICE_OPERATOR_ID")
	actualCatalogReady := os.Getenv("APP_AICOST_ACTUAL_CATALOG_READY") == "1"
	generationService.DisableModelImports = disableModelImports
	asyncCheck, asyncCancel := context.WithTimeout(context.Background(), cfg.DatabaseTimeout)
	asyncOptions, asyncRead, err := loadAsyncText(asyncCheck, pool, models.NewPublicStore(pool), os.Getenv)
	asyncCancel()
	if err != nil {
		logger.Error("async text startup failed", "error", err)
		os.Exit(1)
	}
	generationService.AsyncText = asyncOptions
	paymentService, err := loadPayments(context.Background(), pool, os.Getenv)
	if err != nil {
		logger.Error("payment startup failed", "error", err)
		os.Exit(1)
	}
	server := &http.Server{
		Addr: cfg.HTTPAddr,
		Handler: httpapi.NewBusinessRouter(logger, pool.Ping, authentication, httpapi.BusinessServices{
			Invitations: authentication.Invitations(), Wallet: wallet.NewService(pool),
			Payments:    paymentService,
			APIPressure: apiPressure,
			Activation:  activationService, Keys: keyService,
			AdminViews: adminview.New(pool), Skills: skills.NewPostgresService(pool), Manuals: &manualStore,
			SkillPreviews:       skillPreviews,
			Catalog:             catalogStore,
			AutoRepriceCatalog:  repriceOperator != "",
			ActualCatalogReady:  actualCatalogReady,
			DisableModelImports: disableModelImports,
			ModelTemplates:      modeltemplate.New(pool),
			TemporaryAssets:     temporaryAssets,
			Upstream:            generationService.Media, UpstreamExits: catalogExits, Channels: connections, Jobs: jobs.New(pool),
			PublicModels: models.NewPublicStore(pool), ModelMetrics: modelMetrics, Generation: generationService,
			AsyncText: generationService, AsyncTextRead: asyncRead, AsyncTextAccept: asyncOptions != nil && asyncOptions.Accepting,
			OperatorTests: operatorTests,
			Overview:      overview, HostMetrics: host, OverviewRuntime: opsruntime.New(pool), WorkerMetrics: worker, WorkerControl: workerControl,
			CreatorStats: creator, CreatorInsights: creatorinsights.New(pool),
			DraftProbe: &httpapi.DraftImageProbe{DB: pool, Media: generationService.Media, Ledger: generationService.Exits[generation.PrimaryCredentialScope].Ledger,
				Enabled: os.Getenv("AICOST_DRAFT_IMAGE_PROBE_ENABLED") == "1" && generationService.Media != nil && generationService.Exits[generation.PrimaryCredentialScope].Ledger != nil},
		}),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var dispatchDone <-chan struct{}
	if asyncOptions != nil && (asyncRead || asyncOptions.Dispatching) {
		go generationService.RunAsyncTextRetention(ctx)
	}
	if asyncOptions != nil && asyncOptions.Dispatching {
		done := make(chan struct{})
		dispatchDone = done
		go func() {
			defer close(done)
			generationService.RunAsyncTextDispatch(ctx, worker.Lane(workermetrics.LaneDispatch))
		}()
	}
	if paymentService != nil {
		go paymentService.RunReconciliation(ctx, logger)
	}
	if operatorTests != nil {
		go operatorTests.RunReceiptCleanup(ctx)
	}
	go overview.Run(ctx)
	go creator.Run(ctx, logger)
	go host.Run(ctx)
	if generationService.Media != nil {
		go modelMetrics.Run(ctx)
	}
	go workerControl.Run(ctx)
	if temporaryAssets != nil {
		go temporaryAssets.Run(ctx, logger, tempassets.JobStates(pool))
	}
	if !disableModelImports {
		go httpapi.RunAICostCatalogSync(ctx, logger, generationService.Media, catalogExits, catalogStore, repriceOperator, actualCatalogReady)
	}
	serverErr := make(chan error, 1)
	go func() {
		logger.Info("api starting", "addr", cfg.HTTPAddr, "database", "postgresql-connected")
		serverErr <- server.ListenAndServe()
	}()

	select {
	case err := <-serverErr:
		if !errors.Is(err, http.ErrServerClosed) {
			logger.Error("api stopped unexpectedly", "error", err)
			os.Exit(1)
		}
	case <-ctx.Done():
		stop()
		grace := 10 * time.Second
		if dispatchDone != nil || os.Getenv("APP_DEV_DRAIN_GENERATIONS") == "1" {
			// Detached upstream work can outlive the HTTP server. Keep the pool
			// open while admitted workers finish and record their outcome.
			grace = 200 * time.Second
		}
		shutdownCtx, cancel := context.WithTimeout(context.Background(), grace)
		defer cancel()
		httpErr := server.Shutdown(shutdownCtx)
		if httpErr != nil {
			logger.Error("api shutdown failed", "error", httpErr)
		}
		dispatchErr := drainAsyncDispatch(shutdownCtx, dispatchDone)
		if dispatchErr != nil {
			// The durable handoff remains non-replayable if the process has
			// exhausted the grace period; the next process only reconciles it.
			logger.Error("async text dispatch drain timed out", "error", dispatchErr)
		}
		if httpErr != nil || dispatchErr != nil {
			os.Exit(1)
		}
		logger.Info("api stopped")
	}
}

func drainAsyncDispatch(ctx context.Context, done <-chan struct{}) error {
	if done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func loadUpstreamExits(getenv func(string) string, pressure *httpapi.APIPressure) (map[string]generation.UpstreamClients, map[string]httpapi.CatalogExit, error) {
	exits := make(map[string]generation.UpstreamClients, 3)
	catalog := make(map[string]httpapi.CatalogExit, 3)
	seen := make(map[string]bool, 3)
	for name, capability := range map[string]string{"text": "text", "image": "image_generation", "video": "video_generation"} {
		prefix := "AICOST_" + strings.ToUpper(name)
		token, group := getenv(prefix+"_TOKEN"), getenv(prefix+"_GROUP")
		if token == "" && group == "" {
			continue
		}
		if token == "" || group == "" || strings.TrimSpace(group) != group || strings.ContainsAny(group, "\x00\r\n") || seen[token] {
			return nil, nil, errors.New("invalid " + name + " exit token or group")
		}
		scope := models.AICostExitScope(capability, group)
		if len([]rune(scope)) > 120 {
			return nil, nil, errors.New("group name too long for " + name + " exit")
		}
		clients, catalogClient, err := newUpstreamClients(token, pressure)
		if err != nil {
			return nil, nil, errors.New("invalid " + name + " exit token")
		}
		seen[token] = true
		exits[scope] = clients
		catalog[name] = httpapi.CatalogExit{Client: catalogClient, Scope: scope}
	}
	return exits, catalog, nil
}

func loadChannelConnections(getenv func(string) string, exits map[string]generation.UpstreamClients, catalog map[string]httpapi.CatalogExit, pressure *httpapi.APIPressure) ([]upstream.Connection, error) {
	path := getenv("APP_UPSTREAM_CHANNELS_FILE")
	if path == "" {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("cannot open upstream connections configuration")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("upstream connections configuration must be a regular file")
	}
	raw, err := io.ReadAll(io.LimitReader(f, (64<<10)+1))
	if err != nil {
		return nil, errors.New("cannot read upstream connections configuration")
	}
	connections, err := upstream.DecodeConnections(raw)
	if err != nil {
		return nil, err
	}
	for _, connection := range connections {
		clients, catalogClient, err := newUpstreamClients(getenv(connection.KeyEnv), pressure)
		if err != nil {
			return nil, errors.New("invalid or missing upstream connection credential: " + connection.ID)
		}
		exits[connection.Scope()] = clients
		catalog[connection.ID] = httpapi.CatalogExit{Client: catalogClient, Scope: connection.Scope()}
	}
	return connections, nil
}

func newUpstreamClients(token string, pressure *httpapi.APIPressure) (generation.UpstreamClients, *aicost.Client, error) {
	media, err := aicost.NewClient(token, pressure.WrapUpstream)
	if err != nil {
		return generation.UpstreamClients{}, nil, err
	}
	text, err := textstream.NewClient(token, pressure.WrapUpstream)
	if err != nil {
		return generation.UpstreamClients{}, nil, err
	}
	ledger, err := aicosttest.NewClient(token, pressure.WrapUpstream)
	if err != nil {
		return generation.UpstreamClients{}, nil, err
	}
	return generation.UpstreamClients{Media: media, Text: text, Ledger: ledger, Visibility: media}, media, nil
}
