package models

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

type CatalogRepriceApplied struct {
	CatalogRepriceDecision
	PreviousPriceVersionID, PriceVersionID string
	EffectiveAt                            time.Time
}

const quoteOnlyCoverageCode = "coverage_unverified_quote_only"

// SaveCoverageQuoteReceipt records positive pricing evidence without making it
// a usable discovery snapshot or a valid execution source. It may only record
// the exact observation already classified coverage_unverified by SaveSnapshot.
func (s CatalogStore) SaveCoverageQuoteReceipt(ctx context.Context, snapshot Snapshot) (string, error) {
	r, ok := s.repository.(pgCatalogRepository)
	if !ok || r.pool == nil {
		return "", ErrCatalogStorage
	}
	verified, err := ImportAICostSnapshot(snapshot.Payload, snapshot.SourceScope, snapshot.FetchedAt)
	if err != nil || verified.CatalogVersion == manualCatalogVersion || verified.SHA256 != snapshot.SHA256 || aicostCatalogExplicitlyPartial(verified.Payload) {
		return "", ErrCatalogCoverageUnverified
	}
	id, err := catalogUUID()
	if err != nil {
		return "", ErrCatalogStorage
	}
	err = pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		if err := lockCatalogScope(ctx, tx, verified.SourceScope); err != nil {
			return err
		}
		state, err := readCatalogSyncObservation(ctx, tx, verified.SourceScope)
		if err != nil {
			return err
		}
		if state.outcome != catalogSyncCoverageUnverified || !state.observedAt.Equal(verified.FetchedAt.Truncate(time.Microsecond)) {
			return ErrCatalogSnapshotStale
		}
		return tx.QueryRow(ctx, `INSERT INTO public.upstream_catalog_snapshots(id,catalog_version,source_scope,payload,payload_sha256,fetch_status,error_code,fetched_at)
		 VALUES($1,$2,$3,$4::jsonb,$5,'failed',$6,$7) RETURNING id::text`, id, verified.CatalogVersion, verified.SourceScope,
			[]byte(verified.Payload), verified.SHA256, quoteOnlyCoverageCode, verified.FetchedAt).Scan(&id)
	})
	if err != nil {
		return "", err
	}
	return id, nil
}

// PublishAICostCatalogReprice applies a same-unit, complete-round candidate
// to one offering. This is an internal writer, not an HTTP action; callers
// must attest completeness and provide the authorized audit actor. The current
// distributor response alone cannot attest a complete multi-scope round.
// Missing migration 103, invalid/latest receipt evidence, unsafe projection
// changes and cross-unit candidates never write a price or an audit event.
func (s CatalogStore) PublishAICostCatalogReprice(ctx context.Context, operatorID, offeringID string, expectedScopes []string, snapshots []CatalogRepriceSnapshot) (*CatalogRepriceApplied, error) {
	return s.publishAICostCatalogReprice(ctx, operatorID, offeringID, expectedScopes, snapshots, false, false)
}

// PublishObservedAICostCatalogReprice can only apply positive quotes from
// snapshots actually accepted in this round. It cannot act on missing data.
func (s CatalogStore) PublishObservedAICostCatalogReprice(ctx context.Context, operatorID, offeringID string, snapshots []CatalogRepriceSnapshot) (*CatalogRepriceApplied, error) {
	return s.PublishObservedAICostCatalogPricing(ctx, operatorID, offeringID, snapshots, false)
}

// PublishObservedAICostCatalogPricing allows withdrawal only when the caller
// has independently verified the rollout of all admission and read consumers.
func (s CatalogStore) PublishObservedAICostCatalogPricing(ctx context.Context, operatorID, offeringID string, snapshots []CatalogRepriceSnapshot, allowWithdrawal bool) (*CatalogRepriceApplied, error) {
	scopes := make([]string, 0, len(snapshots))
	for _, input := range snapshots {
		scopes = append(scopes, input.Snapshot.SourceScope)
	}
	return s.publishAICostCatalogReprice(ctx, operatorID, offeringID, scopes, snapshots, true, allowWithdrawal)
}

