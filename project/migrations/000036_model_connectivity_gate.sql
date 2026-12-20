-- Connectivity evidence is isolated from historical tests, publication reviews,
-- user jobs, and ledger reconciliation. A reservation precedes upstream dispatch.
CREATE TABLE public.model_connectivity_attempts (
    attempt_no bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    receipt_id varchar(160) NOT NULL UNIQUE CHECK (nullif(btrim(receipt_id), '') IS NOT NULL),
    offering_id uuid NOT NULL REFERENCES public.model_offerings(id) ON DELETE RESTRICT,
    price_version_id uuid NOT NULL REFERENCES public.price_versions(id) ON DELETE RESTRICT,
    source_snapshot_id uuid NOT NULL REFERENCES public.upstream_catalog_snapshots(id) ON DELETE RESTRICT,
    credential_scope varchar(120) NOT NULL CHECK (nullif(btrim(credential_scope), '') IS NOT NULL),
    upstream_model_id varchar(200) NOT NULL CHECK (nullif(btrim(upstream_model_id), '') IS NOT NULL),
    endpoint_type varchar(80) NOT NULL CHECK (nullif(btrim(endpoint_type), '') IS NOT NULL),
    wire_protocol varchar(80) NOT NULL CHECK (nullif(btrim(wire_protocol), '') IS NOT NULL),
    constraints_json jsonb NOT NULL CHECK (jsonb_typeof(constraints_json) = 'object'),
    operator_id uuid NOT NULL REFERENCES public.operators(id) ON DELETE RESTRICT,
    status varchar(8) NOT NULL CHECK (status IN ('pending', 'passed', 'failed')),
    started_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    finished_at timestamptz,
    CHECK ((status = 'pending') = (finished_at IS NULL))
);
CREATE INDEX model_connectivity_attempts_latest_idx ON public.model_connectivity_attempts(offering_id, attempt_no DESC);
COMMENT ON TABLE public.model_connectivity_attempts IS '运营连通性测试，仅证明固定版本、凭据分组和协议返回有效结果；不作为结算凭证。';

-- Do not allow returning or deleting an attempt to make an older pass newest.
-- Writers take the offering lock before inserting/updating the evidence row.
CREATE FUNCTION public.enforce_model_connectivity_attempt() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NEW.status <> 'pending' OR NEW.finished_at IS NOT NULL THEN
            RAISE EXCEPTION 'model connectivity attempt must start pending';
        END IF;
        NEW.started_at := clock_timestamp();
        RETURN NEW;
    END IF;
    IF TG_OP = 'UPDATE' THEN
        IF OLD.status = 'pending' AND NEW.status IN ('passed', 'failed')
           AND (to_jsonb(NEW) - 'status' - 'finished_at') = (to_jsonb(OLD) - 'status' - 'finished_at') THEN
            NEW.finished_at := clock_timestamp();
            RETURN NEW;
        END IF;
    END IF;
    RAISE EXCEPTION 'model connectivity attempt is immutable apart from its pending-to-terminal transition';
END $$;
CREATE TRIGGER model_connectivity_attempts_lifecycle
BEFORE INSERT OR UPDATE OR DELETE ON public.model_connectivity_attempts
FOR EACH ROW EXECUTE FUNCTION public.enforce_model_connectivity_attempt();
CREATE TRIGGER model_connectivity_attempts_no_truncate
BEFORE TRUNCATE ON public.model_connectivity_attempts
FOR EACH STATEMENT EXECUTE FUNCTION public.enforce_model_connectivity_attempt();

-- The operator probe runs the same upstream wire as platform Chat for text,
-- or the frozen media adapter. This mirrors the candidate selector in Go.
CREATE FUNCTION public.model_connectivity_wire(endpoint text, contract jsonb)
RETURNS text LANGUAGE sql IMMUTABLE AS $$
    SELECT CASE
      WHEN endpoint = 'chat' THEN CASE
        WHEN contract->'text_wire_protocols' ? 'openai_chat' THEN 'openai_chat'
        WHEN contract->'text_wire_protocols' ? 'anthropic_messages' THEN 'anthropic_messages'
        WHEN contract->'text_wire_protocols' ? 'openai_responses' THEN 'openai_responses'
        WHEN contract->'text_wire_protocols' ? 'gemini_generate_content' THEN 'gemini_generate_content'
        ELSE contract->>'text_wire_protocol' END
      WHEN endpoint IN ('image_generation', 'image_edit') THEN COALESCE(contract->>'image_wire_protocol', 'openai_images')
      WHEN endpoint = 'video_generation' THEN 'openai_videos'
    END;
$$;

-- The same offering row is locked by price writes, connectivity start/finish,
-- and publication. Check status of the newest *attempt*, not just newest pass.
CREATE FUNCTION public.gate_model_connectivity_publication() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    activation public.model_activation_contracts%ROWTYPE;
    attempt public.model_connectivity_attempts%ROWTYPE;
BEGIN
    IF NEW.status <> 'published' THEN RETURN NEW; END IF;
    IF TG_OP = 'UPDATE' THEN
        -- Historical listings remain published; unrelated updates aren't a new publication.
        IF OLD.status = 'published' AND NEW.published_at IS NOT DISTINCT FROM OLD.published_at
           AND NEW.upstream_snapshot_id IS NOT DISTINCT FROM OLD.upstream_snapshot_id
           AND NEW.upstream_model_id IS NOT DISTINCT FROM OLD.upstream_model_id
           AND NEW.capability IS NOT DISTINCT FROM OLD.capability THEN
            RETURN NEW;
        END IF;
    END IF;
    SELECT * INTO activation FROM public.model_activation_contracts
    WHERE id = public.current_model_activation_id(NEW.id, NEW.upstream_snapshot_id,
        NEW.upstream_model_id, NEW.published_at, clock_timestamp());
    IF NOT FOUND OR activation.endpoint_type IS DISTINCT FROM
       (CASE WHEN NEW.capability = 'text' THEN 'chat' ELSE NEW.capability END) THEN
        RAISE EXCEPTION 'model publication requires current connectivity evidence';
    END IF;
    SELECT * INTO attempt FROM public.model_connectivity_attempts
    WHERE offering_id = NEW.id ORDER BY attempt_no DESC LIMIT 1;
    IF NOT FOUND OR attempt.status <> 'passed' OR attempt.finished_at > NEW.published_at
       OR attempt.price_version_id IS DISTINCT FROM activation.price_version_id
       OR attempt.source_snapshot_id IS DISTINCT FROM activation.source_snapshot_id
       OR attempt.credential_scope IS DISTINCT FROM activation.credential_scope
       OR attempt.upstream_model_id IS DISTINCT FROM activation.upstream_model_id
       OR attempt.endpoint_type IS DISTINCT FROM activation.endpoint_type
       OR attempt.constraints_json IS DISTINCT FROM activation.constraints_json
       OR attempt.wire_protocol IS DISTINCT FROM public.model_connectivity_wire(activation.endpoint_type, activation.constraints_json) THEN
        RAISE EXCEPTION 'model publication requires current connectivity evidence';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER model_offerings_connectivity_gate
BEFORE INSERT OR UPDATE ON public.model_offerings
FOR EACH ROW EXECUTE FUNCTION public.gate_model_connectivity_publication();
