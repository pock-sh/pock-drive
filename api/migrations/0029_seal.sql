-- Sealed folders. ALTER TABLE takes ACCESS EXCLUSIVE on nodes and versions
-- until this file commits: give up after 5 s rather than queue behind a long
-- transaction (and stall every query behind the ALTER); db.Migrate retries.
-- The check is added NOT VALID: every existing row has no seal, so there is
-- nothing to check, and skipping the scan keeps the exclusive lock short. It
-- is enforced for every row written from now on.
SET LOCAL lock_timeout = '5s';

ALTER TABLE nodes
    ADD COLUMN sealed_at timestamptz,
    ADD COLUMN sealed_by uuid REFERENCES users(id),
    ADD CONSTRAINT folder_seal CHECK ((sealed_at IS NULL) = (sealed_by IS NULL)
                                      AND (sealed_at IS NULL OR (kind = 'folder' AND parent_id IS NOT NULL))) NOT VALID;

CREATE INDEX nodes_sealed ON nodes (id) WHERE sealed_at IS NOT NULL;

-- Older single PUT tickets could replace their object for up to one hour.
-- Each new writer explicitly marks versions whose tickets cannot do that.
ALTER TABLE versions ADD COLUMN immutable_object boolean NOT NULL DEFAULT false;

-- The empty partial index makes the ordinary no-seals check independent
-- of tree depth. Read-only callers need no locks.
CREATE FUNCTION drive_sealed(item uuid, subtree boolean DEFAULT false) RETURNS boolean LANGUAGE plpgsql STABLE AS $$
BEGIN
    IF NOT EXISTS (SELECT FROM nodes WHERE sealed_at IS NOT NULL) THEN RETURN false; END IF;
    RETURN EXISTS (SELECT FROM node_paths p JOIN nodes s ON s.id=p.ancestor_id
                   WHERE p.descendant_id=item AND s.sealed_at IS NOT NULL)
        OR (subtree AND EXISTS (SELECT FROM nodes s JOIN node_paths p ON p.descendant_id=s.id
                                WHERE p.ancestor_id=item AND s.sealed_at IS NOT NULL));
END $$;

-- A seal fences existing items with FOR UPDATE. Do the check AFTER taking
-- the point lock: a volatile function gets a fresh READ COMMITTED snapshot
-- for its next statement if it had to wait for the sealer.
CREATE FUNCTION drive_write_sealed(item uuid, subtree boolean) RETURNS boolean LANGUAGE plpgsql VOLATILE AS $$
BEGIN
    IF subtree THEN
        -- A seal below this root must first take KEY SHARE on the root.
        PERFORM FROM nodes WHERE id=item FOR UPDATE;
    ELSE
        PERFORM FROM nodes WHERE id=item FOR KEY SHARE;
    END IF;
    IF NOT FOUND THEN RETURN NULL; END IF;
    RETURN drive_sealed(item,subtree);
END $$;

-- A new node's closure FKs already need KEY SHARE on each ancestor.
-- Take those locks root-first to avoid waiting for a move while holding
-- its child. Recheck the path in a fresh snapshot after any wait.
CREATE FUNCTION drive_child_gate(parent uuid) RETURNS text LANGUAGE plpgsql VOLATILE AS $$
DECLARE
    locked uuid[];
BEGIN
    SELECT array_agg(id) INTO locked FROM (
        SELECT n.id FROM node_paths p JOIN nodes n ON n.id=p.ancestor_id
        WHERE p.descendant_id=parent ORDER BY p.depth DESC FOR KEY SHARE OF n
    ) path;
    RETURN (SELECT CASE WHEN n.trashed_at IS NOT NULL THEN 'trash'
        WHEN drive_sealed(parent) THEN 'sealed'
        WHEN EXISTS (SELECT FROM node_paths WHERE descendant_id=parent
                     AND NOT (ancestor_id=ANY(coalesce(locked,'{}')))) THEN 'moved'
        ELSE 'open' END FROM nodes n WHERE n.id=parent);
END $$;

CREATE INDEX versions_legacy_ticket ON versions (ready_at) INCLUDE (size,node_id)
    WHERE NOT immutable_object AND status='ready' AND part_size IS NULL;

-- Lock paths from root to leaf, breaking ties by UUID. Validate against a
-- fresh READ COMMITTED snapshot after any lock wait. A common
-- ancestor is always shared unless the operation changes that very branch.
-- These locks also interlock with the existing foreign keys on node_paths:
-- inserting a child already holds KEY SHARE on its real ancestors.
CREATE FUNCTION drive_lock_branches(roots uuid[], parents uuid[]) RETURNS boolean
LANGUAGE plpgsql VOLATILE AS $$
DECLARE
    targets uuid[] := coalesce(roots,'{}') || coalesce(parents,'{}');
    before_ids uuid[];
    current_ids uuid[];
    branch uuid;
BEGIN
    SELECT array_agg(id ORDER BY level,id) INTO before_ids FROM (
        SELECT ancestor_id AS id,min(level) AS level FROM (
            SELECT ancestor_id,max(depth) OVER (PARTITION BY descendant_id)-depth AS level
            FROM node_paths WHERE descendant_id=ANY(targets)
        ) paths WHERE level>0 GROUP BY ancestor_id
    ) branches;
    FOREACH branch IN ARRAY coalesce(before_ids,'{}') LOOP
        IF branch=ANY(roots) THEN
            PERFORM id FROM nodes WHERE id=branch FOR UPDATE;
        ELSE
            PERFORM id FROM nodes WHERE id=branch FOR KEY SHARE;
        END IF;
    END LOOP;
    SELECT array_agg(DISTINCT p.ancestor_id) INTO current_ids
        FROM node_paths p JOIN nodes n ON n.id=p.ancestor_id
        WHERE p.descendant_id=ANY(targets) AND n.parent_id IS NOT NULL;
    RETURN coalesce(before_ids,'{}') @> coalesce(current_ids,'{}');
END $$;
