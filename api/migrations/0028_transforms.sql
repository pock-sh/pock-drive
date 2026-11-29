-- Transforms: generated folders made on demand from an item's sources by a
-- stored graph of provider operations (docs/superpowers/specs/2026-11-18-
-- transforms-design.md). None of this writes to nodes, versions or events:
-- generated folders and files are computed at listing time and their bytes
-- live in content-addressed transform objects.
--
-- Providers register themselves (the worker upserts its manifests), admins
-- and accounts with the manage_transforms capability save transforms and bind
-- them to folders. Results are keyed by step key (input-addressed: operation,
-- settings, provider digest and input identities), so a result is never
-- served for sources, settings or providers it wasn't made from.
--
-- The runner wraps each file in one transaction, so SET LOCAL holds for all of
-- it. The triggers on nodes and the indexes on jobs below need locks on those
-- busy tables (the index builds block job inserts while they scan jobs); behind
-- a long transaction they would queue and stall every query on them. Give up
-- after 5 s instead: the migration rolls back and db.Migrate retries it.
SET LOCAL lock_timeout = '5s';

-- What each provider can do. manifest is {"operations": [...]} in the shape
-- of transform.Operation; digest changes whenever its output could change.
CREATE TABLE transform_providers (
    id        text PRIMARY KEY,
    digest    text NOT NULL,
    manifest  jsonb NOT NULL,
    seen_at   timestamptz NOT NULL DEFAULT now()
);

-- A provider heartbeat can come from a worker that does not claim this kind.
CREATE TABLE transform_workers (
    id         text PRIMARY KEY,
    kinds      text[] NOT NULL,
    eager_slots jsonb NOT NULL DEFAULT '{}', -- eager-capable slots per served kind
    providers  jsonb NOT NULL,
    started_at timestamptz NOT NULL DEFAULT now(),
    seen_at    timestamptz NOT NULL DEFAULT now()
);

-- A named recipe: a loop-free graph of operations (transform.Graph).
CREATE TABLE transforms (
    id          uuid PRIMARY KEY,
    name        text NOT NULL UNIQUE,
    graph       jsonb NOT NULL,
    input_regexes text[] NOT NULL, -- compiled input globs for the archive chore
    created_by  uuid REFERENCES users(id),
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);

-- "Apply transform T to the folders that pattern matches below the anchor,
-- as folder folder_name." The anchor is held by id, so renames and moves keep
-- it; purging the anchor removes its bindings. settings are per-node
-- overrides ({"node-id": {"setting": value}}). labels mean nothing to the
-- engine. An 'off' binding switches a less specific one off below it.
CREATE TABLE transform_bindings (
    id              uuid PRIMARY KEY,
    anchor_id       uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    pattern         text NOT NULL,
    selector_regex  text NOT NULL, -- compiled from pattern in the same write
    transform_id    uuid NOT NULL REFERENCES transforms(id),
    folder_name     text NOT NULL,
    params          jsonb NOT NULL DEFAULT '{}',
    build           text[] NOT NULL DEFAULT ARRAY['on_read'],
    settings        jsonb NOT NULL DEFAULT '{}'::jsonb,
    on_miss         text NOT NULL DEFAULT 'wait' CHECK (on_miss IN ('wait', 'fail')),
    wait_seconds    int NOT NULL DEFAULT 30 CHECK (wait_seconds >= 0),
    keep_days       int CHECK (keep_days > 0),
    outputs_public  boolean NOT NULL DEFAULT false,
    never_archive   boolean NOT NULL DEFAULT false,
    labels          jsonb NOT NULL DEFAULT '{}'::jsonb,
    state           text NOT NULL DEFAULT 'on' CHECK (state IN ('on', 'off')),
    created_by      uuid REFERENCES users(id),
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (anchor_id, pattern, folder_name)
);
CREATE INDEX transform_bindings_transform ON transform_bindings (transform_id);

-- Output bytes, stored once per content hash.
CREATE TABLE transform_objects (
    sha256      text PRIMARY KEY,
    object_key  text NOT NULL CHECK (object_key LIKE 'transforms/objects/%'),
    unreferenced_since timestamptz,
    thumbnail boolean, -- NULL until a small image header has been inspected
    size        bigint NOT NULL,
    mime        text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now()
);

-- One per step key: what the step produced. outputs is
-- [{name, sha256, size, mime}].
CREATE TABLE transform_results (
    key           text PRIMARY KEY,
    provider_id   text NOT NULL,
    digest        text NOT NULL,
    outputs       jsonb NOT NULL DEFAULT '[]'::jsonb,
    created_at    timestamptz NOT NULL DEFAULT now(),
    probe_names   jsonb NOT NULL DEFAULT '{}', -- port to decoded names (null for malformed lists)
    last_read_at  timestamptz
);

CREATE INDEX transform_results_output_hashes ON transform_results USING gin (outputs jsonb_path_ops);
CREATE INDEX transform_objects_unreferenced ON transform_objects (unreferenced_since, sha256);

