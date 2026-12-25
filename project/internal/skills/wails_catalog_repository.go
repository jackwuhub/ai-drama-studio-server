package skills

import (
	"context"
	"errors"
	"strings"
)

var ErrWailsOptionUnavailable = errors.New("Wails skill option unavailable")

type WailsStage struct {
	ID          string   `json:"id"`
	Label       string   `json:"label"`
	Description string   `json:"description"`
	OptionKinds []string `json:"option_kinds"`
	AssetKinds  []string `json:"asset_kinds,omitempty"`
}

const (
	WailsPhotographyPhase = "photography"
	WailsLockedVideoPhase = "locked_refinement"
)

func ValidWailsSourceMode(stage, mode string) bool {
	return mode == "" || stage == "script" && mode == "script"
}

func ValidWailsSkillPhase(stage, phase string) bool {
	return phase == "" || stage == "storyboard" && phase == WailsPhotographyPhase || stage == "video_prompt" && phase == WailsLockedVideoPhase
}

var photographyFoundationKeys = []string{"core/47_camera_essentials", "library/cinema/_base", "library/cinema/_nature", "library/cinema/_taxonomy", "library/cinema/_vocabulary"}

func WailsStages() []WailsStage {
	return []WailsStage{
		{"outline", "故事大纲", "从创意、小说或现成剧本提炼故事结构。", []string{"story"}, nil},
		{"entities", "实体提取", "提取角色、场景、道具及连续性设定。", []string{}, nil},
		{"script", "剧本", "撰写对白和场景，或整理已有剧本；可选题材、时代、画风和摄影。", []string{"story", "era", "art", "cinema"}, nil},
		{"storyboard", "分镜", "将剧本转成镜头、调度与表演。", []string{"story", "cinema"}, nil},
		{"derivatives", "衍生资产", "根据基础设定拆分服装、状态等资产变体。", []string{}, nil},
		{"asset_prompt", "资产图提示词", "按角色、场景或道具编写出图提示词；摄影仅用于场景设定图。", []string{"art", "era", "cinema"}, []string{"character", "scene", "prop", "character_derivative", "scene_derivative", "prop_derivative"}},
		{"video_prompt", "视频提示词精修", "按目标视频模型的写作协议和分镜事实优化提示词。", []string{"video_profile", "story", "cinema"}, nil},
	}
}

type WailsOption struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	Label      string `json:"label"`
	PreviewURL string `json:"preview_url,omitempty"`
	key        string
	custom     bool
	suggestion string
	hasPreview bool
	stages     []string
}

func (o WailsOption) HasUploadedPreview() bool { return o.hasPreview }

func (o WailsOption) supportsStage(stage WailsStage) bool {
	if o.custom && o.Kind == "cinema" && stage.ID == "asset_prompt" {
		return false // Uploaded cinema options keep their existing DB stage contract.
	}
	return containsString(stage.OptionKinds, o.Kind) && (o.stages == nil || containsString(o.stages, stage.ID))
}

