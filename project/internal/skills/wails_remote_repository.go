package skills

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// WailsRemoteProfile is intentionally opt-in: old clients retain their existing
// Skill behavior, while Wails keeps its task prompts, scheduling and validators.
const WailsRemoteProfile = "wails-v1"

const wailsAssetAdapter = "core/50_asset_prompt_adapter"
const wailsAssetAdapterSection = "基础资产图通用保真"

func WailsRemoteStages() []WailsStage {
	stages := WailsStages()
	for i := range stages {
		switch stages[i].ID {
		case "entities":
			stages[i].OptionKinds = []string{"story", "art", "era"}
		case "asset_prompt":
			stages[i].AssetKinds = []string{"character", "scene", "prop"}
			stages[i].OptionKinds = []string{"art", "era", "story", "cinema"}
		case "storyboard":
			stages[i].OptionKinds = []string{"cinema"}
		case "video_prompt":
			stages[i].OptionKinds = []string{"video_profile"}
		}
	}
	return stages
}

func wailsRemoteStage(id string) (WailsStage, bool) {
	for _, stage := range WailsRemoteStages() {
		if stage.ID == id {
			return stage, true
		}
	}
	return WailsStage{}, false
}

var wailsSourceHeadings = map[string]string{
	"novel": "小说 / 故事改编", "idea": "一句话灵感", "poem": "诗歌 / 歌词",
	"news": "新闻 / 真实事件", "sequel": "续写 / 下一季", "script": "成品剧本",
}

func ValidSkillInvocation(profile, stage, phase, mode string, episode int) bool {
	if profile == "" {
		return episode == 0 && ValidWailsSourceMode(stage, mode) && ValidWailsSkillPhase(stage, phase)
	}
	if profile != WailsRemoteProfile || episode < 0 || episode > 10000 || episode != 0 && stage != "script" {
		return false
	}
	switch stage {
	case "outline", "script":
		return phase == "" && (mode == "" || wailsSourceHeadings[mode] != "")
	case "entities", "derivatives", "asset_prompt":
		return phase == "" && mode == ""
	case "storyboard":
		return mode == "" && (phase == "draft" || phase == "photography" || phase == "direct_photography")
	case "video_prompt":
		return mode == "" && phase == WailsLockedVideoPhase
	default:
		return false
	}
}

// WailsRemoteOptions reports only choices valid for a specific desktop call.
func (s ManualStore) WailsRemoteOptions(ctx context.Context, stage, phase, mode, assetKind string) ([]WailsOption, error) {
	if !ValidSkillInvocation(WailsRemoteProfile, stage, phase, mode, 0) || assetKind != "" && stage != "asset_prompt" {
		return nil, ErrInvalidManual
	}
	if stage == "asset_prompt" && assetKind != "" && !containsString([]string{"character", "scene", "prop"}, assetKind) {
		return nil, ErrInvalidManual
	}
	if phase == "direct_photography" {
		phase = WailsPhotographyPhase
	}
	if stage == "asset_prompt" {
		out, err := s.WailsSceneOptions(ctx, stage, phase, assetKind)
		if err != nil {
			return nil, err
		}
		var storyOptions []WailsOption
		var worldKeys []string
		for _, option := range wailsOptions() {
			if option.Kind == "story" {
				storyOptions = append(storyOptions, option)
				worldKeys = append(worldKeys, strings.TrimSuffix(option.key, "/narrative")+"/world.json")
			}
		}
		found, err := s.availableManualKeys(ctx, worldKeys)
		if err != nil {
			return nil, err
		}
		for i, option := range storyOptions {
			if found[worldKeys[i]] {
				out = append(out, option)
			}
		}
		return out, nil
	}
	if stage == "video_prompt" || phase == WailsPhotographyPhase {
		return s.WailsSceneOptions(ctx, stage, phase, assetKind)
	}
	if stage == "storyboard" || stage == "derivatives" || mode == "script" {
		return []WailsOption{}, nil
	}
	if stage == "entities" {
		remote, _ := wailsRemoteStage(stage)
		builtin, err := s.builtinWailsOptions(ctx)
		if err != nil {
			return nil, err
		}
		custom, err := s.customWailsOptions(ctx)
		if err != nil {
			return nil, err
		}
		candidates := append(builtin, custom...)
		var keys []string
		for _, option := range candidates {
			if !option.custom && option.supportsStage(remote) {
				keys = append(keys, option.key)
			}
		}
		found, err := s.availableManualKeys(ctx, keys)
		if err != nil {
			return nil, err
		}
		out := []WailsOption{}
		for _, option := range candidates {
			if option.supportsStage(remote) && (option.custom || found[option.key]) {
				out = append(out, option)
			}
		}
		return out, nil
	}
	options, err := s.WailsSceneOptions(ctx, stage, phase, assetKind)
	if err != nil {
		return nil, err
	}
	out := []WailsOption{}
	for _, option := range options {
		if wailsRemoteKind(stage, mode, option.Kind) {
			out = append(out, option)
		}
	}
	return out, nil
}

