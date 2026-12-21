package skills

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
)

var ErrSnapshot = errors.New("invalid or stale skill snapshot")

// SnapshotTx is the caller-owned transaction used by the future generation
// admission service. This method never commits, starts a job or calls upstream.
// Reserve the job and wallet in the SAME transaction before invoking it.
type SnapshotTx interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

// SaveSnapshotsTx fixes the exact selected current revisions and Markdown into
// an existing, owner-scoped reserved job. A changed/unpublished revision fails
// before any insert; the caller must roll back the entire admission transaction
// on EVERY error. No private text or digest is returned through an HTTP DTO.
func SaveSnapshotsTx(ctx context.Context, tx SnapshotTx, jobID, ownerID string, items []SkillSnapshot) error {
	if ctx == nil || tx == nil || !snapshotUUID.MatchString(jobID) || !snapshotUUID.MatchString(ownerID) || len(items) > maxPromptSkills {
		return ErrSnapshot
	}
	offeringID, capability, err := lockSnapshotJob(ctx, tx, jobID, ownerID)
	if err != nil {
		return ErrSnapshot
	}
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		if !snapshotUUID.MatchString(item.ID) || seen[item.ID] || item.Revision < 1 || item.Status != "published" ||
			strings.TrimSpace(item.Markdown) == "" || len(item.Markdown) > maxPromptBytes ||
			!snapshotDigest.MatchString(item.SHA256) || contentHash(item.Markdown) != item.SHA256 {
			return ErrSnapshot
		}
		seen[item.ID] = true
		var digest string
		if err := snapshotRevisionDigest(ctx, tx, item, offeringID, capability, &digest); err != nil || digest != item.SHA256 {
			return ErrSnapshot
		}
	}
	for i, item := range items {
		if err := insertSnapshot(ctx, tx, jobID, i+1, item); err != nil {
			return err
		}
	}
	return nil
}
