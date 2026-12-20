package generation

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"ai-drama-studio-server/internal/aicost"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/modeltestfixture"
	"ai-drama-studio-server/internal/textstream"
)

var ErrOperatorProbePrice = errors.New("operator probe requires the exact current saved price")

type operatorProbeConnectivity struct {
	target            models.OfferingConnectivityTarget
	operator, receipt string
}

// ConnectivityProbeModes reads only the proposed activation for this saved
// price version. It never falls back to a catalog/legacy diagnostic.
func (s *Service) ConnectivityProbeModes(ctx context.Context, modelID, priceVersionID string) ([]string, error) {
	config, err := s.connectivityProbeConfig(ctx, modelID, priceVersionID)
	if err != nil {
		return nil, err
	}
	modes := probeModes(config.validation)
	if config.contract.VideoUpscale != "" {
		modes = []string{ProbeVideoUpscale}
	}
	usable := make([]string, 0, len(modes))
	lastErr := ErrOperatorProbeMode
	for _, mode := range modes {
		if _, err := newOperatorProbePlan(s, config, mode); err == nil {
			usable = append(usable, mode)
		} else {
			lastErr = err
		}
	}
	if len(usable) == 0 {
		return nil, lastErr
	}
	return usable, nil
}

func (s *Service) PlanConnectivityProbe(ctx context.Context, modelID, priceVersionID, mode string) (OperatorProbePlan, error) {
	config, err := s.connectivityProbeConfig(ctx, modelID, priceVersionID)
	if err != nil {
		return OperatorProbePlan{}, err
	}
	return newOperatorProbePlan(s, config, mode)
}

