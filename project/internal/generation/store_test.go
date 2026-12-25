package generation

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	testUser        = "11111111-1111-4111-8111-111111111111"
	testQuote       = "22222222-2222-4222-8222-222222222222"
	testJob         = "33333333-3333-4333-8333-333333333333"
	testCall        = "44444444-4444-4444-8444-444444444444"
	testReservation = "55555555-5555-4555-8555-555555555555"
	testKey         = "66666666-6666-4666-8666-666666666666"
	testOffering    = "77777777-7777-4777-8777-777777777777"
	testPrice       = "88888888-8888-4888-8888-888888888888"
	testReview      = "99999999-9999-4999-8999-999999999999"
)

type storeRow struct {
	err    error
	values []any
}

func (r storeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if len(dest) != len(r.values) {
		panic("unexpected scan width")
	}
	for i, value := range r.values {
		reflect.ValueOf(dest[i]).Elem().Set(reflect.ValueOf(value))
	}
	return nil
}

type storeStep struct {
	sql       string
	row       storeRow
	queryArgs func([]any)
	exec      func([]any) (pgconn.CommandTag, error)
}

type storeTx struct {
	pgx.Tx
	t       *testing.T
	steps   []storeStep
	queries []string
}

func (tx *storeTx) next(sql string) storeStep {
	tx.t.Helper()
	if len(tx.steps) == 0 || !strings.Contains(sql, tx.steps[0].sql) {
		tx.t.Fatalf("unexpected SQL: %s", sql)
	}
	step := tx.steps[0]
	tx.steps = tx.steps[1:]
	return step
}

func (tx *storeTx) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	if strings.Contains(sql, "to_regclass('public.model_current_configurations')") &&
		(len(tx.steps) == 0 || !strings.Contains(sql, tx.steps[0].sql)) {
		return storeRow{values: []any{false}} // Existing fixtures represent pre-cutover schemas.
	}
	step := tx.next(sql)
	if step.queryArgs != nil {
		step.queryArgs(args)
	}
	return step.row
}

type storeRows struct {
	pgx.Rows
	row  storeRow
	done bool
}

func (r *storeRows) Next() bool {
	if r.done {
		return false
	}
	r.done = true
	return true
}

func (r *storeRows) Scan(dest ...any) error { return r.row.Scan(dest...) }
func (r *storeRows) Close()                 {}
func (r *storeRows) Err() error             { return nil }

func (tx *storeTx) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	tx.queries = append(tx.queries, sql)
	return &storeRows{row: tx.next(sql).row}, nil
}

func (tx *storeTx) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	step := tx.next(sql)
	if step.exec == nil {
		tx.t.Fatalf("unexpected write: %s", sql)
	}
	return step.exec(args)
}

func storeRequest() ReserveRequest {
	return ReserveRequest{UserID: testUser, QuoteID: testQuote, IdempotencyKey: "create-1",
		RequestFingerprint: strings.Repeat("a", 64), RequestParameters: []byte(`{}`)}
}

func rowStep(sql string, values ...any) storeStep {
	return storeStep{sql: sql, row: storeRow{values: values}}
}

func walletFundingStep(t *testing.T, minimum, available string) storeStep {
	t.Helper()
	parsed, err := wallet.ParseAmount(available)
	if err != nil {
		t.Fatal(err)
	}
	want, err := wallet.ParseAmount(minimum)
	if err != nil {
		t.Fatal(err)
	}
	step := rowStep("SELECT available_points>0 AND available_points >= $2::text::numeric",
		parsed.Sign() > 0 && parsed.Cmp(want) >= 0)
	step.queryArgs = func(args []any) {
		t.Helper()
		if !reflect.DeepEqual(args, []any{testUser, want.String()}) {
			t.Fatalf("unexpected wallet funding requirement: %v; expected %s", args, want.String())
		}
	}
	return step
}

func admissionSchemaStep(activation, current, quotes bool) storeStep {
	return rowStep("SELECT\n    to_regclass('public.quote_usage_evidence')", quotes, activation, current)
}

func activationSchemaStep(available bool) storeStep {
	return rowStep("to_regclass('public.model_activation_contracts')", available)
}

func lockKeyForAdmissionStep() storeStep {
	return rowStep("FROM public.api_keys WHERE id=$1 AND user_id=$2 FOR SHARE", 1)
}

