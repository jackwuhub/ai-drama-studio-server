package skills

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const MaxManualBytes = 256 * 1024
const maxManualBytes = MaxManualBytes
const maxAssembledBytes = 4 * 1024 * 1024

const projectContract = "core/00_project_contract"

var (
	ErrInvalidManual    = errors.New("invalid skill manual")
	ErrRevisionConflict = errors.New("skill manual revision conflict")
	manualSegment       = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
	manualSourcePath    = regexp.MustCompile(`^[\p{L}\p{M}\p{N}._@/-]+$`)
	customManualPath    = regexp.MustCompile(`^custom/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\.md$`)
	manualStages        = map[string]bool{
		"outline": true, "entities": true, "derivatives": true,
		"script": true, "storyboard": true, "video_prompt": true, "asset_prompt": true,
	}
	manualCore = map[string]bool{
		"00_project_contract": true, "05_agent_orchestrator": true,
		"10_outline_architect": true, "12_source_modes": true,
		"14_config_advisor": true, "15_prose_policy": true,
		"16_script_ingest": true, "17_script_split": true,
		"20_continuity_bible": true, "25_derivative_assets": true,
		"30_screenwriter": true, "35_staging_planner": true,
		"40_storyboard_director": true, "47_camera_essentials": true,
		"50_asset_prompt_adapter": true, "60_video_prompt_adapter": true,
		"entity_character_design": true,
		"70_audio_director":       true, "80_quality_reviewer": true,
		"90_recovery_policy": true,
	}
)

// Manual is a resolved manual. Revision belongs to the chosen source, not the other source.
type Manual struct {
	Path            string
	Body            string
	Source          string
	Revision        int64
	Part            string
	primaryMedia    string
	surfaceLanguage string
}

type manualDB interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Query(context.Context, string, ...any) (pgx.Rows, error)
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

type ManualStore struct{ DB manualDB }

// NewManualStore binds the manual API to a PostgreSQL pool.
func NewManualStore(db *pgxpool.Pool) ManualStore { return ManualStore{DB: db} }

// ManualListing contains metadata only; keep this internal API out of ordinary user responses.
type ManualListing struct {
	Path              string
	BuiltinRevision   int64
	OverrideRevision  int64
	EffectiveSource   string
	EffectiveRevision int64
}

// ValidManualPath restricts keys to the known skill library layout; paths are never used for filesystem access.
func ValidManualPath(key string) bool {
	return validRuntimeManualPath(key) || ValidManualSourcePath(key) || customManualPath.MatchString(key)
}

// ValidManualSourcePath accepts editable text files within the Wails skill directories.
func ValidManualSourcePath(name string) bool {
	if len(name) > 160 || !fs.ValidPath(name) || strings.Contains(name, "..") {
		return false
	}
	base, rest, ok := strings.Cut(name, "/")
	if !ok || (base != "core" && base != "library" && base != "vprompt" && base != "h3" && base != "modelscope") {
		return false
	}
	if !manualSourcePath.MatchString(rest) || strings.HasSuffix(rest, ".md.md") || strings.TrimSuffix(path.Base(rest), path.Ext(rest)) == "" {
		return false
	}
	switch path.Ext(rest) {
	case ".md", ".json", ".txt", ".yaml", ".yml":
		return true
	default:
		return false
	}
}

