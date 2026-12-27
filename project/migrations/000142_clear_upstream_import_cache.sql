-- Retire full upstream catalog imports. Current execution uses the platform
-- configuration and the separate model identity receipts.
LOCK TABLE public.upstream_catalog_snapshots IN SHARE ROW EXCLUSIVE MODE;

DELETE FROM public.xiaoxiao_directory_observations;
DELETE FROM public.xiaoxiao_catalog_price_observation;
DELETE FROM public.xiaoxiao_catalog_change_notices;
DELETE FROM public.xiaoxiao_offering_price_policies;
DELETE FROM public.xiaoxiao_model_id_observations;
DELETE FROM public.aicost_catalog_sync_notices;
DELETE FROM public.aicost_catalog_sync_state;
DELETE FROM public.aicost_catalog_observations;
DELETE FROM public.aicost_catalog_changes;
DELETE FROM public.model_import_defaults;

ALTER TABLE public.upstream_catalog_snapshots DISABLE TRIGGER upstream_catalog_snapshots_immutable;
DELETE FROM public.upstream_catalog_snapshots;
ALTER TABLE public.upstream_catalog_snapshots ENABLE TRIGGER upstream_catalog_snapshots_immutable;
