-- The flow diagram now uses the live queue; stop recording short-lived events.
DROP TRIGGER IF EXISTS generation_job_flow ON public.generation_jobs;
DROP TRIGGER IF EXISTS generation_evidence_flow ON public.upstream_calls;
DROP TRIGGER IF EXISTS generation_charge_flow ON public.wallet_ledger;
DROP FUNCTION IF EXISTS public.record_generation_job_flow();
DROP FUNCTION IF EXISTS public.record_generation_evidence_flow();
DROP FUNCTION IF EXISTS public.record_generation_charge_flow();
DROP TABLE IF EXISTS public.generation_flow_events;
