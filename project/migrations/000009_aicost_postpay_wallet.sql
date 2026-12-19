ALTER TABLE public.wallets DROP CONSTRAINT wallets_available_points_check;
ALTER TABLE public.wallet_ledger DROP CONSTRAINT wallet_ledger_available_after_check;

COMMENT ON TABLE public.wallets IS '用户积分余额快照：与只追加流水共同维护，事务锁确保并发账务一致。';
COMMENT ON COLUMN public.wallets.available_points IS '当前可用积分，固定六位小数，按实际上游用量结算时可能为负。';