// ObservedAICostRepriceOfferings returns only published offerings bound to
// scopes accepted in this round. The publisher locks and rechecks each row.
func (s CatalogStore) ObservedAICostRepriceOfferings(ctx context.Context, scopes []string) ([]string, error) {
	r, ok := s.repository.(pgCatalogRepository)
	if !ok || r.pool == nil {
		return nil, ErrCatalogStorage
	}
	rows, err := r.pool.Query(ctx, `SELECT o.id::text FROM public.model_offerings o
	 JOIN public.model_current_configurations c ON c.offering_id=o.id
	 JOIN public.price_versions p ON p.offering_id=o.id AND p.id=c.price_version_id
	 WHERE o.status='published' AND p.retired_at IS NULL AND p.verified_channel_scope=ANY($1)
	 AND p.upstream_reference->>'provider'='aicost' AND p.upstream_reference->>'catalog_version'<>$2
	 ORDER BY o.id`, scopes, manualCatalogVersion)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func (s CatalogStore) publishAICostCatalogReprice(ctx context.Context, operatorID, offeringID string, expectedScopes []string, snapshots []CatalogRepriceSnapshot, observed, allowWithdrawal bool) (*CatalogRepriceApplied, error) {
	r, ok := s.repository.(pgCatalogRepository)
	if !ok || r.pool == nil {
		return nil, ErrCatalogStorage
	}
	if !validCatalogUUID(operatorID) || !validCatalogUUID(offeringID) {
		return nil, ErrCatalogInput
	}
	var versionAvailable bool
	if err := r.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=103) AND to_regclass('public.aicost_catalog_price_changes') IS NOT NULL`).Scan(&versionAvailable); err != nil || !versionAvailable {
		return nil, err
	}
	var result *CatalogRepriceApplied
	err := pgx.BeginTxFunc(ctx, r.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		trusted, err := verifyCatalogRepriceReceipts(ctx, tx, expectedScopes, snapshots, observed)
		if err != nil || trusted == nil {
			return err
		}
		var key, operator string
		if err := tx.QueryRow(ctx, `SELECT public.offering_legacy_model_key(id) FROM public.model_offerings WHERE id=$1`, offeringID).Scan(&key); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT public.lock_model_execution_configuration($1)`, key); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT id::text FROM public.operators WHERE id=$1 AND status='active' FOR SHARE`, operatorID).Scan(&operator); err != nil {
			return err
		}
		var status string
		if err := tx.QueryRow(ctx, `SELECT status FROM public.model_offerings WHERE id=$1 FOR UPDATE`, offeringID).Scan(&status); err != nil {
			return err
		}
		if (observed && status != "published") || (status != "published" && status != "unpublished" && status != "draft") {
			return nil
		}
		current, err := ReadCurrentConfiguration(ctx, tx, offeringID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		// Only project atop already verified executable configurations. Repricing
		// is neither a repair mechanism nor a way to add execution capability.
		if !current.HasPublicationContract() {
			return nil
		}
		previousID, _, err := readCatalogRepriceVersion(ctx, tx, offeringID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		decision := planAICostCatalogReprice(current, expectedScopes, trusted, observed)
		var source PriceSource
		if strictJSON(current.UpstreamReference, &source) != nil {
			return nil
		}
		// Media admission currently requires a quote and validates request
		// parameters against it. Never withdraw its quote in this path.
		withdraw := observed && allowWithdrawal && !slices.ContainsFunc(trusted, func(v CatalogRepriceSnapshot) bool { return v.QuoteOnly }) && current.EndpointType == "chat" && decision.Previous.Unit == "request" &&
			decision.Reason == "binding_catalog_tariff_explicitly_unavailable" && source.CatalogActualOnly == nil
		restore := observed && source.UsesActualCatalogBilling() && decision.Status == CatalogRepriceUnchanged
		if !withdraw && !restore && (decision.Status != CatalogRepriceProposed || decision.Proposed.Unit != decision.Previous.Unit) {
			return nil
		}
		reference := decision.Reference
		if withdraw {
			reference = *decision.Withdrawal
		}
		var receiptID string
		for _, input := range trusted {
			if input.Snapshot.SourceScope == reference.Scope {
				receiptID = input.ReceiptID
				break
			}
		}
		var next CurrentConfiguration
		if withdraw {
			next, err = buildActualCatalogBilling(current, decision, receiptID)
		} else {
			decision.Status = CatalogRepriceProposed
			next, err = buildCurrentCatalogReprice(current, decision, receiptID)
		}
		if err != nil {
			return err
		}
		selected, err := PrepareEditableConfiguration(ctx, tx, current, next, true)
		if errors.Is(err, ErrActivationConfiguration) || errors.Is(err, ErrOfferingUnavailable) {
			return nil
		}
		if err != nil {
			return err
		}
		if !selected.HasPublicationContract() || !sameCatalogRepriceExecution(current, selected) {
			return nil
		}
		// Lock contention and configuration projection can outlive the original
		// freshness check. Recheck against the database clock at publication.
		fresh, err := catalogRepriceRoundStillCurrent(ctx, tx, trusted)
		if err != nil || !fresh {
			return err
		}
		if _, err := WriteCurrentConfiguration(ctx, tx, operator, current.Revision, selected); err != nil {
			return err
		}
		newID, at, err := readCatalogRepriceVersion(ctx, tx, offeringID)
		if err != nil || newID == previousID {
			return errors.Join(err, ErrCatalogStorage)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO public.aicost_catalog_price_changes (offering_id,price_version_id,previous_price_version_id,effective_at) VALUES ($1,$2,$3,$4)`, offeringID, newID, previousID, at); err != nil {
			return err
		}
		result = &CatalogRepriceApplied{CatalogRepriceDecision: decision, PreviousPriceVersionID: previousID, PriceVersionID: newID, EffectiveAt: at}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func readCatalogRepriceVersion(ctx context.Context, tx pgx.Tx, offeringID string) (string, time.Time, error) {
	var id string
	var at time.Time
	err := tx.QueryRow(ctx, `SELECT p.id::text,p.effective_at FROM public.model_current_configurations c JOIN public.price_versions p ON p.offering_id=c.offering_id AND p.id=c.price_version_id WHERE c.offering_id=$1 AND p.currency_or_unit='points' AND p.retired_at IS NULL`, offeringID).Scan(&id, &at)
	return id, at, err
}

