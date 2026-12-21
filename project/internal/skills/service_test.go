package skills

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

const skillOfferingA = "12345678-0000-4000-8000-00000000000a"
const skillOfferingB = "12345678-0000-4000-8000-00000000000b"

type mockRepository struct {
	steps               []string
	created             []string
	listItems, selected []Skill
	selectCalls         int
	lastCategory        string
	statusCalls         []string
	detailCalls         int
	lastDetailID        string
}

func (m *mockRepository) create(_ context.Context, _, _ string, d Draft, _ string) error {
	m.created = d.ApplicableModels
	return nil
}
func (m *mockRepository) update(_ context.Context, _, id string, d Draft, next string) (Skill, error) {
	m.steps = append(m.steps, "lock", "update", "append")
	return Skill{ID: id, Name: d.Name, Category: d.Category, Purpose: d.Purpose, Markdown: d.Markdown, Status: next, Revision: 3, Tags: d.Tags, ApplicableModels: d.ApplicableModels, ApplicableCapabilities: d.ApplicableCapabilities}, nil
}
func (m *mockRepository) list(context.Context, int, int) ([]Skill, error) { return m.listItems, nil }
func (m *mockRepository) detail(_ context.Context, id string) (Skill, error) {
	m.detailCalls++
	m.lastDetailID = "detail:" + id
	return Skill{ID: id, Status: "published"}, nil
}
func (m *mockRepository) setStatus(_ context.Context, _, _, next, allowed string) error {
	m.statusCalls = append(m.statusCalls, next+":"+allowed)
	return nil
}
func (m *mockRepository) selectPublished(_ context.Context, category string) ([]Skill, error) {
	m.selectCalls++
	m.lastCategory = category
	return m.selected, nil
}

func TestRepositoryDelegationAndPrivateQueryBoundaries(t *testing.T) {
	m := &mockRepository{selected: []Skill{{Status: "published", Tags: []string{"portrait"}, Markdown: "private"}}}
	s := Service{repo: m}
	d := Draft{Name: "name", Category: "photography", Purpose: "purpose", Markdown: "content"}
	if _, err := s.UpdateAndGet(context.Background(), "operator", "skill", d, false); err != nil {
		t.Fatal(err)
	}
	if strings.Join(m.steps, ",") != "lock,update,append" {
		t.Fatalf("update order: %v", m.steps)
	}

	if !strings.Contains(updateSkillSQL, "current_revision=$6") || !strings.Contains(updateSkillSQL, "applicable_models=$7::jsonb") || !strings.Contains(updateSkillSQL, "WHERE id=$1") {
		t.Fatal("metadata update must advance current revision")
	}
	if !strings.Contains(selectPublishedSQL, "r.revision_no=s.current_revision") || !strings.Contains(selectPublishedSQL, "s.status='published'") {
		t.Fatal("selection must read only current published revision")
	}
	if !strings.Contains(listSkillsSQL, "applicable_models") || !strings.Contains(detailSkillSQL, "applicable_models") || !strings.Contains(selectPublishedSQL, "applicable_models") || !strings.Contains(listSkillsSQL, "status<>'deleted'") || !strings.Contains(detailSkillSQL, "status<>'deleted'") {
		t.Fatal("operator queries must exclude deleted skills")
	}
	if !strings.Contains(detailSkillSQL, "markdown_content") || !strings.Contains(selectPublishedSQL, "markdown_content") {
		t.Fatal("private Markdown must remain in repository queries")
	}
	if strings.Contains(detailSkillSQL, "FOR UPDATE") || !strings.Contains(updateSkillSQL, "RETURNING id,name,category,purpose,status,current_revision,routing_tags,applicable_models,applicable_capabilities,created_at,updated_at") {
		t.Fatal("ordinary Skill reads must be unlocked and update must return its committed-row fields")
	}
	if !strings.Contains(updateSkillSQL, "applicable_capabilities=$8::jsonb") || !strings.Contains(detailSkillSQL, "applicable_capabilities") || !strings.Contains(listSkillsSQL, "applicable_capabilities") || !strings.Contains(selectPublishedSQL, "applicable_capabilities") {
		t.Fatal("capability applicability missing from Skill JSONB SQL contract")
	}
}

