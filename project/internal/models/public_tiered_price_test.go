package models

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

const exampleTieredExpression = `(len <= 100000 ? tier("短档", p*2+c*10+cr*0.1+cc*0.5) : tier("long", p*20+c*100+cr*1+cc*5)) * (param("service_tier") == "priority" ? 2 : 1) * (param("service_tier") == "​priority" ? 3 : 1)`

func tieredTestRow(t *testing.T, scope, expression string, billing AICostBilling) publicModelRow {
	t.Helper()
	const model = "internal-model"
	spec, err := json.Marshal(map[string]any{
		"model_name": model, "model_type": "language", "quota_type": 0, "billing_mode": "tiered_expr", "billing_expr": expression,
		"supported_endpoint_types": []string{"openai"}, "enable_groups": []string{"admission", "cheaper", "fixed-override", "zero", "auto"},
		"group_ratios":       map[string]any{"cheaper": "0.5", "fixed-override": 0.1, "not-enabled": 0.01, "zero": 0, "auto": 0.02},
		"group_model_prices": map[string]any{"fixed-override": 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	if billing.Group == "" {
		billing.Group = "admission"
	}
	billing.QuotaPerUSD = 500000
	origin, err := json.Marshal(map[string]any{"scope": scope, "reference": PriceSource{
		Provider: "aicost", ModelID: model, Group: billing.Group, SnapshotID: reviewedOfferingUUID,
		Specification: spec, PriceMultiplier: "9", AICostBilling: &billing,
	}})
	if err != nil {
		t.Fatal(err)
	}
	return publicModelRow{
		unit: "tiered", upstreamModel: model, priceVersionRule: []byte(`{"unit":"tiered"}`), tieredSource: origin,
		constraints: []byte(`{"activation_max_output_tokens":4096,"aicost_billing":{"group":"` + billing.Group + `","quota_per_usd":500000}}`),
	}
}

func TestPublicTieredReferenceUsesEnabledGroupsAndLockedScenario(t *testing.T) {
	for _, tc := range []struct {
		name, scope, conversion, markup, group, want string
		groupMarkups                                 map[string]string
	}{
		{"modern RMB", "channel:default", "1", "20", "", "2.16", nil},
		{"historical conversion", AICostPrimaryScope, "7.2", "20", "", "15.552", nil},
		{"dedicated", AICostExitScope("text", "cheaper"), "1", "20", "cheaper", "2.16", nil},
		{"dedicated with unknown ratio", AICostExitScope("text", "admission"), "1", "20", "", "", nil},
		{"legacy locked group markup", AICostPrimaryScope, "1", "", "cheaper", "2.7", map[string]string{"cheaper": "50"}},
		{"missing conversion", AICostPrimaryScope, "", "20", "", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := tieredTestRow(t, tc.scope, exampleTieredExpression, AICostBilling{Group: tc.group, PointsPerUSD: tc.conversion, MarkupPercent: tc.markup, ChannelMarkups: tc.groupMarkups})
			got := publicTieredPriceEstimate(row)
			if tc.want == "" {
				if got != nil {
					t.Fatalf("unexpected estimate: %+v", got)
				}
				return
			}
			want := PublicTieredPriceEstimate{Points: tc.want, InputTokensPerRequest: 8000, OutputTokensPerRequest: 2000, Requests: 100}
			if got == nil || *got != want {
				t.Fatalf("got %+v, want %+v", got, want)
			}
		})
	}
}

func TestPublicTieredEstimateValidatesFullGrammar(t *testing.T) {
	for _, expr := range []string{
		exampleTieredExpression + `+p`,
		strings.Replace(exampleTieredExpression, `cc*5`, `cc*5+cc1h*1`, 1),
		strings.Replace(exampleTieredExpression, `p*2`, `p*2e3`, 1),
		strings.Replace(exampleTieredExpression, `p*2`, `p*02`, 1),
		strings.Replace(exampleTieredExpression, `c*100`, `c*1000000000000`, 1),
		strings.Replace(exampleTieredExpression, `cc*5`, `cc*5.0000000000001`, 1),
		strings.Replace(exampleTieredExpression, `"long"`, `"lo\u006eg"`, 1),
		strings.Replace(exampleTieredExpression, `"priority"`, `"default"`, 1),
		strings.Replace(exampleTieredExpression, `? 3 : 1`, `? 0 : 1`, 1),
		strings.Replace(exampleTieredExpression, `? 3 : 1`, `? 3 : 1.0`, 1),
		strings.Replace(exampleTieredExpression, `service_tier`, `unknown`, 1),
		strings.Replace(exampleTieredExpression, `short`, `long`, 1) + strings.Repeat(` * (param("service_tier") == "fast" ? 999999999999 : 1)`, 26),
		strings.Repeat(" ", 2048) + exampleTieredExpression,
	} {
		if _, ok := parseTieredLowerReference(expr); ok {
			t.Errorf("accepted unsupported expression %q", expr)
		}
	}
	if _, ok := parseTieredLowerReference("\r\n  " + exampleTieredExpression + "  \t"); !ok {
		t.Fatal("known expression and whitespace were rejected")
	}
}

func TestPublicTieredScenarioRespectsBoundaryAndPositivePoints(t *testing.T) {
	for _, tc := range []struct {
		expr         string
		wantRequests uint64
	}{
		{strings.Replace(exampleTieredExpression, `<= 100000`, `< 8000`, 1), 1000},
		{strings.Replace(exampleTieredExpression, `<= 100000`, `<= 8000`, 1), 100},
		{strings.Replace(exampleTieredExpression, `<= 100000`, `< 4`, 1), 0},
		{strings.Replace(exampleTieredExpression, `p*2+c*10`, `p*0+c*0`, 1), 0},
		{strings.Replace(exampleTieredExpression, `p*2+c*10`, `p*0.000000000001+c*0`, 1), 0},
	} {
		row := tieredTestRow(t, AICostPrimaryScope, tc.expr, AICostBilling{PointsPerUSD: "1", MarkupPercent: "0"})
		got := publicTieredPriceEstimate(row)
		if tc.wantRequests == 0 && got != nil || tc.wantRequests > 0 && (got == nil || got.Requests != tc.wantRequests) {
			t.Fatalf("expression %q: got %+v, want count %d", tc.expr, got, tc.wantRequests)
		}
	}
}

func TestPublicTieredEstimateDoesNotTrustAmbiguousBillingInputs(t *testing.T) {
	for _, change := range []func(*publicModelRow){
		func(row *publicModelRow) { row.upstreamModel = "different" },
		func(row *publicModelRow) {
			row.priceVersionRule = []byte(`{"unit":"tiered","billing_expr":"anything"}`)
		},
		func(row *publicModelRow) { row.constraints = []byte(`{"activation_max_output_tokens":4096}`) },
		func(row *publicModelRow) {
			row.constraints = []byte(strings.ReplaceAll(string(row.constraints), "500000", "100000"))
		},
	} {
		row := tieredTestRow(t, AICostPrimaryScope, exampleTieredExpression, AICostBilling{PointsPerUSD: "1", MarkupPercent: "0"})
		change(&row)
		if got := publicTieredPriceEstimate(row); got != nil {
			t.Fatalf("ambiguous provenance or dispatch constraints produced estimate: %+v", got)
		}
	}
}

func TestPublicTieredEstimateListAndDetailOnlyExposeStructuredProjection(t *testing.T) {
	for _, withVerifiedSource := range []bool{true, false} {
		row := tieredTestRow(t, "channel:default", exampleTieredExpression, AICostBilling{PointsPerUSD: "1", MarkupPercent: "20"})
		if !withVerifiedSource {
			row.tieredSource = nil
		}
		now := time.Now()
		const name = "public-model"
		mkRows := func() *reviewTestRows {
			return &reviewTestRows{rows: [][]any{{reviewedOfferingUUID, name, name, "", "text", []byte(`{"stream":true}`),
				row.unit, "billing_expr supplier info", "", row.priceVersionRule, now, row.constraints, false, "", row.upstreamModel, row.tieredSource, (*string)(nil)}}}
		}
		db := &publicPriceDB{activated: true, rows: mkRows()}
		store := NewPublicStore(db)
		list, err := store.ListPublic(t.Context(), "", nil, now)
		if err != nil || len(list) != 1 {
			t.Fatalf("list: %v, %v", list, err)
		}
		db.rows = mkRows()
		detail, err := store.DetailPublic(t.Context(), name, now)
		if err != nil {
			t.Fatal(err)
		}
		for _, model := range []PublicModel{list[0], detail} {
			raw, err := json.Marshal(model)
			if err != nil || hasSupplierCopy(string(raw)) || strings.Contains(string(raw), row.upstreamModel) || strings.Contains(string(raw), "max_points") {
				t.Fatalf("unexpected public JSON: %s, %v", raw, err)
			}
			const projection = `"tiered_estimate":{"points":"2.16","input_tokens_per_request":8000,"output_tokens_per_request":2000,"requests":100}`
			if withVerifiedSource != strings.Contains(string(raw), projection) || strings.Contains(string(raw), "tiered_estimate") != withVerifiedSource ||
				(strings.Contains(string(raw), TieredPublicRule) == withVerifiedSource) {
				t.Fatalf("incorrect structured estimate or fallback: %s", raw)
			}
		}
		for _, fragment := range []string{"to_jsonb(p)->>'verified_channel_scope'=a.credential_scope", "to_jsonb(p)->>'verified_channel_scope'=r.credential_scope", "JOIN public.price_versions p ON p.id=a.price_version_id"} {
			if !strings.Contains(db.query, fragment) || strings.Contains(db.query, "upstream_catalog_snapshots") {
				t.Fatalf("estimate query did not pin the verified price source: %s", db.query)
			}
		}
	}
}
