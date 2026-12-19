package skills

import "context"

type WorkbenchCategory struct {
	ID          string          `json:"id"`
	Label       string          `json:"label"`
	Description string          `json:"description"`
	Items       []WorkbenchItem `json:"items"`
}

type WorkbenchItem struct {
	ID         string           `json:"id"`
	Label      string           `json:"label"`
	Suggestion string           `json:"suggestion"`
	Stages     []WorkbenchStage `json:"stages"`
	PreviewURL string           `json:"preview_url,omitempty"`
	Custom     bool             `json:"custom,omitempty"`
	Editable   bool             `json:"editable,omitempty"`
	hasPreview bool
}

func (item WorkbenchItem) HasUploadedPreview() bool { return item.hasPreview }

type WorkbenchStage struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Available bool   `json:"available"`
}

type workflowRule struct {
	id, label, suggestion string
	stages                []string
	keys                  []string
}

var workflowRules = []workflowRule{
	{"workflow.outline", "大纲组织", "从故事点子或原文起步时用，先确立人物目标、冲突和分集走向。系统按阶段选取。", []string{"outline"}, []string{"core/10_outline_architect", "core/12_source_modes", "core/15_prose_policy"}},
	{"workflow.continuity", "角色与场景连续性", "长篇、多集或多人故事先用它核对角色、地点和道具设定，避免后续前后不一致。系统按阶段选取。", []string{"entities"}, []string{"core/20_continuity_bible", "core/50_asset_prompt_adapter", "core/15_prose_policy"}},
	{"workflow.screenwriting", "剧本改写", "已有大纲、小说或素材，要把事件落实为可表演的场次和对白时用。系统按阶段选取。", []string{"script"}, []string{"core/30_screenwriter", "core/12_source_modes", "core/15_prose_policy"}},
	{"workflow.script-ingest", "现成剧本整理", "素材本身已是剧本、需要保留原场次和对白而不是重新创作时用。由剧本来源模式触发。", []string{"script"}, []string{"core/16_script_ingest", "core/12_source_modes", "core/15_prose_policy"}},
	{"workflow.storyboard", "分镜导演与镜头基础", "有剧本后，用来决定镜头覆盖、景别、人物调度和动作连续性。系统按阶段选取。", []string{"storyboard"}, []string{"core/40_storyboard_director", "core/47_camera_essentials", "library/cinema/_nature"}},
	{"workflow.performance", "表演细化", "场面有台词、情绪变化或微动作时，用姿态、视线和停顿代替抽象形容词。分镜默认尝试使用；视频精修选择协议后使用。", []string{"storyboard", "video_prompt"}, []string{"vprompt/performance"}},
	{"workflow.combat", "影视武戏分镜", "仅在影视动作场面需要补充节奏、空间与镜头连贯性时用。分镜按关键词识别，实际引用以调用记录为准。", []string{"storyboard"}, []string{"library/combat/binding-template", "library/combat/pacing-completion-rate", "library/combat/combat-core", "library/combat/combat-camera"}},
	{"workflow.asset", "资产图提示词基础", "生成角色设定图、场景图或道具图之前，先把设定变成稳定、可见的特征。系统按阶段选取。", []string{"asset_prompt"}, []string{"core/50_asset_prompt_adapter"}},
}

// WorkbenchCatalog includes known options even before import. The availability
// check shares Wails' prerequisites, without disclosing paths or prompt bodies.
func (s ManualStore) WorkbenchCatalog(ctx context.Context) ([]WorkbenchCategory, error) {
	categories := []WorkbenchCategory{
		{ID: "art", Label: "画风", Description: "决定资产图长什么样；用于角色、场景、道具的出图提示词，不直接控制镜头。"},
		{ID: "era", Label: "时代基准", Description: "给服饰、建筑和器物设定统一的年代或世界观形制。"},
		{ID: "cinema", Label: "摄影风格", Description: "决定镜头怎么拍；用于分镜和视频提示词精修，不等同于画风。"},
		{ID: "story", Label: "题材", Description: "决定故事的类型、冲突和世界规则；用于大纲、剧本、分镜和视频提示词精修。"},
		{ID: "video_profile", Label: "视频提示词协议", Description: "在出片前把分镜改写成目标模型适合的提示词格式；不是上架模型列表。"},
		{ID: "workflow", Label: "流程规则", Description: "由系统按阶段或条件使用，创作者无需在 Wails 手选；此处状态仅反映所列基础手册是否齐备。"},
	}
	options, err := s.builtinWailsOptions(ctx)
	if err != nil {
		return nil, err
	}
	stages := WailsStages()
	custom, err := s.customWailsOptions(ctx)
	if err != nil {
		return nil, err
	}
	options = append(options, custom...)
	var keys []string
	for _, opt := range options {
		for _, stage := range stages {
			if opt.supportsStage(stage) {
				keys = append(keys, wailsOptionKeys(stage.ID, opt)...)
			}
		}
	}
	for _, rule := range workflowRules {
		keys = append(keys, rule.keys...)
	}
	found, err := s.availableManualKeys(ctx, keys)
	if err != nil {
		return nil, err
	}
	for _, opt := range custom {
		found[opt.key] = true
	}
	for i := range categories {
		category := &categories[i]
		if category.ID == "workflow" {
			for _, rule := range workflowRules {
				item := WorkbenchItem{ID: rule.id, Label: rule.label, Suggestion: rule.suggestion}
				for _, stage := range stages {
					if containsString(rule.stages, stage.ID) {
						item.Stages = append(item.Stages, WorkbenchStage{stage.ID, stage.Label, allManualKeysPresent(found, rule.keys)})
					}
				}
				category.Items = append(category.Items, item)
			}
			continue
		}
		for _, opt := range options {
			if opt.Kind != category.ID {
				continue
			}
			item := WorkbenchItem{ID: opt.ID, Label: opt.Label, Suggestion: optionSuggestion(opt), Editable: true}
			if opt.suggestion != "" {
				item.Suggestion = opt.suggestion
			}
			if opt.custom {
				item.Custom, item.Suggestion, item.hasPreview = true, opt.suggestion, opt.hasPreview
			}
			for _, stage := range stages {
				if opt.supportsStage(stage) {
					item.Stages = append(item.Stages, WorkbenchStage{stage.ID, stage.Label, allManualKeysPresent(found, wailsOptionKeys(stage.ID, opt))})
				}
			}
			category.Items = append(category.Items, item)
		}
	}
	return categories, nil
}
