package models

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type listingStep struct {
	query string
	row   pgx.Row
	err   error
}

type listingTestTx struct {
	pgx.Tx
	t     *testing.T
	steps []listingStep
}

func (tx *listingTestTx) take(query string) listingStep {
	tx.t.Helper()
	if len(tx.steps) == 0 || !strings.Contains(query, tx.steps[0].query) {
		tx.t.Fatalf("unexpected query %q; expecting %v", query, tx.steps)
	}
	step := tx.steps[0]
	tx.steps = tx.steps[1:]
	return step
}

func TestPricingAllowsPublicationWithoutAnExecutableAdapter(t *testing.T) {
	const price = "00000000-0000-4000-8000-000000000001"
	const source = "00000000-0000-4000-8000-000000000002"
	candidate := activationCandidate{PriceMatches: true, PriceID: price, SnapshotID: source, UpstreamModel: "no-adapter", Capability: "video_generation", Unit: "request",
		RuleJSON: []byte(`{"unit":"request","per_request":"1"}`), SourceJSON: []byte(`{"snapshot_id":"` + source + `","model_id":"no-adapter"}`)}
	prepared, err := candidate.preparePublication()
	if err != nil || !publicationOnly(prepared.Activation.Constraints) || len(apiCapabilities("video_generation", prepared.Activation.Constraints)) != 0 {
		t.Fatalf("pricing should permit publication without advertising an invented adapter: %+v, %v", prepared, err)
	}
	candidate.PriceMatches = false
	if _, err := candidate.preparePublication(); !errors.Is(err, ErrOfferingUnavailable) {
		t.Fatalf("missing or stale price must still block publication: %v", err)
	}
}

func (tx *listingTestTx) QueryRow(_ context.Context, query string, _ ...any) pgx.Row {
	return tx.take(query).row
}

func (tx *listingTestTx) Exec(_ context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	if strings.HasPrefix(query, "UPDATE public.model_offerings") && !reflect.DeepEqual(args, []any{"offering", "operator"}) {
		tx.t.Fatalf("unexpected listing write args %v", args)
	}
	return pgconn.NewCommandTag("UPDATE 1"), tx.take(query).err
}