func (s ManualStore) assembleWailsRemote(ctx context.Context, req StageRequest) (string, error) {
	if !ValidSkillInvocation(req.Profile, req.Stage, req.Phase, req.SourceMode, req.Episode) || req.StoryStyle != "" || req.CinemaStyle != "" {
		return "", ErrInvalidManual
	}
	if req.Stage != "asset_prompt" && req.AssetKind != "" {
		return "", ErrInvalidManual
	}
	if len(req.OptionIDs) > 4 {
		return "", ErrInvalidManual
	}
	if req.Stage == "storyboard" && req.Phase == "draft" && len(req.OptionIDs) != 0 {
		return "", ErrInvalidManual
	}
	if req.Stage == "asset_prompt" || req.Stage == "video_prompt" {
		req.Profile = ""
		var worldPath string
		if req.Stage == "asset_prompt" {
			var optionIDs []string
			for _, id := range req.OptionIDs {
				opt, ok := wailsOption(id)
				if ok && opt.Kind == "story" {
					if worldPath != "" {
						return "", ErrInvalidManual
					}
					worldPath = strings.TrimSuffix(opt.key, "/narrative") + "/world.json"
					continue
				}
				optionIDs = append(optionIDs, id)
			}
			req.OptionIDs = optionIDs
		}
		required, optional, err := s.wailsSelection(ctx, req)
		if err != nil {
			return "", err
		}
		if req.Stage == "asset_prompt" {
			if !containsString([]string{"character", "scene", "prop"}, req.AssetKind) {
				// Desktop variants are based on a locked parent design, not a
				// standalone derivative handbook or another compilation pass.
				return "", ErrInvalidManual
			}
			keys := append(append([]string(nil), required...), optional...)
			var art, camera []string
			for _, k := range keys {
				if strings.HasPrefix(k, "library/cinema/") {
					camera = append(camera, k)
				} else {
					art = append(art, k)
				}
			}
			// Wails reads this section when present, never the old full adapter.
			required = required[1:]
			if worldPath != "" {
				art, required = append(art, worldPath), append(required, worldPath)
			}
			return s.assembleStagePhase(ctx, req.Stage, remoteAssetsPhase, req.BaseSystem, req.HardRules, append(art, camera...), required, req.Trace, false)
		}
		if len(req.OptionIDs) == 0 {
			required = []string{"vprompt/generic", "vprompt/performance"}
		}
		keys := append([]string{"library/combat/action-staging"}, required...)
		return s.assembleStagePhase(ctx, req.Stage, remoteVideoPhase, req.BaseSystem, req.HardRules, keys, required, req.Trace, false)
	}
	if req.Phase == WailsPhotographyPhase {
		return s.assembleWailsPhotography(ctx, req)
	}
	if req.Phase == "direct_photography" {
		return s.assembleWailsDirectPhoto(ctx, req)
	}
	mode := req.SourceMode
	if mode == "" {
		mode = "novel"
	}
	var keys, required []string
	var labelOptions []WailsOption
	var storyPath string
	picks := map[string]WailsOption{}
	stage, _ := wailsRemoteStage(req.Stage)
	for _, id := range req.OptionIDs {
		opt, err := s.resolveWailsOption(ctx, id)
		if err != nil {
			return "", err
		}
		if !opt.supportsStage(stage) || picks[opt.Kind].ID != "" || !wailsRemoteKind(req.Stage, mode, opt.Kind) {
			return "", ErrInvalidManual
		}
		picks[opt.Kind] = opt
		if opt.Kind == "art" && req.Trace != nil && req.Trace.selectedArt != nil {
			req.Trace.selectedArt[CanonicalManualKey(opt.key)] = id
		}
	}
	if pick := picks["story"]; pick.ID != "" && !pick.custom {
		storyPath = strings.TrimSuffix(pick.key, "/narrative")
	}
	creative := (req.Stage == "outline" || req.Stage == "script") && mode != "script"
	const prose = "core/15_prose_policy"
	const source = "core/12_source_modes"
	const rhythm = "library/directing/rhythm-curve.md"
	const satisfaction = "library/directing/satisfaction-matrix.md"
	const villain = "library/directing/villain-design.md"
	const idea = "core/13_idea_development.md"
	const opening = "library/directing/opening-rules.md"
	switch req.Stage {
	case "outline", "script":
		keys = append(keys, projectContract)
		if mode == "script" {
			if req.Stage == "outline" {
				keys = append(keys, "core/17_script_split")
			} else {
				keys = append(keys, "core/16_script_ingest")
			}
			break
		}
		keys = append(keys, prose, source)
		if req.Stage == "outline" {
			keys = append(keys, "core/10_outline_architect", villain, rhythm, satisfaction)
		} else {
			keys = append(keys, "core/30_screenwriter", rhythm, satisfaction)
		}
		if storyPath != "" {
			keys = append(keys, storyPath+"/narrative")
			required = append(required, storyPath+"/narrative")
		} else if pick := picks["story"]; pick.custom {
			keys, required = append(keys, pick.key), append(required, pick.key)
		}
		if mode == "idea" {
			keys = append(keys, idea)
		}
		if req.Stage == "script" && req.Episode == 1 {
			keys = append(keys, opening)
		}
		if storyPath != "" && mode != "idea" {
			keys = append(keys, storyPath+"/world.json")
		}
		if req.Stage == "script" && mode != "news" {
			keys = append(keys, "core/actor_performance.md")
		}
		for _, kind := range []string{"art", "cinema", "era"} {
			if pick := picks[kind]; pick.ID != "" {
				labelOptions = append(labelOptions, pick)
			}
		}
	case "entities":
		keys = append(keys, "core/entity_character_design")
		for _, kind := range []string{"story", "art", "era"} {
			if pick := picks[kind]; pick.ID != "" {
				keys, required = append(keys, pick.key), append(required, pick.key)
			}
		}
	case "derivatives":
		keys = append(keys, projectContract, "core/25_derivative_assets")
		required = append(required, "core/25_derivative_assets")
	case "storyboard":
		// Wails direct drafting has no built-in handbook. Keep the caller's
		// production prompt rather than guessing from words in the screenplay.
		return req.BaseSystem + req.HardRules, nil
	}
	if req.Stage == "outline" || req.Stage == "script" || req.Stage == "entities" || req.Stage == "derivatives" {
		if len(keys) == 0 {
			return "", ErrInvalidManual
		}
		required = append(required, keys[0])
	}
	for _, opt := range labelOptions {
		keys, required = append(keys, opt.key), append(required, opt.key)
	}
	if mode != "script" || (req.Stage != "outline" && req.Stage != "script") {
		keys = append(keys, "stage/"+req.Stage)
	}
	manuals, _, err := s.getStage(ctx, keys, req.Stage)
	if err != nil {
		return "", err
	}
	for _, key := range required {
		if strings.TrimSpace(manuals[key].Body) == "" {
			return "", ErrWailsOptionUnavailable
		}
	}
	var b strings.Builder
	b.WriteString(req.BaseSystem)
	for _, key := range keys {
		m := manuals[key]
		if m.Body == "" {
			continue
		}
		if m.Source != "override" {
			switch {
			case creative:
				m = wailsWritingProjection(m, req.Stage, mode)
			case key == projectContract:
				m.Body = selectWailsSections(m.Body, true, func(h string) bool { return h != "文本交付边界" })
				m.Part = "non_writing_contract"
			}
		}
		if req.Stage == "entities" {
			if key == picks["art"].key {
				if medium := wailsMedium(m.Body); medium != "" {
					m.Body, m.Part = medium, "asset_medium"
				}
			} else if key == picks["story"].key {
				m.Body, m.Part = wailsOpeningLines(m.Body), "genre_intro"
			}
		}
		for _, opt := range labelOptions {
			if opt.key == key {
				m.Body, m.Part = opt.Label, "configuration_label"
			}
		}
		if strings.TrimSpace(m.Body) == "" {
			continue
		}
		if m.Part == "world_baseline" {
			fmt.Fprintf(&b, "\n\n【题材世界观基线】\n%s\n基线只补足未指定部分；与用户明确设定、来源事实或已确认世界规则冲突时，以明确设定和来源权限为准。", strings.TrimSpace(m.Body))
		} else {
			fmt.Fprintf(&b, "\n\n【Wails 参考：%s】\n%s", key, strings.TrimSpace(m.Body))
		}
		req.Trace.add(m)
	}
	if b.Len()+len(req.HardRules) > maxAssembledBytes {
		return "", ErrInvalidManual
	}
	b.WriteString(req.HardRules)
	return strings.TrimSpace(b.String()), nil
}

