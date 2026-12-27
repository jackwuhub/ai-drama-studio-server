package operatortest

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ai-drama-studio-server/internal/generation"
)

type observationRunner interface {
	ResumeOperatorProbe(context.Context, generation.OperatorProbeObservation, generation.OperatorProbeUpdate, func(generation.OperatorProbeUpdate))
}

// Reserve at most two recovery slots at startup. Persist the claim before
// issuing reads. No old receipts lacking the original context are guessed.
func (s *Service) startRecovery() {
	runner, ok := s.Runner.(observationRunner)
	if !ok {
		return
	}
	dirs, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, dir := range dirs {
		if !dir.IsDir() || !idPattern.MatchString(dir.Name()) {
			continue
		}
		base := filepath.Join(s.dir, dir.Name())
		files, _ := os.ReadDir(base)
		for _, file := range files {
			if len(s.active) >= 2 {
				return
			}
			id, ok := strings.CutSuffix(file.Name(), ".json")
			if !ok || !file.Type().IsRegular() || !idPattern.MatchString(id) || s.active[id] != "" {
				continue
			}
			info, e := file.Info()
			if e != nil || time.Since(info.ModTime()) > receiptLifetime || info.Size() > 256<<10 {
				continue
			}
			path := filepath.Join(base, file.Name())
			raw, e := os.ReadFile(path)
			var j journal
			if e != nil || json.Unmarshal(raw, &j) != nil || j.ID != id || j.TaskID == "" || j.Observation == nil ||
				!j.Observation.MatchesReceiptMode(j.Mode) || j.ResumeUntil == nil || !j.ResumeUntil.After(time.Now()) || j.RecoveryAttempted || terminal(j.Status) {
				continue
			}
			// Reserve across API processes sharing the same journal directory.
			// An interrupted reservation is not retried, just like a persisted claim.
			claim, e := os.OpenFile(path+".recovery", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if e != nil {
				continue
			}
			if e = claim.Close(); e != nil {
				continue
			}
			j.RecoveryAttempted = true
			j.Status, j.Message = "running", "正在继续查询原测试任务，没有重新提交。"
			j.Diagnostic = nil
			if j.Connectivity == "pending" {
				j.Connectivity = "unavailable"
			}
			b, e := json.Marshal(j)
			if e != nil || persistCheckpoint(path, b) != nil {
				continue
			}
			s.active[id] = dir.Name()
			go s.resume(path, j, runner)
		}
	}
}

func (s *Service) resume(path string, j journal, runner observationRunner) {
	defer func() {
		_ = recover()
		s.mu.Lock()
		delete(s.active, j.ID)
		s.mu.Unlock()
		s.startRecovery()
	}()
	ctx, cancel := context.WithDeadline(context.Background(), *j.ResumeUntil)
	defer cancel()
	runner.ResumeOperatorProbe(ctx, *j.Observation, generation.OperatorProbeUpdate{UpstreamTaskID: j.TaskID, UpstreamRequestID: j.RequestID,
		UpstreamStatus: j.UpstreamStatus, MediaStage: j.MediaStage, ProgressPercent: j.ProgressPercent,
		BillingStatus: j.Billing.Status, ConsumeUSD: j.Billing.Consume, RefundUSD: j.Billing.Refund, NetUSD: j.Billing.Net}, func(u generation.OperatorProbeUpdate) {
		u = redactLegacyPrivateOutput(j.LegacyPrivateOutput, u)
		s.mu.Lock()
		defer s.mu.Unlock()
		if terminal(j.Status) || u.UpstreamTaskID != j.TaskID {
			return
		}
		if u.Stage != "" {
			j.Status = u.Stage
		}
		if u.Message != "" {
			j.Message = u.Message
		}
		if u.UpstreamStatus != "" {
			j.UpstreamStatus = u.UpstreamStatus
		}
		j.MediaStage, j.ProgressPercent, j.Diagnostic = u.MediaStage, u.ProgressPercent, u.Diagnostic
		if u.BillingStatus != "" {
			j.Billing = Billing{Status: u.BillingStatus, Consume: u.ConsumeUSD, Refund: u.RefundUSD, Net: u.NetUSD}
		}
		if j.Status == "succeeded" && len(u.Media) > 0 && len(u.Media) <= 128<<20 && validMIME(u.MIME) && persistCheckpoint(path+".media", u.Media) == nil {
			j.MediaReady, j.MIME, j.Expires = true, u.MIME, time.Now().Add(mediaLifetime)
		}
		if j.Status == "succeeded" && !j.MediaReady && !j.LegacyPrivateOutput {
			j.Status, j.Message = generation.ProbeObservationPending, "已查询到结果，但未能保存验证后的素材。"
			j.Diagnostic = &generation.OperatorProbeDiagnostic{Code: "RESULT_STORAGE_FAILED"}
		}
		if raw, e := json.Marshal(j); e == nil {
			_ = persistCheckpoint(path, raw)
		}
	})
}
