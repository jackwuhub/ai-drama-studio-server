-- Schema 111 maintenance only; never apply as a migration. No implicit COMMIT.
-- Use a fresh dedicated connection (psql -X -v ON_ERROR_STOP=1, or pgx simple
-- protocol). Set these session settings before loading this file:
--   model_reset.expected_database / model_reset.expected_role
--   model_reset.offering_ids / model_reset.job_ids : protected JSON UUID arrays
--   model_reset.expected_adjustments / expected_unknown_matched /
--     expected_unknown_pending : reviewed nonnegative counts (same prefix)
--   model_reset.mode : 'dry-run' (default), or 'apply'
--   model_reset.expected_plan : required in apply; exact dry-run fingerprint
-- Dry-run executes and verifies the real deletes, then ROLLBACKs. The runner
-- must explicit COMMIT in apply, only after all SQL and postconditions succeed.
-- On any error, immediately ROLLBACK or disconnect. Never rerun with a freshly
-- generated manifest on an error. Require reviewed same-database backup and
-- restore rehearsal before apply. If using psql alone, disconnect rolls back.
-- This deletes neither wallet ledger rows nor their balances/key counters.
-- Generation-origin ledger source UUIDs are historical; task-derived reporting,
-- idempotency resolution and restricted key's retired model grants can change.
-- Mixed audit/idempotency records, provider sources and caches are not deleted.

BEGIN ISOLATION LEVEL READ COMMITTED;
SET LOCAL search_path = pg_catalog, pg_temp;
SET LOCAL row_security = off;
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '60s';
SET LOCAL idle_in_transaction_session_timeout = '30s';
SET LOCAL TimeZone = 'UTC';
SET LOCAL DateStyle = 'ISO, YMD';
SET LOCAL bytea_output = 'hex';

DO $guard$
BEGIN
    IF current_database() IS DISTINCT FROM current_setting('model_reset.expected_database', true)
       OR session_user::text IS DISTINCT FROM current_setting('model_reset.expected_role', true)
       OR current_user <> session_user OR pg_is_in_recovery()
       OR current_setting('session_replication_role') <> 'origin'
       OR current_setting('transaction_read_only') <> 'off'
    THEN RAISE EXCEPTION 'model reset: wrong database/role or unsafe protection/transaction settings'; END IF;
    IF COALESCE(NULLIF(current_setting('model_reset.mode', true), ''), 'dry-run') NOT IN ('apply', 'dry-run')
    THEN RAISE EXCEPTION 'model reset: unsupported run mode'; END IF;
END
$guard$;

-- A row-scoped operation still needs short writer-excluding table locks: no
-- concurrent worker, billing, FK, or metadata changes while proving closure.
-- Stronger locks are only on tables requiring a transactional ALTER TRIGGER.
-- Lock ASAP in a dedicated connection (do not ask for input while holding locks).
LOCK TABLE public.aicost_settlement_adjustments, public.model_activation_contracts,
    public.model_capabilities, public.model_capability_template_versions,
    public.model_publication_reviews, public.model_tests, public.price_versions,
    public.quote_usage_evidence IN ACCESS EXCLUSIVE MODE;
LOCK TABLE public.aicost_catalog_price_changes, public.aicost_settlement_recheck_claims,
    public.api_key_allowed_models, public.api_keys,
    public.draft_image_probe_attempts, public.generation_jobs, public.job_skill_snapshots,
    public.model_current_configurations, public.model_offerings, public.model_public_call_names,
    public.payment_orders, public.payment_packages, public.payment_refunds, public.quotes,
    public.recharge_reversals, public.recharges, public.schema_migrations, public.skill_runs,
    public.unconfirmed_submission_checks, public.upstream_calls, public.usage_records,
    public.users, public.wallet_ledger, public.wallet_reservations, public.wallets,
    public.xiaoxiao_offering_price_policies IN SHARE ROW EXCLUSIVE MODE;
SET CONSTRAINTS ALL IMMEDIATE;

CREATE TEMP TABLE reset_offer(id uuid PRIMARY KEY) ON COMMIT DROP;
CREATE TEMP TABLE reset_job(id uuid PRIMARY KEY) ON COMMIT DROP;
INSERT INTO reset_offer SELECT value::uuid FROM jsonb_array_elements_text(current_setting('model_reset.offering_ids')::jsonb);
INSERT INTO reset_job SELECT value::uuid FROM jsonb_array_elements_text(current_setting('model_reset.job_ids')::jsonb);

