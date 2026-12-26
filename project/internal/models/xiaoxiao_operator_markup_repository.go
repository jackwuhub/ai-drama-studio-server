package models

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"ai-drama-studio-server/internal/pricing"
	"github.com/jackc/pgx/v5"
)

type xiaoxiaoPolicyBasis struct {
	SnapshotID   string                   `json:"snapshot_id"`
	Sequence     int64                    `json:"sequence"`
	Markup       string                   `json:"markup_percent"`
	Rule         pricing.Rule             `json:"base_rule"`
	CatalogRates []XiaoxiaoAdvertisedRate `json:"catalog_rates,omitempty"`
}

func newXiaoxiaoPolicyBasis(o xiaoxiaoPriceObservation, rule pricing.Rule, markup string) *xiaoxiaoPolicyBasis {
	return &xiaoxiaoPolicyBasis{SnapshotID: o.id, Sequence: o.sequence, Rule: rule, Markup: markup}
}

// LockXiaoxiaoOperatorPricing serializes edits with catalog-driven repricing.
// Call before acquiring the execution/offering locks.
func LockXiaoxiaoOperatorPricing(ctx context.Context, tx pgx.Tx) error {
	return lockCatalogScope(ctx, tx, XiaoxiaoCatalogScope)
}

// ReadXiaoxiaoOperatorPricePolicy reads sanitized evidence in the same DB
// snapshot as the configuration, including unpriced editable drafts.
func ReadXiaoxiaoOperatorPricePolicy(ctx context.Context, tx pgx.Tx, upstreamID, capability string, current CurrentConfiguration) (XiaoxiaoPricePolicy, error) {
	target := xiaoxiaoPriceTarget{modelID: upstreamID, capability: capability, current: current}
	available, err := xiaoxiaoPricePolicyAvailable(ctx, tx)
	if err != nil || !available {
		return xiaoxiaoPolicyView(target, defaultXiaoxiaoPricePolicy(), xiaoxiaoPriceObservation{}), err
	}
	record := defaultXiaoxiaoPricePolicy()
	if current.OfferingID != "" {
		record, err = readXiaoxiaoPolicyRecord(ctx, tx, current.OfferingID)
		if err != nil {
			return XiaoxiaoPricePolicy{}, err
		}
	}
	observation, err := readXiaoxiaoObservation(ctx, tx)
	if err != nil {
		return XiaoxiaoPricePolicy{}, err
	}
	return xiaoxiaoPolicyViewForEditor(ctx, tx, target, record, observation)
}

// Probe the exact saved template even when it has no sale yet. CostReference
// alone proves neither the bound source's route nor the template's constraints.
func xiaoxiaoPolicyViewForEditor(ctx context.Context, tx pgx.Tx, target xiaoxiaoPriceTarget, record xiaoxiaoPolicyRecord, observed xiaoxiaoPriceObservation) (XiaoxiaoPricePolicy, error) {
	view := xiaoxiaoPolicyView(target, record, observed)
	current := target.current
	if current.OfferingID == "" {
		return view, nil
	}
	view.CanSetMarkup = true
	if platformOwnedSpecification(current.Specification) && len(current.PricingRule) != 0 {
		view.CanApplyMarkup = true
		return view, nil
	}
	_, _, reason, err := prepareXiaoxiaoMarkupCandidate(ctx, tx, target, current, observed, "0")
	view.CanApplyMarkup = err == nil && reason == ""
	return view, err
}

