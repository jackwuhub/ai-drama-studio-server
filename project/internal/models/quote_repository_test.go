package models

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/pricing"
	"github.com/jackc/pgx/v5/pgconn"
)

const activationQuoteVideoConstraints = `{"quote_contract":{"fixed_maximum":6,"platform_maximum":6,"parameters":{"count":{"minimum":3,"maximum":6},"size":{"values":["720p"]}}},"video_reference_image":true}`

func TestActivationQuoteContractProvidesBoundedMediaOptions(t *testing.T) {
	a := Activation{
		ID: "configured-video", Capability: "video_generation", Endpoint: "video_generation", MaxPoints: "12",
		Constraints: []byte(activationQuoteVideoConstraints),
		Price:       pricing.Version{ID: "price", OfferingID: "offering", Rule: pricing.Rule{Unit: pricing.Second, PerSecond: "2"}},
	}
	c, err := activationQuoteContract(a)
	if err != nil || c.ID != a.ID || !c.Configured || c.Reviewed || c.TestPassed || !c.VideoReferenceImage {
		t.Fatalf("configured quote contract: %+v, %v", c, err)
	}
	bounds, err := pricing.DeriveBounds(c, a.Price, []byte(`{"size":"720p","count":3}`))
	if err != nil || bounds.Expected.Seconds != 3 || bounds.Maximum.Seconds != 6 {
		t.Fatalf("configured quote bounds: %+v, %v", bounds, err)
	}
	validation, err := activationValidationContract(a)
	if err != nil || validation.Capability != a.Capability || !validation.VideoReferenceImage || validation.Parameters["count"].Minimum != 3 {
		t.Fatalf("configured media validation contract: %+v, %v", validation, err)
	}
	for _, cap := range []string{"", "11.999999"} {
		a.MaxPoints = cap
		if _, err := activationQuoteContract(a); !errors.Is(err, ErrReviewUnavailable) {
			t.Fatalf("invalid cap %q enabled a bounded quote: %v", cap, err)
		}
	}
}

func TestActivationTextValidationDoesNotRequireQuote(t *testing.T) {
	for _, unit := range []pricing.Unit{pricing.Request, pricing.Token, pricing.Tiered} {
		t.Run(string(unit), func(t *testing.T) {
			a := Activation{Capability: "text", Endpoint: "chat", Constraints: []byte(`{"activation_max_output_tokens":24}`),
				Price: pricing.Version{Rule: pricing.Rule{Unit: unit}}}
			validation, err := activationValidationContract(a)
			if err != nil || validation.Capability != "text" || validation.MaxOutputTokens != 24 {
				t.Fatalf("configured text validation contract: %+v, %v", validation, err)
			}
			if _, err := activationQuoteContract(a); !errors.Is(err, ErrReviewUnavailable) {
				t.Fatalf("text activation unexpectedly enabled a bounded quote: %v", err)
			}
			a.Constraints = []byte(`{"activation_max_output_tokens":0}`)
			if _, err := activationValidationContract(a); !errors.Is(err, ErrReviewUnavailable) {
				t.Fatalf("validation without an output limit: %v", err)
			}
		})
	}
}

func TestPlatformTextUnlimitedValidation(t *testing.T) {
	a := Activation{Capability: "text", Endpoint: "chat",
		Constraints: []byte(`{"platform_owned":true,"platform_text_unlimited_output":true}`),
		Price:       pricing.Version{Rule: pricing.Rule{Unit: pricing.Token}}}
	validation, err := activationValidationContract(a)
	if err != nil || !validation.UnlimitedTextOutput || validation.MaxOutputTokens != 0 {
		t.Fatalf("platform text validation: %+v, %v", validation, err)
	}
}

type activationQuoteRow struct{ values []any }

func (r activationQuoteRow) Scan(dest ...any) error {
	*dest[len(dest)-1].(*PriceSource) = PriceSource{}
	return (reviewTestRow{values: r.values}).Scan(dest[:len(dest)-1]...)
}

type quoteWriteTestTx struct {
	*listingTestTx
	evidenceSQL  string
	evidenceArgs []any
}

func (tx *quoteWriteTestTx) Exec(ctx context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	if strings.Contains(query, "INSERT INTO public.quote_usage_evidence") {
		tx.evidenceSQL, tx.evidenceArgs = query, args
	}
	return tx.listingTestTx.Exec(ctx, query, args...)
}

