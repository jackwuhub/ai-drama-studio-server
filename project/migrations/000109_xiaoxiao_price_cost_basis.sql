-- Remember the last comparable benchmark used by an explicit markup save or
-- successful follow update. This is operator-only evidence, separate from the
-- immutable price and its execution origin; existing policies are not backfilled.
ALTER TABLE public.xiaoxiao_offering_price_policies
    ADD COLUMN cost_basis jsonb CHECK (jsonb_typeof(cost_basis) = 'object');
