// Audit one historical response-priced Xiaoxiao text order without changing customer billing.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"math/big"
	"os"
	"regexp"
	"time"

	"ai-drama-studio-server/internal/config"
	"ai-drama-studio-server/internal/database"
	"ai-drama-studio-server/internal/xiaoxiao"
	"github.com/jackc/pgx/v5"
)

const action = "xiaoxiao.legacy_statement_cost_verified"

var jobPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// The original immutable price and response charge must exist. A true
// statement-priced order belongs to the normal settlement worker instead.
const eligible = ` FROM public.generation_jobs j
 JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
 JOIN public.price_versions p ON p.id=j.price_version_id AND p.offering_id=j.offering_id
 WHERE j.id=$1 AND j.capability='text' AND j.status='succeeded' AND j.reservation_id IS NULL AND j.reserved_points=0
 AND c.provider='xiaoxiao' AND c.credential_scope='channel:xiaoxiao' AND c.xiaoxiao_statement_quota_per_cny IS NULL
 AND c.upstream_request_id=j.upstream_request_id AND c.upstream_request_id<>''
 AND p.upstream_reference->>'billing_mode'='response_usage'
 AND EXISTS(SELECT 1 FROM public.wallet_ledger l WHERE l.source_id=j.id AND l.user_id=j.user_id AND l.entry_type='generation_charge')
 AND EXISTS(SELECT 1 FROM public.usage_records u WHERE u.job_id=j.id AND u.upstream_call_id=c.id AND u.source='upstream_response')
 AND NOT EXISTS(SELECT 1 FROM public.xiaoxiao_statement_confirmations f WHERE f.call_id=c.id)`

func main() {
	job := flag.String("job-id", "", "exact platform job UUID")
	apply := flag.Bool("apply", false, "record verified cost-only evidence, never charge the customer")
	flag.Parse()
	if !jobPattern.MatchString(*job) || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	status, err := run(*job, *apply)
	if err != nil {
		fmt.Fprintln(os.Stderr, status)
		os.Exit(1)
	}
	fmt.Printf("apply=%t status=%s\n", *apply, status)
}

func run(job string, apply bool) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return "database_configuration_invalid", err
	}
	pool, err := database.Open(ctx, cfg)
	if err != nil {
		return "database_unavailable", err
	}
	defer pool.Close()
	var call, request, model string
	err = pool.QueryRow(ctx, `SELECT c.id::text,c.upstream_request_id,c.upstream_model_id`+eligible, job).Scan(&call, &request, &model)
	if errors.Is(err, pgx.ErrNoRows) {
		return "ineligible_or_missing_request_id", nil
	}
	if err != nil {
		return "failed_to_read_order", err
	}
	panel, err := xiaoxiao.NewPanelClient(os.Getenv("XIAOXIAO_PANEL_TOKEN"))
	if err != nil {
		return "panel_unconfigured", err
	}
	status, err := panel.BillingStatus(ctx)
	factor, ok := status.CNYQuotaFactor()
	if err != nil || !ok {
		return "conversion_unverified", errors.Join(xiaoxiao.ErrResponse, err)
	}
	e, err := panel.BillingConsumption(ctx, request, model)
	if errors.Is(err, xiaoxiao.ErrBillingEvidenceNotFound) {
		return "statement_not_found", nil
	}
	if err != nil {
		return "statement_unavailable_or_ambiguous", err
	}
	if e.Source != xiaoxiao.BillingEvidenceLog || e.LogType != 2 || e.LogID < 1 || e.RequestID != request ||
		e.ModelName == "" || e.Quota < 0 || e.RefundQuota < 0 || e.ConsumeQuota < e.RefundQuota || e.ConsumeQuota-e.RefundQuota != e.Quota {
		return "statement_identity_unverified", xiaoxiao.ErrResponse
	}
	if !apply {
		return "statement_matched", nil
	}
	denominator := new(big.Int).SetUint64(factor)
	format := func(n int64) string { return new(big.Rat).SetFrac(big.NewInt(n), denominator).FloatString(12) }
	result := "recorded_cost_only"
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var bound string
		if err := tx.QueryRow(ctx, `SELECT c.id::text`+eligible+` AND c.id=$2 AND c.upstream_request_id=$3 FOR UPDATE OF j,c`, job, call, request).Scan(&bound); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `INSERT INTO public.unconfirmed_submission_checks(call_id,checked_at,matched_at,consume_amount,refund_amount)
		 VALUES($1,clock_timestamp(),clock_timestamp(),$2::text::numeric,$3::text::numeric) ON CONFLICT(call_id) DO NOTHING`, call, format(e.ConsumeQuota), format(e.RefundQuota))
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			var exact bool
			if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.audit_events WHERE resource_type='upstream_call' AND resource_id=$1 AND action=$2 AND outcome='succeeded'
			 AND metadata->>'log_id'=$3::bigint::text AND metadata->>'consume_quota'=$4::bigint::text AND metadata->>'refund_quota'=$5::bigint::text AND metadata->>'observed_quota_per_cny'=$6::bigint::text)`, call, action, e.LogID, e.ConsumeQuota, e.RefundQuota, int64(factor)).Scan(&exact); err != nil {
				return err
			}
			if !exact {
				return errors.New("prior cost evidence differs; preserve it for review")
			}
			result = "already_recorded"
			return nil
		}
		_, err = tx.Exec(ctx, `INSERT INTO public.audit_events(id,actor_type,action,resource_type,resource_id,request_id,outcome,metadata)
		 VALUES(gen_random_uuid(),'system',$1,'upstream_call',$2,$3,'succeeded',jsonb_build_object(
		 'log_id',$4::bigint,'consume_quota',$5::bigint,'refund_quota',$6::bigint,'observed_quota_per_cny',$7::bigint,'billing_effect','none'))`, action, call, request, e.LogID, e.ConsumeQuota, e.RefundQuota, int64(factor))
		return err
	})
	if err != nil {
		return "cost_evidence_not_written", err
	}
	return result, nil
}