DO $guard$
BEGIN
    IF (SELECT array_agg(version::integer ORDER BY version) FROM public.schema_migrations)
          IS DISTINCT FROM ARRAY(SELECT generate_series(1,111))
    THEN RAISE EXCEPTION 'model reset: expected exactly migration versions 1 through 111'; END IF;
    IF NOT EXISTS (SELECT FROM reset_offer) OR EXISTS (
        SELECT id FROM reset_offer EXCEPT SELECT id FROM public.model_offerings
    ) OR EXISTS (
        SELECT id FROM reset_job EXCEPT SELECT j.id FROM public.generation_jobs j JOIN reset_offer o ON o.id=j.offering_id
    ) OR EXISTS (
        SELECT j.id FROM public.generation_jobs j JOIN reset_offer o ON o.id=j.offering_id EXCEPT SELECT id FROM reset_job
    ) THEN RAISE EXCEPTION 'model reset: missing offerings or exact offering-to-job manifest drift'; END IF;
END
$guard$;

CREATE TEMP TABLE reset_quote ON COMMIT DROP AS
    SELECT q.id FROM public.quotes q JOIN reset_offer o ON o.id=q.offering_id;
ALTER TABLE reset_quote ADD PRIMARY KEY (id);
CREATE TEMP TABLE reset_call ON COMMIT DROP AS
    SELECT c.id FROM public.upstream_calls c JOIN reset_job j ON j.id=c.job_id;
ALTER TABLE reset_call ADD PRIMARY KEY (id);
CREATE TEMP TABLE reset_reservation ON COMMIT DROP AS
    SELECT r.id FROM public.wallet_reservations r JOIN reset_quote q ON q.id=r.quote_id
    UNION SELECT j.reservation_id FROM public.generation_jobs j JOIN reset_job t ON t.id=j.id
        WHERE j.reservation_id IS NOT NULL;
ALTER TABLE reset_reservation ADD PRIMARY KEY (id);

DO $guard$
DECLARE
    expected_adjustments bigint := current_setting('model_reset.expected_adjustments')::bigint;
    expected_unknown_matched bigint := current_setting('model_reset.expected_unknown_matched')::bigint;
    expected_unknown_pending bigint := current_setting('model_reset.expected_unknown_pending')::bigint;
