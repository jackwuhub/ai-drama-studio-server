CREATE TABLE public.model_capability_template_versions (
    model_id text NOT NULL CHECK (length(model_id) BETWEEN 1 AND 200),
    version bigint NOT NULL CHECK (version > 0),
    specification jsonb NOT NULL CHECK (jsonb_typeof(specification) = 'object'),
    created_by uuid NOT NULL REFERENCES public.operators(id),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (model_id, version)
);
COMMENT ON TABLE public.model_capability_template_versions IS
    '运营模型能力草稿的追加版本；不改变已上架执行合同。后续统一客户端及测试表单共用的参数来源。';
COMMENT ON COLUMN public.model_capability_template_versions.specification IS
    '通用参数、上传素材规则及受支持适配器ID；不含凭据、任意URL或私有Skill正文。';