func projectWailsAssetWorld(m Manual) Manual {
	var world struct {
		Label         string            `json:"label"`
		Axioms        []string          `json:"axioms"`
		Anchors       []string          `json:"anchors"`
		Forbidden     map[string]string `json:"forbidden"`
		ConflictNotes []string          `json:"conflict_notes"`
	}
	if json.Unmarshal([]byte(m.Body), &world) != nil {
		m.Body = ""
		return m
	}
	raw, _ := json.Marshal(world)
	m.Body, m.Part = string(raw), "asset_world_constraints"
	return m
}

func wailsRemoteKind(stage, mode, kind string) bool {
	switch stage {
	case "outline":
		return mode != "script" && kind == "story"
	case "script":
		return mode != "script" && containsString([]string{"story", "art", "cinema", "era"}, kind)
	case "entities":
		return containsString([]string{"story", "art", "era"}, kind)
	default:
		return false
	}
}

func (s ManualStore) assembleWailsDirectPhoto(ctx context.Context, req StageRequest) (string, error) {
	req.Profile, req.Phase = "", WailsPhotographyPhase
	// A direct pass still receives the camera foundations. It is explicitly
	// allowed to choose cuts within the caller's already planned groups.
	req.HardRules += "\n摄影可在既定发送组的内部确定切点；保留连续演出、原台词和分组边界。"
	return s.assembleWailsPhotography(ctx, req)
}

