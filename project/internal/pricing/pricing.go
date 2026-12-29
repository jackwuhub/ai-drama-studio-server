// Package pricing calculates platform point prices from an explicitly approved,
// immutable price version. It never derives a customer price from an upstream
// catalog or floating-point values. Database locking and usage verification are
// the responsibility of the caller.
package pricing

import (
	"errors"
	"math/big"
	"reflect"
	"regexp"
	"strings"
	"time"

	"ai-drama-studio-server/internal/wallet"
)

var ErrRule = errors.New("unsupported or invalid pricing rule")
var ErrUsage = errors.New("usage exceeds approved specification")
var ErrVersion = errors.New("price version mismatch or not effective")
var ErrQuote = errors.New("quote expired, consumed, or mismatched")

// Unit identifies the billing dimension. Tiered is a ledger-only rule; it is
// not executable by the local calculator or reservation quote path.
type Unit string

const (
	Request Unit = "request"
	Image   Unit = "image"
	Second  Unit = "second"
	Token   Unit = "token"
	Tiered  Unit = "tiered"
)

// Rule contains CUSTOMER prices in points (not upstream costs). In split token
// rules an omitted cache rate is skipped; an explicit "0" is a known zero rate. Prices
// have at most six fractional places, except explicit two-rate per-million
// prices, which retain up to fourteen fractional places for exact markup.
// Historical token prices use four separate per-thousand rates.
// The ledger-only Tiered marker has no local prices.
type Rule struct {
	Unit                    Unit            `json:"unit"`
	PerRequest              string          `json:"per_request,omitempty"`
	PerImage                string          `json:"per_image,omitempty"`
	PerSecond               string          `json:"per_second,omitempty"`
	Per1000UncachedInput    string          `json:"per_1000_uncached_input,omitempty"`
	Per1000Output           string          `json:"per_1000_output,omitempty"`
	Per1000CacheRead        string          `json:"per_1000_cache_read,omitempty"`
	Per1000CacheWrite       string          `json:"per_1000_cache_write,omitempty"`
	Per1000000UncachedInput string          `json:"per_1000000_uncached_input,omitempty"`
	Per1000000CacheRead     string          `json:"per_1000000_cache_read,omitempty"`
	Per1000000CacheWrite    string          `json:"per_1000000_cache_write,omitempty"`
	Per1000000Input         string          `json:"per_1000000_input,omitempty"`
	Per1000000Output        string          `json:"per_1000000_output,omitempty"`
	MediaPrices             *MediaPrices    `json:"media_prices,omitempty"`
	AdditivePrices          *AdditivePrices `json:"additive_prices,omitempty"`
	submissionFee           string          // Resolved per-request surcharge, never persisted.
}

// IsTiered reports whether r is a ledger-only marker with no local rates.
func (r Rule) IsTiered() bool { return r == (Rule{Unit: Tiered}) }

// MillionTokenRates converts a legacy four-rate rule without changing its value.
// Historical rules remain readable and are never rewritten in place.
func (r Rule) MillionTokenRates() Rule {
	if r.Unit != Token || r.Per1000UncachedInput == "" || r.Per1000000UncachedInput != "" {
		return r
	}
	convert := func(value string) string {
		if value == "" {
			return ""
		}
		n, ok := new(big.Rat).SetString(value)
		if !ok {
			return ""
		}
		n.Mul(n, big.NewRat(1000, 1))
		return strings.TrimRight(strings.TrimRight(n.FloatString(14), "0"), ".")
	}
	r.Per1000000UncachedInput, r.Per1000000Output = convert(r.Per1000UncachedInput), convert(r.Per1000Output)
	r.Per1000000CacheRead, r.Per1000000CacheWrite = convert(r.Per1000CacheRead), convert(r.Per1000CacheWrite)
	r.Per1000UncachedInput, r.Per1000Output, r.Per1000CacheRead, r.Per1000CacheWrite = "", "", "", ""
	return r
}

