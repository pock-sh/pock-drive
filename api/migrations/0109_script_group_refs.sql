SET LOCAL lock_timeout = '5s';

-- The groups a version's who rules name, resolved when it is approved
-- (external review 2026-11, item 5): { "<name as written, lower-case>":
-- "<group id>" | null }. A gate compares a person's group ids with these,
-- so renaming a group, or making a new one with a name a rule uses, after
-- approval changes nobody's access; a name no group had at approval admits
-- nobody. NULL: approved before this (names are resolved at each click, as
-- before).
ALTER TABLE script_versions ADD COLUMN IF NOT EXISTS group_refs jsonb;
