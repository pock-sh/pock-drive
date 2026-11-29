-- Saved searches ("smart folders"). A saved search is a definition, run as
-- whoever opens it: sharing one shares the question, never the answers.
-- modified_within_days is relative (last N days) so the search stays live;
-- owner_me means "created by whoever runs it".
CREATE TABLE saved_searches (
    id                    uuid PRIMARY KEY,
    user_id               uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name                  text NOT NULL,
    q                     text NOT NULL DEFAULT '',
    types                 text[] NOT NULL DEFAULT '{}',
    modified_within_days  int CHECK (modified_within_days BETWEEN 1 AND 3660),
    owner_me              boolean NOT NULL DEFAULT false,
    owner_id              uuid REFERENCES users(id) ON DELETE CASCADE,
    folder_id             uuid REFERENCES nodes(id) ON DELETE CASCADE,
    created_at            timestamptz NOT NULL DEFAULT now(),
    updated_at            timestamptz NOT NULL DEFAULT now(),
    CHECK (NOT (owner_me AND owner_id IS NOT NULL))
);
CREATE INDEX saved_searches_user ON saved_searches (user_id);

-- Who else sees a saved search's definition (principal_type as in grants).
CREATE TABLE saved_search_shares (
    search_id       uuid NOT NULL REFERENCES saved_searches(id) ON DELETE CASCADE,
    principal_type  text NOT NULL CHECK (principal_type IN ('user', 'group', 'all_staff')),
    principal_id    uuid,
    created_at      timestamptz NOT NULL DEFAULT now(),
    CHECK ((principal_type = 'all_staff') = (principal_id IS NULL))
);
CREATE UNIQUE INDEX saved_search_shares_unique ON saved_search_shares
    (search_id, principal_type, coalesce(principal_id, '00000000-0000-0000-0000-000000000000'::uuid));
CREATE INDEX saved_search_shares_principal ON saved_search_shares (principal_type, principal_id);

-- Each person's own sidebar pins of saved searches, like pins for folders.
CREATE TABLE saved_search_pins (
    user_id     uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    search_id   uuid NOT NULL REFERENCES saved_searches(id) ON DELETE CASCADE,
    position    int  NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, search_id)
);

-- Exact duplicates group current versions by content hash.
CREATE INDEX versions_sha256 ON versions (sha256) WHERE sha256 IS NOT NULL;

-- One content vector per current file version: the normalised mean of its
-- chunk vectors (filename-only chunks left out: they'd make every
-- IMG_0001.jpg a near copy of IMG_0002.jpg). Built by the API from the
-- worker's file.indexed events; old versions' vectors are dropped as new
-- ones arrive. paired = its nearest neighbours are in near_duplicates.
CREATE TABLE version_vectors (
    version_id  uuid PRIMARY KEY REFERENCES versions(id) ON DELETE CASCADE,
    node_id     uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    embedding   vector(768) NOT NULL,
    paired      boolean NOT NULL DEFAULT false,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX version_vectors_node ON version_vectors (node_id);
CREATE INDEX version_vectors_unpaired ON version_vectors (version_id) WHERE NOT paired;

-- Near-duplicate pairs (a < b), found once per vector with an HNSW lookup,
-- so listing them is a join, never an all-pairs comparison.
CREATE TABLE near_duplicates (
    a           uuid NOT NULL REFERENCES versions(id) ON DELETE CASCADE,
    b           uuid NOT NULL REFERENCES versions(id) ON DELETE CASCADE,
    similarity  real NOT NULL,
    PRIMARY KEY (a, b),
    CHECK (a < b)
);
CREATE INDEX near_duplicates_b ON near_duplicates (b);

-- Vectors for what is already indexed; the API pairs them in the background.
INSERT INTO version_vectors (version_id, node_id, embedding)
SELECT c.version_id, c.node_id, l2_normalize(avg(c.embedding))
FROM chunks c JOIN nodes n ON n.id = c.node_id AND n.current_version_id = c.version_id
WHERE c.embedding IS NOT NULL AND NOT (c.locator ? 'filename') AND n.trashed_at IS NULL
GROUP BY c.version_id, c.node_id;
CREATE INDEX version_vectors_embedding ON version_vectors USING hnsw (embedding vector_cosine_ops);
INSERT INTO outbox_cursors (name, seq) SELECT 'similar', coalesce(max(seq), 0) FROM events
ON CONFLICT (name) DO NOTHING;
