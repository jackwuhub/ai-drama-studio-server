package skills

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStageWailsPreviewsCopiesOnlyKnownCovers(t *testing.T) {
	source := t.TempDir()
	output := filepath.Join(t.TempDir(), "previews")
	dir := filepath.Join(source, "library", "story", "wuxia", "images")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "reference.png"), data.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "preview.mp4"), []byte("not a cover"), 0600); err != nil {
		t.Fatal(err)
	}
	if n, err := StageWailsPreviews(source, output); n != 1 || err != nil {
		t.Fatalf("prep failed: %d %v", n, err)
	}
	previews, err := LoadWailsPreviews(output)
	asset, ok := previews.Get("story.wuxia")
	if err != nil || !ok || !bytes.Equal(asset.Data, data.Bytes()) {
		t.Fatalf("prepared cover did not round-trip: %v", err)
	}
	if _, err := StageWailsPreviews(source, output); err == nil {
		t.Fatal("overwrote an existing output directory")
	}
}

func TestWorkbenchCatalogKeepsUnimportedEntriesAndWailsAvailability(t *testing.T) {
	db := &fakeManualDB{resultRows: [][]any{
		{"library/art/ghibli/style"}, {"library/story/wuxia/narrative"}, {"vprompt/seedance"},
	}}
	store := ManualStore{DB: db}
	categories, err := store.WorkbenchCatalog(context.Background())
	if err != nil || len(categories) != 6 {
		t.Fatalf("unexpected category count: %d, %v", len(categories), err)
	}
	items := make(map[string]WorkbenchItem)
	for _, category := range categories {
		for _, item := range category.Items {
			if item.Suggestion == "" || (category.ID != "workflow" && workbenchSuggestions[item.ID] == "") || len(item.Stages) == 0 || items[item.ID].ID != "" {
				t.Fatalf("invalid directory item: %+v", item)
			}
			items[item.ID] = item
		}
	}
	if len(items) != 75+len(workflowRules) {
		t.Fatalf("incorrect count: %d", len(items))
	}
	for _, tc := range []struct {
		id        string
		available bool
		stages    int
	}{
		{"art.ghibli", false, 2}, // shared asset adapter is missing, but script can use the main manual
		{"art.disney", false, 2},
		{"story.wuxia", true, 4},
		{"video_profile.seedance", false, 1}, // shared performance manual is missing
		{"workflow.performance", false, 2},
	} {
		item := items[tc.id]
		if len(item.Stages) != tc.stages {
			t.Fatalf("unexpected stages: %+v", item)
		}
		for _, stage := range item.Stages {
			if stage.Available != (tc.available || tc.id == "art.ghibli" && stage.ID == "script") {
				t.Errorf("unexpected availability: %+v", item)
			}
		}
	}
	encoded, err := json.Marshal(categories)
	if err != nil || strings.Contains(string(encoded), "library/") || strings.Contains(string(encoded), `"body"`) {
		t.Fatalf("exposes internal manual: %v", err)
	}
}
