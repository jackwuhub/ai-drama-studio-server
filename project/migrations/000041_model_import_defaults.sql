-- Disposable operator-only import suggestions. Neither model identity nor any
-- published/executed contract may reference this table. Do not add foreign keys
-- in either direction: pruning imports must not change production behavior.
CREATE TABLE public.model_import_defaults (
    snapshot_id uuid NOT NULL,
    upstream_model_id text NOT NULL CHECK (octet_length(upstream_model_id) BETWEEN 1 AND 200),
    parser_version text NOT NULL CHECK (octet_length(parser_version) BETWEEN 1 AND 120),
    suggestion jsonb NOT NULL CHECK (jsonb_typeof(suggestion) = 'object'),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (snapshot_id, upstream_model_id, parser_version)
);

COMMENT ON TABLE public.model_import_defaults IS '可删除的运营模型导入建议；不是模型身份、参数合同、计价或任务数据。';
