package httpapi

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"time"

	"ai-drama-studio-server/internal/activation"
	"ai-drama-studio-server/internal/adminview"
	"ai-drama-studio-server/internal/aicost"
	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/creatorinsights"
	"ai-drama-studio-server/internal/creatorstats"
	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/hostmetrics"
	"ai-drama-studio-server/internal/invitation"
	"ai-drama-studio-server/internal/jobs"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/modeltemplate"
	"ai-drama-studio-server/internal/operatortest"
	"ai-drama-studio-server/internal/payments"
	"ai-drama-studio-server/internal/skills"
	"ai-drama-studio-server/internal/tempassets"
	"ai-drama-studio-server/internal/upstream"
	"ai-drama-studio-server/internal/wallet"
	"ai-drama-studio-server/internal/workermetrics"
	"github.com/gin-gonic/gin"
)

type BusinessServices struct {
	TemporaryAssets     *tempassets.Store
	ModelTemplates      *modeltemplate.Service
	Invitations         *invitation.Service
	Wallet              wallet.Service
	Payments            *payments.Service
	Activation          *activation.Service
	Keys                *apikey.Service
	AdminViews          *adminview.Service
	Skills              skills.Service
	Manuals             *skills.ManualStore
	SkillPreviews       skills.WailsPreviews
	Catalog             models.CatalogStore
	DisableModelImports bool
	AutoRepriceCatalog  bool
	ActualCatalogReady  bool
	PublicModels        models.PublicStore
	ModelMetrics        *PublicModelMetrics
	Upstream            *aicost.Client
	UpstreamExits       map[string]CatalogExit
	Channels            []upstream.Connection
	Jobs                *jobs.Service
	Generation          GenerationService
	AsyncText           AsyncTextBatchService
	AsyncTextRead       bool
	AsyncTextAccept     bool
	DraftProbe          *DraftImageProbe
	OperatorTests       *operatortest.Service
	Overview            overviewReader
	HostMetrics         *hostmetrics.Sampler
	OverviewRuntime     opsRuntimeReader
	WorkerMetrics       *workermetrics.Reconciliation
	WorkerControl       reconciliationController
	aiPressure          *aiPressure
	APIPressure         *APIPressure
	CreatorStats        *creatorstats.Service
	CreatorInsights     *creatorinsights.Service
}

func NewBusinessRouter(logger *slog.Logger, ping func(context.Context) error, authentication *auth.Service, services BusinessServices) http.Handler {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	services.aiPressure = newAIPressure(time.Now())
	if services.APIPressure == nil {
		services.APIPressure = NewAPIPressure()
	}
	_ = router.SetTrustedProxies(nil)
	router.Use(gin.CustomRecoveryWithWriter(io.Discard, func(c *gin.Context, _ any) {
		logger.Error("request panic recovered", "route", safeRoute(c))
		authError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "服务暂时不可用")
		c.Abort()
	}), accessLog(logger), services.aiPressure.middleware, services.APIPressure.downstreamMiddleware)
	router.NoRoute(func(c *gin.Context) { authError(c, http.StatusNotFound, "NOT_FOUND", "资源不存在") })
	router.GET("/healthz", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})
	router.GET("/readyz", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()
		if ping(ctx) != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "not_ready", "dependency": "database"})
			return
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, gin.H{"status": "ready"})
	})
	registerTemporaryAssetRoutes(router, services.TemporaryAssets)
	registerChannelRoutes(router, authentication, services.Upstream != nil, services.Channels, services.UpstreamExits)
	RegisterCapabilityRoutes(router)
	RegisterAuthRoutes(router, authentication)
	RegisterBusinessRoutes(router, authentication, services.Jobs, services.PublicModels)
	RegisterCreatorDashboardRoutes(router, authentication, services.CreatorStats, services.CreatorInsights, services.PublicModels)
	RegisterUserAdminDomainRoutes(router, authentication, services)
	registerPaymentRoutes(router, authentication, services.Payments)
	RegisterActivationRoutesToRouter(router, authentication, services.Activation)
	RegisterAPIKeyRoutesToRouter(router, authentication, services.Keys, services.PublicModels)
	RegisterKeyModelRoutes(router, services.Keys, services.PublicModels)
	if services.AsyncText != nil {
		RegisterAsyncTextBatchRoutes(router, services.AsyncTextAccept, services.AsyncTextRead || services.AsyncTextAccept, services.AsyncText, services.Keys)
		RegisterAsyncTextOwnerRoutes(router, services.AsyncTextRead || services.AsyncTextAccept, services.AsyncText, authentication)
	}
	keyGroup := registerKeyGenerationRoutes(router, services.Generation, services.Keys, services.PublicModels, services.Jobs)
	if services.Keys != nil && services.Generation != nil {
		RegisterTextProtocolRoutes(router, services.Generation, services.Keys, services.PublicModels)
		beta := router.Group("/v1beta", requireGenerationKey(services.Keys, "X-Goog-Api-Key"), withPublicModelNames(services.PublicModels))
		lookupModel := func(ctx context.Context, userID, keyID, model string, byOffering bool) (models.PublicModel, error) {
			ids, err := services.Keys.AllowedOfferings(ctx, userID, keyID)
			if err != nil {
				return models.PublicModel{}, err
			}
			allowed := make(map[string]bool, len(ids))
			for _, id := range ids {
				allowed[id] = true
			}
			if byOffering {
				return services.PublicModels.FindPublicByOffering(ctx, keyID, allowed, time.Now().UTC(), model)
			}
			return services.PublicModels.FindPublic(ctx, keyID, allowed, time.Now().UTC(), model)
		}
		lookup := func(ctx context.Context, userID, keyID, model string) (models.PublicModel, error) {
			return lookupModel(ctx, userID, keyID, model, false)
		}
		lookupOffering := func(ctx context.Context, userID, keyID, offeringID string) (models.PublicModel, error) {
			return lookupModel(ctx, userID, keyID, offeringID, true)
		}
		if mediaService, ok := services.Generation.(RawMediaService); ok {
			RegisterKeyRawMediaRoutes(keyGroup, mediaService)
			registerGeminiGateway(beta, services.Generation, mediaService, lookup, lookupOffering)
		} else {
			registerGeminiGateway(beta, services.Generation, nil, lookup, lookupOffering)
		}
	}
	_, rawMediaAvailable := services.Generation.(RawMediaService)
	registerCatalogRoutes(router, authentication, services.Upstream, services.Catalog, services.UpstreamExits,
		services.TemporaryAssets != nil && services.Keys != nil && rawMediaAvailable, services.DisableModelImports, services.ModelTemplates, logger, services.AutoRepriceCatalog, services.ActualCatalogReady)
	registerModelReviewRoutes(router, authentication, services.PublicModels.ReviewPreflight(), services.DisableModelImports)
	if authentication != nil && services.PublicModels.ReviewPreflight().Available() {
		group := router.Group("/api/v1/admin/model-reviews")
		group.Use(func(c *gin.Context) { c.Header("Cache-Control", "no-store") }, RequireOperator(authentication))
		if services.DisableModelImports {
			group.Use(rejectModelImport)
		}
		registerDraftImageProbe(group, services.PublicModels.ReviewPreflight(), services.DraftProbe)
	}
	return router
}

