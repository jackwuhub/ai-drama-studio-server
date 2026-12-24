package xiaoxiao

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"ai-drama-studio-server/internal/upstreammedia"
)

func TestRequestPricedImageBatchResponse(t *testing.T) {
	calls := 0
	client := fixtureClient(t, nil, func(req *http.Request) (*http.Response, error) {
		calls++
		var fields map[string]json.RawMessage
		if req.URL.Path != "/v1/images/generations" || json.NewDecoder(req.Body).Decode(&fields) != nil || string(fields["n"]) != "2" {
			t.Fatal("incorrect image request")
		}
		return fixtureResponse(200, `{"status":"completed","data":[{"url":"https://api.xiaoxiao.lat/a.png"},{"url":"https://api.xiaoxiao.lat/b.png"},{"url":"https://api.xiaoxiao.lat/c.png"}]}`), nil
	})
	body := json.RawMessage(`{"model":"fixture-model","prompt":"test","n":2}`)
	result, err := client.CreateImage(upstreammedia.WithImageBatch(t.Context(), 4), body)
	if err != nil || calls != 1 || result.ResultReference() == "" || len(result.AdditionalImages()) != 2 {
		t.Fatalf("batch result: calls=%d additional=%d err=%v", calls, len(result.AdditionalImages()), err)
	}
	if _, err := client.CreateImage(t.Context(), body); !errors.Is(err, upstreammedia.ErrImageInput) || calls != 1 {
		t.Fatal("unreviewed multi-image request reached upstream")
	}
}
