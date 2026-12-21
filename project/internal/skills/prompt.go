package skills

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

var ErrPrompt = errors.New("invalid skill prompt request")

var safePromptToken = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

const (
	maxPromptSkills = 5
	maxPromptBytes  = 64 * 1024
)

// PromptInput describes a trusted server-side prompt assembly request. Stage,
// category and user text must come from an authorized generation adapter after
// it has validated the offering and request. The HTTP client must never supply
// Markdown or an upstream system prompt directly.
type PromptInput struct {
	Stage, Category, OfferingID, Capability, UserText, BaseSystem, HardRules string
}

type PromptResult struct {
	SystemPrompt string
	SkillIDs     []string
	Skills       []SkillSnapshot
}

type SkillSnapshot struct {
	ID, Name, Category, Status, Markdown string
	Revision                             int
	SHA256                               string
}

var promptStages = map[string]bool{
	"outline": true, "script": true, "entities": true,
	"storyboard": true, "video_prompt": true,
	"image_prompt": true, "video_generation": true,
}

// ComposeSystem selects only current published Skill revisions. Matching
// Skills are appended after the server's base system prompt and before its hard
// output rules. This makes private Skill text useful while retaining a final,
// deterministic policy boundary. The method does not call an upstream API.
func (s Service) ComposeSystem(ctx context.Context, in PromptInput) (PromptResult, error) {
	if !validPromptToken(in.Stage) || !promptStages[in.Stage] || !validPromptToken(in.Category) || (in.Category != "photography" && in.Category != "xianxia" && in.Category != "filter") ||
		strings.TrimSpace(in.UserText) == "" || len(in.UserText) > 32*1024 || len(in.BaseSystem) > maxPromptBytes || len(in.HardRules) > 32*1024 {
		return PromptResult{}, ErrPrompt
	}
	if !validPromptText(in.UserText) || !validPromptText(in.BaseSystem) || !validPromptText(in.HardRules) {
		return PromptResult{}, ErrPrompt
	}
	if in.Capability == "" || !validCapability(in.Capability) {
		return PromptResult{}, ErrPrompt
	}
	if in.OfferingID != "" && !snapshotUUID.MatchString(in.OfferingID) {
		return PromptResult{}, ErrPrompt
	}
	if !s.Available() {
		return PromptResult{}, ErrMissing
	}
	if len(in.BaseSystem)+len(in.HardRules)+len(in.UserText)+8*1024 > maxPromptBytes {
		return PromptResult{}, ErrPrompt
	}
	return s.composeMatchingSystem(ctx, in)
}

func (s Service) ComposeTextKeywords(ctx context.Context, offeringID, userText string) (PromptResult, error) {
	if offeringID != "" && !snapshotUUID.MatchString(offeringID) {
		return PromptResult{}, ErrPrompt
	}
	if strings.TrimSpace(userText) == "" {
		return PromptResult{}, nil
	}
	if !s.Available() {
		return PromptResult{}, ErrMissing
	}
	return s.composeMatchingSystem(ctx, PromptInput{OfferingID: offeringID, Capability: "text", UserText: userText})
}

func (s Service) composeMatchingSystem(ctx context.Context, in PromptInput) (PromptResult, error) {
	candidates, err := s.repository().selectPublished(ctx, in.Category)
	if err != nil {
		return PromptResult{}, err
	}
	selected := selectApplicablePromptSkills(in.UserText, in.Category, in.OfferingID, in.Capability, candidates)
	if in.BaseSystem != "" && in.HardRules != "" && len(in.BaseSystem)+len(in.HardRules)+8*1024 > maxPromptBytes {
		return PromptResult{}, ErrPrompt
	}
	var prompt strings.Builder
	prompt.Grow(len(in.BaseSystem) + len(in.HardRules))
	prompt.WriteString(strings.TrimSpace(in.BaseSystem))
	result := PromptResult{SkillIDs: make([]string, 0, len(selected))}
	for _, skill := range selected {
		section := "\n\n# 服务端私有 Skill：" + strings.TrimSpace(skill.Name) + "\n" + strings.TrimSpace(skill.Markdown)
		if prompt.Len()+len(section)+len(in.HardRules) > maxPromptBytes {
			return PromptResult{}, ErrPrompt
		}
		prompt.WriteString(section)
		result.SkillIDs = append(result.SkillIDs, skill.ID)
		result.Skills = append(result.Skills, snapshot(skill))
	}
	if rules := strings.TrimSpace(in.HardRules); rules != "" {
		prompt.WriteString("\n\n# 服务端输出约束（优先级最高）\n")
		prompt.WriteString(rules)
	}
	if prompt.Len() > maxPromptBytes {
		return PromptResult{}, ErrPrompt
	}
	result.SystemPrompt = prompt.String()
	return result, nil
}

func validPromptToken(value string) bool {
	return len(value) <= 64 && safePromptToken.MatchString(value)
}

func validPromptText(value string) bool {
	for _, r := range value {
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
			return false
		}
	}
	return true
}

