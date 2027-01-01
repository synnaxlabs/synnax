// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/handle"
)

// FillHandles gives each stored Arc and folder with no handle one from its name. An
// import path in a text names modules and folders, so a module or a folder whose
// name can be a handle takes its name as it is. When another entry beside it has that
// name in other letters, it waits until the others have theirs, and takes the name with
// a number. The other modules and folders choose next, and the automations last. In
// each of these groups the global entries choose first, then the lowest key. Each
// import of a module or a folder that could not keep its name follows.
func (s *Service) FillHandles(ctx context.Context, tx gorp.Tx) error {
	var (
		arcs []Arc
		dirs []folder.Folder
	)
	if err := gorp.BindValues(s.table.NewRetrieve(), &arcs).Exec(ctx, tx); err != nil {
		return err
	}
	if err := s.folders.NewRetrieve().
		Where(folder.MatchNested(true)).
		Entries(&dirs).
		Exec(ctx, tx); err != nil {
		return err
	}
	var (
		missing []unhandled
		beside  = make(map[folder.Key][]entry)
	)
	add := func(e entry, module bool) {
		if e.handle != "" {
			at := e.placement().folder
			beside[at] = append(beside[at], e)
			return
		}
		missing = append(missing, unhandled{entry: e, turn: turnOf(e, module)})
	}
	for _, d := range dirs {
		add(folderEntry(d), true)
	}
	for _, a := range arcs {
		add(arcEntry(a), a.Type() == TypeModule)
	}
	slices.SortFunc(missing, unhandled.compare)
	w := s.NewWriter(tx)
	changed, err := w.chooseHandles(ctx, missing, beside)
	if err != nil {
		return err
	}
	return w.followHandles(ctx, changed)
}

// chooseHandles stores a handle for each entry of missing, in order, and adds the entry
// to beside, which holds the entries of each folder that have one. It returns each
// module and folder that an import could name and that did not keep its name.
func (w Writer) chooseHandles(
	ctx context.Context,
	missing []unhandled,
	beside map[folder.Key][]entry,
) ([]entry, error) {
	var (
		later   []unhandled
		changed []entry
	)
	near := func(u unhandled) neighbors {
		at := u.placement()
		return w.neighborsAmong(at, beside[at.folder], u.id)
	}
	settle := func(u unhandled, h handle.Handle) error {
		e := u.entry
		e.handle = h
		if u.turn != turnAutomation && handle.Fits(e.name) && h != e.name {
			changed = append(changed, e)
		}
		at := e.placement().folder
		beside[at] = append(beside[at], e)
		return w.storeHandle(ctx, e)
	}
	for _, u := range missing {
		if _, held := near(u).holder(u.name); held || u.turn != turnNamed {
			later = append(later, u)
			continue
		}
		if err := settle(u, u.name); err != nil {
			return nil, err
		}
	}
	for _, u := range later {
		h := near(u).freeHandle(u.entry)
		if u.turn == turnNamed {
			h = near(u).freeCase(u.name)
		}
		if err := settle(u, h); err != nil {
			return nil, err
		}
	}
	return changed, nil
}

// followHandles gives each import of a module or a folder of changed, which an upgrade
// gave a handle other than its name, the path that it has now.
func (w Writer) followHandles(ctx context.Context, changed []entry) error {
	moves := make([]importMove, len(changed))
	for i, next := range changed {
		var (
			prev = changed[i]
			err  error
		)
		prev.handle = prev.name
		if moves[i], err = w.importMoveOf(ctx, prev, next); err != nil {
			return err
		}
	}
	// A path holds the new handles of the folders above it, so the imports of a folder
	// move before those of what it holds.
	slices.SortStableFunc(moves, func(a, b importMove) int {
		return cmp.Compare(
			strings.Count(a.from.path, "."), strings.Count(b.from.path, "."),
		)
	})
	for _, m := range moves {
		importers, err := w.importersOf(ctx, m)
		if err != nil {
			return err
		}
		if len(importers) == 0 {
			continue
		}
		if err := w.table.NewUpdate().
			Where(gorp.MatchKeys[Key, *Arc](importers...)).
			Change(func(_ gorp.Context, a *Arc) *Arc {
				b := a.Base()
				src, ok := b.Source.Variant.(TextSource)
				if !ok {
					return a
				}
				raw := src.Text.Materialize().Raw
				src.Text = text.Text{Doc: text.Create(
					text.Rewrite(raw, text.MoveImports(raw, m.pathOf)),
				)}
				b.Source.Variant = src
				a.SetBase(b)
				return a
			}).
			Exec(ctx, w.tx); err != nil {
			return err
		}
	}
	return nil
}

// turn is when an entry chooses its handle in FillHandles.
type turn uint8

const (
	// turnNamed is a module or a folder whose name can be a handle.
	turnNamed turn = iota
	// turnModule is any other module or folder.
	turnModule
	turnAutomation
)

func turnOf(e entry, module bool) turn {
	switch {
	case !module:
		return turnAutomation
	case handle.Fits(e.name) && handle.Check(e.name) == nil:
		return turnNamed
	default:
		return turnModule
	}
}

// unhandled is a stored entry with no handle.
type unhandled struct {
	entry
	turn turn
}

func (u unhandled) compare(o unhandled) int {
	return cmp.Or(
		cmp.Compare(u.turn, o.turn),
		compareGlobalFirst(u.entry, o.entry),
		cmp.Compare(u.id.Key, o.id.Key),
	)
}

func compareGlobalFirst(a, b entry) int {
	switch {
	case (a.project == nil) == (b.project == nil):
		return 0
	case a.project == nil:
		return -1
	default:
		return 1
	}
}

// storeHandle writes the handle of e to its stored Arc or folder.
func (w Writer) storeHandle(ctx context.Context, e entry) error {
	key, err := resource.ParseUUIDKey(e.id)
	if err != nil {
		return err
	}
	if e.id.Type == resource.TypeArcFolder {
		return w.folders.NewWriter(w.tx).Update(ctx, key, func(
			d folder.Folder,
		) (folder.Folder, error) {
			d.Handle = e.handle
			return d, nil
		})
	}
	return w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Arc](key)).
		Change(func(_ gorp.Context, a *Arc) *Arc {
			b := a.Base()
			b.Handle = e.handle
			a.SetBase(b)
			return a
		}).
		Exec(ctx, w.tx)
}
