package pricing

import (
	"math/big"

	"ai-drama-studio-server/internal/wallet"
)

// VideoTariff describes independently priced quantities in a supplier catalog.
// Rates are CNY decimals. A reference duration is measured in milliseconds
// from validated source media. Supplier statements remain authoritative.
type VideoTariff struct {
	Unit               Unit   `json:"unit"`
	Base               string `json:"base"`
	RequestFee         string `json:"request_fee,omitempty"`
	ReferencePerSecond string `json:"reference_per_second,omitempty"`
}

func (t VideoTariff) Valid() bool {
	if t.Unit != Request && t.Unit != Second || t.RequestFee == "" && t.ReferencePerSecond == "" {
		return false
	}
	if t.Unit == Request && t.RequestFee != "" || t.Unit == Second && t.ReferencePerSecond != "" {
		return false // Only the reviewed combinations are currently supported.
	}
	for _, value := range []string{t.Base, t.RequestFee, t.ReferencePerSecond} {
		if value == "" {
			continue
		}
		if _, err := price(value); err != nil {
			return false
		}
	}
	base, err := price(t.Base)
	return err == nil && base.Sign() > 0
}

// EstimateVideoTariff sums exact components before applying markup and
// truncating once to micropoints. It never establishes a verified charge.
func EstimateVideoTariff(t VideoTariff, outputSeconds, referenceMillis uint64, markup string) (wallet.Amount, error) {
	return videoTariffAmount(t, outputSeconds, referenceMillis, markup, false)
}

func videoTariffAmount(t VideoTariff, outputSeconds, referenceMillis uint64, markup string, roundUp bool) (wallet.Amount, error) {
	if !t.Valid() || t.ReferencePerSecond == "" && referenceMillis != 0 {
		return wallet.Amount{}, ErrRule
	}
	factor, ok := new(big.Rat).SetString(markup)
	if !ok || factor.Sign() < 0 || factor.Cmp(big.NewRat(10000, 1)) > 0 {
		return wallet.Amount{}, ErrRule
	}
	base, _ := price(t.Base)
	total := new(big.Rat).Set(base)
	if t.Unit == Second {
		total.Mul(total, new(big.Rat).SetInt(new(big.Int).SetUint64(outputSeconds)))
	}
	if t.RequestFee != "" {
		fee, _ := price(t.RequestFee)
		total.Add(total, fee)
	}
	if t.ReferencePerSecond != "" {
		rate, _ := price(t.ReferencePerSecond)
		duration := new(big.Rat).SetFrac(new(big.Int).SetUint64(referenceMillis), big.NewInt(1000))
		total.Add(total, rate.Mul(rate, duration))
	}
	total.Mul(total, new(big.Rat).Add(big.NewRat(1, 1), factor.Quo(factor, big.NewRat(100, 1))))
	total.Mul(total, big.NewRat(1_000_000, 1))
	micro, remainder := new(big.Int), new(big.Int)
	micro.QuoRem(total.Num(), total.Denom(), remainder)
	if roundUp && remainder.Sign() > 0 {
		micro.Add(micro, big.NewInt(1))
	}
	if micro.Cmp(new(big.Int).Exp(big.NewInt(10), big.NewInt(20), nil)) >= 0 {
		return wallet.Amount{}, wallet.ErrAmount
	}
	return wallet.ParseAmount(new(big.Rat).SetFrac(micro, big.NewInt(1_000_000)).FloatString(6))
}