// PrepareXiaoxiaoOperatorPricing returns an executable sale only when the
// exact candidate template and latest observation support it. Otherwise the
// caller saves the configuration without changing its price and finalizes a
// pending policy. Both saves are atomic under the scope and offering locks.
func PrepareXiaoxiaoOperatorPricing(ctx context.Context, tx pgx.Tx, operator, modelID, capability string, current, next CurrentConfiguration,
	mode string, markup *string, manual *pricing.Rule, expectedSnapshot string, expectedSequence int64) (_ CurrentConfiguration, applied bool, finalize func(CurrentConfiguration) error, err error) {
	if mode == XiaoxiaoPriceFixed && manual != nil && markup == nil && expectedSequence == 0 {
		unit := XiaoxiaoExecutionBillingUnit(capability)
		if capability == "text" && manual.Unit == pricing.Request {
			unit = manual.Unit
		}
		if capability == "video_generation" && (manual.Unit == pricing.Second || manual.Unit == pricing.Request) {
			unit = manual.Unit
		}
		if (capability == "image_generation" || capability == "image_edit") && manual.Unit == pricing.Image {
			unit = pricing.Image
		}
		if manual.Unit != unit || validateListingRule(*manual) != nil {
			return next, false, nil, ErrCatalogInput
		}
		var source PriceSource
		rawSource := current.UpstreamReference
		if len(rawSource) == 0 {
			rawSource = next.UpstreamReference
		}
		if len(rawSource) == 0 {
			terms, err := bindXiaoxiaoPlatformPriceSource(ctx, tx, operator, next.OfferingID, modelID, *manual)
			if err != nil {
				return next, false, nil, err
			}
			rawSource, next.UpstreamReference = terms.UpstreamReference, terms.UpstreamReference
		}
		if strictJSON(rawSource, &source) != nil || source.ModelID != modelID || source.Provider != xiaoxiaoPriceProvider {
			return next, false, nil, ErrCatalogInput
		}
		// Keep identity for historical audit. The new sale is an operator price.
		source.BillingMode = BillingResponseUsage
		source.XiaoxiaoStatementMarkup = ""
		source.PlatformReferenceRule = nil
		source.XiaoxiaoCatalogVideoRates, source.XiaoxiaoCatalogVideoTariffs = nil, nil
		source.XiaoxiaoCatalogTokenTiers = nil
		next.BillingUnit = string(manual.Unit)
		next.PricingRule, _ = json.Marshal(manual)
		next.UpstreamReference, _ = json.Marshal(source)
		next, err = PrepareEditableConfiguration(ctx, tx, current, next, true)
		if err != nil {
			return next, false, nil, err
		}
		previous, err := readXiaoxiaoPolicyRecord(ctx, tx, next.OfferingID)
		if err != nil {
			return next, false, nil, err
		}
		record := xiaoxiaoPolicyRecord{mode: XiaoxiaoPriceFixed, status: "fixed", authorizedBy: strings.ToLower(operator)}
		return next, true, func(saved CurrentConfiguration) error {
			return writeXiaoxiaoPolicyRecord(ctx, tx, saved, previous.mode, record)
		}, nil
	}
	if mode == XiaoxiaoPriceFollow && manual != nil && markup != nil && platformOwnedSpecification(next.Specification) {
		unit := XiaoxiaoExecutionBillingUnit(capability)
		if capability == "text" && manual.Unit == pricing.Request || capability == "video_generation" && manual.Unit == pricing.Request {
			unit = pricing.Request
		}
		if (capability == "image_generation" || capability == "image_edit") && manual.Unit == pricing.Image {
			unit = pricing.Image
		}
		percent, valid := normalizeXiaoxiaoMarkup(*markup)
		estimate, ok := xiaoxiaoFollowRule(*manual, percent)
		// An unpriced platform draft has no upstream price source yet.
		// Bind the same platform-owned source used for a fixed-price edit.
		if len(next.UpstreamReference) == 0 && valid && ok && manual.Unit == unit {
			terms, err := bindXiaoxiaoPlatformPriceSource(ctx, tx, operator, next.OfferingID, modelID, *manual)
			if err != nil {
				return next, false, nil, err
			}
			next.UpstreamReference = terms.UpstreamReference
		}
		var source PriceSource
		if manual.Unit != unit || !valid || !ok || strictJSON(next.UpstreamReference, &source) != nil ||
			source.Provider != xiaoxiaoPriceProvider || source.ModelID != modelID {
			return next, false, nil, ErrCatalogInput
		}
		source.PlatformReferenceRule = manual
		source.XiaoxiaoCatalogVideoRates, source.XiaoxiaoCatalogVideoTariffs, source.XiaoxiaoCatalogTokenTiers = nil, nil, nil
		next.BillingUnit = string(estimate.Unit)
		next.PricingRule, _ = json.Marshal(estimate)
		next.UpstreamReference, _ = json.Marshal(source)
		manual = nil
	}
	percent, err := requestedXiaoxiaoMarkup(mode, markup, manual)
	if err != nil {
		return next, false, nil, err
	}
	if markup != nil && platformOwnedSpecification(next.Specification) && len(next.PricingRule) != 0 {
		// The saved platform price remains the reservation estimate. The
		// authorized percentage applies to the verified provider statement.
		// No current catalog match is required to authorize that percentage.
		var source PriceSource
		if strictJSON(next.UpstreamReference, &source) != nil || source.Provider != xiaoxiaoPriceProvider ||
			source.ModelID != modelID || source.AICostBilling != nil || source.PriceMultiplier != "" || source.LedgerOnly {
			return next, false, nil, ErrCatalogInput
		}
		previous, err := readXiaoxiaoPolicyRecord(ctx, tx, next.OfferingID)
		if err != nil {
			return next, false, nil, err
		}
		source.BillingMode, source.XiaoxiaoStatementMarkup = BillingXiaoxiaoStatement, percent
		source.XiaoxiaoCatalogVideoRates, source.XiaoxiaoCatalogVideoTariffs, source.XiaoxiaoCatalogTokenTiers = nil, nil, nil
		next.UpstreamReference, _ = json.Marshal(source)
		if previous.basis != nil && source.PlatformReferenceRule == nil {
			if rule, ok := xiaoxiaoFollowRule(previous.basis.Rule, percent); ok && rule.Unit == pricing.Unit(current.BillingUnit) {
				next.PricingRule, _ = json.Marshal(rule)
			}
		}
		next, err = PrepareEditableConfiguration(ctx, tx, current, next, true)
		if err != nil {
			return next, false, nil, err
		}
		record := xiaoxiaoPolicyRecord{mode: XiaoxiaoPriceFollow, markup: percent, status: "applied",
			authorizedBy: strings.ToLower(operator)}
		if source.PlatformReferenceRule == nil {
			record.basis = previous.basis
		}
		return next, true, func(saved CurrentConfiguration) error {
			return writeXiaoxiaoPolicyRecord(ctx, tx, saved, previous.mode, record)
		}, nil
	}
	if markup == nil && capability != "video_generation" {
		return next, false, nil, nil
	}
	available, err := xiaoxiaoPricePolicyAvailable(ctx, tx)
	if err != nil {
		return next, false, nil, err
	}
	if !available {
		if markup == nil {
			return next, false, nil, nil
		}
		return next, false, nil, ErrCatalogStorage
	}
	previous, err := readXiaoxiaoPolicyRecord(ctx, tx, next.OfferingID)
	if err != nil {
		return next, false, nil, err
	}
	if markup == nil {
		// A previously saved, unpriced video policy can be applied by a
		// compatible template save without requiring operators to re-enter it.
		if len(next.PricingRule) != 0 || previous.mode != XiaoxiaoPriceFollow || previous.basis != nil {
			return next, false, nil, nil
		}
		percent = previous.markup
	}
	observed, err := readXiaoxiaoObservation(ctx, tx)
	if err != nil {
		return next, false, nil, err
	}
	if (expectedSnapshot != "" && observed.fresh() && !strings.EqualFold(observed.id, expectedSnapshot)) ||
		(expectedSequence > 0 && expectedSequence != observed.sequence) {
		return next, false, nil, ErrCatalogSnapshotStale
	}
	target := xiaoxiaoPriceTarget{modelID: modelID, capability: capability, current: next}
	prepared, basis, reason, err := prepareXiaoxiaoMarkupCandidate(ctx, tx, target, current, observed, percent)
	if err != nil {
		return next, false, nil, err
	}
	record := xiaoxiaoPolicyRecord{mode: XiaoxiaoPriceFollow, markup: percent, status: "applied", authorizedBy: strings.ToLower(operator), basis: basis}
	if reason != "" {
		record.status, record.reason = "held", reason
		if reason == "awaiting_catalog" {
			record.status = "waiting"
		}
		if len(next.PricingRule) > 0 && equalCatalogJSON(next.UpstreamReference, current.UpstreamReference) &&
			equalCatalogJSON(next.PricingRule, current.PricingRule) {
			record.basis = previous.basis // Still describing the prior sale, not this unapplied markup.
		}
	} else {
		next = prepared
	}
	return next, reason == "", func(saved CurrentConfiguration) error {
		return writeXiaoxiaoPolicyRecord(ctx, tx, saved, previous.mode, record)
	}, nil
}

