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
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	pilotOperator = "11a3eeeb-5b5b-4622-9395-833b111f3d29"
	pilotOffering = "b945ffad-2a58-4d64-a7c7-c98457755c79"
	pilotSnapshot = "b93c8229-c47a-4f6c-8914-e83cc80a5240"
	pilotVersion  = "364e1475-5244-4466-b70b-ac6a8972435f"
	pilotCap      = "8be08064-b3fd-4d53-99d5-5d060dc30f59"
	pilotTest     = "4139668b-3ec6-4b83-b828-ba579400f43c"
)

var pilotTime = time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)

func pilotRow(t *testing.T, edits ...func(*PriceSource)) draftImagePilotRow {
	t.Helper()
	source := PriceSource{
		Provider: "aicost", SnapshotID: pilotSnapshot, ModelID: draftImageModel, CatalogVersion: "v1", Group: draftImageGroup, PriceMultiplier: "1",
		Specification: json.RawMessage(`{"model_name":"gpt-image-2","model_type":"image","supported_endpoint_types":["image-generation"],"quota_type":1,"enable_groups":["gpt-image-2-主","gpt-image-2-备","default"],"group_model_prices":{"gpt-image-2-主":0.007,"gpt-image-2-备":0.15}}`),
		AICostBilling: &AICostBilling{Group: draftImageGroup, QuotaPerUSD: 500000, PointsPerUSD: "7.2", MarkupPercent: "0"},
	}
	for _, edit := range edits {
		edit(&source)
	}
	rule, _, _ := source.AICostBilling.lowestPricingRule(source.Specification, source.PriceMultiplier)
	raw, err := json.Marshal(source)
	if err != nil {
		t.Fatal(err)
	}
	priced, err := json.Marshal(rule)
	if err != nil {
		t.Fatal(err)
	}
	return draftImagePilotRow{plan: DraftImagePilotPlan{OfferingID: pilotOffering, PublicModelID: ChannelModelID(AICostPrimaryScope, draftImageModel), UpstreamModelID: draftImageModel,
		SourceSnapshotID: pilotSnapshot, PriceVersionID: pilotVersion, CredentialScope: AICostPrimaryScope, loadedAt: pilotTime},
		catalogVersion: "v1", rule: priced, source: raw, spec: source.Specification, singleCapability: true}
}

func TestDraftImagePilotPlanBindsExactSourcePriceAndFixedSettings(t *testing.T) {
	row := pilotRow(t)
	plan, err := validateDraftImagePilotRow(row)
	if err != nil {
		t.Fatal(err)
	}
	usd, err := plan.Pricing.CalculateUSD(pricing.Usage{Requests: 1})
	if err != nil || usd.RatString() != "7/1000" || plan.QuotaPerUSD != 500000 || plan.Group != draftImageGroup ||
		plan.Settings.N != 1 || plan.Settings.Size != "3072x1728" || len(plan.ConfigurationDigest()) != 64 {
		t.Fatalf("unexpected pilot plan: %+v usd=%v err=%v", plan, usd, err)
	}
	capability := draftImageReviewCapability(plan.Group, plan.QuotaPerUSD)
	if !capability.ContractPassed || !safeReviewedParameters(capability.ReviewedPublicParameters) ||
		!validEvidenceObject(capability.RequestSchema) || !validEvidenceObject(capability.ResponseSchema) || !validEvidenceObject(capability.Constraints) {
		t.Fatal("pilot contract is not safe for subsequent operator review")
	}
	var rule pricing.Rule
	if err := json.Unmarshal(row.rule, &rule); err != nil {
		t.Fatal(err)
	}
	version := pricing.Version{ID: plan.PriceVersionID, OfferingID: plan.OfferingID, Rule: rule}
	maxPoints, _, err := publicationPrice(plan.PriceVersionID, draftImageCapability, draftImageCapability, capability.Constraints, version)
	if err != nil || maxPoints != "0.050400" {
		t.Fatalf("invalid reviewed publication bounds max=%q err=%v", maxPoints, err)
	}
	contract, err := loadQuoteContract(capability.Constraints, pilotCap, pricing.Request, maxPoints)
	if err != nil {
		t.Fatal(err)
	}
	params := draftImageParameters(plan.Settings)
	payload, _ := json.Marshal(params)
	bound, err := pricing.DeriveBounds(contract, version, payload)
	if err != nil || bound.Maximum.Requests != 1 {
		t.Fatalf("fixed test payload denied: %+v %v", bound, err)
	}
	params["n"] = 2
	payload, _ = json.Marshal(params)
	if _, err := pricing.DeriveBounds(contract, version, payload); !errors.Is(err, pricing.ErrBounds) {
		t.Fatalf("unverified image count admitted: %v", err)
	}
	row.plan.loadedAt = pilotTime.Add(time.Minute)
	reloaded, err := validateDraftImagePilotRow(row)
	if err != nil || reloaded.ConfigurationDigest() != plan.ConfigurationDigest() {
		t.Fatalf("volatile clock changed digest: %v", err)
	}
}

