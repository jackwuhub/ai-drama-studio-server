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
	"ai-drama-studio-server/internal/modeltemplate"
	"ai-drama-studio-server/internal/requestlimit"
	"ai-drama-studio-server/internal/textstream"
	"ai-drama-studio-server/internal/videoduration"
	"github.com/jackc/pgx/v5"
)

const (
	ProbeText         = "text"
	ProbeTextToImage  = "text_to_image"
	ProbeImageToImage = "image_to_image"
	ProbeTextToVideo  = "text_to_video"
	ProbeImageToVideo = "image_to_video"
	ProbeVideoUpscale = "video_upscale"

	// ProbeObservationPending means an upstream task ID is known, but no
	// definitive result was verified within the bounded observation window.
	ProbeObservationPending = "observation_pending"

	probeGenerationTimeout  = 3 * time.Minute
	probeObservationTimeout = 10 * time.Minute
	probeBillingTimeout     = 25 * time.Second
	probePollingInterval    = 2 * time.Second
	maxProbeText            = 64 << 10

	// OperatorProbeRunTimeout gives the detached journal worker time for the
	// one submission, subsequent read-only polling, ledger and checkpoints.
	OperatorProbeRunTimeout = probeGenerationTimeout + probeObservationTimeout + probeBillingTimeout + 35*time.Second
)

var (
	ErrOperatorProbeMode   = errors.New("operator probe mode not supported by model configuration")
	ErrOperatorProbeSource = errors.New("operator probe requires configured hosting for its source files")
)

// OperatorProbePlan is a single-use in-process plan, not a public request type.
// Public fields describe the receipt; dispatch uses the private snapshot.
type OperatorProbePlan struct {
	Mode, Prompt                   string
	ReferenceImage, ReferenceVideo bool
	Route                          *modeltemplate.Route
	RecordsConnectivity            bool
	prepared                       *operatorProbePrepared
}

// OperatorProbeUpdate is a full snapshot. Text is cumulative. Only verified
// media and exactly matched ledger costs are returned; empty cost fields are
// not zero costs. Upstream IDs are internal checkpoints, not public fields.
type OperatorProbeUpdate struct {
	Stage, Text, MIME, BillingStatus, ConsumeUSD, RefundUSD, NetUSD string
	Message, UpstreamStatus                                         string
	MediaStage                                                      string
	ProgressPercent                                                 *float64
	Diagnostic                                                      *OperatorProbeDiagnostic
	Media                                                           []byte
	UpstreamRequestID, UpstreamTaskID                               string
}

type operatorProbePrepared struct {
	used                       atomic.Bool
	verified                   atomic.Bool
	owner                      *Service
	mode                       string
	target                     dispatchRecord
	contract                   dispatchContract
	body                       map[string]json.RawMessage
	payload                    json.RawMessage
	reference                  []byte
	extension                  string
	videoFile                  []aicost.VideoUpload
	textImages                 []aicost.VideoUpload // validated inline parts; not persisted in receipts
	connectivity               *operatorProbeConnectivity
	configuredEvidence         *models.ConfiguredConnectivityTarget
	upstream                   operatorProbeClients
	nativeClaude               bool
	nonStreamingText           bool
	sourceOwner, sourceReceipt string
	expectedImageMIME          string
	testedTextLimit            uint64
	testedTextTemperature      json.RawMessage
}

type operatorProbeMedia interface {
	CreateImage(context.Context, json.RawMessage) (aicost.ImageResult, error)
	EditImage(context.Context, map[string]json.RawMessage, []byte, string) (aicost.ImageResult, error)
	GetImageResult(context.Context, string) (aicost.ImageResult, error)
	CreateVideoTracked(context.Context, json.RawMessage) (aicost.VideoResult, error)
	CreateVideoMultipartTracked(context.Context, json.RawMessage, []aicost.VideoUpload) (aicost.VideoResult, error)
	GetVideoStatus(context.Context, string) (aicost.VideoStatus, error)
	GetVideoContent(context.Context, string) ([]byte, error)
}

type operatorProbeClients struct {
	media           operatorProbeMedia
	editByURL       func(context.Context, map[string]json.RawMessage) (aicost.ImageResult, error)
	gemini          func(context.Context, string, string) (aicost.ImageResult, error)
	geminiReference func(context.Context, string, string, []byte) (aicost.ImageResult, error)
	stream          func(context.Context, []byte, func([]byte) error) (textstream.Result, error)
	ledger          func(context.Context, string, string) (aicosttest.UsageSummary, error)
}