BEGIN
    IF EXISTS (SELECT FROM public.generation_jobs j JOIN reset_job t ON t.id=j.id
               WHERE j.status NOT IN ('succeeded','failed','expired') OR j.reserved_points<>0
                  OR (j.due_points>0 AND j.status<>'succeeded' AND NOT (
                      j.status='failed' AND EXISTS (SELECT FROM public.upstream_calls c WHERE c.job_id=j.id
                                                  AND c.status='unknown' AND c.reconciliation_status='matched')
                      AND NOT EXISTS (SELECT FROM public.upstream_calls c WHERE c.job_id=j.id
                                      AND (c.status<>'unknown' OR c.reconciliation_status<>'matched')))))
       OR EXISTS (SELECT FROM public.wallets WHERE reserved_points<>0)
       OR EXISTS (SELECT FROM public.api_keys WHERE reserved_points<>0)
       OR EXISTS (SELECT FROM public.quotes q JOIN reset_quote t ON t.id=q.id
                  WHERE q.consumed_at IS NULL AND q.expires_at>statement_timestamp())
       OR EXISTS (SELECT FROM public.wallet_reservations r JOIN reset_reservation t ON t.id=r.id
                  WHERE r.status NOT IN ('settled','released') OR
                  (r.quote_id IS NOT NULL AND NOT EXISTS (SELECT FROM reset_quote q WHERE q.id=r.quote_id)))
       OR EXISTS (SELECT FROM public.generation_jobs j JOIN reset_reservation r ON r.id=j.reservation_id
                  WHERE NOT EXISTS (SELECT FROM reset_job t WHERE t.id=j.id))
    THEN RAISE EXCEPTION 'model reset: active job/quote/reservation or unrelated reservation link'; END IF;

    IF EXISTS (SELECT FROM public.draft_image_probe_attempts p JOIN reset_offer o ON o.id=p.offering_id
               WHERE p.status='running')
    THEN RAISE EXCEPTION 'model reset: active probe'; END IF;

    IF EXISTS (SELECT FROM public.upstream_calls c JOIN reset_call t ON t.id=c.id
               JOIN public.generation_jobs j ON j.id=c.job_id
               WHERE NOT (c.status IN ('succeeded','failed') AND c.reconciliation_status IN ('matched','not_required')
                   OR c.status='unknown' AND c.reconciliation_status IN ('matched','pending') AND j.status IN ('failed','expired')))
       OR (SELECT count(*) FROM public.upstream_calls c JOIN reset_call t ON t.id=c.id
           WHERE c.status='unknown' AND c.reconciliation_status='matched') IS DISTINCT FROM expected_unknown_matched
       OR (SELECT count(*) FROM public.upstream_calls c JOIN reset_call t ON t.id=c.id
           WHERE c.status='unknown' AND c.reconciliation_status='pending') IS DISTINCT FROM expected_unknown_pending
       OR EXISTS (SELECT FROM public.usage_records u JOIN reset_job t ON t.id=u.job_id
                  WHERE u.reconciliation_status NOT IN ('matched','not_required'))
    THEN RAISE EXCEPTION 'model reset: provider settlement has unexpected or active states'; END IF;

    IF EXISTS (SELECT FROM public.aicost_settlement_adjustments a LEFT JOIN reset_job j ON j.id=a.job_id
               LEFT JOIN reset_call c ON c.id=a.call_id WHERE (j.id IS NOT NULL OR c.id IS NOT NULL)
               AND (j.id IS NULL OR c.id IS NULL OR a.delta_points<>0 OR EXISTS (
                    SELECT FROM public.wallet_ledger l WHERE l.entry_type='generation_ledger_adjustment' AND l.source_id=a.id)))
       OR EXISTS (SELECT FROM public.wallet_ledger l JOIN reset_job j ON j.id=l.settled_ledger_job_id)
       OR (SELECT count(*) FROM public.aicost_settlement_adjustments a JOIN reset_job j ON j.id=a.job_id)
           IS DISTINCT FROM expected_adjustments
    THEN RAISE EXCEPTION 'model reset: posted, cross-scope or drifting AICost adjustments'; END IF;
END
$guard$;

-- Predicates are code-owned, never interpolated from session inputs. Each step
-- freezes physical tuples under lock and verifies only these tuples disappear.
-- Order is child first (including every known CASCADE child explicitly).
CREATE TEMP TABLE reset_table(seq integer PRIMARY KEY, name text UNIQUE NOT NULL, predicate text NOT NULL,
                              immutable_trigger text, immutable_function text) ON COMMIT DROP;
