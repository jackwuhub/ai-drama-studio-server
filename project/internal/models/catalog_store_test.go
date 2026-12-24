package models

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/videoduration"
	"github.com/jackc/pgx/v5"
)

const testCatalogOperatorID = "00000000-0000-4000-8000-000000000001"
const testCatalogSnapshotID = "00000000-0000-4000-8000-000000000002"

type mockCatalogRepository struct {
	insertID         string
	deduplicatedID   string
	insertedSnapshot Snapshot
	snapshotPair     catalogSnapshotPair
	storedChanges    []CatalogModelChange
	pairReads        int
	acknowledgedID   string
	insertErr        error
	summaries        []CatalogSummary
	summaryErr       error
	payload          []byte
	payloadErr       error
	authorizeErr     error
	authorizedID     string
	listLimit        int
	scope            string
	payloadID        string
	authorizeCalls   int
	savedInput       PriceDraftInput
	savedSource      PriceSource
	draft            PriceDraft
	draftErr         error
	descriptionID    string
	description      string
}

func (m *mockCatalogRepository) setOfferingPublicDescription(_ context.Context, id, description string) error {
	m.descriptionID, m.description = id, description
	return nil
}

func TestSetOperatorOfferingPublicDescription(t *testing.T) {
	repo := &mockCatalogRepository{}
	store := CatalogStore{repository: repo}
	id := testCatalogSnapshotID
	want := "适合长文摘要。\n也可以解释代码。"
	got, err := store.SetOperatorOfferingPublicDescription(t.Context(), testCatalogOperatorID, id, "  适合长文摘要。\r\n也可以解释代码。  ")
	if err != nil || got != want || repo.description != want || repo.descriptionID != id {
		t.Fatalf("description not saved as written: %q %v", got, err)
	}
	for _, invalid := range []string{strings.Repeat("文", 1001), "Bearer example", "上游供应商", "参见 https://example.test", "不可\x00见"} {
		if _, err := store.SetOperatorOfferingPublicDescription(t.Context(), testCatalogOperatorID, id, invalid); !errors.Is(err, ErrCatalogInput) || repo.description != want {
			t.Fatalf("invalid description was not rejected: %v", err)
		}
	}
	repo.authorizeErr = ErrCatalogForbidden
	if _, err := store.SetOperatorOfferingPublicDescription(t.Context(), testCatalogOperatorID, id, ""); !errors.Is(err, ErrCatalogForbidden) || repo.description != want {
		t.Fatalf("unauthorized update not rejected: %v", err)
	}
	repo.authorizeErr = nil
	if got, err := store.SetOperatorOfferingPublicDescription(t.Context(), testCatalogOperatorID, id, " \n "); err != nil || got != "" || repo.description != "" {
		t.Fatalf("description was not cleared: %q %v", got, err)
	}
}

func (m *mockCatalogRepository) listOfferings(context.Context, time.Time) ([]OperatorOffering, error) {
	return nil, nil
}

func (m *mockCatalogRepository) setOfferingEnabled(context.Context, string, string, bool, func(context.Context, string, string) error) error {
	return nil
}

func (m *mockCatalogRepository) snapshotScope(context.Context, string) (string, error) {
	if m.scope != "" {
		return m.scope, nil
	}
	return AICostPrimaryScope, nil
}

func TestOperatorXiaoxiaoCatalogRejectsRetiredSnapshotBeforeReadingPayload(t *testing.T) {
	repo := &mockCatalogRepository{scope: AICostPrimaryScope}
	store := CatalogStore{repository: repo}
	_, err := store.OperatorXiaoxiaoModelGroups(t.Context(), testCatalogOperatorID, testCatalogSnapshotID)
	if !errors.Is(err, ErrCatalogNotFound) || repo.payloadID != "" || repo.authorizeCalls != 1 {
		t.Fatalf("retired snapshot reached catalog reader: err=%v payload=%q auth=%d", err, repo.payloadID, repo.authorizeCalls)
	}
}

func (m *mockCatalogRepository) savePriceDraft(_ context.Context, _ string, publicModelID string, input PriceDraftInput, source PriceSource) (PriceDraft, error) {
	m.savedInput, m.savedSource = input, source
	m.draft = PriceDraft{PublicModelID: publicModelID, DisplayName: input.DisplayName, Version: input.ExpectedVersion + 1, Rule: input.Rule, Source: source}
	return m.draft, m.draftErr
}

func (m *mockCatalogRepository) priceDraft(_ context.Context, _ string) (PriceDraft, error) {
	return m.draft, m.draftErr
}

func (m *mockCatalogRepository) insertSnapshot(_ context.Context, id string, snapshot Snapshot) (string, error) {
	m.insertID, m.insertedSnapshot = id, snapshot
	if m.deduplicatedID != "" {
		return m.deduplicatedID, m.insertErr
	}
	return id, m.insertErr
}
func (m *mockCatalogRepository) listOperatorSummaries(_ context.Context, limit int) ([]CatalogSummary, error) {
	m.listLimit = limit
	return m.summaries, m.summaryErr
}
func (m *mockCatalogRepository) operatorPayload(_ context.Context, id string) ([]byte, error) {
	m.payloadID = id
	return m.payload, m.payloadErr
}
func (m *mockCatalogRepository) authorizeOperator(_ context.Context, id string) error {
	m.authorizeCalls++
	m.authorizedID = id
	return m.authorizeErr
}

func (m *mockCatalogRepository) catalogChanges(context.Context) (CatalogChanges, error) {
	m.pairReads++
	if m.storedChanges != nil {
		return CatalogChanges{Changes: append([]CatalogModelChange(nil), m.storedChanges...)}, nil
	}
	return changesFromSnapshotPair(m.snapshotPair)
}

