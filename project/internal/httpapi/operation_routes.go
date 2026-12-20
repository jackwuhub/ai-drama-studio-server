package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"ai-drama-studio-server/internal/auth"
	"github.com/gin-gonic/gin"
)

type operationRoute struct {
	action, resource, parameter string
	needsResult                 bool
}

var operationRoutes = map[string]operationRoute{
	"POST /api/v1/auth/register":                                         {"auth.registered", "user", "", true},
	"POST /api/v1/auth/login":                                            {"auth.login", "user", "", true},
	"POST /api/v1/admin/auth/login":                                      {"auth.login", "operator", "", true},
	"POST /api/v1/auth/browser/login":                                    {"auth.login", "user", "", true},
	"POST /api/v1/admin/auth/browser/login":                              {"auth.login", "operator", "", true},
	"POST /api/v1/auth/logout":                                           {"auth.logout", "user", "", false},
	"POST /api/v1/admin/auth/logout":                                     {"auth.logout", "operator", "", false},
	"POST /api/v1/auth/browser/logout":                                   {"auth.logout", "user", "", false},
	"POST /api/v1/admin/auth/browser/logout":                             {"auth.logout", "operator", "", false},
	"POST /api/v1/auth/change-password":                                  {"auth.password_changed", "user", "", false},
	"POST /api/v1/admin/me/change-password":                              {"auth.password_changed", "operator", "", false},
	"PATCH /api/v1/admin/me":                                             {"operator.renamed", "operator", "", false},
	"POST /api/v1/invite-codes":                                          {"invite_code.created", "invite_code", "", true},
	"POST /api/v1/activation-codes/redeem":                               {"activation.redeemed", "activation_code", "", true},
	"POST /api/v1/admin/activation-codes":                                {"activation.created", "activation_code", "", true},
	"GET /api/v1/admin/activation-codes/export":                          {"activation.exported", "activation_code", "", false},
	"POST /api/v1/admin/users/:id/activation-codes":                      {"activation.bound", "activation_code", "", true},
	"POST /api/v1/admin/users/:id/recharge":                              {"wallet.recharged", "recharge", "", true},
	"POST /api/v1/admin/recharges/:id/reverse":                           {"wallet.reversed", "recharge", "", true},
	"POST /api/v1/api-keys":                                              {"api_key.created", "api_key", "", true},
	"PATCH /api/v1/api-keys/:id/models":                                  {"api_key.models_updated", "api_key", "id", false},
	"POST /api/v1/api-keys/:id/pause":                                    {"api_key.paused", "api_key", "id", false},
	"POST /api/v1/api-keys/:id/resume":                                   {"api_key.resumed", "api_key", "id", false},
	"DELETE /api/v1/api-keys/:id":                                        {"api_key.deleted", "api_key", "id", false},
	"POST /api/v1/generations":                                           {"generation.submitted", "generation_job", "", true},
	"POST /v1/generations":                                               {"generation.submitted", "generation_job", "", true},
	"POST /api/v1/admin/model-validation/generations":                    {"generation.validated", "generation_job", "", true},
	"POST /api/v1/admin/model-validation/one-click":                      {"generation.validated", "generation_job", "", true},
	"PUT /api/v1/admin/upstream/models/markup":                           {"model.markup_updated", "model_catalog", "", false},
	"PUT /api/v1/admin/upstream/models/price-drafts/:public_model_id":    {"model.price_draft_saved", "model_offering", "", true},
	"PATCH /api/v1/admin/upstream/models/offerings/:id":                  {"model.offering_updated", "model_offering", "id", false},
	"PUT /api/v1/admin/upstream/models/offerings/:id/public-description": {"model.public_description_updated", "model_offering", "id", false},
	"DELETE /api/v1/admin/upstream/models/offerings/:id":                 {"model.draft_removed", "model_offering", "id", false},
	"POST /api/v1/admin/upstream/models/sync":                            {"model.catalog_synced", "model_catalog", "", false},
	"POST /api/v1/admin/upstream/models/offerings":                       {"model.catalog_offering_added", "model_offering", "", true},
	"POST /api/v1/admin/upstream/models/offerings/operator-declared":     {"model.catalog_offering_added", "model_offering", "", true},
	"POST /api/v1/admin/upstream/models/configurations":                  {"model.configuration_created", "model_offering", "", true},
	"PUT /api/v1/admin/model-configurations/:model_id":                   {"model.configuration_saved", "model_offering", "", true},
	"POST /api/v1/admin/model-reviews/offerings/:id/tests":               {"model.test_imported", "model_offering", "id", false},
	"POST /api/v1/admin/overview/worker/run":                             {"worker.reconciliation_triggered", "reconciliation_worker", "", false},
	"POST /api/v1/admin/overview/worker/restart":                         {"worker.reconciliation_restarted", "reconciliation_worker", "", false},
}

const operationResource = "audit.resource_id"

func operationAudit(s *auth.Service, logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Next()
		route, ok := operationRoutes[c.Request.Method+" "+c.FullPath()]
		status := c.Writer.Status()
		if !ok || status < 200 || status >= 300 || !s.Available() {
			return
		}
		resource := c.GetString(operationResource)
		if route.needsResult && resource == "" {
			return
		}
		p, ok := principal(c)
		if !ok {
			if userID, keyID := generationActor(c); keyID != "" {
				p = auth.Principal{Domain: auth.User, ID: userID}
			} else {
				return
			}
		}
		if route.parameter != "" {
			resource = c.Param(route.parameter)
		} else if resource == "" && route.resource == string(p.Domain) {
			resource = p.ID
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 2*time.Second)
		defer cancel()
		if err := s.RecordOperation(ctx, p, route.action, route.resource, resource); err != nil {
			logger.WarnContext(ctx, "operation audit write failed", "action", route.action)
		}
	}
}

func operatorOperationList(s *auth.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		limit, err := strconv.Atoi(c.DefaultQuery("limit", "20"))
		if err != nil {
			routeError(c, auth.ErrInvalidInput)
			return
		}
		p, _ := principal(c)
		if len(c.QueryArray("account")) > 1 {
			routeError(c, auth.ErrInvalidInput)
			return
		}
		page, err := s.OperatorOperations(c.Request.Context(), p, c.Query("cursor"), limit, c.Query("account"))
		if err != nil {
			routeError(c, err)
			return
		}
		c.JSON(http.StatusOK, page)
	}
}
