// Package wallet implements exact six-decimal point accounting. No floating-point
// values enter the wallet or its PostgreSQL numeric columns.
package wallet

import (
	"errors"
	"math/big"
	"strings"
)

var ErrAmount = errors.New("invalid six-decimal point amount")

var maxMicro, _ = new(big.Int).SetString("99999999999999999999", 10) // numeric(20,6)
var million = big.NewInt(1000000)

// Amount is a signed integer number of micropoints. Do not mutate its internals.
type Amount struct{ micro big.Int }

// ParseAmount rejects external inputs having more than six fractional digits.
func ParseAmount(s string) (Amount, error) { return parseAmount(s, false) }

// TruncateCalculatedAmount truncates a computed decimal toward zero once at the
// posting boundary; intermediate pricing calculations must retain full precision.
func TruncateCalculatedAmount(s string) (Amount, error) { return parseAmount(s, true) }

func parseAmount(s string, truncate bool) (Amount, error) {
	var result Amount
	if s == "" || len(s) > 128 || strings.TrimSpace(s) != s {
		return result, ErrAmount
	}
	negative := false
	if s[0] == '-' {
		negative, s = true, s[1:]
	}
	parts := strings.Split(s, ".")
	if len(parts) > 2 || len(parts[0]) == 0 || (len(parts) == 2 && len(parts[1]) == 0) {
		return result, ErrAmount
	}
	for _, part := range parts {
		for _, c := range part {
			if c < '0' || c > '9' {
				return result, ErrAmount
			}
		}
	}
	fraction := ""
	if len(parts) == 2 {
		fraction = parts[1]
	}
	if len(fraction) > 6 {
		if !truncate {
			return result, ErrAmount
		}
		fraction = fraction[:6]
	}
	whole := new(big.Int)
	if _, ok := whole.SetString(parts[0], 10); !ok {
		return result, ErrAmount
	}
	whole.Mul(whole, million)
	fraction += strings.Repeat("0", 6-len(fraction))
	frac := new(big.Int)
	frac.SetString(fraction, 10)
	result.micro.Add(whole, frac)
	if result.micro.Cmp(maxMicro) > 0 {
		return Amount{}, ErrAmount
	}
	if negative {
		result.micro.Neg(&result.micro)
	}
	return result, nil
}

func (a Amount) String() string {
	negative := a.micro.Sign() < 0
	abs := new(big.Int).Abs(&a.micro)
	whole, frac := new(big.Int), new(big.Int)
	whole.QuoRem(abs, million, frac)
	s := whole.String() + "." + strings.Repeat("0", 6-len(frac.String())) + frac.String()
	if negative {
		return "-" + s
	}
	return s
}

func (a Amount) Sign() int        { return a.micro.Sign() }
func (a Amount) Cmp(b Amount) int { return a.micro.Cmp(&b.micro) }
func (a Amount) Add(b Amount) (Amount, error) {
	var v Amount
	v.micro.Add(&a.micro, &b.micro)
	if new(big.Int).Abs(&v.micro).Cmp(maxMicro) > 0 {
		return Amount{}, ErrAmount
	}
	return v, nil
}
func (a Amount) Neg() Amount { var v Amount; v.micro.Neg(&a.micro); return v }
