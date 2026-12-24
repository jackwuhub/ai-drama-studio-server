package aicostcleanup

import (
	"context"

	"github.com/jackc/pgx/v5"
)

type step struct{ name, sql string }

func checkIsolation(ctx context.Context, tx pgx.Tx, r Request) error {
	var eligible bool
	err := tx.QueryRow(ctx, `SELECT current_database()=$1 AND inet_server_addr() IS NULL AND NOT pg_is_in_recovery()
		AND session_user=$2 AND shobj_description(oid,'pg_database')=$3
		FROM pg_database WHERE datname=current_database()`, r.Database, r.Role, DatabaseMarker).Scan(&eligible)
	if err != nil || !eligible {
		return ErrNotTestDatabase
	}
	if err := execute(ctx, tx, step{"configure transaction", `SET LOCAL lock_timeout='2s'; SET LOCAL statement_timeout='60s';
		SET LOCAL idle_in_transaction_session_timeout='60s'`}); err != nil {
		return err
	}
	return rejectIf(ctx, tx, "check isolation", `SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE datname=current_database()
		AND pid<>pg_backend_pid() AND backend_type='client backend')`, ErrConcurrent)
}

func execute(ctx context.Context, tx pgx.Tx, steps ...step) error {
	for _, s := range steps {
		if _, err := tx.Exec(ctx, s.sql); err != nil {
			return stageError(s.name, err)
		}
	}
	return nil
}

func rejectIf(ctx context.Context, tx pgx.Tx, name, query string, invalid error) error {
	var found bool
	if err := tx.QueryRow(ctx, query).Scan(&found); err != nil {
		return stageError(name, err)
	}
	if found {
		return invalid
	}
	return nil
}

