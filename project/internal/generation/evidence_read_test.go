package generation

import (
	"context"
	"errors"
	"testing"
	"time"

	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/wallet"
)

type evidenceReaderFunc func(context.Context, string, string) (QuoteEvidenceState, error)

func (f evidenceReaderFunc) ReadQuoteEvidence(ctx context.Context, quoteID, offeringID string) (QuoteEvidenceState, error) {
	return f(ctx, quoteID, offeringID)
}

func evidenceFixture(t *testing.T) (QuoteEvidenceInput, QuoteEvidenceState) {
	t.Helper()
	now := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	v := pricing.Version{ID: "price-1", OfferingID: "model-1", Number: 1,
		EffectiveAt: now.Add(-time.Hour), Rule: pricing.Rule{Unit: pricing.Image, PerImage: "2"}}
	c := pricing.Contract{ID: "review-1", Reviewed: true, TestPassed: true,
		Unit: pricing.Image, FixedMaximum: 4, PlatformMaximum: 8, ReviewMaxPoints: "8",
		AllowedParameters: map[string]pricing.ParameterSpec{"count": {Maximum: 4}, "size": {Values: []string{"small", "large"}}}}
	parameters := []byte(`{"size":"small","count":2}`)
	q, fingerprint, err := pricing.NewBoundedQuote(c, v, parameters, now, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	in := QuoteEvidenceInput{QuoteID: "quote-1", OfferingID: v.OfferingID, Quote: q, Price: v,
		StoredExpected: q.Expected, StoredMaximum: q.Maximum, StoredParameters: parameters,
		RequestParameters: []byte(`{"count":2,"size":"small"}`),
		StoredFingerprint: fingerprint, RequestFingerprint: fingerprint, Now: now}
	return in, QuoteEvidenceState{PublicationStatus: "published", CurrentPrice: v, Contract: c}
}

func TestVerifyQuoteEvidenceReadOnly(t *testing.T) {
	in, state := evidenceFixture(t)
	called := 0
	reader := evidenceReaderFunc(func(_ context.Context, quoteID, offeringID string) (QuoteEvidenceState, error) {
		called++
		if quoteID != in.QuoteID || offeringID != in.OfferingID {
			t.Fatalf("unexpected lookup %s %s", quoteID, offeringID)
		}
		return state, nil
	})
	if err := VerifyQuoteEvidence(context.Background(), reader, in); err != nil || called != 1 {
		t.Fatalf("valid read-only evidence rejected: %v (calls=%d)", err, called)
	}
}

func TestVerifyQuoteEvidenceRejectsMissingAndTamperedEvidence(t *testing.T) {
	base, state := evidenceFixture(t)
	low, _ := wallet.ParseAmount("7")
	other, _ := wallet.ParseAmount("3")
	cases := map[string]func(*QuoteEvidenceInput, *QuoteEvidenceState){
		"understated max":     func(i *QuoteEvidenceInput, _ *QuoteEvidenceState) { i.Quote.MaxPoints = low },
		"understated quoted":  func(i *QuoteEvidenceInput, _ *QuoteEvidenceState) { i.Quote.QuotedPoints = other },
		"missing expected":    func(i *QuoteEvidenceInput, _ *QuoteEvidenceState) { i.StoredExpected = pricing.Usage{} },
		"missing maximum":     func(i *QuoteEvidenceInput, _ *QuoteEvidenceState) { i.StoredMaximum = pricing.Usage{} },
		"changed expected":    func(i *QuoteEvidenceInput, _ *QuoteEvidenceState) { i.Quote.Expected.Images++ },
		"missing fingerprint": func(i *QuoteEvidenceInput, _ *QuoteEvidenceState) { i.StoredFingerprint = "" },
		"forged fingerprint": func(i *QuoteEvidenceInput, _ *QuoteEvidenceState) {
			i.StoredFingerprint = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		},
		"forged request hash": func(i *QuoteEvidenceInput, _ *QuoteEvidenceState) {
			i.RequestFingerprint = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		},
		"changed request": func(i *QuoteEvidenceInput, _ *QuoteEvidenceState) {
			i.RequestParameters = []byte(`{"count":3,"size":"small"}`)
		},
		"missing parameters":    func(i *QuoteEvidenceInput, _ *QuoteEvidenceState) { i.StoredParameters = nil },
		"expired":               func(i *QuoteEvidenceInput, _ *QuoteEvidenceState) { i.Now = i.Quote.ExpiresAt },
		"consumed":              func(_ *QuoteEvidenceInput, s *QuoteEvidenceState) { s.Consumed = true },
		"version changed":       func(_ *QuoteEvidenceInput, s *QuoteEvidenceState) { s.CurrentPrice.ID = "price-2" },
		"same ID changed price": func(i *QuoteEvidenceInput, _ *QuoteEvidenceState) { i.Price.Rule.PerImage = "1" },
		"unpublished":           func(_ *QuoteEvidenceInput, s *QuoteEvidenceState) { s.PublicationStatus = "draft" },
		"review revoked":        func(_ *QuoteEvidenceInput, s *QuoteEvidenceState) { s.Contract.Reviewed = false },
		"token bound unknown": func(i *QuoteEvidenceInput, s *QuoteEvidenceState) {
			i.Price.Rule.Unit = pricing.Token
			s.Contract.Unit = pricing.Token
		},
		"review contract changed":  func(_ *QuoteEvidenceInput, s *QuoteEvidenceState) { s.Contract.ID = "review-2" },
		"price rule changed":       func(i *QuoteEvidenceInput, _ *QuoteEvidenceState) { i.Price.Rule.PerImage = "3" },
		"missing version evidence": func(i *QuoteEvidenceInput, _ *QuoteEvidenceState) { i.Price.ID = "" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			in, witness := base, state
			mutate(&in, &witness)
			reader := evidenceReaderFunc(func(context.Context, string, string) (QuoteEvidenceState, error) { return witness, nil })
			if err := VerifyQuoteEvidence(context.Background(), reader, in); !errors.Is(err, ErrQuoteEvidence) {
				t.Fatalf("accepted %s: %v", name, err)
			}
		})
	}
	if err := VerifyQuoteEvidence(context.Background(), nil, base); !errors.Is(err, ErrQuoteEvidence) {
		t.Fatalf("missing witness accepted: %v", err)
	}
	reader := evidenceReaderFunc(func(context.Context, string, string) (QuoteEvidenceState, error) {
		return state, errors.New("no review row")
	})
	if err := VerifyQuoteEvidence(context.Background(), reader, base); !errors.Is(err, ErrQuoteEvidence) {
		t.Fatalf("failed witness accepted: %v", err)
	}
}
