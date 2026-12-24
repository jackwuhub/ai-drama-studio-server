package generation

import (
	"context"
	"errors"
	"time"

	"ai-drama-studio-server/internal/textstream"
	"ai-drama-studio-server/internal/upstreammedia"
)

// OperatorProbeDiagnostic is safe for the operator receipt. It never contains
// err.Error(), upstream messages/IDs, request inputs, or response bodies.
type OperatorProbeDiagnostic struct {
	Code         string `json:"code"`
	UpstreamHTTP int    `json:"upstream_http_status,omitempty"`
	UpstreamCode string `json:"upstream_code,omitempty"`
}

func probeDiagnostic(code string) *OperatorProbeDiagnostic {
	return &OperatorProbeDiagnostic{Code: code}
}

func probeRequestDiagnostic(phase string, err error, httpStatus int) *OperatorProbeDiagnostic {
	var status upstreammedia.HTTPStatusError
	if errors.As(err, &status) {
		httpStatus = int(status)
	}
	if httpStatus < 100 || httpStatus > 599 {
		httpStatus = 0
	}
	if phase == "observe" {
		return &OperatorProbeDiagnostic{Code: "STATUS_QUERY_FAILED", UpstreamHTTP: httpStatus}
	}
	if phase == "result" {
		return &OperatorProbeDiagnostic{Code: "RESULT_READ_FAILED", UpstreamHTTP: httpStatus}
	}
	code := "SUBMIT_RESPONSE_INVALID"
	switch {
	case httpStatus != 0 || errors.Is(err, upstreammedia.ErrStatus) || errors.Is(err, textstream.ErrStatus):
		code = "SUBMIT_HTTP_ERROR"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		code = "SUBMIT_TIMEOUT"
	case errors.Is(err, upstreammedia.ErrTransport), errors.Is(err, textstream.ErrTransport):
		code = "SUBMIT_TRANSPORT_ERROR"
	case errors.Is(err, upstreammedia.ErrCredential), errors.Is(err, textstream.ErrCredential):
		code = "CHANNEL_CREDENTIAL_UNAVAILABLE"
	case errors.Is(err, upstreammedia.ErrImageInput), errors.Is(err, upstreammedia.ErrVideoInput), errors.Is(err, textstream.ErrRequest):
		code = "UPSTREAM_INPUT_INVALID"
	}
	return &OperatorProbeDiagnostic{Code: code, UpstreamHTTP: httpStatus}
}

func probeMediaFailure(u *OperatorProbeUpdate, upstreamCode string) (string, string) {
	// An adapter may only forward recognized codes; unknown strings are dropped
	// here too so an alternate adapter cannot put free text in the receipt.
	u.Diagnostic = &OperatorProbeDiagnostic{Code: "UPSTREAM_TASK_FAILED", UpstreamCode: upstreammedia.SafeMediaFailureCode(upstreamCode)}
	switch u.UpstreamStatus {
	case "cancelled", "canceled":
		return "failed", "上游已取消本次生成。"
	case "rejected":
		return "failed", "上游拒绝了本次生成。"
	case "content_filter":
		return "failed", "本次生成触发上游内容审核。"
	default:
		return "failed", "上游报告生成失败。"
	}
}

func probeObservationTimedOut(u *OperatorProbeUpdate, lastIssue *OperatorProbeDiagnostic) (string, string) {
	if lastIssue == nil {
		lastIssue = probeDiagnostic("OBSERVATION_TIMEOUT")
	}
	u.Diagnostic = lastIssue
	return ProbeObservationPending, "上游已接收测试，但在查询期限内未能确认结果；未再次提交。"
}

func setProbeMediaProgress(u *OperatorProbeUpdate, raw string, percent *float64) {
	u.UpstreamStatus = probeStatus(raw)
	p := upstreamProgress(u.UpstreamStatus, percent, time.Time{})
	u.MediaStage, u.ProgressPercent = p.Stage, p.Percent
}

func publishProbeProgress(u *OperatorProbeUpdate, raw string, percent *float64, report func(OperatorProbeUpdate)) {
	if probeStatus(raw) == "" {
		return
	}
	previous := *u
	setProbeMediaProgress(u, raw, percent)
	if previous.UpstreamStatus != u.UpstreamStatus || previous.MediaStage != u.MediaStage || !sameProbePercent(previous.ProgressPercent, u.ProgressPercent) {
		report(*u)
	}
}

func sameProbePercent(a, b *float64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
