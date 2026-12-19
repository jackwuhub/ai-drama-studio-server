package generation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"strings"
	"sync/atomic"
	"time"

	"ai-drama-studio-server/internal/aicost"
	"ai-drama-studio-server/internal/aicosttest"
	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/textstream"
	"github.com/jackc/pgx/v5"
)

const (
	ProbeText         = "text"
	ProbeTextToImage  = "text_to_image"
	ProbeImageToImage = "image_to_image"
	ProbeTextToVideo  = "text_to_video"
	ProbeImageToVideo = "image_to_video"

	probeGenerationTimeout = 3 * time.Minute
	probeBillingTimeout    = 25 * time.Second
	probePollingInterval   = 2 * time.Second
	maxProbeText           = 64 << 10
)

var ErrOperatorProbeMode = errors.New("operator probe mode not supported by model configuration")

// OperatorProbePlan is a single-use in-process plan, not a public request type.
// Public fields describe only the fixed test; dispatch uses the private snapshot.
type OperatorProbePlan struct {
	Mode, Prompt   string
	ReferenceImage bool
	prepared       *operatorProbePrepared
}

// OperatorProbeUpdate is a full snapshot. Text is cumulative. Only verified
// media and exactly matched ledger costs are returned; empty cost fields are
// not zero costs. Upstream IDs are internal checkpoints, not public fields.
type OperatorProbeUpdate struct {
	Stage, Text, MIME, BillingStatus, ConsumeUSD, RefundUSD, NetUSD string
	Message, UpstreamStatus                                         string
	Media                                                           []byte
	UpstreamRequestID, UpstreamTaskID                               string
}

type operatorProbePrepared struct {
	used      atomic.Bool
	owner     *Service
	mode      string
	target    dispatchRecord
	contract  dispatchContract
	body      map[string]json.RawMessage
	payload   json.RawMessage
	reference []byte
	extension string
	upstream  operatorProbeClients
}

type operatorProbeMedia interface {
	CreateImage(context.Context, json.RawMessage) (aicost.ImageResult, error)
	EditImage(context.Context, map[string]json.RawMessage, []byte, string) (aicost.ImageResult, error)
	GetImageResult(context.Context, string) (aicost.ImageResult, error)
	CreateVideoTracked(context.Context, json.RawMessage) (aicost.VideoResult, error)
	GetVideoStatus(context.Context, string) (aicost.VideoStatus, error)
	GetVideoContent(context.Context, string) ([]byte, error)
}

type operatorProbeClients struct {
	media           operatorProbeMedia
	gemini          func(context.Context, string, string) (aicost.ImageResult, error)
	geminiReference func(context.Context, string, string, []byte) (aicost.ImageResult, error)
	stream          func(context.Context, []byte, func([]byte) error) (textstream.Result, error)
	ledger          func(context.Context, string, string) (aicosttest.UsageSummary, error)
}

type operatorProbeConfig struct {
	target     dispatchRecord
	validation models.ValidationContract
	contract   dispatchContract
	clients    operatorProbeClients
}

// OperatorProbeModes returns only modes backed by a usable server-side
// configuration. It never submits to the upstream provider.
func (s *Service) OperatorProbeModes(ctx context.Context, modelID string) ([]string, error) {
	plans, err := s.operatorProbePlans(ctx, modelID, "")
	if err != nil {
		return nil, err
	}
	supported := make([]string, 0, len(plans))
	for _, plan := range plans {
		supported = append(supported, plan.Mode)
	}
	return supported, nil
}

func (s *Service) PlanOperatorProbe(ctx context.Context, modelID, mode string) (OperatorProbePlan, error) {
	plans, err := s.operatorProbePlans(ctx, modelID, mode)
	if err != nil {
		return OperatorProbePlan{}, err
	}
	for _, plan := range plans {
		if mode == "" || plan.Mode == mode {
			return plan, nil
		}
	}
	return OperatorProbePlan{}, ErrOperatorProbeMode
}

