package skills

import (
	"context"
	"regexp"

	"github.com/jackc/pgx/v5"
)

var snapshotUUID = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)
var snapshotDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

const lockSnapshotJobSQL = `SELECT j.id,o.public_model_id,j.capability
 FROM public.generation_jobs j JOIN public.model_offerings o ON o.id=j.offering_id
 WHERE j.id=$1::uuid AND j.user_id=$2::uuid AND j.status='reserved'
 AND NOT EXISTS (SELECT 1 FROM public.job_skill_snapshots existing WHERE existing.job_id=j.id)
 FOR UPDATE OF j`
const snapshotRevisionSQL = `SELECT r.content_sha256 FROM public.skill_revisions r JOIN public.skills s ON s.id=r.skill_id
 WHERE r.skill_id=$1::uuid AND r.revision_no=$2 AND s.current_revision=r.revision_no AND s.status='published'
 AND s.category=$3 AND jsonb_typeof(s.applicable_models)='array'
 AND (s.applicable_models='[]'::jsonb OR s.applicable_models ? $4)
 AND jsonb_typeof(s.applicable_capabilities)='array'
 AND (s.applicable_capabilities='[]'::jsonb OR s.applicable_capabilities ? $5)
 FOR SHARE OF s`
const insertSnapshotSQL = `INSERT INTO public.job_skill_snapshots(job_id,sequence_no,skill_id,revision_no,content_sha256,applied_content,routing_reason)
 VALUES ($1::uuid,$2,$3::uuid,$4,$5,$6,$7) RETURNING sequence_no`

func lockSnapshotJob(ctx context.Context, tx SnapshotTx, jobID, ownerID string) (string, string, error) {
	var existing string
	var modelID, capability string
	if err := tx.QueryRow(ctx, lockSnapshotJobSQL, jobID, ownerID).Scan(&existing, &modelID, &capability); err != nil || existing == "" || modelID == "" || capability == "" {
		return "", "", ErrSnapshot
	}
	return modelID, capability, nil
}

func snapshotRevisionDigest(ctx context.Context, tx SnapshotTx, item SkillSnapshot, modelID, capability string, digest *string) error {
	return tx.QueryRow(ctx, snapshotRevisionSQL, item.ID, item.Revision, item.Category, modelID, capability).Scan(digest)
}

func insertSnapshot(ctx context.Context, tx SnapshotTx, jobID string, sequence int, item SkillSnapshot) error {
	var stored int
	if err := tx.QueryRow(ctx, insertSnapshotSQL, jobID, sequence, item.ID, item.Revision, item.SHA256, item.Markdown, "tag-match").Scan(&stored); err != nil {
		return err
	}
	if stored != sequence {
		return ErrSnapshot
	}
	return nil
}

var _ SnapshotTx = (pgx.Tx)(nil)