func admissionTimeStep(keyID string, now time.Time) storeStep {
	if keyID != "" {
		return rowStep("SELECT clock_timestamp()", now)
	}
	return rowStep("FROM public.user_activation_entitlements", now)
}

func writeStep(sql string) storeStep {
	return storeStep{sql: sql, exec: func([]any) (pgconn.CommandTag, error) { return pgconn.NewCommandTag("UPDATE 1"), nil }}
}

func initialStoreSteps() []storeStep {
	return []storeStep{
		rowStep("FROM public.users", true),
		{sql: "LEFT JOIN public.upstream_calls", row: storeRow{err: pgx.ErrNoRows}},
	}
}

func TestBrowserGenerationStillRequiresActivation(t *testing.T) {
	req := PostpayRequest{ReserveRequest: storeRequest(), ModelID: "public-text", Capability: "text", Endpoint: "chat"}
	req.QuoteID = ""
	tx := &storeTx{t: t, steps: append(initialStoreSteps(), admissionSchemaStep(false, false, true),
		rowStep("public.model_offerings", testOffering), storeStep{sql: "public.user_activation_entitlements", row: storeRow{err: pgx.ErrNoRows}})}
	if _, err := (Store{}).AdmitPostpayTx(t.Context(), tx, req); !errors.Is(err, ErrAdmission) || len(tx.steps) != 0 {
		t.Fatalf("browser admission: %v, remaining steps %d", err, len(tx.steps))
	}
}

func TestPostpayRequestPricedTextHoldsOneRequest(t *testing.T) {
	req := PostpayRequest{ReserveRequest: storeRequest(), ModelID: "public-text", Capability: "text", Endpoint: "chat"}
	req.QuoteID = ""
	for _, available := range []string{"2.000001", "2.000000"} {
		steps := append(initialStoreSteps(),
			admissionSchemaStep(false, false, true),
			rowStep("public.model_offerings", testOffering),
			rowStep("public.user_activation_entitlements", time.Now()),
			rowStep("FOR SHARE OF p,c,t", testPrice, testOffering, []byte(`{"unit":"request","per_request":"2.000001"}`), "scope"),
			rowStep("WITH eligible AS", "upstream-text", testReview, "scope", []byte(`{}`), "99.000000", []byte(`{}`), models.PriceSource{PriceMultiplier: "2"}),
			walletFundingStep(t, "2.000001", available),
		)
		wantErr := error(wallet.ErrInsufficientPoints)
		if available == "2.000001" {
			wantErr = nil
			steps = append(steps, rowStep("INSERT INTO public.generation_jobs", testJob), rowStep("INSERT INTO public.upstream_calls", testCall))
			steps = append(steps, postpayWalletSteps(available)...)
			steps = append(steps, writeStep("UPDATE public.wallets"), storeStep{sql: "INSERT INTO public.wallet_ledger", exec: func(args []any) (pgconn.CommandTag, error) {
				if args[2] != "generation_reserve" || args[3] != testJob || args[4] != "-2.000001" || args[5] != "2.000001" || args[6] != "0.000000" {
					t.Fatalf("wrong ledger posting: %v", args)
				}
				return pgconn.NewCommandTag("INSERT 0 1"), nil
			}})
		}
		tx := &storeTx{t: t, steps: steps}
		got, err := (Store{}).AdmitPostpayTx(context.Background(), tx, req)
		if !errors.Is(err, wantErr) || len(tx.steps) != 0 || (err == nil && (got.JobID != testJob || got.QuotedUsage != (pricing.Usage{Requests: 1}))) {
			t.Fatalf("available=%s got %+v err=%v remaining steps=%d", available, got, err, len(tx.steps))
		}
	}

	tx := &storeTx{t: t, steps: []storeStep{
		rowStep("FOR NO KEY UPDATE", true),
		rowStep("LEFT JOIN public.upstream_calls", testJob, "", testCall, req.RequestFingerprint, "", "", true),
	}}
	got, err := (Store{}).AdmitPostpayTx(context.Background(), tx, req)
	if err != nil || !got.Replayed || got.JobID != testJob || len(tx.steps) != 0 {
		t.Fatalf("replay: got %+v err=%v remaining steps=%d", got, err, len(tx.steps))
	}
}