func TestStatusTransitionsFollowDraftPublishWithdrawDeleteContract(t *testing.T) {
	repo := &mockRepository{}
	service := Service{repo: repo}
	for _, action := range []struct{ name, want string }{
		{"publish", "published:draft,unpublished"},
		{"unpublish", "unpublished:published"},
		{"delete", "deleted:draft,published,unpublished"},
	} {
		if err := service.SetStatus(context.Background(), "op", "skill", action.name); err != nil {
			t.Fatalf("%s: %v", action.name, err)
		}
		if got := repo.statusCalls[len(repo.statusCalls)-1]; got != action.want {
			t.Errorf("%s transition = %q, want %q", action.name, got, action.want)
		}
	}
	if err := service.SetStatus(context.Background(), "op", "skill", "restore"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unsupported restore action: %v", err)
	}
}

func TestDetailUsesReadOnlyRepositoryPath(t *testing.T) {
	repo := &mockRepository{}
	service := Service{repo: repo}
	if _, err := service.Detail(context.Background(), "id"); err != nil || repo.lastDetailID != "detail:id" {
		t.Fatalf("ordinary detail must use the single unlocked detail query: marker=%q err=%v", repo.lastDetailID, err)
	}
}

func TestComposeSystemOnlyUsesPublishedTaggedSkillsAndPreservesRulePriority(t *testing.T) {
	repo := &mockRepository{selected: []Skill{
		{ID: "draft", Name: "Draft", Category: "photography", Status: "draft", Tags: []string{"肖像"}, Markdown: "DRAFT_PRIVATE"},
		{ID: "published", Name: "Photo", Category: "photography", Status: "published", Tags: []string{"肖像"}, Markdown: "PUBLISHED_PRIVATE"},
		{ID: "unmatched", Name: "Other", Category: "photography", Status: "published", Tags: []string{"战斗"}, Markdown: "UNMATCHED_PRIVATE"},
	}}
	service := Service{repo: repo}
	got, err := service.ComposeSystem(context.Background(), PromptInput{
		Stage: "image_prompt", Category: "photography", Capability: "image_generation", UserText: "画出肖像",
		BaseSystem: "BASE_SYSTEM", HardRules: "HARD_RULES",
	})
	if err != nil {
		t.Fatal(err)
	}
	if repo.selectCalls != 1 || len(got.SkillIDs) != 1 || got.SkillIDs[0] != "published" {
		t.Fatalf("selected wrong revisions: calls=%d ids=%v", repo.selectCalls, got.SkillIDs)
	}
	if len(got.Skills) != 1 || got.Skills[0].Revision != 0 || got.Skills[0].SHA256 == "" || got.Skills[0].Markdown != "PUBLISHED_PRIVATE" {
		t.Fatalf("snapshot reference missing: %+v", got.Skills)
	}
	if strings.Index(got.SystemPrompt, "BASE_SYSTEM") > strings.Index(got.SystemPrompt, "PUBLISHED_PRIVATE") ||
		strings.Index(got.SystemPrompt, "PUBLISHED_PRIVATE") > strings.Index(got.SystemPrompt, "HARD_RULES") {
		t.Fatalf("prompt order violates priority: %s", got.SystemPrompt)
	}
	for _, secret := range []string{"DRAFT_PRIVATE", "UNMATCHED_PRIVATE"} {
		if strings.Contains(got.SystemPrompt, secret) {
			t.Fatalf("ineligible skill leaked into prompt: %s", secret)
		}
	}
}

func TestPromptSelectionImmediatelyStopsAfterUnpublishOrDelete(t *testing.T) {
	service := Service{repo: &mockRepository{selected: []Skill{
		{ID: "draft", Category: "photography", Status: "draft", Tags: []string{"portrait"}, Markdown: "DRAFT"},
		{ID: "unpublished", Category: "photography", Status: "unpublished", Tags: []string{"portrait"}, Markdown: "WITHDRAWN"},
		{ID: "deleted", Category: "photography", Status: "deleted", Tags: []string{"portrait"}, Markdown: "DELETED"},
	}}}
	got, err := service.ComposeSystem(context.Background(), PromptInput{Stage: "image_prompt", Category: "photography", OfferingID: skillOfferingA, Capability: "image_generation", UserText: "portrait", BaseSystem: "base", HardRules: "rules"})
	if err != nil || len(got.SkillIDs) != 0 || strings.Contains(got.SystemPrompt, "DRAFT") || strings.Contains(got.SystemPrompt, "WITHDRAWN") || strings.Contains(got.SystemPrompt, "DELETED") {
		t.Fatalf("inactive Skill injected: %+v err=%v", got, err)
	}
}

