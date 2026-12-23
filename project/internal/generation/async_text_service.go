package generation

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/jobs"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/textstream"
	"ai-drama-studio-server/internal/wallet"
	"ai-drama-studio-server/internal/workermetrics"
	"github.com/jackc/pgx/v5"
)

type AsyncTextOptions struct {
	Accepting, Dispatching bool
	Resolve                func(context.Context, string) (models.AcceptedModel, error)
	// Quota maps a trusted credential scope and upstream model to the real shared scope.
	Quota            func(string, string) (string, time.Duration)
	Envelope         cipher.AEAD
	Capacity         AsyncQueueCapacity
	DispatchInterval time.Duration
	DispatchWorkers  int
}

// ValidAsyncDispatchTuning bounds process-local scheduling. The persistent
// upstream limiter still controls the shared rate across all processes.
func ValidAsyncDispatchTuning(interval time.Duration, workers int) bool {
	return interval >= 5*time.Millisecond && interval <= time.Second && workers >= 1 && workers <= 64
}

func NewAsyncTextEnvelope(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, ErrAsyncQueueInput
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

type asyncTextTerms struct {
	Target                                     models.AcceptedModel
	ConfigToken, PriceID, Scope, UpstreamModel string
}

func asyncEnvelope(a cipher.AEAD, purpose, owner string, raw []byte) ([]byte, error) {
	nonce := make([]byte, a.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return a.Seal(append([]byte{1}, nonce...), nonce, raw, []byte(purpose+":"+owner)), nil
}

func openAsyncEnvelope(a cipher.AEAD, purpose, owner string, sealed []byte) ([]byte, error) {
	n := a.NonceSize() + 1
	if len(sealed) < n || sealed[0] != 1 {
		return nil, ErrAsyncQueueInput
	}
	return a.Open(nil, sealed[1:n], sealed[n:], []byte(purpose+":"+owner))
}

func (s *Service) asyncQueue() (AsyncQueueStore, *AsyncTextOptions, error) {
	if s == nil || s.DB == nil || s.AsyncText == nil || s.AsyncText.Envelope == nil {
		return AsyncQueueStore{}, nil, ErrServiceUnavailable
	}
	return AsyncQueueStore{DB: s.DB, Capacity: s.AsyncText.Capacity}, s.AsyncText, nil
}

func (s *Service) AdmitAsyncText(ctx context.Context, req SubmitRequest) (AsyncTextAdmission, error) {
	var out AsyncTextAdmission
	store, opts, err := s.asyncQueue()
	if err != nil || !opts.Accepting || opts.Resolve == nil || opts.Quota == nil {
		return out, ErrServiceUnavailable
	}
	if req.TextProtocol != TextOpenAI || req.Capability != "text" || req.Skill != nil || !validAsyncOwner(req.UserID, req.KeyID, false) || !validAsyncItemKey(req.IdempotencyKey) || len(req.Body) > 64<<10 {
		return out, ErrStoreInput
	}
	body, _, err := prepareGeneration(req)
	if err != nil {
		return out, err
	}
	if string(body["stream"]) == "true" {
		return out, ErrStoreInput
	}
	normal, err := json.Marshal(body)
	if err != nil {
		return out, ErrStoreInput
	}
	digest := sha256.Sum256(append([]byte(string(req.TextProtocol)+"\x00"+req.ModelID+"\x00"), normal...))
	fingerprint := hex.EncodeToString(digest[:])
	receipt, err := store.FindReplay(ctx, req.UserID, req.KeyID, req.IdempotencyKey, fingerprint)
	if err == nil {
		return AsyncTextAdmission{TaskID: receipt.ID, Replayed: true}, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	target, err := opts.Resolve(ctx, req.ModelID)
	if err != nil {
		return out, err
	}
	if !storeUUID.MatchString(target.OfferingID) || target.CallName != req.ModelID {
		return out, ErrAdmission
	}
	terms := asyncTextTerms{Target: target}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		r := repository{tx: tx}
		if err := r.lockAcceptedOffering(ctx, target, "text"); err != nil {
			return err
		}
		now, err := r.generationAdmissionTime(ctx, req.UserID, req.KeyID)
		if err != nil {
			return err
		}
		a, err := models.ReadActivationByOffering(ctx, tx, target.OfferingID, now)
		if err != nil {
			return err
		}
		if !a.CurrentConfiguration {
			return ErrAdmission
		}
		contract, _, err := readContract(dispatchRecord{Capability: "text", Model: a.UpstreamModel, Scope: a.CredentialScope, Catalog: a.Catalog, Constraints: a.Constraints, LedgerPriced: a.PriceSource.PriceMultiplier != "" && a.PriceSource.BillingMode != models.BillingResponseUsage, BillingMode: a.PriceSource.BillingMode})
		if err != nil {
			return err
		}
		wire, err := contract.textWire(TextOpenAI)
		if err != nil {
			return err
		}
		if err := validateAsyncTextIntake(body, contract, wire, a.UpstreamModel); err != nil {
			return err
		}
		terms.ConfigToken, terms.PriceID, terms.Scope, terms.UpstreamModel = a.ID, a.Price.ID, a.CredentialScope, a.UpstreamModel
		return nil
	})
	if err != nil {
		return out, err
	}
	quota, spacing := opts.Quota(terms.Scope, terms.UpstreamModel)
	if quota == "" || spacing <= 0 {
		return out, ErrServiceUnavailable
	}
	// IDs originate here, not from users or the payload being encrypted.
	var uuid [16]byte
	if _, err := rand.Read(uuid[:]); err != nil {
		return out, err
	}
	uuid[6], uuid[8] = uuid[6]&15|64, uuid[8]&63|128
	id := fmt.Sprintf("%x-%x-%x-%x-%x", uuid[:4], uuid[4:6], uuid[6:8], uuid[8:10], uuid[10:])
	sealed, err := asyncEnvelope(opts.Envelope, "request", req.UserID+":"+id, normal)
	if err != nil {
		return out, err
	}
	snapshot, _ := json.Marshal(terms)
	receipt, err = store.Enqueue(ctx, AsyncQueueIntake{ID: id, UserID: req.UserID, KeyID: req.KeyID, OfferingID: target.OfferingID, ItemKey: req.IdempotencyKey, Fingerprint: fingerprint, Protocol: string(TextOpenAI), QuotaScope: quota, AcceptanceSnapshot: snapshot, PayloadEnvelope: sealed, MaxWait: 30 * time.Minute, IdempotencyTTL: 7 * 24 * time.Hour})
	return AsyncTextAdmission{TaskID: receipt.ID, Replayed: receipt.Replayed}, err
}

// Run the same local Chat parameter and wire checks before acknowledging an
// item. Dispatch still revalidates against the frozen terms and admission rules.
// Copy the request fields so defaults, clamping and adapter changes never alter
// the persisted inbound request or its idempotency fingerprint.
func validateAsyncTextIntake(body map[string]json.RawMessage, contract dispatchContract, wire, upstreamModel string) error {
	fields := make(map[string]json.RawMessage, len(body)+1)
	for key, value := range body {
		fields[key] = value
	}
	if err := validateTextTemperature(TextOpenAI, fields, contract.PlatformTextTemperature); err != nil {
		return err
	}
	if err := applyPublishedTextDefault(TextOpenAI, fields, contract.DefaultOutputTokens); err != nil {
		return err
	}
	if _, err := constrainChatOutput(fields, contract.MaxOutputTokens, true); err != nil {
		return err
	}
	fields["model"], _ = json.Marshal(upstreamModel)
	w, _, err := prepareTextProtocol(TextOpenAI, wire, fields)
	if err == nil && w.streaming {
		return ErrStoreInput
	}
	return err
}

func (s *Service) AsyncTextTaskStatuses(ctx context.Context, owner, key string, ids []string) ([]AsyncTextTaskStatus, error) {
	store, _, err := s.asyncQueue()
	if err != nil {
		return nil, err
	}
	rows, err := store.BatchStatus(ctx, owner, key, ids)
	out := make([]AsyncTextTaskStatus, 0, len(rows))
	for _, r := range rows {
		out = append(out, AsyncTextTaskStatus{TaskID: r.ID, Status: r.Status, QueuedAt: r.QueuedAt,
			FailureCode: r.FailureCode, Delivered: r.DeliveredAt != nil, ResultState: r.ResultState,
			QueueExpiresAt: r.QueueExpiresAt, FailedAt: r.FailedAt, DeliveredAt: r.DeliveredAt, ResultExpiresAt: r.ResultExpiry})
	}
	return out, err
}

func (s *Service) AsyncTextTaskResult(ctx context.Context, owner, key, id string) (AsyncTextTaskResult, error) {
	store, opts, err := s.asyncQueue()
	if err != nil {
		return AsyncTextTaskResult{}, err
	}
	r, err := store.ReadResult(ctx, owner, key, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return AsyncTextTaskResult{}, jobs.ErrNotFound
	}
	if err != nil {
		return AsyncTextTaskResult{}, err
	}
	text, err := openAsyncEnvelope(opts.Envelope, "result", owner+":"+id, r.Envelope)
	if err != nil {
		return AsyncTextTaskResult{}, ErrServiceUnavailable
	}
	return AsyncTextTaskResult{TaskID: id, Text: string(text), ExpiresAt: r.ExpiresAt}, nil
}

var ErrTextQuota = errors.New("shared text quota temporarily exhausted")

type TextQuotaError struct{ RetryAfter time.Duration }

func (e *TextQuotaError) Error() string { return ErrTextQuota.Error() }
func (e *TextQuotaError) Unwrap() error { return ErrTextQuota }

func (s *Service) textDispatchGate(ctx, caller context.Context, scope, model string, async bool) context.Context {
	if s.AsyncText == nil || s.AsyncText.Quota == nil {
		return ctx
	}
	quota, spacing := s.AsyncText.Quota(scope, model)
	if quota == "" || spacing <= 0 {
		return ctx
	}
	store := AsyncQueueStore{DB: s.DB}
	return textstream.WithRequestGate(ctx, textstream.RequestGate{BeforeAttempt: func(ctx context.Context) error {
		if async {
			return nil
		} // The non-streaming worker has reserved this one attempt.
		queue := s.realtimeTextQueue(quota)
		err := queue.wait(ctx, caller, realtimeTextWait, func(ctx context.Context) (time.Duration, error) {
			return store.TryTextQuota(ctx, quota, spacing, TextQuotaRealtime)
		})
		if err == nil || errors.Is(err, ErrTextQuota) {
			s.realtimeTextMetrics.record(time.Now(), err == nil)
		}
		return err
	}, Observe429: func(ctx context.Context, delay time.Duration) {
		if delay <= 0 {
			delay = time.Second
		}
		delay = min(delay, 30*24*time.Hour)
		persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_ = store.DeferTextQuota(persist, quota, delay)
	}})
}

func (s *Service) RunAsyncTextDispatch(ctx context.Context, monitors ...*workermetrics.Reconciliation) {
	store, opts, err := s.asyncQueue()
	if err != nil || !opts.Dispatching || opts.Quota == nil {
		return
	}
	var monitor *workermetrics.Reconciliation
	if len(monitors) > 0 {
		monitor = monitors[0]
	}
	monitor.Heartbeat(time.Now())
	var active sync.WaitGroup
	defer func() { active.Wait(); monitor.Stop() }()
	// Workers never redrive a handed-off task. The separate reconciliation
	// lanes retain sole ownership of possibly sent calls.
	interval, concurrency := opts.DispatchInterval, opts.DispatchWorkers
	if !ValidAsyncDispatchTuning(interval, concurrency) {
		interval, concurrency = 100*time.Millisecond, 8
	}
	workers := make(chan struct{}, concurrency)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			monitor.Heartbeat(time.Now())
			select {
			case workers <- struct{}{}:
			default:
				continue
			}
			active.Add(1)
			go func() {
				defer active.Done()
				defer func() { <-workers }()
				s.dispatchAsyncText(ctx, store, opts, monitor)
			}()
		}
	}
}

