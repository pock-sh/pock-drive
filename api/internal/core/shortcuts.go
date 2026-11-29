package core

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// CreateShortcut puts a shortcut to target in parent. It needs upload rights
// on parent and the caller's own read access to the target (not an admin
// override). A shortcut to a shortcut points at the final target instead,
// so chains and cycles can't form; nothing in the drive follows a shortcut
// recursively (zips, mounts and search skip them).
func (s *Service) CreateShortcut(ctx context.Context, a Actor, parentID, targetID uuid.UUID, name, conflict string) (*Node, error) {
	parent, err := s.require(ctx, s.DB, a, parentID, func(c Can) bool { return c.Upload })
	if err != nil {
		return nil, err
	}
	t, err := s.loadNode(ctx, s.DB, a, targetID, false)
	if err != nil {
		return nil, err
	}
	if t.Kind == "shortcut" {
		if t.Target == nil {
			return nil, errf(ErrInvalid, "that shortcut is broken")
		}
		t = t.Target
	}
	if t.overrideFor(RankViewer) {
		return nil, ErrNotFound
	}
	if t.ParentID == nil {
		return nil, errf(ErrInvalid, "can't make a shortcut to the whole drive")
	}
	if name == "" {
		name = t.Name
	}
	if name, err = ValidateName(name); err != nil {
		return nil, err
	}
	id := newID()
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if conflict == "rename" {
			if name, err = freeName(ctx, tx, parentID, name); err != nil {
				return err
			}
		}
		if err := s.insertNode(ctx, tx, a, id, parentID, "shortcut", name, ""); err != nil {
			if isUnique(err) {
				return errf(ErrConflict, "an item with that name already exists")
			}
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE nodes SET target_id = $2 WHERE id = $1`, id, t.ID); err != nil {
			return err
		}
		return s.emit(ctx, tx, a, EventIn{Type: "shortcut.created", NodeID: &id,
			Data:     map[string]any{"name": name, "parent_id": parentID, "target_id": t.ID},
			Override: parent.overrideFor(RankContributor)})
	})
	if err != nil {
		return nil, err
	}
	return s.loadTagged(ctx, a, id)
}

// RetargetShortcut points an existing shortcut at another item, in place:
// the same node, name and folder, so a reader of the path sees the old
// target or the new one, never nothing (moving a publication's `current`).
// It needs what creating the shortcut there needs (upload rights on its
// folder, the caller's own read access to the new target) plus edit rights
// on the shortcut itself. A target in the trash, the drive root, a broken
// shortcut or the shortcut itself is refused; so is a shortcut inside a seal.
// A target that holds the shortcut (a way back to an enclosing folder) is
// fine, as when making a shortcut: readers already stop on loops.
func (s *Service) RetargetShortcut(ctx context.Context, a Actor, id, targetID uuid.UUID) (*Node, error) {
	if a.User == nil {
		return nil, ErrUnauthorized
	}
	for _, x := range []uuid.UUID{id, targetID} {
		if _, found, err := s.loadGenerated(ctx, s.DB, a, x); err != nil {
			return nil, err
		} else if found {
			return nil, errf(ErrInvalid, "generated items can't be a shortcut or its target")
		}
	}
	sc, err := s.loadNode(ctx, s.DB, a, id, false)
	if err != nil {
		return nil, err
	}
	if sc.Kind != "shortcut" {
		return nil, errf(ErrInvalid, "only a shortcut has a target")
	}
	if sc.ParentID == nil {
		return nil, ErrNotFound
	}
	if sc.Sealed {
		return nil, sealedAt(sc.ID)
	}
	if !sc.Can.Write {
		return nil, Forbidden(a)
	}
	parent, err := s.require(ctx, s.DB, a, *sc.ParentID, func(c Can) bool { return c.Upload })
	if err != nil {
		return nil, err
	}
	if targetID == id {
		return nil, errf(ErrInvalid, "a shortcut can't point at itself")
	}
	t, err := s.loadNode(ctx, s.DB, a, targetID, true)
	if err != nil {
		return nil, err
	}
	if t.TrashedAt != nil {
		return nil, errf(ErrInvalid, "that item is in the trash; restore it first")
	}
	if t.Kind == "shortcut" {
		if t.Target == nil {
			return nil, errf(ErrInvalid, "that shortcut is broken")
		}
		t = t.Target
	}
	if t.overrideFor(RankViewer) {
		return nil, ErrNotFound
	}
	if t.ParentID == nil {
		return nil, errf(ErrInvalid, "can't make a shortcut to the whole drive")
	}
	if t.ID == id {
		return nil, errf(ErrInvalid, "a shortcut can't point at itself")
	}
	var from *uuid.UUID
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		// The shortcut's row and the seal state together (a sealer takes
		// FOR UPDATE on everything below the folder it seals).
		if err := checkUnsealed(ctx, tx, id, false); err != nil {
			return err
		}
		// A shortcut inside a managed folder is part of its structure.
		if err := s.guardTree(ctx, tx, a, id, sc.Name, "re-pointed", true); err != nil {
			return err
		}
		var trashed bool
		if err := tx.QueryRow(ctx, `SELECT trashed_at IS NOT NULL, target_id FROM nodes WHERE id = $1 FOR NO KEY UPDATE`, id).Scan(&trashed, &from); err != nil {
			return err
		}
		if trashed {
			return ErrNotFound
		}
		// The target stays out of the trash until this commits.
		if err := tx.QueryRow(ctx, `SELECT trashed_at IS NOT NULL FROM nodes WHERE id = $1 FOR SHARE`, t.ID).Scan(&trashed); err != nil {
			return err
		}
		if trashed {
			return errf(ErrInvalid, "that item is in the trash; restore it first")
		}
		if from != nil && *from == t.ID {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE nodes SET target_id = $2, updated_at = now() WHERE id = $1`, id, t.ID); err != nil {
			return err
		}
		// Ids only, as with shortcut.created: activity names the targets
		// for each viewer with their own access (nameEventTargets).
		return s.emit(ctx, tx, a, EventIn{Type: "shortcut.retargeted", NodeID: &id,
			Data:     map[string]any{"name": sc.Name, "parent_id": *sc.ParentID, "from_target_id": from, "to_target_id": t.ID},
			Override: parent.overrideFor(RankContributor) || sc.overrideFor(RankContributor)})
	})
	if err != nil {
		return nil, err
	}
	return s.loadTagged(ctx, a, id)
}


func (s *Service) ShortcutsTo(ctx context.Context, a Actor, id uuid.UUID) (*Page[*Node], error) {
	if _, err := s.loadNode(ctx, s.DB, a, id, false); err != nil {
		return nil, err
	}
	uid, staff := userArgs(a)
	rows, err := s.DB.Query(ctx, nodeSelect+`WHERE n.target_id = $3 AND n.trashed_at IS NULL
		ORDER BY lower(n.name), n.id LIMIT 500`, uid, staff, id)
	if err != nil {
		return nil, err
	}
	items, err := s.collect(ctx, a, rows)
	if err == nil {
		err = s.addTargets(ctx, s.DB, a, items)
	}
	if err == nil {
		err = s.addTags(ctx, a, items)
	}
	return &Page[*Node]{Items: items}, err
}