func TestBoundedQuoteWritesOnlyItsActualEvidenceSource(t *testing.T) {
	const (
		offering = "61667cb6-0aef-4b12-bdd4-d68d243ea672"
		contract = "61667cb6-0aef-4b12-bdd4-d68d243ea673"
		model    = "public-video"
		price    = "price-version"
	)
	now := time.Now().UTC()
	effective := now.Add(-time.Hour)
	rule := []byte(`{"unit":"second","per_second":"2"}`)
	parameters := json.RawMessage(`{"size":"720p","count":3}`)
	for _, configured := range []bool{false, true} {
		name, sourceRef := "reviewed_contract", "publication-review:"
		if configured {
			name, sourceRef = "activation_contract", "model-activation:"
		}
		t.Run(name, func(t *testing.T) {
			steps := []listingStep{{query: activationAvailabilityQuery, row: reviewTestRow{values: []any{configured}}}}
			if configured {
				steps = append(steps, listingStep{query: currentConfigurationAvailabilityQuery, row: reviewTestRow{values: []any{false}}})
				steps = append(steps, listingStep{query: "FOR SHARE OF p", row: activationQuoteRow{[]any{
					contract, "video_generation", "video_generation", "scope", "upstream-video", "12", []byte(activationQuoteVideoConstraints), []byte(`{}`),
					rule, price, offering, 1, effective, nil,
				}}})
			} else {
				steps = append(steps, listingStep{query: "FOR SHARE OF p,c,t", row: reviewTestRow{values: []any{
					offering, model, "Public Video", "", "video_generation", []byte(`{"size":"720p"}`), "second", "2 points per second", "12",
					contract, []byte(activationQuoteVideoConstraints), price, 1, effective, nil, rule,
				}}})
			}
			steps = append(steps, listingStep{query: "INSERT INTO public.quotes"}, listingStep{query: "INSERT INTO public.quote_usage_evidence"})
			tx := &quoteWriteTestTx{listingTestTx: &listingTestTx{t: t, steps: steps}}
			q, err := CreateReviewedQuoteTx(context.Background(), tx, "user", "", offering, model, parameters, now)
			if err != nil || q.QuotedPoints != "6.000000" || q.MaxPoints != "12.000000" || len(tx.steps) != 0 {
				t.Fatalf("bounded quote = %+v, %v", q, err)
			}
			hasActivation := strings.Contains(tx.evidenceSQL, "publication_review_id,activation_id") && strings.Contains(tx.evidenceSQL, "$8,NULL,$9,$10")
			if hasActivation != configured || !strings.Contains(tx.evidenceSQL, "'"+name+"'") || tx.evidenceArgs[3] != sourceRef+contract || tx.evidenceArgs[8] != contract {
				t.Fatalf("incorrect evidence source: %s (%v)", tx.evidenceSQL, tx.evidenceArgs)
			}
		})
	}
}

func TestQuoteDoesNotFallbackOnActivationStorageFailure(t *testing.T) {
	tx := &listingTestTx{t: t, steps: []listingStep{{query: activationAvailabilityQuery, row: reviewTestRow{err: errors.New("storage failed")}}}}
	if _, _, _, err := ReadReservationQuoteModel(context.Background(), tx, "public-video", time.Now()); !errors.Is(err, ErrCatalogStorage) {
		t.Fatalf("activation storage error unexpectedly fell back: %v", err)
	}
	if _, _, _, err := ReadReservationQuoteModel(context.Background(), tx, "", time.Now()); !errors.Is(err, ErrReviewUnavailable) {
		t.Fatalf("invalid model ID did not fail before DB lookup: %v", err)
	}
}

func TestReadValidationContractPrefersCurrentTextActivation(t *testing.T) {
	now := time.Now().UTC()
	const offering = "61667cb6-0aef-4b12-bdd4-d68d243ea672"
	tx := &listingTestTx{t: t, steps: []listingStep{
		{query: quoteAvailabilityQuery, row: reviewTestRow{values: []any{true}}},
		{query: "status='published' FOR SHARE", row: reviewTestRow{values: []any{offering}}},
		{query: activationAvailabilityQuery, row: reviewTestRow{values: []any{true}}},
		{query: currentConfigurationAvailabilityQuery, row: reviewTestRow{values: []any{false}}},
		{query: "FOR SHARE OF p", row: activationQuoteRow{[]any{
			"61667cb6-0aef-4b12-bdd4-d68d243ea673", "text", "chat", "scope", "upstream-text", "",
			[]byte(`{"activation_max_output_tokens":24}`), []byte(`{}`), []byte(`{"unit":"tiered"}`),
			"price-version", offering, 1, now.Add(-time.Hour), nil,
		}}},
	}}
	validation, err := ReadValidationContract(context.Background(), tx, "public-text", now)
	if err != nil || validation.Capability != "text" || validation.MaxOutputTokens != 24 || len(tx.steps) != 0 {
		t.Fatalf("read validation = %+v, %v", validation, err)
	}
}