func purge(ctx context.Context, tx pgx.Tx, channels []string) (Report, error) {
	var report Report
	var reprice bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=103)
		WHERE (SELECT max(version) FROM public.schema_migrations) IN (100,101,102,103,105,107,108)
		AND NOT EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=106)`).Scan(&reprice); err != nil {
		return report, stageError("check supported migration level", err)
	}
	// Scope, audit and wallet chains are selected under write-excluding locks.
	// FK enforcement stays enabled. A new client cannot race the accounting.
	if err := execute(ctx, tx, step{"lock application tables", `LOCK TABLE
		public.schema_migrations, public.model_offerings, public.model_source_receipts, public.model_current_configurations,
		public.price_versions, public.model_publication_reviews, public.model_activation_contracts,
		public.model_capability_template_versions, public.model_public_call_names, public.model_tests,
		public.model_capabilities, public.draft_image_probe_attempts, public.quotes, public.quote_usage_evidence,
		public.generation_jobs, public.upstream_calls, public.unconfirmed_submission_checks, public.usage_records,
		public.skill_runs, public.job_skill_snapshots, public.wallets, public.wallet_reservations, public.wallet_ledger,
		public.api_keys, public.api_key_allowed_models, public.audit_events, public.ops_stats_model_half_hour,
		public.creator_stats_hourly, public.ops_stats_half_hour, public.ops_stats_active_users_daily, public.ops_stats_refresh
		IN SHARE ROW EXCLUSIVE MODE`}); err != nil {
		return report, err
	}
	if reprice {
		if err := execute(ctx, tx, step{"lock price change audit", `LOCK TABLE public.aicost_catalog_price_changes IN SHARE ROW EXCLUSIVE MODE`}); err != nil {
			return report, err
		}
	}
	if _, err := tx.Exec(ctx, `CREATE TEMP TABLE target_offerings ON COMMIT DROP AS
		SELECT o.id, COALESCE(o.channel_scope,r.source_scope) AS scope
		FROM public.model_offerings o LEFT JOIN public.model_source_receipts r ON r.id=o.upstream_snapshot_id
		WHERE COALESCE(o.channel_scope,r.source_scope)=ANY($1::text[])
		  OR ('aicost-exit:*'=ANY($1::text[]) AND left(COALESCE(o.channel_scope,r.source_scope),12)='aicost-exit:')`, channels); err != nil {
		return report, stageError("select offerings", err)
	}
	if err := rejectIf(ctx, tx, "validate provider attribution", `WITH providers AS (
		SELECT p.offering_id,p.upstream_reference->>'provider' AS provider FROM public.price_versions p
		UNION ALL SELECT c.offering_id,c.upstream_reference->>'provider' FROM public.model_current_configurations c
		UNION ALL SELECT j.offering_id,c.provider FROM public.generation_jobs j JOIN public.upstream_calls c ON c.job_id=j.id
		UNION ALL SELECT j.offering_id,j.model_billing_snapshot#>>'{upstream_reference,provider}' FROM public.generation_jobs j
		UNION ALL SELECT q.offering_id,q.model_quote_snapshot#>>'{upstream_reference,provider}' FROM public.quotes q
	)
	SELECT EXISTS (SELECT 1 FROM target_offerings t
		WHERE lower(t.scope)='channel:xiaoxiao'
		OR EXISTS (SELECT 1 FROM providers p WHERE p.offering_id=t.id AND nullif(p.provider,'') IS NOT NULL AND p.provider<>'aicost')
		OR (left(t.scope,8)='channel:' AND NOT EXISTS (SELECT 1 FROM providers p WHERE p.offering_id=t.id AND p.provider='aicost')
			AND NOT EXISTS (SELECT 1 FROM public.model_offerings o JOIN public.model_source_receipts r ON r.id=o.upstream_snapshot_id
				WHERE o.id=t.id AND r.source_scope=t.scope AND r.catalog_version='operator-manual-aicost-v1')))`, ErrScope); err != nil {
		return report, err
	}
	if err := execute(ctx, tx,
		step{"index offering targets", `ALTER TABLE target_offerings ADD PRIMARY KEY(id)`},
		step{"select jobs", `CREATE TEMP TABLE target_jobs ON COMMIT DROP AS
			SELECT j.id,j.user_id,j.api_key_id,j.reservation_id,j.charged_points,j.refunded_points,j.reserved_points,
			COALESCE(j.reservation_id,j.id) AS ledger_source FROM public.generation_jobs j JOIN target_offerings o ON o.id=j.offering_id`},
		step{"index job targets", `ALTER TABLE target_jobs ADD PRIMARY KEY(id); CREATE UNIQUE INDEX ON target_jobs(ledger_source)`},
		step{"select audit events", `CREATE TEMP TABLE target_refund_audits ON COMMIT DROP AS
			SELECT a.id,j.id AS job_id FROM public.audit_events a JOIN target_jobs j ON j.id=a.resource_id
			WHERE a.resource_type='generation_job' AND a.action='generation.refunded' AND a.outcome='succeeded'`},
		step{"select affected quotes", `CREATE TEMP TABLE target_quotes ON COMMIT DROP AS SELECT q.id FROM public.quotes q JOIN target_offerings o ON o.id=q.offering_id`},
		step{"select reservations", `CREATE TEMP TABLE target_reservations ON COMMIT DROP AS
			SELECT r.id,r.user_id,r.api_key_id,r.amount,r.status FROM public.wallet_reservations r
			WHERE EXISTS (SELECT 1 FROM target_jobs j WHERE j.reservation_id=r.id)
			OR EXISTS (SELECT 1 FROM target_quotes q WHERE q.id=r.quote_id)`},
	); err != nil {
		return report, err
	}
	if err := rejectIf(ctx, tx, "verify reservation ownership", `SELECT EXISTS (
		SELECT 1 FROM target_reservations r LEFT JOIN target_jobs j ON j.reservation_id=r.id
		WHERE j.id IS NULL OR r.user_id<>j.user_id OR r.api_key_id IS DISTINCT FROM j.api_key_id
		UNION ALL SELECT 1 FROM public.generation_jobs j JOIN target_jobs t ON j.id=t.ledger_source OR j.reservation_id=t.ledger_source
		WHERE j.id<>t.id
	)`, ErrWalletInvariant); err != nil {
		return report, err
	}
	if err := reconcileWallets(ctx, tx); err != nil {
		return report, err
	}
	if err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM target_offerings),(SELECT count(*) FROM target_jobs),
		(SELECT count(*) FROM target_ledger),(SELECT count(*) FROM target_quotes),
		(SELECT count(*) FROM wallet_deltas),(SELECT count(*) FROM key_deltas)`).Scan(&report.Offerings, &report.Jobs, &report.LedgerRows, &report.Quotes, &report.Wallets, &report.Keys); err != nil {
		return report, stageError("count cleanup rows", err)
	}
	if report.Offerings != 0 {
		if err := deleteRows(ctx, tx, reprice); err != nil {
			return Report{}, err
		}
	}
	return report, nil
}

// Only these known business immutability guards are bypassed, under the same
// transaction as the row-scoped deletes. No FK or TRUNCATE guards are disabled.
var immutableDeletes = []struct{ table, trigger string }{
	{"quote_usage_evidence", "quote_usage_evidence_immutable"},
	{"model_activation_contracts", "model_activation_contracts_immutable"},
	{"model_publication_reviews", "model_publication_reviews_immutable"},
	{"model_capability_template_versions", "model_capability_templates_append"},
	{"model_tests", "model_tests_evidence_immutable"},
	{"model_capabilities", "model_capabilities_evidence_immutable"},
	{"price_versions", "price_versions_no_delete"},
}

