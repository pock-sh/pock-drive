SET LOCAL lock_timeout = '5s';

-- Scripting v2, workstream F1 (docs/scripts-v2-spec.md S-18): what a
-- binding's runs remember between runs (drive.store). Per binding: at most
-- 128 keys and 256 KiB of encoded values (checked under an advisory lock by
-- the drive), 64 KiB per value (checked here too). Admins read and clear it.
CREATE TABLE script_store (
    binding_id     uuid NOT NULL REFERENCES script_bindings(id) ON DELETE CASCADE,
    key            text NOT NULL CHECK (key ~ '^[A-Za-z0-9_.:/-]{1,100}$'),
    value          jsonb NOT NULL,
    size           int NOT NULL CHECK (size BETWEEN 1 AND 65536),
    updated_by_run uuid REFERENCES script_runs(id) ON DELETE SET NULL,
    updated_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (binding_id, key)
);
