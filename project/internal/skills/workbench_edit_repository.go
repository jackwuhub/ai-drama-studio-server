package skills

import (
	"context"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type WorkbenchEdit struct {
	Label      string   `json:"label"`
	Suggestion string   `json:"suggestion"`
	Stages     []string `json:"stages"`
}

var ErrSkillNotEditable = errors.New("skill cannot be edited")

func validWorkbenchSuggestion(s string) bool {
	return s != "" && len(s) <= 1024 && utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}

func (s ManualStore) builtinWailsOptions(ctx context.Context) ([]WailsOption, error) {
	options := wailsOptions()
	indices := make(map[string]int, len(options))
	for i, opt := range options {
		indices[opt.ID] = i
	}
	rows, err := s.DB.Query(ctx, `SELECT option_id,label,suggestion,stages FROM public.workbench_builtin_skill_metadata`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var edit WorkbenchEdit
		if err := rows.Scan(&id, &edit.Label, &edit.Suggestion, &edit.Stages); err != nil {
			return nil, err
		}
		if i, ok := indices[id]; ok {
			options[i].Label, options[i].suggestion, options[i].stages = edit.Label, edit.Suggestion, edit.Stages
		}
	}
	return options, rows.Err()
}

func (s ManualStore) builtinStageSelection(ctx context.Context, opt WailsOption) (WailsOption, error) {
	err := s.DB.QueryRow(ctx, `SELECT stages FROM public.workbench_builtin_skill_metadata WHERE option_id=$1`, opt.ID).Scan(&opt.stages)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return opt, err
}

func (s ManualStore) checkWorkbenchLabel(ctx context.Context, kind, label, except string) error {
	builtin, err := s.builtinWailsOptions(ctx)
	if err != nil {
		return err
	}
	custom, err := s.customWailsOptions(ctx)
	if err != nil {
		return err
	}
	for _, other := range append(builtin, custom...) {
		if other.ID != except && other.Kind == kind && strings.EqualFold(other.Label, label) {
			return ErrSkillNameExists
		}
	}
	return nil
}

func (s ManualStore) EditWorkbenchSkill(ctx context.Context, actor, id string, edit WorkbenchEdit) error {
	edit.Label, edit.Suggestion = strings.TrimSpace(edit.Label), strings.TrimSpace(edit.Suggestion)
	if actor == "" || !validManualLabel(edit.Label) || !validWorkbenchSuggestion(edit.Suggestion) || len(edit.Stages) == 0 {
		return ErrInvalidManual
	}
	opt, builtin := wailsOption(id)
	if !builtin {
		uuid, ok := parseUploadedSkillID(id)
		if !ok {
			for _, rule := range workflowRules {
				if rule.id == id {
					return ErrSkillNotEditable
				}
			}
			return ErrManualMissing
		}
		err := s.DB.QueryRow(ctx, `SELECT kind FROM public.workbench_skill_uploads WHERE id=$1 AND deleted_at IS NULL`, uuid).Scan(&opt.Kind)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrManualMissing
		}
		if err != nil {
			return err
		}
	}
	stages, err := uploadStages(opt.Kind, edit.Stages)
	if err != nil {
		return err
	}
	if err := s.checkWorkbenchLabel(ctx, opt.Kind, edit.Label, id); err != nil {
		return err
	}
	var tag pgconn.CommandTag
	if builtin {
		tag, err = s.DB.Exec(ctx, `WITH changed AS (
			INSERT INTO public.workbench_builtin_skill_metadata(option_id,label,suggestion,stages) VALUES ($1,$2,$3,$4)
			ON CONFLICT (option_id) DO UPDATE SET label=EXCLUDED.label,suggestion=EXCLUDED.suggestion,stages=EXCLUDED.stages,updated_at=now()
			RETURNING option_id
		) INSERT INTO public.audit_events(id,actor_type,actor_id,action,resource_type,outcome,metadata)
		SELECT gen_random_uuid(),'operator',$5,'skill_catalog.edited','skill_catalog','succeeded',jsonb_build_object('option_id',option_id) FROM changed`, id, edit.Label, edit.Suggestion, stages, actor)
	} else {
		uuid, _ := parseUploadedSkillID(id)
		tag, err = s.DB.Exec(ctx, `WITH changed AS (
			UPDATE public.workbench_skill_uploads SET label=$2,suggestion=$3,stages=$4 WHERE id=$1 AND deleted_at IS NULL RETURNING id
		) INSERT INTO public.audit_events(id,actor_type,actor_id,action,resource_type,resource_id,outcome)
		SELECT gen_random_uuid(),'operator',$5,'skill_upload.edited','skill_upload',id,'succeeded' FROM changed`, uuid, edit.Label, edit.Suggestion, stages, actor)
	}
	var dbErr *pgconn.PgError
	if errors.As(err, &dbErr) && dbErr.ConstraintName == "workbench_skill_uploads_active_label" {
		return ErrSkillNameExists
	}
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrManualMissing
	}
	return nil
}
