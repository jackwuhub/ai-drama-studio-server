package aicostcatalog

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Snapshot carries only the presentation data from the most recent successful
// observation. A zero ObservedAt means no success exists for this credential.
type Snapshot struct {
	Catalog    []byte `json:"-"` // transient validated response for local observers
	ObservedAt time.Time
	Candidates []Candidate
}

type Snapshots struct {
	pool          *pgxpool.Pool
	credentialRef string
}

// NewSnapshots binds reads and writes to the configured server credential.
// No request parameter can change this scope.
func NewSnapshots(pool *pgxpool.Pool, credentialRef string) *Snapshots {
	return &Snapshots{pool: pool, credentialRef: credentialRef}
}

func (s *Snapshots) Latest(ctx context.Context) (Snapshot, error) {
	out := Snapshot{Candidates: []Candidate{}}
	err := s.pool.QueryRow(ctx, `SELECT observed_at, candidates
		FROM public.aicost_candidate_snapshots WHERE credential_ref=$1`, s.credentialRef).
		Scan(&out.ObservedAt, &out.Candidates)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	return out, err
}

func (s *Snapshots) save(ctx context.Context, snapshot Snapshot) error {
	// An older attempt can finish after a newer one if two API processes
	// overlap during restart. It must not roll the newer observation back.
	_, err := s.pool.Exec(ctx, `INSERT INTO public.aicost_candidate_snapshots
		AS current (credential_ref, observed_at, candidates) VALUES ($1, $2, $3)
		ON CONFLICT (credential_ref) DO UPDATE
		SET observed_at=excluded.observed_at, candidates=excluded.candidates
		WHERE current.observed_at < excluded.observed_at`,
		s.credentialRef, snapshot.ObservedAt, snapshot.Candidates)
	return err
}
