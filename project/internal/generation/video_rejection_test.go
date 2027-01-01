package generation

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestVideoSourceRejectionPreservesErrorAndIdentifiesField(t *testing.T) {
	body := map[string]json.RawMessage{"images": json.RawMessage(`[42]`)}
	contract := dispatchContract{videoValidateSyntaxOnly: true}
	err := validateRawVideoSources(body, contract)
	var rejection *VideoRejection
	if !errors.Is(err, ErrStoreInput) || !errors.As(err, &rejection) {
		t.Fatalf("expected input rejection, got %v", err)
	}
	if rejection.Stage != "video_sources" || rejection.Field != "images" || rejection.Reason != "expected_string_array" {
		t.Fatalf("unexpected diagnostic: %+v", rejection)
	}
	if err.Error() != ErrStoreInput.Error() {
		t.Fatal("diagnostic changed the underlying error")
	}
}

func TestVideoStagePreservesSpecificDiagnostic(t *testing.T) {
	err := videoRejection(ErrStoreInput, "video_prompt", "prompt", "required")
	wrapped := videoStage(err, RawVideo, "contract_binding", "contract_validation")
	var rejection *VideoRejection
	if !errors.As(wrapped, &rejection) || rejection.Stage != "video_prompt" || !errors.Is(wrapped, ErrStoreInput) {
		t.Fatalf("lost specific diagnostic: %v", wrapped)
	}
}