func TestPostpayTokenTextDoesNotHoldWalletFunds(t *testing.T) {
	req := PostpayRequest{ReserveRequest: storeRequest(), ModelID: "public-text", Capability: "text", Endpoint: "chat"}
	req.QuoteID = ""
	tx := &storeTx{t: t, steps: append(initialStoreSteps(),
		admissionSchemaStep(false, false, true),
		rowStep("public.model_offerings", testOffering),
		rowStep("public.user_activation_entitlements", time.Now()),
		rowStep("FOR SHARE OF p,c,t", testPrice, testOffering, []byte(`{"unit":"token","per_1000_uncached_input":"1","per_1000_output":"2","per_1000_cache_read":"0","per_1000_cache_write":"0"}`), "scope"),
		rowStep("WITH eligible AS", "upstream-text", testReview, "scope", []byte(`{}`), "99.000000", []byte(`{}`), models.PriceSource{PriceMultiplier: "2"}),
		walletFundingStep(t, "0", "0.000001"),
		rowStep("INSERT INTO public.generation_jobs", testJob),
		rowStep("INSERT INTO public.upstream_calls", testCall),
	)}
	job, err := (Store{}).AdmitPostpayTx(t.Context(), tx, req)
	if err != nil || job.JobID != testJob || len(tx.steps) != 0 {
		t.Fatalf("token admission: %+v, %v, remaining steps %d", job, err, len(tx.steps))
	}
}

func TestStreamingTokenTextHoldsOnePoint(t *testing.T) {
	req := PostpayRequest{ReserveRequest: storeRequest(), ModelID: "public-text", Capability: "text", Endpoint: "chat", textStream: true}
	req.QuoteID = ""
	for _, balance := range []string{"0.999999", "1.000000"} {
		steps := append(initialStoreSteps(),
			admissionSchemaStep(false, false, true),
			rowStep("public.model_offerings", testOffering),
			rowStep("public.user_activation_entitlements", time.Now()),
			rowStep("FOR SHARE OF p,c,t", testPrice, testOffering, []byte(`{"unit":"token","per_1000_uncached_input":"1","per_1000_output":"2","per_1000_cache_read":"0","per_1000_cache_write":"0"}`), "scope"),
			rowStep("WITH eligible AS", "upstream-text", testReview, "scope", []byte(`{}`), "99.000000", []byte(`{}`), models.PriceSource{PriceMultiplier: "2"}),
			walletFundingStep(t, "1", balance),
		)
		if balance == "1.000000" {
			steps = append(steps, rowStep("INSERT INTO public.generation_jobs", testJob), rowStep("INSERT INTO public.upstream_calls", testCall))
			steps = append(steps, postpayWalletSteps(balance)...)
			steps = append(steps, writeStep("UPDATE public.wallets"), storeStep{sql: "INSERT INTO public.wallet_ledger", exec: func(args []any) (pgconn.CommandTag, error) {
				if args[2] != "generation_reserve" || args[4] != "-1.000000" || args[5] != "1.000000" {
					t.Fatalf("wrong streaming hold: %v", args)
				}
				return pgconn.NewCommandTag("INSERT 0 1"), nil
			}})
		}
		tx := &storeTx{t: t, steps: steps}
		job, err := (Store{}).AdmitPostpayTx(t.Context(), tx, req)
		if balance == "0.999999" && !errors.Is(err, wallet.ErrInsufficientPoints) ||
			balance == "1.000000" && (err != nil || job.JobID != testJob) || len(tx.steps) != 0 {
			t.Fatalf("balance=%s job=%+v err=%v remaining=%d", balance, job, err, len(tx.steps))
		}
	}
}

