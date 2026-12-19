-- Operators may list a priced offering before it is eligible for invocation.
-- The original status='published' gate, and all review/quote evidence guards,
-- continue to operate unchanged. Existing callable offerings need no backfill.
ALTER TABLE public.model_offerings
    ADD COLUMN listed_at timestamptz,
    ADD CONSTRAINT model_offerings_listing_only_state
        CHECK (listed_at IS NULL OR status IN ('draft', 'unpublished'));

COMMENT ON COLUMN public.model_offerings.listed_at IS '已由运营显式上架、但尚未通过调用审核的时间；不授予公开 API、报价或钱包权限。';
