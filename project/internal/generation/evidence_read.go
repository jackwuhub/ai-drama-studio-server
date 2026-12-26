package generation

import (
	"context"
	"errors"
	"time"

	"ai-drama-studio-server/internal/pricing"
)

var ErrQuoteEvidence = errors.New("quote evidence missing or inconsistent")

// QuoteEvidenceState is read by a trusted, server-side adapter, not decoded
// from a request. The adapter must independently query the current publication
// review, executable price version and quote consumption state.
type QuoteEvidenceState struct {
	PublicationStatus string
	CurrentPrice      pricing.Version
	Contract          pricing.Contract
	Consumed          bool
}

type QuoteEvidenceReader interface {
	ReadQuoteEvidence(ctx context.Context, quoteID, offeringID string) (QuoteEvidenceState, error)
}

// QuoteEvidenceInput contains independently persisted seven-dimensional usage,
// the persisted parameter snapshot and fingerprint, and the actual request's
// normalized parameters and fingerprint. None of these may be copied from a
// client assertion. Now must be server time. Quote and Price must be loaded
// from independently reviewed durable records; this function verifies values,
// not their provenance or the caller's authorization.
type QuoteEvidenceInput struct {
	QuoteID, OfferingID                   string
	Quote                                 pricing.Quote
	Price                                 pricing.Version
	contract                              pricing.Contract // populated by the trusted repository after verification
	StoredExpected, StoredMaximum         pricing.Usage
	StoredParameters, RequestParameters   []byte
	StoredFingerprint, RequestFingerprint string
	Now                                   time.Time
}

// VerifyQuoteEvidence is read-only. Reservation callers must enforce
// authentication and permissions and hold the required locks in the same
// transaction that consumes the quote, creates the job and reserves funds.
func VerifyQuoteEvidence(ctx context.Context, reader QuoteEvidenceReader, in QuoteEvidenceInput) error {
	if reader == nil || in.QuoteID == "" || in.OfferingID == "" || in.Now.IsZero() ||
		len(in.StoredParameters) == 0 || len(in.RequestParameters) == 0 ||
		!storeDigest.MatchString(in.StoredFingerprint) || !storeDigest.MatchString(in.RequestFingerprint) ||
		in.Quote.Expected != in.StoredExpected || in.Quote.Maximum != in.StoredMaximum ||
		in.Price.ID == "" || in.Price.Number < 1 || in.Price.EffectiveAt.IsZero() || in.Now.Before(in.Price.EffectiveAt) ||
		in.Price.OfferingID != in.OfferingID {
		return ErrQuoteEvidence
	}
	state, err := reader.ReadQuoteEvidence(ctx, in.QuoteID, in.OfferingID)
	if err != nil || state.PublicationStatus != "published" || !state.CurrentPrice.Equal(in.Price) ||
		state.Consumed || pricing.ValidateQuoteUse(in.Quote, in.Price, in.OfferingID, in.Now, state.Consumed) != nil {
		return ErrQuoteEvidence
	}
	stored, err := pricing.DeriveBounds(state.Contract, in.Price, in.StoredParameters)
	if err != nil || stored.Expected != in.StoredExpected || stored.Maximum != in.StoredMaximum ||
		stored.Fingerprint != in.StoredFingerprint {
		return ErrQuoteEvidence
	}
	request, err := pricing.DeriveBounds(state.Contract, in.Price, in.RequestParameters)
	if err != nil || request.Fingerprint != in.RequestFingerprint || request.Fingerprint != stored.Fingerprint {
		return ErrQuoteEvidence
	}
	quoted, err := pricing.Calculate(in.Price.Rule, in.StoredExpected)
	if err != nil || quoted.Cmp(in.Quote.QuotedPoints) != 0 {
		return ErrQuoteEvidence
	}
	maximum, err := pricing.Calculate(in.Price.Rule, in.StoredMaximum)
	if err != nil || maximum.Cmp(in.Quote.MaxPoints) != 0 {
		return ErrQuoteEvidence
	}
	return nil
}
