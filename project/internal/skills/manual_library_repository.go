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

var ErrManualMissing = errors.New("manual document not found")

type ManualCategory struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

type ManualMetadata struct {
	CategoryID      string   `json:"category_id"`
	Title           string   `json:"title"`
	Format          string   `json:"format"`
	Stages          []string `json:"stages"`
	StageAssignable bool     `json:"stage_assignable"`
}

type ManualDocument struct {
	Path     string `json:"path"`
	Body     string `json:"body"`
	Source   string `json:"source"`
	Revision int64  `json:"revision"`
	ManualMetadata
}

type ManualSummary struct {
	Path              string `json:"path"`
	BuiltinRevision   int64  `json:"builtin_revision"`
	OverrideRevision  int64  `json:"override_revision"`
	EffectiveSource   string `json:"effective_source"`
	EffectiveRevision int64  `json:"effective_revision"`
	ManualMetadata
}

type ManualLibrary struct {
	Categories []ManualCategory `json:"categories"`
	Items      []ManualSummary  `json:"items"`
}

type ManualUpdate struct {
	Body, CategoryID, Title *string
	Stages                  *[]string
}

func validManualLabel(label string) bool {
	return label != "" && len(label) <= 160 && utf8.ValidString(label) && strings.IndexFunc(label, unicode.IsControl) < 0
}

func (m *ManualMetadata) setFormat(key string) {
	m.Format = "text"
	if strings.HasSuffix(key, ".md") || validRuntimeManualPath(key) {
		m.Format = "markdown"
	}
	m.StageAssignable = m.Format == "markdown" && key != projectContract && key != "library/combat" && !strings.HasPrefix(key, "stage/")
}

func validManualStages(key string, stages []string) bool {
	var metadata ManualMetadata
	metadata.setFormat(key)
	if len(stages) > len(manualStages) || (len(stages) > 0 && !metadata.StageAssignable) {
		return false
	}
	seen := make(map[string]bool, len(stages))
	for _, stage := range stages {
		if !manualStages[stage] || seen[stage] {
			return false
		}
		seen[stage] = true
	}
	return true
}

func (s ManualStore) Library(ctx context.Context) (ManualLibrary, error) {
	out := ManualLibrary{Categories: []ManualCategory{}, Items: []ManualSummary{}}
	rows, err := s.DB.Query(ctx, `SELECT id, name, kind FROM skill_manual_categories ORDER BY CASE WHEN id = kind THEN 0 ELSE 1 END, name, id`)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var item ManualCategory
		if err := rows.Scan(&item.ID, &item.Name, &item.Kind); err != nil {
			rows.Close()
			return out, err
		}
		out.Categories = append(out.Categories, item)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}
	rows, err = s.DB.Query(ctx, `SELECT d.path, d.category_id, d.title, d.stages,
		COALESCE(MAX(m.revision) FILTER (WHERE m.source = 'builtin'), 0),
		COALESCE(MAX(m.revision) FILTER (WHERE m.source = 'override'), 0)
		FROM skill_manual_documents d JOIN skill_manuals m ON m.path = d.path
		GROUP BY d.path ORDER BY d.path`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var item ManualSummary
		if err := rows.Scan(&item.Path, &item.CategoryID, &item.Title, &item.Stages, &item.BuiltinRevision, &item.OverrideRevision); err != nil {
			return out, err
		}
		item.setFormat(item.Path)
		item.EffectiveSource, item.EffectiveRevision = "builtin", item.BuiltinRevision
		if item.OverrideRevision != 0 {
			item.EffectiveSource, item.EffectiveRevision = "override", item.OverrideRevision
		}
		out.Items = append(out.Items, item)
	}
	return out, rows.Err()
}

func (s ManualStore) CreateCategory(ctx context.Context, name, kind string) (ManualCategory, error) {
	name = strings.TrimSpace(name)
	if !validManualLabel(name) || (kind != "text" && kind != "video" && kind != "image") {
		return ManualCategory{}, ErrInvalidManual
	}
	id, err := uuid()
	if err != nil {
		return ManualCategory{}, err
	}
	item := ManualCategory{ID: id, Name: name, Kind: kind}
	_, err = s.DB.Exec(ctx, `INSERT INTO skill_manual_categories (id, name, kind) VALUES ($1, $2, $3)`, item.ID, item.Name, item.Kind)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return ManualCategory{}, ErrRevisionConflict
	}
	return item, err
}

func (s ManualStore) Document(ctx context.Context, key string) (ManualDocument, error) {
	if !ValidManualPath(key) {
		return ManualDocument{}, ErrInvalidManual
	}
	return readManualDocument(s.DB.QueryRow(ctx, `SELECT d.path, m.body, m.source, m.revision, d.category_id, d.title, d.stages
		FROM skill_manual_documents d JOIN skill_manuals m ON m.path = d.path
		WHERE d.path = $1 AND btrim(m.body) <> '' ORDER BY m.source DESC LIMIT 1`, CanonicalManualKey(key)))
}

func readManualDocument(row pgx.Row) (ManualDocument, error) {
	var item ManualDocument
	err := row.Scan(&item.Path, &item.Body, &item.Source, &item.Revision, &item.CategoryID, &item.Title, &item.Stages)
	if errors.Is(err, pgx.ErrNoRows) {
		return ManualDocument{}, ErrManualMissing
	}
	if err != nil {
		return ManualDocument{}, err
	}
	item.setFormat(item.Path)
	return item, nil
}

