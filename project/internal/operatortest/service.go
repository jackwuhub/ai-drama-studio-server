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
)

var (
	ErrNotFound = errors.New("operator test not found")
	ErrConflict = errors.New("operator test key conflict")
	ErrBusy     = errors.New("operator test capacity reached")
	ErrStorage  = errors.New("operator test journal unavailable")
)

type Runner interface {
	OperatorProbeModes(context.Context, string) ([]string, error)
	PlanOperatorProbe(context.Context, string, string) (generation.OperatorProbePlan, error)
	RunOperatorProbe(context.Context, generation.OperatorProbePlan, func(generation.OperatorProbeUpdate))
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
}

type Receipt struct {
	ID             string  `json:"id"`
	ModelID        string  `json:"model_id"`
	Mode           string  `json:"mode"`
	Status         string  `json:"status"`
	Text           string  `json:"text,omitempty"`
	MediaReady     bool    `json:"media_ready"`
	Message        string  `json:"message,omitempty"`
	UpstreamStatus string  `json:"upstream_status,omitempty"`
	Input          Input   `json:"input"`
	Billing        Billing `json:"billing"`
}

type journal struct {
	Receipt
	RequestedMode string    `json:"requested_mode"`
	MIME          string    `json:"mime,omitempty"`
	Expires       time.Time `json:"expires"`
	RequestID     string    `json:"request_id,omitempty"`
	TaskID        string    `json:"task_id,omitempty"`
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
	if !terminal(j.Status) && s.active[id] == "" {
		j.Status = "submit_unknown"
		j.Billing.Status = "unavailable"
		j.Message = "服务已重启，本次测试结果待核对；请勿重新提交相同测试。"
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
	if !j.MediaReady {
		return nil, "", ErrNotFound
	}
	data, err := os.ReadFile(s.path(operator, id) + ".media")
	if err != nil {
		return nil, "", ErrNotFound
	}
	return data, j.MIME, nil
}

// Start writes and fsyncs an exclusive reservation before allowing a paid POST.
// The same operator and request key replay this journal, even after restart.
func (s *Service) Start(ctx context.Context, operator, key, model, mode string) (Receipt, error) {
	id := testID(operator, key)
	s.mu.Lock()
	defer s.mu.Unlock()
	if j, err := s.read(operator, id); err == nil {
		if j.ModelID != model || j.RequestedMode != mode {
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
	plan, err := s.Runner.PlanOperatorProbe(ctx, model, mode)
	if err != nil {
		return Receipt{}, err
	}
	if err = os.MkdirAll(s.operatorDir(operator), 0700); err != nil {
		return Receipt{}, ErrStorage
	}
	purgeExpiredMedia(s.operatorDir(operator))
	j := journal{Receipt: Receipt{ID: id, ModelID: model, Mode: plan.Mode, Status: "submitting", Input: Input{Prompt: plan.Prompt, Image: plan.ReferenceImage}, Billing: Billing{Status: "pending"}}, RequestedMode: mode}
	path := s.path(operator, id)
	if err := reserveFile(path, j); err != nil {
		return Receipt{}, ErrStorage
	}
	s.active[id] = operator
	go s.run(operator, j, plan)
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

func (s *Service) run(operator string, j journal, plan generation.OperatorProbePlan) {
	defer func() {
		_ = recover() // a runner panic must not allow automatic redispatch
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.active, j.ID)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	s.Runner.RunOperatorProbe(ctx, plan, func(u generation.OperatorProbeUpdate) {
		s.mu.Lock()
		defer s.mu.Unlock()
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
		if u.UpstreamRequestID != "" {
			j.RequestID = u.UpstreamRequestID
		}
		if u.UpstreamTaskID != "" {
			j.TaskID = u.UpstreamTaskID
		}
		if u.BillingStatus != "" {
			j.Billing = Billing{Status: u.BillingStatus, Consume: u.ConsumeUSD, Refund: u.RefundUSD, Net: u.NetUSD}
		}
		path := s.path(operator, j.ID)
		if !j.MediaReady && len(u.Media) > 0 && len(u.Media) <= 128<<20 && validMIME(u.MIME) && os.WriteFile(path+".media", u.Media, 0600) == nil {
			j.MediaReady = true
			j.MIME = u.MIME
			j.Expires = time.Now().Add(20 * time.Minute)
		}
		if raw, err := json.Marshal(j); err == nil {
			// Checkpoints and final costs must survive the reload used during development.
			persistCheckpoint(path, raw)
		}
	})
}

func persistCheckpoint(path string, raw []byte) {
	f, err := os.OpenFile(path+".tmp", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return
	}
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil && os.Rename(path+".tmp", path) == nil {
		if dir, err := os.Open(filepath.Dir(path)); err == nil {
			_ = dir.Sync()
			_ = dir.Close()
		}
	}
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