func validRuntimeManualPath(key string) bool {
	if strings.HasPrefix(key, "stage/") {
		return len(key) <= 160 && manualStages[strings.TrimPrefix(key, "stage/")]
	}
	if key == "library/combat" {
		return true
	}
	if len(key) > 160 || strings.Contains(key, "\\") || strings.Count(key, ".") > 1 || (strings.Contains(key, ".") && !strings.HasSuffix(key, ".md")) {
		return false
	}
	parts := strings.Split(strings.TrimSuffix(key, ".md"), "/")
	for _, part := range parts {
		if !manualSegment.MatchString(part) && part != "_nature" && part != "_base" && part != "_taxonomy" && part != "_vocabulary" {
			return false
		}
	}
	switch {
	case len(parts) == 2 && parts[0] == "core":
		return manualCore[parts[1]]
	case len(parts) == 2 && parts[0] == "vprompt":
		return map[string]bool{"performance": true, "generic": true, "wan": true, "seedance": true, "jimeng": true, "h3": true, "kling": true, "hailuo": true, "cogvideox": true, "grok": true}[parts[1]]
	case len(parts) == 3 && parts[0] == "library" && parts[1] == "combat":
		return key == strings.Join(parts, "/") || key == strings.Join(parts, "/")+".md"
	case len(parts) == 3 && parts[0] == "library" && parts[1] == "story":
		return parts[2] == "_taxonomy" || parts[2] == "_vocabulary"
	case len(parts) == 4 && parts[0] == "library" && parts[1] == "story":
		return parts[3] == "narrative"
	case len(parts) == 3 && parts[0] == "library" && parts[1] == "cinema":
		return parts[2] == "_nature" || parts[2] == "_base" || parts[2] == "_taxonomy" || parts[2] == "_vocabulary"
	case len(parts) == 4 && parts[0] == "library" && parts[1] == "cinema":
		return parts[3] == "camera"
	case len(parts) == 4 && parts[0] == "library" && parts[1] == "art":
		return parts[3] == "style"
	case len(parts) == 5 && parts[0] == "library" && parts[1] == "art" && parts[3] == "art_prompt":
		return strings.HasPrefix(parts[4], "art_")
	}
	return false
}

// CanonicalManualKey retains extensionless keys for existing runtime Markdown aliases.
func CanonicalManualKey(key string) string {
	if validRuntimeManualPath(key) {
		return strings.TrimSuffix(key, ".md")
	}
	return key
}

func validateManual(key, body string) error {
	if !ValidManualPath(key) || len(body) > MaxManualBytes || !utf8.ValidString(body) || strings.ContainsRune(body, 0) || strings.TrimSpace(body) == "" {
		return ErrInvalidManual
	}
	return nil
}

// PutBuiltin imports a trusted built-in manual. Unchanged text does not increment the revision.
func (s ManualStore) PutBuiltin(ctx context.Context, key, body string) (int64, error) {
	if customManualPath.MatchString(key) || validateManual(key, body) != nil {
		return 0, ErrInvalidManual
	}
	key = CanonicalManualKey(key)
	var revision int64
	err := s.DB.QueryRow(ctx, `INSERT INTO skill_manuals (path, source, body) VALUES ($1, $2, $3)
		ON CONFLICT (path, source) DO UPDATE SET body = EXCLUDED.body,
		revision = skill_manuals.revision + 1, updated_at = now()
		WHERE skill_manuals.body IS DISTINCT FROM EXCLUDED.body
		RETURNING revision`, key, "builtin", body).Scan(&revision)
	if errors.Is(err, pgx.ErrNoRows) {
		err = s.DB.QueryRow(ctx, `SELECT revision FROM skill_manuals WHERE path = $1 AND source = 'builtin'`, key).Scan(&revision)
	}
	return revision, err
}

// PutOverride records a successful save in the same statement as the override change.
// A zero expected revision creates an override only if absent.
func (s ManualStore) PutOverride(ctx context.Context, key, body string, expectedRevision int64, operatorID string) (int64, error) {
	if expectedRevision < 0 || operatorID == "" || customManualPath.MatchString(key) {
		return 0, ErrInvalidManual
	}
	if err := validateManual(key, body); err != nil {
		return 0, err
	}
	key = CanonicalManualKey(key)
	var revision int64
	err := s.DB.QueryRow(ctx, `WITH changed AS (
		INSERT INTO skill_manuals (path, source, body)
		SELECT $1, 'override', $2 WHERE $3::bigint = 0
		ON CONFLICT DO NOTHING RETURNING path, revision
	), updated AS (
		UPDATE skill_manuals SET body = $2, revision = revision + 1, updated_at = now()
		WHERE path = $1 AND source = 'override' AND revision = $3 RETURNING path, revision
	), saved AS (
		SELECT path, revision FROM changed UNION ALL SELECT path, revision FROM updated
	)
	INSERT INTO public.audit_events (id, actor_type, actor_id, action, resource_type, outcome, metadata)
	SELECT gen_random_uuid(), 'operator', $4, 'skill_manual.override_saved', 'skill_manual', 'succeeded',
		jsonb_build_object('path', path, 'revision', revision, 'expected_revision', $3)
	FROM saved RETURNING (metadata->>'revision')::bigint`, key, body, expectedRevision, operatorID).Scan(&revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrRevisionConflict
	}
	return revision, err
}