func prepareXiaoxiaoMarkupCandidate(ctx context.Context, tx pgx.Tx, target xiaoxiaoPriceTarget, current CurrentConfiguration,
	observed xiaoxiaoPriceObservation, percent string) (CurrentConfiguration, *xiaoxiaoPolicyBasis, string, error) {
	return prepareXiaoxiaoMarkupCandidateForMode(ctx, tx, target, current, observed, percent, false)
}

func prepareXiaoxiaoMarkupCandidateForMode(ctx context.Context, tx pgx.Tx, target xiaoxiaoPriceTarget, current CurrentConfiguration,
	observed xiaoxiaoPriceObservation, percent string, retainResponseBilling bool) (CurrentConfiguration, *xiaoxiaoPolicyBasis, string, error) {
	next := target.current
	if observed.id == "" {
		return next, nil, "awaiting_catalog", nil
	}
	if !observed.fresh() {
		return next, nil, "catalog_not_current", nil
	}
	item, found := observed.evidence[target.modelID]
	if !found {
		return next, nil, "model_missing", nil
	}
	fixedVideo := item.VideoContract != nil && target.capability == "video_generation"
	configuredRates, configuredHighest, configuredVideo := xiaoxiaoConfiguredVideoRates(next.Specification, item)
	configuredVideo = configuredVideo && target.capability == "video_generation" && !fixedVideo
	if !fixedVideo && !configuredVideo && !xiaoxiaoStatementProtocolMatches(target.capability, next.Specification, item) {
		return next, nil, "configuration_not_comparable", nil
	}
	base := xiaoxiaoStatementBase(target.capability, next.Specification, item)
	if fixedVideo {
		if retainResponseBilling {
			base = xiaoxiaoFixedVideoBase(next.Specification, item)
		}
		if _, _, ok := xiaoxiaoVideoPriceSelections(*item.VideoContract, next.Specification); !ok ||
			item.Protocol != xiaoxiaoStoredRequestProtocol(next.Specification) {
			return next, nil, "configuration_not_comparable", nil
		}
		if base == nil && xiaoxiaoHasExecutablePrice(item) && len(item.ResolutionRates) > 0 {
			return next, nil, "video_resolution_rate_mismatch", nil
		}
	}
	if base == nil {
		return next, nil, "price_unavailable", nil
	}
	rule, valid := xiaoxiaoFollowRule(*base, percent)
	var videoRates map[string]string
	var videoTariffs map[string]pricing.VideoTariff
	if configuredVideo {
		videoRates = configuredRates
		rule, valid = xiaoxiaoVideoReserveRule(configuredHighest, percent)
	}
	if fixedVideo && !retainResponseBilling {
		if tariffs := xiaoxiaoCompositeVideoTariffs(item); len(tariffs) > 0 {
			params, _, ok := xiaoxiaoVideoPriceSelections(*item.VideoContract, next.Specification)
			if !ok {
				return next, nil, "configuration_not_comparable", nil
			}
			videoTariffs = tariffs
			rule, valid = xiaoxiaoCompositeReserveRule(tariffs, params["resolution"].Values, percent)
		} else if rates, highest, ok := xiaoxiaoStatementVideoRates(next.Specification, item); ok {
			videoRates = rates
			rule, valid = xiaoxiaoVideoReserveRule(highest, percent)
		}
	}
	if !valid {
		return next, nil, "rate_out_of_bounds", nil
	}
	source, capability, err := xiaoxiaoCurrentPriceSource(ctx, tx, next)
	if errors.Is(err, ErrCatalogNotFound) || errors.Is(err, ErrCatalogInput) {
		return next, nil, "configuration_not_comparable", nil
	}
	if err != nil {
		return next, nil, "", err
	}
	if source.ModelID != target.modelID || capability != target.capability {
		return next, nil, "configuration_not_comparable", nil
	}
	if fixedVideo {
		bound, ok := XiaoxiaoVideoExecutionContract(source.ModelID, source.Specification)
		if !ok || !bound.Equal(*item.VideoContract) {
			return next, nil, "configuration_not_comparable", nil
		}
	}
	source.BillingMode, source.XiaoxiaoStatementMarkup = BillingXiaoxiaoStatement, percent
	source.XiaoxiaoCatalogVideoRates = videoRates
	source.XiaoxiaoCatalogVideoTariffs = videoTariffs
	source.XiaoxiaoCatalogTokenTiers = nil
	if target.capability == "text" {
		source.XiaoxiaoCatalogTokenTiers = item.TokenTiers
	}
	if fixedVideo && retainResponseBilling {
		source.BillingMode, source.XiaoxiaoStatementMarkup = BillingResponseUsage, ""
	}
	terms, err := xiaoxiaoOperatorTerms(source, capability, rule)
	if errors.Is(err, ErrCatalogInput) {
		return next, nil, "rate_out_of_bounds", nil
	}
	if err != nil {
		return next, nil, "", err
	}
	next.BillingUnit, next.PricingRule = terms.BillingUnit, terms.PricingRule
	next.UpstreamReference = terms.UpstreamReference
	prepared, err := PrepareEditableConfiguration(ctx, tx, current, next, true)
	if errors.Is(err, ErrActivationConfiguration) || errors.Is(err, ErrOfferingUnavailable) || err == nil && !xiaoxiaoComparableExecution(prepared, capability) {
		return target.current, nil, "configuration_not_comparable", nil
	}
	basis := newXiaoxiaoPolicyBasis(observed, *base, percent)
	basis.CatalogRates = item.CatalogRates
	return prepared, basis, "", err
}

