-- Retain package rows referenced by historical orders and distinguish deletion from delisting.
ALTER TABLE public.payment_packages
    ADD COLUMN deleted_at timestamptz,
    ADD CONSTRAINT payment_packages_deleted_not_enabled CHECK (deleted_at IS NULL OR NOT enabled);
