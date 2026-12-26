package generation

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
)

type replayRecord struct {
	JobID, ReservationID, CallID string
	RequestFingerprint           string
	QuoteID, KeyID               string
	ParametersMatch              bool
	OfferingMatches              bool
}

type repository struct{ tx pgx.Tx }

func (r repository) lockUser(ctx context.Context, userID string) error {
	var active bool
	err := r.tx.QueryRow(ctx, `SELECT status='active' FROM public.users WHERE id=$1 FOR NO KEY UPDATE`, userID).Scan(&active)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !active {
		return ErrAdmission
	}
	return err
}

// Shared user locks exclude settlement and other exclusive accounting writers.
// An idempotency lock serializes retries of the same intent across API nodes.
func (r repository) lockParallelTextUser(ctx context.Context, userID, idempotencyKey string) error {
	var active bool
	err := r.tx.QueryRow(ctx, `SELECT status='active' FROM public.users WHERE id=$1 FOR SHARE`, userID).Scan(&active)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !active {
		return ErrAdmission
	}
	if err != nil {
		return err
	}
	_, err = r.tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('generation-admission:' || $1::text || ':' || $2::text, 0))`, userID, idempotencyKey)
	return err
}

func (r repository) lockUnlimitedKey(ctx context.Context, keyID, userID string) error {
	var unlimited bool
	err := r.tx.QueryRow(ctx, `SELECT points_limit IS NULL FROM public.api_keys WHERE id=$1 AND user_id=$2 FOR SHARE`, keyID, userID).Scan(&unlimited)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrAdmission
	}
	if err != nil {
		return err
	}
	if !unlimited {
		return errSerialAdmission
	}
	return nil
}

func (r repository) findReplay(ctx context.Context, req ReserveRequest) (replayRecord, error) {
	return r.findReplayForOffering(ctx, req, "")
}

func (r repository) findReplayForOffering(ctx context.Context, req ReserveRequest, offeringID string) (replayRecord, error) {
	var record replayRecord
	projection := `SELECT j.id::text,COALESCE(j.reservation_id::text,''),COALESCE(c.id::text,''),j.request_fingerprint,
		COALESCE(j.quote_id::text,''),COALESCE(j.api_key_id::text,''),j.validated_parameters=$3::jsonb`
	args := []any{req.UserID, req.IdempotencyKey, req.RequestParameters}
	dest := []any{&record.JobID, &record.ReservationID, &record.CallID, &record.RequestFingerprint, &record.QuoteID, &record.KeyID, &record.ParametersMatch}
	if offeringID != "" {
		projection += `,j.offering_id=($4::text)::uuid`
		args = append(args, offeringID)
		dest = append(dest, &record.OfferingMatches)
	}
	err := r.tx.QueryRow(ctx, projection+`
		FROM public.generation_jobs j LEFT JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
		WHERE j.user_id=$1 AND j.idempotency_key=$2 FOR UPDATE OF j`, args...).Scan(dest...)
	return record, err
}

type reservationQuote struct {
	pricing.Quote
	consumed bool
}

func (r repository) lockQuote(ctx context.Context, req ReserveRequest) (reservationQuote, error) {
	var q reservationQuote
	var quoted, maximum string
	err := r.tx.QueryRow(ctx, `SELECT offering_id::text,COALESCE(price_version_id::text,to_jsonb(quotes)->'model_quote_snapshot'->>'config_token',''),quoted_points::text,max_points::text,
		expires_at,consumed_at IS NOT NULL FROM public.quotes
		WHERE id=$1 AND user_id=$2 AND api_key_id IS NOT DISTINCT FROM NULLIF($3,'')::uuid FOR UPDATE`,
		req.QuoteID, req.UserID, req.KeyID).Scan(&q.OfferingID, &q.VersionID, &quoted, &maximum, &q.ExpiresAt, &q.consumed)
	if errors.Is(err, pgx.ErrNoRows) {
		return q, ErrAdmission
	}
	if err != nil {
		return q, err
	}
	q.QuotedPoints, err = wallet.ParseAmount(quoted)
	if err != nil {
		return q, ErrQuoteEvidence
	}
	q.MaxPoints, err = wallet.ParseAmount(maximum)
	if err != nil {
		return q, ErrQuoteEvidence
	}
	return q, nil
}

func (r repository) lockOffering(ctx context.Context, offeringID string) (capability string, err error) {
	err = r.tx.QueryRow(ctx, `SELECT capability FROM public.model_offerings
		WHERE id=$1 AND status='published' FOR UPDATE`, offeringID).Scan(&capability)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrAdmission
	}
	return
}

// Internal tooling may still address an offering by its frozen compatibility
// key. This helper does not resolve API call names or establish eligibility.
func internalOfferingID(ctx context.Context, tx pgx.Tx, modelID string) (string, error) {
	if storeUUID.MatchString(modelID) {
		return modelID, nil
	}
	var id string
	err := tx.QueryRow(ctx, `SELECT COALESCE(public.offering_id_for_legacy_model_key($1)::text,'')`, modelID).Scan(&id)
	return id, err
}

func (r repository) admissionTime(ctx context.Context, userID string) (time.Time, error) {
	var now time.Time
	err := r.tx.QueryRow(ctx, `SELECT t.now FROM public.user_activation_entitlements e
		CROSS JOIN (SELECT clock_timestamp() AS now) t
		WHERE e.user_id=$1 AND e.continuous_expires_at>t.now FOR SHARE OF e`, userID).Scan(&now)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrAdmission
	}
	return now, err
}

// Platform Keys have their own active-account, model access and budget checks.
// Use database time for price/quote eligibility without a membership gate.
func (r repository) generationAdmissionTime(ctx context.Context, userID, keyID string) (time.Time, error) {
	if keyID == "" {
		return r.admissionTime(ctx, userID)
	}
	var now time.Time
	err := r.tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now)
	return now, err
}

// A zero-priced media request requires an existing wallet without a hold.
func (r repository) requireMediaWalletFunds(ctx context.Context, userID string, minimum wallet.Amount) error {
	if minimum.Sign() != 0 {
		return r.requireWalletFunds(ctx, userID, minimum)
	}
	var exists bool
	err := r.tx.QueryRow(ctx, `SELECT true FROM public.wallets WHERE user_id=$1 FOR UPDATE`, userID).Scan(&exists)
	if errors.Is(err, pgx.ErrNoRows) {
		return wallet.ErrInsufficientPoints
	}
	return err
}

func (r repository) requireWalletFunds(ctx context.Context, userID string, minimum wallet.Amount) error {
	var funded bool
	err := r.tx.QueryRow(ctx, `SELECT available_points>0 AND available_points >= $2::text::numeric
		FROM public.wallets WHERE user_id=$1 FOR UPDATE`, userID, minimum.String()).Scan(&funded)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !funded) {
		return wallet.ErrInsufficientPoints
	}
	return err
}

// A no-hold request only needs to verify the balance. Shared locks still
// exclude wallet updates until the intent has been committed.
func (r repository) requireSharedWalletFunds(ctx context.Context, userID string, minimum wallet.Amount) error {
	var funded bool
	err := r.tx.QueryRow(ctx, `SELECT available_points>0 AND available_points >= $2::text::numeric
		FROM public.wallets WHERE user_id=$1 FOR SHARE`, userID, minimum.String()).Scan(&funded)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !funded {
		return wallet.ErrInsufficientPoints
	}
	return err
}

type quoteUsage struct {
	Requests      uint64 `json:"requests"`
	Images        uint64 `json:"images"`
	Seconds       uint64 `json:"seconds"`
	UncachedInput uint64 `json:"uncached_input"`
	Output        uint64 `json:"output"`
	CacheRead     uint64 `json:"cache_read"`
	CacheWrite    uint64 `json:"cache_write"`
}

func (r repository) readUsage(ctx context.Context, quoteID string, contract pricing.Contract, rule []byte, in *QuoteEvidenceInput) error {
	provenance := `e.usage_source='reviewed_contract'
		AND e.publication_review_id=$2::uuid AND e.source_reference='publication-review:'||($2::uuid)::text`
	if contract.Configured {
		provenance = `e.usage_source='activation_contract'
		AND e.activation_id=$2::uuid AND e.publication_review_id IS NULL AND e.source_reference='model-activation:'||($2::uuid)::text`
	}
	var expected, maximum []byte
	var err error
	if contract.CurrentConfiguration {
		err = r.tx.QueryRow(ctx, `SELECT model_quote_snapshot->'expected_usage',model_quote_snapshot->'maximum_usage',
		  q.validated_parameters,q.model_quote_snapshot->>'parameters_fingerprint' FROM public.quotes q
		  LEFT JOIN public.price_versions p ON p.offering_id=q.offering_id AND p.id=q.price_version_id
		  WHERE q.id=$1 AND q.evidence_eligible
		  AND q.model_quote_snapshot->>'config_token'=$2
		  AND COALESCE(q.model_quote_snapshot->'pricing_rule',p.pricing_rule)=$3::jsonb`,
			quoteID, contract.ID, rule).Scan(&expected, &maximum, &in.StoredParameters, &in.StoredFingerprint)
	} else {
		err = r.tx.QueryRow(ctx, `SELECT e.expected_usage,e.maximum_usage,e.validated_parameters_snapshot,e.parameters_fingerprint
		FROM public.quotes q JOIN public.quote_usage_evidence e ON e.quote_id=q.id
		JOIN public.quote_usage_evidence_epoch epoch ON epoch.singleton
		WHERE q.id=$1 AND q.evidence_eligible AND q.created_at>=epoch.installed_at
		AND e.verification_status='verified' AND `+provenance+`
		AND e.offering_id=q.offering_id AND e.price_version_id=q.price_version_id
		AND e.reviewed_pricing_rule=$3::jsonb AND e.validated_parameters_snapshot=q.validated_parameters`,
			quoteID, contract.ID, rule).Scan(&expected, &maximum, &in.StoredParameters, &in.StoredFingerprint)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrQuoteUsageUnavailable
	}
	if err != nil {
		return err
	}
	var expectedUsage, maxUsage quoteUsage
	if json.Unmarshal(expected, &expectedUsage) != nil || json.Unmarshal(maximum, &maxUsage) != nil {
		return ErrQuoteEvidence
	}
	in.StoredExpected = pricing.Usage(expectedUsage)
	in.StoredMaximum = pricing.Usage(maxUsage)
	in.Quote.Expected = in.StoredExpected
	in.Quote.Maximum = in.StoredMaximum
	return nil
}

type reviewedQuoteState struct{ QuoteEvidenceState }

func (s reviewedQuoteState) ReadQuoteEvidence(context.Context, string, string) (QuoteEvidenceState, error) {
	return s.QuoteEvidenceState, nil
}

func (r repository) verifyQuote(ctx context.Context, req ReserveRequest, q reservationQuote, now time.Time, postpay bool, activationID string) (QuoteEvidenceInput, error) {
	in := QuoteEvidenceInput{QuoteID: req.QuoteID, OfferingID: q.OfferingID, Quote: q.Quote,
		RequestParameters: req.RequestParameters, RequestFingerprint: req.RequestFingerprint, Now: now}
	contract, price, rule, err := models.ReadReservationQuoteModelByOffering(ctx, r.tx, q.OfferingID, now)
	if errors.Is(err, models.ErrReviewUnavailable) {
		return in, ErrQuoteEvidence
	}
	if err != nil {
		return in, err
	}
	if contract.Configured != (activationID != "") || (contract.Configured && contract.ID != activationID) {
		return in, ErrQuoteEvidence
	}
	// Snapshot-only quotes used the config token as the price ID in the
	// fingerprint. Verify those quotations against the exact historical format
	// without replacing the actual price selected for task admission.
	evidencePrice := price
	if contract.CurrentConfiguration && q.VersionID == contract.ID {
		evidencePrice.ID = contract.ID
	}
	in.Price = evidencePrice
	if err = r.readUsage(ctx, req.QuoteID, contract, rule, &in); err != nil {
		return in, err
	}
	if postpay {
		bounds, err := pricing.DeriveBounds(contract, evidencePrice, req.RequestParameters)
		if err != nil {
			return in, err
		}
		in.RequestFingerprint = bounds.Fingerprint
	}
	state := reviewedQuoteState{QuoteEvidenceState{PublicationStatus: "published", CurrentPrice: evidencePrice, Contract: contract, Consumed: q.consumed}}
	if err := VerifyQuoteEvidence(ctx, state, in); err != nil {
		return in, err
	}
	in.Price, in.contract = price, contract
	return in, nil
}

func (r repository) reservationIDs(ctx context.Context) (jobID, reservationID string, err error) {
	err = r.tx.QueryRow(ctx, `SELECT gen_random_uuid()::text,gen_random_uuid()::text`).Scan(&jobID, &reservationID)
	return
}

func (r repository) consumeQuote(ctx context.Context, req ReserveRequest, retiredAt time.Time) error {
	var retirement *time.Time
	if !retiredAt.IsZero() {
		retirement = &retiredAt
	}
	tag, err := r.tx.Exec(ctx, `WITH t AS (SELECT clock_timestamp() AS now)
		UPDATE public.quotes q SET consumed_at=t.now FROM t
		WHERE q.id=$1 AND q.consumed_at IS NULL AND q.expires_at>t.now
		AND ($2::timestamptz IS NULL OR $2>t.now)
		AND q.api_key_id IS NOT DISTINCT FROM NULLIF($3,'')::uuid
		AND (q.api_key_id IS NOT NULL OR EXISTS (SELECT 1 FROM public.user_activation_entitlements e
			WHERE e.user_id=q.user_id AND e.continuous_expires_at>t.now))`, req.QuoteID, retirement, req.KeyID)
	if err == nil && tag.RowsAffected() != 1 {
		return ErrAdmission
	}
	return err
}

func offeringDispatchCapability(capability string) string {
	if capability == "image_generation" || capability == "image_edit" {
		return `(capability=$2 OR (capability IN ('image_generation','image_edit') AND EXISTS (
			SELECT 1 FROM public.model_current_configurations c WHERE c.offering_id=model_offerings.id
			AND (c.execution_constraints->'platform_image_modes') ? $2)))`
	}
	return `capability=$2`
}

func (r repository) postpayOffering(ctx context.Context, modelID, capability string) (string, error) {
	var offeringID string
	predicate := `id=public.offering_id_for_legacy_model_key($1)`
	if storeUUID.MatchString(modelID) {
		predicate = `id=($1::text)::uuid`
	}
	err := r.tx.QueryRow(ctx, `SELECT id::text FROM public.model_offerings WHERE `+predicate+` AND `+offeringDispatchCapability(capability)+` AND status='published' FOR SHARE`, modelID, capability).Scan(&offeringID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrAdmission
	}
	return offeringID, err
}

func (r repository) lockAcceptedOffering(ctx context.Context, model models.AcceptedModel, capability string) error {
	var present int
	err := r.tx.QueryRow(ctx, `SELECT 1 FROM public.model_offerings
		WHERE id=($1::text)::uuid AND `+offeringDispatchCapability(capability)+` AND status='published' FOR SHARE`, model.OfferingID, capability).Scan(&present)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrAdmission
	}
	if err != nil {
		return err
	}
	return r.lockAcceptedCallName(ctx, model)
}

func (r repository) lockAcceptedCallName(ctx context.Context, model models.AcceptedModel) error {
	if model.CallName == "" {
		return nil
	}
	// FOR SHARE conflicts even with an UPDATE that only changes the name's
	// owner, unlike a key-share lock. Never follow a new binding after parse.
	var exists int
	err := r.tx.QueryRow(ctx, `SELECT 1 FROM public.model_public_call_names
		WHERE call_name=$1 AND offering_id=($2::text)::uuid FOR SHARE`, model.CallName, model.OfferingID).Scan(&exists)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrStoreConflict
	}
	return err
}

// ErrPriorUsagePending is retained for protocol error compatibility.
var ErrPriorUsagePending = errors.New("previous usage is still awaiting reconciliation")

func (r repository) checkKeyLiabilities(ctx context.Context, keyID, userID, offeringID, maximum string, activationAvailable bool) error {
	// Configuration changes take an exclusive lock on this key before editing
	// the allowlist. Lock in a separate statement so a READ COMMITTED check
	// after waiting for an edit gets a fresh snapshot of the allowlist rows.
	var locked int
	err := r.tx.QueryRow(ctx, `SELECT 1 FROM public.api_keys WHERE id=$1 AND user_id=$2 FOR SHARE`, keyID, userID).Scan(&locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrAdmission
	}
	if err != nil {
		return err
	}
	// Admission and settlement serialize accounting changes, not generation.
	// Prior task states and unknown costs do not veto independent requests.
	// Keep real holds and known liabilities in finite Key budget calculations;
	// settlement still enforces the finite budget against the actual bill.
	activationJoin, ceilings := "", "q.max_points,r.max_points"
	if activationAvailable {
		activationJoin = `LEFT JOIN public.model_activation_contracts ac ON ac.id=c.dispatch_activation_id`
		ceilings += ",ac.max_points"
	}
	ceilings += ",((to_jsonb(j)->'model_billing_snapshot')->>'max_points')::numeric"
	var fits bool
	err = r.tx.QueryRow(ctx, `SELECT CASE WHEN NULLIF($4,'') IS NULL
		THEN (k.points_limit IS NULL OR k.consumed_points+k.reserved_points+liabilities.points<k.points_limit)
		ELSE (k.points_limit IS NULL OR k.consumed_points+k.reserved_points+NULLIF($4,'')::numeric+liabilities.points<=k.points_limit) END
		FROM public.api_keys k
		CROSS JOIN LATERAL (SELECT COALESCE(SUM(GREATEST(CASE WHEN `+dispatchStatementPricedSQL+` OR
			(j.capability IN ('image_generation','image_edit','video_generation') AND j.reserved_points>0) THEN j.reserved_points END, COALESCE(j.due_points, CASE
			WHEN `+dispatchStatementPricedSQL+` OR (j.capability IN ('image_generation','image_edit','video_generation') AND j.reserved_points>0) THEN NULL
			WHEN j.capability='video_generation' AND j.quoted_points=0
			 AND c.dispatch_constraints #>> '{quote_contract,optional_seconds}'='true'
			 AND NOT (COALESCE(j.validated_parameters,'{}'::jsonb) ?| ARRAY['count','duration','seconds']) THEN NULL
			ELSE COALESCE(`+ceilings+`) END))),0) AS points
			FROM public.generation_jobs j
			LEFT JOIN public.quotes q ON q.id=j.quote_id
			JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
			LEFT JOIN public.model_publication_reviews r ON r.id=c.dispatch_review_id
			`+activationJoin+`
			WHERE k.points_limit IS NOT NULL AND j.api_key_id=k.id AND j.reservation_id IS NULL
			AND (j.status IN ('submitting','running','submit_unknown','settlement_pending') OR (j.status='failed' AND (j.due_points IS NOT NULL OR j.error_code='DELIVERY_DEADLINE_EXCEEDED')))
			AND NOT EXISTS (SELECT 1 FROM public.wallet_ledger l WHERE l.entry_type='generation_charge' AND l.source_id=j.id)) liabilities
		WHERE k.id=$1 AND k.user_id=$2 AND k.status='active'
		AND `+apikey.ModelAccessPredicateSQL("$3::uuid")+`
		AND (k.expires_at IS NULL OR k.expires_at>clock_timestamp())`, keyID, userID, offeringID, maximum).Scan(&fits)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrAdmission
	}
	if err == nil && !fits {
		return apikey.ErrLimit
	}
	return err
}

const legacyPinnedSpec = `COALESCE(to_jsonb(p)->>'verified_channel_scope'=review.credential_scope
	AND p.upstream_reference->>'snapshot_id'=review.source_snapshot_id::text
	AND p.upstream_reference->>'model_id'=review.upstream_model_id,false)`

const legacyExecutionSpec = `CASE WHEN ` + legacyPinnedSpec + ` THEN p.upstream_reference->'upstream_spec'
	ELSE review.execution_spec END`

func (r repository) postpayTarget(ctx context.Context, req PostpayRequest, job *PostpayJob, now time.Time, maximum *string) error {
	err := r.tx.QueryRow(ctx, `WITH eligible AS (`+models.EligibilitySQL+`)
		SELECT review.upstream_model_id,review.id::text,review.credential_scope,review.reviewed_constraints,review.max_points::text,
		`+legacyExecutionSpec+`,p.upstream_reference
		FROM eligible JOIN public.model_publication_reviews review ON review.offering_id::text=eligible.id
		JOIN public.price_versions p ON p.id=review.price_version_id
		WHERE review.price_version_id=$2 AND review.offering_id=($3::text)::uuid
		AND review.reviewed_endpoint_type=$4
		AND review.id=(SELECT latest.id FROM public.model_publication_reviews latest
		WHERE latest.offering_id=review.offering_id ORDER BY latest.reviewed_at DESC,latest.id DESC LIMIT 1)`,
		now, job.Price.ID, job.Price.OfferingID, req.Endpoint).
		Scan(&job.UpstreamModel, &job.reviewID, &job.CredentialScope, &job.constraints, maximum, &job.catalogModel, &job.priceSource)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && (len(job.catalogModel) == 0 || job.CredentialScope == "" ||
		(req.CredentialScope != "" && req.CredentialScope != job.CredentialScope)) {
		return ErrAdmission
	}
	return err
}

func (r repository) insertPostpayIntent(ctx context.Context, req PostpayRequest, job *PostpayJob, quoted string, hold wallet.Amount) error {
	if job.currentConfig {
		priceID := job.Price.ID
		if priceID == job.activationID {
			priceID = ""
		}
		// Insert the job and its first dispatch in one round trip. The CTE
		// preserves the same transaction and returns both generated IDs.
		query := `WITH inserted AS (INSERT INTO public.generation_jobs
			(id,user_id,api_key_id,quote_id,offering_id,price_version_id,model_billing_snapshot,capability,status,idempotency_key,request_fingerprint,validated_parameters,quoted_points,reserved_points)
			SELECT gen_random_uuid(),$1,NULLIF($2,'')::uuid,NULLIF($3,'')::uuid,c.offering_id,NULLIF($12,'')::uuid,
			       jsonb_build_object('config_token',c.config_token,'max_points',c.max_points) ||
			       CASE WHEN NULLIF($12,'') IS NOT NULL
			           AND EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=77) THEN '{}'::jsonb
			       ELSE jsonb_build_object('billing_unit',c.billing_unit,'pricing_rule',c.pricing_rule,
			                               'upstream_reference',c.upstream_reference) END,
			       $6,'submitting',$7,$8,$9,$10::text::numeric,$11::text::numeric
			FROM public.model_current_configurations c WHERE c.offering_id=$4 AND c.config_token=$5 RETURNING id)
			INSERT INTO public.upstream_calls
			(id,job_id,sequence_no,credential_scope,upstream_model_id,status,request_fingerprint,dispatch_constraints,dispatch_pricing`
		args := []any{req.UserID, req.KeyID, req.QuoteID, job.Price.OfferingID, job.activationID, req.Capability, req.IdempotencyKey, req.RequestFingerprint, req.RequestParameters, quoted, hold.String(), priceID,
			job.CredentialScope, job.UpstreamModel, req.RequestFingerprint, job.constraints, job.catalogModel}
		values := ` SELECT gen_random_uuid(),id,1,$13,$14,'submitting',$15,$16,$17`
		if job.CredentialScope == models.XiaoxiaoCatalogScope {
			query += `,provider`
			values += `,'xiaoxiao'`
			if job.xiaoxiaoTerms != nil {
				query += `,xiaoxiao_statement_quota_per_cny`
				values += `,$18`
				args = append(args, int64(job.xiaoxiaoTerms.QuotaPerCNY))
			}
		}
		query += `)` + values + ` FROM inserted RETURNING job_id::text,id::text`
		return r.tx.QueryRow(ctx, query, args...).Scan(&job.JobID, &job.CallID)
	}
	if err := r.tx.QueryRow(ctx, `INSERT INTO public.generation_jobs
		(id,user_id,api_key_id,quote_id,offering_id,price_version_id,capability,status,idempotency_key,request_fingerprint,validated_parameters,quoted_points,reserved_points)
		VALUES (gen_random_uuid(),$1,NULLIF($2,'')::uuid,NULLIF($3,'')::uuid,$4,$5,$6,'submitting',$7,$8,$9,$10::text::numeric,$11::text::numeric) RETURNING id::text`,
		req.UserID, req.KeyID, req.QuoteID, job.Price.OfferingID, job.Price.ID, req.Capability, req.IdempotencyKey, req.RequestFingerprint, req.RequestParameters, quoted, hold.String()).Scan(&job.JobID); err != nil {
		return err
	}
	if job.activationID != "" {
		return r.tx.QueryRow(ctx, `INSERT INTO public.upstream_calls
			(id,job_id,sequence_no,credential_scope,upstream_model_id,status,request_fingerprint,dispatch_activation_id,dispatch_constraints,dispatch_pricing)
			VALUES (gen_random_uuid(),$1,1,$2,$3,'submitting',$4,$5,$6,$7) RETURNING id::text`,
			job.JobID, job.CredentialScope, job.UpstreamModel, req.RequestFingerprint, job.activationID, job.constraints, job.catalogModel).Scan(&job.CallID)
	}
	return r.tx.QueryRow(ctx, `INSERT INTO public.upstream_calls
		(id,job_id,sequence_no,credential_scope,upstream_model_id,status,request_fingerprint,dispatch_review_id,dispatch_constraints,dispatch_pricing)
		VALUES (gen_random_uuid(),$1,1,$2,$3,'submitting',$4,$5,$6,$7) RETURNING id::text`,
		job.JobID, job.CredentialScope, job.UpstreamModel, req.RequestFingerprint, job.reviewID, job.constraints, job.catalogModel).Scan(&job.CallID)
}

func (r repository) insertJob(ctx context.Context, req ReserveRequest, job ReservedJob, in QuoteEvidenceInput, capability string) error {
	_, err := r.tx.Exec(ctx, `INSERT INTO public.generation_jobs
		(id,user_id,api_key_id,quote_id,reservation_id,offering_id,price_version_id,capability,status,
		idempotency_key,request_fingerprint,validated_parameters,quoted_points,reserved_points)
		VALUES ($1,$2,NULLIF($3,'')::uuid,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13::text::numeric,$14::text::numeric)`,
		job.JobID, req.UserID, req.KeyID, req.QuoteID, job.ReservationID, in.OfferingID, in.Price.ID, capability, string(Queued),
		req.IdempotencyKey, req.RequestFingerprint, in.StoredParameters, in.Quote.QuotedPoints.String(), in.Quote.MaxPoints.String())
	return err
}
