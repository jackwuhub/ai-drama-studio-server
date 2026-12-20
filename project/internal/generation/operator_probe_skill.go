package generation

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"ai-drama-studio-server/internal/skills"
)

var (
	ErrOperatorProbeSkill        = errors.New("operator probe skill unavailable or invalid")
	ErrOperatorProbeSkillCatalog = errors.New("operator probe skill catalog unavailable")
)

// OperatorProbeSkill accepts only identifiers from the formal production
// workflow, never private text or legacy free-form style slugs.
type OperatorProbeSkill struct {
	Stage      string   `json:"stage"`
	OptionIDs  []string `json:"option_ids,omitempty"`
	AssetKind  string   `json:"asset_kind,omitempty"`
	SourceMode string   `json:"source_mode,omitempty"`
}

type OperatorProbeSkillOptions struct {
	Stages  []skills.WailsStage  `json:"stages"`
	Options []skills.WailsOption `json:"options"`
}

func operatorProbeSkillStage(mode, stage string) bool {
	if IsConfiguredTextProbeMode(mode) {
		return true // Caller intersects with the formal list of stages.
	}
	switch mode {
	case "image_generation", "image_edit":
		return skillStageMatchesCapability(mode, stage)
	case "video_generation", "video_image_to_video", "video_to_video":
		return skillStageMatchesCapability("video_generation", stage)
	}
	return false // Upscaling is a promptless operation.
}

func operatorProbeSkillStages(mode string) []skills.WailsStage {
	stages := []skills.WailsStage{}
	for _, item := range skills.WailsStages() {
		if operatorProbeSkillStage(mode, item.ID) {
			stages = append(stages, item)
		}
	}
	return stages
}

func (s *Service) ConfiguredProbeSkillOptions(ctx context.Context, mode, stage string) (OperatorProbeSkillOptions, error) {
	out := OperatorProbeSkillOptions{Stages: operatorProbeSkillStages(mode), Options: []skills.WailsOption{}}
	if stage != "" && !slices.ContainsFunc(out.Stages, func(item skills.WailsStage) bool { return item.ID == stage }) {
		return OperatorProbeSkillOptions{}, ErrOperatorProbeSkill
	}
	if s == nil || s.Manuals == nil || s.Manuals.DB == nil {
		return OperatorProbeSkillOptions{}, ErrOperatorProbeSkillCatalog
	}
	if stage != "" {
		items, err := s.Manuals.WailsOptions(ctx, stage)
		if err != nil {
			return OperatorProbeSkillOptions{}, ErrOperatorProbeSkillCatalog
		}
		out.Options = items
	}
	return out, nil
}

type stageAssembler interface {
	AssembleTextSystem(context.Context, skills.StageRequest) (string, error)
}

// Compose before the native request is constructed, so the original input
// constraints remain in force and the selected protocol assigns the role.
func resolveOperatorProbeSkill(ctx context.Context, manuals stageAssembler, mode, prompt string, choice OperatorProbeSkill) (string, error) {
	stages := operatorProbeSkillStages(mode)
	stageIndex := slices.IndexFunc(stages, func(item skills.WailsStage) bool { return item.ID == choice.Stage })
	if stageIndex < 0 || (choice.SourceMode != "" && (choice.Stage != "script" || choice.SourceMode != "script")) || strings.TrimSpace(prompt) == "" {
		return "", ErrOperatorProbeSkill
	}
	stage := stages[stageIndex]
	if len(choice.OptionIDs) > len(stage.OptionKinds) ||
		(len(stage.AssetKinds) != 0 && !slices.Contains(stage.AssetKinds, choice.AssetKind)) ||
		(len(stage.AssetKinds) == 0 && choice.AssetKind != "") {
		return "", ErrOperatorProbeSkill
	}
	skill := SkillContext{Stage: choice.Stage, OptionIDs: choice.OptionIDs, AssetKind: choice.AssetKind, SourceMode: choice.SourceMode}
	body := make(map[string]json.RawMessage)
	var err error
	if IsConfiguredTextProbeMode(mode) {
		body["messages"], _ = json.Marshal([]map[string]string{{"role": "user", "content": prompt}})
		err = applySkill(ctx, manuals, body, skill, nil)
	} else {
		body["prompt"], _ = json.Marshal(prompt)
		err = applyMediaSkill(ctx, manuals, body, skill, nil)
	}
	if errors.Is(err, ErrStoreInput) || errors.Is(err, skills.ErrWailsOptionUnavailable) {
		return "", ErrOperatorProbeSkill
	}
	if err != nil {
		return "", ErrOperatorProbeSkillCatalog
	}
	if IsConfiguredTextProbeMode(mode) {
		var messages []struct{ Content string }
		if json.Unmarshal(body["messages"], &messages) == nil && len(messages) == 2 {
			return messages[0].Content, nil
		}
	} else {
		var expanded string
		if json.Unmarshal(body["prompt"], &expanded) == nil {
			return expanded, nil
		}
	}
	return "", ErrOperatorProbeSkillCatalog
}