// AppendVideoPromptSkill injects a private operator Skill into an already
// selected model-specific prompt. The caller is responsible for placing hard
// rules after the returned text. No client-facing endpoint returns the result.
func (s Service) AppendVideoPromptSkill(ctx context.Context, baseSystem, userText string) (PromptResult, error) {
	if len(baseSystem) > maxPromptBytes || strings.TrimSpace(userText) == "" || len(userText) > 32*1024 || !validPromptText(baseSystem) || !validPromptText(userText) || !containsVideoMarker(baseSystem) {
		return PromptResult{}, ErrPrompt
	}
	if !s.Available() {
		return PromptResult{}, ErrMissing
	}
	candidates, err := s.repository().selectPublished(ctx, "filter")
	if err != nil {
		return PromptResult{}, err
	}
	selected := selectApplicablePromptSkills(userText, "filter", "", "video_generation", candidates)
	var b strings.Builder
	b.WriteString(strings.TrimSpace(baseSystem))
	result := PromptResult{SkillIDs: make([]string, 0, len(selected))}
	for _, skill := range selected {
		section := "\n\n# 服务端私有视频提示词 Skill：" + strings.TrimSpace(skill.Name) + "\n" + strings.TrimSpace(skill.Markdown)
		if b.Len()+len(section) > maxPromptBytes {
			return PromptResult{}, ErrPrompt
		}
		b.WriteString(section)
		result.SkillIDs = append(result.SkillIDs, skill.ID)
		result.Skills = append(result.Skills, snapshot(skill))
	}
	if b.Len() > maxPromptBytes {
		return PromptResult{}, ErrPrompt
	}
	result.SystemPrompt = b.String()
	return result, nil
}

// AppendVideoPromptSkillForModel applies the same video writing Skill after the
// caller's reviewed model/performance manuals, while honoring model allow-lists.
// The UUID must come from an admitted offering, never from a public request.
func (s Service) AppendVideoPromptSkillForModel(ctx context.Context, offeringID, baseSystem, userText string) (PromptResult, error) {
	if !snapshotUUID.MatchString(offeringID) || len(baseSystem) > maxPromptBytes || strings.TrimSpace(userText) == "" || len(userText) > 32*1024 || !validPromptText(baseSystem) || !validPromptText(userText) || !containsVideoMarker(baseSystem) {
		return PromptResult{}, ErrPrompt
	}
	if !s.Available() {
		return PromptResult{}, ErrMissing
	}
	candidates, err := s.repository().selectPublished(ctx, "filter")
	if err != nil {
		return PromptResult{}, err
	}
	selected := selectApplicablePromptSkills(userText, "filter", offeringID, "video_generation", candidates)
	var b strings.Builder
	b.WriteString(strings.TrimSpace(baseSystem))
	result := PromptResult{SkillIDs: make([]string, 0, len(selected))}
	for _, skill := range selected {
		section := "\n\n# 服务端私有视频提示词 Skill：" + strings.TrimSpace(skill.Name) + "\n" + strings.TrimSpace(skill.Markdown)
		if b.Len()+len(section) > maxPromptBytes {
			return PromptResult{}, ErrPrompt
		}
		b.WriteString(section)
		result.SkillIDs = append(result.SkillIDs, skill.ID)
		result.Skills = append(result.Skills, snapshot(skill))
	}
	result.SystemPrompt = b.String()
	return result, nil
}

func containsVideoMarker(base string) bool {
	return strings.Contains(base, "# 模型说明书") && strings.Contains(base, "# 表演层")
}

func snapshot(skill Skill) SkillSnapshot {
	return SkillSnapshot{ID: skill.ID, Name: skill.Name, Category: skill.Category, Status: skill.Status,
		Revision: skill.Revision, Markdown: skill.Markdown, SHA256: contentHash(skill.Markdown)}
}

func contentHash(markdown string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(markdown)))
}

func selectPromptSkills(text string, candidates []Skill) []Skill {
	return selectPromptSkillsForCategory(text, "", unrestrictedSkills(candidates))
}

func selectPromptSkillsForCategory(text, category string, candidates []Skill) []Skill {
	needle := strings.ToLower(text)
	type scored struct {
		skill Skill
		score int
	}
	var matches []scored
	for _, candidate := range candidates {
		if candidate.Status != "published" || strings.TrimSpace(candidate.Markdown) == "" {
			continue
		}
		if category != "" && candidate.Category != category {
			continue
		}
		score := 0
		for _, tag := range candidate.Tags {
			tag = strings.ToLower(strings.TrimSpace(tag))
			if tag != "" && strings.Contains(needle, tag) {
				score += len([]rune(tag))
			}
		}
		if score > 0 {
			matches = append(matches, scored{skill: candidate, score: score})
		}
	}
	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		return matches[i].skill.ID < matches[j].skill.ID
	})
	if len(matches) > maxPromptSkills {
		matches = matches[:maxPromptSkills]
	}
	selected := make([]Skill, len(matches))
	for i := range matches {
		selected[i] = matches[i].skill
	}
	return selected
}

func unrestrictedSkills(candidates []Skill) []Skill {
	eligible := make([]Skill, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.appliesToOffering("") {
			eligible = append(eligible, candidate)
		}
	}
	return eligible
}

// appliesToOffering compares only the trusted UUID; non-empty unresolved
// lists are still restricted and a name can never be used as a lookup key.
func (s Skill) appliesToOffering(offeringID string) bool {
	return len(s.ApplicableModels) == 0 || snapshotUUID.MatchString(offeringID) && contains(s.ApplicableModels, strings.ToLower(offeringID))
}

func selectApplicablePromptSkills(text, category, offeringID, capability string, candidates []Skill) []Skill {
	if capability == "" || !validCapability(capability) {
		return nil
	}
	eligible := make([]Skill, 0, len(candidates))
	for _, candidate := range candidates {
		if category != "" && candidate.Category != category {
			continue
		}
		if len(candidate.ApplicableCapabilities) != 0 && !contains(candidate.ApplicableCapabilities, capability) {
			continue
		}
		if !candidate.appliesToOffering(offeringID) {
			continue
		}
		eligible = append(eligible, candidate)
	}
	return selectPromptSkillsForCategory(text, category, eligible)
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