type operatorProbeConfig struct {
	target       dispatchRecord
	validation   models.ValidationContract
	contract     dispatchContract
	clients      operatorProbeClients
	text         TextUpstream
	connectivity *operatorProbeConnectivity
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
		upstream.editByURL = clients.Media.EditImageByURL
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
	if config.connectivity != nil && config.contract.VideoUpscale != "" {
		return newOperatorUpscalePlan(s, config, mode)
	}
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
	if config.connectivity != nil && validation.Capability == "video_generation" {
		var seconds int
		if json.Unmarshal(body["duration"], &seconds) != nil || !videoduration.Valid(seconds) {
			return empty, &models.ActivationBlocker{Reason: "该价格版本的视频配置无法使用平台支持的测试时长。"}
		}
	}
	plan := OperatorProbePlan{Mode: mode, ReferenceImage: mode == ProbeImageToImage || mode == ProbeImageToVideo}
	p := &operatorProbePrepared{owner: s, mode: mode, target: config.target, contract: config.contract, body: body, upstream: config.clients, connectivity: config.connectivity}
	if plan.ReferenceImage {
		if config.contract.MediaInputTransport == "url" && (s.TemporaryAssets == nil || config.connectivity == nil) {
			return empty, ErrOperatorProbeSource
		}
		p.reference, p.extension, err = decodeEditImage(body["image"])
		if err != nil {
			return empty, models.ErrReviewUnavailable
		}
		delete(body, "image")
		if mode == ProbeImageToVideo {
			if config.connectivity != nil && config.contract.MediaInputTransport == "multipart" {
				field := config.contract.VideoImageField
				if field == "" {
					field = "image"
				}
				p.videoFile = []aicost.VideoUpload{{Field: field, Data: p.reference}}
				if validateVideoUploads(p.videoFile) != nil || validateVideoWithFiles(body, p.videoFile, p.contract) != nil {
					return empty, models.ErrActivationConfiguration
				}
			} else {
				putVideoReference(body, config.contract, p.reference, p.extension)
				if config.connectivity != nil && validateRawVideoSources(body, p.contract) != nil {
					return empty, models.ErrActivationConfiguration
				}
			}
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
	if mode == ProbeText && config.connectivity != nil {
		if err := p.configureConnectivityText(config.text); err != nil {
			return empty, err
		}
	}
	p.payload, err = json.Marshal(p.body)
	if err != nil || len(p.payload) > requestlimit.GenerationBytes {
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
	s.runOperatorProbeWithObservation(ctx, plan, probeGenerationTimeout, probeObservationTimeout, probeBillingTimeout, probePollingInterval, report)
}

func (s *Service) runOperatorProbeWithObservation(ctx context.Context, plan OperatorProbePlan, generateFor, observeFor, reconcileFor, interval time.Duration, report func(OperatorProbeUpdate)) {
	if report == nil {
		return
	}
	p := plan.prepared
	if s == nil || p == nil || p.owner != s || ctx.Err() != nil || p.connectivity != nil && p.connectivity.receipt == "" ||
		p.configuredEvidence != nil && p.sourceReceipt == "" {
		report(OperatorProbeUpdate{Stage: "failed", BillingStatus: "unavailable", Message: "未提交：测试计划不可用。", Diagnostic: probeDiagnostic("TEST_PLAN_UNAVAILABLE")})
		return
	}
	if !p.used.CompareAndSwap(false, true) {
		return
	}
	update := OperatorProbeUpdate{Stage: "running", BillingStatus: "pending"}
	if p.mode != ProbeText {
		update.MediaStage = "submitting"
	}
	report(update)
	work, cancel := context.WithTimeout(ctx, generateFor)
	defer cancel()
	if p.contract.MediaInputTransport == "url" && (len(p.reference) != 0 || len(p.videoFile) != 0) {
		ids, err := p.stageSource(work)
		if err != nil {
			update.Stage, update.BillingStatus, update.Message = "failed", "unavailable", "未提交：测试素材无法通过临时 HTTPS 托管。"
			update.Diagnostic = probeDiagnostic("SOURCE_HOSTING_FAILED")
			report(update)
			return
		}
		// Once a POST may have been accepted, let asynchronous fetches finish.
		// The temporary store's expiry worker handles failed/unknown attempts
		// without replay; successful attempts can discard inputs immediately.
		defer func() {
			if update.Stage == "succeeded" {
				cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				defer stop()
				_ = s.TemporaryAssets.Discard(cleanup, ids)
			}
		}()
	}
	stage, message := p.generate(ctx, work, observeFor, interval, &update, report)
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
	if stage == "succeeded" {
		p.verified.Store(true)
	}
	report(update)
}

func (p *operatorProbePrepared) generate(ctx, submit context.Context, observeFor, interval time.Duration, u *OperatorProbeUpdate, report func(OperatorProbeUpdate)) (string, string) {
	const unknown = "无法确认上游提交结果；没有自动重新提交。"
	if p.mode == ProbeText {
		var text strings.Builder
		result, err := p.upstream.stream(submit, p.payload, func(frame []byte) error {
			var content string
			switch {
			case p.nonStreamingText:
				content = probeJSONTextContent(frame, p.nativeClaude)
			case p.nativeClaude:
				content = probeClaudeContent(frame)
			default:
				content = probeTextContent(frame)
			}
			if len(content) > maxProbeText-text.Len() {
				return ErrEvidence
			}
			if content != "" {
				text.WriteString(content)
				u.Text = text.String()
				if !p.nonStreamingText {
					report(*u)
				}
			}
			return nil
		})
		u.UpstreamRequestID = result.RequestID
		if err != nil {
			if submit.Err() != nil && errors.Is(err, textstream.ErrTransport) {
				err = submit.Err()
			}
			u.Diagnostic = probeRequestDiagnostic("submit", err, result.HTTPStatus)
			if errors.Is(err, textstream.ErrProtocolConversion) {
				u.UpstreamStatus = "protocol_conversion_not_implemented"
				u.Diagnostic.Code = "PROTOCOL_CONVERSION_UNAVAILABLE"
				return "failed", "当前上游渠道未实现此模型的协议转换。请改用已验证的协议；未自动重新提交。"
			}
			// A request with visible output was submitted and accepted, but
			// the response was not fully validated. Keep the partial text and
			// reconcile the original bill without replaying the POST.
			if strings.TrimSpace(u.Text) != "" {
				u.UpstreamStatus = "response_incomplete"
				u.Diagnostic.Code = "TEXT_RESPONSE_INCOMPLETE"
				return "failed", "已收到部分文本，但上游响应未完整结束或未通过校验；未自动重新提交。"
			}
			if result.RequestID != "" {
				u.UpstreamStatus = "response_unconfirmed"
				return "failed", "已取得上游请求号，但未收到可验证的完整文本；未自动重新提交。"
			}
			return "submit_unknown", unknown
		}
		if !result.Complete || strings.TrimSpace(u.Text) == "" {
			u.Diagnostic = probeDiagnostic("TEXT_RESPONSE_INCOMPLETE")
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
				img, err = p.upstream.geminiReference(submit, p.target.Model, prompt, p.reference)
			} else {
				img, err = p.upstream.gemini(submit, p.target.Model, prompt)
			}
		} else if p.mode == ProbeImageToImage && p.contract.MediaInputTransport == "url" {
			img, err = p.upstream.editByURL(submit, p.body)
		} else if p.mode == ProbeImageToImage {
			img, err = p.upstream.media.EditImage(submit, p.body, p.reference, p.extension)
		} else {
			img, err = p.upstream.media.CreateImage(submit, p.payload)
		}
		p.releaseMediaInputs()
		u.UpstreamRequestID, u.UpstreamTaskID = img.RequestID, img.TaskID
		if err == nil {
			setProbeMediaProgress(u, img.Status, img.Progress)
			if img.TaskID == "" {
				u.MediaStage = "fetching_result"
			}
		}
		report(*u)
		if err != nil && img.TaskID == "" {
			u.Diagnostic = probeRequestDiagnostic("submit", err, 0)
			return "submit_unknown", unknown
		}
		if err != nil {
			// A partial submit reply is not completion evidence. Re-observe the
			// original task ID via the authenticated status endpoint only.
			img = aicost.ImageResult{}
		}
		if u.UpstreamTaskID == "" {
			return p.readImage(submit, interval, img, u, report)
		}
		observe, stop := context.WithTimeout(ctx, observeFor)
		defer stop()
		return p.readImage(observe, interval, img, u, report)
	}
	var video aicost.VideoResult
	var err error
	if len(p.videoFile) != 0 && p.contract.MediaInputTransport != "url" {
		video, err = p.upstream.media.CreateVideoMultipartTracked(submit, p.payload, p.videoFile)
	} else {
		video, err = p.upstream.media.CreateVideoTracked(submit, p.payload)
	}
	p.releaseMediaInputs()
	u.UpstreamRequestID, u.UpstreamTaskID = video.RequestID, video.TaskID
	if err == nil {
		setProbeMediaProgress(u, video.Status, video.Progress)
	}
	report(*u)
	if video.TaskID == "" {
		u.Diagnostic = probeRequestDiagnostic("submit", err, 0)
		return "submit_unknown", unknown
	}
	if failedUpstream(u.UpstreamStatus) {
		return probeMediaFailure(u, video.FailureCode)
	}
	observe, stop := context.WithTimeout(ctx, observeFor)
	defer stop()
	return p.readVideo(observe, interval, u, report)
}

func (p *operatorProbePrepared) releaseMediaInputs() {
	// A long observation holds a plan but doesn't need the input files,
	// payload (which can contain base64 media), or signed input URLs anymore.
	p.reference, p.videoFile, p.textImages, p.body, p.payload = nil, nil, nil, nil, nil
}

func (p *operatorProbePrepared) readImage(ctx context.Context, interval time.Duration, img aicost.ImageResult, u *OperatorProbeUpdate, report func(OperatorProbeUpdate)) (string, string) {
	var lastIssue *OperatorProbeDiagnostic
	for {
		if failedUpstream(u.UpstreamStatus) {
			return probeMediaFailure(u, img.FailureCode)
		}
		if completedUpstream(u.UpstreamStatus) || u.UpstreamTaskID == "" {
			inline := img.ImageBytes()
			data, mime, err := probeImageContent(ctx, p.target.Model, p.contract.ResultHosts, inline, img.ResultReference())
			if err == nil {
				if p.expectedImageMIME != "" && p.expectedImageMIME != mime {
					u.Diagnostic = probeDiagnostic("IMAGE_FORMAT_MISMATCH")
					return "failed", "上游已返回图片，但实际格式与本次请求不同。"
				}
				u.Media, u.MIME, u.UpstreamStatus = data, mime, "completed"
				return "succeeded", "已验证上游图片。"
			}
			if u.UpstreamTaskID == "" || len(inline) != 0 {
				u.Diagnostic = probeDiagnostic("IMAGE_RESULT_UNVERIFIED")
				return "failed", "未取得可验证的上游图片。"
			}
			lastIssue = probeDiagnostic("IMAGE_RESULT_UNVERIFIED")
		}
		if !waitProbe(ctx, interval) {
			break
		}
		next, err := p.upstream.media.GetImageResult(ctx, u.UpstreamTaskID)
		if err == nil && next.TaskID == u.UpstreamTaskID {
			img = next
			lastIssue = nil
			publishProbeProgress(u, img.Status, img.Progress, report)
		} else if ctx.Err() == nil {
			lastIssue = probeRequestDiagnostic("observe", err, 0)
		}
	}
	return probeObservationTimedOut(u, lastIssue)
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
	var lastIssue *OperatorProbeDiagnostic
	for u.UpstreamTaskID != "" {
		if failedUpstream(u.UpstreamStatus) {
			return probeMediaFailure(u, "")
		}
		if completedUpstream(u.UpstreamStatus) {
			data, err := p.upstream.media.GetVideoContent(ctx, u.UpstreamTaskID)
			if err == nil {
				if media.ValidateVideo(data) == nil {
					u.Media, u.MIME = data, "video/mp4"
					return "succeeded", "已验证上游视频。"
				}
				u.Diagnostic = probeDiagnostic("VIDEO_RESULT_INVALID")
				return "failed", "上游已返回视频文件，但未通过内容校验。"
			}
			if ctx.Err() == nil {
				lastIssue = probeRequestDiagnostic("result", err, 0)
			}
		}
		if !waitProbe(ctx, interval) {
			break
		}
		next, err := p.upstream.media.GetVideoStatus(ctx, u.UpstreamTaskID)
		if err == nil && next.TaskID == u.UpstreamTaskID {
			publishProbeProgress(u, next.Status, next.Progress, report)
			if failedUpstream(u.UpstreamStatus) {
				return probeMediaFailure(u, next.FailureCode)
			}
			lastIssue = nil
		} else if ctx.Err() == nil {
			lastIssue = probeRequestDiagnostic("observe", err, 0)
		}
	}
	return probeObservationTimedOut(u, lastIssue)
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

func probeJSONTextContent(payload []byte, anthropic bool) string {
	var reply struct {
		Choices []struct {
			Index   int
			Message struct{ Content string }
		}
		Content []struct{ Type, Text string }
	}
	if json.Unmarshal(payload, &reply) != nil {
		return ""
	}
	if anthropic {
		var text strings.Builder
		for _, block := range reply.Content {
			if block.Type == "text" {
				text.WriteString(block.Text)
			}
		}
		return text.String()
	}
	for _, choice := range reply.Choices {
		if choice.Index == 0 {
			return choice.Message.Content
		}
	}
	return ""
}

func probeClaudeContent(frame []byte) string {
	for _, line := range bytes.Split(frame, []byte{'\n'}) {
		if raw, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			var event struct {
				Type  string                      `json:"type"`
				Delta struct{ Type, Text string } `json:"delta"`
				Block struct{ Type, Text string } `json:"content_block"`
			}
			if json.Unmarshal(raw, &event) == nil {
				switch {
				case event.Type == "content_block_delta" && event.Delta.Type == "text_delta":
					return event.Delta.Text
				case event.Type == "content_block_start" && event.Block.Type == "text":
					return event.Block.Text
				}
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
