package models

import (
	"encoding/json"
	"sort"
	"strings"
)

// AICostNotificationPrices derives directory reference rates using the same
// preview decoder as the operator model catalog. Only visible IDs are included.
// These rates are not settlement evidence.
func AICostNotificationPrices(raw []byte, visible map[string]bool) map[string]string {
	data, err := decodeAICostCatalogData(raw)
	if err != nil {
		return nil
	}
	result := make(map[string]string)
	for _, row := range data.Models {
		var spec aicostModelSpec
		if json.Unmarshal(row, &spec) != nil || !visible[spec.ID] {
			continue
		}
		prices, _ := aicostChannelPrices(row, spec.EnabledGroups, aicostPreviewQuotaPerUSD)
		var parts []string
		for _, p := range prices {
			var rates []string
			for unit, rate := range p.USDRates {
				rates = append(rates, unit+" ¥"+rate)
			}
			sort.Strings(rates)
			if len(rates) > 0 {
				parts = append(parts, p.Group+": "+strings.Join(rates, ", "))
			}
		}
		sort.Strings(parts)
		if len(parts) > 0 {
			result[spec.ID] = strings.Join(parts, "; ")
		}
	}
	return result
}
