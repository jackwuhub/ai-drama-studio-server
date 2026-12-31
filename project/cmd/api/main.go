package main

import (
	"context"
	"errors"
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
	"ai-drama-studio-server/internal/aicostcatalog"
	"ai-drama-studio-server/internal/aicosttest"
	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/background"
	"ai-drama-studio-server/internal/clientreleases"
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
	paymentstorage "ai-drama-studio-server/internal/payments/storage"
	"ai-drama-studio-server/internal/tempassets"
	"ai-drama-studio-server/internal/textstream"
	"ai-drama-studio-server/internal/wallet"
	"ai-drama-studio-server/internal/wecomnotify"
	"ai-drama-studio-server/internal/workermetrics"
	"ai-drama-studio-server/internal/xiaoxiao"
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
	resultAssets, err := temporaryAssets.NewResultStore()
	if err != nil {
		logger.Error("generated image hosting configuration invalid")
		os.Exit(1)
	}
	generationService := &generation.Service{DB: pool, CredentialScope: models.XiaoxiaoCatalogScope, XiaoxiaoOnly: true}
	generationService.TemporaryAssets = temporaryAssets
	generationService.ResultAssets = resultAssets
	generationService.Exits = make(map[string]generation.UpstreamClients)
	apiPressure := httpapi.NewAPIPressure()
	var aicostCatalog *aicost.Client
	var aicostSnapshots *aicostcatalog.Snapshots
	if token := os.Getenv("AICOST_API_KEY"); token != "" {
		// Both discovery endpoints must see the same full bearer token.
		fullToken := "sk-" + strings.TrimPrefix(token, "sk-")
		client, err := aicost.NewClient(fullToken)
		if err != nil || fullToken == "sk-" {
			logger.Warn("AICost catalog configuration invalid; candidate discovery is unavailable")
		} else {
			aicostCatalog = client
			credentialRef := generation.AICostCredentialReference(fullToken)
			aicostSnapshots = aicostcatalog.NewSnapshots(pool, credentialRef)
			// Scheduled directory discovery stays independent of generation.
			if os.Getenv("APP_ENABLE_AICOST_RUNTIME") == "1" {
				text, textErr := textstream.NewClient(fullToken, apiPressure.WrapUpstream)
				ledger, ledgerErr := aicosttest.NewClient(fullToken, apiPressure.WrapUpstream)
				mediaClient, mediaErr := aicost.NewClient(fullToken, apiPressure.WrapUpstream)
				check, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				schemaErr := generation.RequireAICostBillingSchema(check, pool)
				cancel()
				if textErr != nil || ledgerErr != nil || mediaErr != nil || schemaErr != nil {
					logger.Warn("AICost runtime configuration invalid; generation is disabled")
				} else {
					generationService.AICostEnabled = true
					generationService.Exits[models.AICostCatalogScope] = generation.UpstreamClients{
						Text: text, Media: mediaClient, Visibility: client, AICostBillingLedger: ledger,
						AICostCredentialRef: credentialRef,
					}
				}
			}
		}
	}
	var xiaoxiaoCatalog *xiaoxiao.Client
	if token := os.Getenv(xiaoxiao.DefaultTokenEnv); token != "" {
		hosts, err := models.XiaoxiaoResultHosts()
		if err != nil {
			logger.Error("xiaoxiao media host configuration invalid")
			os.Exit(1)
		}
		client, err := xiaoxiao.NewClientWithMediaHosts(token, hosts, apiPressure.WrapUpstream)
		if err != nil {
			logger.Error("xiaoxiao configuration invalid")
			os.Exit(1)
		}
		generationService.Exits[models.XiaoxiaoCatalogScope] = generation.UpstreamClients{Media: client, Text: client, Visibility: client}
		xiaoxiaoCatalog = client
	}
	var xiaoxiaoPanel *xiaoxiao.PanelClient
	if token := os.Getenv("XIAOXIAO_PANEL_TOKEN"); token != "" {
		xiaoxiaoPanel, err = xiaoxiao.NewPanelClient(token, apiPressure.WrapUpstream)
		if err != nil {
			logger.Error("xiaoxiao panel configuration invalid")
			os.Exit(1)
		}
		if exit, ok := generationService.Exits[models.XiaoxiaoCatalogScope]; ok {
			exit.XiaoxiaoStatement = xiaoxiaoPanel
			checkCtx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			status, statusErr := xiaoxiaoPanel.BillingStatus(checkCtx)
			authErr := xiaoxiaoPanel.VerifyBillingAccess(checkCtx)
			cancel()
			if factor, valid := status.CNYQuotaFactor(); statusErr == nil && authErr == nil && valid {
				exit.XiaoxiaoQuotaPerCNY = factor
			} else {
				logger.Warn("xiaoxiao billing access or conversion unavailable; new statement-billed requests are not enabled")
			}
			generationService.Exits[models.XiaoxiaoCatalogScope] = exit
		}
	}

	catalogStore := models.NewCatalogStore(pool)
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
	overview, host := opsstats.New(pool), &hostmetrics.Sampler{}
	creator := creatorstats.New(pool)
	worker := &workermetrics.Reconciliation{}
	workerControl := generation.NewReconciliationController(generationService, logger, worker)
	disableModelImports := os.Getenv("APP_DISABLE_MODEL_IMPORTS") == "1"
	generationService.DisableModelImports = disableModelImports
	publicModels := models.NewPublicStore(pool).XiaoxiaoOnly()
	paymentService, err := loadPayments(context.Background(), pool, os.Getenv)
	if err != nil {
		logger.Error("payment startup failed", "error", err)
		os.Exit(1)
	}
	business := httpapi.BusinessServices{
		ClientReleases: clientreleases.New(clientreleases.NewRepository(pool), os.Getenv("APP_CLIENT_RELEASE_DIR")),
		Invitations:    authentication.Invitations(), Wallet: wallet.NewService(pool),
		Payments: paymentService, PaymentHistory: paymentstorage.New(pool),
		APIPressure: apiPressure,
		Activation:  activationService, Keys: keyService,
		AdminViews:          adminview.New(pool),
		Catalog:             catalogStore,
		DisableModelImports: disableModelImports,
		ModelTemplates:      modeltemplate.New(pool).XiaoxiaoOnly(),
		TemporaryAssets:     temporaryAssets,
		ResultAssets:        resultAssets,
		XiaoxiaoCatalog:     xiaoxiaoCatalog,
		XiaoxiaoPanel:       xiaoxiaoPanel,
		EnableAICostRuntime: generationService.AICostEnabled,
		Jobs:                jobs.New(pool).WithMediaResults(generationService), PublicModels: publicModels, Generation: generationService,
		OperatorTests: operatorTests,
		Overview:      overview, HostMetrics: host, OverviewRuntime: opsruntime.New(pool), WorkerMetrics: worker, WorkerControl: workerControl,
		CreatorStats: creator, CreatorInsights: creatorinsights.New(pool),
	}
	if aicostSnapshots != nil {
		business.AICostCandidates = aicostSnapshots
	}
	server := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           httpapi.NewBusinessRouter(logger, pool.Ping, authentication, business),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Enable on one API instance to avoid duplicate group messages.
	notifications, notifyErr := wecomnotify.New(os.Getenv("APP_WECOM_WEBHOOK_URL"), os.Getenv("APP_WECOM_ENABLED") == "1", logger, host)
	if notifyErr != nil {
		logger.Warn("WeCom notifications disabled: invalid configuration")
	}
	var observeAICost func(aicostcatalog.Snapshot)
	var observeXiaoxiao func(models.XiaoxiaoModelIDs)
	if notifications != nil {
		notifications.WithPublicationLookup(catalogStore.PublishedCatalogModels)
		if paymentService != nil {
			paymentService.OnPaid = func(order paymentstorage.Order) {
				if order.PaidAt != nil {
					notifications.ObservePayment(order.Username, order.PriceFen, *order.PaidAt)
				}
			}
		}
		overview.WithNotificationObserver(notifications.ObserveStats)
		observeAICost = notifications.ObserveAICost
		observeXiaoxiao = notifications.ObserveXiaoxiao
		go notifications.Run(ctx)
		go background.Run(ctx, background.Job{Interval: time.Minute, Timeout: 5 * time.Second, Run: notifications.Tick})
	}
	// Maintenance, catalog synchronization and reporting have independent
	// schedules, with bounded work and no overlapping runs of the same job.
	maintenance := []background.Job{{Timeout: 30 * time.Second, Run: business.ClientReleases.CollectRetired}}
	sweep := func(store *tempassets.Store, state tempassets.JobState) func(context.Context) {
		return func(work context.Context) {
			n, err := store.Sweep(work, state)
			if err != nil && work.Err() == nil {
				logger.Warn("asset cleanup incomplete")
			}
			if n > 0 {
				logger.Info("expired assets removed", "files", n)
			}
		}
	}
	if temporaryAssets != nil {
		maintenance = append(maintenance,
			background.Job{Interval: time.Minute, Timeout: 15 * time.Second, Run: sweep(temporaryAssets, tempassets.JobStates(pool))},
			background.Job{Interval: time.Minute, Timeout: 15 * time.Second, Run: sweep(resultAssets, nil)})
	}
	if operatorTests != nil {
		maintenance = append(maintenance, background.Job{Interval: 5 * time.Minute, Run: func(context.Context) { operatorTests.CleanupReceipts(time.Now()) }})
	}
	go background.Run(ctx, maintenance...)
	var catalogs []background.Job
	if aicostSnapshots != nil {
		catalogs = append(catalogs, background.Job{Interval: 30 * time.Minute, Timeout: 20 * time.Second, Run: func(work context.Context) { aicostSnapshots.Sync(work, logger, aicostCatalog, observeAICost) }})
	}
	if !disableModelImports && xiaoxiaoCatalog != nil {
		catalogs = append(catalogs, background.Job{Interval: 30 * time.Minute, Timeout: 20 * time.Second, Run: func(work context.Context) {
			httpapi.SyncXiaoxiaoCatalog(work, logger, xiaoxiaoCatalog, catalogStore, observeXiaoxiao)
		}})
	}
	if len(catalogs) > 0 {
		go background.Run(ctx, catalogs...)
	}
	go background.Run(ctx,
		background.Job{Interval: 30 * time.Minute, Align: true, Timeout: 5 * time.Minute, Run: func(work context.Context) {
			if err := overview.Refresh(work); err != nil && work.Err() == nil {
				logger.Error("operations statistics refresh failed", "error", err)
			}
		}},
		background.Job{Interval: 30 * time.Second, Timeout: 25 * time.Second, Run: func(work context.Context) {
			if err := creator.Refresh(work); err != nil && work.Err() == nil {
				logger.Warn("creator statistics refresh failed", "error", err)
			}
		}},
	)
	if paymentService != nil {
		go paymentService.RunReconciliation(ctx, logger)
	}
	go func() {
		logger.Info("generation reconciliation controller starting")
		workerControl.Run(ctx)
		if ctx.Err() == nil {
			logger.Error("generation reconciliation controller exited unexpectedly")
		}
	}()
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
		if os.Getenv("APP_DEV_DRAIN_GENERATIONS") == "1" {
			// A development reload must let in-flight upstream calls finish
			// and persist their dispatch outcome before replacing this process.
			grace = 200 * time.Second
		}
		shutdownCtx, cancel := context.WithTimeout(context.Background(), grace)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			logger.Error("api shutdown failed", "error", err)
			os.Exit(1)
		}
		logger.Info("api stopped")
	}
}
