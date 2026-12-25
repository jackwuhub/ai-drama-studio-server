package generation

import (
	"encoding/json"
	"errors"
	"testing"

	"ai-drama-studio-server/internal/pricing"
)

func TestXiaoxiaoNativeVideoOptionsAreNotBoundToCatalog(t *testing.T) {
	body := rawMediaObject(t, `{"prompt":"move","seconds":4,"resolution":"future","aspect_ratio":"17:9","vendor":{"value":true}}`)
	before, _ := json.Marshal(body)
	req := SubmitRequest{rawMedia: RawVideo, rawMediaPassthrough: true, Capability: "video_generation"}
	if err := bindRawMediaContract(t.Context(), req, body, []byte(`{"count":4}`), dispatchContract{}); err != nil {
		t.Fatal(err)
	}
	after, _ := json.Marshal(body)
	if string(before) != string(after) {
		t.Fatalf("dispatch changed: %s", after)
	}
	body["api_key"] = json.RawMessage(`"caller"`)
	if err := bindRawMediaContract(t.Context(), req, body, []byte(`{"count":4}`), dispatchContract{}); !errors.Is(err, ErrStoreInput) {
		t.Fatalf("platform credential control accepted: %v", err)
	}
}

func TestXiaoxiaoReservationDoesNotRejectUnknownOptions(t *testing.T) {
	contract := pricing.Contract{
		AllowedParameters: map[string]pricing.ParameterSpec{
			"count":      {Minimum: 4, Maximum: 30},
			"resolution": {Values: []string{"480P", "720P"}},
		},
		CatalogVideoQuoteRates: map[string]string{"480P": "0.03", "720P": "0.05"},
	}
	got, err := xiaoxiaoMediaQuoteParameters([]byte(`{"count":99,"resolution":"future","vendor":{"x":1}}`), contract)
	if err != nil || string(got) != `{"count":30,"resolution":"720P"}` {
		t.Fatalf("reservation = %s, %v", got, err)
	}
	got, err = xiaoxiaoMediaQuoteParameters([]byte(`{"count":4,"resolution":"480p","vendor":true}`), contract)
	if err != nil || string(got) != `{"count":4,"resolution":"480P"}` {
		t.Fatalf("reservation = %s, %v", got, err)
	}
}
