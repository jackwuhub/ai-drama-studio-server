ALTER TABLE public.upstream_calls
    ADD COLUMN dispatch_review_id uuid REFERENCES public.model_publication_reviews(id) ON DELETE RESTRICT,
    ADD COLUMN dispatch_pricing jsonb,
    ADD COLUMN dispatch_constraints jsonb,
    ADD COLUMN observed_result jsonb,
    ADD COLUMN inline_result bytea;

COMMENT ON COLUMN public.upstream_calls.dispatch_review_id IS '提交时关联的审核版本。';
COMMENT ON COLUMN public.upstream_calls.dispatch_pricing IS '提交时目录中的上游模型价格快照。';
COMMENT ON COLUMN public.upstream_calls.dispatch_constraints IS '提交时审核的计费及结果约束。';
COMMENT ON COLUMN public.upstream_calls.observed_result IS '账单对账前已验证的用量和结果引用。';
COMMENT ON COLUMN public.upstream_calls.inline_result IS '上游仅返回内联图片时保存的已验证结果字节。';