INSERT INTO reset_table VALUES
    (3, 'aicost_settlement_adjustments', 'r.job_id IN (SELECT id FROM reset_job)', 'aicost_settlement_adjustments_immutable', 'protect_aicost_settlement_adjustment'),
    (4, 'aicost_settlement_recheck_claims', 'r.call_id IN (SELECT id FROM reset_call)', NULL, NULL),
    (5, 'usage_records', 'r.job_id IN (SELECT id FROM reset_job)', NULL, NULL),
    (6, 'unconfirmed_submission_checks', 'r.call_id IN (SELECT id FROM reset_call)', NULL, NULL),
    (7, 'upstream_calls', 'r.id IN (SELECT id FROM reset_call)', NULL, NULL),
    (8, 'job_skill_snapshots', 'r.job_id IN (SELECT id FROM reset_job)', NULL, NULL),
    (9, 'skill_runs', 'r.job_id IN (SELECT id FROM reset_job)', NULL, NULL),
    (10, 'generation_jobs', 'r.id IN (SELECT id FROM reset_job)', NULL, NULL),
    (11, 'wallet_reservations', 'r.id IN (SELECT id FROM reset_reservation)', NULL, NULL),
    (12, 'quote_usage_evidence', 'r.quote_id IN (SELECT id FROM reset_quote) AND r.offering_id IN (SELECT id FROM reset_offer)', 'quote_usage_evidence_immutable', 'prevent_quote_usage_evidence_mutation'),
    (13, 'quotes', 'r.id IN (SELECT id FROM reset_quote)', NULL, NULL),
    (14, 'draft_image_probe_attempts', 'r.offering_id IN (SELECT id FROM reset_offer)', NULL, NULL),
    (15, 'model_activation_contracts', 'r.offering_id IN (SELECT id FROM reset_offer)', 'model_activation_contracts_immutable', 'prevent_model_activation_mutation'),
    (16, 'model_publication_reviews', 'r.offering_id IN (SELECT id FROM reset_offer)', 'model_publication_reviews_immutable', 'prevent_model_review_mutation'),
    (17, 'model_tests', 'r.offering_id IN (SELECT id FROM reset_offer)', 'model_tests_evidence_immutable', 'prevent_model_test_evidence_mutation'),
    (18, 'model_capabilities', 'r.offering_id IN (SELECT id FROM reset_offer)', 'model_capabilities_evidence_immutable', 'prevent_model_capability_evidence_mutation'),
    (19, 'xiaoxiao_offering_price_policies', 'r.offering_id IN (SELECT id FROM reset_offer)', NULL, NULL),
    (20, 'model_current_configurations', 'r.offering_id IN (SELECT id FROM reset_offer)', NULL, NULL),
    (21, 'model_capability_template_versions', 'r.offering_id IN (SELECT id FROM reset_offer)', 'model_capability_templates_append', 'enforce_model_capability_template_append'),
    (22, 'aicost_catalog_price_changes', 'r.offering_id IN (SELECT id FROM reset_offer)', NULL, NULL),
    (23, 'price_versions', 'r.offering_id IN (SELECT id FROM reset_offer)', 'price_versions_no_delete', 'prevent_price_version_removal'),
    (24, 'model_public_call_names', 'r.offering_id IN (SELECT id FROM reset_offer)', NULL, NULL),
    (25, 'api_key_allowed_models', 'r.offering_id IN (SELECT id FROM reset_offer)', NULL, NULL),
    (26, 'model_offerings', 'r.id IN (SELECT id FROM reset_offer)', NULL, NULL);

CREATE TEMP TABLE reset_expected_fk(child text, parent text, name text, delete_action "char",
    PRIMARY KEY (child,parent,name)) ON COMMIT DROP;
