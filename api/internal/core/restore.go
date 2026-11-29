package core

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// RestoreVersion makes an old version current again by adding a new version
// that points at the same stored object. History stays linear.
func (s *Service) RestoreVersion(ctx context.Context, a Actor, id, versionID uuid.UUID) (*Node, error) {
	n, err := s.require(ctx, s.DB, a, id, func(c Can) bool { return c.Write })
	if err != nil {
		return nil, err
	}
	if n.Kind != "file" || n.CurrentVersion == nil {
		return nil, errf(ErrInvalid, "only files have versions")
	}
	if n.CurrentVersion.ID == versionID {
		return nil, errf(ErrInvalid, "that is already the current version")
	}
	if err := checkUnsealed(ctx, s.DB, id, false); err != nil {
		return nil, err
	}
	// Refusals first, in a short transaction that is rolled back: the managed
	// file rule, then the old version being there. Only then the tier (blocked
	// is refused; deep and restored goes back to Standard, which must not run
	// inside an open transaction); archive tier stays where it is. The tier is
	// consulted also with the mode off.
	var (
		key, mime string
		size      int64
		sha       *string
		number    int
	)
	pre, err := s.DB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	err = s.guardManaged(ctx, pre, a, n, "replaced")
	if err == nil {
		err = s.guardProtected(ctx, pre, a, n, n.Can)
	}
	if err == nil {
		if pre.QueryRow(ctx, `SELECT object_key, size, mime, sha256, number FROM versions
			WHERE id = $1 AND node_id = $2 AND status = 'ready'`, versionID, id).Scan(&key, &size, &mime, &sha, &number) != nil {
			err = ErrNotFound
		}
	}
	_ = pre.Rollback(ctx)
	if err != nil {
		return nil, err
	}
	tiers, err := tierRows(ctx, s.DB, []string{key})
	if err != nil {
		return nil, err
	}
	if r := tiers[key]; r != nil {
		if r.blocked() {
			return nil, archivedError(n.Name, r)
		}
		if r.tier == TierDeep {
			if err := s.toStandard(ctx, key); err != nil {
				return nil, err
			}
		}
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := checkUnsealed(ctx, tx, id, false); err != nil {
			return err
		}
		if err := s.guardManaged(ctx, tx, a, n, "replaced"); err != nil {
			return err
		}
		if err := s.guardProtected(ctx, tx, a, n, n.Can); err != nil {
			return err
		}
		// Lock the node so concurrent restores/uploads number versions in order.
		var next int
		if err := tx.QueryRow(ctx, `SELECT coalesce(max(number), 0) + 1 FROM versions WHERE node_id = (SELECT id FROM nodes WHERE id = $1 FOR NO KEY UPDATE)`, id).Scan(&next); err != nil {
			return err
		}
		nv := newID()
		if _, err := tx.Exec(ctx, `INSERT INTO versions (id, node_id, number, object_key, size, mime, sha256, status, created_by, ready_at, immutable_object, modified_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,'ready',$8,now(),true,(SELECT modified_at FROM versions WHERE id = $9))`,
			nv, id, next, key, size, mime, sha, a.userID(), versionID); err != nil {
			return err
		}
		if err := s.dbHeadReplaced(ctx, tx, a, id, nv, "restore"); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE nodes SET current_version_id = $2, size = $3, mime = $4, updated_at = now() WHERE id = $1`,
			id, nv, size, mime); err != nil {
			return err
		}
		if err := s.emit(ctx, tx, a, EventIn{Type: "file.updated", NodeID: &id, Override: n.overrideFor(RankEditor),
			Data: map[string]any{"name": n.Name, "parent_id": n.ParentID, "version_id": nv, "version": next, "size": size, "mime": mime,
				"restored_from": map[string]any{"version_id": versionID, "number": number}}}); err != nil {
			return err
		}
		return enqueue(ctx, tx, "extract", map[string]any{"version_id": nv})
	})
	if err != nil {
		return nil, err
	}
	return s.loadTagged(ctx, a, id)
}
