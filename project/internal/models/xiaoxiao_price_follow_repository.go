package models

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"ai-drama-studio-server/internal/pricing"
	"github.com/jackc/pgx/v5"
)

type xiaoxiaoPriceTarget struct {
	offeringID, modelID, capability, bindingReceipt string
	current                                         CurrentConfiguration
}

type xiaoxiaoPolicyRecord struct {
	mode, markup, status, reason, authorizedBy string
	basis                                      *xiaoxiaoPolicyBasis
}

type xiaoxiaoPriceObservation struct {
	id, scopeOutcome string
	sequence         int64
	at, scopeAt      time.Time
	evidence         map[string]XiaoxiaoPriceEvidence
}

func (o xiaoxiaoPriceObservation) fresh() bool {
	return o.id != "" && o.scopeOutcome == catalogSyncAccepted && o.scopeAt.Equal(o.at)
}

func xiaoxiaoPricePolicyAvailable(ctx context.Context, db quoteReader) (bool, error) {
	var available bool
	err := db.QueryRow(ctx, `SELECT to_regclass('public.xiaoxiao_offering_price_policies') IS NOT NULL
		AND to_regclass('public.xiaoxiao_catalog_price_observation') IS NOT NULL`).Scan(&available)
	return available, err
}

// XiaoxiaoPricePolicy returns the editable operator policy and the latest
// sanitized observation, in the same DB snapshot as the price in force.
func (s CatalogStore) XiaoxiaoPricePolicy(ctx context.Context, operatorID, offeringID string) (XiaoxiaoPricePolicy, error) {
	if !validCatalogUUID(offeringID) || !validCatalogUUID(operatorID) {
		return XiaoxiaoPricePolicy{}, ErrCatalogInput
	}
	r, ok := s.repository.(pgCatalogRepository)
	if !ok || r.pool == nil {
		return XiaoxiaoPricePolicy{}, ErrCatalogStorage
	}
	var out XiaoxiaoPricePolicy
	err := pgx.BeginTxFunc(ctx, r.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if err := authenticateXiaoxiaoPolicyOperator(ctx, tx, operatorID, false); err != nil {
			return err
		}
		target, err := readXiaoxiaoPriceTarget(ctx, tx, offeringID, false)
		if err != nil {
			return err
		}
		record := defaultXiaoxiaoPricePolicy()
		var observation xiaoxiaoPriceObservation
		available, err := xiaoxiaoPricePolicyAvailable(ctx, tx)
		if err != nil {
			return err
		}
		if available {
			record, err = readXiaoxiaoPolicyRecord(ctx, tx, target.offeringID)
			if err != nil {
				return err
			}
			observation, err = readXiaoxiaoObservation(ctx, tx)
			if err != nil {
				return err
			}
		}
		if !available {
			out = xiaoxiaoPolicyView(target, record, observation)
			return nil
		}
		out, err = xiaoxiaoPolicyViewForEditor(ctx, tx, target, record, observation)
		return err
	})
	return out, xiaoxiaoPriceServiceError(err)
}

// XiaoxiaoCatalogPriceEvidence gives an authenticated operator the latest
// accepted sanitized evidence for a given receipt. A base rule is evidence of
// the supplier price only; following also requires a matching runtime contract.
func (s CatalogStore) XiaoxiaoCatalogPriceEvidence(ctx context.Context, operatorID, snapshotID string) (map[string]XiaoxiaoPriceEvidence, error) {
	items, _, err := s.XiaoxiaoCatalogPriceEvidenceWithSequence(ctx, operatorID, snapshotID)
	return items, err
}