-- Dispatch records all planned keys, including steps the worker has yet to
-- publish. Housekeeping removes reservations left behind by unsuccessful runs.
CREATE TABLE transform_result_bindings (
    key text NOT NULL,
    binding_id uuid NOT NULL REFERENCES transform_bindings(id) ON DELETE CASCADE,
    PRIMARY KEY (key, binding_id)
);
CREATE INDEX transform_result_bindings_binding ON transform_result_bindings(binding_id);

-- Durable handoff from committed row deletion to blob deletion. A publisher
-- reclaiming a hash cancels a pending delete, or waits for it to finish before
-- reserving the hash and uploading fresh bytes.
CREATE TABLE transform_object_deletes (
    sha256 text PRIMARY KEY,
    object_key text NOT NULL CHECK (object_key LIKE 'transforms/objects/%'),
    attempts integer NOT NULL DEFAULT 0,
    next_attempt_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX transform_object_deletes_due ON transform_object_deletes(next_attempt_at, sha256);

CREATE FUNCTION transform_cancel_object_delete() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    -- Also reserve an existing hash when the worker uses ON CONFLICT DO NOTHING.
    -- The reaper tries this same per-hash lock before retiring the object.
    PERFORM pg_advisory_xact_lock(hashtextextended(NEW.sha256, 2));
    DELETE FROM transform_object_deletes WHERE sha256=NEW.sha256;
    RETURN NEW;
END $$;
CREATE TRIGGER transform_republish BEFORE INSERT ON transform_objects
    FOR EACH ROW EXECUTE FUNCTION transform_cancel_object_delete();

-- Renew the grace period even if a result is published and evicted between reaps.
CREATE FUNCTION transform_reference_objects() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE transform_objects SET unreferenced_since=NULL
    WHERE unreferenced_since IS NOT NULL
      AND sha256 IN (SELECT o->>'sha256' FROM jsonb_array_elements(NEW.outputs) o);
    RETURN NULL;
END $$;
CREATE TRIGGER transform_referenced AFTER INSERT OR UPDATE OF outputs ON transform_results
    FOR EACH ROW EXECUTE FUNCTION transform_reference_objects();

-- One execution of a transform for one item. At most one live run per result
-- key, so concurrent readers join it instead of starting another.
CREATE TABLE transform_runs (
    id           uuid PRIMARY KEY,
    binding_id   uuid REFERENCES transform_bindings(id) ON DELETE SET NULL,
    item_id      uuid REFERENCES nodes(id) ON DELETE SET NULL,
    key          text NOT NULL,
    class        text NOT NULL CHECK (class IN ('inline', 'job', 'dedicated')),
    state        text NOT NULL DEFAULT 'queued' CHECK (state IN ('queued', 'running', 'done', 'failed', 'cancelled')),
    error        text,
    plan         jsonb NOT NULL,
    worker       text,
    handed_off_at timestamptz,
    promoted_at timestamptz,
    unserved_since timestamptz,
    concrete_folder text,
    eager boolean NOT NULL DEFAULT false,
    queued_at    timestamptz NOT NULL DEFAULT now(),
    started_at   timestamptz,
    finished_at  timestamptz
);
CREATE UNIQUE INDEX transform_runs_live_key ON transform_runs (key) WHERE state IN ('queued', 'running');
CREATE INDEX transform_runs_item ON transform_runs (item_id, queued_at DESC);
CREATE INDEX transform_runs_binding ON transform_runs (binding_id);
CREATE INDEX transform_runs_state ON transform_runs (state, queued_at DESC);
CREATE INDEX transform_runs_queued ON transform_runs (queued_at DESC);

CREATE TABLE transform_step_runs (
    run_id       uuid NOT NULL REFERENCES transform_runs(id) ON DELETE CASCADE,
    step_id      text NOT NULL,
    key          text NOT NULL,
    provider_id  text NOT NULL,
    digest       text NOT NULL,
    state        text NOT NULL CHECK (state IN ('queued', 'running', 'done', 'failed', 'cancelled')),
    started_at   timestamptz,
    finished_at  timestamptz,
    cache_hit    boolean NOT NULL DEFAULT false,
    bytes_in     bigint,
    bytes_out    bigint,
    error        text,
    PRIMARY KEY (run_id, step_id)
);

-- A step key that failed, and when another build may be tried.
CREATE TABLE transform_failures (
    key          text PRIMARY KEY,
    step_id      text NOT NULL,
    error        text NOT NULL,
    failed_at    timestamptz NOT NULL DEFAULT now(),
    retry_after  timestamptz NOT NULL
);

-- Stable ids for generated folders and files, recorded the first time each is
-- handed out (UUIDv5 over item, binding and relative path).
CREATE TABLE generated_refs (
    id          uuid PRIMARY KEY,
    item_id     uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    binding_id  uuid NOT NULL REFERENCES transform_bindings(id) ON DELETE CASCADE,
    rel_path    text NOT NULL,
    -- Last built size at this path, used as an estimate after a key change.
    last_size   bigint,
    UNIQUE (item_id, binding_id, rel_path)
);
CREATE INDEX generated_refs_binding ON generated_refs (binding_id);

-- Charge only the reader who enqueued a build. Joining a live run is free.
ALTER TABLE transform_runs ADD COLUMN started_by uuid REFERENCES users(id) ON DELETE SET NULL;
CREATE INDEX transform_runs_live_actor ON transform_runs(started_by) WHERE state IN ('queued','running');

-- Completion metrics are claimed in batches, independently of lossy SSE updates.
ALTER TABLE transform_runs ADD COLUMN metrics_reported boolean NOT NULL DEFAULT false;
CREATE INDEX transform_runs_unreported ON transform_runs(finished_at)
    WHERE NOT metrics_reported AND finished_at IS NOT NULL AND started_at IS NOT NULL;

-- Results can outlive the run history that explains their build duration.
ALTER TABLE transform_results ADD COLUMN build_ms bigint;
CREATE INDEX transform_step_runs_key_finished ON transform_step_runs(key, finished_at);

-- Only traverse anchors for folder names that have an archive exemption.
-- Include competing bindings in the same precedence order as a listing.
CREATE VIEW transform_archive_inputs AS
WITH RECURSIVE rules AS MATERIALIZED (
    SELECT b.*,
           (SELECT count(*) FROM unnest(string_to_array(b.pattern,'/')) s
            WHERE strpos(s,'*')=0 AND strpos(s,'{')=0) AS literals
    FROM transform_bindings b
    WHERE lower(b.folder_name) IN (SELECT lower(folder_name) FROM transform_bindings WHERE never_archive AND state='on')
), folders(anchor,id,rel,depth) AS (
    SELECT DISTINCT anchor_id,anchor_id,''::text,0 FROM rules
    UNION ALL
    SELECT f.anchor,n.id,f.rel||n.name||'/',f.depth+1
    FROM folders f JOIN nodes n ON n.parent_id=f.id WHERE n.kind='folder' AND n.trashed_at IS NULL
), winners AS (
    SELECT DISTINCT ON (f.id,lower(r.folder_name)) f.id,r.transform_id,r.never_archive,r.state
    FROM folders f JOIN rules r ON r.anchor_id=f.anchor
    WHERE f.depth>0 AND f.rel COLLATE "C" ~ r.selector_regex
    ORDER BY f.id,lower(r.folder_name),f.depth,r.literals DESC,r.id
), inputs AS (
    SELECT w.id,i.pattern
    FROM winners w JOIN transforms t ON t.id=w.transform_id
    CROSS JOIN LATERAL unnest(t.input_regexes) i(pattern)
    WHERE w.never_archive AND w.state='on'
), source_folders(item,id,rel) AS (
    SELECT DISTINCT id,id,''::text FROM inputs
    UNION ALL
    SELECT f.item,n.id,f.rel||n.name||'/' FROM source_folders f JOIN nodes n ON n.parent_id=f.id
    WHERE n.kind='folder' AND n.trashed_at IS NULL
)
SELECT DISTINCT coalesce(n.target_id,n.id) AS node_id
FROM source_folders f JOIN nodes n ON n.parent_id=f.id JOIN inputs i ON i.id=f.item
WHERE n.kind IN ('file','shortcut') AND n.trashed_at IS NULL AND (f.rel||n.name||'/') COLLATE "C" ~ i.pattern;

-- Progress within a running step, when the provider reports one (0-100).
ALTER TABLE transform_step_runs ADD COLUMN percent smallint CHECK (percent BETWEEN 0 AND 100);

-- A new queued wait starts with a clean continuous-unavailability observation.
CREATE FUNCTION transform_reset_unserved() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.unserved_since := NULL;
    RETURN NEW;
END $$;
CREATE TRIGGER transform_claim_reset BEFORE UPDATE OF state ON transform_runs
    FOR EACH ROW WHEN (OLD.state IS DISTINCT FROM NEW.state)
    EXECUTE FUNCTION transform_reset_unserved();

-- Binding edits mark a scan in constant space. A chore expands it outside
-- the save transaction. Source writes coalesce directly on (binding,item).
CREATE TABLE transform_eager_scans (
    binding_id uuid PRIMARY KEY REFERENCES transform_bindings(id) ON DELETE CASCADE
);
CREATE TABLE transform_eager_items (
    binding_id uuid NOT NULL REFERENCES transform_bindings(id) ON DELETE CASCADE,
    item_id uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    due_at timestamptz NOT NULL,
    dispatched_all boolean NOT NULL DEFAULT false,
    after_key text NOT NULL DEFAULT '',
    waiting uuid[] NOT NULL DEFAULT '{}',
    retry_seconds integer NOT NULL DEFAULT 0,
    PRIMARY KEY (binding_id,item_id)
);
CREATE TABLE transform_eager_backoff (
    binding_id uuid PRIMARY KEY REFERENCES transform_bindings ON DELETE CASCADE,
    kinds text[] NOT NULL,
    seconds integer NOT NULL,
    retry_at timestamptz NOT NULL
);
CREATE INDEX transform_eager_due ON transform_eager_items(due_at,binding_id,item_id);
CREATE INDEX transform_eager_dispatched ON transform_eager_items(binding_id,item_id) WHERE dispatched_all;
CREATE INDEX transform_eager_recent ON transform_runs(binding_id,queued_at) WHERE eager;
CREATE INDEX transform_eager_queue ON jobs(kind) WHERE payload->>'priority'='eager' AND status IN ('queued','running');
CREATE INDEX transform_job_run ON jobs ((payload->>'run_id')) WHERE payload->>'run_id' IS NOT NULL;
-- The transform pools' claim (worker queue.py): queued transform jobs only,
-- foreground before eager, oldest first. The ordinary pool never reads it.
CREATE INDEX jobs_transform_ready ON jobs (kind, coalesce(payload->>'priority' = 'eager', false), id)
    WHERE status = 'queued' AND kind LIKE 'transform.%';

CREATE FUNCTION transform_binding_changed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.state='off' OR NOT (NEW.build && ARRAY['on_source_change','on_binding_change']) THEN
        DELETE FROM transform_eager_items WHERE binding_id=NEW.id;
        DELETE FROM transform_eager_scans WHERE binding_id=NEW.id;
        DELETE FROM transform_eager_backoff WHERE binding_id=NEW.id;
        RETURN NULL;
    END IF;
    IF TG_OP='UPDATE' AND
        (NEW.anchor_id,NEW.pattern,NEW.transform_id,NEW.folder_name,NEW.settings,NEW.params,NEW.state,'on_binding_change'=ANY(NEW.build))
        IS NOT DISTINCT FROM
        (OLD.anchor_id,OLD.pattern,OLD.transform_id,OLD.folder_name,OLD.settings,OLD.params,OLD.state,'on_binding_change'=ANY(OLD.build))
    THEN RETURN NULL; END IF;
    DELETE FROM transform_eager_backoff WHERE binding_id=NEW.id;
    IF 'on_binding_change'=ANY(NEW.build) THEN
        INSERT INTO transform_eager_scans VALUES(NEW.id) ON CONFLICT DO NOTHING;
        PERFORM pg_notify('drive_transform_eager','');
    ELSE
        DELETE FROM transform_eager_scans WHERE binding_id=NEW.id;
    END IF;
    RETURN NULL;
END $$;
CREATE TRIGGER transform_binding_eager AFTER INSERT OR UPDATE ON transform_bindings
    FOR EACH ROW EXECUTE FUNCTION transform_binding_changed();

-- Removing the job fences a worker already staging a step. A promoted job
-- belongs to its reader and is identified by its foreground priority.
CREATE FUNCTION transform_cancel_binding_runs(binding uuid) RETURNS void LANGUAGE plpgsql AS $$
DECLARE job record;
BEGIN
    FOR job IN SELECT j.id,r.id AS run FROM jobs j JOIN transform_runs r ON r.id::text=j.payload->>'run_id'
        WHERE r.binding_id=binding AND j.status IN ('queued','running') AND r.state IN ('queued','running') AND j.payload->>'priority'='eager'
        ORDER BY j.id FOR UPDATE OF j
    LOOP
        PERFORM id FROM transform_runs WHERE id=job.run AND state IN ('queued','running') FOR UPDATE;
        IF NOT FOUND THEN CONTINUE; END IF;
        DELETE FROM jobs WHERE id=job.id;
        UPDATE transform_runs SET state='cancelled',finished_at=now() WHERE id=job.run;
        UPDATE transform_step_runs SET state='cancelled',finished_at=now() WHERE run_id=job.run AND state IN ('queued','running');
        PERFORM pg_notify('drive_transform_done',job.run::text);
    END LOOP;
END $$;
CREATE FUNCTION transform_cancel_binding_eager() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM transform_cancel_binding_runs(OLD.id);
    RETURN OLD;
END $$;
CREATE TRIGGER transform_eager_delete BEFORE DELETE ON transform_bindings
    FOR EACH ROW EXECUTE FUNCTION transform_cancel_binding_eager();
CREATE TRIGGER transform_eager_off AFTER UPDATE OF state ON transform_bindings
    FOR EACH ROW WHEN (NEW.state='off' AND OLD.state<>'off') EXECUTE FUNCTION transform_cancel_binding_eager();

CREATE FUNCTION transform_graph_changed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM transform_eager_backoff WHERE binding_id IN (SELECT id FROM transform_bindings WHERE transform_id=NEW.id);
    INSERT INTO transform_eager_scans SELECT id FROM transform_bindings
        WHERE transform_id=NEW.id AND state='on' AND 'on_binding_change'=ANY(build)
        ON CONFLICT DO NOTHING;
    IF FOUND THEN PERFORM pg_notify('drive_transform_eager',''); END IF;
    RETURN NULL;
END $$;
CREATE TRIGGER transform_graph_eager AFTER UPDATE ON transforms
    FOR EACH ROW WHEN (NEW.graph IS DISTINCT FROM OLD.graph) EXECUTE FUNCTION transform_graph_changed();

-- Source writes only note what changed; the eager chore (RunEagerTransforms,
-- transform_eager_resolve below) works out which (binding, item) pairs that
-- touches after the commit, set-based. A write to nodes pays one EXISTS per
-- statement when no binding builds on source change, and one bulk INSERT per
-- statement when one does, wherever it is: never a walk per row inside the
-- writer's transaction (a trash of 100,000 nodes holds its folder's row lock
-- until it commits). Each row is an entry that appeared, went or changed: its
-- folder and name on the old side and on the new side (a move or rename counts
-- at both ends), directory (no input pattern test then), its id (shortcuts to
-- it count where they are) and subtree (a folder that moved or came back: its
-- folders come into scope). An item is due 30 s after the last change of its
-- inputs, as before.
CREATE TABLE transform_eager_changes (
    parent_id  uuid,
    name       text NOT NULL,
    directory  boolean NOT NULL,
    node_id    uuid NOT NULL,
    subtree    boolean NOT NULL DEFAULT false,
    changed_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

CREATE FUNCTION transform_nodes_changed() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE n bigint := 0;
BEGIN
    IF NOT EXISTS(SELECT FROM transform_bindings WHERE state='on' AND 'on_source_change'=ANY(build)) THEN RETURN NULL; END IF;
    IF TG_OP='INSERT' THEN
        -- A new folder is empty: nothing below it is an input yet.
        INSERT INTO transform_eager_changes(parent_id,name,directory,node_id)
        SELECT parent_id,name,false,id FROM changed_new WHERE trashed_at IS NULL AND kind<>'folder';
        GET DIAGNOSTICS n = ROW_COUNT;
    ELSIF TG_OP='DELETE' THEN
        INSERT INTO transform_eager_changes(parent_id,name,directory,node_id)
        SELECT parent_id,name,kind='folder',id FROM changed_old WHERE trashed_at IS NULL;
        GET DIAGNOSTICS n = ROW_COUNT;
    ELSE
        INSERT INTO transform_eager_changes(parent_id,name,directory,node_id,subtree)
        SELECT side.* FROM changed_old o JOIN changed_new w USING (id)
        CROSS JOIN LATERAL (
            SELECT o.parent_id,o.name,o.kind='folder',o.id,false WHERE o.trashed_at IS NULL
            UNION ALL
            SELECT w.parent_id,w.name,w.kind='folder',w.id,w.kind='folder' WHERE w.trashed_at IS NULL
        ) side
        WHERE (o.current_version_id,o.parent_id,o.name,o.trashed_at,o.target_id)
              IS DISTINCT FROM (w.current_version_id,w.parent_id,w.name,w.trashed_at,w.target_id);
        GET DIAGNOSTICS n = ROW_COUNT;
    END IF;
    IF n > 0 THEN PERFORM pg_notify('drive_transform_eager',''); END IF;
    RETURN NULL;
END $$;
CREATE TRIGGER transform_input_inserted AFTER INSERT ON nodes REFERENCING NEW TABLE AS changed_new
    FOR EACH STATEMENT EXECUTE FUNCTION transform_nodes_changed();
CREATE TRIGGER transform_input_updated AFTER UPDATE ON nodes REFERENCING OLD TABLE AS changed_old NEW TABLE AS changed_new
    FOR EACH STATEMENT EXECUTE FUNCTION transform_nodes_changed();
CREATE TRIGGER transform_input_deleted AFTER DELETE ON nodes REFERENCING OLD TABLE AS changed_old
    FOR EACH STATEMENT EXECUTE FUNCTION transform_nodes_changed();

-- Resolve up to max_rows noted changes into (binding, item) queue entries.
-- Items are the changed entry's ancestor folders strictly below an anchor
-- whose path from the anchor matches the binding's selector; a file counts
-- when its path from the item matches one of the transform's input patterns
-- (a folder always counts). Changed folders are grouped first, so a change
-- outside every eager anchor costs one ancestor lookup per folder. Both
-- regexes expect a final /. Returns how many changes it consumed.
CREATE FUNCTION transform_eager_resolve(max_rows int) RETURNS bigint LANGUAGE plpgsql AS $$
DECLARE consumed bigint;
BEGIN
    WITH picked AS (
        DELETE FROM transform_eager_changes
        WHERE ctid = ANY(ARRAY(SELECT ctid FROM transform_eager_changes LIMIT max_rows FOR UPDATE SKIP LOCKED))
        RETURNING parent_id,name,directory,node_id,subtree,changed_at
    ), eager AS MATERIALIZED (
        SELECT b.id,b.anchor_id,b.selector_regex,t.input_regexes FROM transform_bindings b JOIN transforms t ON t.id=b.transform_id
        WHERE b.state='on' AND 'on_source_change'=ANY(b.build)
    ), entries AS MATERIALIZED (
        SELECT parent_id,name,directory,changed_at FROM picked WHERE parent_id IS NOT NULL
        UNION ALL -- a live shortcut to a changed entry is a changed entry where it is
        SELECT s.parent_id,s.name,false,p.changed_at
        FROM (SELECT node_id,max(changed_at) AS changed_at FROM picked GROUP BY node_id) p
        JOIN nodes s ON s.target_id=p.node_id AND s.trashed_at IS NULL
    ), scoped AS MATERIALIZED ( -- (binding, item, changed folder); item.depth = levels from item down to the folder
        SELECT e.id AS binding,e.selector_regex,e.input_regexes,item.ancestor_id AS item,item.depth,a.depth-item.depth AS below,f.parent_id
        FROM (SELECT DISTINCT parent_id FROM entries) f
        JOIN node_paths a ON a.descendant_id=f.parent_id
        JOIN eager e ON e.anchor_id=a.ancestor_id
        JOIN node_paths item ON item.descendant_id=f.parent_id AND item.depth<a.depth
    ), selected AS MATERIALIZED ( -- items whose path from the anchor matches the selector
        SELECT s.binding,s.item FROM (SELECT DISTINCT binding,selector_regex,item,below FROM scoped) s
        JOIN nodes i ON i.id=s.item AND i.trashed_at IS NULL
        WHERE (SELECT string_agg(n.name||'/','' ORDER BY p.depth DESC) FROM node_paths p JOIN nodes n ON n.id=p.ancestor_id
               WHERE p.descendant_id=s.item AND p.depth<s.below) COLLATE "C" ~ s.selector_regex
    ), prefixed AS ( -- each (item, folder) path once
        SELECT s.binding,s.input_regexes,s.item,s.parent_id,
               coalesce((SELECT string_agg(n.name||'/','' ORDER BY p.depth DESC) FROM node_paths p JOIN nodes n ON n.id=p.ancestor_id
                         WHERE p.descendant_id=s.parent_id AND p.depth<s.depth),'') AS prefix
        FROM scoped s JOIN selected USING (binding,item)
    ), touched AS (
        SELECT p.binding,p.item,max(c.changed_at) AS changed_at FROM prefixed p JOIN entries c ON c.parent_id=p.parent_id
        WHERE c.directory OR (p.prefix||c.name||'/') COLLATE "C" ~ ANY(p.input_regexes)
        GROUP BY p.binding,p.item
        UNION ALL -- a folder that moved or came back brings its folders into scope
        SELECT e.id,n.id,max(m.changed_at) FROM picked m
        JOIN node_paths sub ON sub.ancestor_id=m.node_id
        JOIN nodes n ON n.id=sub.descendant_id AND n.kind='folder' AND n.trashed_at IS NULL
        JOIN node_paths c ON c.descendant_id=n.id AND c.depth>0
        JOIN eager e ON e.anchor_id=c.ancestor_id
        WHERE m.subtree
          AND (SELECT string_agg(a.name||'/','' ORDER BY p.depth DESC) FROM node_paths p JOIN nodes a ON a.id=p.ancestor_id
               WHERE p.descendant_id=n.id AND p.depth<c.depth) COLLATE "C" ~ e.selector_regex
        GROUP BY e.id,n.id
    ), queued AS (
        INSERT INTO transform_eager_items
        SELECT binding,item,max(changed_at)+interval '30 seconds' FROM touched GROUP BY binding,item ORDER BY binding,item
        ON CONFLICT(binding_id,item_id) DO UPDATE SET dispatched_all=false,after_key='',waiting='{}',retry_seconds=0,due_at=greatest(CASE WHEN transform_eager_items.retry_seconds=0 THEN transform_eager_items.due_at END,excluded.due_at)
    )
    SELECT count(*) INTO consumed FROM picked;
    RETURN consumed;
END $$;

-- A heartbeat between two housekeeping passes breaks the unserved interval.
CREATE INDEX transform_runs_unserved ON transform_runs(id) WHERE unserved_since IS NOT NULL;
CREATE FUNCTION transform_service_returned() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.seen_at >= now()-interval '2 minutes' THEN
        UPDATE transform_runs r SET unserved_since=NULL
        WHERE unserved_since IS NOT NULL AND state='queued' AND EXISTS (
            SELECT FROM jobs j WHERE j.payload->>'run_id'=r.id::text AND j.status='queued' AND j.kind=ANY(NEW.kinds));
    END IF;
    RETURN NULL;
END $$;
CREATE TRIGGER transform_worker_served AFTER INSERT OR UPDATE ON transform_workers
    FOR EACH ROW EXECUTE FUNCTION transform_service_returned();

-- Publication snapshots own their plans and output references. Deleting a
-- live binding cannot cascade into an earlier publication.
-- Creating a freeze only records it. Background work captures it in
-- bounded batches (phase reach, then items after items_after) and then
-- advances it at most every 10 s (next_at). progress_at is the last time
-- anything moved; a freeze without progress for 24 h fails. Only a ready
-- freeze is shown: until then, and after a failure, its folder shows live
-- results. A failed freeze releases everything it held and stays as a
-- record (error, failures, final_built, final_total); it doesn't block a
-- new freeze of the same folder. files counts the frozen files recorded so
-- far, so the output ceiling holds as capture expands them. problem is
-- something wrong with a ready freeze (the mount's path cap).
CREATE TABLE transform_freezes (
    id uuid PRIMARY KEY,
    folder_id uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    state text NOT NULL CHECK (state IN ('building','ready','failed')),
    created_by uuid REFERENCES users(id),
    created_at timestamptz NOT NULL DEFAULT now(),
    require_sealed boolean NOT NULL DEFAULT true,
    phase text NOT NULL DEFAULT 'reach' CHECK (phase IN ('reach','items','advance')),
    items_after uuid,
    outputs int NOT NULL DEFAULT 0,
    files int NOT NULL DEFAULT 0,
    captured_at timestamptz,
    next_at timestamptz NOT NULL DEFAULT now(),
    progress int NOT NULL DEFAULT 0,
    progress_at timestamptz NOT NULL DEFAULT now(),
    error text,
    failures jsonb,
    final_built int,
    final_total int,
    problem text
);
CREATE INDEX transform_freezes_due ON transform_freezes(next_at) WHERE state='building';
CREATE UNIQUE INDEX transform_freezes_live ON transform_freezes(folder_id) WHERE state<>'failed';
CREATE INDEX transform_freezes_folder ON transform_freezes(folder_id);
-- Wakes the API's freeze chore, which otherwise sleeps while none builds.
CREATE FUNCTION transform_freeze_wake() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_notify('drive_transform_freeze','');
    RETURN NULL;
END $$;
CREATE TRIGGER transform_freeze_building AFTER INSERT OR UPDATE OF state ON transform_freezes
    FOR EACH ROW WHEN (NEW.state='building') EXECUTE FUNCTION transform_freeze_wake();

-- Every path by which the frozen folder reaches a folder at capture,
-- through real folders and folder shortcuts: via holds the (shortcut,
-- target) pairs crossed, so a lookup by id checks the reader's access on a
-- path alone. A path never visits a folder twice; a freeze records at most
-- 100,000 of them.
CREATE TABLE transform_freeze_reach (
    freeze_id uuid NOT NULL REFERENCES transform_freezes ON DELETE CASCADE,
    node_id uuid NOT NULL,
    via uuid[] NOT NULL,
    PRIMARY KEY (freeze_id,node_id,via)
);

-- The recorded sources. A source that exists (trashed or not) is judged
-- where it is now. Purging a source, or a folder above it, moves parent_id
-- to the nearest surviving ancestor and locks the source when anything
-- purged on the way was restricted: a locked source's outputs are for the
-- frozen folder's managers alone.
CREATE TABLE transform_freeze_sources (
    freeze_id uuid NOT NULL REFERENCES transform_freezes ON DELETE CASCADE,
    node_id uuid NOT NULL,
    parent_id uuid,
    locked boolean NOT NULL DEFAULT false,
    PRIMARY KEY (freeze_id,node_id)
);
CREATE INDEX transform_freeze_sources_node ON transform_freeze_sources(node_id);
CREATE INDEX transform_freeze_sources_parent ON transform_freeze_sources(parent_id);

-- Mount directories inside a frozen folder reached through a folder
-- shortcut below the first: path is the nodes named from the shortcut
-- down. Recorded by the listings that return them, at most 100,000 per
-- freeze.
CREATE TABLE transform_publication_entries (
    id uuid PRIMARY KEY,
    freeze_id uuid NOT NULL REFERENCES transform_freezes ON DELETE CASCADE,
    path uuid[] NOT NULL
);
CREATE INDEX transform_publication_entries_freeze ON transform_publication_entries(freeze_id);

-- Whether p_node is still reachable from p_root through the recorded
-- (shortcut, target) pairs, each live, unchanged and readable.
CREATE FUNCTION transform_reach_ok(p_via uuid[], p_root uuid, p_node uuid, p_user uuid, p_staff boolean, p_admin boolean, p_scope uuid)
RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT NOT EXISTS (
        SELECT FROM generate_series(1, coalesce(array_length(p_via,1),0), 2) i
        WHERE NOT EXISTS (
            SELECT FROM nodes s JOIN nodes t ON t.id=s.target_id
            WHERE s.id=p_via[i] AND t.id=p_via[i+1] AND s.trashed_at IS NULL AND t.trashed_at IS NULL AND t.kind='folder'
              AND EXISTS(SELECT FROM node_paths WHERE ancestor_id=coalesce(p_via[i-1],p_root) AND descendant_id=s.id)
              AND drive_access_rank(p_user,p_staff,p_admin,s.id)>0 AND drive_access_rank(p_user,p_staff,p_admin,t.id)>0
              AND (p_scope IS NULL OR EXISTS(SELECT FROM node_paths WHERE ancestor_id=p_scope AND descendant_id=t.id))))
    AND EXISTS(SELECT FROM node_paths WHERE ancestor_id=coalesce(p_via[array_length(p_via,1)],p_root) AND descendant_id=p_node)
$$;

-- Whether the path from p_root through p_via, now at p_at, already visits
-- p_node: each stretch of real folders runs from the root or a shortcut's
-- target down to the folder holding the next shortcut (or p_at).
CREATE FUNCTION transform_path_visits(p_via uuid[], p_root uuid, p_at uuid, p_node uuid)
RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT EXISTS (
        SELECT FROM generate_series(1, coalesce(array_length(p_via,1),0)+1, 2) i
        WHERE EXISTS(SELECT FROM node_paths WHERE ancestor_id=CASE WHEN i=1 THEN p_root ELSE p_via[i-1] END AND descendant_id=p_node)
          AND EXISTS(SELECT FROM node_paths WHERE ancestor_id=p_node AND descendant_id=CASE
                WHEN i>coalesce(array_length(p_via,1),0) THEN p_at ELSE (SELECT parent_id FROM nodes WHERE id=p_via[i]) END))
$$;

-- Whether a reader may use outputs made from p_sources: each source that
-- exists, trashed or not, is judged where it is now; a purged one by the
-- surviving folder recorded at purge, unless it is locked (or unknown),
-- when only the frozen folder's managers (and admins) may.
CREATE FUNCTION transform_frozen_sources_ok(p_freeze uuid, p_sources uuid[], p_folder uuid, p_user uuid, p_staff boolean, p_admin boolean, p_scope uuid)
RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT NOT EXISTS (
        SELECT FROM unnest(p_sources) v
        LEFT JOIN nodes src ON src.id=v
        LEFT JOIN transform_freeze_sources fs ON fs.freeze_id=p_freeze AND fs.node_id=v
        WHERE CASE
            WHEN src.id IS NOT NULL THEN drive_access_rank(p_user,p_staff,p_admin,src.id)<1
                OR (p_scope IS NOT NULL AND NOT EXISTS(SELECT FROM node_paths WHERE ancestor_id=p_scope AND descendant_id=src.id))
            WHEN fs.locked IS NOT FALSE OR fs.parent_id IS NULL THEN drive_access_rank(p_user,p_staff,p_admin,p_folder)<4
            ELSE drive_access_rank(p_user,p_staff,p_admin,fs.parent_id)<1
                OR (p_scope IS NOT NULL AND NOT EXISTS(SELECT FROM node_paths WHERE ancestor_id=p_scope AND descendant_id=fs.parent_id))
        END)
$$;

CREATE TABLE transform_freeze_rules (
    freeze_id uuid NOT NULL REFERENCES transform_freezes ON DELETE CASCADE,
    item_id uuid NOT NULL,
    binding_id uuid NOT NULL,
    concrete_name text NOT NULL,
    listed boolean NOT NULL,
    sources uuid[] NOT NULL,
    snapshot jsonb NOT NULL,
    complete boolean NOT NULL DEFAULT false,
    failure text,
    -- Why the rule is still incomplete, and when background work last
    -- looked at it (advancing visits the least recently checked first).
    pending text,
    checked_at timestamptz,
    -- An error advancing this rule: it is retried after retry_at, backing
    -- off with attempts, while the freeze's other rules go on.
    last_error text,
    attempts int NOT NULL DEFAULT 0,
    retry_at timestamptz,
    PRIMARY KEY (freeze_id,item_id,binding_id,concrete_name)
);
CREATE INDEX transform_freeze_rules_open ON transform_freeze_rules(freeze_id,checked_at NULLS FIRST) WHERE NOT complete;

CREATE TABLE transform_frozen (
    freeze_id uuid NOT NULL,
    item_id uuid NOT NULL,
    binding_id uuid NOT NULL,
    concrete_name text NOT NULL,
    rel_path text NOT NULL,
    id uuid NOT NULL UNIQUE,
    parent_id uuid NOT NULL,
    kind text NOT NULL CHECK (kind IN ('file','folder')),
    result_key text NOT NULL,
    sha256 text REFERENCES transform_objects(sha256),
    run_id uuid,
    failure text,
    PRIMARY KEY (freeze_id,item_id,binding_id,concrete_name,rel_path),
    FOREIGN KEY (freeze_id,item_id,binding_id,concrete_name)
        REFERENCES transform_freeze_rules ON DELETE CASCADE
);
CREATE INDEX transform_frozen_sha ON transform_frozen(sha256) WHERE sha256 IS NOT NULL;
CREATE INDEX transform_frozen_children ON transform_frozen(freeze_id,parent_id);
CREATE TABLE transform_freeze_keys (
    freeze_id uuid NOT NULL REFERENCES transform_freezes ON DELETE CASCADE,
    key text NOT NULL,
    PRIMARY KEY(key,freeze_id)
);

-- Run history expires. Keep the concrete names that actually produced an
-- output so a later publication can also capture a build-now-only folder.
CREATE TABLE transform_built_folders (
    item_id uuid NOT NULL REFERENCES nodes ON DELETE CASCADE,
    binding_id uuid NOT NULL REFERENCES transform_bindings ON DELETE CASCADE,
    concrete_name text NOT NULL,
    PRIMARY KEY(item_id,binding_id,concrete_name)
);
CREATE FUNCTION transform_remember_folder() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO transform_built_folders
    SELECT NEW.item_id, b.id, NEW.concrete_folder
    FROM transform_bindings b JOIN transforms t ON t.id=b.transform_id
    WHERE b.id=NEW.binding_id AND b.params<>'{}' AND EXISTS (
        SELECT FROM jsonb_array_elements(NEW.plan->'outputs') o
        JOIN jsonb_array_elements(NEW.plan->'steps') s ON s->>'key'=o->>'step_key'
        JOIN jsonb_array_elements(t.graph->'outputs') g ON g->'from'->>'node'=s->>'node_id'
        WHERE g->'from'->>'port'=split_part(o->>'output','/',1)
    )
    ON CONFLICT DO NOTHING;
    RETURN NULL;
END $$;
CREATE TRIGGER transform_concrete_built AFTER UPDATE OF state ON transform_runs
    FOR EACH ROW WHEN (NEW.state='done' AND OLD.state<>'done' AND NEW.concrete_folder IS NOT NULL
        AND NEW.item_id IS NOT NULL AND NEW.binding_id IS NOT NULL)
    EXECUTE FUNCTION transform_remember_folder();