func (s *Service) connectivityProbeConfig(ctx context.Context, modelID, priceVersionID string) (operatorProbeConfig, error) {
	if s == nil || s.DB == nil {
		return operatorProbeConfig{}, ErrServiceUnavailable
	}
	if !storeUUID.MatchString(priceVersionID) {
		return operatorProbeConfig{}, ErrOperatorProbePrice
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return operatorProbeConfig{}, models.ErrCatalogStorage
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	target, err := models.ReadOfferingConnectivityTarget(ctx, tx, modelID, priceVersionID)
	if err != nil {
		return operatorProbeConfig{}, connectivityTargetError(err)
	}
	return s.executableConnectivityConfig(target)
}

func connectivityTargetError(err error) error {
	switch {
	case errors.Is(err, models.ErrOfferingUnavailable), errors.Is(err, models.ErrCatalogNotFound), errors.Is(err, models.ErrPriceDraftConflict), errors.Is(err, models.ErrReviewUnavailable):
		return ErrOperatorProbePrice
	case errors.Is(err, models.ErrCatalogInput), errors.Is(err, models.ErrActivationConfiguration), errors.Is(err, models.ErrCatalogForbidden), errors.Is(err, models.ErrActivationMigrationRequired):
		return err
	default:
		return models.ErrCatalogStorage
	}
}

func (s *Service) executableConnectivityConfig(proposed models.OfferingConnectivityTarget) (operatorProbeConfig, error) {
	a := proposed.Activation
	target := dispatchRecord{Capability: a.Capability, Model: a.UpstreamModel, Scope: a.CredentialScope,
		Catalog: a.Catalog, Constraints: a.Constraints, LedgerPriced: a.PriceSource.PriceMultiplier != ""}
	validation := proposed.Validation
	endpoint := a.Capability
	if endpoint == "text" {
		endpoint = "chat"
	}
	contract, pricing, err := readContract(target)
	if err != nil || pricing.Unit() != a.Price.Rule.Unit || !models.SupportsDispatchBilling(a.Capability, pricing.Unit(), target.LedgerPriced) ||
		a.Capability != validation.Capability || a.Endpoint != endpoint || len(target.Model) == 0 || len(target.Model) > 200 ||
		contract.VideoReferenceImage != validation.VideoReferenceImage || !matchesConnectivityWire(target, contract, proposed.WireProtocol) {
		return operatorProbeConfig{}, models.ErrActivationConfiguration
	}
	clients, ok := s.upstreamClients(target.Scope)
	if !ok || clients.Ledger == nil || (a.Capability == "text" && clients.Text == nil) || (a.Capability != "text" && clients.Media == nil) {
		return operatorProbeConfig{}, ErrServiceUnavailable
	}
	return operatorProbeConfig{target: target, validation: validation, contract: contract,
		clients: probeClients(clients), text: clients.Text, connectivity: &operatorProbeConnectivity{target: proposed}}, nil
}

func matchesConnectivityWire(target dispatchRecord, contract dispatchContract, expected string) bool {
	switch target.Capability {
	case "text":
		wire, err := contract.textWire(TextOpenAI)
		if err != nil || (wire != "" && !target.LedgerPriced) || wire == wireGeminiText && !textstream.ValidGeminiModel(target.Model) {
			return false
		}
		if wire == "" {
			wire = wireOpenAIChat
		}
		return wire == expected
	case "image_generation", "image_edit":
		wire := contract.ImageWireProtocol
		if wire == "" {
			wire = "openai_images"
		}
		return wire == expected
	case "video_generation":
		return expected == "openai_videos"
	default:
		return false
	}
}

func (p *operatorProbePrepared) configureConnectivityText(client TextUpstream) error {
	if client == nil || applyActivationTextLimit(p.body, p.contract.MaxOutputTokens) != nil {
		return models.ErrActivationConfiguration
	}
	wire, err := p.contract.textWire(TextOpenAI)
	if err != nil {
		return models.ErrActivationConfiguration
	}
	adapter, converted, err := prepareTextProtocol(TextOpenAI, wire, p.body)
	if err != nil {
		return models.ErrActivationConfiguration
	}
	p.body = converted
	p.contract.TextWireProtocol = wire
	fallback := client.Stream
	if wire == wireAnthropic {
		fallback = client.StreamMessages
	}
	p.upstream.stream = adapter.stream(client, fallback)
	return nil
}

func newOperatorUpscalePlan(s *Service, config operatorProbeConfig, mode string) (OperatorProbePlan, error) {
	if mode != "" && mode != ProbeVideoUpscale {
		return OperatorProbePlan{}, ErrOperatorProbeMode
	}
	if s.TemporaryAssets == nil {
		return OperatorProbePlan{}, ErrOperatorProbeSource
	}
	files := []aicost.VideoUpload{{Field: "videos", Data: modeltestfixture.Video()}}
	if validateVideoUpscaleUpload(files) != nil {
		return OperatorProbePlan{}, ErrOperatorProbeSource
	}
	resolution, _ := json.Marshal(config.contract.VideoUpscale)
	body := map[string]json.RawMessage{"resolution": resolution, "fps": json.RawMessage("30")}
	settings, _ := json.Marshal(body)
	req := SubmitRequest{ModelID: config.target.Model, Capability: "video_generation", rawMedia: RawVideo, videoFiles: files}
	if bindRawMediaContract(context.Background(), req, body, settings, config.contract) != nil {
		return OperatorProbePlan{}, models.ErrActivationConfiguration
	}
	body["model"], _ = json.Marshal(config.target.Model)
	prepared := &operatorProbePrepared{owner: s, mode: ProbeVideoUpscale, target: config.target, contract: config.contract,
		body: body, videoFile: files, upstream: config.clients, connectivity: config.connectivity}
	return OperatorProbePlan{Mode: ProbeVideoUpscale, ReferenceVideo: true, prepared: prepared}, nil
}

// BeginConnectivityProbe is called only after the idempotent local receipt is
// durable. The exact candidate is rechecked under the publication lock by the
// repository before its attempt is recorded. Nothing is sent upstream here.
func (s *Service) BeginConnectivityProbe(ctx context.Context, plan OperatorProbePlan, operator, receipt string) error {
	p := plan.prepared
	if s == nil || s.DB == nil || p == nil || p.owner != s || (p.connectivity == nil && p.configuredEvidence == nil) || !storeUUID.MatchString(operator) || len(receipt) != 64 || !isLowerHex(receipt) {
		return ErrServiceUnavailable
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return models.ErrCatalogStorage
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	if p.configuredEvidence != nil {
		if err := models.BeginConfiguredConnectivityAttempt(ctx, tx, *p.configuredEvidence, operator, receipt); err != nil {
			if errors.Is(err, models.ErrOfferingConnectivityRequired) {
				return ErrOperatorProbeTemplate
			}
			if errors.Is(err, models.ErrActivationMigrationRequired) || errors.Is(err, models.ErrCatalogForbidden) || errors.Is(err, models.ErrCatalogInput) {
				return err
			}
			return models.ErrCatalogStorage
		}
		if err := tx.Commit(ctx); err != nil {
			return models.ErrCatalogStorage
		}
		p.sourceOwner, p.sourceReceipt = operator, receipt
		return nil
	}
	if err := models.BeginOfferingConnectivityAttempt(ctx, tx, p.connectivity.target, operator, receipt); err != nil {
		return connectivityTargetError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return models.ErrCatalogStorage
	}
	p.connectivity.operator, p.connectivity.receipt = operator, receipt
	return nil
}

// FinishConnectivityProbe never upgrades an unknown or failed submission. The
// caller has already persisted the final provider observation in the journal.
func (s *Service) FinishConnectivityProbe(ctx context.Context, plan OperatorProbePlan, receipt, status string) error {
	p := plan.prepared
	if s == nil || s.DB == nil || p == nil || p.owner != s || receipt == "" ||
		(status != "passed" && status != "failed") || status == "passed" && !p.verified.Load() {
		return ErrServiceUnavailable
	}
	if p.configuredEvidence != nil && p.sourceReceipt == receipt {
		return models.FinishConfiguredConnectivityAttempt(ctx, s.DB, *p.configuredEvidence, receipt, status)
	}
	if p.connectivity == nil || p.connectivity.receipt != receipt {
		return ErrServiceUnavailable
	}
	return models.FinishOfferingConnectivityAttempt(ctx, s.DB, p.connectivity.target, receipt, status)
}

func (p *operatorProbePrepared) stageSource(ctx context.Context) ([]string, error) {
	operator, r := p.sourceOwner, p.sourceReceipt
	if c := p.connectivity; c != nil {
		operator, r = c.operator, c.receipt
	}
	if !storeUUID.MatchString(operator) || len(r) != 64 {
		return nil, ErrOperatorProbeSource
	}
	// This names private metadata only; signed URLs use independent random IDs.
	job := r[:8] + "-" + r[8:12] + "-" + r[12:16] + "-" + r[16:20] + "-" + r[20:32]
	ids, err := stageHostedInputs(ctx, p.owner.TemporaryAssets, strings.ToLower(operator), job, p.target.Capability,
		p.body, p.videoFile, p.reference, p.extension)
	if err != nil || len(ids) == 0 {
		return nil, ErrOperatorProbeSource
	}
	p.payload, err = json.Marshal(p.body)
	if err != nil {
		return nil, ErrOperatorProbeSource
	}
	return ids, nil
}