func TestPostpayLegacyRequestPricedMediaMustCoverVerifiedQuote(t *testing.T) {
	const capability = "image_generation"
	const modelID = "legacy-request-priced-image"
	const quote = "2.000001"
	now := time.Now().UTC()
	rule := []byte(`{"unit":"request","per_request":"2.000001"}`)
	constraints := []byte(`{"quote_contract":{"fixed_maximum":1,"platform_maximum":1,"parameters":{}}}`)
	contract := pricing.Contract{ID: testReview, Reviewed: true, TestPassed: true, Unit: pricing.Request,
		FixedMaximum: 1, PlatformMaximum: 1, ReviewMaxPoints: quote, AllowedParameters: map[string]pricing.ParameterSpec{}}
	price := pricing.Version{ID: testPrice, OfferingID: testOffering, Rule: pricing.Rule{Unit: pricing.Request, PerRequest: quote}}
	req := PostpayRequest{ReserveRequest: storeRequest(), ModelID: modelID, Capability: capability, Endpoint: capability}
	bounds, err := pricing.DeriveBounds(contract, price, req.RequestParameters)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		balance string
		wantErr error
	}{{quote, nil}, {"2.000000", wallet.ErrInsufficientPoints}} {
		t.Run(tc.balance, func(t *testing.T) {
			usage := []byte(`{"requests":1}`)
			steps := append(initialStoreSteps(), admissionSchemaStep(false, false, true), rowStep("public.model_offerings", testOffering),
				admissionTimeStep(req.KeyID, now),
				rowStep("FROM public.quotes", testOffering, testPrice, quote, quote, now.Add(time.Minute), false), activationSchemaStep(false),
				rowStep("FOR SHARE OF p", testOffering, modelID, "Legacy image", "", capability, []byte(`{"n":1}`),
					"request", "points per request", quote, testReview, constraints, testPrice, 1, now.Add(-time.Minute), (*time.Time)(nil), rule),
				rowStep("JOIN public.quote_usage_evidence", usage, usage, []byte(req.RequestParameters), bounds.Fingerprint),
				rowStep("WITH eligible AS", "upstream-image", testReview, "scope", constraints, quote, []byte(`{}`), models.PriceSource{}),
				walletFundingStep(t, quote, tc.balance))
			if tc.wantErr == nil {
				intent := rowStep("INSERT INTO public.generation_jobs", testJob)
				intent.queryArgs = func(args []any) {
					if args[9] != quote || args[10] != quote {
						t.Fatalf("legacy hold must equal the verified fixed fee: %v", args)
					}
				}
				steps = append(steps, writeStep("UPDATE public.quotes"), intent, rowStep("INSERT INTO public.upstream_calls", testCall))
				steps = append(steps, postpayWalletSteps(tc.balance)...)
				steps = append(steps, writeStep("UPDATE public.wallets"), storeStep{sql: "INSERT INTO public.wallet_ledger", exec: func(args []any) (pgconn.CommandTag, error) {
					if args[2] != "generation_reserve" || args[3] != testJob || args[4] != "-"+quote || args[5] != quote || args[6] != "0.000000" {
						t.Fatalf("incorrect legacy hold posting: %v", args)
					}
					return pgconn.NewCommandTag("INSERT 1"), nil
				}})
			}
			tx := &storeTx{t: t, steps: steps}
			job, err := (Store{}).AdmitPostpayTx(t.Context(), tx, req)
			if !errors.Is(err, tc.wantErr) || (job.JobID == testJob) != (tc.wantErr == nil) || len(tx.steps) != 0 {
				t.Fatalf("job=%+v err=%v want=%v remaining=%d", job, err, tc.wantErr, len(tx.steps))
			}
		})
	}
}

func TestPostpayRejectsNonpositiveWalletBeforeDispatchIntent(t *testing.T) {
	for _, tc := range []struct{ key, balance string }{{"", "0"}, {testKey, "-0.000001"}} {
		key := tc.key
		req := PostpayRequest{ReserveRequest: storeRequest(), ModelID: "public-text", Capability: "text", Endpoint: "chat"}
		req.QuoteID, req.KeyID = "", key
		steps := append(initialStoreSteps(),
			admissionSchemaStep(false, false, true),
			rowStep("public.model_offerings", testOffering),
			admissionTimeStep(key, time.Now()),
			rowStep("FOR SHARE OF p,c,t", testPrice, testOffering, []byte(`{"unit":"token","per_1000_uncached_input":"1","per_1000_output":"2","per_1000_cache_read":"0","per_1000_cache_write":"0"}`), "scope"),
			rowStep("WITH eligible AS", "upstream-text", testReview, "scope", []byte(`{}`), "99.000000", []byte(`{}`), models.PriceSource{PriceMultiplier: "2"}),
		)
		if key != "" {
			steps = append(steps, lockKeyForAdmissionStep(), rowStep("k.model_access_mode", true))
		}
		steps = append(steps, walletFundingStep(t, "0", tc.balance))
		tx := &storeTx{t: t, steps: steps}
		job, err := (Store{}).AdmitPostpayTx(t.Context(), tx, req)
		if !errors.Is(err, wallet.ErrInsufficientPoints) || job.JobID != "" || len(tx.steps) != 0 {
			t.Fatalf("key=%v: job=%+v err=%v remaining=%d", key != "", job, err, len(tx.steps))
		}
	}
}