func (m *mockCatalogRepository) acknowledgeCatalogChange(_ context.Context, _, id string) error {
	m.acknowledgedID = id
	return nil
}

func TestOperatorCatalogChanges(t *testing.T) {
	current, previous := testCatalogSnapshotID, "00000000-0000-4000-8000-000000000003"
	repo := &mockCatalogRepository{authorizeErr: ErrCatalogForbidden}
	store := CatalogStore{repository: repo}
	ctx := context.Background()
	if _, err := store.OperatorCatalogChanges(ctx, testCatalogOperatorID); !errors.Is(err, ErrCatalogForbidden) || repo.pairReads != 0 {
		t.Fatalf("unauthorized read: %v", err)
	}
	repo.authorizeErr = nil
	assertJSON := func(want string) {
		t.Helper()
		got, err := store.OperatorCatalogChanges(ctx, testCatalogOperatorID)
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(got)
		if err != nil || string(encoded) != want {
			t.Fatalf("changes = %s, error = %v; want %s", encoded, err, want)
		}
	}
	assertJSON(`{"current_snapshot_id":null,"previous_snapshot_id":null,"changes":[]}`)
	repo.snapshotPair.currentID = &current
	assertJSON(`{"current_snapshot_id":"` + current + `","previous_snapshot_id":null,"changes":[]}`)
	repo.snapshotPair.previousID = &previous
	repo.snapshotPair.previousPayload = []byte(`{"data":{"models":[{"model_name":"z"},{"model_name":"m","quota_type":0,"model_price":0.12345678901234567891,"enable_groups":["old"],"model_ratio":1,"unknown":{"b":2,"a":1}}]}}`)
	repo.snapshotPair.currentPayload = []byte(`{"data":{"models":[{"model_name":"m","quota_type":1,"model_price":0.12345678901234567892,"enable_groups":["new"],"model_ratio":2,"unknown":{"a":1.0,"b":2},"new_spec":true},{"model_name":"a"}]}}`)
	assertJSON(`{"current_snapshot_id":"` + current + `","previous_snapshot_id":"` + previous + `","changes":[` +
		`{"kind":"added","model_id":"a","fields":[{"field":"model_name","before":null,"after":"a"}]},` +
		`{"kind":"changed","model_id":"m","fields":[{"field":"enable_groups","before":["old"],"after":["new"]},{"field":"model_price","before":0.12345678901234567891,"after":0.12345678901234567892},{"field":"model_ratio","before":1,"after":2},{"field":"new_spec","before":null,"after":true},{"field":"quota_type","before":0,"after":1}]}]}`)
}

func TestCatalogAdditionPreservesOriginalAndCurrentRates(t *testing.T) {
	spec := func(value string) json.RawMessage {
		return json.RawMessage(`{"model_name":"sample","model_type":"image","quota_type":1,"enable_groups":["main","default"],"group_ratios":{"main":1},"model_price":` + value + `}`)
	}
	for _, tc := range []struct{ price, current string }{{"0.02", "0.02"}, {"0.0100", ""}} {
		t.Run(tc.price, func(t *testing.T) {
			repo := &mockCatalogRepository{storedChanges: []CatalogModelChange{{Kind: "added", ModelID: "sample", afterSpec: spec("0.01"), currentSpec: spec(tc.price)}}}
			out, err := (CatalogStore{repository: repo}).OperatorCatalogChanges(context.Background(), testCatalogOperatorID)
			if err != nil || len(out.Changes) != 1 {
				t.Fatalf("catalog changes: %+v, %v", out, err)
			}
			change := out.Changes[0]
			if change.BeforePricing != nil || change.AfterPricing == nil || len(change.AfterPricing.ChannelPrices) != 1 ||
				change.AfterPricing.ChannelPrices[0].USDRates["per_request"] != "0.01" {
				t.Fatalf("unexpected original price: %+v", change)
			}
			if tc.current == "" {
				if change.CurrentPricing != nil {
					t.Fatal("unchanged price generated an additional comparison")
				}
				return
			}
			if change.CurrentPricing == nil || len(change.CurrentPricing.ChannelPrices) != 1 ||
				change.CurrentPricing.ChannelPrices[0].USDRates["per_request"] != tc.current {
				t.Fatalf("unexpected current price: %+v", change.CurrentPricing)
			}
		})
	}
}

func TestAcknowledgeOperatorCatalogChange(t *testing.T) {
	repo := &mockCatalogRepository{authorizeErr: ErrCatalogForbidden}
	store := CatalogStore{repository: repo}
	ctx := context.Background()
	if err := store.AcknowledgeOperatorCatalogChange(ctx, testCatalogOperatorID, testCatalogSnapshotID); !errors.Is(err, ErrCatalogForbidden) || repo.acknowledgedID != "" {
		t.Fatalf("unauthorized acknowledgment: %v", err)
	}
	repo.authorizeErr = nil
	if err := store.AcknowledgeOperatorCatalogChange(ctx, testCatalogOperatorID, testCatalogSnapshotID); err != nil || repo.acknowledgedID != testCatalogSnapshotID {
		t.Fatalf("acknowledgment: %v, stored id %q", err, repo.acknowledgedID)
	}
}

