CREATE TABLE public.draft_image_probe_attempts (
    offering_id uuid NOT NULL REFERENCES public.model_offerings(id) ON DELETE RESTRICT,
    price_version_id uuid NOT NULL REFERENCES public.price_versions(id) ON DELETE RESTRICT,
    operator_id uuid NOT NULL REFERENCES public.operators(id) ON DELETE RESTRICT,
    attempt_key varchar(100) NOT NULL,
    status text NOT NULL CHECK (status IN ('running','verified','needs_review','unknown','failed')),
    request_id varchar(200),
    test_id uuid REFERENCES public.model_tests(id) ON DELETE RESTRICT,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CHECK ((status = 'verified') = (test_id IS NOT NULL)),
    PRIMARY KEY (offering_id, price_version_id),
    UNIQUE (offering_id, attempt_key)
);

CREATE UNIQUE INDEX draft_image_probe_unresolved_offering_idx
    ON public.draft_image_probe_attempts (offering_id)
    WHERE status IN ('running','unknown','needs_review');
