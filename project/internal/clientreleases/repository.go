package clientreleases

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrNotFound = errors.New("client release not found")
var ErrConflict = errors.New("client release already exists")

type Release struct {
	ID           string     `json:"id"`
	Version      string     `json:"version"`
	Platform     string     `json:"platform"`
	Architecture string     `json:"architecture"`
	Filename     string     `json:"filename"`
	SHA256       string     `json:"sha256"`
	Size         int64      `json:"size_bytes"`
	Notes        string     `json:"notes"`
	Status       string     `json:"status"`
	CreatedAt    time.Time  `json:"created_at"`
	PublishedAt  *time.Time `json:"published_at,omitempty"`
}

type Repository struct{ db *pgxpool.Pool }

func NewRepository(db *pgxpool.Pool) *Repository { return &Repository{db: db} }

const columns = "id::text,version,platform,architecture,filename,sha256,size_bytes,notes,status,created_at,published_at"

type scanner interface{ Scan(...any) error }

func scan(row scanner) (Release, error) {
	var r Release
	err := row.Scan(&r.ID, &r.Version, &r.Platform, &r.Architecture, &r.Filename, &r.SHA256, &r.Size, &r.Notes, &r.Status, &r.CreatedAt, &r.PublishedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}
func (r *Repository) Create(ctx context.Context, v Release) (Release, error) {
	return create(ctx, r.db, v)
}

type querier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func create(ctx context.Context, db querier, v Release) (Release, error) {
	row := db.QueryRow(ctx, `INSERT INTO public.client_releases (id,version,platform,architecture,filename,sha256,size_bytes,notes,status,published_at)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,'published',now()) ON CONFLICT (version,platform,architecture) DO NOTHING RETURNING `+columns,
		v.ID, v.Version, v.Platform, v.Architecture, v.Filename, v.SHA256, v.Size, v.Notes)
	result, err := scan(row)
	if errors.Is(err, ErrNotFound) {
		return result, ErrConflict
	}
	return result, err
}

// BlobLock serializes changes to a content-addressed file across API instances.
func (r *Repository) blobLock(ctx context.Context, hash string, fn func(pgx.Tx) error) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", "client-release:"+hash); err != nil {
		return err
	}
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func deleteRelease(ctx context.Context, tx pgx.Tx, id, hash string) error {
	tag, err := tx.Exec(ctx, "DELETE FROM public.client_releases WHERE id::text=$1 AND sha256=$2", id, hash)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func blobReferenced(ctx context.Context, tx pgx.Tx, hash string) (bool, error) {
	var referenced bool
	err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM public.client_releases WHERE sha256=$1)", hash).Scan(&referenced)
	return referenced, err
}
func (r *Repository) List(ctx context.Context, public bool) ([]Release, error) {
	q := "SELECT " + columns + " FROM public.client_releases"
	if public {
		q += " WHERE status='published'"
	}
	rows, err := r.db.Query(ctx, q+" ORDER BY published_at DESC NULLS LAST,created_at DESC LIMIT 200")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Release{}
	for rows.Next() {
		v, e := scan(rows)
		if e != nil {
			return nil, e
		}
		result = append(result, v)
	}
	return result, rows.Err()
}
func (r *Repository) Public(ctx context.Context, id string) (Release, error) {
	return scan(r.db.QueryRow(ctx, "SELECT "+columns+" FROM public.client_releases WHERE id::text=$1 AND status='published'", id))
}
func (r *Repository) Get(ctx context.Context, id string) (Release, error) {
	return scan(r.db.QueryRow(ctx, "SELECT "+columns+" FROM public.client_releases WHERE id::text=$1", id))
}
func (r *Repository) SetStatus(ctx context.Context, id, status string) (Release, error) {
	return scan(r.db.QueryRow(ctx, `UPDATE public.client_releases SET status=$2,
 published_at=CASE WHEN $2='published' THEN now() ELSE published_at END
 WHERE id::text=$1 RETURNING `+columns, id, status))
}
