-- The removed HTTP operationAudit middleware wrote successful events with a
-- verified principal and without a request ID or metadata. Only its exact
-- action/resource/actor combinations are eligible, not whole action families.
DELETE FROM public.audit_events AS e
USING (VALUES
    ('auth.registered', 'user', 'user'),
    ('auth.login', 'user', 'user'),
    ('auth.login', 'operator', 'operator'),
    ('auth.logout', 'user', 'user'),
    ('auth.logout', 'operator', 'operator'),
    ('auth.password_changed', 'user', 'user'),
    ('auth.password_changed', 'operator', 'operator'),
    ('operator.renamed', 'operator', 'operator'),
    ('invite_code.created', 'invite_code', 'user'),
    ('activation.redeemed', 'activation_code', 'user'),
    ('activation.created', 'activation_code', 'operator'),
    ('activation.exported', 'activation_code', 'operator'),
    ('activation.bound', 'activation_code', 'operator'),
    ('wallet.recharged', 'recharge', 'operator'),
    ('wallet.reversed', 'recharge', 'operator'),
    ('api_key.created', 'api_key', 'user'),
    ('api_key.models_updated', 'api_key', 'user'),
    ('api_key.paused', 'api_key', 'user'),
    ('api_key.resumed', 'api_key', 'user'),
    ('api_key.deleted', 'api_key', 'user'),
    -- Both the browser and API-key /v1/generations submissions used a user actor.
    ('generation.submitted', 'generation_job', 'user'),
    ('generation.validated', 'generation_job', 'operator'),
    ('model.markup_updated', 'model_catalog', 'operator'),
    ('model.price_draft_saved', 'model_offering', 'operator'),
    ('model.offering_updated', 'model_offering', 'operator'),
    ('model.public_description_updated', 'model_offering', 'operator'),
    ('model.draft_removed', 'model_offering', 'operator'),
    ('model.catalog_synced', 'model_catalog', 'operator'),
    ('model.catalog_offering_added', 'model_offering', 'operator'),
    ('model.configuration_created', 'model_offering', 'operator'),
    ('model.configuration_saved', 'model_offering', 'operator'),
    ('model.test_imported', 'model_offering', 'operator'),
    ('worker.reconciliation_triggered', 'reconciliation_worker', 'operator'),
    ('worker.reconciliation_restarted', 'reconciliation_worker', 'operator')
) AS http_action(action, resource_type, actor_type)
WHERE e.action = http_action.action
  AND e.resource_type = http_action.resource_type
  AND e.actor_type = http_action.actor_type
  AND e.outcome = 'succeeded'
  AND e.actor_id IS NOT NULL
  AND e.request_id IS NULL
  AND e.metadata = '{}'::jsonb;

-- Only the pagination indexes introduced by 000014 are obsolete. The audit
-- table and its actor, resource, and ops-refund indexes are still in use.
DROP INDEX public.audit_events_occurred_idx;
DROP INDEX public.audit_events_actor_page_idx;
