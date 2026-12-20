// Package operatortest owns the operator-only journal. It never writes to the
// user task store, Key records, or wallets.
package operatortest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/modeltemplate"
)

var (
	ErrNotFound = errors.New("operator test not found")
	ErrConflict = errors.New("operator test key conflict")
	ErrBusy     = errors.New("operator test capacity reached")
	ErrStorage  = errors.New("operator test journal unavailable")
)

type Runner interface {
	RunOperatorProbe(context.Context, generation.OperatorProbePlan, func(generation.OperatorProbeUpdate))
}

type legacyProbeRunner interface {
	OperatorProbeModes(context.Context, string) ([]string, error)
	PlanOperatorProbe(context.Context, string, string) (generation.OperatorProbePlan, error)
}

type connectivityRecorder interface {
	BeginConnectivityProbe(context.Context, generation.OperatorProbePlan, string, string) error
	FinishConnectivityProbe(context.Context, generation.OperatorProbePlan, string, string) error
}

type connectivityRunner interface {
	connectivityRecorder
	ConnectivityProbeModes(context.Context, string, string) ([]string, error)
	PlanConnectivityProbe(context.Context, string, string, string) (generation.OperatorProbePlan, error)
}

type configuredRunner interface {
	ConfiguredProbeOptions(context.Context, string, string) (generation.ConfiguredProbeOptions, error)
	PlanConfiguredProbe(context.Context, string, string, string, generation.ConfiguredProbeInput) (generation.OperatorProbePlan, error)
	BindConfiguredProbeSource(generation.OperatorProbePlan, string, string) error
}

type configuredSkillReader interface {
	ConfiguredProbeSkillOptions(context.Context, string, string) (generation.OperatorProbeSkillOptions, error)
}

type Billing struct {
	Status  string `json:"status"`
	Consume string `json:"consume_usd,omitempty"`
	Refund  string `json:"refund_usd,omitempty"`
	Net     string `json:"net_usd,omitempty"`
}

type Input struct {
	Prompt string `json:"prompt"`
	Image  bool   `json:"image,omitempty"`
	Video  bool   `json:"video,omitempty"`
}

type Receipt struct {
	ID                   string                              `json:"id"`
	ModelID              string                              `json:"model_id"`
	Mode                 string                              `json:"mode"`
	Status               string                              `json:"status"`
	Text                 string                              `json:"text,omitempty"`
	MediaReady           bool                                `json:"media_ready"`
	Message              string                              `json:"message,omitempty"`
	UpstreamStatus       string                              `json:"upstream_status,omitempty"`
	MediaStage           string                              `json:"media_stage,omitempty"`
	ProgressPercent      *float64                            `json:"progress_percent,omitempty"`
	Diagnostic           *generation.OperatorProbeDiagnostic `json:"diagnostic,omitempty"`
	Input                Input                               `json:"input"`
	Billing              Billing                             `json:"billing"`
	PriceVersionID       string                              `json:"price_version_id,omitempty"`
	TemplateVersion      int64                               `json:"template_version,omitempty"`
	UnsavedConfiguration bool                                `json:"unsaved_configuration,omitempty"`
	Route                *modeltemplate.Route                `json:"route,omitempty"`
	Stream               *bool                               `json:"stream,omitempty"`
	Connectivity         string                              `json:"connectivity_status,omitempty"`
	SkillApplied         bool                                `json:"skill_applied,omitempty"`
}

type journal struct {
	Receipt
	RequestedMode     string                               `json:"requested_mode"`
	InputDigest       string                               `json:"input_digest,omitempty"`
	MIME              string                               `json:"mime,omitempty"`
	Expires           time.Time                            `json:"expires"`
	RequestID         string                               `json:"request_id,omitempty"`
	TaskID            string                               `json:"task_id,omitempty"`
	Observation       *generation.OperatorProbeObservation `json:"observation,omitempty"`
	ResumeUntil       *time.Time                           `json:"resume_until,omitempty"`
	RecoveryAttempted bool                                 `json:"recovery_attempted,omitempty"`
}

type Service struct {
	dir    string
	Runner Runner
	mu     sync.Mutex
	active map[string]string // id → operator
}