// DeleteOverride removes only a custom row and records the deletion in the same statement.
func (s ManualStore) DeleteOverride(ctx context.Context, key string, expectedRevision int64, operatorID string) error {
	if !ValidManualPath(key) || expectedRevision <= 0 || operatorID == "" {
		return ErrInvalidManual
	}
	key = CanonicalManualKey(key)
	tag, err := s.DB.Exec(ctx, `WITH metadata AS MATERIALIZED (
		SELECT path FROM skill_manual_documents WHERE path = $1 FOR UPDATE
	), deleted AS (
		DELETE FROM skill_manuals m USING metadata d WHERE m.path = d.path AND m.source = 'override' AND m.revision = $2
		RETURNING m.path, m.revision
	), document AS (
		DELETE FROM skill_manual_documents d USING deleted v WHERE d.path = v.path AND d.path LIKE 'custom/%'
	)
	INSERT INTO public.audit_events (id, actor_type, actor_id, action, resource_type, outcome, metadata)
	SELECT gen_random_uuid(), 'operator', $3, 'skill_manual.override_deleted', 'skill_manual', 'succeeded',
		jsonb_build_object('path', path, 'revision', revision)
	FROM deleted`, key, expectedRevision, operatorID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrRevisionConflict
	}
	return nil
}

func validateKeys(keys []string) error {
	seen := make(map[string]bool, len(keys))
	for _, key := range keys {
		canonical := CanonicalManualKey(key)
		if !ValidManualPath(key) || seen[canonical] {
			return ErrInvalidManual
		}
		seen[canonical] = true
	}
	return nil
}

