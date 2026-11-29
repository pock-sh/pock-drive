SET LOCAL lock_timeout = '5s';

-- Review 2, High 2 part 1 (a run reaches only through its own binding): the
-- restricted folders below a binding's folder that its runs may cross. A
-- restricted folder stops a grant from above, so the binding's own grant
-- never reaches past one; a crossing is recorded when the binding is made
-- or resumed, for each restricted folder in the approved scope of one of
-- its rights where the binder passed the binder check (with the admin
-- override only if the binding records using it). The script's identity
-- holds a grant there while the binding is on. Restricted folders made,
-- restricted or moved in later are not crossed until the binding is
-- resumed (docs/scripts.md, "A run reads through its own binding").
CREATE TABLE script_binding_reach (
    binding_id uuid NOT NULL REFERENCES script_bindings(id) ON DELETE CASCADE,
    node_id    uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    PRIMARY KEY (binding_id, node_id)
);
CREATE INDEX script_binding_reach_node ON script_binding_reach (node_id);
