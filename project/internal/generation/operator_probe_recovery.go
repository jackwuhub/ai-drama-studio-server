package generation

import (
	"context"
	"strings"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/upstreammedia"
	xiao "ai-drama-studio-server/internal/xiaoxiao/contract"
)

// OperatorProbeObservation is private journal data. It deliberately cannot
// reconstruct a generation request or grant publication/test evidence.
type OperatorProbeObservation struct {
	Scope                    string              `json:"scope"`
	Model                    string              `json:"upstream_model"`
	Mode                     string              `json:"mode"`
	ResultHosts              []string            `json:"result_hosts,omitempty"`
	ExpectedImageMIME        string              `json:"expected_image_mime,omitempty"`
	QuotaPerUSD              uint64              `json:"quota_per_usd,omitempty"`
	RequestedVideoSeconds    uint64              `json:"requested_video_seconds,omitempty"`
	RequestedVideoAspect     string              `json:"requested_video_aspect,omitempty"`
	RequestedVideoResolution string              `json:"requested_video_resolution,omitempty"`
	XiaoxiaoVideo            *xiao.VideoContract `json:"xiaoxiao_video_contract,omitempty"`
	XiaoxiaoConfigured       bool                `json:"xiaoxiao_configured,omitempty"`
}

func (p OperatorProbePlan) Observation() *OperatorProbeObservation {
	q := p.prepared
	if q == nil || q.target.Scope == "" || q.target.Model == "" || !recoverableProbeMode(q.mode) {
		return nil
	}
	return &OperatorProbeObservation{Scope: q.target.Scope, Model: q.target.Model, Mode: q.mode,
		ResultHosts: append([]string(nil), q.contract.ResultHosts...), ExpectedImageMIME: q.expectedImageMIME,
		QuotaPerUSD: q.contract.Billing.QuotaPerUSD, RequestedVideoSeconds: q.requestedVideoSeconds, RequestedVideoAspect: q.requestedVideoAspect,
		RequestedVideoResolution: q.requestedVideoResolution, XiaoxiaoVideo: q.contract.XiaoxiaoVideo, XiaoxiaoConfigured: q.xiaoxiaoProbe != nil}
}

func recoverableProbeMode(mode string) bool {
	switch mode {
	case ProbeTextToImage, ProbeImageToImage, ProbeTextToVideo, ProbeImageToVideo, "video_to_video", ProbeVideoUpscale:
		return true
	}
	return false
}

// MatchesReceiptMode links the actual adapter mode to the public test form.
// Configured tests keep their form ID in receipts; a unified video form can
// choose its adapter mode based on the submitted media.
func (o OperatorProbeObservation) MatchesReceiptMode(form string) bool {
	if !recoverableProbeMode(o.Mode) {
		return false
	}
	if form == o.Mode {
		return true
	}
	switch form {
	case "image_generation":
		return o.Mode == ProbeTextToImage
	case "image_edit":
		return o.Mode == ProbeImageToImage
	case "video_generation":
		return o.Mode == ProbeTextToVideo || o.Mode == ProbeImageToVideo || o.Mode == "video_to_video"
	case "video_image_to_video":
		return o.Mode == ProbeImageToVideo
	}
	return false
}