// IsFourRateMillionToken identifies split token pricing. The two independent
// cache rates are optional; the uncached input and output rates are required.
func (r Rule) IsFourRateMillionToken() bool {
	return r.Per1000000UncachedInput != "" && r.Per1000000Output != "" &&
		r == (Rule{Unit: Token, Per1000000UncachedInput: r.Per1000000UncachedInput,
			Per1000000Output: r.Per1000000Output, Per1000000CacheRead: r.Per1000000CacheRead,
			Per1000000CacheWrite: r.Per1000000CacheWrite})
}

// IsTwoRateToken reports whether the rule has exactly the per-million fields.
// These prices cover aggregate input (including cached tokens once) and output.
func (r Rule) IsTwoRateToken() bool {
	return r.Per1000000Input != "" && r.Per1000000Output != "" &&
		r == (Rule{Unit: Token, Per1000000Input: r.Per1000000Input, Per1000000Output: r.Per1000000Output})
}

type Version struct {
	ID          string
	OfferingID  string
	Number      int
	EffectiveAt time.Time
	RetiredAt   time.Time // zero means still available for new quotes
	Rule        Rule
}

// Equal compares the complete frozen version, including any media schedule.
func (v Version) Equal(other Version) bool {
	if !reflect.DeepEqual(v.Rule, other.Rule) {
		return false
	}
	v.Rule, other.Rule = Rule{}, Rule{}
	return v == other
}

// Usage consists of independently verified chargeable units; callers must
// normalize upstream token usage into disjoint uncached/cache categories.
type Usage struct {
	Requests      uint64
	Images        uint64
	Seconds       uint64
	UncachedInput uint64
	Output        uint64
	CacheRead     uint64
	CacheWrite    uint64
}

// Quote freezes the price version, validated maximum units, and reservation.
// Store it transactionally with the validated request parameters. A quote alone
// does not authenticate a user or certify that usage came from the upstream.
type Quote struct {
	VersionID    string
	OfferingID   string
	Expected     Usage
	Maximum      Usage
	QuotedPoints wallet.Amount
	MaxPoints    wallet.Amount
	ExpiresAt    time.Time
}

var decimal = regexp.MustCompile(`^(0|[1-9][0-9]*)(\.[0-9]{1,6})?$`)
var perMillionDecimal = regexp.MustCompile(`^(0|[1-9][0-9]{0,13})(\.[0-9]{1,14})?$`)

func price(s string) (*big.Rat, error) {
	if len(s) > 128 || !decimal.MatchString(s) {
		return nil, ErrRule
	}
	if _, err := wallet.ParseAmount(s); err != nil {
		return nil, ErrRule
	}
	v, ok := new(big.Rat).SetString(s)
	if !ok {
		return nil, ErrRule
	}
	return v, nil
}

func zeroOther(u Usage, unit Unit) bool {
	switch unit {
	case Request:
		return u.Images == 0 && u.Seconds == 0 && u.UncachedInput == 0 && u.Output == 0 && u.CacheRead == 0 && u.CacheWrite == 0
	case Image:
		return u.Requests == 0 && u.Seconds == 0 && u.UncachedInput == 0 && u.Output == 0 && u.CacheRead == 0 && u.CacheWrite == 0
	case Second:
		return u.Requests == 0 && u.Images == 0 && u.UncachedInput == 0 && u.Output == 0 && u.CacheRead == 0 && u.CacheWrite == 0
	case Token:
		return u.Requests == 0 && u.Images == 0 && u.Seconds == 0
	default:
		return false
	}
}

func within(a, b Usage) bool {
	return a.Requests <= b.Requests && a.Images <= b.Images && a.Seconds <= b.Seconds &&
		a.UncachedInput <= b.UncachedInput && a.Output <= b.Output &&
		a.CacheRead <= b.CacheRead && a.CacheWrite <= b.CacheWrite
}