func TestDraftImagePilotFailsClosedForUnreviewedCandidates(t *testing.T) {
	for name, mutate := range map[string]func(*draftImagePilotRow){
		"alias":              func(r *draftImagePilotRow) { r.plan.PublicModelID = "alias" },
		"other upstream":     func(r *draftImagePilotRow) { r.plan.UpstreamModelID = "gpt-image-2-4k" },
		"other scope":        func(r *draftImagePilotRow) { r.plan.CredentialScope = "other" },
		"catalog mismatch":   func(r *draftImagePilotRow) { r.catalogVersion = "v2" },
		"spec mismatch":      func(r *draftImagePilotRow) { r.spec = []byte(`{}`) },
		"price mismatch":     func(r *draftImagePilotRow) { r.rule = []byte(`{"unit":"request","per_request":"1"}`) },
		"non-request price":  func(r *draftImagePilotRow) { r.rule = []byte(`{"unit":"image","per_image":"0.05"}`) },
		"multiple contracts": func(r *draftImagePilotRow) { r.singleCapability = false },
		"unreviewed cap":     func(r *draftImagePilotRow) { r.plan.capabilityID = pilotCap },
		"legacy price":       func(r *draftImagePilotRow) { *r = pilotRow(t, func(s *PriceSource) { s.PriceMultiplier = "" }) },
		"wrong price source": func(r *draftImagePilotRow) { *r = pilotRow(t, func(s *PriceSource) { s.SnapshotID = pilotVersion }) },
		"no denominator": func(r *draftImagePilotRow) {
			*r = pilotRow(t, func(s *PriceSource) { s.AICostBilling.QuotaPerUSD = 0 })
		},
		"edit only": func(r *draftImagePilotRow) {
			*r = pilotRow(t, func(s *PriceSource) {
				s.Specification = []byte(strings.Replace(string(s.Specification), "image-generation", "image-edit", 1))
			})
		},
		"expensive": func(r *draftImagePilotRow) {
			*r = pilotRow(t, func(s *PriceSource) {
				s.Specification = []byte(strings.Replace(string(s.Specification), "0.007", "0.008", 1))
			})
		},
		"ambiguous route": func(r *draftImagePilotRow) {
			*r = pilotRow(t, func(s *PriceSource) {
				s.Specification = []byte(strings.Replace(string(s.Specification), "0.15", "0.007", 1))
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			row := pilotRow(t)
			mutate(&row)
			if _, err := validateDraftImagePilotRow(row); !errors.Is(err, ErrReviewConflict) {
				t.Fatalf("bad plan admitted: %v", err)
			}
		})
	}
}

type draftPilotTestDB struct {
	*reviewTestQueryer
	tx *draftPilotTestTx
}

func (db draftPilotTestDB) Begin(context.Context) (pgx.Tx, error) { return db.tx, nil }

type draftPilotTestTx struct {
	pgx.Tx
	row            draftImagePilotRow
	steps          []string
	insertErr      error
	receiptMissing bool
	committed      bool
	rolledBack     bool
	arguments      []any
}

func (tx *draftPilotTestTx) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	switch {
	case strings.Contains(sql, "public.operators"):
		tx.steps = append(tx.steps, "operator")
		return reviewTestRow{values: []any{pilotOperator}}
	case sql == readDraftImagePilotQuery:
		tx.steps = append(tx.steps, "candidate")
		r := tx.row
		p := r.plan
		return reviewTestRow{values: []any{p.OfferingID, p.PublicModelID, p.UpstreamModelID, p.SourceSnapshotID, p.PriceVersionID,
			p.CredentialScope, r.catalogVersion, r.rule, r.source, r.spec, p.capabilityID, r.request, r.response, r.contract,
			r.passedCapability, r.singleCapability, p.loadedAt}}
	case strings.Contains(sql, "FOR UPDATE"):
		tx.steps = append(tx.steps, "offering")
		return reviewTestRow{values: []any{pilotOffering}}
	case strings.Contains(sql, "INSERT INTO public.model_capabilities"):
		tx.steps = append(tx.steps, "capability")
		return reviewTestRow{values: []any{pilotCap, draftImageCapability}}
	case sql == insertDraftImagePilotEvidence:
		tx.steps = append(tx.steps, "evidence")
		tx.arguments = args
		return reviewTestRow{values: []any{pilotTest}, err: tx.insertErr}
	default:
		return reviewTestRow{err: errors.New("unexpected SQL")}
	}
}