func TestPatchResultUsesUpdateLockDetailRead(t *testing.T) {
	repo := &mockRepository{}
	service := Service{repo: repo}
	draft := Draft{Name: "changed", Category: "photography", Purpose: "test", Markdown: "revision"}
	got, err := service.UpdateAndGet(context.Background(), "operator", "skill-id", draft, true)
	if err != nil || got.ID != "skill-id" || got.Revision != 3 || got.Status != "published" || repo.detailCalls != 0 {
		t.Fatalf("update result=%+v err=%v detail reads=%d", got, err, repo.detailCalls)
	}
}

func TestComposeSystemFallsBackWithoutMatchAndBoundsInjection(t *testing.T) {
	repo := &mockRepository{selected: []Skill{{ID: "p", Name: "Private", Category: "filter", Status: "published", Tags: []string{"portrait"}, Markdown: "x"}}}
	service := Service{repo: repo}
	got, err := service.ComposeSystem(context.Background(), PromptInput{Stage: "storyboard", Category: "xianxia", Capability: "text", UserText: "no match", BaseSystem: "base", HardRules: "rules"})
	if err != nil || got.SystemPrompt != "base\n\n# 服务端输出约束（优先级最高）\nrules" || len(got.SkillIDs) != 0 {
		t.Fatalf("no-match fallback = %#v, %v", got, err)
	}
	repo.selected = make([]Skill, maxPromptSkills+1)
	for i := range repo.selected {
		repo.selected[i] = Skill{ID: string(rune('a' + i)), Name: "N", Category: "filter", Status: "published", Tags: []string{"x"}, Markdown: strings.Repeat("m", maxPromptBytes/2)}
	}
	if _, err := service.ComposeSystem(context.Background(), PromptInput{Stage: "script", Category: "filter", Capability: "text", UserText: "x", BaseSystem: "base", HardRules: "rules"}); err == nil {
		t.Fatal("oversized combined Skill injection accepted")
	}
}

func TestComposeSystemRejectsUntrustedStageAndInvalidInputsBeforeReading(t *testing.T) {
	repo := &mockRepository{}
	service := Service{repo: repo}
	for _, input := range []PromptInput{
		{Stage: "../../admin", Category: "photography", UserText: "input"},
		{Stage: "video_generation", Category: "unknown", UserText: "input"},
		{Stage: "video_generation", Category: "photography", UserText: " "},
		{Stage: "video_generation", Category: "photography", UserText: "prompt\x00inject"},
		{Stage: "video_generation", Category: "photography", UserText: strings.Repeat("x", 32*1024+1)},
	} {
		if _, err := service.ComposeSystem(context.Background(), input); !errors.Is(err, ErrPrompt) {
			t.Fatalf("invalid input accepted: %+v err=%v", input, err)
		}
	}
	if repo.selectCalls != 0 {
		t.Fatalf("invalid stage/input touched Skill repository %d times", repo.selectCalls)
	}
}

func TestAppendVideoPromptSkillIsAdditiveAndOnlyPublished(t *testing.T) {
	repo := &mockRepository{selected: []Skill{
		{ID: "public", Name: "Directing", Category: "filter", Status: "published", Tags: []string{"格挡"}, Markdown: "CUSTOM_VIDEO_SKILL"},
		{ID: "draft", Name: "Draft", Category: "filter", Status: "draft", Tags: []string{"格挡"}, Markdown: "DRAFT_MUST_NOT_LEAK"},
	}}
	got, err := (Service{repo: repo}).AppendVideoPromptSkill(context.Background(), "MODEL_MANUAL\n\n# 模型说明书\nmanual\n\n# 表演层\nPERFORMANCE", "镜头中角色拔刀格挡")
	if err != nil || len(got.SkillIDs) != 1 || got.SkillIDs[0] != "public" {
		t.Fatalf("append result=%+v err=%v", got, err)
	}
	if strings.Index(got.SystemPrompt, "MODEL_MANUAL") > strings.Index(got.SystemPrompt, "CUSTOM_VIDEO_SKILL") ||
		strings.Index(got.SystemPrompt, "PERFORMANCE") > strings.Index(got.SystemPrompt, "CUSTOM_VIDEO_SKILL") ||
		strings.Contains(got.SystemPrompt, "DRAFT_MUST_NOT_LEAK") {
		t.Fatalf("video skill did not append safely: %s", got.SystemPrompt)
	}
}