func validRule(r Rule) bool {
	if !r.validMediaPrices() || !r.validAdditivePrices() {
		return false
	}
	r.MediaPrices = nil
	r.AdditivePrices = nil
	r.submissionFee = ""
	if r.Per1000000UncachedInput != "" || r.Per1000000CacheRead != "" || r.Per1000000CacheWrite != "" {
		return r.IsFourRateMillionToken()
	}
	if r.Per1000000Input != "" || r.Per1000000Output != "" {
		return r.IsTwoRateToken()
	}
	switch r.Unit {
	case Request:
		return r.PerRequest != "" && r.PerImage == "" && r.PerSecond == "" && r.Per1000UncachedInput == "" && r.Per1000Output == "" && r.Per1000CacheRead == "" && r.Per1000CacheWrite == ""
	case Image:
		return r.PerImage != "" && r.PerRequest == "" && r.PerSecond == "" && r.Per1000UncachedInput == "" && r.Per1000Output == "" && r.Per1000CacheRead == "" && r.Per1000CacheWrite == ""
	case Second:
		return r.PerSecond != "" && r.PerRequest == "" && r.PerImage == "" && r.Per1000UncachedInput == "" && r.Per1000Output == "" && r.Per1000CacheRead == "" && r.Per1000CacheWrite == ""
	case Token:
		return r.PerRequest == "" && r.PerImage == "" && r.PerSecond == "" && r.Per1000UncachedInput != "" && r.Per1000Output != ""
	default:
		return false
	}
}

// Calculate retains the exact rational sum across all charge dimensions and
// truncates toward zero only once, at the six-decimal posting boundary.
func Calculate(r Rule, u Usage) (wallet.Amount, error) {
	if r.AdditivePrices != nil {
		var err error
		r, err = maximumAdditiveRule(r)
		if err != nil {
			return wallet.Amount{}, err
		}
	}
	if !validRule(r) {
		return wallet.Amount{}, ErrRule
	}
	if !zeroOther(u, r.Unit) {
		return wallet.Amount{}, ErrUsage
	}
	total := new(big.Rat)
	type chargeItem struct {
		count       uint64
		rate        string
		denominator int64
	}
	var items []chargeItem
	switch r.Unit {
	case Request:
		items = []chargeItem{{u.Requests, r.PerRequest, 1}}
	case Image:
		items = []chargeItem{{u.Images, r.PerImage, 1}}
	case Second:
		items = []chargeItem{{u.Seconds, r.PerSecond, 1}}
	case Token:
		if r.IsFourRateMillionToken() {
			items = []chargeItem{{u.UncachedInput, r.Per1000000UncachedInput, 1_000_000}, {u.Output, r.Per1000000Output, 1_000_000},
				{u.CacheRead, r.Per1000000CacheRead, 1_000_000}, {u.CacheWrite, r.Per1000000CacheWrite, 1_000_000}}
		} else if r.IsTwoRateToken() {
			input := u.UncachedInput + u.CacheRead
			if input < u.UncachedInput || input+u.CacheWrite < input {
				return wallet.Amount{}, ErrUsage
			}
			items = []chargeItem{{input + u.CacheWrite, r.Per1000000Input, 1_000_000}, {u.Output, r.Per1000000Output, 1_000_000}}
		} else {
			items = []chargeItem{{u.UncachedInput, r.Per1000UncachedInput, 1000}, {u.Output, r.Per1000Output, 1000},
				{u.CacheRead, r.Per1000CacheRead, 1000}, {u.CacheWrite, r.Per1000CacheWrite, 1000}}
		}
	}
	for _, item := range items {
		if item.rate == "" {
			// Only validated split token rules can have an omitted rate.
			continue
		}
		var rate *big.Rat
		if item.denominator == 1_000_000 {
			if len(item.rate) > 29 || !perMillionDecimal.MatchString(item.rate) {
				return wallet.Amount{}, ErrRule
			}
			rate, _ = new(big.Rat).SetString(item.rate)
		} else {
			var err error
			rate, err = price(item.rate)
			if err != nil {
				return wallet.Amount{}, err
			}
		}
		term := new(big.Rat).Mul(rate, new(big.Rat).SetInt(new(big.Int).SetUint64(item.count)))
		total.Add(total, term.Quo(term, big.NewRat(item.denominator, 1)))
	}
	if r.submissionFee != "" && u != (Usage{}) {
		fee, err := price(r.submissionFee)
		if err != nil {
			return wallet.Amount{}, err
		}
		total.Add(total, fee)
	}
	// Quotient of positive integers is exactly truncation toward zero. Check the
	// numeric(20,6) bound before converting to a bounded wallet amount.
	micro := new(big.Rat).Mul(total, big.NewRat(1000000, 1))
	n := new(big.Int).Quo(micro.Num(), micro.Denom())
	max := new(big.Int).Sub(new(big.Int).Exp(big.NewInt(10), big.NewInt(20), nil), big.NewInt(1))
	if n.Cmp(max) > 0 {
		return wallet.Amount{}, wallet.ErrAmount
	}
	whole, fraction := new(big.Int), new(big.Int)
	whole.QuoRem(n, big.NewInt(1000000), fraction)
	s := whole.String() + "."
	f := fraction.String()
	for len(f) < 6 {
		f = "0" + f
	}
	return wallet.ParseAmount(s + f)
}