func RegisterUserAdminDomainRoutes(router *gin.Engine, authentication *auth.Service, services BusinessServices) {
	if authentication == nil {
		return
	}
	user := router.Group("/api/v1")
	user.Use(func(c *gin.Context) { c.Header("Cache-Control", "no-store") }, RequireUser(authentication))
	admin := router.Group("/api/v1/admin")
	admin.Use(func(c *gin.Context) { c.Header("Cache-Control", "no-store") }, RequireOperator(authentication))
	RegisterAdminViewRoutes(admin, services.AdminViews, services.Wallet)
	if service, ok := services.Generation.(*generation.Service); ok && service != nil {
		registerManualGenerationSettlement(admin, service.ManuallySettle)
	}
	if services.ModelTemplates != nil {
		var suggestionCatalog capabilityCatalogReader
		templates := services.ModelTemplates.PlatformOnly()
		if !services.DisableModelImports {
			suggestionCatalog = services.Catalog
		}
		registerModelTemplateRoutes(admin, templates, suggestionCatalog)
	}
	registerOperatorAPIKeyRoutes(admin, services.Keys, authentication)
	dispatchMetrics, _ := services.Generation.(realtimeTextDispatchReader)
	registerOverviewRoutes(admin, services.Overview, services.HostMetrics, services.OverviewRuntime, services.WorkerMetrics, services.WorkerControl, dispatchMetrics)
	if services.aiPressure != nil {
		registerAIPressureRoute(admin, services.aiPressure, services.APIPressure)
	}
	RegisterInvitationRoutes(user, admin, services.Invitations)
	RegisterWalletRoutes(user, admin, services.Wallet, services.PublicModels)
	registerPublicModelRoutes(user, services.PublicModels, services.ModelMetrics)
	registerPublicModelListRoute(admin, services.PublicModels, services.ModelMetrics)
	user.Use(withPublicModelNames(services.PublicModels))
	RegisterGenerationRoutes(user, services.Generation)
	if services.Manuals != nil && services.Manuals.DB != nil {
		registerWailsSkillRoutes(user, services.Manuals, services.SkillPreviews)
		registerSkillRunRoutes(admin, services.Manuals)
		registerSkillWorkbenchCatalog(admin, services.Manuals, services.SkillPreviews)
	}
	registerOperatorTestRoutes(admin, services.OperatorTests)
}

func RegisterActivationRoutesToRouter(router *gin.Engine, authentication *auth.Service, service *activation.Service) {
	if authentication == nil {
		return
	}
	user := router.Group("/api/v1")
	user.Use(func(c *gin.Context) { c.Header("Cache-Control", "no-store") }, RequireUser(authentication))
	admin := router.Group("/api/v1/admin")
	admin.Use(func(c *gin.Context) { c.Header("Cache-Control", "no-store") }, RequireOperator(authentication))
	RegisterActivationRoutes(user, admin, service)
}

func RegisterAPIKeyRoutesToRouter(router *gin.Engine, authentication *auth.Service, service *apikey.Service, catalog ...models.PublicStore) {
	if authentication == nil {
		return
	}
	user := router.Group("/api/v1")
	user.Use(func(c *gin.Context) { c.Header("Cache-Control", "no-store") }, RequireUser(authentication))
	if len(catalog) == 1 {
		RegisterAPIKeyRoutes(user, service, catalog[0])
	} else {
		RegisterAPIKeyRoutes(user, service)
	}
}