INSERT INTO reset_expected_fk VALUES
('aicost_catalog_price_changes','price_versions','aicost_catalog_price_changes_offering_id_previous_price_ve_fkey','r'),
('aicost_catalog_price_changes','price_versions','aicost_catalog_price_changes_offering_id_price_version_id_fkey','r'),
('aicost_settlement_adjustments','generation_jobs','aicost_settlement_adjustments_job_id_fkey','r'),
('aicost_settlement_adjustments','upstream_calls','aicost_settlement_adjustments_call_id_fkey','r'),
('aicost_settlement_recheck_claims','upstream_calls','aicost_settlement_recheck_claims_call_id_fkey','r'),
('api_key_allowed_models','model_offerings','api_key_allowed_models_offering_id_fkey','r'),
('draft_image_probe_attempts','model_offerings','draft_image_probe_attempts_offering_id_fkey','r'),
('draft_image_probe_attempts','model_tests','draft_image_probe_attempts_test_id_fkey','r'),
('draft_image_probe_attempts','price_versions','draft_image_probe_attempts_price_version_id_fkey','r'),
('generation_jobs','model_offerings','generation_jobs_offering_id_fkey','r'),
('generation_jobs','price_versions','generation_jobs_offering_price_fk','r'),
('generation_jobs','price_versions','generation_jobs_price_version_id_fkey','r'),
('generation_jobs','quotes','generation_jobs_quote_id_fkey','r'),
('generation_jobs','wallet_reservations','generation_jobs_reservation_id_fkey','r'),
('job_skill_snapshots','generation_jobs','job_skill_snapshots_job_id_fkey','r'),
('model_activation_contracts','model_offerings','model_activation_contracts_offering_id_fkey','r'),
('model_activation_contracts','price_versions','model_activation_contracts_price_version_id_fkey','r'),
('model_capabilities','model_offerings','model_capabilities_offering_id_fkey','c'),
('model_capability_template_versions','model_offerings','model_capability_template_versions_offering_id_fkey','r'),
('model_current_configurations','model_offerings','model_current_configurations_offering_id_fkey','c'),
('model_current_configurations','price_versions','model_current_configuration_price_fk','a'),
('model_public_call_names','model_offerings','model_public_call_names_offering_id_fkey','r'),
('model_publication_reviews','model_capabilities','model_publication_reviews_capability_id_fkey','r'),
('model_publication_reviews','model_offerings','model_publication_reviews_offering_id_fkey','r'),
('model_publication_reviews','model_tests','model_publication_reviews_test_id_fkey','r'),
('model_publication_reviews','price_versions','model_publication_reviews_price_version_id_fkey','r'),
('model_tests','model_offerings','model_tests_offering_id_fkey','c'),
('price_versions','model_offerings','price_versions_offering_id_fkey','r'),
('quote_usage_evidence','model_activation_contracts','quote_usage_evidence_activation_id_fkey','r'),
('quote_usage_evidence','model_offerings','quote_usage_evidence_offering_id_fkey','r'),
('quote_usage_evidence','model_publication_reviews','quote_usage_evidence_publication_review_id_fkey','r'),
('quote_usage_evidence','price_versions','quote_usage_evidence_price_version_id_fkey','r'),
('quote_usage_evidence','quotes','quote_usage_evidence_quote_id_fkey','r'),
('quotes','model_offerings','quotes_offering_id_fkey','r'),
('quotes','price_versions','quotes_offering_price_fk','r'),
('quotes','price_versions','quotes_price_version_id_fkey','r'),
('skill_runs','generation_jobs','skill_runs_job_id_fkey','c'),
('unconfirmed_submission_checks','upstream_calls','unconfirmed_submission_checks_call_id_fkey','c'),
('upstream_calls','generation_jobs','upstream_calls_job_id_fkey','r'),
('upstream_calls','model_activation_contracts','upstream_calls_dispatch_activation_id_fkey','r'),
('upstream_calls','model_publication_reviews','upstream_calls_dispatch_review_id_fkey','r'),
('usage_records','generation_jobs','usage_records_job_id_fkey','r'),
('usage_records','upstream_calls','usage_records_upstream_call_id_fkey','r'),
('wallet_ledger','generation_jobs','wallet_ledger_settled_ledger_job_id_fkey','r'),
('wallet_reservations','quotes','wallet_reservations_quote_id_fkey','r'),
('xiaoxiao_offering_price_policies','model_current_configurations','xiaoxiao_offering_price_policies_offering_id_fkey','c')
;

CREATE TEMP VIEW reset_live_fk AS
    SELECT ns.nspname::text AS child_schema, src.relname::text AS child, dst.relname::text AS parent,
           c.conname::text AS name, c.confdeltype AS delete_action, c.oid
    FROM pg_constraint c JOIN pg_class src ON src.oid=c.conrelid JOIN pg_namespace ns ON ns.oid=src.relnamespace
    JOIN pg_class dst ON dst.oid=c.confrelid JOIN reset_table d ON d.name=dst.relname
    WHERE c.contype='f' AND dst.relnamespace='public'::regnamespace;
CREATE TEMP VIEW reset_live_guard AS
    SELECT d.name AS relation, t.tgname::text AS trigger_name, p.proname::text AS function_name,
           t.tgenabled AS enabled, pn.nspname AS function_schema, t.tgfoid, t.tgtype, t.tgargs, t.tgqual
    FROM reset_table d JOIN pg_class c ON c.relname=d.name JOIN pg_trigger t ON t.tgrelid=c.oid
    JOIN pg_proc p ON p.oid=t.tgfoid JOIN pg_namespace pn ON pn.oid=p.pronamespace
    WHERE c.relnamespace='public'::regnamespace AND NOT t.tgisinternal AND t.tgtype & 8 <> 0;