// NewQuote accepts only an effective, explicitly approved price version and a
// specification with a finite maximum. Expiry is controlled by the caller.
func NewQuote(v Version, expected, maximum Usage, now, expires time.Time) (Quote, error) {
	if v.ID == "" || v.OfferingID == "" || v.Number < 1 || v.EffectiveAt.IsZero() ||
		now.Before(v.EffectiveAt) || (!v.RetiredAt.IsZero() && !now.Before(v.RetiredAt)) ||
		!v.RetiredAt.IsZero() && !v.RetiredAt.After(v.EffectiveAt) {
		return Quote{}, ErrVersion
	}
	if !expires.After(now) || !within(expected, maximum) || !zeroOther(maximum, v.Rule.Unit) {
		return Quote{}, ErrUsage
	}
	// A zero maximum cannot justify a preauthorization, even for a free call.
	if maximum == (Usage{}) {
		return Quote{}, ErrUsage
	}
	quoted, err := Calculate(v.Rule, expected)
	if err != nil {
		return Quote{}, err
	}
	limit, err := Calculate(v.Rule, maximum)
	if err != nil {
		return Quote{}, err
	}
	return Quote{v.ID, v.OfferingID, expected, maximum, quoted, limit, expires}, nil
}

// ValidateQuoteUse does not require a version still active for NEW requests:
// a retired version remains frozen for a previously issued unexpired quote.
// Call in the same transaction that consumes the quote and reserves MaxPoints.
func ValidateQuoteUse(q Quote, v Version, offeringID string, now time.Time, consumed bool) error {
	if consumed || q.VersionID == "" || q.VersionID != v.ID || q.OfferingID == "" ||
		q.OfferingID != v.OfferingID || q.OfferingID != offeringID || !now.Before(q.ExpiresAt) ||
		q.MaxPoints.Sign() < 0 || q.QuotedPoints.Sign() < 0 || q.QuotedPoints.Cmp(q.MaxPoints) > 0 {
		return ErrQuote
	}
	return nil
}

// Settle caps verified disjoint usage by the original specification AND its
// frozen reservation. Missing/unknown usage is not represented as a free call;
// the caller must await reconciliation rather than passing zero usage blindly.
func Settle(q Quote, v Version, verified Usage) (wallet.Amount, error) {
	if q.VersionID == "" || q.VersionID != v.ID || q.OfferingID != v.OfferingID {
		return wallet.Amount{}, ErrVersion
	}
	if !within(verified, q.Maximum) {
		return wallet.Amount{}, ErrUsage
	}
	points, err := Calculate(v.Rule, verified)
	if err != nil {
		return wallet.Amount{}, err
	}
	if points.Cmp(q.MaxPoints) > 0 {
		return wallet.Amount{}, ErrUsage
	}
	return points, nil
}