func (s *Service) operatorProbePlans(ctx context.Context, modelID, mode string) ([]OperatorProbePlan, error) {
	if s == nil || s.DB == nil {
		return nil, ErrServiceUnavailable
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return nil, models.ErrCatalogStorage
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	var plans []OperatorProbePlan
	seen := make(map[string]bool)
	add := func(config operatorProbeConfig) {
		for _, m := range probeModes(config.validation) {
			if seen[m] {
				continue
			}
			if plan, err := newOperatorProbePlan(s, config, m); err == nil {
				plans = append(plans, plan)
				seen[m] = true
			}
		}
	}
	published, publishedErr := s.operatorPublishedProbeConfig(ctx, tx, modelID)
	if publishedErr == nil {
		add(published)
		if len(plans) > 0 && (published.validation.Capability != "image_generation" && published.validation.Capability != "image_edit" || seen[mode]) {
			return plans, nil
		}
	} else if !errors.Is(publishedErr, models.ErrReviewUnavailable) && !errors.Is(publishedErr, ErrServiceUnavailable) {
		return nil, publishedErr
	}
	// For a primary catalog image model, test each declared, wired capability
	// directly. No draft, public listing, price, or user wallet is required.
	catalog, err := models.ReadOperatorImageProbes(ctx, tx, modelID)
	if err != nil {
		return nil, err
	}
	if len(catalog) != 0 {
		clients, ok := s.upstreamClients(models.AICostPrimaryScope)
		if ok && clients.Media != nil {
			for _, config := range catalog {
				add(operatorProbeConfig{
					target:     dispatchRecord{Model: modelID, Capability: config.Validation.Capability, Scope: models.AICostPrimaryScope},
					validation: config.Validation,
					contract:   dispatchContract{ResultHosts: config.ResultHosts, ImageWireProtocol: config.WireProtocol},
					clients:    probeClients(clients),
				})
			}
		} else if len(plans) == 0 {
			return nil, ErrServiceUnavailable
		}
	}
	if len(plans) == 0 {
		if publishedErr != nil {
			return nil, publishedErr
		}
		return nil, models.ErrReviewUnavailable
	}
	return plans, nil
}

func (s *Service) operatorPublishedProbeConfig(ctx context.Context, tx pgx.Tx, modelID string) (operatorProbeConfig, error) {
	var config operatorProbeConfig
	validation, target, endpoint, err := readOperatorProbeTarget(ctx, tx, modelID)
	if err != nil {
		return config, err
	}
	wantEndpoint := validation.Capability
	if wantEndpoint == "text" {
		wantEndpoint = "chat"
	}
	if target.Capability != validation.Capability || endpoint != wantEndpoint || target.Model == "" || len(target.Model) > 200 {
		return config, models.ErrReviewUnavailable
	}
	contract, _, err := readContract(target)
	wire, wireErr := contract.textWire("")
	if err != nil || wireErr != nil || contract.VideoReferenceImage != validation.VideoReferenceImage ||
		(wire != "" && wire != wireAnthropic) {
		return config, models.ErrReviewUnavailable
	}
	clients, ok := s.upstreamClients(target.Scope)
	if !ok || clients.Ledger == nil || (target.Capability == "text" && clients.Text == nil) || (target.Capability != "text" && clients.Media == nil) {
		return config, ErrServiceUnavailable
	}
	upstream := probeClients(clients)
	contract.TextWireProtocol = wire // this internal probe only uses Chat-shaped requests
	if wire == wireAnthropic && clients.Text != nil {
		upstream.stream = clients.Text.StreamMessages
	}
	return operatorProbeConfig{target: target, validation: validation, contract: contract, clients: upstream}, nil
}

func probeClients(clients UpstreamClients) operatorProbeClients {
	var upstream operatorProbeClients
	if clients.Media != nil {
		upstream.media = clients.Media
		upstream.gemini = clients.Media.CreateGeminiImage
		upstream.geminiReference = clients.Media.CreateGeminiImageWithReference
	}
	if clients.Text != nil {
		upstream.stream = clients.Text.Stream
	}
	if clients.Ledger != nil {
		upstream.ledger = clients.Ledger.ReconcileUsage
	}
	return upstream
}

func probeModes(spec models.ValidationContract) []string {
	switch spec.Capability {
	case "text":
		return []string{ProbeText}
	case "image_generation":
		return []string{ProbeTextToImage}
	case "image_edit":
		return []string{ProbeImageToImage}
	case "video_generation":
		if spec.VideoReferenceImage {
			return []string{ProbeTextToVideo, ProbeImageToVideo}
		}
		return []string{ProbeTextToVideo}
	default:
		return nil
	}
}

func newOperatorProbePlan(s *Service, config operatorProbeConfig, mode string) (OperatorProbePlan, error) {
	var empty OperatorProbePlan
	validation := config.validation
	modes := probeModes(validation)
	if len(modes) == 0 {
		return empty, ErrOperatorProbeMode
	}
	if mode == "" {
		mode = modes[0]
	}
	if mode != modes[0] && (len(modes) != 2 || mode != modes[1]) {
		return empty, ErrOperatorProbeMode
	}
	validation.VideoReferenceImage = mode == ProbeImageToVideo
	raw, err := validationBody(validation)
	if err != nil {
		return empty, err
	}
	body, _, err := prepareGeneration(SubmitRequest{Capability: validation.Capability, Body: raw})
	if err != nil {
		return empty, models.ErrReviewUnavailable
	}
	plan := OperatorProbePlan{Mode: mode, ReferenceImage: mode == ProbeImageToImage || mode == ProbeImageToVideo}
	p := &operatorProbePrepared{owner: s, mode: mode, target: config.target, contract: config.contract, body: body, upstream: config.clients}
	if plan.ReferenceImage {
		p.reference, p.extension, err = decodeEditImage(body["image"])
		if err != nil {
			return empty, models.ErrReviewUnavailable
		}
		delete(body, "image")
		if mode == ProbeImageToVideo {
			putVideoReference(body, config.contract, p.reference, p.extension)
		}
	}
	if mode == ProbeText {
		var messages []struct{ Content string }
		if json.Unmarshal(body["messages"], &messages) != nil || len(messages) != 1 {
			return empty, models.ErrReviewUnavailable
		}
		plan.Prompt = messages[0].Content
	} else if json.Unmarshal(body["prompt"], &plan.Prompt) != nil {
		return empty, models.ErrReviewUnavailable
	}
	body["model"], _ = json.Marshal(config.target.Model)
	p.payload, err = json.Marshal(body)
	if err != nil || len(p.payload) > 1<<20 {
		return empty, models.ErrReviewUnavailable
	}
	if config.contract.TextWireProtocol == "anthropic_messages" && textstream.ValidateMessages(p.payload) != nil {
		return empty, models.ErrReviewUnavailable
	}
	plan.prepared = p
	return plan, nil
}

// RunOperatorProbe performs at most one generation POST. The caller must
// durably claim its run before invoking this function and own the detached
// context it supplies. Observe/refresh endpoints must never call this method.
func (s *Service) RunOperatorProbe(ctx context.Context, plan OperatorProbePlan, report func(OperatorProbeUpdate)) {
	s.runOperatorProbe(ctx, plan, probeGenerationTimeout, probeBillingTimeout, probePollingInterval, report)
}

func (s *Service) runOperatorProbe(ctx context.Context, plan OperatorProbePlan, generateFor, reconcileFor, interval time.Duration, report func(OperatorProbeUpdate)) {
	if report == nil {
		return
	}
	p := plan.prepared
	if s == nil || p == nil || p.owner != s || ctx.Err() != nil {
		report(OperatorProbeUpdate{Stage: "failed", BillingStatus: "unavailable", Message: "未提交：测试计划不可用。"})
		return
	}
	if !p.used.CompareAndSwap(false, true) {
		return
	}
	update := OperatorProbeUpdate{Stage: "running", BillingStatus: "pending"}
	report(update)
	work, cancel := context.WithTimeout(ctx, generateFor)
	defer cancel()
	stage, message := p.generate(work, interval, &update, report)
	cancel()
	if update.UpstreamRequestID != "" && p.contract.Billing.QuotaPerUSD != 0 && p.upstream.ledger != nil {
		update.Stage, update.Message = "reconciling", "正在核对上游账单。"
		report(update)
		billingCtx, stop := context.WithTimeout(ctx, reconcileFor)
		defer stop()
		p.reconcile(billingCtx, interval, &update)
	}
	if update.BillingStatus != "matched" {
		update.BillingStatus = "unavailable"
	}
	update.Stage, update.Message = stage, message
	report(update)
}

func (p *operatorProbePrepared) generate(ctx context.Context, interval time.Duration, u *OperatorProbeUpdate, report func(OperatorProbeUpdate)) (string, string) {
	const unknown = "无法确认上游提交结果；没有自动重新提交。"
	if p.mode == ProbeText {
		var text strings.Builder
		result, err := p.upstream.stream(ctx, p.payload, func(frame []byte) error {
			content := probeTextContent(frame)
			if len(content) > maxProbeText-text.Len() {
				return ErrEvidence
			}
			if content != "" {
				text.WriteString(content)
				u.Text = text.String()
				report(*u)
			}
			return nil
		})
		u.UpstreamRequestID = result.RequestID
		if err != nil {
			// A request with visible output was submitted and accepted, but
			// the response was not fully validated. Keep the partial text and
			// reconcile the original bill without replaying the POST.
			if strings.TrimSpace(u.Text) != "" {
				u.UpstreamStatus = "response_incomplete"
				return "failed", "已收到部分文本，但上游响应未完整结束或未通过校验；未自动重新提交。"
			}
			if result.RequestID != "" {
				u.UpstreamStatus = "response_unconfirmed"
				return "failed", "已取得上游请求号，但未收到可验证的完整文本；未自动重新提交。"
			}
			return "submit_unknown", unknown
		}
		if !result.Complete || strings.TrimSpace(u.Text) == "" {
			return "failed", "未收到可验证的完整文本。"
		}
		u.UpstreamStatus = "completed"
		return "succeeded", "已收到完整文本。"
	}
	if p.mode == ProbeTextToImage || p.mode == ProbeImageToImage {
		var img aicost.ImageResult
		var err error
		if p.contract.ImageWireProtocol == "gemini_generate_content" {
			var prompt string
			_ = json.Unmarshal(p.body["prompt"], &prompt)
			if p.mode == ProbeImageToImage {
				img, err = p.upstream.geminiReference(ctx, p.target.Model, prompt, p.reference)
			} else {
				img, err = p.upstream.gemini(ctx, p.target.Model, prompt)
			}
		} else if p.mode == ProbeImageToImage {
			img, err = p.upstream.media.EditImage(ctx, p.body, p.reference, p.extension)
		} else {
			img, err = p.upstream.media.CreateImage(ctx, p.payload)
		}
		u.UpstreamRequestID, u.UpstreamTaskID, u.UpstreamStatus = img.RequestID, img.TaskID, probeStatus(img.Status)
		report(*u)
		if err != nil && img.TaskID == "" {
			return "submit_unknown", unknown
		}
		return p.readImage(ctx, interval, img, u, report)
	}
	video, err := p.upstream.media.CreateVideoTracked(ctx, p.payload)
	u.UpstreamRequestID, u.UpstreamTaskID, u.UpstreamStatus = video.RequestID, video.TaskID, probeStatus(video.Status)
	report(*u)
	if err != nil && video.TaskID == "" {
		return "submit_unknown", unknown
	}
	return p.readVideo(ctx, interval, u, report)
}

func (p *operatorProbePrepared) readImage(ctx context.Context, interval time.Duration, img aicost.ImageResult, u *OperatorProbeUpdate, report func(OperatorProbeUpdate)) (string, string) {
	for {
		if failedUpstream(u.UpstreamStatus) {
			return "failed", "上游报告生成失败。"
		}
		if completedUpstream(u.UpstreamStatus) || u.UpstreamTaskID == "" {
			inline := img.ImageBytes()
			data, mime, err := probeImageContent(ctx, p.target.Model, p.contract.ResultHosts, inline, img.ResultReference())
			if err == nil {
				u.Media, u.MIME, u.UpstreamStatus = data, mime, "completed"
				return "succeeded", "已验证上游图片。"
			}
			if u.UpstreamTaskID == "" || len(inline) != 0 {
				break
			}
		}
		if !waitProbe(ctx, interval) {
			break
		}
		next, err := p.upstream.media.GetImageResult(ctx, u.UpstreamTaskID)
		if err == nil {
			img = next
			publishProbeStatus(u, img.Status, report)
		}
	}
	return "failed", "未在限定时间内取得可验证的上游图片。"
}

func probeImageContent(ctx context.Context, model string, hosts []string, inline []byte, ref string) ([]byte, string, error) {
	if len(inline) != 0 {
		mime, err := media.ValidateImage(inline)
		if err != nil {
			return nil, "", err
		}
		return inline, mime, nil
	}
	if ref != "" {
		return downloadImage(ctx, model, ref, hosts)
	}
	return nil, "", ErrEvidence
}

func (p *operatorProbePrepared) readVideo(ctx context.Context, interval time.Duration, u *OperatorProbeUpdate, report func(OperatorProbeUpdate)) (string, string) {
	for u.UpstreamTaskID != "" {
		if failedUpstream(u.UpstreamStatus) {
			return "failed", "上游报告生成失败。"
		}
		if completedUpstream(u.UpstreamStatus) {
			data, err := p.upstream.media.GetVideoContent(ctx, u.UpstreamTaskID)
			if err == nil {
				if media.ValidateVideo(data) == nil {
					u.Media, u.MIME = data, "video/mp4"
					return "succeeded", "已验证上游视频。"
				}
				break
			}
		}
		if !waitProbe(ctx, interval) {
			break
		}
		next, err := p.upstream.media.GetVideoStatus(ctx, u.UpstreamTaskID)
		if err == nil {
			publishProbeStatus(u, next.Status, report)
		}
	}
	return "failed", "未在限定时间内取得可验证的上游视频。"
}

func probeStatus(raw string) string {
	switch status := strings.ToLower(raw); status {
	case "queued", "submitted", "pending", "processing", "running", "in_progress", "not_start",
		"completed", "succeeded", "success", "failed", "failure", "cancelled", "canceled", "error", "rejected", "content_filter":
		return status
	default:
		return ""
	}
}

func publishProbeStatus(u *OperatorProbeUpdate, raw string, report func(OperatorProbeUpdate)) {
	if status := probeStatus(raw); status != "" && status != u.UpstreamStatus {
		u.UpstreamStatus = status
		report(*u)
	}
}

func probeTextContent(frame []byte) string {
	var data []byte
	for _, line := range bytes.Split(frame, []byte{'\n'}) {
		if value, ok := bytes.CutPrefix(bytes.TrimSuffix(line, []byte{'\r'}), []byte("data:")); ok {
			if len(data) > 0 {
				data = append(data, '\n')
			}
			data = append(data, bytes.TrimPrefix(value, []byte{' '})...)
		}
	}
	var payload struct {
		Choices []struct {
			Index int
			Delta struct{ Content string }
		}
	}
	if json.Unmarshal(data, &payload) == nil {
		for _, choice := range payload.Choices {
			if choice.Index == 0 {
				return choice.Delta.Content
			}
		}
	}
	return ""
}

func (p *operatorProbePrepared) reconcile(ctx context.Context, interval time.Duration, u *OperatorProbeUpdate) {
	quota := new(big.Int).SetUint64(p.contract.Billing.QuotaPerUSD)
	for ctx.Err() == nil {
		usage, err := p.upstream.ledger(ctx, u.UpstreamRequestID, p.target.Model)
		if err == nil && usage.LogCount > 0 && usage.QuotaPerUSD != nil && usage.QuotaPerUSD.Cmp(quota) == 0 {
			consume, refund, net, ok := probeLedgerDecimals(usage)
			if ok {
				u.BillingStatus, u.ConsumeUSD, u.RefundUSD, u.NetUSD = "matched", consume, refund, net
				return
			}
		}
		if !waitProbe(ctx, interval) {
			break
		}
	}
}

func probeLedgerDecimals(usage aicosttest.UsageSummary) (consume, refund, net string, valid bool) {
	values := []*big.Rat{usage.ConsumeUSD, usage.RefundUSD, usage.USD}
	var formatted [3]string
	for i, value := range values {
		if value == nil || value.Sign() < 0 {
			return "", "", "", false
		}
		n, exact := value.FloatPrec()
		if !exact || n > 30 {
			return "", "", "", false
		}
		formatted[i] = value.FloatString(n)
	}
	if new(big.Rat).Sub(values[0], values[1]).Cmp(values[2]) != 0 {
		return "", "", "", false
	}
	return formatted[0], formatted[1], formatted[2], true
}

func waitProbe(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return ctx.Err() == nil
	}
}
