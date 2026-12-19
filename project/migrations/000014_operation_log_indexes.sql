CREATE INDEX audit_events_occurred_idx ON public.audit_events(occurred_at DESC, id DESC);
CREATE INDEX audit_events_actor_page_idx ON public.audit_events(actor_type, actor_id, occurred_at DESC, id DESC);
