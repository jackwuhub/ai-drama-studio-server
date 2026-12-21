package httpapi

import (
	"context"
	"errors"

	"ai-drama-studio-server/internal/models"
	"github.com/jackc/pgx/v5"
)

func (p *DraftImageProbe) reserve(ctx context.Context, id, version, operator, key string) (bool, error) {
	tag, err := p.DB.Exec(ctx, `INSERT INTO public.draft_image_probe_attempts(offering_id,price_version_id,operator_id,attempt_key,status)
    SELECT o.id,p.id,$3,$4,'running' FROM public.model_offerings o JOIN public.price_versions p ON p.offering_id=o.id
    WHERE o.id=$1 AND p.id=$2 AND p.retired_at IS NULL AND p.version_no IS NOT NULL AND o.status IN ('draft','unpublished')
    ON CONFLICT DO NOTHING`, id, version, operator, key)
	return tag.RowsAffected() == 1, err
}

func (p *DraftImageProbe) finish(ctx context.Context, id, key string, receipt draftProbeReceipt) error {
	tag, err := p.DB.Exec(ctx, `UPDATE public.draft_image_probe_attempts SET status=$3,request_id=NULLIF($4,''),test_id=NULLIF($5,'')::uuid,updated_at=clock_timestamp()
    WHERE offering_id=$1 AND attempt_key=$2 AND status='running'`, id, key, receipt.Status, receipt.RequestID, receipt.TestID)
	if err != nil || tag.RowsAffected() != 1 {
		return models.ErrCatalogStorage
	}
	return nil
}

func (p *DraftImageProbe) noteRequest(ctx context.Context, id, key, requestID string) error {
	tag, err := p.DB.Exec(ctx, `UPDATE public.draft_image_probe_attempts SET request_id=$3,updated_at=clock_timestamp()
    WHERE offering_id=$1 AND attempt_key=$2 AND status='running' AND (request_id IS NULL OR request_id=$3)`, id, key, requestID)
	if err != nil || tag.RowsAffected() != 1 {
		return models.ErrCatalogStorage
	}
	return nil
}

func (p *DraftImageProbe) lookup(ctx context.Context, id, key string) (r draftProbeReceipt, err error) {
	err = p.DB.QueryRow(ctx, `SELECT CASE WHEN status='running' AND created_at<clock_timestamp()-interval '2 minutes' THEN 'unknown' ELSE status END,
    COALESCE(test_id::text,''), COALESCE(request_id,'') FROM public.draft_image_probe_attempts WHERE offering_id=$1 AND attempt_key=$2`, id, key).Scan(&r.Status, &r.TestID, &r.RequestID)
	if errors.Is(err, pgx.ErrNoRows) {
		err = models.ErrCatalogNotFound
	} else if err != nil {
		err = models.ErrCatalogStorage
	}
	return
}

func (p *DraftImageProbe) existingAttempt(ctx context.Context, id, version string) (*draftProbeExisting, error) {
	if p == nil || p.DB == nil {
		return nil, nil
	}
	var a draftProbeExisting
	err := p.DB.QueryRow(ctx, `SELECT attempt_key,price_version_id::text,
    CASE WHEN status='running' AND created_at<clock_timestamp()-interval '2 minutes' THEN 'unknown' ELSE status END,
    COALESCE(test_id::text,''), COALESCE(request_id,'') FROM public.draft_image_probe_attempts
    WHERE offering_id=$1 AND (price_version_id=$2 OR status IN ('running','unknown','needs_review'))
    ORDER BY (status IN ('running','unknown','needs_review')) DESC,created_at DESC LIMIT 1`, id, version).
		Scan(&a.Key, &a.PriceVersionID, &a.Receipt.Status, &a.Receipt.TestID, &a.Receipt.RequestID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, models.ErrCatalogStorage
	}
	return &a, nil
}
