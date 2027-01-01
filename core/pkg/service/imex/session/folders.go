// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package session

import (
	"maps"
	"slices"

	"github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
)

// renameFolder moves the folder of m and adds a line for each path of the folder.
func (w *unitApply) renameFolder(m folderMove) error {
	id, err := w.moveFolder(m)
	if err != nil {
		return err
	}
	for _, dir := range slices.Sorted(maps.Keys(m.dirs)) {
		if err = w.checkFolderPick(dir); err != nil {
			return err
		}
		l := folderLine(dir, id, impact.UnitChangeRename)
		l.From = new(m.dirs[dir])
		w.lines = append(w.lines, l)
	}
	return nil
}

// moveFolder gives the stored folder of m its new name and its new place, and returns
// the folder. Each text that names a channel by a path through the folder follows. It
// returns query.ErrNotFound when the unit has no such folder, and a validation error
// when the new place is not free.
func (w *unitApply) moveFolder(m folderMove) (resource.ID, error) {
	if err := w.list(m.scope); err != nil {
		return resource.ID{}, err
	}
	id, ok := w.folders[folderKey(m.scope, m.from)]
	if !ok {
		return resource.ID{}, errors.Wrapf(query.ErrNotFound, "folder %s", m.from)
	}
	name := m.to[len(m.to)-1]
	move := w.moveGroup
	if m.scope == resource.TypeArc {
		move = w.moveArcFolder
	}
	if err := move(id, m, name); err != nil {
		return resource.ID{}, err
	}
	// Each folder and record below it has a new path too.
	clear(w.folders)
	clear(w.listed)
	w.recs.forgetAll()
	return id, nil
}

func (w *unitApply) moveGroup(id resource.ID, m folderMove, name string) error {
	key, err := group.KeyFromResourceID(id)
	if err != nil {
		return err
	}
	field := "name"
	if m.scope == resource.TypeChannel {
		field = "handle"
	}
	acts := []group.Action{group.NewSetAction(group.SetPayload{
		Path: []string{field}, Value: name,
	})}
	if above := m.to[:len(m.to)-1]; !slices.Equal(m.from[:len(m.from)-1], above) {
		parent, err := w.group(m.scope, above)
		if err != nil {
			return err
		}
		var in *resource.ID
		if !parent.IsZero() {
			in = &parent
		}
		acts = append(
			acts,
			group.NewSetParentAction(group.SetParentPayload{Parent: in}),
		)
	}
	if m.scope == resource.TypeChannel {
		return w.services.ChannelTree.DispatchGroup(w.ctx, w.tx, "", key, nil, acts...)
	}
	return w.cfg.Group.NewWriter(w.tx).Apply(w.ctx, key, acts...)
}

func (w *unitApply) moveArcFolder(id resource.ID, m folderMove, name string) error {
	key, err := folder.KeyFromResourceID(id)
	if err != nil {
		return err
	}
	set := func(field string, value any) folder.Action {
		return folder.NewSetAction(folder.SetPayload{
			Path: []string{field}, Value: value,
		})
	}
	acts := []folder.Action{set("name", name)}
	if above := m.to[:len(m.to)-1]; !slices.Equal(m.from[:len(m.from)-1], above) {
		in, err := w.directory(above)
		if err != nil {
			return err
		}
		parent, err := folder.KeyFromResourceID(in)
		if err != nil {
			return err
		}
		acts = append(acts, set("parent", parent))
	}
	return w.cfg.Arc.NewWriter(w.tx).ApplyFolder(w.ctx, key, acts...)
}

// removeFolders deletes each folder that base has, that target does not have, and that
// holds nothing now, since a tree has no empty folder.
func (w *unitApply) removeFolders(base, target []*unitRecord) error {
	gone := without(foldersOf(base), foldersOf(target))
	if len(gone) == 0 {
		return nil
	}
	// A folder goes after the folders in it.
	slices.SortStableFunc(gone, func(a, b *unitFolder) int {
		return len(b.names) - len(a.names)
	})
	w.recs.forgetAll()
	clear(w.folders)
	clear(w.listed)
	for _, f := range gone {
		if err := w.list(f.scope); err != nil {
			return err
		}
		at := folderKey(f.scope, f.names)
		id, ok := w.folders[at]
		if !ok {
			continue
		}
		if holds, err := w.holds(f.scope, id); err != nil || holds {
			if err != nil {
				return err
			}
			continue
		}
		dirs := slices.Sorted(maps.Keys(f.dirs))
		if err := w.removeFolder(id); err != nil {
			return errors.Wrap(err, dirs[0])
		}
		delete(w.folders, at)
		w.recs.forget(id.Type)
		for _, dir := range dirs {
			if err := w.checkFolderPick(dir); err != nil {
				return err
			}
			w.lines = append(w.lines, folderLine(dir, id, impact.UnitChangeDelete))
		}
	}
	return nil
}

// holds reports whether the stored folder id of scope holds a record or a folder.
func (w *unitApply) holds(scope resource.Type, id resource.ID) (bool, error) {
	for _, t := range w.types {
		if folderScope(t) != scope {
			continue
		}
		all, err := w.recs.of(t)
		if err != nil {
			return false, err
		}
		if slices.ContainsFunc(all, func(r record) bool { return r.folder() == id }) {
			return true, nil
		}
	}
	for _, other := range w.folders {
		placed, err := w.recs.folder(other)
		if err != nil {
			return false, err
		}
		if slices.Contains(placed.Places, id) {
			return true, nil
		}
	}
	return false, nil
}

func (w *unitApply) removeFolder(id resource.ID) error {
	if id.Type == resource.TypeArcFolder {
		key, err := folder.KeyFromResourceID(id)
		if err != nil {
			return err
		}
		return w.cfg.Arc.NewWriter(w.tx).DeleteFolder(w.ctx, key)
	}
	key, err := group.KeyFromResourceID(id)
	if err != nil {
		return err
	}
	return w.cfg.Group.NewWriter(w.tx).Delete(w.ctx, key)
}