// XiaoxiaoCatalogPriceEvidenceWithSequence lets price saves protect previews
// even when a price-only refresh reuses the same canonical receipt UUID.
func (s CatalogStore) XiaoxiaoCatalogPriceEvidenceWithSequence(ctx context.Context, operatorID, snapshotID string) (map[string]XiaoxiaoPriceEvidence, int64, error) {
	if !validCatalogUUID(operatorID) || !validCatalogUUID(snapshotID) {
		return nil, 0, ErrCatalogInput
	}
	r, ok := s.repository.(pgCatalogRepository)
	if !ok || r.pool == nil {
		return nil, 0, ErrCatalogStorage
	}
	out := make(map[string]XiaoxiaoPriceEvidence)
	var sequence int64
	err := pgx.BeginTxFunc(ctx, r.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if err := authenticateXiaoxiaoPolicyOperator(ctx, tx, operatorID, false); err != nil {
			return err
		}
		available, err := xiaoxiaoPricePolicyAvailable(ctx, tx)
		if err != nil || !available {
			return err
		}
		observation, err := readXiaoxiaoObservation(ctx, tx)
		if err != nil {
			return err
		}
		if observation.fresh() && observation.id == strings.ToLower(snapshotID) {
			out = observation.evidence
			sequence = observation.sequence
		}
		return nil
	})
	return out, sequence, xiaoxiaoPriceServiceError(err)
}

// SetXiaoxiaoPricePolicy edits the standalone follow policy. The operator comes
// from the authenticated session, not from the request body. Both CAS values
// are mandatory even when the request would not change the selected mode.
func (s CatalogStore) SetXiaoxiaoPricePolicy(ctx context.Context, operatorID, offeringID string, input XiaoxiaoPricePolicyInput) (XiaoxiaoPricePolicy, error) {
	var out XiaoxiaoPricePolicy
	if !validCatalogUUID(offeringID) || !validCatalogUUID(operatorID) || input.ExpectedRevision < 1 || !validCatalogUUID(input.ExpectedConfigToken) ||
		input.ExpectedCatalogSequence < 0 || input.MarkupPercent == nil {
		return out, ErrCatalogInput
	}
	if _, err := requestedXiaoxiaoMarkup(input.Mode, input.MarkupPercent, nil); err != nil {
		return out, err
	}
	r, ok := s.repository.(pgCatalogRepository)
	if !ok || r.pool == nil {
		return out, ErrCatalogStorage
	}
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		if err := lockCatalogScope(ctx, tx, XiaoxiaoCatalogScope); err != nil {
			return err
		}
		if err := lockXiaoxiaoPriceTarget(ctx, tx, offeringID); err != nil {
			return err
		}
		if err := authenticateXiaoxiaoPolicyOperator(ctx, tx, operatorID, true); err != nil {
			return err
		}
		target, err := readXiaoxiaoPriceTarget(ctx, tx, offeringID, true)
		if err != nil {
			return err
		}
		current := target.current
		if current.Revision != input.ExpectedRevision || current.Token != strings.ToLower(input.ExpectedConfigToken) {
			return ErrCurrentConfigurationConflict
		}
		next, applied, finalize, err := PrepareXiaoxiaoOperatorPricing(ctx, tx, operatorID, target.modelID, target.capability, current, current,
			input.Mode, input.MarkupPercent, nil, "", input.ExpectedCatalogSequence)
		if err != nil {
			return err
		}
		var saved CurrentConfiguration
		if applied {
			saved, err = WriteCurrentConfiguration(ctx, tx, operatorID, current.Revision, next)
		} else {
			// Policy-only edits advance CAS without touching any execution field
			// or invoking the immutable price selector.
			saved, err = advanceCurrentConfigurationRevision(ctx, tx, operatorID, current)
		}
		if err != nil {
			return err
		}
		if err := finalize(saved); err != nil {
			return err
		}
		out, err = ReadXiaoxiaoOperatorPricePolicy(ctx, tx, target.modelID, target.capability, saved)
		return err
	})
	if err != nil {
		return XiaoxiaoPricePolicy{}, xiaoxiaoPriceServiceError(err)
	}
	return out, nil
}