func TestAppendVideoPromptForModelEnforcesCombinedLimit(t *testing.T) {
	base := "# 模型说明书\nmanual\n# 表演层\n" + strings.Repeat("m", maxPromptBytes-64)
	repo := &mockRepository{selected: []Skill{{ID: "video", Name: "Camera", Category: "filter", Status: "published", Tags: []string{"格挡"}, Markdown: strings.Repeat("x", 128)}}}
	result, err := (Service{repo: repo}).AppendVideoPromptSkillForModel(context.Background(), skillOfferingA, base, "格挡")
	if !errors.Is(err, ErrPrompt) || result.SystemPrompt != "" || len(result.SkillIDs) != 0 || len(result.Skills) != 0 {
		t.Fatalf("oversized composed prompt=%+v err=%v", result, err)
	}
	repo.selected[0].Markdown = "short"
	result, err = (Service{repo: repo}).AppendVideoPromptSkillForModel(context.Background(), skillOfferingA, "# 模型说明书\nmanual\n# 表演层\nperformance", "格挡")
	if err != nil || len(result.SkillIDs) != 1 || !strings.Contains(result.SystemPrompt, "short") {
		t.Fatalf("valid composed prompt=%+v err=%v", result, err)
	}
}

func TestComposeSystemAppliesModelAllowList(t *testing.T) {
	for _, stage := range []string{"image_prompt", "video_prompt"} {
		repo := &mockRepository{selected: []Skill{
			{ID: "generic", Category: "photography", Status: "published", Tags: []string{"portrait"}, Markdown: "GENERIC"},
			{ID: "allowed", Category: "photography", Status: "published", Tags: []string{"portrait"}, ApplicableModels: []string{skillOfferingA, "legacy-unresolved:old-name"}, Markdown: "ALLOW_A"},
			{ID: "denied", Category: "photography", Status: "published", Tags: []string{"portrait"}, ApplicableModels: []string{skillOfferingB}, Markdown: "DENY_B"},
			{ID: "unresolved", Category: "photography", Status: "published", Tags: []string{"portrait"}, ApplicableModels: []string{"legacy-unresolved:" + skillOfferingA}, Markdown: "DENY_UNRESOLVED"},
		}}
		got, err := (Service{repo: repo}).ComposeSystem(context.Background(), PromptInput{Stage: stage, Category: "photography", OfferingID: strings.ToUpper(skillOfferingA), Capability: "image_generation", UserText: "portrait", BaseSystem: "base", HardRules: "rules"})
		if err != nil || !slices.Equal(got.SkillIDs, []string{"allowed", "generic"}) || strings.Contains(got.SystemPrompt, "DENY_") {
			t.Fatalf("stage=%s model scoped prompt=%+v err=%v", stage, got, err)
		}
	}
}

func TestComposeSystemRequiresAndFiltersCapabilityApplicability(t *testing.T) {
	repo := &mockRepository{selected: []Skill{
		{ID: "generic", Category: "photography", Status: "published", Tags: []string{"portrait"}, Markdown: "GENERIC"},
		{ID: "image", Category: "photography", Status: "published", Tags: []string{"portrait"}, ApplicableCapabilities: []string{"image_generation"}, Markdown: "IMAGE_ONLY"},
		{ID: "edit", Category: "photography", Status: "published", Tags: []string{"portrait"}, ApplicableCapabilities: []string{"image_edit"}, Markdown: "EDIT_ONLY"},
	}}
	service := Service{repo: repo}
	for _, tc := range []struct{ capability, include, exclude string }{
		{"image_generation", "IMAGE_ONLY", "EDIT_ONLY"},
		{"image_edit", "EDIT_ONLY", "IMAGE_ONLY"},
	} {
		got, err := service.ComposeSystem(context.Background(), PromptInput{Stage: "image_prompt", Category: "photography", OfferingID: skillOfferingA, Capability: tc.capability, UserText: "portrait", BaseSystem: "base", HardRules: "rules"})
		if err != nil || !strings.Contains(got.SystemPrompt, tc.include) || strings.Contains(got.SystemPrompt, tc.exclude) || !strings.Contains(got.SystemPrompt, "GENERIC") {
			t.Fatalf("capability=%s prompt=%+v err=%v", tc.capability, got, err)
		}
	}
	got, err := service.ComposeSystem(context.Background(), PromptInput{Stage: "image_prompt", Category: "photography", OfferingID: skillOfferingA, UserText: "portrait", BaseSystem: "base", HardRules: "rules"})
	if err == nil || !errors.Is(err, ErrPrompt) || strings.Contains(got.SystemPrompt, "IMAGE_ONLY") {
		t.Fatalf("missing capability was not rejected: %+v err=%v", got, err)
	}
}

