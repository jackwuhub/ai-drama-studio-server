package generation

import (
	"bytes"
	"encoding/json"
	"testing"

	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/textstream"
	"ai-drama-studio-server/internal/upstreammedia"
)

func TestAICostGeminiImageStoreDeliveryAndBilling(t *testing.T) {
	s := Service{ResultAssets: testImageResultStore(t)}
	d := dispatchRecord{Scope: "channel:aicost", Capability: "image_generation", Constraints: json.RawMessage(`{"image_wire_protocol":"gemini_generate_content"}`)}
	if aicostDirectMedia(d) || !aicostHostedGemini(d) {
		t.Fatal("Gemini must use hosted delivery")
	}
	data := testCachedPNG(t, 3)
	image := upstreammedia.NewSynchronousImageResult("request", "", data)
	stored, err := s.storeGeneratedImages(t.Context(), testUser, testJob, image)
	if err != nil {
		t.Fatal(err)
	}
	rule := pricing.Rule{Unit: pricing.Image, PerImage: "0.5"}
	o, err := synchronousObservation(d, dispatchContract{}, rule, stored, textstream.Result{}, false)
	if err != nil || o == nil || o.Usage.Images != 1 {
		t.Fatal("invalid observation", err)
	}
	links, expiry, err := s.cacheImageOutputs(t.Context(), testUser, testJob, imageSources(stored), nil)
	if err != nil {
		t.Fatal(err)
	}
	o.setHostedImages(links, expiry)
	actual, mime, err := s.ResultAssets.ReadResult(links[0])
	if err != nil || mime != "image/png" || !bytes.Equal(actual, data) {
		t.Fatal("hosted image mismatch", err)
	}
	charge, ok := aicostProvisionalPoints(d, aicostBillingTerms{Rule: rule}, *o)
	if !ok || charge.String() != "0.500000" {
		t.Fatal("hosted image did not qualify for provisional billing")
	}
	o.HostedURL = ""
	if _, ok := aicostProvisionalPoints(d, aicostBillingTerms{Rule: rule}, *o); ok {
		t.Fatal("unverified hosted image charged")
	}
}
