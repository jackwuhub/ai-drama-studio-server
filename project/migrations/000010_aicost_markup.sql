CREATE TABLE public.aicost_markup (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    markup_percent numeric NOT NULL CHECK (markup_percent >= 0),
    updated_by uuid NOT NULL REFERENCES public.operators(id),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