func TestOperatorModelGroups(t *testing.T) {
	repo := &mockCatalogRepository{payload: []byte(`{"data":{"catalog_version":"v2","models":[
		{"model_name":"z-text","model_type":"language","quota_type":0},
		{"model_name":"v","model_type":"video","quota_type":1,"video_billing_unit":"second"},
		{"model_name":"i","model_type":"image","quota_type":1,"billing_expr":{"tier":1}},
		{"model_name":"a-text","model_type":"language","quota_type":1},
		{"model_name":"other","model_type":"audio"}
	]}}`)}
	got, err := (CatalogStore{repository: repo}).OperatorModelGroups(context.Background(), testCatalogOperatorID, testCatalogSnapshotID)
	if err != nil || got.SnapshotID != testCatalogSnapshotID || got.CatalogVersion != "v2" ||
		len(got.Text) != 2 || len(got.Video) != 1 || len(got.Image) != 1 || got.Unclassified != 1 {
		t.Fatalf("unexpected groups: %+v %v", got, err)
	}
	if got.Text[0].ID != "a-text" || got.Text[0].BillingUnit != pricing.Request || got.Text[1].BillingUnit != pricing.Token ||
		got.Video[0].BillingUnit != pricing.Second || got.Image[0].BillingUnit != "" ||
		!strings.Contains(string(got.Image[0].Upstream), `"tier":1`) || repo.authorizedID != testCatalogOperatorID {
		t.Fatalf("unexpected grouped billing data: %+v", got)
	}
}

func TestOperatorPriceDraftPreservesSnapshotSpecification(t *testing.T) {
	const spec = `{"model_name":"v","model_type":"video","quota_type":1,"video_billing_unit":"second","enable_groups":["standard"],"group_model_prices":{"standard":0.42},"parameters":{"resolution":"720p"}}`
	repo := &mockCatalogRepository{payload: []byte(`{"data":{"catalog_version":"v2","models":[` + spec + `]}}`)}
	store := CatalogStore{repository: repo}
	ctx := context.Background()
	input := PriceDraftInput{SnapshotID: testCatalogSnapshotID, ModelID: "v", Group: "standard", DisplayName: "Video",
		Capability: "video_generation", Rule: pricing.Rule{Unit: pricing.Second, PerSecond: "1.123456"}}
	for _, tc := range []struct {
		name   string
		change func(*PriceDraftInput)
		want   error
	}{
		{"precision", func(i *PriceDraftInput) { i.Rule.PerSecond = "1.1234567" }, ErrCatalogInput},
		{"group", func(i *PriceDraftInput) { i.Group = "other" }, ErrCatalogInput},
		{"capability", func(i *PriceDraftInput) { i.Capability = "text" }, ErrCatalogInput},
		{"unit", func(i *PriceDraftInput) { i.Rule = pricing.Rule{Unit: pricing.Request, PerRequest: "1"} }, ErrCatalogInput},
		{"model", func(i *PriceDraftInput) { i.ModelID = "missing" }, ErrCatalogNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := input
			tc.change(&bad)
			if _, err := store.SaveOperatorPriceDraft(ctx, testCatalogOperatorID, bad.ModelID, bad); !errors.Is(err, tc.want) || repo.savedSource.Provider != "" {
				t.Fatalf("invalid draft reached storage or returned the wrong error: %v", err)
			}
		})
	}
	repo.authorizeErr = ErrCatalogForbidden
	if _, err := store.SaveOperatorPriceDraft(ctx, testCatalogOperatorID, "v", input); !errors.Is(err, ErrCatalogForbidden) || repo.savedSource.Provider != "" {
		t.Fatalf("unauthorized write: %v", err)
	}
	repo.authorizeErr = nil
	saved, err := store.SaveOperatorPriceDraft(ctx, testCatalogOperatorID, "v", input)
	wantInput := input
	wantInput.DisplayName = "v"
	if err != nil || repo.savedInput != wantInput || saved.DisplayName != "v" || saved.Version != 1 || saved.Rule != input.Rule ||
		saved.Source.Provider != "aicost" || saved.Source.SnapshotID != testCatalogSnapshotID || saved.Source.CatalogVersion != "v2" ||
		saved.Source.ModelID != "v" || saved.Source.Group != "standard" || string(saved.Source.Specification) != spec {
		t.Fatalf("unexpected saved draft: %+v %v", saved, err)
	}
	got, err := store.OperatorPriceDraft(ctx, testCatalogOperatorID, "v")
	if err != nil || got.PublicModelID != "v" || got.Rule != input.Rule || string(got.Source.Specification) != spec {
		t.Fatalf("unexpected read-back: %+v %v", got, err)
	}
	repo.authorizeErr = ErrCatalogForbidden
	if _, err := store.OperatorPriceDraft(ctx, testCatalogOperatorID, "v"); !errors.Is(err, ErrCatalogForbidden) {
		t.Fatalf("unauthorized read: %v", err)
	}
}

