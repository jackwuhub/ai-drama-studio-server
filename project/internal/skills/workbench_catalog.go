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

type workbenchReference struct {
	id, kind, label, suggestion string
	keys                        []string
}

// Reference cards are operator-only. They never enter the client option catalog.
var workbenchReferences = []workbenchReference{
	{"reference.art", "art", "美术共享资料", "选型时查阅分类总纲、视觉词表和按资产类型使用的共享手册；共享手册不是独立画风。", []string{
		"library/art/_taxonomy.md", "library/art/_vocabulary.md",
		"library/art/_shared/art_prompt/art_character.md", "library/art/_shared/art_prompt/art_scene.md", "library/art/_shared/art_prompt/art_prop.md",
	}},
	{"reference.cinema", "cinema", "摄影共享资料", "摄影基础、自然现象、分类总纲及视觉词表；共享手册不是独立摄影风格。", []string{
		"library/cinema/_base", "library/cinema/_nature", "library/cinema/_taxonomy", "library/cinema/_vocabulary",
	}},
}

var workflowRules = []workflowRule{
	{"workflow.contract", "项目契约", "约定各创作环节共用的内容与交付边界。", []string{"outline", "entities", "derivatives", "script", "storyboard", "asset_prompt", "video_prompt"}, []string{projectContract}},
	{"workflow.outline", "大纲组织", "从故事点子或原文起步时用，先确立人物目标、冲突和分集走向。", []string{"outline"}, []string{"core/10_outline_architect", "core/12_source_modes", "core/15_prose_policy"}},
	{"workflow.idea", "原创构思", "Wails 在原创来源下用于发展故事构想，不适用于整理已有剧本。", []string{"outline", "script"}, []string{"core/13_idea_development.md"}},
	{"workflow.advisor", "项目配置顾问", "Wails 的前置配置顾问，用于建议题材、风格、集数和目标时长；不是服务端公开生成阶段。", nil, []string{"core/14_config_advisor"}},
	{"workflow.narrative-design", "叙事导演", "Wails 用于创作开场和节奏设计；词表供查阅，不等于每次都会注入。", []string{"outline", "script"}, []string{"library/directing/opening-rules.md", "library/directing/rhythm-curve.md", "library/directing/satisfaction-matrix.md", "library/directing/villain-design.md", "library/directing/_vocabulary.md"}},
	{"workflow.screenwriting", "剧本创作与改编", "把已有大纲、小说或素材落实为可表演的场次和对白；能力目录供 Wails 编剧按需查用。", []string{"script"}, []string{"core/30_screenwriter", "core/12_source_modes", "core/15_prose_policy", "core/script_combat_catalogue.md"}},
	{"workflow.script-ingest", "现成剧本整理", "素材本身已是剧本时保留原场次、剧情和对白；长剧本拆分是 Wails 的单独处理环节。", []string{"script"}, []string{"core/16_script_ingest", "core/17_script_split", "core/12_source_modes", "core/15_prose_policy"}},
	{"workflow.continuity", "实体设计", "根据出场事实和世界观设计角色、场景与道具；只建立基础实体，不提前设计衍生资产。系统按阶段选取。", []string{"entities"}, []string{"core/entity_character_design"}},
	{"workflow.eastern-strange", "东方志怪角色设计", "Wails 按项目配置使用的角色造型补充，不替代通用实体设计。", []string{"entities"}, []string{"core/character_eastern_strange.md"}},
	{"workflow.derivatives", "衍生资产", "在已有基础实体上设计服装、状态和空间等衍生变体。系统按阶段选取。", []string{"derivatives"}, []string{"core/25_derivative_assets"}},
	{"workflow.combat", "动作导演", "细化剧本略写的虚构武戏和动作过渡，保留定稿对白、因果与结果，不替摄影定机位。服务端仅在分镜按需引用手册，不另起一次排演调用。", []string{"storyboard"}, actionDirectionKeys},
	{"workflow.actor", "文戏表演指导", "Wails 用于解决具体表演取舍，不重写对白、剧情或切镜。", []string{"storyboard"}, []string{"core/actor_performance.md"}},
	{"workflow.storyboard", "分镜导演", "根据定稿及已确定的表演安排连续观看与子镜，不替动作导演重写排演。", []string{"storyboard"}, []string{"core/40_storyboard_director"}},
	{"workflow.photography", "摄影与镜头", "为已定稿子镜设计机位、构图、运镜、光色和成像，不改已确定的表演、切点或时长。", []string{"storyboard"}, photographyFoundationKeys},
	{"workflow.performance", "表演细化", "场面有台词、情绪变化或微动作时，用姿态、视线和停顿代替抽象形容词。分镜默认尝试使用；视频精修选择协议后使用。", []string{"storyboard", "video_prompt"}, []string{"vprompt/performance"}},
	{"workflow.asset", "资产图提示词基础", "生成角色设定图、场景图或道具图之前，先把设定变成稳定、可见的特征。系统按阶段选取。", []string{"asset_prompt"}, []string{"core/50_asset_prompt_adapter"}},
	{"workflow.video-adapter", "视频提示词通用规则", "Wails 的跨模型内容母本，保留已有分镜的声画、时序和交接；具体格式看视频协议。", []string{"video_prompt"}, []string{"core/60_video_prompt_adapter"}},
	{"workflow.audio", "音频导演", "Wails 的音频设计参考；不是服务端公开生成阶段。", nil, []string{"core/70_audio_director"}},
	{"workflow.review", "内容审校", "Wails 的文本审校与合规核查；审校不是服务端独立公开阶段。", nil, []string{"core/80_text_review.md", "core/80_quality_reviewer", "library/directing/compliance-checklist.md"}},
}

// WorkbenchCatalog includes known options even before import. The availability
// check shares Wails' prerequisites, without disclosing paths or prompt bodies.
func (s ManualStore) WorkbenchCatalog(ctx context.Context) ([]WorkbenchCategory, error) {
	categories := []WorkbenchCategory{
		{ID: "art", Label: "画风", Description: "决定资产图长什么样；用于角色、场景、道具的出图提示词。共享资料单独列出，不是客户端画风选项。"},
		{ID: "era", Label: "时代基准", Description: "给服饰、建筑和器物设定统一的年代或世界观形制。"},
		{ID: "cinema", Label: "摄影风格", Description: "决定镜头怎么拍；共享资料单独列出，不是客户端摄影选项。"},
		{ID: "story", Label: "题材", Description: "决定故事的类型、冲突和世界规则；用于大纲、剧本、分镜和视频提示词精修。"},
		{ID: "video_profile", Label: "视频提示词协议", Description: "在出片前把分镜改写成目标模型适合的提示词格式；不是上架模型列表。"},
		{ID: "workflow", Label: "流程规则", Description: "数量按职责卡片计，不按 Markdown 文件计。含 Wails 内部环节；「可用」表示关联手册齐备，不代表平台有独立调用接口。"},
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
	for _, reference := range workbenchReferences {
		keys = append(keys, reference.keys...)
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
				if len(rule.stages) == 0 {
					item.Stages = []WorkbenchStage{{rule.id, "Wails 内部环节", allManualKeysPresent(found, rule.keys)}}
				}
				category.Items = append(category.Items, item)
			}
			continue
		}
		for _, reference := range workbenchReferences {
			if reference.kind == category.ID {
				category.Items = append(category.Items, WorkbenchItem{ID: reference.id, Label: reference.label, Suggestion: reference.suggestion,
					Stages: []WorkbenchStage{{reference.id, "共享手册", allManualKeysPresent(found, reference.keys)}}})
			}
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
