package models

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestImportSnapshotAndDiff(t *testing.T) {
	now := time.Now()
	a, err := ImportSnapshot([]byte(`{"catalog_version":"digest-not-time","models":[{"id":"m1","quota_type":0,"model_price":"0","billing_expr":"tier"}]}`), "scope-1", now)
	if err != nil {
		t.Fatal(err)
	}
	if a.CatalogVersion != "digest-not-time" || a.SHA256 == "" || len(a.Models) != 1 {
		t.Fatalf("wrong snapshot: %+v", a)
	}
	b, err := ImportSnapshot([]byte(`{"catalog_version":"other","models":[{"id":"m2","quota_type":1}]}`), "scope-1", now)
	if err != nil {
		t.Fatal(err)
	}
	got := Diff(a, b)
	if len(got) != 2 || got[0] != (Change{"m1", "missing_from_snapshot"}) || got[1] != (Change{"m2", "added"}) {
		t.Fatalf("wrong changes: %+v", got)
	}
	for _, body := range []string{
		`{"models":[{"id":"m"},{"id":"m"}]}`,
		`{"models":[{"id":"m","secret":"x"}]}`,
		`{"models":["m"]}`,
		`{"models":[{"id":"m"}]}{"bad":true}`,
		`{"models":[]}`,
		`null`,
	} {
		if _, err := ImportSnapshot([]byte(body), "scope-1", now); err == nil {
			t.Fatalf("accepted unsafe catalog: %s", body)
		}
	}
	if _, err := ImportSnapshot(make([]byte, MaxCatalogBytes+1), "scope", now); err == nil {
		t.Fatal("accepted oversized catalog")
	}
	if _, err := ImportSnapshot([]byte(`{"models":[{"id":"m"}]}`), "token with spaces", now); err == nil {
		t.Fatal("accepted bad scope")
	}
}

func approved(now time.Time) Offering {
	return Offering{ID: reviewedOfferingUUID, PublicModelID: "public-1", UpstreamModelID: "upstream-secret-model", CredentialScope: "internal-group", DisplayName: "Public Model", Status: "published", PublishedAt: now.Add(-time.Hour), SourceSnapshotID: "snapshot", SourceReviewed: true, PublicCopyReviewed: true, UpstreamVisible: true,
		Capabilities: []Capability{{Kind: "text", Endpoint: "chat", PublicParameters: map[string]any{"max_tokens": map[string]any{"maximum": 1024}}, AdapterReviewed: true, ContractPassed: true, TestedAt: now.Add(-time.Hour)}},
		Pricing:      Pricing{VersionID: "v1", Unit: "token", PublicRule: "按公开输入/输出用量计费", MaxPoints: "1.000001", EffectiveAt: now.Add(-time.Hour), ConversionVerified: true, UpperBoundVerified: true, PublicCopyReviewed: true},
		Evidence:     []TestEvidence{{UpstreamRequestID: "req-verified", CredentialScope: "internal-group", UpstreamModelID: "upstream-secret-model", Endpoint: "chat", UsageReconciled: true, ResultVerified: true, TestedAt: now}}}
}

func TestPublicationAndPublicProjection(t *testing.T) {
	now := time.Now()
	m := approved(now)
	if got := PublicationFailures(m, now); len(got) != 0 {
		t.Fatalf("approved rejected: %v", got)
	}
	if len(PublicList([]Offering{m}, "key", nil, now)) != 0 {
		t.Fatal("key without grant got models")
	}
	out := PublicList([]Offering{m}, "key", map[string]bool{reviewedOfferingUUID: true}, now)
	if len(out) != 1 {
		t.Fatalf("expected one model, got %v", out)
	}
	if out[0].ID != "public-1" || out[0].OfferingID != reviewedOfferingUUID {
		t.Fatalf("public identity and offering UUID were not preserved: %#v", out[0])
	}
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"upstream-secret-model", "internal-group", "snapshot", "ConversionVerified", "Endpoint"} {
		if strings.Contains(string(b), secret) {
			t.Fatalf("private data leaked: %s", b)
		}
	}
	if !strings.Contains(string(b), `"offering_id":"`+reviewedOfferingUUID+`"`) {
		t.Fatalf("offering UUID absent from public JSON: %s", b)
	}
	m.Capabilities[0].PublicParameters["max_tokens"].(map[string]any)["maximum"] = 1
	if out[0].Parameters["max_tokens"].(map[string]any)["maximum"] != float64(1024) {
		t.Fatal("returned public parameters alias internal map")
	}
}

func TestFailClosedPublication(t *testing.T) {
	now := time.Now()
	cases := map[string]func(*Offering){
		"no test":          func(m *Offering) { m.Capabilities[0].ContractPassed = false },
		"no evidence":      func(m *Offering) { m.Evidence = nil },
		"wrong scope":      func(m *Offering) { m.Evidence[0].CredentialScope = "other" },
		"no public review": func(m *Offering) { m.PublicCopyReviewed = false },
		"no bound":         func(m *Offering) { m.Pricing.UpperBoundVerified = false },
		"bad points":       func(m *Offering) { m.Pricing.MaxPoints = "1.0000001" },
		"no source review": func(m *Offering) { m.SourceReviewed = false },
		"not visible":      func(m *Offering) { m.UpstreamVisible = false },
		"raw token":        func(m *Offering) { m.Capabilities[0].PublicParameters["api_key"] = "secret" },
		"expired price":    func(m *Offering) { old := now.Add(-time.Minute); m.Pricing.RetiredAt = &old },
		"draft":            func(m *Offering) { m.Status = "draft" },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			m := approved(now)
			change(&m)
			if len(PublicList([]Offering{m}, "", nil, now)) != 0 {
				t.Fatal("published unqualified offering")
			}
		})
	}
}

func TestPublicListValidatesCopyAndNestedParameters(t *testing.T) {
	now := time.Now()
	valid := approved(now)
	valid.DisplayName = "中文模型"
	valid.Description = "支持中文描述"
	valid.Capabilities[0].PublicParameters = map[string]any{"options": []any{map[string]any{"value": "text-generation", "label": "快速"}}}
	if got := PublicList([]Offering{valid}, "", nil, now); len(got) != 1 {
		t.Fatalf("safe Chinese copy rejected: %#v", got)
	}
	for _, tc := range []struct {
		name   string
		change func(*Offering)
	}{
		{"nested bearer", func(m *Offering) { m.Capabilities[0].PublicParameters = map[string]any{"safe": []any{"Bearer token"}} }},
		{"nested secret", func(m *Offering) {
			m.Capabilities[0].PublicParameters = map[string]any{"safe": map[string]any{"label": "ads_sk_private"}}
		}},
		{"nested URL", func(m *Offering) {
			m.Capabilities[0].PublicParameters = map[string]any{"safe": []any{"https://private.example"}}
		}},
		{"description", func(m *Offering) { m.Description = "Bearer private" }},
		{"rule", func(m *Offering) { m.Pricing.PublicRule = "sk-private" }},
		{"control", func(m *Offering) { m.DisplayName = "name\nprivate" }},
		{"oversize", func(m *Offering) { m.Description = strings.Repeat("x", 4097) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := valid
			m.Capabilities = append([]Capability(nil), valid.Capabilities...)
			tc.change(&m)
			if got := PublicList([]Offering{m}, "", nil, now); len(got) != 0 {
				t.Fatalf("unsafe copy published: %#v", got)
			}
		})
	}
}