func New(dir string, runner Runner) (*Service, error) {
	if dir == "" || runner == nil {
		return nil, ErrStorage
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, ErrStorage
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, ErrStorage
	}
	s := &Service{dir: dir, Runner: runner, active: map[string]string{}}
	if dirs, err := os.ReadDir(dir); err == nil {
		for _, d := range dirs {
			if d.IsDir() && idPattern.MatchString(d.Name()) {
				purgeExpiredMedia(filepath.Join(dir, d.Name()))
			}
		}
	}
	s.startRecovery()
	return s, nil
}

var idPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

func testID(operator, key string) string {
	sum := sha256.Sum256([]byte(operator + "\x00" + key))
	return hex.EncodeToString(sum[:])
}

func (s *Service) operatorDir(operator string) string {
	return filepath.Join(s.dir, testID(operator, "operator"))
}
func (s *Service) path(operator, id string) string {
	return filepath.Join(s.operatorDir(operator), id+".json")
}

func (s *Service) read(operator, id string) (journal, error) {
	var j journal
	if !idPattern.MatchString(id) {
		return j, ErrNotFound
	}
	raw, err := os.ReadFile(s.path(operator, id))
	if errors.Is(err, os.ErrNotExist) {
		return j, ErrNotFound
	}
	if err != nil || json.Unmarshal(raw, &j) != nil || j.ID != id {
		return journal{}, ErrStorage
	}
	if s.active[id] == "" {
		if !terminal(j.Status) && j.Status != generation.ProbeObservationPending {
			if !j.SkillApplied {
				j.Diagnostic = &generation.OperatorProbeDiagnostic{Code: "OBSERVATION_INTERRUPTED"}
			}
			if j.TaskID != "" {
				j.Status = generation.ProbeObservationPending
				j.Message = "上游已接收测试，但服务未能继续查询；没有重新提交。"
			} else {
				j.Status = "submit_unknown"
				j.Message = "服务已停止查询，无法确认上游是否已接收本次测试；请勿重新提交。"
			}
			if j.Billing.Status == "pending" {
				j.Billing.Status = "unavailable"
			}
		}
		// Older probes used the same failure message for a local timeout and
		// some invalid results. Reclassify only when a task was accepted and
		// there is no observed terminal provider status or verified artifact.
		if legacyProbeObservationTimeout(j) {
			j.Status = generation.ProbeObservationPending
			if j.Connectivity != "" {
				j.Connectivity = "unavailable"
			}
			j.Message = "上游已接收测试，但原查询未确认结果；重开记录不会继续上游查询，也不会重新提交。"
		}
		if (terminal(j.Status) || j.Status == generation.ProbeObservationPending) && j.Connectivity == "pending" {
			j.Connectivity = "unavailable"
		}
	}
	// Older receipts classified any stream error as unknown submission, even
	// when they saved partial output. Fix the presentation without rewriting it.
	if j.Mode == generation.ProbeText && j.Status == "submit_unknown" && j.RequestID != "" && j.Text != "" && j.Billing.Status == "matched" {
		j.Status = "failed"
		j.UpstreamStatus = "response_incomplete"
		j.Message = "已收到部分文本，但上游响应未完整结束或未通过校验；账单已核对，未自动重新提交。"
	}
	if !j.Expires.After(time.Now()) {
		j.MediaReady = false
	}
	return j, nil
}

func legacyProbeObservationTimeout(j journal) bool {
	if j.Status != "failed" || j.TaskID == "" || j.MediaReady ||
		(j.Message != "未在限定时间内取得可验证的上游图片。" && j.Message != "未在限定时间内取得可验证的上游视频。") {
		return false
	}
	switch j.UpstreamStatus {
	case "", "queued", "submitted", "pending", "processing", "running", "in_progress", "not_start":
		return true
	default:
		return false
	}
}

func (s *Service) Status(operator, id string) (Receipt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, err := s.read(operator, id)
	return j.Receipt, err
}

func (s *Service) Lookup(operator, key string) (Receipt, error) {
	return s.Status(operator, testID(operator, key))
}

func (s *Service) Content(operator, id string) ([]byte, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, err := s.read(operator, id)
	if err != nil {
		return nil, "", err
	}
	if j.SkillApplied || !j.MediaReady {
		return nil, "", ErrNotFound
	}
	data, err := os.ReadFile(s.path(operator, id) + ".media")
	if err != nil {
		return nil, "", ErrNotFound
	}
	return data, j.MIME, nil
}