func TestOperatorAICostPriceDraftDerivesExactRule(t *testing.T) {
	for _, tc := range []struct {
		model, capability, spec string
		rule                    pricing.Rule
	}{
		{"text", "text", aicostTextPricingSpec + `,"cache_ratio":0.25,"create_cache_ratio":1.25}`,
			pricing.Rule{Unit: pricing.Token, Per1000UncachedInput: "0.080000", Per1000Output: "0.160000", Per1000CacheRead: "0.020000", Per1000CacheWrite: "0.100000"}},
		{"image", "image_generation", `{"model_name":"image","model_type":"image","quota_type":1,"enable_groups":["g"],"group_model_prices":{"g":0.007}}`,
			pricing.Rule{Unit: pricing.Request, PerRequest: "0.700000"}},
		{"video", "video_generation", `{"model_name":"video","model_type":"video","quota_type":1,"video_billing_unit":"second","enable_groups":["g"],"group_model_prices":{"g":0.42}}`,
			pricing.Rule{Unit: pricing.Second, PerSecond: "42.000000"}},
	} {
		t.Run(tc.model, func(t *testing.T) {
			repo := &mockCatalogRepository{payload: []byte(`{"data":{"catalog_version":"v2","models":[` + tc.spec + `]}}`)}
			billing := AICostBilling{Group: "g", QuotaPerUSD: 500000, PointsPerUSD: "100", EvidenceReference: "reviewed-test"}
			input := PriceDraftInput{SnapshotID: testCatalogSnapshotID, ModelID: tc.model, DisplayName: "Model",
				Capability: tc.capability, AICostBilling: &billing}
			draft, err := (CatalogStore{repository: repo}).SaveOperatorPriceDraft(context.Background(), testCatalogOperatorID, tc.model, input)
			if err != nil || draft.Rule != tc.rule || repo.savedInput.Group != billing.Group || draft.Source.Group != billing.Group ||
				!reflect.DeepEqual(draft.Source.AICostBilling, &billing) || string(draft.Source.Specification) != tc.spec ||
				(tc.capability == "video_generation") != (draft.Source.VideoDurationPolicy == videoduration.PolicyVersion) {
				t.Fatalf("unexpected derived draft: %+v %v", draft, err)
			}
			payload, err := json.Marshal(draft.Source)
			if err != nil || !strings.Contains(string(payload), `"quota_per_usd":500000`) {
				t.Fatalf("expected numeric quota denominator in source: %s %v", payload, err)
			}
		})
	}
}

func TestOperatorAICostPriceDraftRejectsUnusableInputs(t *testing.T) {
	const spec = aicostTextPricingSpec + `,"cache_ratio":0.25,"create_cache_ratio":1.25}`
	for _, tc := range []struct {
		name   string
		change func(*PriceDraftInput)
	}{
		{"missing group", func(i *PriceDraftInput) { i.Group, i.AICostBilling.Group = "g", "" }},
		{"disabled group", func(i *PriceDraftInput) { i.AICostBilling.Group = "unknown" }},
		{"group disagreement", func(i *PriceDraftInput) { i.Group = "other" }},
		{"manual rule", func(i *PriceDraftInput) { i.Rule = pricing.Rule{Unit: pricing.Request, PerRequest: "1"} }},
		{"missing quota", func(i *PriceDraftInput) { i.AICostBilling.QuotaPerUSD = 0 }},
		{"missing rate", func(i *PriceDraftInput) { i.AICostBilling.PointsPerUSD = "" }},
		{"missing evidence", func(i *PriceDraftInput) { i.AICostBilling.EvidenceReference = "" }},
		{"inexact rate", func(i *PriceDraftInput) { i.AICostBilling.QuotaPerUSD = 3 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &mockCatalogRepository{payload: []byte(`{"data":{"models":[` + spec + `]}}`)}
			billing := AICostBilling{Group: "g", QuotaPerUSD: 500000, PointsPerUSD: "100", EvidenceReference: "reviewed-test"}
			input := PriceDraftInput{SnapshotID: testCatalogSnapshotID, ModelID: "text", DisplayName: "Text",
				Capability: "text", AICostBilling: &billing}
			tc.change(&input)
			_, err := (CatalogStore{repository: repo}).SaveOperatorPriceDraft(context.Background(), testCatalogOperatorID, "text", input)
			if !errors.Is(err, ErrCatalogInput) || repo.savedSource.Provider != "" {
				t.Fatalf("invalid draft reached storage or returned the wrong error: %v", err)
			}
		})
	}
}

func TestCanonicalAICostPriceDraftIdentity(t *testing.T) {
	const spec = `{"model_name":"image","model_type":"image","quota_type":1,"enable_groups":["g"],"group_model_prices":{"g":0.007}}`
	for _, tc := range []struct {
		name, publicID, inputCapability, storedCapability, wantCapability string
		version                                                           int
		editEndpoint                                                      bool
	}{
		{"canonical create", "image", "text", "", "image_generation", 0, false},
		{"alias create", "alias", "text", "", "", 0, false},
		{"alias update", "alias", "text", "image_generation", "image_generation", 1, false},
		{"legacy edit update", "alias", "text", "image_edit", "image_edit", 1, false},
		{"edit alias create rejected", "image-edit", "image_edit", "", "", 0, true},
		{"edit missing endpoint", "image", "image_edit", "", "", 0, false},
		{"edit real ID", "image", "image_edit", "", "image_edit", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			modelSpec := spec
			if tc.editEndpoint {
				modelSpec = spec[:len(spec)-1] + `,"supported_endpoint_types":["image-generation","image-edit"]}`
			}
			repo := &mockCatalogRepository{
				payload: []byte(`{"data":{"models":[` + modelSpec + `]}}`),
				draft:   PriceDraft{Capability: tc.storedCapability},
			}
			billing := AICostBilling{Group: "g", QuotaPerUSD: 500000, PointsPerUSD: "100",
				EvidenceReference: "reviewed-test", ChannelMarkups: map[string]string{"g": "20"}}
			input := PriceDraftInput{SnapshotID: testCatalogSnapshotID, ModelID: "image", ExpectedVersion: tc.version,
				Capability: tc.inputCapability, AICostBilling: &billing}
			draft, err := (CatalogStore{repository: repo}).SaveOperatorPriceDraft(context.Background(), testCatalogOperatorID, tc.publicID, input)
			if tc.wantCapability == "" {
				if !errors.Is(err, ErrCatalogInput) || repo.savedSource.Provider != "" {
					t.Fatalf("noncanonical ID reached storage or returned wrong error: %v", err)
				}
				return
			}
			if err != nil || draft.PublicModelID != tc.publicID || draft.Source.ModelID != "image" || draft.DisplayName != "image" ||
				draft.Rule.PerRequest != "0.840000" || repo.savedInput.Capability != tc.wantCapability ||
				!reflect.DeepEqual(draft.Source.AICostBilling, &billing) {
				t.Fatalf("unexpected draft: %+v, capability=%s, err=%v", draft, repo.savedInput.Capability, err)
			}
		})
	}
}

