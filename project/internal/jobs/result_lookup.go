package jobs

import (
	"context"
	"reflect"
	"strings"

	"github.com/jackc/pgx/v5"
)

// ResultRowQuerier is the minimum read-only database surface required to look
// up a result. A pgxpool.Pool satisfies it; callers may also use a test stub.
type ResultRowQuerier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

// ResultLookup reads an unexpired result reference for one authenticated owner.
// It does not expose the reference through a public HTTP projection or route.
// The downloader independently validates the result URL against its registry.
type ResultLookup struct {
	repository resultRepository
}

func NewResultLookup(db ResultRowQuerier) *ResultLookup {
	return &ResultLookup{repository: resultRepository{q: db}}
}

const resultLookupSQL = `SELECT j.result_reference
FROM public.generation_jobs j
WHERE j.id=$1::uuid AND j.user_id=$2::uuid
AND j.status='succeeded'
AND j.capability IN ('image_generation','image_edit','video_generation')
AND j.result_reference IS NOT NULL AND btrim(j.result_reference)<>''
AND j.result_expires_at > clock_timestamp()`

// MediaResult is lookup metadata, not a reviewed media.Contract. In
// particular, PublicModelID may be used to select a contract only after it is
// bound to a trusted registry's public ID AND the capability's endpoint matches
// that reviewed contract. A database value alone never establishes review.
type MediaResult struct {
	Reference     string
	PublicModelID string
	Capability    string
}

const resultLookupMediaSQL = `SELECT j.result_reference,o.public_model_id,j.capability
FROM public.generation_jobs j
JOIN public.model_offerings o ON o.id=j.offering_id
WHERE j.id=$1::uuid AND j.user_id=$2::uuid
AND j.status='succeeded'
AND j.capability IN ('image_generation','image_edit','video_generation')
AND j.result_reference IS NOT NULL AND btrim(j.result_reference)<>''
AND j.result_expires_at > clock_timestamp()`

// LookupMedia retrieves a media result and its offering metadata in one
// owner-scoped query. userID MUST be the authenticated server-side identity.
// Missing, denied, expired, malformed and database failures look identical.
// Consumers must bind PublicModelID to a trusted reviewed media registry and
// verify Capability matches that contract's endpoint before downloading.
func (r *ResultLookup) LookupMedia(ctx context.Context, userID, jobID string) (MediaResult, error) {
	if !validID(userID) || !validID(jobID) {
		return MediaResult{}, ErrInvalid
	}
	if ctx == nil || r == nil || nilResultDB(r.repository.q) {
		return MediaResult{}, ErrNotFound
	}
	row := r.repository.lookupMedia(ctx, jobID, userID)
	if row == nil {
		return MediaResult{}, ErrNotFound
	}
	var result MediaResult
	if err := row.Scan(&result.Reference, &result.PublicModelID, &result.Capability); err != nil ||
		strings.TrimSpace(result.Reference) == "" || strings.TrimSpace(result.PublicModelID) == "" ||
		!mediaCapability(result.Capability) {
		return MediaResult{}, ErrNotFound
	}
	return result, nil
}

func mediaCapability(capability string) bool {
	switch capability {
	case "image_generation", "image_edit", "video_generation":
		return true
	}
	return false
}

// Lookup returns the persisted URL only after the database checks ownership,
// successful media generation and the platform retrieval deadline against its own clock.
// userID MUST come from authenticated server-side identity, not request input.
// Missing, denied, expired and database failures are indistinguishable to a
// caller. Invalid IDs are rejected before the database is touched.
func (r *ResultLookup) Lookup(ctx context.Context, userID, jobID string) (string, error) {
	if !validID(userID) || !validID(jobID) {
		return "", ErrInvalid
	}
	if ctx == nil || r == nil || nilResultDB(r.repository.q) {
		return "", ErrNotFound
	}
	var reference string
	row := r.repository.lookup(ctx, jobID, userID)
	if row == nil {
		return "", ErrNotFound
	}
	if err := row.Scan(&reference); err != nil || strings.TrimSpace(reference) == "" {
		return "", ErrNotFound
	}
	return reference, nil
}

// ForUser binds an authenticated identity and a job ID into the callback
// shape required by media.Downloader.ResultLookup. Do not bind an identity
// asserted by the client.
func (r *ResultLookup) ForUser(userID, jobID string) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) { return r.Lookup(ctx, userID, jobID) }
}

func nilResultDB(db ResultRowQuerier) bool {
	if db == nil {
		return true
	}
	v := reflect.ValueOf(db)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	}
	return false
}