func TestCRUDServiceWithoutRepositoryFailsClosed(t *testing.T) {
	var service Service
	draft := Draft{Name: "n", Category: "filter", Purpose: "p", Markdown: "m"}
	if _, err := service.Create(context.Background(), "operator", draft); !errors.Is(err, ErrMissing) {
		t.Fatalf("Create without repo: %v", err)
	}
	if err := service.Update(context.Background(), "operator", "id", draft); !errors.Is(err, ErrMissing) {
		t.Fatalf("Update without repo: %v", err)
	}
	if _, err := service.List(context.Background(), 20, 0); !errors.Is(err, ErrMissing) {
		t.Fatalf("List without repo: %v", err)
	}
	if _, err := service.Detail(context.Background(), "id"); !errors.Is(err, ErrMissing) {
		t.Fatalf("Detail without repo: %v", err)
	}
	if err := service.SetStatus(context.Background(), "operator", "id", "publish"); !errors.Is(err, ErrMissing) {
		t.Fatalf("SetStatus without repo: %v", err)
	}
}

func TestCreateAndUpdateRequireApprovedPublicModels(t *testing.T) {
	storageErr := errors.New("catalog storage")
	for _, tc := range []struct {
		name    string
		resolve modelIDResolver
		wantErr error
	}{
		{name: "missing resolver", wantErr: ErrModelUnavailable},
		{name: "not approved", resolve: func(context.Context, string, time.Time) (string, error) { return "", nil }, wantErr: ErrModelUnavailable},
		{name: "catalog failed", resolve: func(context.Context, string, time.Time) (string, error) { return "", storageErr }, wantErr: storageErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &mockRepository{}
			service := Service{repo: repo, resolveModel: tc.resolve}
			draft := Draft{Name: "n", Category: "photography", Purpose: "p", Markdown: "m", ApplicableModels: []string{"public-a"}}
			_, createErr := service.Create(context.Background(), "operator", draft)
			if !errors.Is(createErr, tc.wantErr) {
				t.Fatalf("Create err=%v want %v", createErr, tc.wantErr)
			}
			_, updateErr := service.UpdateAndGet(context.Background(), "operator", "skill", draft, false)
			if !errors.Is(updateErr, tc.wantErr) {
				t.Fatalf("Update err=%v want %v", updateErr, tc.wantErr)
			}
			if repo.created != nil || len(repo.steps) != 0 {
				t.Fatalf("repository was mutated before model validation: %v", repo.steps)
			}
		})
	}
	repo := &mockRepository{}
	service := Service{repo: repo, resolveModel: func(_ context.Context, input string, _ time.Time) (string, error) {
		if input == "public-a" || strings.EqualFold(input, skillOfferingA) {
			return skillOfferingA, nil
		}
		return "", ErrModelUnavailable
	}}
	draft := Draft{Name: "n", Category: "photography", Purpose: "p", Markdown: "m", ApplicableModels: []string{"public-a"}}
	if _, err := service.Create(t.Context(), "operator", draft); err != nil || !slices.Equal(repo.created, []string{skillOfferingA}) {
		t.Fatalf("approved public model not persisted by UUID: models=%v err=%v", repo.created, err)
	}
	draft.ApplicableModels = []string{strings.ToUpper(skillOfferingA)}
	if updated, err := service.UpdateAndGet(t.Context(), "operator", "skill", draft, false); err != nil || !slices.Equal(updated.ApplicableModels, []string{skillOfferingA}) {
		t.Fatalf("approved UUID not normalized: updated=%v err=%v", updated.ApplicableModels, err)
	}
	draft.ApplicableModels = []string{"public-a", skillOfferingA}
	if _, err := service.Create(t.Context(), "operator", draft); !errors.Is(err, ErrInvalid) {
		t.Fatalf("accepted duplicate after UUID normalization: %v", err)
	}
}

