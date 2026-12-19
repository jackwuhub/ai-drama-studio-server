-- 清理由项目经理确认不属于本系统的旧管理员/角色表。
-- 当前项目使用 operators/operator_sessions，运营账号统一管理员，不做角色细分。
DROP TABLE IF EXISTS public.admin_operation_audits CASCADE;
DROP TABLE IF EXISTS public.admin_role_permissions CASCADE;
DROP TABLE IF EXISTS public.admin_sessions CASCADE;
DROP TABLE IF EXISTS public.admin_user_roles CASCADE;
DROP TABLE IF EXISTS public.admin_roles CASCADE;
DROP TABLE IF EXISTS public.admin_users CASCADE;