// Keep publication bounded even when the scheduler has stopped and the newest
// retained receipt in each scope is individually valid but no longer current.
const catalogPriceRoundMaxAge = 30 * time.Minute
const catalogPriceRoundMaxSpread = time.Minute

func currentCatalogPriceRound(now, earliest, latest time.Time) bool {
	return !earliest.IsZero() && !latest.Before(earliest) && !latest.After(now) &&
		!earliest.Before(now.Add(-catalogPriceRoundMaxAge)) && latest.Sub(earliest) <= catalogPriceRoundMaxSpread
}

func verifyCatalogRepriceReceipts(ctx context.Context, tx pgx.Tx, expectedScopes []string, values []CatalogRepriceSnapshot, observed bool) ([]CatalogRepriceSnapshot, error) {
	if len(expectedScopes) == 0 || len(values) != len(expectedScopes) {
		return nil, nil
	}
	scopes := slices.Clone(expectedScopes)
	slices.Sort(scopes)
	for i, scope := range scopes {
		if !validIdentifier(scope, 120) || i > 0 && scope == scopes[i-1] {
			return nil, nil
		}
		if err := lockCatalogScope(ctx, tx, scope); err != nil {
			return nil, err
		}
	}
	out := make([]CatalogRepriceSnapshot, 0, len(scopes))
	for _, scope := range scopes {
		i := slices.IndexFunc(values, func(x CatalogRepriceSnapshot) bool { return x.Snapshot.SourceScope == scope })
		if i < 0 || (!observed && !values[i].Complete) || !validCatalogUUID(values[i].ReceiptID) {
			return nil, nil
		}
		input := values[i]
		if input.QuoteOnly {
			if !observed {
				return nil, nil
			}
			var payload []byte
			var at time.Time
			err := tx.QueryRow(ctx, `SELECT s.payload,s.fetched_at FROM public.upstream_catalog_snapshots s
			 JOIN public.aicost_catalog_sync_state state ON state.source_scope=s.source_scope AND state.observed_at=s.fetched_at
			 WHERE s.id=$1 AND s.source_scope=$2 AND s.fetch_status='failed' AND s.error_code=$3 AND state.outcome='coverage_unverified'`,
				input.ReceiptID, scope, quoteOnlyCoverageCode).Scan(&payload, &at)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, nil
			}
			if err != nil {
				return nil, err
			}
			if !input.Snapshot.FetchedAt.Truncate(time.Microsecond).Equal(at) || aicostCatalogExplicitlyPartial(payload) {
				return nil, nil
			}
			stored, err := ImportAICostSnapshot(payload, scope, at)
			if err != nil || stored.CatalogVersion != input.Snapshot.CatalogVersion {
				return nil, nil
			}
			input.Snapshot = stored
			out = append(out, input)
			continue
		}
		var newestID string
		var payload []byte
		var observedAt time.Time
		var accepted bool
		err := tx.QueryRow(ctx, `SELECT s.id::text,s.payload,GREATEST(s.fetched_at,o.observed_at),
			COALESCE(state.outcome='accepted' AND state.observed_at=GREATEST(s.fetched_at,o.observed_at),false)
			FROM public.upstream_catalog_snapshots s
			LEFT JOIN public.aicost_catalog_observations o ON o.source_scope=s.source_scope
			LEFT JOIN public.aicost_catalog_sync_state state ON state.source_scope=s.source_scope
			WHERE s.source_scope=$1 AND s.fetch_status='succeeded' AND s.catalog_version<>$2
			ORDER BY s.fetched_at DESC,s.id DESC LIMIT 1`, scope, manualCatalogVersion).Scan(&newestID, &payload, &observedAt, &accepted)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if !accepted || newestID != input.ReceiptID || !input.Snapshot.FetchedAt.Truncate(time.Microsecond).Equal(observedAt) || aicostCatalogExplicitlyPartial(payload) {
			return nil, nil
		}
		// Reparse the retained trusted payload, never trust caller-supplied rates.
		stored, err := ImportAICostSnapshot(payload, scope, observedAt)
		if err != nil || stored.CatalogVersion != input.Snapshot.CatalogVersion {
			return nil, nil
		}
		input.Snapshot = stored
		out = append(out, input)
	}
	fresh, err := catalogRepriceRoundStillCurrent(ctx, tx, out)
	if err != nil || !fresh {
		return nil, err
	}
	return out, nil
}

