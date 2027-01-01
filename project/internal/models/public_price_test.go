package models

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestHistoricAliasIsHiddenFromDiscoveryButRemainsAvailableByExplicitID(t *testing.T) {
	const realID, alias = "example", "example-gemini"
	makeRow := func(id string, hidden bool) []any {
		return []any{reviewedOfferingUUID, id, id, "", "text", []byte(`{"stream":true}`), "token", "按实际用量结算", "", []byte(`{}`), time.Now(), []byte(`{"text_wire_protocol":"gemini_generate_content","activation_max_output_tokens":4096}`), hidden, "", "example-upstream", []byte(nil), (*string)(nil)}
	}
	db := &publicPriceDB{activated: true}
	store := NewPublicStore(db)
	allowed := map[string]bool{reviewedOfferingUUID: true}
	db.rows = &reviewTestRows{rows: [][]any{makeRow(realID, false), makeRow(alias, true)}}
	items, err := store.ListPublic(t.Context(), "key", allowed, time.Now())
	if err != nil || len(items) != 1 || items[0].ID != realID || items[0].MaxOutputTokens != 0 {
		t.Fatalf("discovery includes alias: %+v, %v", items, err)
	}
	db.rows = &reviewTestRows{rows: [][]any{makeRow(alias, true)}}
	item, err := store.FindPublic(t.Context(), "key", allowed, time.Now(), alias)
	if err != nil || item.ID != alias || len(item.API) != 3 || item.API[0].Mode != "text_subset" {
		t.Fatalf("explicit authorized lookup lost alias: %+v, %v", item, err)
	}
	if _, err := store.FindPublic(t.Context(), "key", nil, time.Now(), alias); !errors.Is(err, ErrPublicModelNotFound) {
		t.Fatalf("alias found without permission: %v", err)
	}
}

type publicPriceDB struct {
	activated bool
	rows      *reviewTestRows
	query     string
}

func (db *publicPriceDB) QueryRow(_ context.Context, query string, _ ...any) pgx.Row {
	if query == currentConfigurationAvailabilityQuery {
		return availabilityRow{available: false}
	}
	return availabilityRow{available: query != activationAvailabilityQuery || db.activated}
}

func (db *publicPriceDB) Query(_ context.Context, query string, _ ...any) (pgx.Rows, error) {
	db.query = query
	return db.rows, nil
}

func TestPublicCatalogProjectsPinnedPriceWithoutSupplierDetails(t *testing.T) {
	for _, activated := range []bool{false, true} {
		db := &publicPriceDB{activated: activated, rows: &reviewTestRows{rows: [][]any{{
			reviewedOfferingUUID, "public-text", "a.i.cost Text", "来自 AICOST 渠道，支持长文摘要；成本 0.3 元\n说明 https://example.test/private", "text",
			[]byte(`{"details":{"notice":"supplier billing rates"}}`), "token", "上游账单公式：group_ratios", "9.999999",
			[]byte(`{"unit":"token","per_1000000_uncached_input":"0.001","per_1000000_output":"123450.678","per_1000000_cache_read":"0"}`),
			time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC), []byte(`{"text_wire_protocol":"anthropic_messages"}`), false, "Claude.Color", "claude-private", []byte(nil), (*string)(nil),
		}}}}
		items, err := NewPublicStore(db).ListPublic(context.Background(), "platform-key", map[string]bool{reviewedOfferingUUID: true}, time.Now())
		if err != nil || len(items) != 1 {
			t.Fatalf("activated=%v models=%+v err=%v", activated, items, err)
		}
		wantPrice := "每 100 万 Token 参考积分：未缓存输入 0.001，输出 123450.678，缓存读取 0；按实际用量结算"
		if items[0].ID != "public-text" || items[0].OfferingID != reviewedOfferingUUID || items[0].Description != "支持长文摘要" || items[0].Price.Rule != wantPrice || items[0].Price.MaxPoints != "9.999999" {
			t.Fatalf("unexpected public identity or price: %+v", items[0])
		}
		if items[0].PublishedAt.IsZero() || items[0].Icon != "Claude.Color" || len(items[0].API) != 2 || items[0].API[1].Mode != "native" {
			t.Fatalf("did not project locked protocol and creation time: %+v", items[0])
		}
		encoded, err := json.Marshal(items[0])
		if err != nil || hasSupplierCopy(string(encoded)) || strings.Contains(string(encoded), "pricing_rule") || strings.Contains(string(encoded), "缓存写入") {
			t.Fatalf("unexpected public JSON: %s (%v)", encoded, err)
		}
		if !strings.Contains(db.query, "COALESCE(o.public_description,'')") || strings.Contains(db.query, "s.payload") ||
			!strings.Contains(db.query, currentRuleSQL) || strings.Contains(db.query, "UNION ALL") {
			t.Fatalf("public read used unexpected price source: %s", db.query)
		}
	}
}