// WriteXiaoxiaoPendingConfiguration preserves the stored execution contract
// and the immutable price pointer on an edit that only changes percentage.
// When the same request also edits the template, retain the ordinary template
// and price safety checks instead of treating it as a policy-only save.
func WriteXiaoxiaoPendingConfiguration(ctx context.Context, tx pgx.Tx, operator, capability string, current, next CurrentConfiguration,
	executable bool) (CurrentConfiguration, error) {
	if current.Revision > 0 && current.OfferingID == next.OfferingID && equalCatalogJSON(current.Specification, next.Specification) &&
		current.BillingUnit == next.BillingUnit && equalCatalogJSON(current.PricingRule, next.PricingRule) &&
		equalCatalogJSON(current.UpstreamReference, next.UpstreamReference) {
		return advanceCurrentConfigurationRevision(ctx, tx, operator, current)
	}
	prepared, err := PrepareEditableConfiguration(ctx, tx, current, next, executable)
	if err != nil {
		return CurrentConfiguration{}, err
	}
	if err := ValidateXiaoxiaoRetainedPricing(ctx, tx, capability, current, prepared); err != nil {
		return CurrentConfiguration{}, err
	}
	return WriteCurrentConfiguration(ctx, tx, operator, current.Revision, prepared)
}

// ClearXiaoxiaoPricePolicy forgets authorization when the binding changes and
// there is no new comparable sale. It does not touch immutable price versions.
func clearXiaoxiaoPricePolicy(ctx context.Context, tx pgx.Tx, offeringID string) error {
	available, err := xiaoxiaoPricePolicyAvailable(ctx, tx)
	if err != nil || !available {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE FROM public.xiaoxiao_offering_price_policies WHERE offering_id=$1`, offeringID)
	return err
}

func repriceXiaoxiaoStatementOffering(ctx context.Context, tx pgx.Tx, target xiaoxiaoPriceTarget, policy xiaoxiaoPolicyRecord,
	observed xiaoxiaoPriceObservation, evidence XiaoxiaoPriceEvidence) (xiaoxiaoPriceTarget, xiaoxiaoPolicyRecord, error) {
	current := target.current
	hold := func(reason string) (xiaoxiaoPriceTarget, xiaoxiaoPolicyRecord, error) {
		policy.status, policy.reason = "held", reason
		return target, policy, nil
	}
	base := xiaoxiaoStatementBase(target.capability, current.Specification, evidence)
	if base == nil {
		return hold("price_unavailable")
	}
	previous := xiaoxiaoPolicyRule(current.PricingRule)
	if previous == nil || previous.Unit != base.Unit || previous.IsTwoRateToken() != base.IsTwoRateToken() {
		return hold("billing_unit_mismatch") // Do not silently change the displayed tariff shape.
	}
	var source PriceSource
	if strictJSON(current.UpstreamReference, &source) != nil || source.ModelID != target.modelID || source.SnapshotID != target.bindingReceipt {
		return hold("configuration_not_comparable")
	}
	if _, ok := source.XiaoxiaoStatementPercent(); !ok {
		return hold("configuration_not_comparable")
	}
	next, basis, reason, err := prepareXiaoxiaoMarkupCandidate(ctx, tx, target, current, observed, policy.markup)
	if err != nil {
		return target, policy, err
	}
	if reason != "" {
		return hold(reason)
	}
	// Price follow must not grant new download destinations. The server's
	// current media defaults may include more hosts than the frozen offering.
	// Keep the existing allowlist when every existing host is still allowed.
	if err := retainXiaoxiaoRepriceResultHosts(current, &next); err != nil {
		return hold("configuration_not_comparable")
	}
	if !sameXiaoxiaoStatementRepriceExecution(current, next) {
		return hold("configuration_not_comparable")
	}
	if equalCatalogJSON(current.UpstreamReference, next.UpstreamReference) && equalCatalogJSON(current.PricingRule, next.PricingRule) {
		policy.status, policy.reason, policy.basis = "unchanged", "", basis
		return target, policy, nil
	}
	previousID, _, err := readCatalogRepriceVersion(ctx, tx, target.offeringID)
	if errors.Is(err, pgx.ErrNoRows) {
		return hold("configuration_not_comparable")
	}
	if err != nil {
		return target, policy, err
	}
	// This is display evidence, not the final usage or account charge.
	evidence.BaseRule = base
	return writeXiaoxiaoCatalogPrice(ctx, tx, target, next, policy, observed, basis, evidence, previousID)
}

func retainXiaoxiaoRepriceResultHosts(current CurrentConfiguration, next *CurrentConfiguration) error {
	var old, candidate map[string]json.RawMessage
	if json.Unmarshal(current.ExecutionConstraints, &old) != nil || json.Unmarshal(next.ExecutionConstraints, &candidate) != nil || old == nil || candidate == nil {
		return ErrActivationConfiguration
	}
	if equalCatalogJSON(old["result_hosts"], candidate["result_hosts"]) {
		return nil
	}
	var previous, allowed []string
	if json.Unmarshal(old["result_hosts"], &previous) != nil || json.Unmarshal(candidate["result_hosts"], &allowed) != nil || len(previous) == 0 || len(allowed) == 0 {
		return ErrActivationConfiguration
	}
	for _, host := range previous {
		if host == "" || !slices.Contains(allowed, host) {
			return ErrActivationConfiguration
		}
	}
	candidate["result_hosts"] = old["result_hosts"]
	next.ExecutionConstraints, _ = json.Marshal(candidate)
	return nil
}

func sameXiaoxiaoStatementRepriceExecution(current, next CurrentConfiguration) bool {
	for _, configuration := range []*CurrentConfiguration{&current, &next} {
		var fields map[string]json.RawMessage
		if json.Unmarshal(configuration.ExecutionConstraints, &fields) != nil {
			return false
		}
		// Only this immutable quote projection is price-dependent. The normal
		// execution comparison still checks every request parameter and bound.
		delete(fields, "xiaoxiao_video_quote_rates")
		delete(fields, "xiaoxiao_video_tariffs")
		configuration.ExecutionConstraints, _ = json.Marshal(fields)
	}
	return sameCatalogRepriceExecution(current, next)
}

// ValidateXiaoxiaoRetainedPricing prevents a template-only edit from making a
// saved following tariff incompatible with execution. A catalog hold alone
// does not make a last-good execution contract invalid.
func ValidateXiaoxiaoRetainedPricing(ctx context.Context, tx pgx.Tx, capability string, current, next CurrentConfiguration) error {
	if platformOwnedSpecification(next.Specification) {
		return nil
	}
	if capability == "video_generation" && current.BillingUnit == string(pricing.Second) && xiaoxiaoFixedVideoConstraints(current.ExecutionConstraints) &&
		!equalCatalogJSON(current.Specification, next.Specification) {
		old, oldErr := parseQuoteContract(current.ExecutionConstraints, current.Token, pricing.Second, current.MaxPoints)
		candidate, nextErr := parseQuoteContract(next.ExecutionConstraints, next.Token, pricing.Second, next.MaxPoints)
		if oldErr != nil || nextErr != nil || !slices.Equal(old.AllowedParameters["resolution"].Values, candidate.AllowedParameters["resolution"].Values) {
			return &ActivationBlocker{Reason: "更改已生效的按秒视频分辨率时，请按当前目录价格重新保存加价比例。"}
		}
	}
	if !xiaoxiaoComparableExecution(current, capability) || xiaoxiaoComparableExecution(next, capability) {
		return nil
	}
	available, err := xiaoxiaoPricePolicyAvailable(ctx, tx)
	if err != nil || !available {
		return err
	}
	policy, err := readXiaoxiaoPolicyRecord(ctx, tx, current.OfferingID)
	if err != nil {
		return err
	}
	if policy.mode == XiaoxiaoPriceFollow {
		return &ActivationBlocker{Reason: "当前修改会使模型无法按已保存的笑笑售价计费。"}
	}
	return nil
}

func writeXiaoxiaoPolicyRecord(ctx context.Context, tx pgx.Tx, saved CurrentConfiguration, previousMode string, record xiaoxiaoPolicyRecord) error {
	_, err := tx.Exec(ctx, `INSERT INTO public.xiaoxiao_offering_price_policies AS p
		(offering_id,mode,markup_percent,authorized_by,status,reason,cost_basis)
		VALUES ($1,$2,NULLIF($3,'')::numeric,$4,$5,NULLIF($6,''),$7::jsonb)
		ON CONFLICT (offering_id) DO UPDATE SET mode=EXCLUDED.mode,markup_percent=EXCLUDED.markup_percent,
			authorized_by=EXCLUDED.authorized_by,status=EXCLUDED.status,reason=EXCLUDED.reason,cost_basis=EXCLUDED.cost_basis`,
		saved.OfferingID, record.mode, record.markup, record.authorizedBy, record.status, record.reason, record.basis)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO public.audit_events (id,actor_type,actor_id,action,resource_type,resource_id,outcome,metadata)
		VALUES (gen_random_uuid(),'operator',$1,'model.xiaoxiao_price_policy_changed','model_offering',$2,'succeeded',
			jsonb_build_object('previous_mode',$3::text,'mode',$4::text,'markup_percent',COALESCE(NULLIF($5::text,''),$7::jsonb->>'markup_percent'),
			'revision',$6::bigint,'cost_basis',$7::jsonb,'status',$8::text,'reason',NULLIF($9::text,'')))`,
		record.authorizedBy, saved.OfferingID, previousMode, record.mode, record.markup, saved.Revision, record.basis, record.status, record.reason)
	return err
}
