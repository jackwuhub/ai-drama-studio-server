package skills

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type repository interface {
	create(context.Context, string, string, Draft, string) error
	update(context.Context, string, string, Draft, string) (Skill, error)
	list(context.Context, int, int) ([]Skill, error)
	detail(context.Context, string) (Skill, error)
	setStatus(context.Context, string, string, string, string) error
	selectPublished(context.Context, string) ([]Skill, error)
}

type postgresRepository struct{ pool *pgxpool.Pool }

const createSkillSQL = `INSERT INTO skills (id,name,category,purpose,routing_tags,applicable_models,applicable_capabilities,status,created_by,updated_by,published_at)
	VALUES ($1,$2,$3,$4,$5,$6::jsonb,$7::jsonb,$8::varchar,$9,$9,CASE WHEN $8::varchar='published' THEN clock_timestamp() END)`
const updateSkillSQL = `UPDATE skills SET name=$2,category=$3,purpose=$4,routing_tags=$5,current_revision=$6,
	applicable_models=$7::jsonb,applicable_capabilities=$8::jsonb,status=$10::varchar,published_at=CASE WHEN $10::varchar='published' THEN clock_timestamp() END,updated_by=$9,updated_at=clock_timestamp() WHERE id=$1 RETURNING id,name,category,purpose,status,current_revision,routing_tags,applicable_models,applicable_capabilities,created_at,updated_at`
const lockSkillSQL = `SELECT current_revision,status FROM skills WHERE id=$1 FOR UPDATE`
const appendRevisionSQL = `INSERT INTO skill_revisions (skill_id,revision_no,markdown_content,content_sha256,created_by) VALUES ($1,$2,$3,$4,$5)`
const listSkillsSQL = `SELECT id,name,category,purpose,status,current_revision,routing_tags,applicable_models,applicable_capabilities,created_at,updated_at FROM skills WHERE status<>'deleted' ORDER BY created_at DESC,id DESC LIMIT $1 OFFSET $2`
const detailSkillSQL = `SELECT s.id,s.name,s.category,s.purpose,s.status,r.markdown_content,s.current_revision,s.routing_tags,s.applicable_models,s.applicable_capabilities,s.created_at,s.updated_at FROM skills s JOIN skill_revisions r ON r.skill_id=s.id AND r.revision_no=s.current_revision WHERE s.id=$1 AND s.status<>'deleted'`
const updateDetailSkillSQL = `SELECT s.id,s.name,s.category,s.purpose,s.status,r.markdown_content,s.current_revision,s.routing_tags,s.applicable_models,s.created_at,s.updated_at FROM skills s JOIN skill_revisions r ON r.skill_id=s.id AND r.revision_no=s.current_revision WHERE s.id=$1 AND s.status<>'deleted' FOR UPDATE OF s`
const setStatusSQL = `UPDATE skills SET status=$3::varchar,updated_by=$2,updated_at=clock_timestamp(),published_at=CASE WHEN $3::varchar='published' THEN clock_timestamp() ELSE published_at END,deleted_at=CASE WHEN $3::varchar='deleted' THEN clock_timestamp() ELSE deleted_at END WHERE id=$1 AND status=ANY(string_to_array($4,','))`
const skillOfferingMigrationSQL = `EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=82)`
const selectPublishedSQL = `SELECT s.id,s.name,s.category,s.purpose,s.status,r.markdown_content,s.current_revision,s.routing_tags,s.applicable_models,s.applicable_capabilities FROM skills s JOIN skill_revisions r ON r.skill_id=s.id AND r.revision_no=s.current_revision WHERE s.status='published' AND ($1::text='' OR s.category=$1)
	AND jsonb_typeof(s.applicable_models)='array' AND (s.applicable_models='[]'::jsonb OR ` + skillOfferingMigrationSQL + `) ORDER BY s.id`

func checkSkillOfferingWrites(ctx context.Context, tx pgx.Tx, applicableModels []string) error {
	if len(applicableModels) == 0 {
		return nil
	}
	var migrated bool
	if err := tx.QueryRow(ctx, `SELECT `+skillOfferingMigrationSQL).Scan(&migrated); err != nil {
		return err
	}
	if !migrated {
		return ErrModelUnavailable
	}
	return nil
}

