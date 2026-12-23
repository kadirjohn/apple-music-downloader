-- 005_guest_download: a separate, explicit permission for unauthenticated delivery.
--
-- `allowed_web` says a member may download through the web site. A visitor who never
-- signed in is a different grant, and the spec requires that widening member access
-- never silently widens public access. So every existing policy starts closed
-- (DEFAULT 0) and an operator opts a policy in on the Rights screen.
--
-- The column is only meaningful together with allowed_web = 1; the guest eligibility
-- check requires both, so a row with guest permission but no web permission cannot
-- serve anybody.

ALTER TABLE rights_policies ADD COLUMN allow_guest_download INTEGER NOT NULL DEFAULT 0;

-- The public-access decision and the guest session generation live in the existing
-- `settings(key, value_json, version, updated_by, updated_at)` table. No row is written
-- here: an absent row must read as login_required = true, and migration must not invent
-- a policy the operator never chose.
