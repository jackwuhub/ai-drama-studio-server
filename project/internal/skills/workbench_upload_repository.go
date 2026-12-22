package skills

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"ai-drama-studio-server/internal/media"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var ErrBuiltinSkill = errors.New("built-in skill cannot be deleted")
var ErrSkillNameExists = errors.New("skill name already exists")

type WorkbenchUpload struct {
	Kind, Label, Suggestion, Markdown string
	Preview                           []byte
	Stages                            []string
}

func uploadedSkillID(uuid string) string  { return "custom." + uuid }
func uploadedSkillKey(uuid string) string { return "uploaded/" + uuid + ".md" }

func parseUploadedSkillID(id string) (string, bool) {
	uuid, ok := strings.CutPrefix(id, "custom.")
	return uuid, ok && customManualPath.MatchString("custom/"+uuid+".md")
}

func uploadStages(kind string, selected []string) ([]string, error) {
	var allowed []string
	for _, stage := range WailsStages() {
		if kind == "cinema" && stage.ID == "asset_prompt" {
			continue
		}
		if containsString(stage.OptionKinds, kind) {
			allowed = append(allowed, stage.ID)
		}
	}
	if len(allowed) == 0 {
		return nil, ErrInvalidManual
	}
	if selected == nil {
		return allowed, nil
	}
	if len(selected) == 0 || len(selected) > len(allowed) {
		return nil, ErrInvalidManual
	}
	seen := map[string]bool{}
	for _, stage := range selected {
		if !containsString(allowed, stage) || seen[stage] {
			return nil, ErrInvalidManual
		}
		seen[stage] = true
	}
	stages := make([]string, 0, len(selected))
	for _, stage := range allowed {
		if seen[stage] {
			stages = append(stages, stage)
		}
	}
	return stages, nil
}

func (s ManualStore) CreateWorkbenchUpload(ctx context.Context, actor string, input WorkbenchUpload) (string, error) {
	input.Label = strings.TrimSpace(input.Label)
	input.Suggestion = strings.TrimSpace(input.Suggestion)
	stages, stageErr := uploadStages(input.Kind, input.Stages)
	if actor == "" || stageErr != nil || !validManualLabel(input.Label) ||
		!validWorkbenchSuggestion(input.Suggestion) ||
		len(input.Markdown) > MaxManualBytes || !utf8.ValidString(input.Markdown) || strings.ContainsRune(input.Markdown, 0) || strings.TrimSpace(input.Markdown) == "" {
		return "", ErrInvalidManual
	}
	var mime any
	if len(input.Preview) > 0 {
		if len(input.Preview) > maxPreviewBytes {
			return "", ErrInvalidManual
		}
		kind, err := media.ValidateImage(input.Preview)
		if err != nil || (kind != "image/png" && kind != "image/jpeg") {
			return "", ErrInvalidManual
		}
		mime = kind
	} else {
		input.Preview = nil
	}
	if err := s.checkWorkbenchLabel(ctx, input.Kind, input.Label, ""); err != nil {
		return "", err
	}
	id, err := uuid()
	if err != nil {
		return "", err
	}
	_, err = s.DB.Exec(ctx, `WITH created AS (
		INSERT INTO public.workbench_skill_uploads (id,kind,label,suggestion,markdown,preview,preview_mime,stages)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$9) RETURNING id
	) INSERT INTO public.audit_events (id,actor_type,actor_id,action,resource_type,resource_id,outcome)
	SELECT gen_random_uuid(),'operator',$8,'skill_upload.created','skill_upload',id,'succeeded' FROM created`,
		id, input.Kind, input.Label, input.Suggestion, input.Markdown, input.Preview, mime, actor, stages)
	var dbErr *pgconn.PgError
	if errors.As(err, &dbErr) && dbErr.ConstraintName == "workbench_skill_uploads_active_label" {
		return "", ErrSkillNameExists
	}
	if err != nil {
		return "", err
	}
	return uploadedSkillID(id), nil
}

func (s ManualStore) DeleteWorkbenchUpload(ctx context.Context, actor, id string) error {
	if _, ok := wailsOption(id); ok {
		return ErrBuiltinSkill
	}
	for _, rule := range workflowRules {
		if rule.id == id {
			return ErrBuiltinSkill
		}
	}
	uuid, ok := parseUploadedSkillID(id)
	if !ok || actor == "" {
		return ErrManualMissing
	}
	tag, err := s.DB.Exec(ctx, `WITH removed AS (
		UPDATE public.workbench_skill_uploads SET deleted_at = now() WHERE id=$1 AND deleted_at IS NULL RETURNING id
	) INSERT INTO public.audit_events (id,actor_type,actor_id,action,resource_type,resource_id,outcome)
	SELECT gen_random_uuid(),'operator',$2,'skill_upload.deleted','skill_upload',id,'succeeded' FROM removed`, uuid, actor)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrManualMissing
	}
	return nil
}

func (s ManualStore) customWailsOptions(ctx context.Context) ([]WailsOption, error) {
	rows, err := s.DB.Query(ctx, `SELECT id::text,kind,label,suggestion,preview IS NOT NULL,stages
		FROM public.workbench_skill_uploads WHERE deleted_at IS NULL ORDER BY kind,label,id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WailsOption
	for rows.Next() {
		var id string
		var opt WailsOption
		if err := rows.Scan(&id, &opt.Kind, &opt.Label, &opt.suggestion, &opt.hasPreview, &opt.stages); err != nil {
			return nil, err
		}
		opt.ID, opt.key, opt.custom = uploadedSkillID(id), uploadedSkillKey(id), true
		out = append(out, opt)
	}
	return out, rows.Err()
}

func (s ManualStore) resolveWailsOption(ctx context.Context, id string) (WailsOption, error) {
	if opt, ok := wailsOption(id); ok {
		return s.builtinStageSelection(ctx, opt)
	}
	uuid, ok := parseUploadedSkillID(id)
	if !ok {
		return WailsOption{}, ErrInvalidManual
	}
	opt := WailsOption{ID: id, key: uploadedSkillKey(uuid), custom: true}
	err := s.DB.QueryRow(ctx, `SELECT kind,stages FROM public.workbench_skill_uploads WHERE id=$1 AND deleted_at IS NULL`, uuid).Scan(&opt.Kind, &opt.stages)
	if errors.Is(err, pgx.ErrNoRows) {
		return WailsOption{}, ErrWailsOptionUnavailable
	}
	return opt, err
}

func (s ManualStore) UploadedSkillPreview(ctx context.Context, id string) (WailsPreview, error) {
	uuid, ok := parseUploadedSkillID(id)
	if !ok {
		return WailsPreview{}, ErrManualMissing
	}
	var out WailsPreview
	err := s.DB.QueryRow(ctx, `SELECT preview,preview_mime FROM public.workbench_skill_uploads WHERE id=$1 AND deleted_at IS NULL AND preview IS NOT NULL`, uuid).Scan(&out.Data, &out.MIME)
	if errors.Is(err, pgx.ErrNoRows) {
		return WailsPreview{}, ErrManualMissing
	}
	return out, err
}

func isUploadedSkillKey(key string) bool {
	id, ok := strings.CutPrefix(key, "uploaded/")
	return ok && customManualPath.MatchString("custom/"+id)
}