// List returns revision and effective-source metadata without manual bodies.
// It is intended for trusted administrative callers only.
func (s ManualStore) List(ctx context.Context) ([]ManualListing, error) {
	rows, err := s.DB.Query(ctx, `SELECT path,
		COALESCE(MAX(revision) FILTER (WHERE source = 'builtin'), 0),
		COALESCE(MAX(revision) FILTER (WHERE source = 'override'), 0)
		FROM skill_manuals GROUP BY path ORDER BY path`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ManualListing
	for rows.Next() {
		var m ManualListing
		if err := rows.Scan(&m.Path, &m.BuiltinRevision, &m.OverrideRevision); err != nil {
			return nil, err
		}
		m.EffectiveSource, m.EffectiveRevision = "builtin", m.BuiltinRevision
		if m.OverrideRevision != 0 {
			m.EffectiveSource, m.EffectiveRevision = "override", m.OverrideRevision
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// Get resolves a batch in one query. Missing keys are omitted, and a nonblank override wins.
func (s ManualStore) Get(ctx context.Context, keys ...string) (map[string]Manual, error) {
	if err := validateKeys(keys); err != nil {
		return nil, err
	}
	queryKeys := make([]string, len(keys))
	for i, key := range keys {
		queryKeys[i] = CanonicalManualKey(key)
	}
	result := make(map[string]Manual, len(keys))
	if len(keys) == 0 {
		return result, nil
	}
	rows, err := s.DB.Query(ctx, `SELECT DISTINCT ON (path) path, body, source, revision
		FROM skill_manuals WHERE path = ANY($1) AND btrim(body) <> ''
		ORDER BY path, CASE source WHEN 'override' THEN 0 ELSE 1 END`, queryKeys)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var m Manual
		if err := rows.Scan(&m.Path, &m.Body, &m.Source, &m.Revision); err != nil {
			return nil, err
		}
		result[m.Path] = m
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i, key := range keys {
		if key != queryKeys[i] {
			if m, ok := result[queryKeys[i]]; ok {
				result[key] = m
			}
		}
	}
	return result, nil
}

// StageRequest is a trusted text-generation request; StoryText is not inserted into the system prompt.
type StageRequest struct {
	Stage       string
	Phase       string
	Profile     string
	Episode     int
	SourceMode  string
	StoryStyle  string
	CinemaStyle string
	StoryText   string
	BaseSystem  string
	HardRules   string
	OptionIDs   []string
	AssetKind   string
	Trace       *SkillTrace
}

// AssembleTextSystem selects the Wails text-stage manual stacks supported here.
func (s ManualStore) AssembleTextSystem(ctx context.Context, req StageRequest) (string, error) {
	// Track only explicitly selected art manuals that actually enter the prompt.
	if req.Trace == nil {
		req.Trace = &SkillTrace{}
	}
	req.Trace.selectedArt = make(map[string]string)
	req.Trace.primaryMedia = nil
	req.Trace.surfaceLanguage = nil
	for _, id := range req.OptionIDs {
		if req.Stage != "entities" && req.Stage != "asset_prompt" {
			break
		}
		opt, ok := wailsOption(id)
		if !ok {
			continue
		}
		if opt.Kind == "art" {
			req.Trace.selectedArt[CanonicalManualKey(opt.key)] = id
		}
	}
	prompt, err := s.assembleTextSystem(ctx, req)
	if err != nil {
		return "", err
	}
	if (req.Stage == "entities" || req.Stage == "asset_prompt") && len(req.Trace.primaryMedia) != 0 {
		for _, id := range req.OptionIDs {
			if media := req.Trace.primaryMedia[id]; media != "" {
				prompt += "\n\n本次所选画风的权威一级媒介身份原文（" + id + "）：\n" + media +
					"\n保持完整媒介身份。若输出契约要求 media_render，须逐字照录此原文。"
			}
		}
	}
	if len(prompt) > maxAssembledBytes {
		return "", ErrInvalidManual
	}
	return prompt, nil
}

func (s ManualStore) assembleTextSystem(ctx context.Context, req StageRequest) (string, error) {
	if len(req.StoryText) > maxAssembledBytes || len(req.BaseSystem) > maxManualBytes || len(req.HardRules) > maxManualBytes {
		return "", ErrInvalidManual
	}
	if req.Profile != "" {
		if req.Profile != WailsRemoteProfile {
			return "", ErrInvalidManual
		}
		return s.assembleWailsRemote(ctx, req)
	}
	if req.Episode != 0 {
		return "", ErrInvalidManual
	}
	if !ValidWailsSkillPhase(req.Stage, req.Phase) {
		return "", ErrInvalidManual
	}
	mode := strings.TrimSpace(req.SourceMode)
	story := strings.TrimSpace(req.StoryStyle)
	cinema := strings.TrimSpace(req.CinemaStyle)
	if (mode != "" && !manualSegment.MatchString(mode)) ||
		(story != "" && !manualSegment.MatchString(story)) ||
		(cinema != "" && !manualSegment.MatchString(cinema)) {
		return "", ErrInvalidManual
	}
	required, optional, err := s.wailsSelection(ctx, req)
	if err != nil {
		return "", err
	}
	var keys []string
	var combatHint bool
	switch req.Stage {
	case "outline":
		keys = []string{"core/15_prose_policy", "core/12_source_modes", "core/10_outline_architect"}
	case "entities":
		keys = []string{"core/entity_character_design"}
	case "derivatives":
		keys = []string{"core/25_derivative_assets"}
	case "video_prompt":
		if req.Phase == WailsLockedVideoPhase {
			if len(req.OptionIDs) == 0 {
				required = append(required, "vprompt/generic", "vprompt/performance")
			}
			keys = []string{"library/combat/action-staging"}
			req.HardRules += "\n\n仅精修定稿镜内可编辑文字，保留既有摄影、切点、对白、时序和事实，不新增场面内容。"
		}
	case "asset_prompt":
		req.HardRules += "\n\n本次只编写此资产类型的图像提示词：" + req.AssetKind + "。"
	case "script":
		keys = []string{"core/15_prose_policy", "core/12_source_modes"}
		if len(req.OptionIDs) > 0 {
			req.HardRules += "\n\n本阶段只输出剧本。所选题材、时代、画风和摄影用于约束世界观、场景氛围与可拍性；不要改写为镜头清单、出图或视频提示词。素材为已有剧本时，优先保留原场次、剧情和对白，不为风格重新创作。"
		}
		if mode == "script" {
			keys = append(keys, "core/16_script_ingest")
		} else {
			keys = append(keys, "core/30_screenwriter")
		}
	case "storyboard":
		if req.Phase == WailsPhotographyPhase {
			keys = append([]string(nil), photographyFoundationKeys...)
			required = append(keys, required...)
			req.HardRules += "\n\n本阶段只为已经定稿的子镜交付摄影。保留切点、时长、表演、对白与既有声画事实；不新增天气、光源或动作，不混用摄影包。仅设计机位、构图、运镜、光色和成像。"
			break
		}
		keys = []string{"core/40_storyboard_director", "core/47_camera_essentials", "vprompt/performance", "library/cinema/_nature"}
		// Existing clients may still pass slugs instead of option_ids. Apply
		// the same editor-defined phase limits to recognized built-in slugs.
		stage, _ := wailsStage(req.Stage)
		for _, id := range []string{"story." + story, "cinema." + cinema} {
			if opt, ok := wailsOption(id); ok {
				opt, err := s.builtinStageSelection(ctx, opt)
				if err != nil {
					return "", err
				}
				if !opt.supportsStage(stage) {
					return "", ErrInvalidManual
				}
			}
		}
		if story != "" {
			keys = append(keys, "library/story/"+story+"/narrative")
		}
		if cinema != "" {
			keys = append(keys, "library/cinema/"+cinema+"/camera.md")
		}
		combat := combatManualKeys(req.StoryText)
		combatHint = len(combat) > 0
		keys = append(keys, combat...)
	default:
		return "", ErrInvalidManual
	}
	for _, key := range append(append([]string(nil), required...), optional...) {
		if !containsString(keys, key) {
			keys = append(keys, key)
		}
	}
	if req.Stage == "asset_prompt" {
		// The package and its kind-specific reference establish the medium before
		// scene photography supplies lighting and rendering cues.
		var beforeCamera, camera []string
		for _, key := range keys {
			if strings.HasPrefix(key, "library/cinema/") {
				camera = append(camera, key)
			} else {
				beforeCamera = append(beforeCamera, key)
			}
		}
		keys = append(beforeCamera, camera...)
		req.HardRules += "\n媒介由画风决定，场景光色由摄影决定；摄影只在所选媒介内表现，不改变主体固有色。角色和道具设定图不沿用场景摄影光位。"
	}
	return s.assembleStagePhase(ctx, req.Stage, req.Phase, req.BaseSystem, req.HardRules, keys, required, req.Trace, combatHint)
}

var combatActionWords = []string{"刀", "剑", "枪", "矛", "戟", "棍", "棒", "锤", "斧", "鞭", "锏", "弓", "弩", "拳", "掌", "踢", "打斗", "厮杀", "出手", "招式", "招数", "格挡", "闪避", "劈", "砍", "刺", "斩", "挥刀", "掷出", "跃起", "翻滚", "轻功", "内力", "真气", "武功", "武学", "擒拿", "交锋", "过招", "拆招"}

const actionEffectManual = "core/effect_continuity.md"

var actionDirectionKeys = []string{"library/combat/screen-rehearsal", actionEffectManual}

func combatManualKeys(text string) []string {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	hits := 0
	for _, word := range combatActionWords {
		if strings.Contains(text, word) {
			hits++
		}
	}
	if hits < 2 {
		return nil
	}
	keys := append([]string(nil), actionDirectionKeys...)
	contains := func(words ...string) bool {
		for _, word := range words {
			if strings.Contains(text, word) {
				return true
			}
		}
		return false
	}
	if contains("剑", "刀", "枪", "矛", "戟", "棍", "棒", "锤", "斧", "鞭", "锏", "弓", "弩", "镰", "太刀", "槊", "兵器") {
		keys = append(keys, "library/combat/weapon-techniques")
	}
	if contains("拳", "掌", "腿", "踢", "肘", "膝", "摔", "擒拿", "爪", "劈", "砍", "刺", "斩") {
		keys = append(keys, "library/combat/unarmed-styles")
	}
	pick := func(file string, words ...string) {
		if contains(words...) {
			keys = append(keys, "library/combat/"+file)
		}
	}
	pick("sword-xian", "御剑", "飞剑", "剑气", "剑芒", "剑仙")
	pick("ultimate-swordfly", "御剑", "飞剑", "剑阵")
	pick("ultimate-fire", "火焰", "烈焰", "焚", "炎劲", "火系")
	pick("ultimate-ice", "冰", "霜", "寒气", "冻结")
	pick("ultimate-thunder", "雷霆", "霹雳", "掌心雷", "雷电")
	pick("ultimate-wind", "罡风", "龙卷", "飓风", "风刃", "风系")
	pick("ultimate-water", "水刃", "浪", "潮", "洪水", "水系")
	pick("ultimate-earth", "岩", "大地", "裂谷", "山岳", "土系", "石牢")
	pick("ultimate-dark", "魔链", "黑雾", "影兽", "深渊", "魔气", "暗影", "魔神")
	pick("ultimate-light", "圣光", "神光", "圣印", "审判", "圣辉", "光系")
	pick("scythe", "镰", "死神", "守墓", "收割")
	pick("army-battle", "军阵", "剑阵", "围攻", "围杀", "清兵", "尸潮", "兽群", "魔物", "巨兽", "冲阵")
	pick("iai-tachi", "拔刀", "居合", "收刀", "刀鞘")
	pick("heavy-pole", "棍", "棒", "槊", "锤", "斧", "重刀")
	pick("spear-total", "枪", "矛", "戟")
	pick("military-cqc", "擒拿", "捕快", "捕头", "锁链", "铁尺", "弩")
	pick("sword-styles", "刀", "剑")
	pick("qinggong", "轻功", "纵身", "飞檐", "踏瓦", "翻越")
	if n := len(actionDirectionKeys); len(keys)-n > 5 {
		keys = append(keys[:n], keys[len(keys)-5:]...)
	}
	return keys
}

// AssembleStage places the contract first, then manuals in caller order, then the optional stage text.
func (s ManualStore) AssembleStage(ctx context.Context, stage string, keys ...string) (string, error) {
	return s.assembleStage(ctx, stage, "", "", keys)
}

func (s ManualStore) assembleStage(ctx context.Context, stage, base, hardRules string, keys []string, required ...string) (string, error) {
	return s.assembleStageWithTrace(ctx, stage, base, hardRules, keys, required, nil, false)
}

func (s ManualStore) assembleStageWithTrace(ctx context.Context, stage, base, hardRules string, keys, required []string, trace *SkillTrace, combatHint bool) (string, error) {
	return s.assembleStagePhase(ctx, stage, "", base, hardRules, keys, required, trace, combatHint)
}

func (s ManualStore) assembleStagePhase(ctx context.Context, stage, phase, base, hardRules string, keys, required []string, trace *SkillTrace, combatHint bool) (string, error) {
	if !manualStages[stage] {
		return "", ErrInvalidManual
	}
	var normalKeys []string
	for _, key := range keys {
		assetFallback := stage == "asset_prompt" && (key == "library/art/_shared/art_prompt/art_character.md" || key == "library/art/_shared/art_prompt/art_scene.md" || key == "library/art/_shared/art_prompt/art_prop.md")
		if (!validRuntimeManualPath(key) && !assetFallback && !containsString(required, key) && !(stage == "storyboard" && key == actionEffectManual)) || strings.TrimSuffix(key, ".md") == projectContract || key == "library/combat" || strings.HasPrefix(key, "stage/") {
			return "", ErrInvalidManual
		}
		if !isUploadedSkillKey(key) {
			normalKeys = append(normalKeys, key)
		}
	}
	if err := validateKeys(normalKeys); err != nil {
		return "", err
	}
	keys = append([]string(nil), keys...)
	for i := range keys {
		keys[i] = CanonicalManualKey(keys[i])
	}
	all := append([]string{projectContract}, keys...)
	for i := range all {
		all[i] = CanonicalManualKey(all[i])
	}
	if stage == "storyboard" && phase == "" {
		all = append(all, "library/combat")
	}
	all = append(all, "stage/"+stage)
	manuals, attached, err := s.getStage(ctx, all, stage)
	if err != nil {
		return "", err
	}
	for _, key := range required {
		if strings.TrimSpace(manuals[CanonicalManualKey(key)].Body) == "" {
			return "", ErrWailsOptionUnavailable
		}
	}
	if stage == "asset_prompt" {
		projectAssetManuals(keys, manuals)
	}
	if phase == remoteAssetsPhase {
		projectManualSection(manuals, wailsAssetAdapter, wailsAssetAdapterSection, false)
		for _, key := range keys {
			if strings.HasSuffix(key, "/world.json") {
				manuals[key] = projectWailsAssetWorld(manuals[key])
			}
		}
	}
	if phase == WailsPhotographyPhase || phase == remotePhotoPhase {
		projectManualSection(manuals, "core/47_camera_essentials", "已定演出的摄影", true)
	}
	if phase == WailsLockedVideoPhase || phase == remoteVideoPhase {
		for _, key := range keys {
			projectManualSection(manuals, key, "定稿提示词精修", true)
		}
	}
	if phase != "" {
		for _, key := range required {
			if strings.TrimSpace(manuals[CanonicalManualKey(key)].Body) == "" {
				return "", ErrWailsOptionUnavailable
			}
		}
	}
	if phase != "" {
		// An existing stage binding belongs to the legacy combined path, not
		// to the independently invoked Wails photography or refinement phase.
		delete(manuals, "stage/"+stage)
		if phase == remotePhotoPhase || phase == remoteVideoPhase || phase == remoteAssetsPhase {
			delete(manuals, projectContract)
		}
		attached = nil
	}
	assembled, err := assembleManualsWithTrace(stage, keys, manuals, trace, attached...)
	if err != nil {
		return "", err
	}
	if len(assembled)+len(base)+len(hardRules) > maxAssembledBytes {
		return "", ErrInvalidManual
	}
	if trace != nil {
		trace.Recognition.CombatHint = combatHint
	}
	return base + assembled + hardRules, nil
}

func projectAssetManuals(keys []string, manuals map[string]Manual) {
	const shared = "library/art/_shared/art_prompt/"
	for _, key := range keys {
		if !strings.HasPrefix(key, shared) {
			continue
		}
		kind := strings.TrimSuffix(strings.TrimPrefix(key, shared), ".md")
		for _, candidate := range keys {
			if strings.HasPrefix(candidate, "library/art/") && strings.HasSuffix(candidate, "/art_prompt/"+kind) && strings.TrimSpace(manuals[candidate].Body) != "" {
				delete(manuals, key)
				break
			}
		}
	}
	if containsString(keys, shared+"art_character.md") {
		for _, key := range keys {
			if !strings.HasPrefix(key, "library/art/") || !strings.HasSuffix(key, "/style") {
				continue
			}
			m := manuals[key]
			lines := strings.Split(m.Body, "\n")
			for i, line := range lines {
				if strings.TrimSpace(line) != "## 色盘" {
					continue
				}
				end := i + 1
				for ; end < len(lines); end++ {
					next := strings.TrimSpace(lines[end])
					if strings.HasPrefix(next, "# ") || strings.HasPrefix(next, "## ") {
						break
					}
				}
				m.Body = strings.Join(lines[:i], "\n") + "\n## 固有配色设计\n颜色由主体的时代、文化、身份、场合和材质决定。沿用本包的媒介表现方法，不从固定样例选角色衣色、肤色或发色。\n" + strings.Join(lines[end:], "\n")
				m.Part = "character_palette_projection"
				manuals[key] = m
				break
			}
		}
	}
	const base = "library/cinema/_base"
	if containsString(keys, base) {
		m := manuals[base]
		if start := strings.Index(m.Body, "## 附录 C"); start >= 0 {
			m.Body = m.Body[start:]
			m.Part = "appendix_c"
			manuals[base] = m
		} else {
			delete(manuals, base)
		}
	}
}

func projectManualSection(manuals map[string]Manual, key, heading string, allowOverride bool) {
	m := manuals[key]
	if allowOverride && m.Source == "override" {
		return
	}
	var section []string
	selected := false
	for _, line := range strings.Split(m.Body, "\n") {
		title := strings.TrimSpace(line)
		if strings.HasPrefix(title, "# ") || strings.HasPrefix(title, "## ") {
			if selected {
				break
			}
			selected = title == "## "+heading
			continue
		}
		if selected {
			section = append(section, line)
		}
	}
	if body := strings.TrimSpace(strings.Join(section, "\n")); body != "" {
		m.Body, m.Part = body, heading
		manuals[key] = m
	} else {
		delete(manuals, key)
	}
}

func (s ManualStore) getStage(ctx context.Context, keys []string, stage string) (map[string]Manual, []string, error) {
	// Resolve legacy keys and explicit attachments from a single database snapshot.
	query := `WITH attached AS (
		SELECT path FROM skill_manual_documents WHERE stages @> ARRAY[$2::text]
	) SELECT DISTINCT ON (m.path) m.path, m.body, m.source, m.revision FROM skill_manuals m
		WHERE (m.path = ANY($1) OR m.path IN (SELECT path FROM attached)) AND btrim(m.body) <> ''
		ORDER BY m.path, m.source DESC`
	var uploads []string
	for _, key := range keys {
		if isUploadedSkillKey(key) {
			uploads = append(uploads, strings.TrimSuffix(strings.TrimPrefix(key, "uploaded/"), ".md"))
		}
	}
	args := []any{keys, stage}
	if len(uploads) > 0 {
		query = `(` + query + `) UNION ALL SELECT 'uploaded/' || id::text || '.md', markdown, 'uploaded', markdown_revision
			FROM public.workbench_skill_uploads WHERE id IN (SELECT unnest($3::text[])::uuid) AND deleted_at IS NULL
			AND (stages IS NULL OR stages @> ARRAY[$2::text])`
		args = append(args, uploads)
	}
	rows, err := s.DB.Query(ctx, query, args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	out := make(map[string]Manual, len(keys))
	legacy := make(map[string]bool, len(keys))
	for _, key := range keys {
		legacy[key] = true
	}
	var attached []string
	for rows.Next() {
		var m Manual
		if err := rows.Scan(&m.Path, &m.Body, &m.Source, &m.Revision); err != nil {
			return nil, nil, err
		}
		m.primaryMedia = primaryMediaIdentity(m.Body)
		m.surfaceLanguage = declaredSurfaceLanguage(m.Body)
		if !legacy[m.Path] {
			if !validManualStages(m.Path, []string{stage}) {
				continue
			}
			attached = append(attached, m.Path)
		}
		out[m.Path] = m
	}
	return out, attached, rows.Err()
}

func assembleManuals(stage string, keys []string, manuals map[string]Manual, attached ...string) (string, error) {
	return assembleManualsWithTrace(stage, keys, manuals, nil, attached...)
}

func assembleManualsWithTrace(stage string, keys []string, manuals map[string]Manual, trace *SkillTrace, attached ...string) (string, error) {
	var b strings.Builder
	if stage == "storyboard" && manuals["library/combat"].Source == "override" && strings.TrimSpace(manuals["library/combat"].Body) != "" {
		filtered := make([]string, 0, len(keys)+1)
		combatAdded := false
		for _, key := range keys {
			if strings.HasPrefix(key, "library/combat/") || key == actionEffectManual {
				if !combatAdded {
					filtered = append(filtered, "library/combat")
					combatAdded = true
				}
			} else {
				filtered = append(filtered, key)
			}
		}
		keys = filtered
		if !combatAdded {
			keys = append(keys, "library/combat")
		}
	}
	ordered := append([]string{projectContract}, keys...)
	for _, key := range attached {
		if stage == "storyboard" && manuals["library/combat"].Source == "override" && (strings.HasPrefix(key, "library/combat/") || key == actionEffectManual) {
			continue
		}
		ordered = append(ordered, key)
	}
	for _, key := range ordered {
		m := manuals[key]
		if text := strings.TrimSpace(m.Body); text != "" {
			title := key
			if m.Source == "override" {
				title += "（用户自定义 skill）"
			}
			fmt.Fprintf(&b, "\n\n【专业手册】%s（手法与判断以本手册为准；字段名、时长、刀数节奏档等硬规定，以本段前面的输出契约为准）\n%s", title, text)
			trace.add(m)
		}
	}
	if m := manuals["stage/"+stage]; strings.TrimSpace(m.Body) != "" {
		b.WriteString("\n\n")
		b.WriteString(strings.TrimSpace(m.Body))
		trace.add(m)
	}
	if b.Len() > maxAssembledBytes {
		return "", ErrInvalidManual
	}
	return b.String(), nil
}

// ImportBuiltin reads only a validated key under the caller-provided trusted FS root.
func (s ManualStore) ImportBuiltin(ctx context.Context, root fs.FS, key string) (int64, error) {
	if !ValidManualPath(key) || key == "library/combat" || strings.HasPrefix(key, "stage/") {
		return 0, ErrInvalidManual
	}
	name := key
	if !ValidManualSourcePath(name) {
		name += ".md"
	}
	f, err := root.Open(name)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	body, err := io.ReadAll(io.LimitReader(f, maxManualBytes+1))
	if err != nil {
		return 0, err
	}
	return s.PutBuiltin(ctx, key, string(body))
}