// ResumeOperatorProbe reads the original upstream task using its original
// connection scope. No current model configuration is read and no POST exists
// on this path.
func (s *Service) ResumeOperatorProbe(ctx context.Context, o OperatorProbeObservation, u OperatorProbeUpdate, report func(OperatorProbeUpdate)) {
	if report == nil || s == nil || !recoverableProbeMode(o.Mode) || strings.TrimSpace(o.Model) == "" || len(u.UpstreamTaskID) == 0 || len(u.UpstreamTaskID) > 256 {
		return
	}
	isXiaoxiao := o.Scope == models.XiaoxiaoCatalogScope
	if isXiaoxiao {
		u.BillingStatus, u.ConsumeUSD, u.RefundUSD, u.NetUSD = "unavailable", "", "", ""
		// Only videos are asynchronous. A recoverable Xiaoxiao receipt must
		// preserve the original duration to validate completed output metadata.
		if o.XiaoxiaoVideo == nil && o.RequestedVideoAspect == "" {
			o.RequestedVideoAspect = xiao.DefaultVideoRatio // Old receipts were restricted to this ratio.
		}
		badContract := o.XiaoxiaoVideo != nil && (o.Mode != ProbeTextToVideo || o.Model != o.XiaoxiaoVideo.Model || !o.XiaoxiaoVideo.Valid() ||
			!o.XiaoxiaoVideo.OptionsValid(o.RequestedVideoSeconds, o.RequestedVideoResolution, o.RequestedVideoAspect))
		if badContract || o.XiaoxiaoVideo == nil && !o.XiaoxiaoConfigured && (o.Model != xiao.LegacyVideoModel || o.Mode != ProbeTextToVideo ||
			o.RequestedVideoSeconds < xiao.MinVideoSeconds || o.RequestedVideoSeconds > xiao.MaxVideoSeconds || !xiao.ValidVideoAspect(o.RequestedVideoAspect)) {
			u.Stage, u.Message = "failed", "原测试不符合笑笑异步视频协议，未重新提交。"
			u.Diagnostic = probeDiagnostic("TEST_PLAN_UNAVAILABLE")
			report(u)
			return
		}
	}
	if !isXiaoxiao && o.XiaoxiaoVideo != nil {
		return
	}
	clients, ok := s.upstreamClients(o.Scope)
	if !ok || clients.Media == nil {
		u.Stage, u.Message = ProbeObservationPending, "原渠道连接不可用，未继续查询或重新提交。"
		u.Diagnostic = probeDiagnostic("ORIGINAL_CHANNEL_UNAVAILABLE")
		report(u)
		return
	}
	p := operatorProbePrepared{target: dispatchRecord{Scope: o.Scope, Model: o.Model}, upstream: probeClients(clients),
		expectedImageMIME: o.ExpectedImageMIME, requestedVideoSeconds: o.RequestedVideoSeconds, requestedVideoAspect: o.RequestedVideoAspect, requestedVideoResolution: o.RequestedVideoResolution}
	p.contract.XiaoxiaoVideo = o.XiaoxiaoVideo
	p.contract.ResultHosts = append([]string(nil), o.ResultHosts...)
	p.contract.Billing.QuotaPerUSD = o.QuotaPerUSD
	if isXiaoxiao {
		p.upstream.ledger, p.contract.Billing.QuotaPerUSD = nil, 0
		if o.XiaoxiaoConfigured && o.XiaoxiaoVideo == nil {
			var found bool
			p.xiaoxiaoProbe, found = clients.Media.(xiaoxiaoConfiguredProbe)
			if !found {
				u.Stage, u.Message = ProbeObservationPending, "原渠道测试传输不可用，未重新提交。"
				u.Diagnostic = probeDiagnostic("ORIGINAL_CHANNEL_UNAVAILABLE")
				report(u)
				return
			}
		}
	}
	u.Stage, u.Message = "running", "继续查询原测试任务，未重新提交。"
	report(u)
	observe, cancel := context.WithTimeout(ctx, probeObservationTimeout)
	var stage, message string
	if o.Mode == ProbeTextToImage || o.Mode == ProbeImageToImage {
		stage, message = p.readImage(observe, probePollingInterval, upstreammedia.ImageResult{}, &u, report)
	} else {
		interval := probePollingInterval
		if p.xiaoxiaoProbe != nil || p.contract.XiaoxiaoVideo != nil {
			interval = xiaoxiaoProbePollingInterval
		}
		stage, message = p.readVideo(observe, interval, &u, report)
	}
	cancel()
	if u.BillingStatus != "matched" && u.UpstreamRequestID != "" && p.contract.Billing.QuotaPerUSD != 0 && p.upstream.ledger != nil {
		u.Stage, u.Message = "reconciling", "正在核对上游账单。"
		report(u)
		billing, stop := context.WithTimeout(ctx, probeBillingTimeout)
		p.reconcile(billing, probePollingInterval, &u)
		stop()
	}
	if u.BillingStatus != "matched" {
		u.BillingStatus = "unavailable"
	}
	u.Stage, u.Message = stage, message
	report(u)
}
