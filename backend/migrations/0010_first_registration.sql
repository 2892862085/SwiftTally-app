-- 首次注册只分配一次管理员权限。升级时保留现有角色，包括已撤销的权限。
ALTER TABLE site_settings ADD COLUMN admin_initialized boolean NOT NULL DEFAULT false;
UPDATE site_settings SET admin_initialized = EXISTS (
    SELECT 1 FROM users WHERE is_admin OR password_hash IS NOT NULL
) WHERE id = 1;
