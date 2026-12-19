ALTER TABLE public.workbench_skill_uploads
    ADD COLUMN markdown_revision bigint NOT NULL DEFAULT 1 CHECK (markdown_revision > 0);