func TestCanonicalGeminiEditCanBeConfiguredForPublicAPI(t *testing.T) {
	const id = "gemini-3.1-flash-image-preview"
	repo := &mockCatalogRepository{payload: []byte(`{"data":{"models":[{"model_name":"` + id + `","model_type":"language","quota_type":1,"supported_endpoint_types":["gemini"],"enable_groups":["g"],"group_model_prices":{"g":0.01}}]}}`)}
	billing := &AICostBilling{Group: "g", QuotaPerUSD: 500000, PointsPerUSD: "100", EvidenceReference: "reviewed-test", ChannelMarkups: map[string]string{"g": "0"}}
	_, err := (CatalogStore{repository: repo}).SaveOperatorPriceDraft(t.Context(), testCatalogOperatorID, id, PriceDraftInput{
		SnapshotID: testCatalogSnapshotID, ModelID: id, Capability: "image_edit", AICostBilling: billing,
	})
	if err != nil || repo.savedInput.Capability != "image_edit" {
		t.Fatalf("could not configure native Gemini editing for the public image API: %v", err)
	}
}

func TestNewDraftRequiresVisibilityOfExactCatalogIDAndRejectsProtocolAliases(t *testing.T) {
	const id = "test-model"
	repo := &mockCatalogRepository{payload: []byte(`{"data":{"models":[{"model_name":"test-model","model_type":"language","quota_type":1,"supported_endpoint_types":["openai","openai-response","gemini"],"enable_groups":["g"]}]}}`)}
	var checked int
	blocked := errors.New("not listed")
	store := (CatalogStore{repository: repo}).WithUpstreamVisibility(func(_ context.Context, scope, model string) error {
		checked++
		if scope != AICostPrimaryScope || model != id {
			t.Fatalf("checking wrong scope or ID: %s %s", scope, model)
		}
		return blocked
	})
	input := PriceDraftInput{SnapshotID: testCatalogSnapshotID, ModelID: id, Group: "g", Capability: "text", Rule: pricing.Rule{Unit: pricing.Request, PerRequest: "1"}}
	for _, model := range []string{id + "-responses", id + "-gemini", id + "-edit"} {
		if _, err := store.SaveOperatorPriceDraft(t.Context(), testCatalogOperatorID, model, input); !errors.Is(err, ErrCatalogInput) {
			t.Fatalf("alias %s accepted: %v", model, err)
		}
	}
	wire := input
	wire.TextWireProtocol = "openai_responses"
	if _, err := store.SaveOperatorPriceDraft(t.Context(), testCatalogOperatorID, id, wire); !errors.Is(err, ErrCatalogInput) {
		t.Fatalf("standalone protocol accepted on real ID: %v", err)
	}
	if checked != 0 || repo.savedSource.Provider != "" {
		t.Fatal("alias write reached visibility or storage")
	}
	if _, err := store.SaveOperatorPriceDraft(t.Context(), testCatalogOperatorID, id, input); !errors.Is(err, blocked) || checked != 1 || repo.savedSource.Provider != "" {
		t.Fatalf("invisible exact ID reached storage: checked=%d err=%v", checked, err)
	}
}

func TestCatalogStoreNilConstructorFailsClosed(t *testing.T) {
	store := NewCatalogStore(nil)
	if store.Available() {
		t.Fatal("nil database constructor must remain unavailable")
	}
	if _, err := store.SaveSnapshot(context.Background(), Snapshot{}); !errors.Is(err, ErrCatalogInput) {
		t.Fatalf("nil store save error = %v", err)
	}
	if _, err := store.ListOperatorSummaries(context.Background(), testCatalogOperatorID, 20); !errors.Is(err, ErrCatalogInput) {
		t.Fatalf("nil store list error = %v", err)
	}
}

func TestCatalogStorePostgresConstructorAvailability(t *testing.T) {
	if NewCatalogStore(nil).Available() {
		t.Fatal("nil pool should not construct an available catalog store")
	}
}

