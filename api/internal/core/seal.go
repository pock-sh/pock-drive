package core

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// sealedAt is the refusal for a write on (or into) id, which is in or holds
// a sealed folder; SealedFolder finds which one.
func sealedAt(id uuid.UUID) error {
	return &Error{Code: ErrSealed, Msg: "this folder is sealed", node: id}
}

// SealedFolder names the sealed folder behind a seal refusal: the nearest
// sealed folder at or above the item, else the first one below it. Only for
// a signed-in caller who can read that folder (as a listing would show it);
// nil otherwise, so a refusal never reveals a folder the caller can't see.
func (s *Service) SealedFolder(ctx context.Context, a Actor, err error) map[string]any {
	var e *Error
	if a.User == nil || a.LinkID != nil || !errors.As(err, &e) || e.Code != ErrSealed || e.node == uuid.Nil {
		return nil
	}
	var id uuid.UUID
	var name string
	q := `SELECT s.id, s.name FROM node_paths p JOIN nodes s ON s.id = p.ancestor_id
		WHERE p.descendant_id = $1 AND s.sealed_at IS NOT NULL ORDER BY p.depth LIMIT 1`
	qerr := s.DB.QueryRow(ctx, q, e.node).Scan(&id, &name)
	if errors.Is(qerr, pgx.ErrNoRows) {
		qerr = s.DB.QueryRow(ctx, `SELECT s.id, s.name FROM node_paths p JOIN nodes s ON s.id = p.descendant_id
			WHERE p.ancestor_id = $1 AND s.sealed_at IS NOT NULL ORDER BY p.depth, s.id LIMIT 1`, e.node).Scan(&id, &name)
	}
	if qerr != nil {
		return nil
	}
	readable, rerr := s.readableIDs(ctx, s.DB, a, []uuid.UUID{id})
	if rerr != nil || !readable[id] {
		return nil
	}
	return map[string]any{"id": id, "name": name}
}

// Close the affected branches to changes in ancestry. A move takes the
// exclusive side on its source (and any DAV overwrite), shared on the
// destination path. Inserts take the same shared row locks their closure
// foreign keys need. A shared ancestor never serializes sibling writes.
func lockBranches(ctx context.Context, tx pgx.Tx, exclusive, shared []uuid.UUID) error {
	var stable bool
	if err := tx.QueryRow(ctx, "SELECT drive_lock_branches($1,$2)", exclusive, shared).Scan(&stable); err != nil {
		return err
	}
	if !stable {
		return errf(ErrConflict, "a folder moved during this operation; retry")
	}
	return nil
}

// Ordinary writers hold only the target row through commit. A preflight
// reads the same seal state without admitting a write.
func checkUnsealed(ctx context.Context, q querier, id uuid.UUID, subtree bool) error {
	query := "SELECT drive_sealed($1,$2)"
	if _, ok := q.(pgx.Tx); ok {
		query = "SELECT drive_write_sealed($1,$2)"
	}
	var sealed *bool
	if err := q.QueryRow(ctx, query, id, subtree).Scan(&sealed); err != nil {
		return err
	}
	if sealed == nil {
		return ErrNotFound
	}
	if *sealed {
		return sealedAt(id)
	}
	return nil
}

func checkUnsealedTree(ctx context.Context, q querier, a Actor, id uuid.UUID) error {
	if err := checkUnsealed(ctx, q, id, true); !errors.Is(err, ErrSealed) {
		return err
	}
	// Look down only for recursive operations. Do not disclose the name
	// of a restricted folder to someone whose grant stops at its parent.
	uid, staff := userArgs(a)
	var name *string
	err := q.QueryRow(ctx, `SELECT CASE WHEN drive_access_rank($2,$3,$4,s.id)>=1 THEN s.name END
		FROM nodes s JOIN node_paths p ON p.descendant_id=s.id
		WHERE s.sealed_at IS NOT NULL AND p.ancestor_id=$1 ORDER BY p.depth,s.id LIMIT 1`,
		id, uid, staff, a.User.IsAdmin()).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return sealedAt(id) // the seal is on an ancestor
	}
	if err != nil {
		return err
	}
	if name == nil {
		return &Error{Code: ErrSealed, Msg: "this folder contains a sealed folder", node: id}
	}
	return &Error{Code: ErrSealed, Msg: fmt.Sprintf("the folder %q is sealed", *name), node: id}
}