func wailsOptions() []WailsOption {
	var out []WailsOption
	add := func(kind, prefix, suffix, entries string) {
		for _, pair := range strings.Split(entries, "|") {
			slug, label, _ := strings.Cut(pair, ":")
			out = append(out, WailsOption{ID: kind + "." + slug, Kind: kind, Label: label, key: prefix + slug + suffix})
		}
	}
	add("story", "library/story/", "/narrative", "wuxia:武侠|fantasy:玄幻／奇幻|xianxia:仙侠|action:动作|comedy:喜剧|crime:犯罪|drama:剧情|family:家庭|horror:恐怖|mystery:悬疑|romance:爱情|scifi:科幻|urban:都市|war:战争")
	add("art", "library/art/", "/style", "photoreal-wuxia:写实武侠|guofeng-3d:国风 3D|ink-wash:水墨|photoreal-filmic:电影写实|photoreal-urban:都市写实|photoreal-commercial:商业写实|90s-cel-citypop:90 年代赛璐珞|aardman:黏土定格|burton-gothic:伯顿哥特|cartoon-saloon:Cartoon Saloon|disney:迪士尼|dreamworks:梦工厂|euro-comic-gouache:欧式水粉漫画|ghibli:吉卜力|grotesque-handdrawn:怪诞手绘|laika:莱卡定格|pixar:皮克斯|retro-pixel:复古像素|shanghai-anime:上海动画|shanghai-classic:上海美术经典|shinkai:新海诚|spider-verse:蜘蛛宇宙|wool-felt:羊毛毡")
	add("cinema", "library/cinema/", "/camera", "kinghu-wuxia:胡金铨武侠|tsui-hark-wuxia:徐克武侠|shaw-brothers-studio:邵氏棚拍|john-woo-ballet:吴宇森动作|ang-lee-restraint:李安克制|bong-joon-ho-class:奉俊昊阶层构图|cameron-spectacle:卡梅隆奇观|film-noir-lowkey:黑色电影低调光|graphic-flat:平面图形|jia-zhangke-dust:贾樟柯纪实|jiang-wen-overexposure:姜文过曝|kubrick-one-point:库布里克一点透视|kurosawa-weather-formation:黑泽明天气与阵形|nolan-imax:诺兰大银幕|ozu-low-angle:小津低机位|park-chan-wook-symphony:朴赞郁镜头交响|spielberg-wonder:斯皮尔伯格惊奇|takeshi-kitano-still:北野武静镜|toon-soft:柔和动画摄影|wes-anderson-flat:韦斯·安德森平面构图|wong-kar-wai-neon:王家卫霓虹|zhang-yimou-blocks:张艺谋色块")
	add("era", "library/era/", ".md", "tang:唐代|song:宋代|ming:明代|china-1970s:1970 年代中国|modern-china:现代中国|high_elven:高等精灵|third_age:第三纪元")
	add("video_profile", "vprompt/", "", "generic:通用|seedance:Seedance／SeedDrama|jimeng:即梦|wan:通义万相 Wan|kling:可灵 Kling|hailuo:海螺 Hailuo|h3:MiniMax H3|cogvideox:清影 CogVideoX|grok:Grok Imagine")
	return out
}

func wailsStage(id string) (WailsStage, bool) {
	for _, stage := range WailsStages() {
		if stage.ID == id {
			return stage, true
		}
	}
	return WailsStage{}, false
}

func wailsOption(id string) (WailsOption, bool) {
	for _, option := range wailsOptions() {
		if option.ID == id {
			return option, true
		}
	}
	return WailsOption{}, false
}

func wailsOptionKeys(stage string, option WailsOption) []string {
	switch {
	case stage == "asset_prompt":
		return []string{option.key, "core/50_asset_prompt_adapter"}
	case option.Kind == "video_profile":
		return []string{option.key, "vprompt/performance"}
	default:
		return []string{option.key}
	}
}

// WailsOptions only returns curated metadata whose required text exists. SQL
// The public projection never returns private prompt bodies.
func (s ManualStore) WailsOptions(ctx context.Context, stageID string) ([]WailsOption, error) {
	return s.WailsSceneOptions(ctx, stageID, "", "")
}

func (s ManualStore) WailsSceneOptions(ctx context.Context, stageID, phase, assetKind string) ([]WailsOption, error) {
	stage, ok := wailsStage(stageID)
	if !ok || !ValidWailsSkillPhase(stageID, phase) || assetKind != "" && !containsString(stage.AssetKinds, assetKind) {
		return nil, ErrInvalidManual
	}
	if phase == WailsPhotographyPhase {
		stage.OptionKinds = []string{"cinema"}
	} else if phase == WailsLockedVideoPhase {
		stage.OptionKinds = []string{"video_profile"}
	} else if stageID == "asset_prompt" && assetKind != "scene" {
		stage.OptionKinds = []string{"art", "era"}
	}
	out := []WailsOption{}
	if len(stage.OptionKinds) == 0 {
		return out, nil
	}
	var candidates []WailsOption
	var keys []string
	if phase == WailsPhotographyPhase {
		keys = append(keys, photographyFoundationKeys...)
	}
	custom, err := s.customWailsOptions(ctx)
	if err != nil {
		return nil, err
	}
	builtin, err := s.builtinWailsOptions(ctx)
	if err != nil {
		return nil, err
	}
	for _, option := range append(builtin, custom...) {
		if option.supportsStage(stage) {
			candidates = append(candidates, option)
			for _, key := range wailsOptionKeys(stageID, option) {
				if !isUploadedSkillKey(key) {
					keys = append(keys, key)
				}
			}
		}
	}
	found, err := s.availableManualKeys(ctx, keys)
	if err != nil {
		return nil, err
	}
	if phase == WailsPhotographyPhase && !allManualKeysPresent(found, photographyFoundationKeys) {
		return out, nil
	}
	for _, option := range candidates {
		if option.custom {
			found[option.key] = true
		}
		if allManualKeysPresent(found, wailsOptionKeys(stageID, option)) {
			out = append(out, option)
		}
	}
	return out, nil
}