func xiaoxiaoPriceServiceError(err error) error {
	if err == nil || errors.Is(err, ErrCatalogNotFound) || errors.Is(err, ErrCatalogInput) || errors.Is(err, ErrCatalogForbidden) ||
		errors.Is(err, ErrCurrentConfigurationConflict) || errors.Is(err, ErrCatalogSnapshotStale) || errors.Is(err, ErrCatalogCoverageUnverified) || errors.Is(err, ErrActivationConfiguration) {
		return err
	}
	return ErrCatalogStorage
}

func authenticateXiaoxiaoPolicyOperator(ctx context.Context, tx pgx.Tx, operatorID string, lock bool) error {
	query := `SELECT id::text FROM public.operators WHERE id=$1 AND status='active'`
	if lock {
		query += ` FOR SHARE`
	}
	var active string
	err := tx.QueryRow(ctx, query, operatorID).Scan(&active)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrCatalogForbidden
	}
	return err
}

func lockXiaoxiaoPriceTarget(ctx context.Context, tx pgx.Tx, offeringID string) error {
	var key string
	err := tx.QueryRow(ctx, `SELECT public.offering_legacy_model_key(id) FROM public.model_offerings
		WHERE id=$1 AND channel_scope=$2 AND status<>'retired'`,
		offeringID, XiaoxiaoCatalogScope).Scan(&key)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrCatalogNotFound
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `SELECT public.lock_model_execution_configuration($1)`, key)
	return err
}

func readXiaoxiaoPriceTarget(ctx context.Context, tx pgx.Tx, offeringID string, lock bool) (xiaoxiaoPriceTarget, error) {
	var t xiaoxiaoPriceTarget
	query := `SELECT id::text,upstream_model_id,capability,COALESCE(upstream_snapshot_id::text,'') FROM public.model_offerings
		WHERE id=$1 AND channel_scope=$2 AND status IN ('draft','unpublished','published')`
	if lock {
		query += ` FOR UPDATE`
	}
	err := tx.QueryRow(ctx, query, offeringID, XiaoxiaoCatalogScope).Scan(&t.offeringID, &t.modelID, &t.capability, &t.bindingReceipt)
	if err == nil {
		t.current, err = ReadCurrentConfiguration(ctx, tx, t.offeringID)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return t, ErrCatalogNotFound
	}
	return t, err
}

func defaultXiaoxiaoPricePolicy() xiaoxiaoPolicyRecord {
	return xiaoxiaoPolicyRecord{mode: XiaoxiaoPriceFixed, status: "fixed"}
}

func readXiaoxiaoPolicyRecord(ctx context.Context, tx pgx.Tx, offeringID string) (xiaoxiaoPolicyRecord, error) {
	var out xiaoxiaoPolicyRecord
	var raw []byte
	err := tx.QueryRow(ctx, `SELECT mode,COALESCE(markup_percent::text,''),status,COALESCE(reason,''),authorized_by::text,to_jsonb(p)->'cost_basis'
		FROM public.xiaoxiao_offering_price_policies p WHERE offering_id=$1`, offeringID).
		Scan(&out.mode, &out.markup, &out.status, &out.reason, &out.authorizedBy, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return defaultXiaoxiaoPricePolicy(), nil
	}
	if err == nil && out.mode == XiaoxiaoPriceFollow {
		var valid bool
		out.markup, valid = normalizeXiaoxiaoMarkup(out.markup)
		if !valid {
			return out, ErrCatalogStorage
		}
	}
	if err == nil && len(raw) > 0 && json.Unmarshal(raw, &out.basis) != nil {
		return out, ErrCatalogStorage
	}
	return out, err
}

func readXiaoxiaoObservation(ctx context.Context, tx pgx.Tx) (xiaoxiaoPriceObservation, error) {
	var observation xiaoxiaoPriceObservation
	var raw []byte
	var at, scopeAt *time.Time
	err := tx.QueryRow(ctx, `SELECT COALESCE(o.snapshot_id::text,''),COALESCE(o.sequence_no,0),o.observed_at,o.evidence,
		COALESCE(s.outcome,''),s.observed_at FROM (SELECT true AS singleton) input
		LEFT JOIN public.xiaoxiao_catalog_price_observation o USING (singleton)
		LEFT JOIN public.aicost_catalog_sync_state s ON s.source_scope=$1`, XiaoxiaoCatalogScope).
		Scan(&observation.id, &observation.sequence, &at, &raw, &observation.scopeOutcome, &scopeAt)
	if err == nil && at != nil {
		observation.at = *at
		err = json.Unmarshal(raw, &observation.evidence)
	}
	if scopeAt != nil {
		observation.scopeAt = *scopeAt
	}
	return observation, err
}