func (tx *draftPilotTestTx) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if strings.Contains(sql, "UPDATE public.draft_image_probe_attempts") {
		tx.steps = append(tx.steps, "receipt")
		if !reflect.DeepEqual(args, []any{pilotOffering, pilotVersion, pilotOperator, "known-attempt-key", "verified-request", pilotTest}) {
			return pgconn.CommandTag{}, errors.New("receipt does not match verified evidence")
		}
		if tx.receiptMissing {
			return pgconn.NewCommandTag("UPDATE 0"), nil
		}
		return pgconn.NewCommandTag("UPDATE 1"), nil
	}
	if !strings.Contains(sql, "pg_advisory_xact_lock") || !reflect.DeepEqual(args, []any{AICostPrimaryScope}) {
		return pgconn.CommandTag{}, errors.New("unexpected SQL")
	}
	tx.steps = append(tx.steps, "catalog lock")
	return pgconn.CommandTag{}, nil
}

func (tx *draftPilotTestTx) Rollback(context.Context) error { tx.rolledBack = true; return nil }
func (tx *draftPilotTestTx) Commit(context.Context) error   { tx.committed = true; return nil }

func TestDraftImagePilotImportRechecksUnderLockBeforeAtomicEvidence(t *testing.T) {
	plan, err := validateDraftImagePilotRow(pilotRow(t))
	if err != nil {
		t.Fatal(err)
	}
	proof := DraftImagePilotProof{RequestID: "verified-request", AttemptKey: "known-attempt-key", TestedAt: pilotTime.Add(time.Second), LedgerVerified: true, ResultVerified: true}
	for _, tc := range []struct {
		name   string
		change func(*draftPilotTestTx, *DraftImagePilotProof)
		steps  []string
		want   error
	}{
		{"success", nil, []string{"capability", "evidence", "receipt"}, nil},
		{"missing reservation rolls back evidence", func(tx *draftPilotTestTx, _ *DraftImagePilotProof) { tx.receiptMissing = true }, []string{"capability", "evidence", "receipt"}, ErrReviewConflict},
		{"price changed", func(tx *draftPilotTestTx, _ *DraftImagePilotProof) { tx.row.plan.PriceVersionID = pilotSnapshot }, nil, ErrReviewConflict},
		{"source changed", func(tx *draftPilotTestTx, _ *DraftImagePilotProof) { tx.row.plan.SourceSnapshotID = pilotVersion }, nil, ErrReviewConflict},
		{"future evidence", func(_ *draftPilotTestTx, p *DraftImagePilotProof) { p.TestedAt = p.TestedAt.Add(time.Hour) }, nil, ErrReviewConflict},
		{"duplicate evidence", func(tx *draftPilotTestTx, _ *DraftImagePilotProof) { tx.insertErr = pgx.ErrNoRows }, []string{"capability", "evidence"}, ErrReviewConflict},
		{"unverified ledger", func(_ *draftPilotTestTx, p *DraftImagePilotProof) { p.LedgerVerified = false }, nil, ErrCatalogInput},
		{"unverified result", func(_ *draftPilotTestTx, p *DraftImagePilotProof) { p.ResultVerified = false }, nil, ErrCatalogInput},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := &draftPilotTestTx{row: pilotRow(t)}
			tx.row.plan.loadedAt = proof.TestedAt.Add(time.Second)
			p := proof
			if tc.change != nil {
				tc.change(tx, &p)
			}
			store := NewReviewPreflightStore(draftPilotTestDB{reviewTestQueryer: &reviewTestQueryer{active: true, available: true}, tx: tx})
			result, err := store.ImportDraftImagePilot(t.Context(), pilotOperator, plan, p)
			if !errors.Is(err, tc.want) {
				t.Fatalf("import error=%v want=%v", err, tc.want)
			}
			if errors.Is(tc.want, ErrCatalogInput) {
				if len(tx.steps) != 0 || tx.committed || tx.rolledBack {
					t.Fatalf("bad proof hit storage: %+v", tx)
				}
				return
			}
			steps := append([]string{"operator", "offering", "catalog lock", "candidate"}, tc.steps...)
			if !reflect.DeepEqual(tx.steps, steps) || tx.committed != (tc.want == nil) || !tx.rolledBack {
				t.Fatalf("not a guarded atomic import: %+v", tx)
			}
			if tc.want == nil && (result.TestID != pilotTest || result.CapabilityID != pilotCap ||
				tx.arguments[7] != plan.SourceSnapshotID || tx.arguments[8] != plan.PriceVersionID || tx.arguments[12] != plan.Group ||
				strings.Contains(string(tx.arguments[3].([]byte)), "prompt")) {
				t.Fatalf("incorrect evidence import: result=%+v args=%+v", result, tx.arguments)
			}
		})
	}
}
