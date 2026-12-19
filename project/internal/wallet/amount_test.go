package wallet

import (
	"errors"
	"testing"
)

func TestAmountExactAndTruncateTowardZero(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"0", "0.000000"}, {"1.234567", "1.234567"}, {"-0.000001", "-0.000001"},
		{"-0.0000009", "0.000000"}, {"0.99999999", "0.999999"},
		{"-1.99999999", "-1.999999"},
	} {
		v, err := TruncateCalculatedAmount(tc.input)
		if err != nil || v.String() != tc.want {
			t.Fatalf("%q = %s, %v, want %s", tc.input, v.String(), err, tc.want)
		}
	}
	for _, input := range []string{"1.0000001", "-0.0000001", " 1", "1 ", "+1", ".1", "1.", "1e3", "NaN", "1,000", "", "-", "99999999999999.9999999"} {
		if _, err := ParseAmount(input); !errors.Is(err, ErrAmount) {
			t.Errorf("expected rejection of %q, got %v", input, err)
		}
	}
}

func TestAmountLimitsAndNoFloatingPoint(t *testing.T) {
	max, err := ParseAmount("99999999999999.999999")
	if err != nil {
		t.Fatal(err)
	}
	micro, err := ParseAmount("0.000001")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = max.Add(micro); !errors.Is(err, ErrAmount) {
		t.Fatalf("expected overflow, got %v", err)
	}
	v, err := ParseAmount("0.1")
	if err != nil {
		t.Fatal(err)
	}
	w, err := ParseAmount("0.2")
	if err != nil {
		t.Fatal(err)
	}
	sum, err := v.Add(w)
	if err != nil || sum.String() != "0.300000" {
		t.Fatalf("sum=%s err=%v", sum.String(), err)
	}
}

func TestReversalNoNegativeAndNoFutureDebt(t *testing.T) {
	charge, _ := ParseAmount("10.123456")
	for _, tc := range []struct{ available, recovered, unrecovered, after string }{
		{"20.000000", "10.123456", "0.000000", "9.876544"},
		{"4.000001", "4.000001", "6.123455", "0.000000"},
		{"0", "0.000000", "10.123456", "0.000000"},
		{"-1.000001", "0.000000", "10.123456", "-1.000001"},
	} {
		available, _ := ParseAmount(tc.available)
		r, u, a, err := reversalAmounts(charge, available)
		if err != nil || r.String() != tc.recovered || u.String() != tc.unrecovered || a.String() != tc.after {
			t.Errorf("%s: recovered=%s unrecovered=%s after=%s err=%v", tc.available, r.String(), u.String(), a.String(), err)
		}
	}
}

func TestRechargeRejectsBeforeDatabase(t *testing.T) {
	s := Service{}
	_, err := s.Recharge(t.Context(), RechargeRequest{Points: "0.0000001"})
	if !errors.Is(err, ErrInput) {
		t.Fatalf("got %v", err)
	}
	_, err = s.ReverseRecharge(t.Context(), ReverseRequest{RechargeID: "not-a-uuid"})
	if !errors.Is(err, ErrInput) {
		t.Fatalf("got %v", err)
	}
}

func TestRechargeRequiresConfirmedAccount(t *testing.T) {
	s := Service{}
	base := RechargeRequest{OperatorID: "00000000-0000-0000-0000-000000000001", UserID: "00000000-0000-0000-0000-000000000002", Points: "1.000000", Reason: "人工积分", IdempotencyKey: "stable-key"}
	for _, bad := range []string{"", "ab", "<script>", "alice name"} {
		base.ConfirmedUsername = bad
		if _, err := s.Recharge(t.Context(), base); !errors.Is(err, ErrInput) {
			t.Fatalf("confirmed account %q: %v", bad, err)
		}
	}
}