func (s ManualStore) CreateDocument(ctx context.Context, categoryID, title, body string, stages []string, operatorID string) (ManualDocument, error) {
	id, err := uuid()
	if err != nil {
		return ManualDocument{}, err
	}
	key := "custom/" + id + ".md"
	title = strings.TrimSpace(title)
	if !validManualLabel(title) || len(categoryID) > 64 || operatorID == "" || validateManual(key, body) != nil || !validManualStages(key, stages) {
		return ManualDocument{}, ErrInvalidManual
	}
	item, err := readManualDocument(s.DB.QueryRow(ctx, `WITH document AS (
		INSERT INTO skill_manual_documents (path, category_id, title, stages)
		SELECT $1, id, $3, $4 FROM skill_manual_categories WHERE id = $2 RETURNING *
	), content AS (
		INSERT INTO skill_manuals (path, source, body) SELECT path, 'override', $5 FROM document RETURNING *
	), audited AS (
		INSERT INTO public.audit_events (id, actor_type, actor_id, action, resource_type, outcome, metadata)
		SELECT gen_random_uuid(), 'operator', $6, 'skill_manual.document_created', 'skill_manual', 'succeeded', jsonb_build_object('path', path, 'revision', revision) FROM content
	) SELECT c.path, c.body, c.source, c.revision, d.category_id, d.title, d.stages FROM content c JOIN document d USING (path)`,
		key, categoryID, title, normalizedTags(stages), body, operatorID))
	if errors.Is(err, ErrManualMissing) {
		return ManualDocument{}, ErrInvalidManual
	}
	return item, err
}

func (s ManualStore) UpdateDocument(ctx context.Context, key string, update ManualUpdate, expectedRevision int64, operatorID string) (ManualDocument, error) {
	if !ValidManualPath(key) || expectedRevision < 0 || operatorID == "" ||
		(update.Body == nil && update.CategoryID == nil && update.Title == nil && update.Stages == nil) {
		return ManualDocument{}, ErrInvalidManual
	}
	key = CanonicalManualKey(key)
	if update.Body != nil && validateManual(key, *update.Body) != nil {
		return ManualDocument{}, ErrInvalidManual
	}
	if update.CategoryID != nil && (*update.CategoryID == "" || len(*update.CategoryID) > 64) {
		return ManualDocument{}, ErrInvalidManual
	}
	if update.Title != nil {
		title := strings.TrimSpace(*update.Title)
		if !validManualLabel(title) {
			return ManualDocument{}, ErrInvalidManual
		}
		update.Title = &title
	}
	var stages []string
	if update.Stages != nil {
		stages = normalizedTags(*update.Stages)
		if !validManualStages(key, stages) {
			return ManualDocument{}, ErrInvalidManual
		}
	}
	item, err := readManualDocument(s.DB.QueryRow(ctx, updateManualDocumentSQL,
		key, update.Body, expectedRevision, operatorID, update.CategoryID, update.Title, stages))
	if errors.Is(err, ErrManualMissing) {
		// The legacy writer can introduce override-only runtime slots and source paths.
		if expectedRevision == 0 && update.Body != nil && update.CategoryID == nil && update.Title == nil && update.Stages == nil && !customManualPath.MatchString(key) {
			revision, err := s.PutOverride(ctx, key, *update.Body, 0, operatorID)
			if err != nil {
				return ManualDocument{}, err
			}
			item, err := s.Document(ctx, key)
			if err == nil {
				item.Body, item.Source, item.Revision = *update.Body, "override", revision
			}
			return item, err
		}
		return ManualDocument{}, ErrRevisionConflict
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" && pgErr.ConstraintName == "skill_manual_documents_category_id_fkey" {
		return ManualDocument{}, ErrInvalidManual
	}
	return item, err
}

// Metadata-only saves use the same override CAS as content saves. Revision zero
// still refers to the builtin-only document and never creates an override by itself.
const updateManualDocumentSQL = `WITH metadata AS MATERIALIZED (
	SELECT path FROM skill_manual_documents WHERE path = $1 FOR UPDATE
), effective AS MATERIALIZED (
	SELECT m.* FROM skill_manuals m JOIN metadata d USING (path) ORDER BY m.source DESC LIMIT 1
), eligible AS (
	SELECT * FROM effective WHERE ($3::bigint = 0 AND source = 'builtin') OR (source = 'override' AND revision = $3)
), saved AS (
	INSERT INTO skill_manuals (path, source, body) SELECT path, 'override', $2 FROM eligible WHERE $2::text IS NOT NULL
	ON CONFLICT (path, source) DO UPDATE SET body = EXCLUDED.body, revision = skill_manuals.revision + 1, updated_at = now()
	WHERE skill_manuals.revision = $3 RETURNING path, body, source, revision
), content AS (
	SELECT path, body, source, revision FROM saved
	UNION ALL SELECT path, body, source, revision FROM eligible WHERE $2::text IS NULL
), document AS (
	UPDATE skill_manual_documents d SET category_id = COALESCE($5, d.category_id), title = COALESCE($6, d.title), stages = COALESCE($7, d.stages)
	FROM content c WHERE d.path = c.path RETURNING d.*
), audited AS (
	INSERT INTO public.audit_events (id, actor_type, actor_id, action, resource_type, outcome, metadata)
	SELECT gen_random_uuid(), 'operator', $4, 'skill_manual.document_updated', 'skill_manual', 'succeeded',
		jsonb_build_object('path', c.path, 'revision', c.revision, 'expected_revision', $3, 'category_id', d.category_id, 'stages', d.stages)
	FROM content c JOIN document d USING (path)
) SELECT c.path, c.body, c.source, c.revision, d.category_id, d.title, d.stages FROM content c JOIN document d USING (path)`
