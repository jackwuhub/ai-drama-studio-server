-- Only trusted complete-round publishers may write a price change. Keep the
-- immutable audit event in the same transaction as the current-price pointer.
CREATE TABLE public.aicost_catalog_price_changes (
    offering_id uuid NOT NULL,
    price_version_id uuid PRIMARY KEY,
    previous_price_version_id uuid NOT NULL,
    effective_at timestamptz NOT NULL,
    FOREIGN KEY (offering_id, price_version_id) REFERENCES public.price_versions(offering_id,id) ON DELETE RESTRICT,
    FOREIGN KEY (offering_id, previous_price_version_id) REFERENCES public.price_versions(offering_id,id) ON DELETE RESTRICT,
    CHECK (price_version_id <> previous_price_version_id)
);

COMMENT ON TABLE public.aicost_catalog_price_changes IS
    '可信完整目录调价事件，与不可变新旧平台售价关联；不参与执行路由或结算。';
