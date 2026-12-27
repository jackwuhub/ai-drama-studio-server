package aicostcatalog

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"slices"
	"testing"
)

// The captured visible list is the allowlist. The catalog deliberately retains
// its catalog-only rows to exercise the exact intersection in Build.
func TestBuildOfficialCatalogSnapshot(t *testing.T) {
	var fixture struct {
		Visible []string        `json:"visible"`
		Catalog json.RawMessage `json:"catalog"`
	}
	var catalog struct {
		Success bool `json:"success"`
		Data    struct {
			Models []struct {
				ModelID   string   `json:"model_name"`
				RawType   string   `json:"model_type"`
				Endpoints []string `json:"supported_endpoint_types"`
				VideoUnit string   `json:"video_billing_unit"`
			} `json:"models"`
		} `json:"data"`
	}
	data, err := os.ReadFile("testdata/official_catalog_snapshot.json")
	if err != nil {
		t.Fatal(err)
	}
	// This test also enforces the fixture's publishable field allowlist.
	decode := func(raw []byte, dst any) {
		t.Helper()
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(dst); err != nil {
			t.Fatal(err)
		}
		if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
			t.Fatal("unexpected data after fixture object")
		}
	}
	decode(data, &fixture)
	decode(fixture.Catalog, &catalog)
	if !catalog.Success || len(fixture.Visible) != 123 || len(catalog.Data.Models) != 142 {
		t.Fatalf("fixture drift: success=%t, visible=%d, catalog=%d", catalog.Success, len(fixture.Visible), len(catalog.Data.Models))
	}

	visible := make(map[string]bool, len(fixture.Visible))
	for _, id := range fixture.Visible {
		if visible[id] {
			t.Fatalf("duplicate visible fixture ID %q", id)
		}
		visible[id] = true
	}
	candidates, err := Build(fixture.Visible, fixture.Catalog)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 123 {
		t.Errorf("got %d candidates, want 123", len(candidates))
	}
	byID := make(map[string]Candidate, len(candidates))
	counts := make(map[Kind]int)
	for _, candidate := range candidates {
		if _, ok := byID[candidate.ModelID]; ok {
			t.Errorf("duplicate candidate ID %q", candidate.ModelID)
		}
		if !visible[candidate.ModelID] {
			t.Errorf("candidate %q is not on the visible list", candidate.ModelID)
		}
		byID[candidate.ModelID] = candidate
		counts[candidate.Kind]++
	}
	for kind, want := range map[Kind]int{KindText: 38, KindImage: 13, KindVideo: 72, KindUnknown: 0} {
		if got := counts[kind]; got != want {
			t.Errorf("%s count = %d, want %d", kind, got, want)
		}
	}

	// These are published as language despite being image model variants. The
	// endpoint labels alone do not declare an image-specific transport.
	languageToImage := map[string]bool{
		"gemini-3-pro-image-preview":     false,
		"gemini-3.1-flash-image-preview": false,
		"gemini-nano-banana-2.1":         false,
		"gpt-image-2-4k":                 false,
		"gpt-image-2.5-flare-4k":         false,
		"gpt-image-2.5-sunburst-4k":      false,
		"gpt-image-2.6-flare":            false,
		"gpt-image-2.6-flare-4k":         false,
		"gpt-image-2.6-sunburst":         false,
		"gpt-image-2.6-sunburst-4k":      false,
	}
	kindsByRawType := map[string]Kind{"language": KindText, "image": KindImage, "video": KindVideo}
	seenCatalog := make(map[string]bool, len(catalog.Data.Models))
	catalogOnly := 0
	for _, model := range catalog.Data.Models {
		if seenCatalog[model.ModelID] {
			t.Fatalf("duplicate catalog fixture ID %q", model.ModelID)
		}
		seenCatalog[model.ModelID] = true
		candidate, ok := byID[model.ModelID]
		if !visible[model.ModelID] {
			catalogOnly++
			if ok {
				t.Errorf("catalog-only ID %q leaked into candidates", model.ModelID)
			}
			continue
		}
		if !ok {
			t.Errorf("visible ID %q missing from candidates", model.ModelID)
			continue
		}
		if candidate.OriginalType != model.RawType || candidate.VideoUnit != model.VideoUnit ||
			!slices.Equal(slices.Sorted(slices.Values(candidate.EndpointLabels)), slices.Sorted(slices.Values(model.Endpoints))) {
			t.Errorf("%s: did not preserve catalog metadata: type=%q endpoints=%v unit=%q; want %q %v %q",
				model.ModelID, candidate.OriginalType, candidate.EndpointLabels, candidate.VideoUnit, model.RawType, model.Endpoints, model.VideoUnit)
		}
		wantKind, knownType := kindsByRawType[model.RawType]
		if !knownType {
			t.Errorf("unrecognized fixture type %q for %s", model.RawType, model.ModelID)
			continue
		}
		if _, normalizeAsImage := languageToImage[model.ModelID]; normalizeAsImage {
			if model.RawType != "language" {
				t.Errorf("%s: raw type changed to %q, want language", model.ModelID, model.RawType)
			}
			languageToImage[model.ModelID] = true
			wantKind = KindImage
		}
		if candidate.Kind != wantKind {
			t.Errorf("%s: kind = %s, want %s", model.ModelID, candidate.Kind, wantKind)
		}
	}
	if catalogOnly != 19 {
		t.Errorf("fixture has %d catalog-only IDs, want 19", catalogOnly)
	}
	for id := range visible {
		if !seenCatalog[id] {
			t.Errorf("visible fixture ID %q has no captured metadata", id)
		}
	}
	for id, seen := range languageToImage {
		if !seen {
			t.Errorf("image override ID %q missing from visible catalog", id)
		}
	}
}