func allManualKeysPresent(found map[string]bool, keys []string) bool {
	for _, key := range keys {
		if !found[key] {
			return false
		}
	}
	return len(keys) > 0
}

func (s ManualStore) availableManualKeys(ctx context.Context, keys []string) (map[string]bool, error) {
	rows, err := s.DB.Query(ctx, `SELECT DISTINCT path FROM skill_manuals WHERE path = ANY($1) AND btrim(body) <> ''`, keys)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	found := map[string]bool{}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		found[key] = true
	}
	return found, rows.Err()
}

func containsString(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}

func (s ManualStore) wailsSelection(ctx context.Context, req StageRequest) (required, optional []string, err error) {
	stage, ok := wailsStage(req.Stage)
	if !ok || len(req.OptionIDs) > len(stage.OptionKinds) {
		return nil, nil, ErrInvalidManual
	}
	if req.Phase != "" && (req.StoryStyle != "" || req.CinemaStyle != "") {
		return nil, nil, ErrInvalidManual // Use the canonical photography option ID.
	}
	if req.Stage == "asset_prompt" {
		if !containsString(stage.AssetKinds, req.AssetKind) {
			return nil, nil, ErrInvalidManual
		}
		required = append(required, "core/50_asset_prompt_adapter")
	} else if req.AssetKind != "" {
		return nil, nil, ErrInvalidManual
	}
	selected := map[string]WailsOption{}
	for _, id := range req.OptionIDs {
		option, err := s.resolveWailsOption(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		if !option.supportsStage(stage) || selected[option.Kind].ID != "" ||
			(req.Phase == WailsPhotographyPhase && option.Kind != "cinema") ||
			(req.Phase == WailsLockedVideoPhase && option.Kind != "video_profile") ||
			(req.Stage == "asset_prompt" && option.Kind == "cinema" && req.AssetKind != "scene") ||
			(option.Kind == "story" && strings.TrimSpace(req.StoryStyle) != "") ||
			(option.Kind == "cinema" && strings.TrimSpace(req.CinemaStyle) != "") {
			return nil, nil, ErrInvalidManual
		}
		selected[option.Kind] = option
		if option.Kind == "art" && req.Trace != nil && req.Trace.selectedArt != nil {
			req.Trace.selectedArt[CanonicalManualKey(option.key)] = id
		}
	}
	for _, kind := range stage.OptionKinds {
		option, ok := selected[kind]
		if !ok {
			continue
		}
		required = append(required, option.key)
		if kind == "video_profile" {
			required = append(required, "vprompt/performance")
		}
		if kind == "art" && req.Stage == "asset_prompt" && !option.custom {
			optional = append(optional, strings.TrimSuffix(option.key, "/style")+"/art_prompt/art_"+req.AssetKind)
		}
	}
	if req.Stage == "asset_prompt" && (req.AssetKind == "character" || req.AssetKind == "scene" || req.AssetKind == "prop") {
		optional = append(optional, "library/art/_shared/art_prompt/art_"+req.AssetKind+".md")
	}
	if req.Stage == "asset_prompt" && req.AssetKind == "scene" {
		if selected["cinema"].ID == "" {
			optional = append(optional, "library/cinema/nolan-imax/camera")
		}
		optional = append(optional, "library/cinema/_base")
	}
	return required, optional, nil
}