func TestUnsafeDescriptionDoesNotHideOtherwiseCallableModel(t *testing.T) {
	for _, raw := range []string{strings.Repeat("说明", 1000), "Bearer secret-token", "https://private.example"} {
		model, ok := reviewedPublicModel(reviewedOfferingUUID, "model", "Model", raw, "text", []byte(`{"stream":true}`), "token", "按实际用量结算", "")
		if !ok || model.Description != "" {
			t.Fatalf("optional description changed catalog eligibility or exposed unsafe text: %+v", model)
		}
	}
}

func TestOperatorDescriptionInPublicListAndDetail(t *testing.T) {
	written, blank, unsafe := "适合长文摘要。\n也可以解释代码。", "", "Bearer example"
	for _, tc := range []struct {
		value *string
		want  string
	}{{nil, "原模型说明"}, {&written, written}, {&blank, ""}, {&unsafe, ""}} {
		makeRows := func() *reviewTestRows {
			return &reviewTestRows{rows: [][]any{{reviewedOfferingUUID, "model", "Model", "原模型说明", "text",
				[]byte(`{"stream":true}`), "token", "按实际用量结算", "", []byte(`{}`), time.Now(), []byte(`{}`), false, "", "model", []byte(nil), tc.value}}}
		}
		db := &publicPriceDB{activated: true, rows: makeRows()}
		store := NewPublicStore(db)
		items, err := store.ListPublic(t.Context(), "", nil, time.Now())
		if err != nil || len(items) != 1 || items[0].Description != tc.want || strings.Count(db.query, "operator_public_description") != 1 {
			t.Fatalf("list should show %q: %+v %v", tc.want, items, err)
		}
		db.rows = makeRows()
		item, err := store.FindPublic(t.Context(), "", nil, time.Now(), "model")
		if err != nil || item.Description != tc.want {
			t.Fatalf("detail should show %q: %+v %v", tc.want, item, err)
		}
	}
}

func TestPublicModesRequireExplicitReferenceImageCapability(t *testing.T) {
	for _, tc := range []struct{ params, expected string }{
		{`{"reference_image":true}`, "text_to_video,image_to_video"},
		{`{"reference_image":"true"}`, "text_to_video"},
		{`{"reference_image":false}`, "text_to_video"},
	} {
		model, ok := reviewedPublicModel(reviewedOfferingUUID, "model", "Model", "", "video_generation", []byte(tc.params), "second", "按秒计费", "10")
		if !ok || strings.Join(model.Modes, ",") != tc.expected {
			t.Fatalf("expected %s for %s, got %+v", tc.expected, tc.params, model)
		}
	}
}

func TestPublicCatalogPriceDoesNotGuessAmounts(t *testing.T) {
	for _, tc := range []struct{ unit, rule, expected string }{
		{"tiered", `{"unit":"tiered","billing_expr":"tier(large, p*0.4)"}`, TieredPublicRule},
		{"token", `{"unit":"token","per_1000000_output":"2000","per_1000000_output":"1000"}`, TieredPublicRule},
		{"token", `{"unit":"token","per_1000000_uncached_input":"","per_1000000_cache_read":"-1"}`, TieredPublicRule},
		{"token", `{"unit":"token","per_1000000_cache_write":"0.003"}`, TieredPublicRule},
		{"token", `{"unit":"token","per_1000000_input":"0.104","per_1000000_output":"0.5200000052"}`, "每 100 万 Token 参考积分：未缓存输入 0.104，输出 0.5200000052；按实际用量结算"},
		{"token", `{"unit":"token","per_1000000_input":"0.104","per_1000000_output":"0.52","per_1000000_cache_write":"0"}`, TieredPublicRule},
		{"second", `{"unit":"second","per_second":"0.010101"}`, "约 0.010101 积分 / 秒；按实际用量结算"},
		{"request", `{"unit":"request","per_request":"x*3"}`, TieredPublicRule},
	} {
		got := publicCatalogPrice(PublicPrice{Unit: tc.unit, Rule: "private tier formula"}, []byte(tc.rule))
		if got.Rule != tc.expected {
			t.Errorf("rule=%s: got %q; want %q", tc.rule, got.Rule, tc.expected)
		}
	}
}

func TestPublicCatalogUnitPriceRange(t *testing.T) {
	for _, tc := range []struct{ unit, rule, low, high string }{
		{"second", `{"unit":"second","per_second":"0.010101"}`, "0.010101", "0.010101"},
		{"token", `{"unit":"token","per_1000000_input":"0.1","per_1000000_output":"0.5"}`, "", ""},
		{"request", `{"unit":"request","per_request":"invalid"}`, "", ""},
	} {
		price := publicCatalogPrice(PublicPrice{Unit: tc.unit}, []byte(tc.rule))
		if price.MinPrice != tc.low || price.MaxPrice != tc.high {
			t.Errorf("range for %s = %q–%q, want %q–%q", tc.rule, price.MinPrice, price.MaxPrice, tc.low, tc.high)
		}
	}
}