const (
	remoteAssetsPhase = "remote_asset_reference"
	remotePhotoPhase  = "remote_photo_reference"
	remoteVideoPhase  = "remote_video_reference"
)

func (s ManualStore) assembleWailsPhotography(ctx context.Context, req StageRequest) (string, error) {
	required, _, err := s.wailsSelection(ctx, req)
	if err != nil {
		return "", err
	}
	keys := append(append([]string(nil), photographyFoundationKeys...), required...)
	return s.assembleStagePhase(ctx, "storyboard", remotePhotoPhase, req.BaseSystem, req.HardRules, keys, keys, req.Trace, false)
}

func selectWailsSections(text string, intro bool, keep func(string) bool) string {
	var b strings.Builder
	selected, inSection := intro, false
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if h, ok := strings.CutPrefix(line, "## "); ok {
			inSection, selected = true, keep(strings.TrimSpace(h))
		}
		if selected || !inSection && strings.HasPrefix(line, "# ") {
			b.WriteString(line + "\n")
		}
	}
	if !inSection {
		return text
	}
	return strings.TrimSpace(b.String())
}

func wailsWritingProjection(m Manual, stage, mode string) Manual {
	key := m.Path
	if mode == "idea" && (key == "core/10_outline_architect" || stage == "outline" && key == "core/15_prose_policy" || strings.HasSuffix(key, "/narrative")) {
		m.Body = ""
		return m
	}
	section := func(h string) Manual {
		m.Part = h
		_, body, ok := strings.Cut("\n"+strings.ReplaceAll(m.Body, "\r\n", "\n"), "\n## "+h+"\n")
		if ok {
			m.Body, _, _ = strings.Cut(body, "\n## ")
		} else {
			m.Body = ""
		}
		return m
	}
	filter := func(part string, intro bool, keep func(string) bool) Manual {
		m.Body, m.Part = selectWailsSections(m.Body, intro, keep), part
		return m
	}
	switch key {
	case projectContract:
		return section("文本交付边界")
	case "core/15_prose_policy":
		return section("大纲与剧本的语体")
	case "core/12_source_modes":
		wanted := wailsSourceHeadings[mode]
		if !strings.Contains(m.Body, "## "+wanted) {
			return m
		}
		return filter(mode, false, func(h string) bool {
			for _, other := range wailsSourceHeadings {
				if h == other {
					return h == wanted
				}
			}
			return h != "通用"
		})
	case "core/13_idea_development.md":
		return filter(stage, false, func(h string) bool {
			switch h {
			case "创作范围与演出强度":
				return false
			case "大纲先兑现故事承诺":
				return stage == "outline"
			case "剧本将事件展开为连续演出", "快慢的动机由剧情产生":
				return stage == "script"
			}
			return true
		})
	case "library/directing/villain-design.md":
		return filter(stage, false, func(h string) bool {
			return containsString([]string{"核心理念：反派越强，主角越燃", "四层反派体系", "反派层级关系", "反派塑造技巧"}, h)
		})
	case "library/directing/rhythm-curve.md":
		return filter(stage, false, func(h string) bool {
			return h == "核心理念：张弛有度，让观众上瘾" || stage == "outline" && containsString([]string{"全剧节奏波形", "节奏调控工具", "不同题材的节奏差异"}, h) || stage == "script" && containsString([]string{"单集微结构（1-3分钟）", "节奏自检方法"}, h)
		})
	case "library/directing/satisfaction-matrix.md":
		return filter(stage, false, func(h string) bool {
			return h == "爽点分布策略" || stage == "outline" && h == "核心理念：爽点是微短剧的燃料" || stage == "script" && h == "爽点质量自检"
		})
	}
	if strings.HasSuffix(key, "/narrative") {
		return filter("text_narrative", true, func(h string) bool { return h != "十、本类型分镜节奏范式" })
	}
	if strings.HasSuffix(key, "/world.json") {
		var world struct {
			Promise  string   `json:"emotion_promise"`
			Axioms   []string `json:"axioms"`
			Conflict []string `json:"conflict_notes"`
		}
		if json.Unmarshal([]byte(m.Body), &world) == nil {
			data, _ := json.Marshal(world)
			m.Body, m.Part = string(data), "world_baseline"
		} else {
			m.Body = ""
		}
	}
	return m
}

func wailsOpeningLines(body string) string {
	var chosen []string
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, ">") {
			chosen = append(chosen, line)
			if len(chosen) == 8 {
				break
			}
		}
	}
	return strings.Join(chosen, "\n")
}

func wailsMedium(body string) string {
	lines := strings.Split(strings.TrimSpace(body), "\n")
	if len(lines) < 3 || strings.TrimSpace(lines[0]) != "---" {
		return ""
	}
	var medium string
	for _, line := range lines[1:] {
		if strings.TrimSpace(line) == "---" {
			return medium
		}
		if value, ok := strings.CutPrefix(strings.TrimSpace(line), "asset_medium:"); ok {
			switch strings.TrimSpace(value) {
			case "live-action":
				medium = "真人实拍"
			case "cg", "hybrid-cg":
				medium = "3D动画"
			case "cel", "drawn", "gouache", "ink", "papercut", "anime-painting", "pixel":
				medium = "2D动画"
			case "clay", "puppet", "felt":
				medium = "手作定格"
			}
		}
	}
	return ""
}
