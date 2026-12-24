package generation

import (
	"errors"
	"github.com/jackc/pgx/v5"
	"testing"
	"time"
)

func TestParallelTextAdmissionAndLimitedKeyFallback(t *testing.T) {
	now := time.Now().UTC()
	for _, unlimited := range []bool{false, true} {
		req := PostpayRequest{ReserveRequest: storeRequest(), ModelID: "configured-text", Capability: "text", Endpoint: "chat", parallelText: true}
		req.QuoteID, req.KeyID = "", testKey
		steps := []storeStep{
			rowStep("FROM public.users WHERE id=$1 FOR SHARE", true),
			writeStep("pg_advisory_xact_lock"),
			{sql: "LEFT JOIN public.upstream_calls", row: storeRow{err: pgx.ErrNoRows}},
			admissionSchemaStep(true, false, true),
			rowStep("public.model_offerings", testOffering),
			admissionTimeStep(testKey, now),
			activationStep(now, "text", "chat", "", []byte(`{"activation_max_output_tokens":4096}`), []byte(`{"unit":"tiered"}`)),
			rowStep("points_limit IS NULL", unlimited),
		}
		if unlimited {
			steps = append(steps, lockKeyForAdmissionStep(), rowStep("ELSE COALESCE(q.max_points,r.max_points,ac.max_points", true),
				rowStep("FROM public.wallets WHERE user_id=$1 FOR SHARE", true),
				rowStep("INSERT INTO public.generation_jobs", testJob), rowStep("dispatch_activation_id", testCall))
		}
		tx := &storeTx{t: t, steps: steps}
		job, err := (Store{}).AdmitPostpayTx(t.Context(), tx, req)
		if unlimited && (err != nil || job.JobID != testJob) || !unlimited && !errors.Is(err, errSerialAdmission) || len(tx.steps) != 0 {
			t.Fatalf("unlimited=%v job=%+v err=%v remaining=%d", unlimited, job, err, len(tx.steps))
		}
	}
}