func TestComposeSystemFailsClosedWithoutModelApplicabilityContext(t *testing.T) {
	repo := &mockRepository{selected: []Skill{{ID: "restricted", Category: "photography", Status: "published", Tags: []string{"portrait"}, ApplicableModels: []string{skillOfferingA}, Markdown: "secret"}}}
	got, err := (Service{repo: repo}).ComposeSystem(context.Background(), PromptInput{Stage: "image_prompt", Category: "photography", Capability: "image_generation", UserText: "portrait", BaseSystem: "base", HardRules: "rules"})
	if err != nil || len(got.SkillIDs) != 0 || strings.Contains(got.SystemPrompt, "secret") {
		t.Fatalf("restricted Skill injected without selected model: %+v %v", got, err)
	}
	if _, got, err := (Service{repo: repo}).Select(t.Context(), "photography", "portrait"); err != nil || len(got) != 0 {
		t.Fatalf("unscoped service selection matched a restricted Skill: %v %v", got, err)
	}
	if got := Match("portrait", repo.selected); got != nil {
		t.Fatalf("unscoped Match selected restricted Skill: %v", got.ID)
	}
	if _, err := (Service{repo: repo}).ComposeTextKeywords(t.Context(), "current-call-name", "portrait"); !errors.Is(err, ErrPrompt) {
		t.Fatalf("accepted a call name as offering UUID: %v", err)
	}
}

func TestValidationAndRouting(t *testing.T) {
	d := Draft{Name: "风格", Category: "photography", Purpose: "摄影", Markdown: "# 私有内容", Tags: []string{"肖像"}}
	if err := valid(d); err != nil {
		t.Fatal(err)
	}
	d.Markdown = strings.Repeat("a", 128*1024+1)
	if !errors.Is(valid(d), ErrInvalid) {
		t.Fatal("oversized markdown accepted")
	}
	d.Markdown = "ok"
	d.Category = "unknown"
	if !errors.Is(valid(d), ErrInvalid) {
		t.Fatal("unknown category accepted")
	}
	d.Category = "photography"
	d.Markdown = "unsafe\x00content"
	if !errors.Is(valid(d), ErrInvalid) {
		t.Fatal("control character in Skill markdown accepted")
	}
	candidates := []Skill{{Status: "draft", Tags: []string{"肖像"}}, {Status: "published", Tags: []string{"肖像"}, Markdown: "secret"}}
	if got := Match("帮我画肖像", candidates); got == nil || got.Markdown != "secret" {
		t.Fatal("published tag did not match")
	}
	if got := Match("没有匹配", candidates); got != nil {
		t.Fatal("unexpected match")
	}
}

func TestSkillStatusQueriesUseConsistentParameterType(t *testing.T) {
	if !strings.Contains(createSkillSQL, "$8::varchar") || strings.Count(updateSkillSQL, "$10::varchar") != 2 {
		t.Fatal("status assignment and comparison must share varchar type")
	}
	all := createSkillSQL + updateSkillSQL + listSkillsSQL + detailSkillSQL + selectPublishedSQL
	for _, clause := range []string{"$6::jsonb", "$7::jsonb", "applicable_models=$7::jsonb", "applicable_capabilities=$8::jsonb", "applicable_models,applicable_capabilities,created_at", "s.applicable_models,s.applicable_capabilities FROM skills"} {
		if !strings.Contains(all, clause) {
			t.Errorf("Skill applicability SQL missing %q", clause)
		}
	}
}

func TestUUIDUnique(t *testing.T) {
	a, err := uuid()
	if err != nil {
		t.Fatal(err)
	}
	b, err := uuid()
	if err != nil {
		t.Fatal(err)
	}
	if a == b || len(a) != 36 {
		t.Fatalf("invalid generated id %q", a)
	}
}

func TestNormalizedTagsAlwaysEncodeEmptyArray(t *testing.T) {
	if got := normalizedTags(nil); got == nil || len(got) != 0 {
		t.Fatalf("nil tags should become empty PostgreSQL array: %#v", got)
	}
	if got := normalizedTags([]string{"肖像"}); len(got) != 1 || got[0] != "肖像" {
		t.Fatalf("tags changed: %#v", got)
	}
}