func catalogRepriceRoundStillCurrent(ctx context.Context, tx pgx.Tx, snapshots []CatalogRepriceSnapshot) (bool, error) {
	var earliest, latest time.Time
	for _, snapshot := range snapshots {
		at := snapshot.Snapshot.FetchedAt
		if at.IsZero() {
			return false, nil
		}
		if earliest.IsZero() || at.Before(earliest) {
			earliest = at
		}
		if at.After(latest) {
			latest = at
		}
	}
	var now time.Time
	if err := tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return false, err
	}
	return currentCatalogPriceRound(now, earliest, latest), nil
}

func buildCurrentCatalogReprice(current CurrentConfiguration, decision CatalogRepriceDecision, receiptID string) (CurrentConfiguration, error) {
	var source PriceSource
	if decision.Status != CatalogRepriceProposed || decision.OfferingID != current.OfferingID || decision.ConfigurationRevision != current.Revision ||
		decision.Proposed.Unit != decision.Previous.Unit || strictJSON(current.UpstreamReference, &source) != nil {
		return CurrentConfiguration{}, ErrCatalogInput
	}
	// Marshal only the independent basis into the original map: preserve every
	// execution field byte-equivalently as a JSON value, including explicit
	// defaults which struct omitempty might otherwise erase.
	var raw map[string]json.RawMessage
	if json.Unmarshal(current.UpstreamReference, &raw) != nil || raw == nil {
		return CurrentConfiguration{}, ErrCatalogInput
	}
	source.CatalogPriceBasis = catalogPriceBasis(decision, receiptID, source.ModelID)
	if _, err := source.CatalogPriceBasis.pricing(source.ModelID, decision.Proposed.Unit); err != nil {
		return CurrentConfiguration{}, err
	}
	next := current
	var err error
	delete(raw, "catalog_actual_only")
	raw["catalog_price_basis"], err = json.Marshal(source.CatalogPriceBasis)
	if err != nil {
		return CurrentConfiguration{}, err
	}
	next.UpstreamReference, err = json.Marshal(raw)
	if err != nil {
		return CurrentConfiguration{}, err
	}
	next.PricingRule, err = json.Marshal(decision.Proposed)
	return next, err
}