func xiaoxiaoPolicyView(target xiaoxiaoPriceTarget, record xiaoxiaoPolicyRecord, observed xiaoxiaoPriceObservation) XiaoxiaoPricePolicy {
	current := target.current
	out := XiaoxiaoPricePolicy{Mode: record.mode, MarkupPercent: record.markup, Status: record.status, Reason: record.reason,
		CatalogSnapshotID: observed.id, CatalogSequence: observed.sequence, Revision: current.Revision, ConfigToken: current.Token,
		PricingRule: xiaoxiaoPolicyRule(current.PricingRule)}
	out.ProvisionalPrice = xiaoxiaoStatementConstraints(current.ExecutionConstraints)
	if record.basis != nil {
		out.PinnedCostReference = &record.basis.Rule
		out.PinnedCatalogSnapshotID, out.PinnedCatalogSequence = record.basis.SnapshotID, record.basis.Sequence
		if record.mode == XiaoxiaoPriceFixed {
			out.MarkupPercent = record.basis.Markup
		}
	}
	if item, found := observed.evidence[target.modelID]; found {
		out.RawPrice, out.EvidenceReason, out.MatchIssue = item.RawPrice, item.Reason, item.MatchIssue
		// Historical quotations remain useful for display. They cannot supply
		// CostReference or authorize a price change without a fresh observation.
		out.ResolutionRates = item.ResolutionRates
		out.AdvertisedRates = item.AdvertisedRates
		out.VideoBasePricing = item.VideoBasePricing
		out.ReferenceVideoPricing = item.ReferenceVideoPricing
		out.CompositeVideo = item.Reason == "" && len(xiaoxiaoCompositeVideoTariffs(item)) > 0
		if out.CompositeVideo {
			out.Components = item.Components
		}
		if out.Mode == XiaoxiaoPriceFollow {
			out.CatalogRateEstimates = XiaoxiaoCatalogRateEstimates(item, out.MarkupPercent)
		}
		if len(out.ResolutionRates) == 0 && len(out.AdvertisedRates) == 0 {
			out.ResolutionRates = xiaoxiaoResolutionDisplayRates(item)
		}
	} else if observed.id != "" {
		out.EvidenceReason = "model_missing"
	}
	if observed.fresh() {
		unit := xiaoxiaoCapabilityBillingUnit(target.capability)
		item := observed.evidence[target.modelID]
		out.ProvisionalBaseRule = item.ProvisionalBaseRule
		out.AdvertisedBaseRule = item.BaseRule
		if out.AdvertisedBaseRule == nil {
			out.AdvertisedBaseRule = item.AdvertisedBaseRule
		}
		if (current.BillingUnit == "" || string(unit) == current.BillingUnit) && xiaoxiaoCurrentComparableBasis(target.modelID, target.capability, current.Specification, item) {
			out.CostReference = item.BaseRule
		}
		if target.capability == "video_generation" && item.VideoContract != nil {
			if base := xiaoxiaoFixedVideoBase(current.Specification, item); base != nil && (current.BillingUnit == "" || current.BillingUnit == string(base.Unit)) {
				out.CostReference = base
			}
		}
	} else if observed.id != "" {
		out.EvidenceReason = "catalog_not_current"
		if out.Mode == XiaoxiaoPriceFollow {
			out.Status, out.Reason = "held", "catalog_not_current"
		}
	}
	return out
}

