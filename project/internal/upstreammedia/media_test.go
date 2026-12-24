package upstreammedia_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/upstreammedia"
)

func TestImageResultKeepsPayloadPrivateAndCopied(t *testing.T) {
	const reference = "https://fixture.example/result?signature=private-reference"
	image := []byte("private-image")
	result := upstreammedia.NewSynchronousImageResult("request-1", reference, image)
	image[0] = 'x'
	result.ImageBytes()[0] = 'y'
	if result.ResultReference() != reference || string(result.ImageBytes()) != "private-image" ||
		result.RequestID != "request-1" || result.Status != "completed" {
		t.Fatal("image result lost its metadata or copied payload")
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	for _, diagnostic := range []string{fmt.Sprintf("%v %+v %#v", result, result, result), string(encoded)} {
		if strings.Contains(diagnostic, "private-") {
			t.Fatal("result payload leaked into diagnostics")
		}
	}
}

func TestMediaErrorsSupportClassification(t *testing.T) {
	if !errors.Is(upstreammedia.ErrImageRequestTooLarge, upstreammedia.ErrImageInput) ||
		!strings.HasPrefix(upstreammedia.ErrImageRequestTooLarge.Error(), upstreammedia.ImageRequestTooLargeMessage) {
		t.Fatal("image limit error lost its class or safe guidance")
	}
	err := fmt.Errorf("probe: %w", upstreammedia.HTTPStatusError(http.StatusTooManyRequests))
	var status upstreammedia.HTTPStatusError
	if !errors.As(err, &status) || int(status) != http.StatusTooManyRequests || !errors.Is(err, upstreammedia.ErrStatus) {
		t.Fatal("HTTP status error lost its status or class")
	}
}
