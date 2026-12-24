package httpapi

import (
	"ai-drama-studio-server/internal/consumptionbilling"
	"context"
	"fmt"
	"math/big"
	"net/http"
	"regexp"
	"strings"
	"time"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/wallet"
	"github.com/gin-gonic/gin"
)

type walletModelNameCatalog interface {
	Available() bool
	PublicCallNamesByOffering(context.Context, []string) (map[string]string, error)
}

func RegisterWalletRoutes(user, admin *gin.RouterGroup, service wallet.Service, catalogs ...walletModelNameCatalog) {
	if !service.Available() {
		return
	}
	var catalog walletModelNameCatalog
	if len(catalogs) != 0 && catalogs[0] != nil && catalogs[0].Available() {
		catalog = catalogs[0]
	}
	user.GET("/wallet", func(c *gin.Context) {
		value, err := service.GetBalance(c.Request.Context(), UserID(c))
		if err != nil {
			businessError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"available_points": value.Available, "reserved_points": value.Reserved, "version": value.Version})
	})
	user.GET("/wallet/recharges", func(c *gin.Context) {
		limit, _, ok := pagination(c)
		if !ok {
			return
		}
		page, err := service.RechargeHistory(c.Request.Context(), UserID(c), c.Query("cursor"), limit)
		if err != nil {
			businessError(c, err)
			return
		}
		c.JSON(http.StatusOK, page)
	})
	user.GET("/wallet/consumption", func(c *gin.Context) {
		limit, _, ok := pagination(c)
		if !ok {
			return
		}
		filter, ok := walletConsumptionFilter(c)
		if !ok {
			return
		}
		page, err := service.ConsumptionHistory(c.Request.Context(), UserID(c), filter, c.Query("cursor"), limit)
		if err == nil {
			err = projectWalletConsumption(c.Request.Context(), catalog, &page)
		}
		if err != nil {
			businessError(c, err)
			return
		}
		c.JSON(http.StatusOK, page)
	})
	admin.POST("/recharges/:id/reverse", func(c *gin.Context) {
		if !requiredID(c, c.Param("id")) {
			return
		}
		key := idempotency(c)
		if key == "" {
			return
		}
		var req struct {
			Reason string `json:"reason"`
		}
		if !body(c, &req) {
			return
		}
		result, err := service.ReverseRecharge(c.Request.Context(), wallet.ReverseRequest{
			OperatorID: OperatorID(c), RechargeID: c.Param("id"), Reason: req.Reason, IdempotencyKey: key,
		})
		if err != nil {
			businessError(c, err)
			return
		}
		c.JSON(http.StatusOK, result)
	})
}

func walletConsumptionFilter(c *gin.Context) (wallet.ConsumptionFilter, bool) {
	filter := wallet.ConsumptionFilter{Category: c.Query("type")}
	for _, param := range []struct {
		name string
		id   *string
	}{{"api_key_id", &filter.APIKeyID}, {"offering_id", &filter.OfferingID}} {
		if values, present := c.GetQueryArray(param.name); present {
			if len(values) != 1 {
				businessError(c, wallet.ErrInput)
				return wallet.ConsumptionFilter{}, false
			}
			if !requiredID(c, values[0]) {
				return wallet.ConsumptionFilter{}, false
			}
			*param.id = values[0]
		}
	}
	for _, param := range []struct {
		name string
		date **time.Time
	}{{"from", &filter.From}, {"to", &filter.To}} {
		if values, present := c.GetQueryArray(param.name); present {
			if len(values) != 1 {
				businessError(c, wallet.ErrInput)
				return wallet.ConsumptionFilter{}, false
			}
			value, err := time.Parse(time.RFC3339, values[0])
			if err != nil {
				businessError(c, wallet.ErrInput)
				return wallet.ConsumptionFilter{}, false
			}
			*param.date = &value
		}
	}
	return filter, true
}

func projectWalletConsumption(ctx context.Context, catalog walletModelNameCatalog, page *wallet.ConsumptionPage) error {
	ids := make([]string, 0, len(page.Items)+len(page.UsageByModel)+len(page.ModelFilters))
	seen := make(map[string]bool)
	collect := func(id string) {
		if id != "" && !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	for _, row := range page.Items {
		collect(row.OfferingID)
	}
	for _, row := range page.UsageByModel {
		collect(row.OfferingID)
	}
	for _, row := range page.ModelFilters {
		collect(row.OfferingID)
	}
	var names map[string]string
	if catalog != nil && len(ids) != 0 {
		var err error
		names, err = catalog.PublicCallNamesByOffering(ctx, ids)
		if err != nil {
			return err
		}
	}
	for i := range page.Items {
		row := &page.Items[i]
		row.Model = walletCallName(names[row.OfferingID], row.OfferingID)
		if row.BillingEvidence != nil {
			row.BillingDetails = consumptionbilling.Project(*row.BillingEvidence, row.Type)
		}
	}
	for i := range page.ModelFilters {
		option := &page.ModelFilters[i]
		label := safeWalletModelFilterLabel(option.Model)
		if label == "" {
			label = safeWalletModelFilterLabel(walletCallName(names[option.OfferingID], option.OfferingID))
		}
		if label == "" {
			label = "平台模型"
		}
		option.Model = label
	}
	// Missing names belong to the existing Other row, not a duplicate row
	// or a fake ID that would be mistaken for the name of another model.
	if len(page.UsageByModel) == 0 {
		return nil
	}
	usage := make([]wallet.ModelConsumption, 0, len(page.UsageByModel))
	other := make(map[string]*big.Rat)
	var kinds []string
	for _, row := range page.UsageByModel {
		row.Model = walletCallName(names[row.OfferingID], row.OfferingID)
		if row.Model != "" {
			usage = append(usage, row)
			continue
		}
		points, ok := new(big.Rat).SetString(row.Points)
		if !ok {
			return fmt.Errorf("invalid wallet model point total")
		}
		if other[row.Type] == nil {
			other[row.Type] = new(big.Rat)
			kinds = append(kinds, row.Type)
		}
		other[row.Type].Add(other[row.Type], points)
	}
	for _, kind := range kinds {
		usage = append(usage, wallet.ModelConsumption{Type: kind, Points: other[kind].FloatString(6)})
	}
	page.UsageByModel = usage
	return nil
}

var walletModelUUID = regexp.MustCompile(`(?i)\b[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}\b`)

func walletCallName(name, offeringID string) string {
	if strings.EqualFold(name, offeringID) || legacyOpaqueModelName(name) {
		return ""
	}
	return name
}

func safeWalletModelFilterLabel(label string) string {
	label = strings.TrimSpace(label)
	if internalUserModelToken.MatchString(label) || walletModelUUID.MatchString(label) ||
		models.PublicModelDisplayName(label) != label {
		return ""
	}
	return label
}