// ApplyXiaoxiaoCatalogPrices seeds historical catalog evidence for older
// integration fixtures. It does not select or update any model configuration.
func (s CatalogStore) ApplyXiaoxiaoCatalogPrices(ctx context.Context, snapshotID string, snapshot Snapshot, raw []byte) error {
	r, ok := s.repository.(pgCatalogRepository)
	if !ok || r.pool == nil {
		return ErrCatalogStorage
	}
	if !validCatalogUUID(snapshotID) || snapshot.SourceScope != XiaoxiaoCatalogScope || snapshot.FetchedAt.IsZero() {
		return ErrCatalogInput
	}
	evidence, err := ParseXiaoxiaoPriceEvidence(raw)
	if err != nil {
		return ErrCatalogCoverageUnverified
	}
	verified, err := ImportXiaoxiaoSnapshot(raw, XiaoxiaoCatalogScope, snapshot.FetchedAt)
	if err != nil || verified.SHA256 != snapshot.SHA256 || !equalCatalogJSON(verified.Payload, snapshot.Payload) {
		return ErrCatalogInput
	}
	for model, item := range evidence {
		row, found := verified.Models[model]
		if found && item.Protocol != "" {
			capability := OperatorRequestCapability(item.Protocol)
			item.ExecutionProtocol = XiaoxiaoExecutionProtocol(model, capability, row)
			item.StatementProtocol = XiaoxiaoStatementExecutionProtocol(model, capability, row)
			evidence[model] = item
		}
	}
	encoded, err := json.Marshal(evidence)
	if err != nil {
		return ErrCatalogStorage
	}
	err = pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		available, err := xiaoxiaoPricePolicyAvailable(ctx, tx)
		if err != nil || !available {
			return err
		}
		if err := lockCatalogScope(ctx, tx, XiaoxiaoCatalogScope); err != nil {
			return err
		}
		var latestID string
		var accepted, matches bool
		fetchedAt := snapshot.FetchedAt.Truncate(time.Microsecond)
		err = tx.QueryRow(ctx, `SELECT u.id::text,u.payload=$2::jsonb,
			COALESCE(s.outcome='accepted' AND s.observed_at=$3 AND o.observed_at=s.observed_at,false)
			FROM public.upstream_catalog_snapshots u
			JOIN public.model_source_receipts r ON r.id=u.id AND r.source_scope=u.source_scope AND r.fetch_status='succeeded' AND r.manual_spec_digest IS NULL
			LEFT JOIN public.aicost_catalog_sync_state s ON s.source_scope=u.source_scope
			LEFT JOIN public.aicost_catalog_observations o ON o.source_scope=u.source_scope
			WHERE u.source_scope=$1 AND u.fetch_status='succeeded' AND u.catalog_version<>$4 ORDER BY u.fetched_at DESC,u.id DESC LIMIT 1`,
			XiaoxiaoCatalogScope, verified.Payload, fetchedAt, manualCatalogVersion).Scan(&latestID, &matches, &accepted)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && (!accepted || !matches || latestID != strings.ToLower(snapshotID)) {
			return ErrCatalogSnapshotStale
		}
		if err != nil {
			return err
		}
		if err := recordXiaoxiaoCatalogNotices(ctx, tx, snapshot, evidence, latestID); err != nil {
			return err
		}
		observation := xiaoxiaoPriceObservation{id: latestID, at: fetchedAt, scopeAt: fetchedAt, scopeOutcome: catalogSyncAccepted, evidence: evidence}
		err = tx.QueryRow(ctx, `INSERT INTO public.xiaoxiao_catalog_price_observation AS o
			(singleton,sequence_no,snapshot_id,observed_at,evidence) VALUES (true,1,$1,$2,$3::jsonb)
			ON CONFLICT (singleton) DO UPDATE SET sequence_no=o.sequence_no+1,snapshot_id=EXCLUDED.snapshot_id,
				observed_at=EXCLUDED.observed_at,evidence=EXCLUDED.evidence WHERE o.observed_at<EXCLUDED.observed_at
			RETURNING sequence_no`, latestID, fetchedAt, json.RawMessage(encoded)).Scan(&observation.sequence)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // Already applied this observation, or a newer one.
		}
		if err != nil {
			return err
		}
		return nil
	})
	return xiaoxiaoPriceServiceError(err)
}