func TestStoreRejectsMissingTrustedQuoteUsageWithoutMutation(t *testing.T) {
	tx := &storeTx{t: t, steps: append(initialStoreSteps(), rowStep("public.schema_migrations", false))}
	result, err := (Store{}).ReserveTx(context.Background(), tx, storeRequest())
	if !errors.Is(err, ErrQuoteUsageUnavailable) || result != (ReservedJob{}) || len(tx.steps) != 0 {
		t.Fatalf("unexpected admission: %+v %v steps left=%d", result, err, len(tx.steps))
	}
}

func TestStoreRejectsInvalidInputBeforeQueries(t *testing.T) {
	for _, mutate := range []func(*ReserveRequest){
		func(req *ReserveRequest) { req.RequestFingerprint = "client-provided-not-a-digest" },
		func(req *ReserveRequest) { req.RequestParameters = nil },
		func(req *ReserveRequest) { req.RequestParameters = []byte(`[]`) },
	} {
		req := storeRequest()
		mutate(&req)
		if _, err := (Store{}).ReserveTx(context.Background(), &storeTx{t: t}, req); !errors.Is(err, ErrStoreInput) {
			t.Fatalf("invalid request: %v", err)
		}
	}
}

func TestStoreRejectsTypedNilTransaction(t *testing.T) {
	var tx *storeTx
	if _, err := (Store{}).ReserveTx(context.Background(), tx, storeRequest()); !errors.Is(err, ErrStoreInput) {
		t.Fatalf("typed nil transaction: %v", err)
	}
}

func replayTx(t *testing.T, callID string, match bool) *storeTx {
	return &storeTx{t: t, steps: []storeStep{
		rowStep("FOR NO KEY UPDATE", true),
		rowStep("LEFT JOIN public.upstream_calls", testJob, testReservation, callID, strings.Repeat("a", 64), testQuote, "", match),
	}}
}

func TestStoreReplaysExistingJobBeforeAndAfterClaim(t *testing.T) {
	for _, callID := range []string{"", testCall} {
		tx := replayTx(t, callID, true)
		got, err := (Store{}).ReserveTx(context.Background(), tx, storeRequest())
		want := ReservedJob{Replayed: true, JobID: testJob, CallID: callID, ReservationID: testReservation}
		if err != nil || got != want || len(tx.steps) != 0 {
			t.Fatalf("existing job lookup %+v, %v", got, err)
		}
	}
}

func TestStoreReplayConflictsOnChangedRequest(t *testing.T) {
	for _, tc := range []struct {
		match bool
		edit  func(*ReserveRequest)
	}{
		{true, func(req *ReserveRequest) { req.RequestFingerprint = strings.Repeat("b", 64) }},
		{true, func(req *ReserveRequest) { req.QuoteID = testOffering }},
		{true, func(req *ReserveRequest) { req.KeyID = testKey }},
		{false, func(req *ReserveRequest) { req.RequestParameters = []byte(`{"size":"other"}`) }},
	} {
		req := storeRequest()
		tc.edit(&req)
		if _, err := (Store{}).ReserveTx(context.Background(), replayTx(t, "", tc.match), req); !errors.Is(err, ErrStoreConflict) {
			t.Fatalf("mismatched request error = %v", err)
		}
	}
}

