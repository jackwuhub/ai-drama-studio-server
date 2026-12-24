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
	"time"

	"github.com/jackc/pgx/v5"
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
	workflowItems := 0
	for _, category := range categories {
		if category.ID == "workflow" {
			workflowItems = len(category.Items)
		}
		for _, item := range category.Items {
			if item.Suggestion == "" || (category.ID != "workflow" && !strings.HasPrefix(item.ID, "reference.") && workbenchSuggestions[item.ID] == "") || len(item.Stages) == 0 || items[item.ID].ID != "" {
				t.Fatalf("invalid directory item: %+v", item)
			}
			items[item.ID] = item
		}
	}
	if workflowItems != 19 || len(items) != 75+19+2 {
		t.Fatalf("incorrect count: %d total, %d workflow", len(items), workflowItems)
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

func TestWorkflowCatalogMatchesCurrentWailsSource(t *testing.T) {
	root := filepath.Join("..", "..", "..", "..", "ai-drama-studio", "engine", "skills")
	if _, err := os.Stat(root); os.IsNotExist(err) {
		t.Skip("Wails source checkout not available")
	} else if err != nil {
		t.Fatal(err)
	}
	covered := make(map[string]bool)
	for _, rule := range workflowRules {
		if len(rule.keys) == 0 || len(manualPreviewSpecs(rule.id)) != len(rule.keys) || validateKeys(rule.keys) != nil {
			t.Fatalf("invalid workflow bindings: %s", rule.id)
		}
		for _, key := range rule.keys {
			name := key
			if !strings.HasSuffix(name, ".md") {
				name += ".md"
			}
			covered[name] = true
			if body, err := os.ReadFile(filepath.Join(root, name)); err != nil || len(bytes.TrimSpace(body)) == 0 {
				t.Errorf("%s cannot resolve %s in Wails snapshot: %v", rule.id, name, err)
			}
		}
	}
	for _, dir := range []string{"core", "library/directing"} {
		entries, err := os.ReadDir(filepath.Join(root, dir))
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			name := dir + "/" + entry.Name()
			if !entry.IsDir() && strings.HasSuffix(name, ".md") && !covered[name] {
				t.Errorf("source workflow manual does not appear in the workbench: %s", name)
			}
		}
	}
}

func TestActionDirectionCatalogCardAndPreview(t *testing.T) {
	ctx := context.Background()
	db := &fakeManualDB{resultRows: [][]any{{actionDirectionKeys[0]}, {actionDirectionKeys[1]}}}
	categories, err := (ManualStore{DB: db}).WorkbenchCatalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var card WorkbenchItem
	for _, item := range categories[len(categories)-1].Items {
		if item.ID == "workflow.combat" {
			card = item
			break
		}
	}
	if card.Label != "动作导演" || len(card.Stages) != 1 || card.Stages[0].ID != "storyboard" || !card.Stages[0].Available {
		t.Fatalf("unexpected action direction card: %+v", card)
	}
	db.resultRows = [][]any{{actionDirectionKeys[0], "rehearsal body", "builtin", int64(1)}, {actionDirectionKeys[1], "effects body", "builtin", int64(2)}}
	manuals, err := (ManualStore{DB: db}).WorkbenchManuals(ctx, card.ID)
	if err != nil || len(manuals) != 2 || !manuals[0].Available || !manuals[1].Available || manuals[0].Name != "screen-rehearsal.md" || manuals[1].Name != "effect_continuity.md" {
		t.Fatalf("unexpected action direction preview: %v", err)
	}
}

func TestWorkflowCatalogReadOnlyDatabase(t *testing.T) {
	dsn := os.Getenv("SKILL_CATALOG_VERIFY_DATABASE_URL")
	if dsn == "" {
		t.Skip("SKILL_CATALOG_VERIFY_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal("could not connect to verification database")
	}
	defer conn.Close(context.Background())
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal("could not start read-only transaction")
	}
	defer tx.Rollback(context.Background())
	store := ManualStore{DB: tx}
	categories, err := store.WorkbenchCatalog(ctx)
	if err != nil {
		t.Fatal("could not read workflow catalog")
	}
	for _, category := range categories {
		if category.ID != "workflow" {
			continue
		}
		if len(category.Items) != 19 {
			t.Fatalf("expected 19 workflow cards, got %d", len(category.Items))
		}
		manualCount := 0
		for _, item := range category.Items {
			for _, stage := range item.Stages {
				if !stage.Available {
					t.Errorf("unavailable workflow card: %s (%s)", item.ID, stage.ID)
				}
			}
			manuals, err := store.WorkbenchManuals(ctx, item.ID)
			if err != nil || len(manuals) == 0 {
				t.Errorf("missing workflow preview: %s", item.ID)
			}
			for _, manual := range manuals {
				if !manual.Available || strings.TrimSpace(manual.Markdown) == "" {
					t.Errorf("missing workflow manual: %s/%s", item.ID, manual.Name)
				}
			}
			manualCount += len(manuals)
		}
		t.Logf("verified %d workflow cards and %d manual references (shared manuals counted per card)", len(category.Items), manualCount)
		return
	}
	t.Fatal("workflow category not found")
}