func (s *Service) Start(ctx context.Context, operator, key, model, mode string) (Receipt, error) {
	return s.StartWithPrice(ctx, operator, key, model, mode, "")
}

func (s *Service) Modes(ctx context.Context, model, priceVersion string) ([]string, error) {
	if priceVersion == "" {
		runner, ok := s.Runner.(legacyProbeRunner)
		if !ok {
			return nil, generation.ErrServiceUnavailable
		}
		return runner.OperatorProbeModes(ctx, model)
	}
	runner, ok := s.Runner.(connectivityRunner)
	if !ok {
		return nil, generation.ErrServiceUnavailable
	}
	return runner.ConnectivityProbeModes(ctx, model, priceVersion)
}

func (s *Service) Options(ctx context.Context, model string) (generation.ConfiguredProbeOptions, error) {
	runner, ok := s.Runner.(configuredRunner)
	if !ok {
		return generation.ConfiguredProbeOptions{}, generation.ErrServiceUnavailable
	}
	return runner.ConfiguredProbeOptions(ctx, model, "")
}

func (s *Service) SkillOptions(ctx context.Context, mode, stage string) (generation.OperatorProbeSkillOptions, error) {
	runner, ok := s.Runner.(configuredSkillReader)
	if !ok {
		return generation.OperatorProbeSkillOptions{}, generation.ErrOperatorProbeSkillCatalog
	}
	return runner.ConfiguredProbeSkillOptions(ctx, mode, stage)
}

// StartConfigured binds the exact template revision, stream choice, parameters, and ordered
// files per form field to the attempt. Only the digest goes into the journal.
func (s *Service) StartConfigured(ctx context.Context, operator, key, model, mode string, input generation.ConfiguredProbeInput) (Receipt, error) {
	if input.CandidateChannel != "" && input.Template == nil {
		return Receipt{}, generation.ErrOperatorProbeInput
	}
	if input.Template == nil && input.TemplateVersion <= 0 {
		return Receipt{}, generation.ErrOperatorProbeTemplate
	}
	if input.Template != nil && (input.TemplateVersion != 0 || input.Template.ModelID != model) {
		return Receipt{}, generation.ErrOperatorProbeInput
	}
	if input.Parameters == nil || input.Stream != nil && !generation.IsConfiguredTextProbeMode(mode) {
		return Receipt{}, generation.ErrOperatorProbeInput
	}
	digest, err := configuredInputDigest(input)
	if err != nil {
		return Receipt{}, generation.ErrOperatorProbeInput
	}
	return s.start(ctx, operator, key, model, mode, "", digest, &input)
}

func configuredInputDigest(input generation.ConfiguredProbeInput) (string, error) {
	// json.Marshal orders map keys; file order within a field stays significant.
	// Hash the byte slices directly rather than serializing them into the digest input.
	files := make(map[string][][sha256.Size]byte, len(input.Files))
	for name, group := range input.Files {
		hashes := make([][sha256.Size]byte, len(group))
		for i, file := range group {
			hashes[i] = sha256.Sum256(file)
		}
		files[name] = hashes
	}
	// Explicit true and the historical omitted default identify the same
	// request. Keep their digest compatible with existing persisted attempts.
	stream := input.Stream
	if stream != nil && *stream {
		stream = nil
	}
	encoded, err := json.Marshal(struct {
		Version          int64
		Parameters       map[string]json.RawMessage
		Files            map[string][][sha256.Size]byte
		Template         *modeltemplate.Template        `json:",omitempty"`
		Stream           *bool                          `json:",omitempty"`
		Skill            *generation.OperatorProbeSkill `json:",omitempty"`
		CandidateChannel string                         `json:",omitempty"`
	}{input.TemplateVersion, input.Parameters, files, input.Template, stream, input.Skill, input.CandidateChannel})
	if err != nil {
		return "", err
	}
	// Old unpriced configured attempts were diagnostics, not connectivity
	// tests. Keep them readable, but do not replay them from a new submission.
	digest := sha256.Sum256(append([]byte("connectivity-v1\x00"), encoded...))
	return hex.EncodeToString(digest[:]), nil
}

