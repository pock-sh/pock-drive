-- Service accounts: principals that aren't people (the render farm, an
-- encoder, a Slack bot). They are users rows so grants, access checks, the
-- audit log and webhooks work unchanged, but they never sign in, are never
-- staff (no "All staff" access: only folders shared with them), and Pock
-- access control (app.pock.example) doesn't decide about them; drive admins do.
-- Their subject is service:<id> and their email a reserved .invalid address,
-- so no real sign-in can ever take one over.
ALTER TABLE users ADD COLUMN kind text NOT NULL DEFAULT 'person' CHECK (kind IN ('person', 'service'));
ALTER TABLE users ADD COLUMN description text NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN created_by uuid REFERENCES users(id);
-- A service an admin trusts to change many files at once (re-rendering a
-- sequence overwrites every frame) is left alone by the mass-change guard.
ALTER TABLE users ADD COLUMN guard_exempt boolean NOT NULL DEFAULT false;
ALTER TABLE users ADD CONSTRAINT users_service_shape CHECK (
    kind = 'person' AND NOT guard_exempt
    OR kind = 'service' AND NOT is_staff AND base_role = 'member' AND subject LIKE 'service:%');
CREATE INDEX users_services ON users (name) WHERE kind = 'service';

-- A folder with a thumbnail.png (or .jpg/.jpeg/.webp) uses it as its cover
-- when none is set, and files in it without a preview of their own show it.
-- Folders can turn that off.
ALTER TABLE nodes ADD COLUMN auto_thumbnail boolean NOT NULL DEFAULT true;
