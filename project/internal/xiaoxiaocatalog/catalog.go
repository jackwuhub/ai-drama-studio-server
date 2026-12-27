// Package xiaoxiaocatalog validates public discovery data independently of the
// upstream transport and the platform configuration store.
package xiaoxiaocatalog

import (
	"encoding/json"
	"errors"
	"strings"
)

type Catalog struct {
	Currency string  `json:"currency"`
	BaseURL  string  `json:"base_url"`
	Count    int     `json:"count"`
	Data     []Model `json:"data"`
}

type Model struct {
	ID          string          `json:"id"`
	Category    string          `json:"category"`
	Endpoint    string          `json:"endpoint"`
	Currency    string          `json:"currency"`
	PricingCNY  json.RawMessage `json:"pricing_cny"`
	BillingMode string          `json:"billing_mode"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

var errResponse = errors.New("invalid Xiaoxiao public catalog")

func Parse(raw []byte) (Catalog, error) {
	var c Catalog
	if len(raw) == 0 || len(raw) > 16<<20 || json.Unmarshal(raw, &c) != nil || c.Data == nil || len(c.Data) > 10000 {
		return Catalog{}, errResponse
	}
	if c.Count != 0 && c.Count != len(c.Data) {
		return Catalog{}, errResponse
	}
	seen := map[string]bool{}
	for _, m := range c.Data {
		if !ValidModelID(m.ID) || m.Endpoint == "" || seen[m.ID] {
			return Catalog{}, errResponse
		}
		seen[m.ID] = true
	}
	return c, nil
}

func ValidModelID(id string) bool {
	if id == "" || len(id) > 200 || strings.TrimSpace(id) != id {
		return false
	}
	for _, r := range id {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}
