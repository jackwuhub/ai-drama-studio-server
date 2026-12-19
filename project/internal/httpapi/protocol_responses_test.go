package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/generation"
)

func TestResponsesPreservesToolSSEAndUsesStatelessAdmission(t *testing.T) {
	recorder := httptest.NewRecorder()
	r := protocolTestRouter(t, func(_ context.Context, req generation.SubmitRequest, emit func([]byte) error) (generation.SubmitResult, error) {
		if req.TextProtocol != generation.TextResponses || req.ModelID != "public-model" || !strings.Contains(string(req.Body), `"store":false`) || !strings.Contains(string(req.Body), `"name":"weather"`) {
			t.Fatalf("incorrect request: %+v", req)
		}
		req.TextProtocolJob("response-job")
		for _, frame := range []string{
			"data: {\"type\":\"response.created\",\"response\":{\"id\":\"private-id\",\"model\":\"private-model\"}}\n\n",
			"event: response.function_call_arguments.delta\ndata: {\"type\":\"response.function_call_arguments.delta\",\"response_id\":\"private-id\",\"item_id\":\"item_keep\",\"delta\":\"{}\"}\n\n",
			"event: response.done\ndata: {\"type\":\"response.done\",\"response\":{\"id\":\"private-id\",\"model\":\"private-model\",\"status\":\"incomplete\",\"incomplete_details\":{\"reason\":\"max_output_tokens\"}}}\n\n",
		} {
			if err := emit([]byte(frame)); err != nil {
				t.Fatal(err)
			}
		}
		if !recorder.Flushed || !strings.Contains(recorder.Body.String(), "item_keep") || strings.Contains(recorder.Body.String(), "event: response.incomplete") {
			t.Fatalf("unexpected pre-persistence SSE: %s", recorder.Body)
		}
		return generation.SubmitResult{JobID: "response-job", Status: "running", TextProtocolComplete: true}, generation.ErrReconciliation
	})
	req := protocolTestRequest("/v1/responses", `{"model":"public-model","input":"hi","tools":[{"type":"function","name":"weather"}],"stream":true}`)
	r.ServeHTTP(recorder, req)
	if recorder.Code != 200 || recorder.Result().Header.Get("X-Generation-Job-Id") != "response-job" ||
		!strings.Contains(recorder.Body.String(), "event: response.incomplete") || !strings.Contains(recorder.Body.String(), `"model":"public-model"`) ||
		strings.Contains(recorder.Body.String(), "private-") || strings.Contains(recorder.Body.String(), "[DONE]") {
		t.Fatalf("unexpected Responses result: %d %s", recorder.Code, recorder.Body)
	}
}

func TestResponsesRejectsStateAndDoesNotRegisterGET(t *testing.T) {
	r := protocolTestRouter(t, func(_ context.Context, _ generation.SubmitRequest, _ func([]byte) error) (generation.SubmitResult, error) {
		t.Fatal("stateful Responses request reached admission")
		return generation.SubmitResult{}, nil
	})
	for _, field := range []string{`"store":true`, `"previous_response_id":"resp_other"`, `"conversation":"conv_other"`, `"background":true`} {
		recorder := httptest.NewRecorder()
		r.ServeHTTP(recorder, protocolTestRequest("/v1/responses", `{"model":"public","input":"hi",`+field+`}`))
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("accepted %s: %d %s", field, recorder.Code, recorder.Body)
		}
	}
	recorder := httptest.NewRecorder()
	r.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/v1/responses/resp_other", nil))
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("unexpected GET route: %d", recorder.Code)
	}
}
