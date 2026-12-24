package pricing

import "testing"

func TestVideoTariffEstimate(t *testing.T) {
	for _, tc := range []struct {
		tariff             VideoTariff
		seconds, reference uint64
		markup, want       string
	}{
		{VideoTariff{Unit: Second, Base: "0.022", RequestFee: "0.0033"}, 5, 0, "10", "0.124630"},
		{VideoTariff{Unit: Request, Base: "4.55", ReferencePerSecond: "0.104"}, 0, 2500, "10", "5.291000"},
		{VideoTariff{Unit: Request, Base: "4.55", ReferencePerSecond: "0.104"}, 45, 0, "10", "5.005000"},
	} {
		got, err := EstimateVideoTariff(tc.tariff, tc.seconds, tc.reference, tc.markup)
		if err != nil || got.String() != tc.want {
			t.Errorf("%+v: %s %v", tc, got, err)
		}
	}
	if _, err := EstimateVideoTariff(VideoTariff{Unit: Second, Base: "0.02"}, 5, 0, "0"); err == nil {
		t.Fatal("incomplete combination accepted")
	}
}
