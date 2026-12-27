-- Skill support has been removed. Preserve generation jobs and all billing
-- records, including jobs created by the former continuity analysis.
-- Do not use CASCADE. Unexpected dependencies must stop the migration.
SET LOCAL lock_timeout = '5s';

DELETE FROM public.idempotency_requests
WHERE resource_type IN ('skill', 'skill_manual', 'skill_upload', 'skill_catalog');

DELETE FROM public.audit_events
WHERE resource_type IN ('skill', 'skill_manual', 'skill_upload', 'skill_catalog');

DROP TABLE public.skill_continuity_recognitions;
DROP TABLE public.skill_runs;
DROP TABLE public.job_skill_snapshots;
DROP TABLE public.skill_revisions;
DROP TABLE public.skills;
DROP TABLE public.workbench_skill_uploads;
DROP TABLE public.workbench_builtin_skill_metadata;
DROP TABLE public.skill_manual_documents;
DROP TABLE public.skill_manual_categories;
DROP TABLE public.skill_manuals;

DROP FUNCTION public.sync_skill_manual_document();
DROP FUNCTION public.skill_manual_default_category(text);
DROP FUNCTION public.skill_manual_default_title(text);
