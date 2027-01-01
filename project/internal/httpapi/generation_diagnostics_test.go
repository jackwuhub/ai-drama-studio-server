package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/pricing"
	"github.com/gin-gonic/gin"
)

func TestVideoRejectionLogIsActionableAndRedacted(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
	err := fmt.Errorf("%w: %w", generation.ErrStoreInput, &pricing.ParameterError{
		Field: "count", Message: "secret prompt text", Minimum: 5, Maximum: 15,
		Options: []string{"5", "10", "15", "sk-secret-token"},
	})
	generationError(c, err)
	logRejectedGeneration(c, "req_test", string(generation.RawVideo),
		[]byte(`{"prompt":"secret prompt text","images":["https://private.example/file?token=secret"]}`), nil)
	var entry struct {
		RequestID string `json:"request_id"`
		Rejection struct {
			Stage   string   `json:"stage"`
			Field   string   `json:"field"`
			Reason  string   `json:"reason"`
			Minimum int      `json:"minimum"`
			Maximum int      `json:"maximum"`
			Options []string `json:"options"`
		} `json:"rejection"`
	}
	if err := json.Unmarshal(logs.Bytes(), &entry); err != nil {
		t.Fatal(err)
	}
	if w.Code != 422 || entry.RequestID != "req_test" || entry.Rejection.Field != "seconds" ||
		entry.Rejection.Reason != "parameter_validation" || entry.Rejection.Minimum != 5 ||
		entry.Rejection.Maximum != 15 || len(entry.Rejection.Options) != 3 {
		t.Fatalf("unexpected diagnostic: %s", logs.String())
	}
	for _, secret := range []string{"secret prompt text", "private.example", "sk-secret-token", "token=secret"} {
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("log contains sensitive data: %q", secret)
		}
	}
}
