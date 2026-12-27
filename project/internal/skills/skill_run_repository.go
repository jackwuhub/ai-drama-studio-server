package skills

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

type SkillRecognition struct {
	CombatHint    bool     `json:"combat_hint"`
	Evaluated     bool     `json:"evaluated,omitempty"`
	WeaponKinds   []string `json:"weapon_kinds,omitempty"`
	FormationHint bool     `json:"formation_hint,omitempty"`
}

type SkillManualRef struct {
	Path     string `json:"path"`
	Source   string `json:"source"`
	Revision int64  `json:"revision"`
	Part     string `json:"part,omitempty"`
}

type SkillTrace struct {
	Recognition     SkillRecognition `json:"recognition"`
	Manuals         []SkillManualRef `json:"manuals"`
	selectedArt     map[string]string
	primaryMedia    map[string]string
	surfaceLanguage map[string]string
	contextManuals  map[string]string
}

func (trace *SkillTrace) add(m Manual) {
	if trace != nil {
		if trace.contextManuals != nil {
			trace.contextManuals[CanonicalManualKey(m.Path)] = contentHash(m.Body)
		}
		trace.Manuals = append(trace.Manuals, SkillManualRef{Path: m.Path, Source: m.Source, Revision: m.Revision, Part: m.Part})
		if id := trace.selectedArt[CanonicalManualKey(m.Path)]; id != "" && m.primaryMedia != "" {
			if trace.primaryMedia == nil {
				trace.primaryMedia = make(map[string]string)
			}
			trace.primaryMedia[id] = m.primaryMedia
			if m.surfaceLanguage != "" {
				if trace.surfaceLanguage == nil {
					trace.surfaceLanguage = make(map[string]string)
				}
				trace.surfaceLanguage[id] = m.surfaceLanguage
			}
		}
	}
}

type SkillRun struct {
	JobID     string    `json:"job_id"`
	Stage     string    `json:"stage"`
	OptionIDs []string  `json:"option_ids"`
	AssetKind string    `json:"asset_kind,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	SkillTrace
}

type skillRunWriter interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

// SaveSkillRun uses the generation transaction so a failed admission, invalid
// payload or replay does not create a second or misleading entry.
func SaveSkillRun(ctx context.Context, tx skillRunWriter, run SkillRun) error {
	refs, err := json.Marshal(append([]SkillManualRef{}, run.Manuals...))
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO public.skill_runs (job_id, stage, option_ids, asset_kind, combat_hint, manuals)
		VALUES ($1, $2, $3, $4, $5, $6)`, run.JobID, run.Stage, append([]string{}, run.OptionIDs...), run.AssetKind, run.Recognition.CombatHint, refs)
	return err
}

func (s ManualStore) ListSkillRuns(ctx context.Context, stage string, limit, offset int) ([]SkillRun, bool, error) {
	if (stage != "" && !manualStages[stage]) || limit < 1 || limit > 100 || offset < 0 || offset > 100000 {
		return nil, false, ErrInvalidManual
	}
	query := `SELECT job_id::text, stage, option_ids, asset_kind, combat_hint, manuals, created_at
		FROM public.skill_runs`
	args := []any{limit + 1, offset}
	if stage != "" {
		query += ` WHERE stage = $3`
		args = append(args, stage)
	}
	rows, err := s.DB.Query(ctx, query+` ORDER BY created_at DESC, job_id DESC LIMIT $1 OFFSET $2`, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := []SkillRun{}
	for rows.Next() {
		var item SkillRun
		if err := rows.Scan(&item.JobID, &item.Stage, &item.OptionIDs, &item.AssetKind, &item.Recognition.CombatHint, &item.Manuals, &item.CreatedAt); err != nil {
			return nil, false, err
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	more := len(out) > limit
	if more {
		out = out[:limit]
	}
	return out, more, nil
}
