-- WeChat Native orders and refunds use the UUID without hyphens as the
-- out_trade_no / out_refund_no. No provider payloads are stored.
CREATE TABLE public.payment_packages (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name varchar(120) NOT NULL CHECK (btrim(name) <> ''),
    points bigint NOT NULL CHECK (points BETWEEN 1 AND 99999999999999),
    base_price_fen bigint NOT NULL CHECK (base_price_fen BETWEEN 1 AND 2147483647),
    markup_bps bigint NOT NULL CHECK (markup_bps BETWEEN 0 AND 2147483647),
    enabled boolean NOT NULL,
    sort integer NOT NULL CHECK (sort >= 0),
    CHECK (round(base_price_fen::numeric * (10000 + markup_bps) / 10000) <= 2147483647)
);

CREATE TABLE public.payment_orders (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES public.users(id) ON DELETE RESTRICT,
    package_id uuid NOT NULL REFERENCES public.payment_packages(id) ON DELETE RESTRICT,
    package_name varchar(120) NOT NULL,
    points bigint NOT NULL CHECK (points BETWEEN 1 AND 99999999999999),
    base_price_fen bigint NOT NULL CHECK (base_price_fen > 0),
    price_fen bigint NOT NULL CHECK (price_fen BETWEEN base_price_fen AND 2147483647),
    status varchar(20) NOT NULL DEFAULT 'pending' CHECK (status IN
        ('pending','paid','refunding','partially_refunded','refunded','closed')),
    code_url varchar(1024),
    transaction_id varchar(64) UNIQUE,
    created_at timestamptz NOT NULL DEFAULT date_trunc('second', clock_timestamp()),
    expires_at timestamptz NOT NULL,
    paid_at timestamptz,
    next_check_at timestamptz NOT NULL DEFAULT (clock_timestamp()+interval '30 seconds'),
    CHECK (expires_at > created_at),
    CHECK ((status IN ('pending','closed') AND transaction_id IS NULL AND paid_at IS NULL)
        OR (status NOT IN ('pending','closed') AND transaction_id IS NOT NULL
            AND paid_at IS NOT NULL AND paid_at BETWEEN created_at AND expires_at))
);
CREATE INDEX payment_orders_created_idx ON public.payment_orders(created_at DESC, id DESC);
CREATE INDEX payment_orders_owner_idx ON public.payment_orders(user_id, created_at DESC, id DESC);
CREATE UNIQUE INDEX payment_orders_one_pending_idx ON public.payment_orders(user_id, package_id) WHERE status='pending';
CREATE INDEX payment_orders_check_idx ON public.payment_orders(next_check_at, id) WHERE status='pending';

CREATE TABLE public.payment_refunds (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    order_id uuid NOT NULL REFERENCES public.payment_orders(id) ON DELETE RESTRICT,
    operator_id uuid NOT NULL REFERENCES public.operators(id) ON DELETE RESTRICT,
    idempotency_key varchar(128) NOT NULL CHECK (btrim(idempotency_key) <> ''),
    amount_fen bigint NOT NULL CHECK (amount_fen BETWEEN 1 AND 2147483647),
    points numeric(20,6) NOT NULL CHECK (points > 0),
    status varchar(16) NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','succeeded','failed')),
    provider_refund_id varchar(64) UNIQUE,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    next_check_at timestamptz NOT NULL DEFAULT (clock_timestamp()+interval '30 seconds'),
    UNIQUE(operator_id, idempotency_key),
    CHECK (status='pending' OR provider_refund_id IS NOT NULL)
);
CREATE INDEX payment_refunds_order_idx ON public.payment_refunds(order_id, created_at, id);
CREATE INDEX payment_refunds_check_idx ON public.payment_refunds(next_check_at, id) WHERE status='pending';

ALTER TABLE public.wallet_ledger DROP CONSTRAINT wallet_ledger_entry_type_check;
ALTER TABLE public.wallet_ledger ADD CONSTRAINT wallet_ledger_entry_type_check CHECK (entry_type IN (
    'manual_recharge','recharge_reversal','generation_reserve','generation_charge','generation_release',
    'generation_refund','payment_recharge','payment_refund_reserve','payment_refund_capture','payment_refund_release'
));
