SET LOCAL lock_timeout = '5s';

-- External review 2026-11, finding B: a run with no person runs the
-- operations its approved db.run right names without the operation's own
-- role or principal check; the admin who bound the script stands in for
-- it. confirmed_by is the admin who last bound or resumed the binding
-- (null: created_by): a personless run's operation must be one they may
-- run on that database now, through the admin override only if the
-- binding records they asked for it.
ALTER TABLE script_bindings ADD COLUMN confirmed_by uuid REFERENCES users(id);
