package clientreleases

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrNotFound = errors.New("client release not found")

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

type querier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func replace(ctx context.Context, tx pgx.Tx, v Release, retired *string) (Release, error) {
	// Serialize replacements for an architecture even when its first slot is empty.
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", "client-release-slot:"+v.Platform+":"+v.Architecture); err != nil {
		return Release{}, err
	}
	old, err := scan(tx.QueryRow(ctx, "SELECT "+columns+" FROM public.client_releases WHERE platform=$1 AND architecture=$2 FOR UPDATE", v.Platform, v.Architecture))
	if err != nil && !errors.Is(err, ErrNotFound) {
		return Release{}, err
	}
	if v.Version == "" {
		v.Version, err = NextVersion(old.Version)
		if err != nil {
			return Release{}, err
		}
	}
	if old.ID != "" {
		cmp, err := compareVersions(v.Version, old.Version)
		if err != nil {
			return Release{}, err
		}
		if cmp <= 0 {
			return Release{}, ErrVersionNotHigher
		}
	}
	if old.ID != "" {
		*retired = old.SHA256
		if _, err := tx.Exec(ctx, "INSERT INTO public.client_release_retired_blobs (sha256) VALUES ($1) ON CONFLICT DO NOTHING", old.SHA256); err != nil {
			return Release{}, err
		}
	}
	return scan(tx.QueryRow(ctx, `INSERT INTO public.client_releases
 (id,version,platform,architecture,filename,sha256,size_bytes,notes,status,published_at)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,'published',now())
 ON CONFLICT (platform,architecture) DO UPDATE SET id=EXCLUDED.id,version=EXCLUDED.version,
 filename=EXCLUDED.filename,sha256=EXCLUDED.sha256,size_bytes=EXCLUDED.size_bytes,notes=EXCLUDED.notes,
 status='published',created_at=now(),published_at=now() RETURNING `+columns,
		v.ID, v.Version, v.Platform, v.Architecture, v.Filename, v.SHA256, v.Size, v.Notes))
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
	_, err = tx.Exec(ctx, "INSERT INTO public.client_release_retired_blobs (sha256) VALUES ($1) ON CONFLICT DO NOTHING", hash)
	return err
}

func blobReferenced(ctx context.Context, tx pgx.Tx, hash string) (bool, error) {
	var referenced bool
	err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM public.client_releases WHERE sha256=$1)", hash).Scan(&referenced)
	return referenced, err
}

func (r *Repository) retiredHashes(ctx context.Context) ([]string, error) {
	rows, err := r.db.Query(ctx, "SELECT sha256 FROM public.client_release_retired_blobs ORDER BY sha256 LIMIT 128")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var hashes []string
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			return nil, err
		}
		hashes = append(hashes, hash)
	}
	return hashes, rows.Err()
}

func removeRetiredHash(ctx context.Context, tx pgx.Tx, hash string) error {
	_, err := tx.Exec(ctx, "DELETE FROM public.client_release_retired_blobs WHERE sha256=$1", hash)
	return err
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
func (r *Repository) Current(ctx context.Context, platform, architecture string) (Release, error) {
	if platform != "windows" || (architecture != "amd64" && architecture != "arm64") {
		return Release{}, ErrInvalid
	}
	return scan(r.db.QueryRow(ctx, "SELECT "+columns+" FROM public.client_releases WHERE platform=$1 AND architecture=$2 AND status='published'", platform, architecture))
}
func (r *Repository) Get(ctx context.Context, id string) (Release, error) {
	return scan(r.db.QueryRow(ctx, "SELECT "+columns+" FROM public.client_releases WHERE id::text=$1", id))
}
