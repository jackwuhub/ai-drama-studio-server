-- NULL means no per-Key budget; existing numeric limits remain unchanged.
ALTER TABLE public.api_keys ALTER COLUMN points_limit DROP NOT NULL;
COMMENT ON COLUMN public.api_keys.points_limit IS '该 Key 生命周期累计积分上限，六位小数；NULL 表示不设单 Key 上限，仍由用户钱包扣费。';
