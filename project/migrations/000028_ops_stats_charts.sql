ALTER TABLE public.ops_stats_half_hour
    ADD COLUMN charged_points numeric NOT NULL DEFAULT 0,
    ADD COLUMN refunded_points numeric NOT NULL DEFAULT 0;

ALTER TABLE public.ops_stats_model_half_hour
    ADD COLUMN jobs bigint NOT NULL DEFAULT 0,
    ADD COLUMN succeeded bigint NOT NULL DEFAULT 0,
    ADD COLUMN failed bigint NOT NULL DEFAULT 0,
    ADD COLUMN net_points numeric NOT NULL DEFAULT 0;

CREATE TABLE public.ops_stats_active_users_daily (
    day date PRIMARY KEY,
    active_users bigint NOT NULL
);

-- Historical calls may have no dispatch timestamp; confirmed legacy calls fall
-- back to the call record timestamp. The expression also covers calls created
-- before the reporting window but submitted inside it.
CREATE INDEX upstream_calls_ops_dispatch_time_idx
    ON public.upstream_calls ((COALESCE(submitted_at, created_at)));

COMMENT ON TABLE public.ops_stats_active_users_daily IS '运营读模型：按北京时间统计有上游受理或响应证据的去重用户，只保存日聚合，不保存用户 ID。';
COMMENT ON TABLE public.ops_stats_model_half_hour IS '运营读模型：调用按调用记录创建时间；任务、终态及账本净积分按任务创建时间。';

-- Do not advertise old projections with defaulted chart metrics as refreshed.
DELETE FROM public.ops_stats_refresh;
DELETE FROM public.ops_stats_half_hour;
DELETE FROM public.ops_stats_model_half_hour;
