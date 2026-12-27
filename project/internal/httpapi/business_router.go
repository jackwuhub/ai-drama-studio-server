package httpapi

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"time"

	"ai-drama-studio-server/internal/activation"
	"ai-drama-studio-server/internal/adminview"
	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/clientreleases"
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
	"ai-drama-studio-server/internal/payments/storage"
	"ai-drama-studio-server/internal/tempassets"
	"ai-drama-studio-server/internal/upstream"
	"ai-drama-studio-server/internal/wallet"
	"ai-drama-studio-server/internal/workermetrics"
	"ai-drama-studio-server/internal/xiaoxiao"
	"github.com/gin-gonic/gin"
)

type BusinessServices struct {
	ClientReleases      *clientreleases.Service
	TemporaryAssets     *tempassets.Store
	ResultAssets        *tempassets.Store
	ModelTemplates      *modeltemplate.Service
	Invitations         *invitation.Service
	Wallet              wallet.Service
	Payments            *payments.Service
	PaymentHistory      *storage.Repository
	Activation          *activation.Service
	Keys                *apikey.Service
	AdminViews          *adminview.Service
	Catalog             models.CatalogStore
	DisableModelImports bool
	PublicModels        models.PublicStore
	XiaoxiaoCatalog     *xiaoxiao.Client
	XiaoxiaoPanel       *xiaoxiao.PanelClient
	AICostCandidates    aicostSnapshotReader
	EnableAICostRuntime bool // startup-only capability, never derived from a request
	Jobs                *jobs.Service
	Generation          GenerationService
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
	if services.Generation != nil && services.EnableAICostRuntime {
		router.Use(func(c *gin.Context) {
			// Only server configuration can enable the exact modern AICost
			// scope. Request headers, keys and bodies cannot set this flag.
			c.Request = c.Request.WithContext(models.WithAICostRuntime(c.Request.Context()))
			c.Next()
		})
	}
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
		if services.XiaoxiaoCatalog == nil {
			c.Header("Cache-Control", "no-store")
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "not_ready", "dependency": "xiaoxiao"})
			return
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, gin.H{"status": "ready"})
	})
	registerClientReleasePublic(router, services.ClientReleases, services.TemporaryAssets.PublicOrigin())
	registerTemporaryAssetRoutes(router, services.TemporaryAssets, tempassets.PublicPath)
	registerTemporaryAssetRoutes(router, services.ResultAssets, tempassets.ResultPath)
	registerChannelRoutes(router, authentication, services.XiaoxiaoCatalog != nil, services.AICostCandidates)
	RegisterCapabilityRoutes(router)
	RegisterAuthRoutes(router, authentication)
	RegisterBusinessRoutes(router, authentication, services.Jobs, services.PublicModels)
	RegisterCreatorDashboardRoutes(router, authentication, services.CreatorStats, services.CreatorInsights, services.PublicModels)
	RegisterUserAdminDomainRoutes(router, authentication, services)
	registerPaymentRoutes(router, authentication, services.Payments, services.PaymentHistory)
	RegisterActivationRoutesToRouter(router, authentication, services.Activation)
	RegisterAPIKeyRoutesToRouter(router, authentication, services.Keys, services.PublicModels)
	RegisterKeyModelRoutes(router, services.Keys, services.PublicModels)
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
	var catalogClient upstream.Catalog
	if services.XiaoxiaoCatalog != nil {
		catalogClient = services.XiaoxiaoCatalog
	}
	registerCatalogRoutes(router, authentication, services.Catalog, catalogClient, services.DisableModelImports, services.ModelTemplates)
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
	registerClientReleaseAdmin(admin, services.ClientReleases)
	RegisterAdminViewRoutes(admin, services.AdminViews, services.Wallet)
	registerXiaoxiaoCostRoute(admin, services.Jobs, services.XiaoxiaoPanel)
	if service, ok := services.Generation.(*generation.Service); ok && service != nil {
		registerManualGenerationSettlement(admin, service.ManuallySettle)
	}
	if services.ModelTemplates != nil {
		// The suggestion parser recognizes the retired distributor's request
		// associations. Xiaoxiao uses its own catalog hints and preset templates.
		registerModelTemplateRoutes(admin, services.ModelTemplates.PlatformOnly(), nil)
	}
	registerOperatorAPIKeyRoutes(admin, services.Keys, authentication)
	registerOverviewRoutes(admin, services.Overview, services.HostMetrics, services.OverviewRuntime, services.WorkerMetrics, services.WorkerControl)
	if services.aiPressure != nil {
		registerAIPressureRoute(admin, services.aiPressure, services.APIPressure)
	}
	RegisterInvitationRoutes(user, admin, services.Invitations)
	RegisterWalletRoutes(user, admin, services.Wallet, services.PublicModels)
	RegisterPublicModelRoutes(user, services.PublicModels)
	registerPublicModelListRoute(admin, services.PublicModels, false)
	user.Use(withPublicModelNames(services.PublicModels))
	RegisterGenerationRoutes(user, services.Generation)
	registerSessionMediaURL(user, services.Generation)

	registerOperatorTestRoutes(admin, services.OperatorTests, services.ResultAssets)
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
