// Package upstream builds the channel registry from server-owned settings.
package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

const AICostOrigin = "https://www.aicost.me"

type Catalog interface {
	FetchCatalog(context.Context) ([]byte, error)
	FetchModelIDs(context.Context) ([]string, error)
}

// Connection is version-specific. A credential or account change should use
// a new connection ID; old jobs still resolve their original scope.
type Connection struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Adapter string `json:"adapter"`
	BaseURL string `json:"base_url"`
	KeyEnv  string `json:"key_env"`
	// BillingMode is explicit for fixed/usage settlement. Blank retains the
	// legacy AiCost ledger behavior; no adapter is inferred from this value.
	BillingMode string `json:"billing_mode,omitempty"`
}

func (c Connection) Scope() string { return "channel:" + c.ID }

var connectionID = regexp.MustCompile(`^[a-z][a-z0-9-]{0,47}$`)
var keyEnv = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,95}$`)

// IsCustomConnectionID excludes the built-in discovery-only exit names as
// well as the primary channel's reserved ID.
func IsCustomConnectionID(id string) bool { return connectionID.MatchString(id) && !reservedID(id) }

// DecodeConnections deliberately does not accept credentials or executable
// rules in JSON. Adapters own origin validation and authentication.
func DecodeConnections(raw []byte) ([]Connection, error) {
	if len(raw) > 64<<10 {
		return nil, errors.New("channel connections config too large")
	}
	var list []Connection
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&list) != nil || dec.Decode(new(any)) != io.EOF || list == nil || len(list) > 32 {
		return nil, errors.New("channel connections config must be an array of supported connections")
	}
	seen := map[string]bool{}
	for i, c := range list {
		if !IsCustomConnectionID(c.ID) || seen[c.ID] || strings.TrimSpace(c.Name) != c.Name || c.Name == "" || len(c.Name) > 120 || strings.ContainsAny(c.Name, "\r\n\x00") || !keyEnv.MatchString(c.KeyEnv) || (c.BillingMode != "" && c.BillingMode != "provider_ledger" && c.BillingMode != "response_usage") {
			return nil, fmt.Errorf("invalid channel connection at index %d", i)
		}
		if c.Adapter != "aicost" || c.BaseURL != AICostOrigin {
			return nil, fmt.Errorf("unsupported adapter or origin at channel index %d", i)
		}
		seen[c.ID] = true
	}
	return list, nil
}

func reservedID(id string) bool {
	switch id {
	case "aicost", "text", "image", "video", "aicost-text", "aicost-image", "aicost-video":
		return true
	}
	return false
}