func deleteRows(ctx context.Context, tx pgx.Tx, reprice bool) error {
	// Flush foreign-key checks as each statement finishes; a table with
	// deferred trigger events cannot be ALTERed to re-enable its guard.
	if err := execute(ctx, tx, step{"make foreign-key checks immediate", `SET CONSTRAINTS ALL IMMEDIATE`}); err != nil {
		return err
	}
	for _, g := range immutableDeletes {
		if err := rejectIf(ctx, tx, "verify "+g.trigger, `SELECT NOT EXISTS (SELECT 1 FROM pg_trigger t JOIN pg_class c ON c.oid=t.tgrelid JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname='public' AND c.relname='`+g.table+`' AND t.tgname='`+g.trigger+`' AND NOT t.tgisinternal AND t.tgenabled='O')`, ErrScope); err != nil {
			return err
		}
		if err := execute(ctx, tx, step{"pause " + g.trigger, `ALTER TABLE public.` + g.table + ` DISABLE TRIGGER ` + g.trigger}); err != nil {
			return err
		}
	}
	if reprice {
		if err := execute(ctx, tx, step{"delete price change audit", `DELETE FROM public.aicost_catalog_price_changes a USING target_offerings o WHERE a.offering_id=o.id`}); err != nil {
			return err
		}
	}
	if err := execute(ctx, tx,
		step{"delete job audit", `DELETE FROM public.audit_events a USING target_jobs j WHERE a.resource_id=j.id AND a.resource_type='generation_job'`},
		step{"delete skill snapshots", `DELETE FROM public.job_skill_snapshots s USING target_jobs j WHERE s.job_id=j.id`},
		step{"delete skill runs", `DELETE FROM public.skill_runs s USING target_jobs j WHERE s.job_id=j.id`},
		step{"delete job usage", `DELETE FROM public.usage_records u USING target_jobs j WHERE u.job_id=j.id`},
		step{"delete submission checks", `DELETE FROM public.unconfirmed_submission_checks s USING public.upstream_calls c,target_jobs j WHERE s.call_id=c.id AND c.job_id=j.id`},
		step{"delete upstream calls", `DELETE FROM public.upstream_calls c USING target_jobs j WHERE c.job_id=j.id`},
		step{"delete jobs", `DELETE FROM public.generation_jobs x USING target_jobs j WHERE x.id=j.id`},
		step{"delete reservations", `DELETE FROM public.wallet_reservations x USING target_reservations r WHERE x.id=r.id`},
		step{"delete quote evidence", `DELETE FROM public.quote_usage_evidence e USING target_quotes q WHERE e.quote_id=q.id`},
		step{"delete quotes", `DELETE FROM public.quotes x USING target_quotes q WHERE x.id=q.id`},
		step{"delete price probes", `DELETE FROM public.draft_image_probe_attempts x USING target_offerings o WHERE x.offering_id=o.id`},
		step{"delete activation contracts", `DELETE FROM public.model_activation_contracts x USING target_offerings o WHERE x.offering_id=o.id`},
		step{"delete publication reviews", `DELETE FROM public.model_publication_reviews x USING target_offerings o WHERE x.offering_id=o.id`},
		step{"delete template versions", `DELETE FROM public.model_capability_template_versions x USING target_offerings o WHERE x.offering_id=o.id`},
		step{"delete tests", `DELETE FROM public.model_tests x USING target_offerings o WHERE x.offering_id=o.id`},
		step{"delete capabilities", `DELETE FROM public.model_capabilities x USING target_offerings o WHERE x.offering_id=o.id`},
		step{"delete current configurations", `DELETE FROM public.model_current_configurations x USING target_offerings o WHERE x.offering_id=o.id`},
		step{"delete pricing", `DELETE FROM public.price_versions x USING target_offerings o WHERE x.offering_id=o.id`},
		step{"delete call names", `DELETE FROM public.model_public_call_names x USING target_offerings o WHERE x.offering_id=o.id`},
		step{"delete key grants", `DELETE FROM public.api_key_allowed_models x USING target_offerings o WHERE x.offering_id=o.id`},
		step{"delete creator model projections", `DELETE FROM public.creator_stats_hourly x USING target_offerings o WHERE x.offering_id=o.id`},
		step{"delete ops model projections", `DELETE FROM public.ops_stats_model_half_hour x USING target_offerings o WHERE x.offering_id=o.id`},
		// Aggregate caches mix channels; invalidate their readiness only. The
		// existing refresh job rebuilds these caches from remaining facts.
		step{"invalidate mixed ops cache", `DELETE FROM public.ops_stats_refresh WHERE EXISTS (SELECT 1 FROM target_jobs)`},
		step{"delete offerings", `DELETE FROM public.model_offerings x USING target_offerings o WHERE x.id=o.id`},
	); err != nil {
		return err
	}
	for _, g := range immutableDeletes {
		if err := execute(ctx, tx, step{"restore " + g.trigger, `ALTER TABLE public.` + g.table + ` ENABLE TRIGGER ` + g.trigger}); err != nil {
			return err
		}
	}
	return nil
}
