package modelresetpreflight

import (
	"context"
	"errors"
	"sort"

	"github.com/jackc/pgx/v5"
)

// Dedicated tables only. Mixed audit/idempotency and finance are counted
// separately and never included in the direct foreign-key deletion order.
var resetTables = map[string]int{
	"aicost_catalog_changes": 100, "aicost_catalog_observations": 100,
	"aicost_catalog_price_changes": 103, "aicost_catalog_sync_notices": 101, "aicost_catalog_sync_state": 101,
	"aicost_settlement_adjustments": 106, "aicost_settlement_recheck_claims": 106,
	"api_key_allowed_models": 100,
	"creator_stats_hourly":   100, "draft_image_probe_attempts": 100, "generation_jobs": 100,
	"job_skill_snapshots": 100, "model_activation_contracts": 100, "model_capabilities": 100,
	"model_capability_template_versions": 100, "model_current_configurations": 100, "model_import_defaults": 100,
	"model_offerings": 100, "model_public_call_names": 100, "model_publication_reviews": 100,
	"model_source_receipts": 100, "model_tests": 100, "ops_stats_model_half_hour": 100,
	"price_versions": 100, "quote_usage_evidence": 100, "quotes": 100, "skill_runs": 100,
	"unconfirmed_submission_checks": 100, "upstream_calls": 100, "upstream_catalog_snapshots": 100, "usage_records": 100,
	"xiaoxiao_catalog_price_observation": 108, "xiaoxiao_offering_price_policies": 108,
	"xiaoxiao_statement_confirmations": 113,
}

var preservedTables = []string{
	"api_keys", "audit_events", "idempotency_requests", "operators", "operator_sessions", "ops_stats_active_users_daily",
	"ops_stats_half_hour", "ops_stats_refresh", "payment_orders", "payment_packages",
	"payment_refunds", "recharge_reversals", "recharges", "skill_revisions", "skills", "users", "user_sessions",
	"wallet_ledger", "wallet_reservations", "wallets",
}

const latestRecognizedMigration = 117