func verifiedStoreSteps(t *testing.T, quoted string, key bool) ([]storeStep, ReserveRequest) {
	t.Helper()
	now := time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)
	price := pricing.Version{ID: testPrice, OfferingID: testOffering, Rule: pricing.Rule{Unit: pricing.Request, PerRequest: "2"}}
	contract := pricing.Contract{ID: testReview, Reviewed: true, TestPassed: true, Unit: pricing.Request, FixedMaximum: 1,
		PlatformMaximum: 1, ReviewMaxPoints: "2.000000", AllowedParameters: map[string]pricing.ParameterSpec{}}
	req := storeRequest()
	if key {
		req.KeyID = testKey
	}
	bounds, err := pricing.DeriveBounds(contract, price, req.RequestParameters)
	if err != nil {
		t.Fatal(err)
	}
	req.RequestFingerprint = bounds.Fingerprint
	usage := []byte(`{"requests":1,"images":0,"seconds":0,"uncached_input":0,"output":0,"cache_read":0,"cache_write":0}`)
	steps := append(initialStoreSteps(),
		rowStep("public.schema_migrations", true),
		rowStep("FROM public.quotes", testOffering, testPrice, quoted, "2.000000", now.Add(time.Minute), false),
		rowStep("SELECT capability FROM public.model_offerings", "text"),
		admissionTimeStep(req.KeyID, now),
		activationSchemaStep(false),
		rowStep("FOR SHARE OF p", testOffering, "test-model", "Test model", "", "text", []byte(`{"n":1}`), "request", "2 points per request", "2.000000", testReview,
			[]byte(`{"quote_contract":{"fixed_maximum":1,"platform_maximum":1,"parameters":{}}}`), testPrice, 1, now.Add(-time.Minute), (*time.Time)(nil), []byte(`{"unit":"request","per_request":"2"}`)),
		rowStep("JOIN public.quote_usage_evidence", usage, usage, []byte(req.RequestParameters), req.RequestFingerprint),
	)
	return steps, req
}

func TestStoreReservesWalletAndKeyBeforeConsumingQuoteAndInsertingJob(t *testing.T) {
	steps, req := verifiedStoreSteps(t, "2.000000", true)
	steps = append(steps,
		activationSchemaStep(false),
		rowStep("gen_random_uuid()", testJob, testReservation),
		writeStep("INSERT INTO public.wallets"),
		rowStep("FROM public.wallets", "9.000000", "0.000000"),
		storeStep{sql: "FROM public.wallet_reservations", row: storeRow{err: pgx.ErrNoRows}},
		rowStep("version=3", true),
		activationSchemaStep(false),
		rowStep("o.id=ANY", testOffering, "test-model", "Test model", "", "text", []byte(`{"n":1}`), "request", "2 points per request", "2.000000",
			[]byte(nil), time.Time{}, []byte(nil), false, "", "test-model", []byte(nil), (*string)(nil)),
		rowStep("SELECT status FROM public.api_keys WHERE id=$1 AND user_id=$2 FOR UPDATE", "active"),
		activationSchemaStep(false),
		writeStep("UPDATE api_keys"),
		writeStep("INSERT INTO public.wallet_reservations"),
		writeStep("UPDATE public.wallets"),
		writeStep("INSERT INTO public.wallet_ledger"),
		writeStep("UPDATE public.quotes"),
		storeStep{sql: "INSERT INTO public.generation_jobs", exec: func(args []any) (pgconn.CommandTag, error) {
			if args[8] != string(Queued) || args[12] != "2.000000" || args[13] != "2.000000" {
				t.Fatalf("job status or amounts: %v", args)
			}
			return pgconn.NewCommandTag("INSERT 0 1"), nil
		}},
	)
	tx := &storeTx{t: t, steps: steps}
	job, err := (Store{Wallet: wallet.ReservationService{}}).ReserveTx(context.Background(), tx, req)
	if err != nil || job != (ReservedJob{JobID: testJob, ReservationID: testReservation}) || len(tx.steps) != 0 {
		t.Fatalf("unexpected reservation: %+v %v steps left=%d", job, err, len(tx.steps))
	}
}

func TestStoreRejectsUnverifiedExactAmountBeforeWriting(t *testing.T) {
	steps, req := verifiedStoreSteps(t, "1.999999", false)
	tx := &storeTx{t: t, steps: steps}
	job, err := (Store{}).ReserveTx(context.Background(), tx, req)
	if !errors.Is(err, ErrQuoteEvidence) || job != (ReservedJob{}) || len(tx.steps) != 0 {
		t.Fatalf("unexpected admission: %+v %v steps left=%d", job, err, len(tx.steps))
	}
}