// CheckUnsealed is a read-only preflight for protocol operations such as DAV PROPPATCH.
func (s *Service) CheckUnsealed(ctx context.Context, id uuid.UUID) error {
	return checkUnsealed(ctx, s.DB, id, false)
}

func checkSealTickets(ctx context.Context, q querier, id uuid.UUID) error {
	var outstanding bool
	// Start with the partial index of recent legacy tickets, even for a
	// subtree with millions of immutable versions.
	err := q.QueryRow(ctx, `WITH recent AS MATERIALIZED (
		SELECT node_id FROM versions WHERE NOT immutable_object AND status='ready' AND part_size IS NULL
		AND ready_at > statement_timestamp() - make_interval(secs => $2) AND size <= $3)
		SELECT EXISTS (SELECT FROM recent r JOIN node_paths p ON p.descendant_id=r.node_id WHERE p.ancestor_id=$1)`,
		id, uploadURLTTL.Seconds(), singleUploadMax).Scan(&outstanding)
	if err != nil {
		return err
	}
	if outstanding {
		return errf(ErrConflict, "a pre-upgrade upload ticket may still be active; seal this folder an hour after its upload completed")
	}
	return nil
}

// SetSeal changes a folder's own seal. The audit snapshot commits with the change.
func (s *Service) SetSeal(ctx context.Context, a Actor, id uuid.UUID, seal bool) error {
	if a.User == nil || (!a.User.IsAdmin() && (!seal || !a.User.Capabilities.ManageTransforms)) {
		return ErrForbidden
	}
	if !seal && (a.Channel != "web" || a.Scope != nil) {
		return errf(ErrForbidden, "unsealing requires an admin signed in with a browser session")
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		manage := func(c Can) bool { return c.Manage }
		n, err := s.require(ctx, tx, a, id, manage)
		if err != nil {
			return err
		}
		if n.Kind != "folder" {
			return errf(ErrInvalid, "only folders can be sealed")
		}
		if n.ParentID == nil {
			return errf(ErrInvalid, "the drive root cannot be sealed")
		}
		if seal {
			if err := checkSealTickets(ctx, tx, id); err != nil {
				return err
			}
		}
		if err := lockBranches(ctx, tx, []uuid.UUID{id}, nil); err != nil {
			return err
		}
		n, err = s.require(ctx, tx, a, id, manage)
		if err != nil {
			return err
		}

		var priorAt *time.Time
		var priorBy *uuid.UUID
		var path string
		if err := tx.QueryRow(ctx, `SELECT n.sealed_at,n.sealed_by,
			(SELECT '/' || string_agg(ancestor.name,'/' ORDER BY ancestor.depth DESC)
			 FROM (SELECT a.name,p.depth FROM node_paths p JOIN nodes a ON a.id=p.ancestor_id
			       WHERE p.descendant_id=n.id AND a.parent_id IS NOT NULL ORDER BY a.id FOR SHARE OF a) ancestor)
			FROM nodes n WHERE n.id=$1`, id).Scan(&priorAt, &priorBy, &path); err != nil {
			return err
		}
		if seal == (priorAt != nil) {
			return nil
		}
		data := map[string]any{"name": n.Name, "path": path}
		typ := "folder.sealed"
		if seal {
			// Drain admitted writers before the final legacy-ticket check.
			// A creator cannot introduce a phantom: its closure foreign keys
			// hold the branch shared until commit.
			_, err = tx.Exec(ctx, `SELECT count(*) FROM (
				SELECT n.id FROM node_paths p JOIN nodes n ON n.id=p.descendant_id
				WHERE p.ancestor_id=$1 ORDER BY CASE WHEN n.kind='folder' THEN p.depth END NULLS LAST,n.id FOR UPDATE OF n
			) AS writers`, id)
			if err != nil {
				return err
			}
			if err := checkSealTickets(ctx, tx, id); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, "UPDATE nodes SET sealed_at=clock_timestamp(),sealed_by=$2 WHERE id=$1", id, a.User.ID)
		} else {
			typ = "folder.unsealed"
			data["sealed_at"], data["sealed_by"] = priorAt, priorBy
			_, err = tx.Exec(ctx, "UPDATE nodes SET sealed_at=NULL,sealed_by=NULL WHERE id=$1", id)
		}
		if err != nil {
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: typ, NodeID: &id, Data: data, Override: n.overrideFor(RankManager)})
	})
}