func inspect(ctx context.Context, tx pgx.Tx, database, role string) (Report, error) {
	if _, err := tx.Exec(ctx, `SET LOCAL search_path=pg_catalog,pg_temp; SET LOCAL row_security=off;
		SET LOCAL statement_timeout='30s'; SET LOCAL lock_timeout='2s'`); err != nil {
		return Report{}, stageError("set safety limits", err)
	}
	var verified bool
	if err := tx.QueryRow(ctx, `SELECT current_database()=$1 AND session_user=$2 AND current_user=$2
		AND current_setting('transaction_read_only')='on' AND current_setting('transaction_isolation')='repeatable read'`, database, role).Scan(&verified); err != nil || !verified {
		return Report{}, errors.New("preflight database, role or transaction mode did not match")
	}
	var writer bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
		WHERE n.nspname='public' AND c.relkind IN ('r','p','f','v','m')
		AND (has_table_privilege(c.oid,'INSERT,UPDATE,DELETE,TRUNCATE')
			OR has_any_column_privilege(c.oid,'INSERT,UPDATE')))`).Scan(&writer); err != nil {
		return Report{}, stageError("check read-only role", err)
	}
	if writer {
		return Report{}, errors.New("preflight role has public write privileges; request a SELECT-only role")
	}
	r := Report{
		ResetTableRows: map[string]int64{}, PreservedTableRows: map[string]int64{},
		Blockers: map[string]int64{}, ForeignKeys: []ForeignKey{}, DeleteGuards: []DeleteGuard{},
	}
	var versions []int32
	if err := tx.QueryRow(ctx, `SELECT coalesce(array_agg(version::int ORDER BY version), '{}'::int[]) FROM public.schema_migrations`).Scan(&versions); err != nil {
		return Report{}, stageError("read migration history", err)
	}
	if !supportedMigrations(versions) {
		return Report{}, errors.New("preflight unrecognized migration versions; review the schema before using the inventory")
	}
	r.Migration = int(versions[len(versions)-1])
	var targets []string
	for t, introduced := range resetTables {
		if r.Migration >= introduced {
			targets = append(targets, t)
		}
	}
	sort.Strings(targets)
	if err := counts(ctx, tx, targets, r.ResetTableRows); err != nil {
		return Report{}, err
	}
	if err := counts(ctx, tx, preservedTables, r.PreservedTableRows); err != nil {
		return Report{}, err
	}
	if err := inspectBlockers(ctx, tx, &r); err != nil {
		return Report{}, err
	}
	if err := inspectDependencies(ctx, tx, targets, &r); err != nil {
		return Report{}, err
	}
	return r, nil
}

func supportedMigrations(versions []int32) bool {
	if len(versions) < 100 {
		return false
	}
	for i, v := range versions {
		expected := int32(i + 1)
		// The checkout does not contain migration 115.
		if expected >= 115 {
			expected++
		}
		if v != expected || v > latestRecognizedMigration {
			return false
		}
	}
	return true
}

func counts(ctx context.Context, tx pgx.Tx, tables []string, out map[string]int64) error {
	for _, t := range tables {
		var n int64
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+pgx.Identifier{"public", t}.Sanitize()).Scan(&n); err != nil {
			return stageError("count "+t, err)
		}
		out[t] = n
	}
	return nil
}

func inspectBlockers(ctx context.Context, tx pgx.Tx, r *Report) (err error) {
	const scopeClass = `CASE WHEN s='channel:xiaoxiao' THEN 'xiaoxiao'
		WHEN s='primary-token' OR left(s,12)='aicost-exit:' THEN 'aicost_legacy'
		WHEN s IS NULL OR s='' THEN 'unclassified' ELSE 'other_channel' END`
	const scopeSource = ` public.model_offerings o LEFT JOIN public.model_source_receipts sr ON sr.id=o.upstream_snapshot_id
		CROSS JOIN LATERAL (SELECT coalesce(o.channel_scope,sr.source_scope) AS s) sc`
	r.OfferingsByScope, err = groupedCounts(ctx, tx, `SELECT `+scopeClass+` AS class,count(*) FROM`+scopeSource+` GROUP BY class`)
	if err != nil {
		return stageError("classify offerings", err)
	}
	r.JobsByScope, err = groupedCounts(ctx, tx, `SELECT `+scopeClass+` AS class,count(*) FROM`+scopeSource+`
		JOIN public.generation_jobs j ON j.offering_id=o.id GROUP BY class`)
	if err != nil {
		return stageError("classify jobs", err)
	}
	r.CallsByProvider, err = groupedCounts(ctx, tx, `SELECT CASE WHEN provider IN ('aicost','xiaoxiao') THEN provider ELSE 'other' END AS class,
		count(*) FROM public.upstream_calls GROUP BY class`)
	if err != nil {
		return stageError("classify calls", err)
	}
	r.LedgerByType, err = groupedCounts(ctx, tx, `SELECT entry_type,count(*) FROM public.wallet_ledger
		WHERE left(entry_type,11)='generation_' GROUP BY entry_type`)
	if err != nil {
		return stageError("count generation wallet postings", err)
	}
	checks := map[string]string{
		"active_or_unsettled_jobs": `SELECT count(*) FROM public.generation_jobs
			WHERE status NOT IN ('succeeded','failed','expired')`,
		"jobs_with_charge_or_refund":         `SELECT count(*) FROM public.generation_jobs WHERE charged_points<>0 OR refunded_points<>0`,
		"jobs_with_reserved_points":          `SELECT count(*) FROM public.generation_jobs WHERE reserved_points<>0`,
		"jobs_with_due_points_not_succeeded": `SELECT count(*) FROM public.generation_jobs WHERE due_points>0 AND status<>'succeeded'`,
		"draft_image_probes_running":         `SELECT count(*) FROM public.draft_image_probe_attempts WHERE status='running'`,
		"calls_open_or_needing_reconciliation": `SELECT count(*) FROM public.upstream_calls
			WHERE status IN ('submitting','accepted','running','unknown') OR reconciliation_status IN ('pending','mismatch')`,
		"reservations_open": `SELECT count(*) FROM public.wallet_reservations WHERE status='reserved'`,
		"reservations_linked_to_jobs_or_quotes": `SELECT count(*) FROM public.wallet_reservations wr
			WHERE wr.quote_id IS NOT NULL OR EXISTS (SELECT 1 FROM public.generation_jobs j WHERE j.reservation_id=wr.id)`,
		"wallets_with_reserved_points":                 `SELECT count(*) FROM public.wallets WHERE reserved_points<>0`,
		"api_keys_with_recorded_usage_or_reservations": `SELECT count(*) FROM public.api_keys WHERE consumed_points<>0 OR reserved_points<>0`,
		"generation_audit_rows":                        `SELECT count(*) FROM public.audit_events WHERE resource_type='generation_job'`,
		"model_audit_rows":                             `SELECT count(*) FROM public.audit_events WHERE resource_type IN ('model_offering','model_catalog_change','model_catalog_sync_notice')`,
		"generation_idempotency_rows_with_resource":    `SELECT count(*) FROM public.idempotency_requests WHERE resource_type IN ('quote','generation_job')`,
		"quote_rows_open_for_consumption":              `SELECT count(*) FROM public.quotes WHERE consumed_at IS NULL AND expires_at>transaction_timestamp()`,
	}
	if r.Migration >= 106 {
		checks["wallet_postings_with_job_fk"] = `SELECT count(*) FROM public.wallet_ledger WHERE settled_ledger_job_id IS NOT NULL`
		checks["historical_adjustments_with_posted_delta"] = `SELECT count(*) FROM public.aicost_settlement_adjustments WHERE delta_points<>0`
		checks["historical_adjustments_without_delta"] = `SELECT count(*) FROM public.aicost_settlement_adjustments WHERE delta_points=0`
	}
	if r.Migration >= 113 {
		checks["xiaoxiao_statement_calls_without_confirmation"] = `SELECT count(*) FROM public.upstream_calls c
			WHERE c.xiaoxiao_statement_quota_per_cny IS NOT NULL AND NOT EXISTS
			(SELECT 1 FROM public.xiaoxiao_statement_confirmations s WHERE s.call_id=c.id)`
	}
	for label, q := range checks {
		var n int64
		if err := tx.QueryRow(ctx, q).Scan(&n); err != nil {
			return stageError(label, err)
		}
		r.Blockers[label] = n
	}
	for _, n := range r.LedgerByType {
		r.Blockers["generation_wallet_postings"] += n
	}
	for _, t := range []string{"generation_wallet_postings", "wallet_postings_with_job_fk", "external_fk_edges"} {
		r.Blockers[t] += 0
	}
	return nil
}

func groupedCounts(ctx context.Context, tx pgx.Tx, q string) (map[string]int64, error) {
	rows, err := tx.Query(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]int64{}
	for rows.Next() {
		var key string
		var n int64
		if err := rows.Scan(&key, &n); err != nil {
			return nil, err
		}
		m[key] = n
	}
	return m, rows.Err()
}

func inspectDependencies(ctx context.Context, tx pgx.Tx, targets []string, r *Report) error {
	const fks = `SELECT src_ns.nspname,src.relname,dst.relname,c.conname,
		CASE c.confdeltype WHEN 'a' THEN 'NO ACTION' WHEN 'r' THEN 'RESTRICT' WHEN 'c' THEN 'CASCADE'
		WHEN 'n' THEN 'SET NULL' WHEN 'd' THEN 'SET DEFAULT' END
		FROM pg_constraint c JOIN pg_class src ON src.oid=c.conrelid JOIN pg_namespace src_ns ON src_ns.oid=src.relnamespace
		JOIN pg_class dst ON dst.oid=c.confrelid JOIN pg_namespace dst_ns ON dst_ns.oid=dst.relnamespace
		WHERE c.contype='f' AND dst_ns.nspname='public' AND dst.relname=ANY($1::text[])
		ORDER BY 3,1,2,4`
	rows, err := tx.Query(ctx, fks, targets)
	if err != nil {
		return stageError("inspect incoming foreign keys", err)
	}
	for rows.Next() {
		var ns, child string
		var e ForeignKey
		if err := rows.Scan(&ns, &child, &e.Parent, &e.Constraint, &e.OnDelete); err != nil {
			rows.Close()
			return stageError("read incoming foreign keys", err)
		}
		_, internal := r.ResetTableRows[child]
		e.Child, e.External = child, ns != "public" || !internal
		if e.External {
			e.Child = ns + "." + child
			r.Blockers["external_fk_edges"]++
		}
		r.ForeignKeys = append(r.ForeignKeys, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return stageError("read incoming foreign keys", err)
	}
	var ok bool
	r.DeleteOrder, ok = order(targets, r.ForeignKeys)
	if !ok {
		return errors.New("preflight detects a foreign-key cycle in the reset inventory")
	}
	rows, err = tx.Query(ctx, `SELECT c.relname,t.tgname,t.tgenabled::text FROM pg_trigger t
		JOIN pg_class c ON c.oid=t.tgrelid JOIN pg_namespace n ON n.oid=c.relnamespace
		WHERE n.nspname='public' AND c.relname=ANY($1::text[]) AND NOT t.tgisinternal AND (t.tgtype & 8)<>0 ORDER BY 1,2`, targets)
	if err != nil {
		return stageError("inspect deletion triggers", err)
	}
	defer rows.Close()
	for rows.Next() {
		var g DeleteGuard
		if err := rows.Scan(&g.Table, &g.Trigger, &g.Enabled); err != nil {
			return stageError("read deletion triggers", err)
		}
		r.DeleteGuards = append(r.DeleteGuards, g)
	}
	if err := rows.Err(); err != nil {
		return stageError("read deletion triggers", err)
	}
	r.Blockers["user_delete_triggers"] = int64(len(r.DeleteGuards))
	// A schema supplied by migrations has no RLS filtering on these tables.
	// Query-time row_security=off deliberately fails rather than undercount.
	return nil
}
