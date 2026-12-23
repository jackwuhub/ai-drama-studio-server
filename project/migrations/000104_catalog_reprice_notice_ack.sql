-- Acknowledging an operator notice never edits the immutable price versions
-- or removes the committed price-change event.
ALTER TABLE public.aicost_catalog_price_changes
    ADD COLUMN acknowledged_at timestamptz,
    ADD COLUMN acknowledged_by uuid REFERENCES public.operators(id) ON DELETE RESTRICT,
    ADD CHECK ((acknowledged_at IS NULL) = (acknowledged_by IS NULL));

CREATE INDEX aicost_catalog_price_changes_unread_idx
    ON public.aicost_catalog_price_changes (effective_at DESC, price_version_id)
    WHERE acknowledged_at IS NULL;