func xiaoxiaoStoredRequestProtocol(spec []byte) string {
	var doc struct {
		Protocol string `json:"operator_request_protocol"`
	}
	_ = json.Unmarshal(spec, &doc)
	return doc.Protocol
}

func xiaoxiaoCurrentComparableBasis(model, capability string, spec []byte, evidence XiaoxiaoPriceEvidence) bool {
	return evidence.ExecutionProtocol != "" && evidence.ExecutionProtocol == xiaoxiaoStoredRequestProtocol(spec) &&
		xiaoxiaoComparableBasis(model, capability, spec, evidence)
}

// A comparable image rate (including a per-output price) is safe only for a
// route that enforces one synchronous output, never a multi-output contract.
func xiaoxiaoComparableExecution(c CurrentConfiguration, capability string) bool {
	if !c.HasPublicationContract() {
		return false
	}
	if capability != "image_generation" && capability != "image_edit" {
		return true
	}
	var constraints struct {
		SingleSync bool `json:"platform_image_sync_only"`
		BatchMax   int  `json:"xiaoxiao_image_batch_max"`
		Quote      struct {
			FixedMaximum    uint64                           `json:"fixed_maximum"`
			PlatformMaximum uint64                           `json:"platform_maximum"`
			Parameters      map[string]pricing.ParameterSpec `json:"parameters"`
		} `json:"quote_contract"`
	}
	if json.Unmarshal(c.ExecutionConstraints, &constraints) != nil || !constraints.SingleSync ||
		constraints.Quote.FixedMaximum != 1 || constraints.Quote.PlatformMaximum != 1 {
		return false
	}
	n := constraints.Quote.Parameters["n"]
	if constraints.BatchMax >= 1 && constraints.BatchMax <= 16 {
		return n.Minimum == 1 && n.Maximum == uint64(constraints.BatchMax) && n.Default == "1"
	}
	return n.Minimum == 1 && n.Maximum == 1 && n.Default == "1" && n.AcceptsNumber(1)
}

// A common unit does not make two protocols/bases comparable. A confirmed
// price for one upstream route cannot authorize marking up a different route.
func xiaoxiaoComparableBasis(model, capability string, spec []byte, evidence XiaoxiaoPriceEvidence) bool {
	unit := xiaoxiaoCapabilityBillingUnit(capability)
	if unit == "" || !xiaoxiaoHasExecutablePrice(evidence) || evidence.BaseRule == nil ||
		evidence.BaseRule.Unit != unit || evidence.Type != string(unit) {
		return false
	}
	selected := xiaoxiaoStoredRequestProtocol(spec)
	if OperatorRequestCapability(selected) != capability {
		return false
	}
	if evidence.Protocol == "" && evidence.Basis == "" {
		// A previously stored pilot-only observation predates the explicit basis.
		// New generic observations never enter this branch as comparable evidence.
		protocol, _, _ := xiaoxiaoLegacyPriceProtocol(model)
		return selected == protocol && !evidence.BaseRule.IsTwoRateToken()
	}
	if selected != evidence.Protocol {
		return false
	}
	switch unit {
	case pricing.Token:
		if evidence.BaseRule.IsTwoRateToken() {
			return selected == "openai_chat" && evidence.Basis == XiaoxiaoBasisTokenInputOutput
		}
		return selected == "openai_chat" && evidence.Basis == XiaoxiaoBasisTokenUsage
	case pricing.Request:
		return (selected == "openai_images" || selected == "openai_image_edit") &&
			(evidence.Basis == XiaoxiaoBasisPerRequest || evidence.Basis == XiaoxiaoBasisSingleOutputImage)
	case pricing.Second:
		return selected == "openai_videos" && evidence.Basis == XiaoxiaoBasisVideo480pSeconds
	default:
		return false
	}
}
