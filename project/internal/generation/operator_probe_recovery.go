package generation

import (
	"context"
	"strings"

	"ai-drama-studio-server/internal/aicost"
)

// OperatorProbeObservation is private journal data. It deliberately cannot
// reconstruct a generation request or grant publication/test evidence.
type OperatorProbeObservation struct {
	Scope             string   `json:"scope"`
	Model             string   `json:"upstream_model"`
	Mode              string   `json:"mode"`
	ResultHosts       []string `json:"result_hosts,omitempty"`
	ExpectedImageMIME string   `json:"expected_image_mime,omitempty"`
	QuotaPerUSD       uint64   `json:"quota_per_usd,omitempty"`
}

func (p OperatorProbePlan) Observation() *OperatorProbeObservation {
	q := p.prepared
	if q == nil || q.target.Scope == "" || q.target.Model == "" || !recoverableProbeMode(q.mode) {
		return nil
	}
	return &OperatorProbeObservation{Scope: q.target.Scope, Model: q.target.Model, Mode: q.mode,
		ResultHosts: append([]string(nil), q.contract.ResultHosts...), ExpectedImageMIME: q.expectedImageMIME, QuotaPerUSD: q.contract.Billing.QuotaPerUSD}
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
	clients, ok := s.upstreamClients(o.Scope)
	if !ok || clients.Media == nil {
		u.Stage, u.Message = ProbeObservationPending, "原渠道连接不可用，未继续查询或重新提交。"
		u.Diagnostic = probeDiagnostic("ORIGINAL_CHANNEL_UNAVAILABLE")
		report(u)
		return
	}
	p := operatorProbePrepared{target: dispatchRecord{Scope: o.Scope, Model: o.Model}, upstream: probeClients(clients), expectedImageMIME: o.ExpectedImageMIME}
	p.contract.ResultHosts = append([]string(nil), o.ResultHosts...)
	p.contract.Billing.QuotaPerUSD = o.QuotaPerUSD
	u.Stage, u.Message = "running", "继续查询原测试任务，未重新提交。"
	report(u)
	observe, cancel := context.WithTimeout(ctx, probeObservationTimeout)
	var stage, message string
	if o.Mode == ProbeTextToImage || o.Mode == ProbeImageToImage {
		stage, message = p.readImage(observe, probePollingInterval, aicost.ImageResult{}, &u, report)
	} else {
		stage, message = p.readVideo(observe, probePollingInterval, &u, report)
	}
	cancel()
	if u.BillingStatus != "matched" && u.UpstreamRequestID != "" && o.QuotaPerUSD != 0 && p.upstream.ledger != nil {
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