// StartWithPrice fsyncs an exclusive reservation before recording a pending
// exact activation test and before allowing a paid POST. The same operator
// and request key replay the local journal, even after restart.
func (s *Service) StartWithPrice(ctx context.Context, operator, key, model, mode, priceVersion string) (Receipt, error) {
	return s.start(ctx, operator, key, model, mode, priceVersion, "", nil)
}

func (s *Service) start(ctx context.Context, operator, key, model, mode, priceVersion, digest string, input *generation.ConfiguredProbeInput) (Receipt, error) {
	id := testID(operator, key)
	s.mu.Lock()
	defer s.mu.Unlock()
	if j, err := s.read(operator, id); err == nil {
		if j.ModelID != model || j.RequestedMode != mode || j.PriceVersionID != priceVersion || j.InputDigest != digest {
			return Receipt{}, ErrConflict
		}
		return j.Receipt, nil
	} else if !errors.Is(err, ErrNotFound) {
		return Receipt{}, err
	}
	if len(s.active) >= 2 {
		return Receipt{}, ErrBusy
	}
	for _, owner := range s.active {
		if owner == operator {
			return Receipt{}, ErrBusy
		}
	}
	var plan generation.OperatorProbePlan
	var err error
	var connectivity connectivityRecorder
	var configured configuredRunner
	if input != nil {
		var ok bool
		if configured, ok = s.Runner.(configuredRunner); !ok {
			return Receipt{}, generation.ErrServiceUnavailable
		}
		plan, err = configured.PlanConfiguredProbe(ctx, model, "", mode, *input)
		if err == nil && (input.Template != nil || input.Skill != nil) && plan.RecordsConnectivity {
			return Receipt{}, generation.ErrOperatorProbeInput
		}
		if err == nil && plan.RecordsConnectivity {
			if connectivity, ok = s.Runner.(connectivityRecorder); !ok {
				return Receipt{}, generation.ErrServiceUnavailable
			}
		}
	} else if priceVersion == "" {
		legacy, ok := s.Runner.(legacyProbeRunner)
		if !ok {
			return Receipt{}, generation.ErrServiceUnavailable
		}
		plan, err = legacy.PlanOperatorProbe(ctx, model, mode)
	} else {
		legacy, ok := s.Runner.(connectivityRunner)
		if !ok {
			return Receipt{}, generation.ErrServiceUnavailable
		}
		connectivity = legacy
		plan, err = legacy.PlanConnectivityProbe(ctx, model, priceVersion, mode)
	}
	if err != nil {
		return Receipt{}, err
	}
	if err = os.MkdirAll(s.operatorDir(operator), 0700); err != nil {
		return Receipt{}, ErrStorage
	}
	purgeExpiredMedia(s.operatorDir(operator))
	j := journal{Receipt: Receipt{ID: id, ModelID: model, Mode: plan.Mode, Status: "submitting",
		Input: Input{Image: plan.ReferenceImage, Video: plan.ReferenceVideo}, Billing: Billing{Status: "pending"}, PriceVersionID: priceVersion}, RequestedMode: mode, InputDigest: digest}
	if input == nil {
		j.Input.Prompt = plan.Prompt
	} else {
		j.TemplateVersion = input.TemplateVersion
		j.UnsavedConfiguration = input.Template != nil
		j.SkillApplied = input.Skill != nil
		if generation.IsConfiguredTextProbeMode(mode) {
			stream := input.Stream == nil || *input.Stream
			j.Stream = &stream
		}
		if plan.Route != nil {
			route := *plan.Route
			j.Route = &route
		}
	}
	if connectivity != nil {
		j.Connectivity = "pending"
	}
	path := s.path(operator, id)
	if err := reserveFile(path, j); err != nil {
		return Receipt{}, ErrStorage
	}
	if connectivity != nil {
		err = connectivity.BeginConnectivityProbe(ctx, plan, operator, id)
		if err != nil {
			j.Connectivity = "unavailable"
			j.Message = "未提交：无法确认当前配置的连通性测试记录。"
		}
	} else if configured != nil {
		err = configured.BindConfiguredProbeSource(plan, operator, id)
		if err != nil {
			j.Message = "未提交：无法绑定本次测试的临时素材。"
		}
	}
	if err != nil {
		j.Status, j.Billing.Status = "failed", "unavailable"
		if raw, marshalErr := json.Marshal(j); marshalErr == nil {
			_ = persistCheckpoint(path, raw)
		}
		return Receipt{}, err
	}
	s.active[id] = operator
	go s.run(operator, j, plan, connectivity)
	return j.Receipt, nil
}

