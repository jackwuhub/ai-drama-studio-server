package wallet

// BillingEvidence stays inside the server. Only the allowlisted projection
// produced by consumptionbilling is returned to the browser.
type BillingEvidence struct {
	Rule, Source, Usage, Observed []byte
	Parameters                    []byte
	ConfirmedTier                 string
}

type BillingRate struct {
	Label  string `json:"label"`
	Points string `json:"points"`
	Unit   string `json:"unit"`
}

type BillingTier struct {
	Label     string        `json:"label"`
	Condition string        `json:"condition,omitempty"`
	Matched   bool          `json:"matched"`
	Rates     []BillingRate `json:"rates"`
}

type BillingQuantity struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

type ConsumptionBilling struct {
	Mode        string            `json:"mode"`
	MatchedTier string            `json:"matched_tier,omitempty"`
	Usage       []BillingQuantity `json:"usage"`
	Tiers       []BillingTier     `json:"tiers"`
}
