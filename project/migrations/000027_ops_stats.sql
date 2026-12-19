-- Source time-range indexes keep a periodic rebuild bounded to the report's
-- retained window. The existing upstream_calls(job_id, sequence_no) unique
-- index and wallet_ledger(entry_type, source_id) unique index cover those joins.
CREATE INDEX generation_jobs_ops_created_idx ON public.generation_jobs(created_at);
CREATE INDEX upstream_calls_ops_created_idx ON public.upstream_calls(created_at);
CREATE INDEX usage_records_ops_matched_log_idx ON public.usage_records(upstream_call_id, job_id)
    WHERE source = 'upstream_log' AND reconciliation_status = 'matched';
CREATE INDEX audit_events_ops_refunds_idx ON public.audit_events(resource_id, id)
    WHERE action = 'generation.refunded' AND resource_type = 'generation_job' AND outcome = 'succeeded';

CREATE TABLE public.ops_stats_refresh (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    generated_at timestamptz NOT NULL
);

CREATE TABLE public.ops_stats_half_hour (
    bucket_start timestamptz PRIMARY KEY,
    jobs bigint NOT NULL,
    succeeded bigint NOT NULL,
    failed bigint NOT NULL,
    submit_unknown bigint NOT NULL,
    settlement_pending bigint NOT NULL,
    net_points numeric NOT NULL,
    matched_net_points numeric NOT NULL,
    unknown_net_points numeric NOT NULL,
    matched_jobs bigint NOT NULL,
    unknown_jobs bigint NOT NULL,
    matched_upstream_usd numeric,
    matched_points_usd numeric
);

CREATE TABLE public.ops_stats_model_half_hour (
    bucket_start timestamptz NOT NULL,
    offering_id uuid NOT NULL,
    capability varchar(32) NOT NULL,
    calls bigint NOT NULL,
    PRIMARY KEY (bucket_start, offering_id, capability)
);

COMMENT ON TABLE public.ops_stats_half_hour IS '运营读模型：按任务创建时间分半小时汇总最新状态及已入账净积分；上游金额只限可比任务。';
COMMENT ON TABLE public.ops_stats_model_half_hour IS '运营读模型：按上游调用记录的创建时间分半小时汇总，调度记录可能早于实际发出请求。';
