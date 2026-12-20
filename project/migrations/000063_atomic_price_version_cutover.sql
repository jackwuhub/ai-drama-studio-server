-- A live price edit retires the previous version and publishes its replacement
-- in one transaction. Compare retirement to the start of the update statement
-- so it can use a database-clock cutover without a future scheduling delay.
CREATE OR REPLACE FUNCTION public.prevent_price_version_rewrite() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF ROW(NEW.id, NEW.offering_id, NEW.version_no, NEW.billing_unit,
           NEW.pricing_rule, NEW.upstream_reference, NEW.currency_or_unit,
           NEW.effective_at, NEW.created_by, NEW.created_at)
       IS DISTINCT FROM
       ROW(OLD.id, OLD.offering_id, OLD.version_no, OLD.billing_unit,
           OLD.pricing_rule, OLD.upstream_reference, OLD.currency_or_unit,
           OLD.effective_at, OLD.created_by, OLD.created_at)
       OR (NEW.retired_at IS DISTINCT FROM OLD.retired_at
           AND NOT (OLD.retired_at IS NULL AND NEW.retired_at IS NOT NULL
                    AND NEW.retired_at >= statement_timestamp()))
    THEN
        RAISE EXCEPTION 'price version calculation and provenance are immutable';
    END IF;
    RETURN NEW;
END $$;