func terminal(status string) bool {
	return status == "succeeded" || status == "failed" || status == "submit_unknown"
}

func reserveFile(path string, j journal) error {
	raw, err := json.Marshal(j)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func (s *Service) run(operator string, j journal, plan generation.OperatorProbePlan, connectivity connectivityRecorder) {
	defer func() {
		_ = recover() // a runner panic must not allow automatic redispatch
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.active, j.ID)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), generation.OperatorProbeRunTimeout)
	defer cancel()
	s.Runner.RunOperatorProbe(ctx, plan, func(u generation.OperatorProbeUpdate) {
		// The model can echo or transform private instructions. Do not keep
		// generated text, metadata-bearing media, or free-form result fields.
		u = privateSkillUpdate(j.SkillApplied, u)
		s.mu.Lock()
		defer s.mu.Unlock()
		if terminal(j.Status) || j.Status == generation.ProbeObservationPending { // finalized journal observations are immutable
			return
		}
		if u.Stage != "" {
			j.Status = u.Stage
		}
		if u.Message != "" || terminal(j.Status) {
			j.Message = u.Message
		}
		if u.Text != "" {
			j.Text = u.Text
		}
		if u.UpstreamStatus != "" {
			j.UpstreamStatus = u.UpstreamStatus
		}
		j.MediaStage, j.ProgressPercent, j.Diagnostic = u.MediaStage, u.ProgressPercent, u.Diagnostic
		if u.UpstreamRequestID != "" {
			j.RequestID = u.UpstreamRequestID
		}
		if u.UpstreamTaskID != "" {
			j.TaskID = u.UpstreamTaskID
			if j.Observation == nil {
				j.Observation = plan.Observation()
				if j.Observation != nil {
					until := time.Now().Add(30 * time.Minute)
					j.ResumeUntil = &until
				}
			}
		}
		if u.BillingStatus != "" {
			j.Billing = Billing{Status: u.BillingStatus, Consume: u.ConsumeUSD, Refund: u.RefundUSD, Net: u.NetUSD}
		}
		if j.Status == generation.ProbeObservationPending && j.Connectivity == "pending" {
			// No provider verdict: do not write connectivity failure evidence.
			j.Connectivity = "unavailable"
		}
		path := s.path(operator, j.ID)
		if !j.MediaReady && len(u.Media) > 0 && len(u.Media) <= 128<<20 && validMIME(u.MIME) && os.WriteFile(path+".media", u.Media, 0600) == nil {
			j.MediaReady = true
			j.MIME = u.MIME
			j.Expires = time.Now().Add(20 * time.Minute)
		}
		raw, err := json.Marshal(j)
		if err != nil || persistCheckpoint(path, raw) != nil || connectivity == nil || !terminal(j.Status) {
			return
		}
		status := "failed"
		if j.Status == "succeeded" {
			status = "passed" // generation already verified complete provider output
		}
		finish, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer stop()
		if err := connectivity.FinishConnectivityProbe(finish, plan, j.ID, status); err != nil {
			j.Connectivity = "unavailable"
		} else {
			j.Connectivity = status
		}
		if raw, err := json.Marshal(j); err == nil {
			_ = persistCheckpoint(path, raw)
		}
	})
}

func privateSkillUpdate(applied bool, u generation.OperatorProbeUpdate) generation.OperatorProbeUpdate {
	if applied {
		u.Text, u.Media, u.MIME, u.UpstreamStatus, u.Message = "", nil, "", "", ""
		u.Diagnostic = nil
	}
	return u
}

func persistCheckpoint(path string, raw []byte) error {
	f, err := os.OpenFile(path+".tmp", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func validMIME(s string) bool {
	return s == "image/png" || s == "image/jpeg" || s == "image/gif" || s == "image/webp" || s == "video/mp4"
}

func purgeExpiredMedia(dir string) {
	items, _ := os.ReadDir(dir)
	for _, item := range items {
		if filepath.Ext(item.Name()) != ".media" {
			continue
		}
		if info, err := item.Info(); err == nil && time.Since(info.ModTime()) >= 20*time.Minute {
			_ = os.Remove(filepath.Join(dir, item.Name()))
		}
	}
}