func TestPublicCatalogUsesPublishedMarkupExactlyOnce(t *testing.T) {
	spec := []byte(`{"model_name":"image","model_type":"image","quota_type":1,"enable_groups":["g"],"group_model_prices":{"g":0.5}}`)
	billing := AICostBilling{MarkupPercent: "20"}
	rule, _, err := billing.lowestPricingRule(spec, "1")
	if err != nil {
		t.Fatal(err)
	}
	pinned, err := json.Marshal(rule)
	if err != nil {
		t.Fatal(err)
	}
	rows := &reviewTestRows{rows: [][]any{{
		reviewedOfferingUUID, "public-image", "Image", "", "image_generation", []byte(`{"n":1}`),
		"request", "按次计费", "50", pinned, time.Now(), []byte(`{}`), false, "", "image", []byte(nil), (*string)(nil),
	}}}
	items, err := NewPublicStore(&publicPriceDB{activated: true, rows: rows}).ListPublic(t.Context(), "", nil, time.Now())
	if err != nil || len(items) != 1 || items[0].Price.Rule != "约 0.600000 积分 / 次；按实际用量结算" {
		t.Fatalf("catalog should show the 6-point marked-up unit price, not cost or the accounting cap: %+v (%v)", items, err)
	}
}

func TestPublicVideoCatalogUsesSavedPlatformRateNotLegacySchedule(t *testing.T) {
	for _, tc := range []struct{ name, resolutions, rates, markup, hold, want string }{
		{"multiple enabled tiers", `["1080p","720p","768p"]`, `{"720p":"0.0308","768p":"0.0555","1080p":"0.1048"}`, "12.5", "0.1179", "0.03465"},
		{"single enabled tier and exact small markup", `["768p"]`, `{"768p":"0.0555"}`, "0.000001", "0.055501", "0.055500000555"},
		{"unapproved extra tier", `["768p","1080p"]`, `{"480p":"0.001","768p":"0.0555","1080p":"0.1048"}`, "12.5", "0.1179", ""},
		{"incomplete schedule", `["768p","1080p"]`, `{"1080p":"0.1048"}`, "12.5", "0.1179", ""},
		{"empty schedule", `["768p"]`, `null`, "12.5", "0.1179", ""},
		{"stale hold", `["768p","1080p"]`, `{"768p":"0.0555","1080p":"0.1048"}`, "12.5", "0.1048", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			constraints := []byte(`{"xiaoxiao_statement_billing":true,"platform_video_prompt":"required",` +
				`"quote_contract":{"fixed_maximum":5,"platform_maximum":5,"request_seconds":true,` +
				`"parameters":{"count":{"minimum":5,"maximum":5},"resolution":{"values":` + tc.resolutions + `}}},` +
				`"xiaoxiao_video_quote_rates":{"rates":` + tc.rates + `,"markup_percent":"` + tc.markup + `"}}`)
			pinned := []byte(`{"unit":"second","per_second":"` + tc.hold + `"}`)
			makeRows := func() *reviewTestRows {
				return &reviewTestRows{rows: [][]any{{reviewedOfferingUUID, "model", "Video", "", "video_generation",
					[]byte(`{"prompt":"text","resolution":` + tc.resolutions + `}`), "second", "按所选分辨率估算", "1", pinned, time.Now(),
					constraints, false, "", "model", []byte(nil), (*string)(nil)}}}
			}
			db := &publicPriceDB{activated: true, rows: makeRows()}
			store := NewPublicStore(db)
			items, err := store.ListPublic(t.Context(), "", nil, time.Now())
			if err != nil || len(items) != 1 {
				t.Fatalf("list: %+v (%v)", items, err)
			}
			db.rows = makeRows()
			details, err := store.DetailPublic(t.Context(), "model", time.Now())
			if err != nil || details.Price != items[0].Price {
				t.Fatalf("detail price differs from list: %+v (%v)", details.Price, err)
			}
			want := xiaoxiaoStatementDisplay + "约 " + tc.hold + " 积分 / 秒"
			if got := details.Price; got.Rule != want || got.Unit != "second" || !got.Provisional || got.MaxPoints != "" {
				t.Fatalf("price = %+v; want %q, provisional without accounting ceiling", got, want)
			}
			encoded, err := json.Marshal(details.Price)
			if err != nil || strings.Contains(string(encoded), "markup_percent") || hasSupplierCopy(string(encoded)) {
				t.Fatalf("unexpected public price JSON: %s (%v)", encoded, err)
			}
		})
	}
}