func buildActualCatalogBilling(current CurrentConfiguration, d CatalogRepriceDecision, receiptID string) (CurrentConfiguration, error) {
	var source PriceSource
	var raw map[string]json.RawMessage
	w := d.Withdrawal
	if w == nil || w.Unit != "request" || current.BillingUnit != string(w.Unit) || current.EndpointType != "chat" ||
		d.OfferingID != current.OfferingID || d.ConfigurationRevision != current.Revision || w.Scope != current.VerifiedChannelScope ||
		strictJSON(current.UpstreamReference, &source) != nil || json.Unmarshal(current.UpstreamReference, &raw) != nil || raw == nil {
		return CurrentConfiguration{}, ErrCatalogInput
	}
	source.CatalogActualOnly = &AICostCatalogActualBasis{ReceiptID: receiptID, Scope: w.Scope, Group: w.Group,
		ModelID: source.ModelID, CatalogVersion: w.CatalogVersion, ObservedAt: w.FetchedAt}
	source.CatalogPriceBasis = nil
	if !source.UsesActualCatalogBilling() {
		return CurrentConfiguration{}, ErrCatalogInput
	}
	delete(raw, "catalog_price_basis")
	var err error
	raw["catalog_actual_only"], err = json.Marshal(source.CatalogActualOnly)
	if err != nil {
		return CurrentConfiguration{}, err
	}
	current.UpstreamReference, err = json.Marshal(raw)
	return current, err
}

func sameCatalogRepriceExecution(current, next CurrentConfiguration) bool {
	if current.EndpointType != next.EndpointType || current.VerifiedChannelScope != next.VerifiedChannelScope ||
		!equalCatalogJSON(current.Specification, next.Specification) || !equalCatalogJSON(current.PublicParameters, next.PublicParameters) {
		return false
	}
	// A price-only update must also preserve the pinned evidence used by
	// admission and reconciliation, even if the derived routing looks identical.
	if !sameCatalogExecutionSource(current.UpstreamReference, next.UpstreamReference) {
		return false
	}
	var old, candidate map[string]json.RawMessage
	if json.Unmarshal(current.ExecutionConstraints, &old) != nil || json.Unmarshal(next.ExecutionConstraints, &candidate) != nil {
		return false
	}
	// These revisions identify the same operator template, not new choices.
	for _, key := range []string{"platform_media_config_version", "platform_text_config_version"} {
		if (old[key] == nil) != (candidate[key] == nil) {
			return false
		}
		delete(old, key)
		delete(candidate, key)
	}
	a, _ := json.Marshal(old)
	b, _ := json.Marshal(candidate)
	return equalCatalogJSON(a, b)
}

func sameCatalogExecutionSource(before, after []byte) bool {
	var old, next map[string]json.RawMessage
	if json.Unmarshal(before, &old) != nil || json.Unmarshal(after, &next) != nil || len(old) == 0 || len(next) == 0 {
		return false
	}
	delete(old, "catalog_price_basis")
	delete(next, "catalog_price_basis")
	delete(old, "catalog_actual_only")
	delete(next, "catalog_actual_only")
	a, _ := json.Marshal(old)
	b, _ := json.Marshal(next)
	return len(old) > 0 && equalCatalogJSON(a, b)
}