func (r postgresRepository) create(ctx context.Context, id, operatorID string, d Draft, status string) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := checkSkillOfferingWrites(ctx, tx, d.ApplicableModels); err != nil {
		return err
	}
	applicableModels, marshalErr := json.Marshal(normalizedTags(d.ApplicableModels))
	if marshalErr != nil {
		return marshalErr
	}
	applicableCapabilities, marshalErr := json.Marshal(normalizedTags(d.ApplicableCapabilities))
	if marshalErr != nil {
		return marshalErr
	}
	if _, err = tx.Exec(ctx, createSkillSQL, id, d.Name, d.Category, d.Purpose, normalizedTags(d.Tags), string(applicableModels), string(applicableCapabilities), status, operatorID); err != nil {
		return err
	}
	h := sha256.Sum256([]byte(d.Markdown))
	if _, err = tx.Exec(ctx, `INSERT INTO skill_revisions (skill_id,revision_no,markdown_content,content_sha256,created_by) VALUES ($1,1,$2,$3,$4)`, id, d.Markdown, hex.EncodeToString(h[:]), operatorID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r postgresRepository) update(ctx context.Context, operatorID, id string, d Draft, next string) (Skill, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return Skill{}, err
	}
	defer tx.Rollback(ctx)
	if err := checkSkillOfferingWrites(ctx, tx, d.ApplicableModels); err != nil {
		return Skill{}, err
	}
	var revision int
	var status string
	if err = tx.QueryRow(ctx, lockSkillSQL, id).Scan(&revision, &status); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Skill{}, ErrMissing
		}
		return Skill{}, err
	}
	if status == "deleted" {
		return Skill{}, ErrMissing
	}
	applicableModels, marshalErr := json.Marshal(normalizedTags(d.ApplicableModels))
	if marshalErr != nil {
		return Skill{}, marshalErr
	}
	applicableCapabilities, marshalErr := json.Marshal(normalizedTags(d.ApplicableCapabilities))
	if marshalErr != nil {
		return Skill{}, marshalErr
	}
	revision++
	item := Skill{ID: id, Name: d.Name, Category: d.Category, Purpose: d.Purpose,
		Markdown: d.Markdown, Revision: revision, Tags: normalizedTags(d.Tags), ApplicableModels: normalizedTags(d.ApplicableModels), ApplicableCapabilities: normalizedTags(d.ApplicableCapabilities)}
	if err = tx.QueryRow(ctx, updateSkillSQL, id, d.Name, d.Category, d.Purpose, normalizedTags(d.Tags), revision, string(applicableModels), string(applicableCapabilities), operatorID, next).
		Scan(&item.ID, &item.Name, &item.Category, &item.Purpose, &item.Status, &item.Revision, &item.Tags, &item.ApplicableModels, &item.ApplicableCapabilities, &item.CreatedAt, &item.UpdatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Skill{}, ErrMissing
		}
		return Skill{}, err
	}
	h := sha256.Sum256([]byte(d.Markdown))
	if _, err = tx.Exec(ctx, appendRevisionSQL, id, revision, d.Markdown, hex.EncodeToString(h[:]), operatorID); err != nil {
		return Skill{}, err
	}
	item.Status = next
	if err = tx.Commit(ctx); err != nil {
		return Skill{}, err
	}
	return item, nil
}

func (r postgresRepository) list(ctx context.Context, limit, offset int) ([]Skill, error) {
	rows, err := r.pool.Query(ctx, listSkillsSQL, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]Skill, 0)
	for rows.Next() {
		var v Skill
		if err := rows.Scan(&v.ID, &v.Name, &v.Category, &v.Purpose, &v.Status, &v.Revision, &v.Tags, &v.ApplicableModels, &v.ApplicableCapabilities, &v.CreatedAt, &v.UpdatedAt); err != nil {
			return nil, err
		}
		items = append(items, v)
	}
	return items, rows.Err()
}
func (r postgresRepository) detail(ctx context.Context, id string) (Skill, error) {
	var v Skill
	err := r.pool.QueryRow(ctx, detailSkillSQL, id).Scan(&v.ID, &v.Name, &v.Category, &v.Purpose, &v.Status, &v.Markdown, &v.Revision, &v.Tags, &v.ApplicableModels, &v.ApplicableCapabilities, &v.CreatedAt, &v.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Skill{}, ErrMissing
	}
	return v, err
}

func (r postgresRepository) setStatus(ctx context.Context, operatorID, id, next, allowed string) error {
	command, err := r.pool.Exec(ctx, setStatusSQL, id, operatorID, next, allowed)
	if err != nil {
		return err
	}
	if command.RowsAffected() == 0 {
		return ErrMissing
	}
	return nil
}
func (r postgresRepository) selectPublished(ctx context.Context, category string) ([]Skill, error) {
	rows, err := r.pool.Query(ctx, selectPublishedSQL, category)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []Skill
	for rows.Next() {
		var v Skill
		if err := rows.Scan(&v.ID, &v.Name, &v.Category, &v.Purpose, &v.Status, &v.Markdown, &v.Revision, &v.Tags, &v.ApplicableModels, &v.ApplicableCapabilities); err != nil {
			return nil, err
		}
		items = append(items, v)
	}
	return items, rows.Err()
}