func TestCatalogStoreSaveSnapshotPassesVerifiedParameters(t *testing.T) {
	repo := &mockCatalogRepository{}
	store := CatalogStore{repository: repo}
	now := time.Date(2026, 12, 16, 1, 0, 0, 0, time.UTC)
	payload := []byte(`{"success":true,"data":{"catalog_version":"v2","models":[{"model_name":"m","model_price":1}]}}`)
	verified, err := ImportAICostSnapshot(payload, "scope", now)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := verified
	snapshot.Payload = append([]byte(nil), payload...)
	id, err := store.SaveSnapshot(context.Background(), snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if !validCatalogUUID(id) || repo.insertID != id || repo.insertedSnapshot.CatalogVersion != "v2" || repo.insertedSnapshot.SourceScope != "scope" || repo.insertedSnapshot.SHA256 != verified.SHA256 || string(repo.insertedSnapshot.Payload) != string(payload) {
		t.Fatalf("insert parameters mismatch: id=%q snapshot=%+v", repo.insertID, repo.insertedSnapshot)
	}
}

func TestSaveSnapshotReturnsDeduplicatedID(t *testing.T) {
	repo := &mockCatalogRepository{deduplicatedID: testCatalogSnapshotID}
	snapshot, err := ImportAICostSnapshot([]byte(`{"success":true,"data":{"catalog_version":"v2","models":[{"model_name":"m"}]}}`), AICostPrimaryScope, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	id, err := (CatalogStore{repository: repo}).SaveSnapshot(context.Background(), snapshot)
	if err != nil || id != testCatalogSnapshotID || id == repo.insertID {
		t.Fatalf("save omitted the existing ID: id=%q, proposed=%q, err=%v", id, repo.insertID, err)
	}
}

func TestCatalogStoreSummariesAuthorizeAndDoNotExposePayload(t *testing.T) {
	repo := &mockCatalogRepository{summaries: []CatalogSummary{{ID: testCatalogSnapshotID, CatalogVersion: "v1", SourceScope: "scope", SHA256: "hash", ModelCount: 2}}}
	got, err := (CatalogStore{repository: repo}).ListOperatorSummaries(context.Background(), testCatalogOperatorID, 20)
	if err != nil {
		t.Fatal(err)
	}
	if repo.authorizeCalls != 1 || repo.authorizedID != testCatalogOperatorID || repo.listLimit != 20 || len(got) != 1 {
		t.Fatalf("unexpected repository calls/results: %+v %+v", repo, got)
	}
	b, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"payload", "model_price", "private"} {
		if strings.Contains(string(b), secret) {
			t.Fatalf("summary leaked %q: %s", secret, b)
		}
	}
}

func TestCatalogStoreInvalidOperatorFailsClosed(t *testing.T) {
	repo := &mockCatalogRepository{}
	store := CatalogStore{repository: repo}
	if _, err := store.ListOperatorSummaries(context.Background(), "invalid", 10); !errors.Is(err, ErrCatalogInput) {
		t.Fatalf("list: %v", err)
	}
	if _, err := store.OperatorPayload(context.Background(), "invalid", testCatalogSnapshotID); !errors.Is(err, ErrCatalogInput) {
		t.Fatalf("payload: %v", err)
	}
	if repo.authorizeCalls != 0 || repo.listLimit != 0 || repo.payloadID != "" {
		t.Fatalf("invalid operator reached repository: %+v", repo)
	}
}

func TestCatalogStoreInactiveOperatorFailsClosed(t *testing.T) {
	repo := &mockCatalogRepository{authorizeErr: ErrCatalogForbidden}
	_, err := (CatalogStore{repository: repo}).ListOperatorSummaries(context.Background(), testCatalogOperatorID, 10)
	if !errors.Is(err, ErrCatalogForbidden) {
		t.Fatalf("expected authorization failure, got %v", err)
	}
	if repo.listLimit != 0 {
		t.Fatalf("unauthorized request listed summaries: %+v", repo)
	}
}

func TestCatalogStoreOperatorPayloadSeparatelyAuthorized(t *testing.T) {
	raw := []byte(`{"private":"value"}`)
	repo := &mockCatalogRepository{payload: raw}
	got, err := (CatalogStore{repository: repo}).OperatorPayload(context.Background(), testCatalogOperatorID, testCatalogSnapshotID)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(raw) || repo.payloadID != testCatalogSnapshotID || repo.authorizedID != testCatalogOperatorID {
		t.Fatalf("unexpected payload retrieval: %s %+v", got, repo)
	}
}

type mockMarkupRepository struct {
	mockCatalogRepository
	percent string
}

func (m *mockMarkupRepository) readMarkup(context.Context) (string, error) {
	if m.percent == "" {
		return "", pgx.ErrNoRows
	}
	return m.percent, nil
}

func (m *mockMarkupRepository) saveMarkup(_ context.Context, _, percent string) error {
	m.percent = percent
	return nil
}

func TestUnifiedMarkupDraftUsesStoredPercentAndYuanRate(t *testing.T) {
	ctx := t.Context()
	repo := &mockMarkupRepository{}
	repo.payload = []byte(`{"data":{"models":[{"model_name":"image","model_type":"image","quota_type":1,"group_model_prices":{"main":0.007},"enable_groups":["main"]}]}}`)
	store := (CatalogStore{repository: repo}).WithAICostPriceMultiplier("1").WithAICostBillingDefaults("1", 500000, "1")
	if _, err := store.SaveOperatorMarkup(ctx, testCatalogOperatorID, "-1"); !errors.Is(err, ErrCatalogInput) {
		t.Fatalf("invalid markup: %v", err)
	}
	value, err := store.SaveOperatorMarkup(ctx, testCatalogOperatorID, "20.1250")
	if err != nil || value.Percent != "20.125" || value.Multiplier != "1.20125" {
		t.Fatalf("markup = %+v, %v", value, err)
	}
	draft, err := store.SaveOperatorPriceDraft(ctx, testCatalogOperatorID, "image", PriceDraftInput{
		SnapshotID: testCatalogSnapshotID, ModelID: "image", Capability: "image_generation",
	})
	if err != nil || draft.Rule.PerRequest != "0.008409" || draft.Source.AICostBilling == nil ||
		draft.Source.AICostBilling.PointsPerUSD != "1" || draft.Source.AICostBilling.MarkupPercent != "20.125" {
		t.Fatalf("draft = %+v, %v", draft, err)
	}
}

func TestUnifiedMarkupDoesNotSaveKnownMislabeledMediaAsText(t *testing.T) {
	repo := &mockMarkupRepository{percent: "0"}
	repo.payload = []byte(`{"data":{"models":[{"model_name":"gpt-image-2-4k","model_type":"language","quota_type":1,"group_model_prices":{"main":0.007},"enable_groups":["main"],"supported_endpoint_types":["openai"]}]}}`)
	store := (CatalogStore{repository: repo}).WithAICostPriceMultiplier("1").WithAICostBillingDefaults("1", 500000, "7.2")
	_, err := store.SaveOperatorPriceDraft(t.Context(), testCatalogOperatorID, "gpt-image-2-4k", PriceDraftInput{
		SnapshotID: testCatalogSnapshotID, ModelID: "gpt-image-2-4k", Capability: "text",
	})
	if !errors.Is(err, ErrCatalogInput) || repo.savedSource.Provider != "" {
		t.Fatalf("wrongly allowed text draft or wrote data: %v", err)
	}
}

func TestSameUpstreamModelOnDifferentConnectionsKeepsIndependentPublicIDs(t *testing.T) {
	const model, first, second = "gpt-image-2", "channel:aicost-one-v1", "channel:aicost-two-v1"
	a, b := ChannelModelID(first, model), ChannelModelID(second, model)
	if a == b || a != ChannelModelID(first, model) {
		t.Fatal("connection-scoped IDs must differ and be stable")
	}
	for _, scope := range []string{first, second} {
		repo := &mockMarkupRepository{percent: "0"}
		repo.scope = scope
		repo.payload = []byte(`{"data":{"models":[{"model_name":"gpt-image-2","model_type":"image","quota_type":1,"group_model_prices":{"main":0.007},"enable_groups":["main"]}]}}`)
		store := (CatalogStore{repository: repo}).WithAICostPriceMultiplier("1").WithAICostBillingDefaults("1", 500000, "1").
			WithUpstreamVisibility(func(_ context.Context, verifiedScope, upstreamID string) error {
				if verifiedScope != scope || upstreamID != model {
					t.Fatalf("visibility check scope=%s, upstream model=%s", verifiedScope, upstreamID)
				}
				return nil
			})
		in := PriceDraftInput{SnapshotID: testCatalogSnapshotID, ModelID: model, Capability: "image_generation"}
		if _, err := store.SaveOperatorPriceDraftForScope(t.Context(), testCatalogOperatorID, a, "channel:wrong", in); !errors.Is(err, ErrCatalogInput) {
			t.Fatalf("accepted snapshot for a mismatched channel: %v", err)
		}
		id := ChannelModelID(scope, model)
		result, err := store.SaveOperatorPriceDraftForScope(t.Context(), testCatalogOperatorID, id, scope, in)
		if err != nil || result.PublicModelID != id || result.Source.ModelID != model {
			t.Fatalf("price/model binding failed: %+v, %v", result, err)
		}
	}
}

func TestUnifiedMarkupDraftSelectsEachModelsCheapestGroupBeforeRounding(t *testing.T) {
	repo := &mockMarkupRepository{percent: "20.125"}
	repo.payload = []byte(`{"data":{"models":[
		{"model_name":"image","model_type":"image","quota_type":1,"enable_groups":["a","z"],"group_model_prices":{"a":0.000000115,"z":0.00000011}},
		{"model_name":"video","model_type":"video","quota_type":1,"video_billing_unit":"second","enable_groups":["a","z"],"model_price":0.03,"group_model_prices":{"z":0.05},"group_ratios":{"a":0.8000004}},
		{"model_name":"text","model_type":"language","quota_type":0,"enable_groups":["a","z"],"group_ratios":{"a":0.8,"z":1},"model_ratio":0.5,"completion_ratio":2,"cache_ratio":0.25,"create_cache_ratio":1.25},
		{"model_name":"tiered","model_type":"language","quota_type":0,"enable_groups":["a"],"group_ratios":{"a":1},"model_ratio":0.5,"completion_ratio":2,"billing_mode":"tiered_expr","billing_expr":"p*0.5"}
	]}}`)
	store := (CatalogStore{repository: repo}).WithAICostPriceMultiplier("1").WithAICostBillingDefaults("100", 500000, "7.2")
	for _, tc := range []struct {
		model, group string
		rule         pricing.Rule
	}{
		// Both image channels ceil to one micropoint, but z has the lower exact cost.
		{"image", "z", pricing.Rule{Unit: pricing.Request, PerRequest: "0.000001"}},
		{"video", "a", pricing.Rule{Unit: pricing.Second, PerSecond: "0.207577"}},
		{"text", "a", pricing.Rule{Unit: pricing.Token, Per1000UncachedInput: "0.006920", Per1000Output: "0.013839", Per1000CacheRead: "0.001730", Per1000CacheWrite: "0.008649"}},
		{"tiered", "a", pricing.Rule{Unit: pricing.Tiered}},
	} {
		t.Run(tc.model, func(t *testing.T) {
			draft, err := store.SaveOperatorPriceDraft(t.Context(), testCatalogOperatorID, tc.model, PriceDraftInput{
				SnapshotID: testCatalogSnapshotID, ModelID: tc.model,
			})
			if err != nil || draft.Rule != tc.rule || draft.Source.ModelID != tc.model || draft.Source.Group != tc.group {
				t.Fatalf("draft = %+v, error = %v; want group %q and rule %+v", draft, err, tc.group, tc.rule)
			}
			billing := draft.Source.AICostBilling
			if billing == nil || billing.Group != tc.group || billing.MarkupPercent != "20.125" || billing.PointsPerUSD != "7.2" || billing.QuotaPerUSD != 500000 {
				t.Fatalf("draft billing = %+v", billing)
			}
		})
	}
}

func TestTieredDraftSavesAndEditsMarkupWithoutInventingRates(t *testing.T) {
	const spec = `{"model_name":"dynamic","model_type":"language","quota_type":0,"enable_groups":["z","a"],"billing_mode":"tiered_expr","billing_expr":"len > 1000 ? p*2 : p"}`
	repo := &mockCatalogRepository{payload: []byte(`{"data":{"catalog_version":"v1","models":[` + spec + `]}}`)}
	store := (CatalogStore{repository: repo}).WithAICostBillingDefaults("100", 500000, "7.2")
	ctx := t.Context()
	groups, err := store.OperatorModelGroups(ctx, testCatalogOperatorID, testCatalogSnapshotID)
	if err != nil || len(groups.Text) != 1 || groups.Text[0].BillingUnit != pricing.Tiered || groups.Text[0].LowestGroup != "" || len(groups.Text[0].ChannelPrices) != 2 {
		t.Fatalf("catalog=%+v err=%v", groups, err)
	}
	for _, channel := range groups.Text[0].ChannelPrices {
		if len(channel.USDRates) != 0 || channel.FixedOverride {
			t.Fatalf("tiered catalog has an invented rate: %+v", channel)
		}
	}
	if changed := catalogChangePricing(json.RawMessage(spec), 500000); changed.BillingUnit != pricing.Tiered || len(changed.ChannelPrices) != 2 {
		t.Fatalf("catalog changes lost tiered billing: %+v", changed)
	}
	for index, percent := range []string{"13.50", "34"} {
		draft, err := store.SaveOperatorPriceDraft(ctx, testCatalogOperatorID, "dynamic", PriceDraftInput{
			SnapshotID: testCatalogSnapshotID, ModelID: "dynamic", ExpectedVersion: index, MarkupPercent: &percent,
		})
		wantPercent := []string{"13.5", "34"}[index]
		ruleJSON, _ := json.Marshal(draft.Rule)
		billing := draft.Source.AICostBilling
		if err != nil || draft.Version != index+1 || draft.Source.Group != "a" || string(draft.Source.Specification) != spec ||
			repo.savedInput.Capability != "text" || string(ruleJSON) != `{"unit":"tiered"}` || billing == nil ||
			billing.MarkupPercent != wantPercent || billing.EvidenceReference != "" || billing.PointsPerUSD != "7.2" || billing.QuotaPerUSD != 500000 {
			t.Fatalf("draft=%+v billing=%+v err=%v", draft, billing, err)
		}
	}
	_, err = store.SaveOperatorPriceDraft(ctx, testCatalogOperatorID, "dynamic", PriceDraftInput{
		SnapshotID: testCatalogSnapshotID, ModelID: "dynamic", Group: "a", Capability: "text", ExpectedVersion: 2,
		Rule: pricing.Rule{Unit: pricing.Tiered},
	})
	if !errors.Is(err, ErrCatalogInput) || repo.draft.Version != 2 {
		t.Fatalf("manually supplied unbacked rule: draft=%+v error=%v", repo.draft, err)
	}
}

func TestPublicTieredPriceDoesNotExposeFormulaOrPlaceholderMaximum(t *testing.T) {
	const privateRule = `tier("preferred-channel", p*0.125)`
	price := publicPriceProjection(string(pricing.Tiered), privateRule, "0")
	raw, err := json.Marshal(price)
	if err != nil || string(raw) != `{"unit":"tiered","rule":"按实际用量结算；暂无法提供价格预估"}` {
		t.Fatalf("public price=%s err=%v", raw, err)
	}
}

func TestMarkupEditKeepsEvidenceSnapshotOnlyForIdenticalSpecification(t *testing.T) {
	const latest = "00000000-0000-4000-8000-000000000075"
	model := func(rate string) string {
		return `{"model_name":"image","model_type":"image","quota_type":1,"enable_groups":["g"],"group_model_prices":{"g":` + rate + `}}`
	}
	for _, tc := range []struct{ rate, snapshot, version string }{
		{"0.00700", testCatalogSnapshotID, "original"}, {"0.008", latest, "current"},
	} {
		t.Run(tc.rate, func(t *testing.T) {
			repo := &mockCatalogRepository{payload: []byte(`{"data":{"catalog_version":"current","models":[` + model(tc.rate) + `]}}`),
				draft: PriceDraft{Version: 1, Source: PriceSource{Provider: "aicost", ModelID: "image", SnapshotID: testCatalogSnapshotID,
					CatalogVersion: "original", Specification: json.RawMessage(model("0.007")), AICostBilling: &AICostBilling{QuotaPerUSD: 500000}}}}
			store := (CatalogStore{repository: repo}).WithAICostBillingDefaults("1", 500000, "7.2")
			percent := "15"
			draft, err := store.SaveOperatorPriceDraft(t.Context(), testCatalogOperatorID, "image", PriceDraftInput{
				SnapshotID: latest, ModelID: "image", Capability: "image_generation", ExpectedVersion: 1, MarkupPercent: &percent,
			})
			if err != nil || draft.Source.SnapshotID != tc.snapshot || draft.Source.CatalogVersion != tc.version || draft.Source.AICostBilling.MarkupPercent != percent {
				t.Fatalf("edited draft=%+v err=%v", draft, err)
			}
		})
	}
}

// Historical billing fixtures can specify the frozen conversion inputs.
func (s CatalogStore) WithAICostBillingDefaults(points string, quota uint64, cny string) CatalogStore {
	s.pointsPerUSD, s.quotaPerUSD, s.cnyPerUSD = points, quota, cny
	return s
}
func (s CatalogStore) WithAICostPriceMultiplier(multiplier string) CatalogStore {
	s.priceMultiplier = multiplier
	return s
}