DO $guard$
BEGIN
    IF EXISTS (SELECT child_schema,child,parent,name,delete_action FROM reset_live_fk
               EXCEPT SELECT 'public',child,parent,name,delete_action FROM reset_expected_fk)
       OR EXISTS (SELECT 'public',child,parent,name,delete_action FROM reset_expected_fk
                  EXCEPT SELECT child_schema,child,parent,name,delete_action FROM reset_live_fk)
    THEN RAISE EXCEPTION 'model reset: incoming FK topology/actions differ from reviewed schema 111'; END IF;
    IF EXISTS (SELECT FROM reset_live_guard g LEFT JOIN reset_table d ON d.name=g.relation
               WHERE g.trigger_name IS DISTINCT FROM d.immutable_trigger OR g.function_name IS DISTINCT FROM d.immutable_function
               OR g.enabled<>'O' OR g.function_schema<>'public' OR octet_length(g.tgargs)<>0 OR g.tgqual IS NOT NULL)
       OR EXISTS (SELECT FROM reset_table d WHERE d.immutable_trigger IS NOT NULL AND
                  NOT EXISTS (SELECT FROM reset_live_guard g WHERE g.relation=d.name AND g.trigger_name=d.immutable_trigger))
    THEN RAISE EXCEPTION 'model reset: missing, disabled, or unknown DELETE trigger'; END IF;
    IF EXISTS (SELECT FROM reset_table d JOIN pg_class c ON c.relname=d.name AND c.relnamespace='public'::regnamespace
               WHERE c.relkind<>'r' OR c.relispartition OR c.relhasrules OR
               EXISTS (SELECT FROM pg_inherits i WHERE c.oid IN (i.inhrelid,i.inhparent)))
    THEN RAISE EXCEPTION 'model reset: unexpected table inheritance, partition, or rewrite rules'; END IF;
END
$guard$;

-- All known inbound FK constraint triggers must remain enabled. Snapshot all
-- target triggers including unusual events and verify exact catalog restoration.
CREATE TEMP TABLE reset_trigger_before ON COMMIT DROP AS
    SELECT t.* FROM pg_trigger t JOIN pg_class c ON c.oid=t.tgrelid
    WHERE c.relnamespace='public'::regnamespace AND (c.relname IN (SELECT name FROM reset_table) OR c.relname='wallet_ledger');
DO $guard$
BEGIN
    IF EXISTS (SELECT FROM reset_trigger_before t JOIN reset_live_fk f ON f.oid=t.tgconstraint
               WHERE t.tgenabled <> 'O')
    THEN RAISE EXCEPTION 'model reset: incoming FK trigger is not normally enabled'; END IF;
END
$guard$;

CREATE TEMP TABLE reset_row(name text NOT NULL, loc tid NOT NULL, target boolean NOT NULL, fingerprint text,
                            PRIMARY KEY(name,loc)) ON COMMIT DROP;
CREATE TEMP TABLE reset_plan(name text PRIMARY KEY, affected bigint NOT NULL, fingerprint text) ON COMMIT DROP;
DO $freeze$
DECLARE d record; plan text;
BEGIN
    FOR d IN SELECT name, predicate FROM reset_table UNION ALL
             SELECT unnest(ARRAY['users','wallets','api_keys','wallet_ledger','recharges','recharge_reversals',
                                 'payment_orders','payment_packages','payment_refunds']), 'false'
    LOOP
        EXECUTE format('INSERT INTO reset_row SELECT %L, r.ctid, (%s) IS TRUE,
                         CASE WHEN (%s) IS TRUE THEN md5(to_jsonb(r)::text) END FROM ONLY public.%I r',
                       d.name, d.predicate, d.predicate, d.name);
    END LOOP;
    INSERT INTO reset_plan SELECT definition.name, count(r.loc), md5(string_agg(r.fingerprint, ',' ORDER BY r.fingerprint))
    FROM reset_table definition LEFT JOIN reset_row r ON r.name=definition.name AND r.target GROUP BY definition.name;
    SELECT md5(string_agg(format('%s:%s:%s',name,affected,fingerprint), ',' ORDER BY name)) INTO plan FROM reset_plan;
    IF current_setting('model_reset.mode', true)='apply' AND
       plan IS DISTINCT FROM current_setting('model_reset.expected_plan', true)
    THEN RAISE EXCEPTION 'model reset: deletion plan differs from the authorized dry-run'; END IF;
END
$freeze$;

