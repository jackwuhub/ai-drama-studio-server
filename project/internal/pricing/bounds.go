package pricing

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"ai-drama-studio-server/internal/wallet"
)

var ErrBounds = errors.New("unreviewed or unbounded pricing contract or parameters")

// ParameterError describes a client-correctable input using reviewed public limits.
type ParameterError struct {
	Field   string      `json:"field"`
	Message string      `json:"message"`
	Minimum uint64      `json:"minimum,omitempty"`
	Maximum uint64      `json:"maximum,omitempty"`
	Options []string    `json:"options,omitempty"`
	Fields  []string    `json:"fields,omitempty"`
	Pairs   [][2]string `json:"pairs,omitempty"`
}

func (e *ParameterError) Error() string { return e.Field + ": " + e.Message }
func (e *ParameterError) Unwrap() error { return ErrBounds }

var publicParameterName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]{0,63}$`)

func parameterError(field, message string, spec ParameterSpec) error {
	if !publicParameterName.MatchString(field) {
		field = "parameters"
	}
	return &ParameterError{Field: field, Message: message, Minimum: spec.Minimum, Maximum: spec.Maximum, Options: spec.Values}
}
func numberError(field string, spec ParameterSpec) error {
	if len(spec.Numbers) > 0 {
		e := parameterError(field, fmt.Sprintf("允许的整数选项为 %v", spec.Numbers), spec)
		return e
	}
	if spec.Step > 1 {
		return parameterError(field, fmt.Sprintf("需要 %d–%d 范围内符合步长 %d 的整数", max(uint64(1), spec.Minimum), spec.Maximum, spec.Step), spec)
	}
	return parameterError(field, fmt.Sprintf("需要 %d–%d 范围内的整数", max(uint64(1), spec.Minimum), spec.Maximum), spec)
}

// ParameterSpec is a server-side, reviewed specification. A numeric parameter
// has Maximum > 0 and defaults to a minimum of one. Only count determines
// the units of image and second pricing, and it cannot be optional there.
type ParameterSpec struct {
	Minimum   uint64   `json:"minimum,omitempty"`
	Maximum   uint64   `json:"maximum,omitempty"`
	Values    []string `json:"values,omitempty"`
	Numbers   []uint64 `json:"numbers,omitempty"`
	Shortcuts []uint64 `json:"shortcuts,omitempty"`
	Step      uint64   `json:"step,omitempty"`
	Optional  bool     `json:"optional,omitempty"`
	Default   string   `json:"default,omitempty"` // Canonical wire value, if configured.
	Boolean   bool     `json:"boolean,omitempty"`
}

func (s ParameterSpec) AcceptsNumber(n uint64) bool {
	return s.Maximum > 0 && n >= max(1, s.Minimum) && n <= s.Maximum &&
		(s.Step == 0 || (n-s.Minimum)%s.Step == 0) && (len(s.Numbers) == 0 || slices.Contains(s.Numbers, n))
}

// ParameterPairRule narrows two already-validated choices, including canonical
// decimal strings for an integer parameter. Optional
// on Contract so previously persisted bounds fingerprints remain unchanged.
type ParameterPairRule struct {
	Fields [2]string   `json:"fields"`
	Pairs  [][2]string `json:"pairs"`
}

func pairChoice(spec ParameterSpec, value string) (any, bool) {
	if spec.Boolean {
		return value == "true", value == "true" || value == "false"
	}
	if spec.Maximum > 0 {
		n, err := strconv.ParseUint(value, 10, 64)
		return n, err == nil && spec.AcceptsNumber(n) && strconv.FormatUint(n, 10) == value
	}
	for _, option := range spec.Values {
		if option == value {
			return value, true
		}
	}
	return nil, false
}

func (r ParameterPairRule) Values(parameters map[string]ParameterSpec, pair [2]string) (left, right any, ok bool) {
	l, lok := pairChoice(parameters[r.Fields[0]], pair[0])
	rval, rok := pairChoice(parameters[r.Fields[1]], pair[1])
	return l, rval, lok && rok
}

func (r ParameterPairRule) Valid(parameters map[string]ParameterSpec) bool {
	// Video resolution/duration schedules can contain more than 64 valid
	// combinations. Keep a bounded representation for untrusted contracts.
	if r.Fields[0] == r.Fields[1] || len(r.Pairs) < 1 || len(r.Pairs) > 1024 {
		return false
	}
	seen := map[[2]string]bool{}
	for _, pair := range r.Pairs {
		if seen[pair] {
			return false
		}
		seen[pair] = true
		if _, _, ok := r.Values(parameters, pair); !ok {
			return false
		}
	}
	return true
}

// Contract must be loaded from a trusted server-side review or immutable
// activation, never decoded from client JSON. Its FixedMaximum is a proved upper
// bound across EVERY permitted parameter combination (including sizes/quality);
// PlatformMaximum is the separately established hard platform limit.
// Token pricing is intentionally unsupported until a trusted exact tokenizer
// and a proved output bound are supplied; string length is not token usage.
type Contract struct {
	ID                   string
	Reviewed             bool
	TestPassed           bool
	Configured           bool `json:",omitempty"` // Omit for legacy review fingerprints.
	CurrentConfiguration bool `json:",omitempty"` // Identifies a quote on the model's single editable configuration.
	StatementOnly        bool `json:",omitempty"` // A quote on this contract is a hold estimate, not a final tariff or cap.
	FlexibleVideo        bool `json:",omitempty"`
	RequestSeconds       bool `json:",omitempty"` // Each request binds its own reservation, not a model-wide duration.
	OptionalSeconds      bool `json:",omitempty"` // Omitted seconds are reconciled from the provider ledger.
	Unit                 Unit
	AllowedParameters    map[string]ParameterSpec
	FixedMaximum         uint64
	PlatformMaximum      uint64
	ReviewMaxPoints      string
	VideoReferenceImage  bool
	ParameterPairs       []ParameterPairRule `json:",omitempty"`
	// Trusted, frozen rates by resolution. Not part of persisted quote evidence
	// or final settlement; the scalar rule must cover their highest rate.
	CatalogVideoQuoteRates map[string]string      `json:"-"`
	CatalogQuoteMarkup     string                 `json:"-"`
	CatalogVideoTariffs    map[string]VideoTariff `json:"-"`
}

type Bounds struct {
	Expected    Usage
	Maximum     Usage
	Fingerprint string // SHA-256 binds the contract, offering, price rule and parameters
}

// DeriveBounds rejects unknown dimensions, missing parameters, duplicate JSON
// keys, noninteger/negative/overflowing counts, and any unsupported unit. Its
// input is the server-normalized request JSON, NOT an upstream usage estimate.
// The JSON contains only approved parameter keys; review flags and maxima have
// no client-side representation. Enum effects on billable units MUST be proved
// by a per-model reviewer before setting FixedMaximum: this function cannot
// infer an upstream size/quality multiplier from labels.
func DeriveBounds(c Contract, v Version, normalizedJSON []byte) (Bounds, error) {
	var failure Bounds
	if c.FlexibleVideo {
		var err error
		c, err = flexibleVideoQuote(c, v, normalizedJSON)
		if err != nil {
			return failure, err
		}
	}

	if c.ID == "" || v.ID == "" || v.OfferingID == "" || !(c.Configured || c.Reviewed && c.TestPassed) || c.Unit != v.Rule.Unit ||
		c.FixedMaximum == 0 || c.PlatformMaximum == 0 || c.FixedMaximum > c.PlatformMaximum ||
		c.ReviewMaxPoints == "" || c.AllowedParameters == nil {
		return failure, ErrBounds
	}
	if c.Unit != Request && c.Unit != Image && c.Unit != Second {
		return failure, ErrBounds
	}
	if c.RequestSeconds && (!c.Configured || c.Unit != Second) || c.OptionalSeconds && !c.RequestSeconds {
		return failure, ErrBounds
	}
	if c.Unit == Request && c.FixedMaximum != 1 {
		return failure, ErrBounds
	}
	for name, spec := range c.AllowedParameters {
		if name == "" || name == "reviewed" || name == "test_passed" || name == "fixed_maximum" || name == "platform_maximum" || name == "review_max_points" || name == "usage" || name == "expected_usage" || name == "maximum_usage" || name == "price" || name == "unit" || name == "contract_id" || name == "version_id" ||
			c.Configured && name == "configured" ||
			name == "count" && c.Unit != Request && (spec.Maximum == 0 || spec.Optional && !c.OptionalSeconds) ||
			(spec.Step != 0 || len(spec.Numbers) != 0) && spec.Maximum == 0 ||
			spec.Minimum > spec.Maximum || (!spec.Boolean && (spec.Maximum == 0) == (len(spec.Values) == 0)) ||
			spec.Boolean && ((name != "audio" && name != "reference_video" && !IsMaterialPresencePrice(name)) || spec.Maximum != 0 || len(spec.Values) != 0) {
			return failure, ErrBounds
		}
		if spec.Default != "" {
			if _, ok := pairChoice(spec, spec.Default); !ok {
				return failure, ErrBounds
			}
		}
		for i, n := range spec.Numbers {
			if !spec.AcceptsNumber(n) || slices.Contains(spec.Numbers[:i], n) {
				return failure, ErrBounds
			}
		}
		seen := make(map[string]bool, len(spec.Values))
		for _, value := range spec.Values {
			if value == "" || seen[value] {
				return failure, ErrBounds
			}
			seen[value] = true
		}
	}
	if c.Unit != Request {
		count, ok := c.AllowedParameters["count"]
		if !ok || count.Maximum != c.FixedMaximum {
			return failure, ErrBounds
		}
	}
	if len(normalizedJSON) == 0 || len(normalizedJSON) > 64<<10 {
		return failure, ErrBounds
	}
	dec := json.NewDecoder(bytes.NewReader(normalizedJSON))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return failure, ErrBounds
	}
	values := make(map[string]any, len(c.AllowedParameters))
	var units uint64 = 1
	for dec.More() {
		keyToken, err := dec.Token()
		if err != nil {
			return failure, ErrBounds
		}
		key, ok := keyToken.(string)
		if !ok {
			return failure, ErrBounds
		}
		spec, allowed := c.AllowedParameters[key]
		if !allowed {
			return failure, parameterError(key, "不支持此参数，请移除该字段", ParameterSpec{})
		}
		if values[key] != nil {
			return failure, parameterError(key, "参数重复", spec)
		}
		value, err := dec.Token()
		if err != nil {
			return failure, ErrBounds
		}
		if spec.Boolean {
			v, ok := value.(bool)
			if !ok {
				return failure, parameterError(key, "需要布尔值", spec)
			}
			values[key] = v
		} else if spec.Maximum > 0 {
			n, isNumber := value.(json.Number)
			if !isNumber {
				return failure, numberError(key, spec)
			}
			parsed, err := strconv.ParseUint(string(n), 10, 64)
			if err != nil || !spec.AcceptsNumber(parsed) {
				return failure, numberError(key, spec)
			}
			if key == "count" {
				units = parsed
			}
			values[key] = parsed
		} else {
			s, isString := value.(string)
			if !isString {
				return failure, parameterError(key, "需要字符串选项", spec)
			}
			valid := false
			for _, allowedValue := range spec.Values {
				valid = valid || s == allowedValue
			}
			if !valid {
				return failure, parameterError(key, "允许的选项为 "+strings.Join(spec.Values, "、"), spec)
			}
			values[key] = s
		}
	}
	for name, spec := range c.AllowedParameters {
		if values[name] == nil && !spec.Optional {
			return failure, parameterError(name, "缺少必填参数", spec)
		}
	}
	for _, rule := range c.ParameterPairs {
		if !rule.Valid(c.AllowedParameters) {
			return failure, ErrBounds
		}
		if values[rule.Fields[0]] == nil || values[rule.Fields[1]] == nil {
			continue
		}
		found := false
		for _, pair := range rule.Pairs {
			left, right, ok := rule.Values(c.AllowedParameters, pair)
			if ok && left == values[rule.Fields[0]] && right == values[rule.Fields[1]] {
				found = true
				break
			}
		}
		if !found {
			return failure, parameterError(strings.Join(rule.Fields[:], " / "), "参数组合不受支持，请检查联动限制", ParameterSpec{})
		}
	}
	if tok, err = dec.Token(); err != nil || tok != json.Delim('}') {
		return failure, ErrBounds
	}
	if _, err = dec.Token(); err != io.EOF {
		return failure, ErrBounds
	}
	var expected, maximum Usage
	switch c.Unit {
	case Request:
		expected.Requests, maximum.Requests = 1, 1
	case Image:
		expected.Images, maximum.Images = units, c.FixedMaximum
	case Second:
		expected.Seconds, maximum.Seconds = units, c.FixedMaximum
		if c.OptionalSeconds && values["count"] == nil {
			expected.Seconds = 0
		} else if c.RequestSeconds {
			maximum.Seconds = units
		}
	}
	cap, err := wallet.ParseAmount(c.ReviewMaxPoints)
	if err != nil || cap.Sign() < 0 {
		return failure, ErrBounds
	}
	maximumPoints, err := Calculate(v.Rule, maximum)
	if err != nil || maximumPoints.Cmp(cap) > 0 {
		return failure, ErrBounds
	}
	canonical, err := json.Marshal(struct {
		Contract   Contract       `json:"contract"`
		VersionID  string         `json:"version_id"`
		OfferingID string         `json:"offering_id"`
		Rule       Rule           `json:"rule"`
		Expected   Usage          `json:"expected"`
		Maximum    Usage          `json:"maximum"`
		Parameters map[string]any `json:"parameters"`
	}{c, v.ID, v.OfferingID, v.Rule, expected, maximum, values})
	if err != nil {
		return failure, ErrBounds
	}
	digest := sha256.Sum256(canonical)
	return Bounds{expected, maximum, hex.EncodeToString(digest[:])}, nil
}

// Expand a statement-billed video contract for this request only.
func flexibleVideoQuote(c Contract, v Version, raw []byte) (Contract, error) {
	if !c.StatementOnly || c.Unit != Second && c.Unit != Request {
		return c, ErrBounds
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return c, ErrBounds
	}
	c.AllowedParameters = maps.Clone(c.AllowedParameters)
	c.ParameterPairs = nil
	if count, ok := c.AllowedParameters["count"]; ok {
		var seconds uint64
		if fields["count"] != nil || c.Unit == Second && !c.OptionalSeconds {
			if json.Unmarshal(fields["count"], &seconds) != nil || seconds == 0 || seconds > 9007199254740991 {
				return c, ErrBounds
			}
			count.Minimum, count.Maximum, count.Step, count.Numbers, count.Default = 1, seconds, 0, nil, ""
			c.AllowedParameters["count"] = count
			if c.Unit == Second {
				c.FixedMaximum, c.PlatformMaximum = seconds, seconds
			}
		}
	}
	for name, spec := range c.AllowedParameters {
		if len(spec.Values) == 0 || fields[name] == nil {
			continue
		}
		var value string
		if json.Unmarshal(fields[name], &value) != nil || value == "" || len(value) > 256 {
			return c, ErrBounds
		}
		spec.Values, spec.Default = []string{value}, ""
		c.AllowedParameters[name] = spec
	}
	usage := Usage{Requests: 1}
	if c.Unit == Second {
		usage = Usage{Seconds: c.FixedMaximum}
	}
	maximum, err := Calculate(v.Rule, usage)
	if err != nil || maximum.Sign() < 0 {
		return c, ErrBounds
	}
	c.ReviewMaxPoints = maximum.String()
	return c, nil
}

// NewBoundedQuote integrates the reviewed specification with NewQuote's exact
// fixed-point pricing and version/expiry validation. Persist the fingerprint
// with the quote to bind execution to these same normalized parameters.
func NewBoundedQuote(c Contract, v Version, normalizedJSON []byte, now, expires time.Time) (Quote, string, error) {
	b, err := DeriveBounds(c, v, normalizedJSON)
	if err != nil {
		return Quote{}, "", err
	}
	q, err := NewQuote(v, b.Expected, b.Maximum, now, expires)
	if err != nil {
		return Quote{}, "", err
	}
	cap, err := wallet.ParseAmount(c.ReviewMaxPoints)
	if err != nil || q.MaxPoints.Cmp(cap) > 0 {
		return Quote{}, "", ErrBounds
	}
	return q, b.Fingerprint, nil
}

// MediaReservation selects the provisional debit to hold, not a settlement
// tariff. It assumes the caller has independently derived/verified b against
// this server-side contract and normalized request. When a permitted dimension
// is absent, the frozen scalar upper bound remains the reservation rate.
func MediaReservation(c Contract, v Version, normalizedJSON []byte, expected, maximum Usage) (wallet.Amount, error) {
	var zero wallet.Amount
	if v.Rule.MediaPrices != nil || v.Rule.AdditivePrices != nil {
		rule, err := SelectMediaRule(v.Rule, normalizedJSON)
		if err == ErrUsage && v.Rule.MediaPrices != nil {
			rule, err = v.Rule, nil
			rule.MediaPrices = nil // A legacy schedule has no recoverable base rate.
		}
		if err != nil {
			return zero, err
		}
		v.Rule = rule
	}
	if c.FlexibleVideo {
		var err error
		c, err = flexibleVideoQuote(c, v, normalizedJSON)
		if err != nil {
			return zero, err
		}
		if len(c.CatalogVideoQuoteRates) > 0 {
			var fields struct {
				Resolution string `json:"resolution"`
			}
			_ = json.Unmarshal(normalizedJSON, &fields)
			if rate, ok := c.CatalogVideoQuoteRates[fields.Resolution]; ok {
				c.CatalogVideoQuoteRates = map[string]string{fields.Resolution: rate}
			} else {
				c.CatalogVideoQuoteRates = nil
			}
		}
		if len(c.CatalogVideoTariffs) > 0 {
			var fields struct {
				Resolution string `json:"resolution"`
			}
			_ = json.Unmarshal(normalizedJSON, &fields)
			if tariff, ok := c.CatalogVideoTariffs[fields.Resolution]; ok {
				c.CatalogVideoTariffs = map[string]VideoTariff{fields.Resolution: tariff}
			} else {
				c.CatalogVideoTariffs = nil
			}
		}
	}

	if c.Unit != v.Rule.Unit || c.Unit != Request && c.Unit != Image && c.Unit != Second {
		return zero, ErrBounds
	}
	usage := expected
	if c.Unit == Second && usage.Seconds == 0 {
		if !c.OptionalSeconds || maximum.Seconds != c.FixedMaximum || c.FixedMaximum > c.PlatformMaximum {
			return zero, ErrBounds
		}
		// Explicit or materialized defaults are already in expected. If none
		// reached the wire, only the verified maximum covers the omission.
		usage.Seconds = maximum.Seconds
	}
	scalar, err := Calculate(v.Rule, usage)
	if err != nil || scalar.Sign() < 0 {
		return zero, ErrBounds
	}
	if len(c.CatalogVideoTariffs) != 0 {
		if !c.StatementOnly {
			return zero, ErrBounds
		}
		var fields struct {
			Resolution *string `json:"resolution"`
		}
		if json.Unmarshal(normalizedJSON, &fields) != nil {
			return zero, ErrBounds
		}
		resolutions := c.AllowedParameters["resolution"].Values
		if len(resolutions) == 0 || len(resolutions) != len(c.CatalogVideoTariffs) {
			return zero, ErrBounds
		}
		selected := c.AllowedParameters["resolution"].Default
		if fields.Resolution != nil {
			selected = *fields.Resolution
		}
		if selected == "" && len(resolutions) == 1 {
			selected = resolutions[0]
		}
		for _, res := range resolutions {
			t, ok := c.CatalogVideoTariffs[res]
			if !ok || !t.Valid() || t.Unit != c.Unit {
				return zero, ErrBounds
			}
		}
		tariff, ok := c.CatalogVideoTariffs[selected]
		if !ok {
			return zero, ErrBounds
		}
		amount, err := videoTariffAmount(tariff, usage.Seconds, 0, c.CatalogQuoteMarkup, true)
		if err != nil || amount.Sign() < 0 || amount.Cmp(scalar) > 0 {
			return zero, ErrBounds
		}
		return amount, nil
	}
	if len(c.CatalogVideoQuoteRates) == 0 {
		return scalar, nil
	}
	if !c.StatementOnly || c.Unit != Second {
		return zero, ErrBounds
	}
	markup, ok := mediaReservationDecimal(c.CatalogQuoteMarkup)
	if !ok || markup.Cmp(big.NewRat(10000, 1)) > 0 {
		return zero, ErrBounds
	}
	markup.Quo(markup, big.NewRat(100, 1)).Add(markup, big.NewRat(1, 1))
	var fields struct {
		Resolution *string `json:"resolution"`
	}
	if json.Unmarshal(normalizedJSON, &fields) != nil {
		return zero, ErrBounds
	}
	resolutions := c.AllowedParameters["resolution"].Values
	if len(resolutions) == 0 || len(resolutions) != len(c.CatalogVideoQuoteRates) {
		return zero, ErrBounds
	}
	selection := ""
	if fields.Resolution != nil {
		selection = *fields.Resolution
		if !slices.Contains(resolutions, selection) {
			return zero, ErrBounds
		}
	}
	var selected wallet.Amount
	selectedFound := false
	for _, resolution := range resolutions {
		rate, ok := mediaReservationDecimal(c.CatalogVideoQuoteRates[resolution])
		if !ok || rate.Sign() < 0 {
			return zero, ErrBounds
		}
		rate.Mul(rate, markup)
		amount, err := mediaReservationAmount(rate, usage.Seconds, scalar)
		if err != nil {
			return zero, err
		}
		if resolution == selection {
			selected = amount
			selectedFound = true
		}
	}
	if !selectedFound {
		return scalar, nil // Allowed omission; reserve the frozen highest tier.
	}
	return selected, nil
}

func mediaReservationDecimal(raw string) (*big.Rat, bool) {
	if _, err := wallet.ParseAmount(raw); err != nil {
		return nil, false
	}
	n, ok := new(big.Rat).SetString(raw)
	return n, ok && n.Sign() >= 0
}

func mediaReservationAmount(rate *big.Rat, units uint64, ceiling wallet.Amount) (wallet.Amount, error) {
	amount := new(big.Rat).Mul(rate, big.NewRat(1_000_000, 1))
	micros, remainder := new(big.Int), new(big.Int)
	micros.QuoRem(amount.Num(), amount.Denom(), remainder)
	if remainder.Sign() != 0 {
		micros.Add(micros, big.NewInt(1))
	}
	unitRate := new(big.Rat).SetFrac(micros, big.NewInt(1_000_000)).FloatString(6)
	held, err := Calculate(Rule{Unit: Second, PerSecond: unitRate}, Usage{Seconds: units})
	if err != nil || held.Sign() < 0 || held.Cmp(ceiling) > 0 {
		return wallet.Amount{}, ErrBounds
	}
	return held, nil
}