// RunAsyncTextRetention never sends work or touches billing. It remains active
// on read-only instances so pausing dispatch cannot extend payload retention.
func (s *Service) RunAsyncTextRetention(ctx context.Context) {
	store, _, err := s.asyncQueue()
	if err != nil {
		return
	}
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		work, cancel := context.WithTimeout(ctx, 3*time.Second)
		err := maintainAsyncTextRetention(work, store)
		cancel()
		if err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "async text retention sweep failed")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

type asyncTextRetentionStore interface {
	Expire(context.Context, int) (int64, error)
	ExpireResults(context.Context, int) (int64, error)
}

func maintainAsyncTextRetention(ctx context.Context, store asyncTextRetentionStore) error {
	_, queueErr := store.Expire(ctx, 200)
	_, bodyErr := store.ExpireResults(ctx, 200)
	return errors.Join(queueErr, bodyErr)
}

func (s *Service) dispatchAsyncText(ctx context.Context, store AsyncQueueStore, opts *AsyncTextOptions, monitors ...*workermetrics.Reconciliation) {
	var monitor *workermetrics.Reconciliation
	if len(monitors) > 0 {
		monitor = monitors[0]
	}
	claim, err := store.Claim(ctx, 30*time.Second)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
			monitor.RecordError(workermetrics.ErrorScanFailed, time.Now())
		} else if errors.Is(err, pgx.ErrNoRows) {
			monitor.ScanRecovered(workermetrics.ErrorScanFailed, time.Now())
		}
		return
	}
	monitor.ScanRecovered(workermetrics.ErrorScanFailed, time.Now())
	monitor.StartTask(time.Now())
	defer func() { monitor.FinishTask(time.Now()) }()
	recordTaskFailure := func(err error) {
		if err != nil && !errors.Is(err, ErrAsyncClaimLost) && ctx.Err() == nil {
			monitor.RecordError(workermetrics.ErrorWorkerTaskFailed, time.Now())
		}
	}
	var terms asyncTextTerms
	if json.Unmarshal(claim.AcceptanceSnapshot, &terms) != nil || terms.Target.OfferingID != claim.OfferingID || claim.Protocol != string(TextOpenAI) {
		recordTaskFailure(ErrAsyncQueueInput)
		recordTaskFailure(store.FailClaim(ctx, claim, "INVALID_QUEUED_CONFIGURATION"))
		return
	}
	quota, spacing := opts.Quota(terms.Scope, terms.UpstreamModel)
	if quota != claim.QuotaScope || spacing <= 0 {
		recordTaskFailure(store.FailClaim(ctx, claim, "QUEUE_ROUTE_CHANGED"))
		return
	}
	owner := claim.UserID + ":" + claim.ID
	payload, err := openAsyncEnvelope(opts.Envelope, "request", owner, claim.PayloadEnvelope)
	if err != nil {
		recordTaskFailure(err)
		recordTaskFailure(store.FailClaim(ctx, claim, "QUEUE_PAYLOAD_UNREADABLE"))
		return
	}
	if err := store.MarkTextQuotaDemand(ctx, quota, TextQuotaAsync); err != nil {
		recordTaskFailure(err)
		recordTaskFailure(store.ReleaseClaim(ctx, claim))
		return
	}
	req := SubmitRequest{UserID: claim.UserID, KeyID: claim.KeyID, ModelID: terms.Target.LegacyID, AcceptedModel: terms.Target, Capability: "text", TextProtocol: TextOpenAI, IdempotencyKey: "async:" + claim.ID, Body: payload}
	var body string
	seen := false
	_, err = s.submitWithHandoff(ctx, nil, req, func(raw []byte) error {
		if seen {
			return ErrTextProtocolOutput
		}
		seen = true
		var response struct {
			Choices []struct {
				FinishReason string `json:"finish_reason"`
				Message      struct {
					Content *string `json:"content"`
				} `json:"message"`
			} `json:"choices"`
		}
		if json.Unmarshal(raw, &response) != nil || len(response.Choices) != 1 || (response.Choices[0].FinishReason != "stop" && response.Choices[0].FinishReason != "length") || response.Choices[0].Message.Content == nil || len(*response.Choices[0].Message.Content) > 4<<20 {
			return ErrTextProtocolOutput
		}
		body = *response.Choices[0].Message.Content
		return nil
	}, &asyncAdmissionHandoff{jobID: claim.ID, check: func(ctx context.Context, tx pgx.Tx, job PostpayJob) error {
		if job.activationID != terms.ConfigToken || job.Price.ID != terms.PriceID || job.UpstreamModel != terms.UpstreamModel || job.CredentialScope != terms.Scope {
			return ErrStoreConflict
		}
		if err := LockAsyncClaimTx(ctx, tx, claim); err != nil {
			return err
		}
		delay, err := TryTextQuotaTx(ctx, tx, quota, spacing, TextQuotaAsync)
		if err != nil {
			return err
		}
		if delay > 0 {
			return &TextQuotaError{RetryAfter: delay}
		}
		return HandoffAsyncClaimTx(ctx, tx, claim)
	}, result: func(ctx context.Context) error {
		if !seen {
			return ErrAsyncResultPending
		}
		sealed, err := asyncEnvelope(opts.Envelope, "result", owner, []byte(body))
		if err != nil {
			return err
		}
		return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error { return SaveAsyncTextResultTx(ctx, tx, claim.ID, sealed, 24*time.Hour) })
	}})
	if err == nil {
		return
	}
	// These writes only succeed for the current still-unhanded claim. An
	// uncertain or committed handoff is never reset or issued a second POST.
	if errors.Is(err, wallet.ErrInsufficientPoints) || errors.Is(err, apikey.ErrLimit) {
		recordTaskFailure(store.FailClaim(ctx, claim, "QUEUE_INSUFFICIENT_QUOTA"))
	} else if errors.Is(err, ErrStoreConflict) || errors.Is(err, ErrStoreInput) || errors.Is(err, ErrAdmission) || errors.Is(err, models.ErrReviewUnavailable) || errors.Is(err, apikey.ErrModel) {
		recordTaskFailure(store.FailClaim(ctx, claim, "QUEUE_ADMISSION_CHANGED"))
	} else {
		var quotaErr *TextQuotaError
		if !errors.As(err, &quotaErr) {
			recordTaskFailure(err)
		}
		recordTaskFailure(store.ReleaseClaim(ctx, claim))
	}
}