DO $apply$
DECLARE d record; edge record; condition text; linked boolean; expected bigint; n bigint; changed boolean;
BEGIN
    FOR d IN SELECT * FROM reset_table ORDER BY seq LOOP
        SELECT affected INTO STRICT expected FROM reset_plan WHERE name=d.name;
        IF expected=0 THEN CONTINUE; END IF;

        -- Prove each known CASCADE has zero remaining children before deleting
        -- its parent. NO ACTION/RESTRICT stay enforced by PostgreSQL itself.
        FOR edge IN SELECT f.child, c.conkey, c.confkey, c.conrelid, c.confrelid
                    FROM reset_live_fk f JOIN pg_constraint c ON c.oid=f.oid
                    WHERE f.parent=d.name AND f.delete_action='c'
        LOOP
            SELECT string_agg(format('s.%I = p.%I',sa.attname,pa.attname),' AND ') INTO condition
            FROM unnest(edge.conkey,edge.confkey) AS k(src,dst)
            JOIN pg_attribute sa ON sa.attrelid=edge.conrelid AND sa.attnum=k.src
            JOIN pg_attribute pa ON pa.attrelid=edge.confrelid AND pa.attnum=k.dst;
            EXECUTE format('SELECT EXISTS (SELECT FROM ONLY public.%I s JOIN ONLY public.%I p ON %s
                       JOIN reset_row f ON f.loc=p.ctid AND f.name=%L AND f.target)', edge.child,d.name,condition,d.name) INTO linked;
            IF linked THEN RAISE EXCEPTION 'model reset: cascade would touch remaining % rows', edge.child; END IF;
        END LOOP;

        IF d.immutable_trigger IS NOT NULL THEN
            EXECUTE format('ALTER TABLE ONLY public.%I DISABLE TRIGGER %I',d.name,d.immutable_trigger);
        END IF;
        EXECUTE format('DELETE FROM ONLY public.%I r USING reset_row f WHERE f.name=%L AND f.target AND r.ctid=f.loc',d.name,d.name);
        GET DIAGNOSTICS n = ROW_COUNT;
        IF n<>expected THEN RAISE EXCEPTION 'model reset: % removed %, expected %', d.name,n,expected; END IF;
        IF d.immutable_trigger IS NOT NULL THEN
            EXECUTE format('ALTER TABLE ONLY public.%I ENABLE TRIGGER %I',d.name,d.immutable_trigger);
        END IF;
    END LOOP;

    -- An unchanged heap tuple identity (in these locked, ordinary tables)
    -- proves retained rows were not updated/deleted; compare both directions.
    FOR d IN SELECT DISTINCT name FROM reset_row UNION SELECT name FROM reset_table LOOP
        EXECUTE format('SELECT EXISTS ((SELECT loc FROM reset_row WHERE name=%L AND NOT target
                        EXCEPT SELECT ctid FROM ONLY public.%I) UNION ALL (SELECT ctid FROM ONLY public.%I
                        EXCEPT SELECT loc FROM reset_row WHERE name=%L AND NOT target))',d.name,d.name,d.name,d.name) INTO changed;
        IF changed THEN RAISE EXCEPTION 'model reset: unexpected change in % retained tuples',d.name; END IF;
    END LOOP;
    IF EXISTS (SELECT FROM reset_trigger_before b FULL JOIN pg_trigger t ON b.oid=t.oid
               WHERE (b.oid IS NOT NULL OR t.tgrelid IN (
                   SELECT c.oid FROM pg_class c WHERE c.relnamespace='public'::regnamespace
                   AND (c.relname IN (SELECT name FROM reset_table) OR c.relname='wallet_ledger')))
               AND to_jsonb(b) IS DISTINCT FROM to_jsonb(t))
    THEN RAISE EXCEPTION 'model reset: trigger state not restored'; END IF;
END
$apply$;

SELECT name, affected FROM reset_plan ORDER BY name;
SELECT md5(string_agg(format('%s:%s:%s',name,affected,fingerprint), ',' ORDER BY name)) AS verified_plan
FROM reset_plan;

-- SQL-only dispatch; no user-controlled statement interpolation. For apply,
-- the transaction deliberately remains open; for every other mode it rolls
-- back via the runner (see runner requirements below).
-- PostgreSQL has no conditional top-level transaction statement in plain SQL.
-- A generic client MUST issue ROLLBACK by default and never auto-COMMIT.
