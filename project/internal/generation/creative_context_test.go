package generation

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/skills"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type contextFixtureDB struct{}
type contextFixtureRow struct{}

func (contextFixtureDB) QueryRow(_ context.Context, _ string, args ...any) pgx.Row {
	if len(args) != 1 || args[0] != "core/effect_continuity.md" {
		return contextMissingRow{}
	}
	return contextFixtureRow{}
}
func (contextFixtureDB) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, pgx.ErrNoRows
}
func (contextFixtureDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, pgx.ErrNoRows
}
func (contextFixtureRow) Scan(dest ...any) error {
	*dest[0].(*string) = "core/effect_continuity.md"
	*dest[1].(*string) = "continuity fixture"
	*dest[2].(*string) = "override"
	*dest[3].(*int64) = 2
	*dest[4].(*string) = "core"
	*dest[5].(*string) = "continuity"
	*dest[6].(*[]string) = []string{"storyboard"}
	return nil
}

type contextMissingRow struct{}

func (contextMissingRow) Scan(...any) error { return pgx.ErrNoRows }

func TestWailsActionContextAssembly(t *testing.T) {
	input := &CreativeContext{Version: 1, Stage: "storyboard", Operation: "storyboard_action_route"}
	resolved, err := resolveWailsContext(input, input.Stage)
	if err != nil {
		t.Fatal(err)
	}
	body := map[string]json.RawMessage{"messages": json.RawMessage(`[{"role":"system","content":"caller contract"},{"role":"user","content":"scene facts"}]`)}
	trace := &skills.SkillTrace{}
	trace.EnableContextManifest()
	if err := applyCreativeContext(t.Context(), skills.ManualStore{DB: contextFixtureDB{}}, body, resolved, input.Stage, trace); err != nil {
		t.Fatal(err)
	}
	messages := string(body["messages"])
	if strings.Count(messages, "continuity fixture") != 1 || !strings.Contains(messages, "caller contract") ||
		!strings.Contains(messages, "scene facts") || len(trace.Manuals) != 1 || trace.Manuals[0].Source != "override" ||
		trace.ManifestHeaders()["X-Skill-Manifest-Sha256"] == "" {
		t.Fatalf("assembly or receipt missing: %s %+v", messages, trace.Manuals)
	}
}

func TestResolveWailsActionContext(t *testing.T) {
	for _, tc := range []struct {
		name, stage, operation string
		paths                  []string
		want                   []string
		invalid                bool
	}{
		{"route", "storyboard", "storyboard_action_route", nil, []string{"core/effect_continuity.md"}, false},
		{"treatment", "storyboard", "storyboard_action_treatment", nil, []string{"core/effect_continuity.md"}, false},
		{"explicit empty", "storyboard", "storyboard_action_route", []string{}, []string{}, false},
		{"explicit selection", "storyboard", "storyboard_action_route", []string{"core/40_storyboard_director"}, []string{"core/40_storyboard_director"}, false},
		{"other stage", "script", "storyboard_action_route", nil, nil, true},
		{"ordinary scene", "storyboard", "storyboard_review", nil, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := &CreativeContext{Version: 1, Stage: tc.stage, Operation: tc.operation, SkillPaths: tc.paths}
			result, err := resolveWailsContext(input, tc.stage)
			if tc.invalid {
				if err != ErrStoreInput {
					t.Fatalf("error = %v", err)
				}
				return
			}
			if err != nil || !slices.Equal(result.SkillPaths, tc.want) {
				t.Fatalf("result = %+v, error = %v", result, err)
			}
			if !slices.Equal(input.SkillPaths, tc.paths) {
				t.Fatal("caller context was modified")
			}
		})
	}
}

func TestCreativeContextPreservesMessagesAndIsolatedWire(t *testing.T) {
	req := SubmitRequest{KeyID: "key", Capability: "text", ModelID: "model", TextProtocol: TextOpenAI,
		Body:            json.RawMessage(`{"stream":false,"messages":[{"role":"system","content":"caller contract"},{"role":"user","content":"original story"}]}`),
		CreativeContext: &CreativeContext{Version: 1, Stage: "script", Custom: json.RawMessage(`{"n":9007199254740993}`)}}
	body, original, err := prepareGeneration(req)
	if err != nil {
		t.Fatal(err)
	}
	req.CreativeContext.SkillPaths = []string{}
	_, empty, err := prepareGeneration(req)
	if err != nil || original.RequestFingerprint == empty.RequestFingerprint {
		t.Fatalf("empty list must have distinct intent: %v", err)
	}
	trace := &skills.SkillTrace{}
	trace.EnableContextManifest()
	if err := applyCreativeContext(t.Context(), skills.ManualStore{}, body, req.CreativeContext, "script", trace); err != nil {
		t.Fatal(err)
	}
	body["model"] = json.RawMessage(`"upstream"`)
	_, wire, err := prepareTextProtocol(TextOpenAI, "", body)
	if err != nil {
		t.Fatal(err)
	}
	messages := string(wire["messages"])
	for _, text := range []string{"caller contract", "original story", "9007199254740993", "创作上下文"} {
		if !strings.Contains(messages, text) {
			t.Fatalf("missing %s in %s", text, messages)
		}
	}
	if wire["context_attributes"] != nil || wire["skill"] != nil || strings.Contains(messages, "skill_paths") {
		t.Fatalf("platform fields leaked: %v", wire)
	}
	req.TextProtocol = TextResponses
	if _, _, err := prepareGeneration(req); err == nil {
		t.Fatal("context accepted on Responses")
	}
}