func TestExplicitOperatorListing(t *testing.T) {
	row := func(query string, values ...any) listingStep {
		return listingStep{query: query, row: reviewTestRow{values: values}}
	}
	status := func(value string) listingStep { return row("SELECT status FROM public.model_offerings", value) }
	schema := func(enabled bool) listingStep {
		return row(publicationMigrationQuery, enabled)
	}
	const priceID, snapshotID = "00000000-0000-4000-8000-000000000001", "00000000-0000-4000-8000-000000000002"
	spec := json.RawMessage(`{"model_name":"test","model_type":"image","quota_type":1,"model_price":0.01,"enable_groups":["g"],"group_ratios":{"g":1},"supported_endpoint_types":["image-generation"]}`)
	source, err := json.Marshal(PriceSource{Provider: "aicost", SnapshotID: snapshotID, ModelID: "test", Group: "g", Specification: spec,
		PriceMultiplier: "1", AICostBilling: &AICostBilling{Group: "g", PointsPerUSD: "7.2", QuotaPerUSD: 500000, MarkupPercent: "0"}})
	if err != nil {
		t.Fatal(err)
	}
	price := func(matches bool) listingStep {
		return row("ORDER BY version_no DESC LIMIT 1", "offering", "image_generation", priceID, snapshotID, AICostPrimaryScope,
			"test", "Test", "", "public-model", "request", 1, []byte(`{"unit":"request","per_request":"0.072"}`), source, matches)
	}
	activation := listingStep{query: "INSERT INTO public.model_activation_contracts"}
	configBinding := row("version=43", false)
	publish := listingStep{query: "status='published',listed_at=NULL"}
	visibilityErr := errors.New("not visible")
	for _, tc := range []struct {
		name      string
		disable   bool
		verifyErr error
		steps     []listingStep
		want      error
	}{
		{name: "migration missing", steps: []listingStep{status("draft"), schema(false)}, want: ErrActivationMigrationRequired},
		{name: "draft publishes without reading tests", steps: []listingStep{status("draft"), schema(true), price(true), configBinding, activation, publish}},
		{name: "withdrawn listing republishes without reading tests", steps: []listingStep{status("unpublished"), schema(true), price(true), configBinding, activation, publish}},
		{name: "visibility must still pass", verifyErr: visibilityErr, steps: []listingStep{status("draft"), schema(true), price(true), configBinding}},
		{name: "missing or stale price", steps: []listingStep{status("draft"), schema(true), price(false)}, want: ErrOfferingUnavailable},
		{name: "retired offering", steps: []listingStep{status("retired")}, want: ErrOfferingUnavailable},
		{name: "historical listing remains untouched", steps: []listingStep{status("published")}},
		{name: "unlisting removes listing only", disable: true, steps: []listingStep{row("listed_at IS NOT NULL FROM public.model_offerings", "draft", true), {query: "status='unpublished', listed_at=NULL"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := &listingTestTx{t: t, steps: tc.steps}
			var err error
			if tc.disable {
				err = unpublishOfferingTx(t.Context(), tx, "operator", "offering")
			} else {
				err = setOfferingActivatedTx(t.Context(), tx, "operator", "offering", func(_ context.Context, scope, model string) error {
					if scope != AICostPrimaryScope || model != "test" {
						t.Fatalf("unexpected visibility check: %s / %s", scope, model)
					}
					return tc.verifyErr
				})
			}
			if tc.verifyErr != nil {
				var blocked *catalogVisibilityError
				if !errors.As(err, &blocked) || blocked.err != tc.verifyErr {
					t.Fatalf("expected scope visibility error, got %v", err)
				}
			} else if !errors.Is(err, tc.want) {
				t.Fatalf("listing error %v; want %v", err, tc.want)
			}
			if len(tx.steps) != 0 {
				t.Fatal("incomplete listing or unexpected persistence")
			}
		})
	}
}

func TestRemoveUnlistedOfferingPreservesReferencedHistory(t *testing.T) {
	row := func(query string, values ...any) listingStep {
		return listingStep{query: query, row: reviewTestRow{values: values}}
	}
	for _, tc := range []struct {
		name, status string
		listed       bool
		steps        []listingStep
		want         error
	}{
		{name: "unused draft can be added again", status: "draft", steps: []listingStep{
			row("model_draft_removal_allowed", true), {query: "set_config('app.discard_model_draft'"},
			{query: "DELETE FROM public.model_capability_template_versions"}, {query: "DELETE FROM public.price_versions"}, {query: "DELETE FROM public.model_offerings"},
		}},
		{name: "draft with history archives", status: "draft", steps: []listingStep{
			row("model_draft_removal_allowed", false), {query: "SET status='retired'"},
		}},
		{name: "withdrawn archives", status: "unpublished", steps: []listingStep{{query: "SET status='retired'"}}},
		{name: "published blocked", status: "published", want: ErrModelDraftRemovalBlocked},
		{name: "legacy listing blocked", status: "draft", listed: true, want: ErrModelDraftRemovalBlocked},
		{name: "archive retry", status: "retired"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := []listingStep{
				row("SELECT public_model_id", "model"), {query: "lock_model_execution_configuration"},
				row("FOR UPDATE", tc.status, tc.listed),
			}
			tx := &listingTestTx{t: t, steps: append(steps, tc.steps...)}
			if err := removeUnlistedOfferingTx(t.Context(), tx, "operator", "offering"); !errors.Is(err, tc.want) || len(tx.steps) != 0 {
				t.Fatalf("removal error=%v want=%v remaining steps=%v", err, tc.want, tx.steps)
			}
		})
	}
}
