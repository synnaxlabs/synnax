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

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc/directory"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/set"
)

// FillHandles gives each stored Arc and directory with no handle one from its name. An
// import path in a text names modules and directories, so a module or a directory whose
// name can be a handle takes its name as it is. The other modules and directories
// choose
// next, and the automations last. In each of these groups the global entries choose
// first, then the lowest key.
func (s *Service) FillHandles(ctx context.Context, tx gorp.Tx) error {
	var (
		arcs []Arc
		dirs []directory.Directory
	)
	if err := gorp.BindValues(s.table.NewRetrieve(), &arcs).Exec(ctx, tx); err != nil {
		return err
	}
	if err := s.directories.NewRetrieve().
		Where(directory.MatchNested(true)).
		Entries(&dirs).
		Exec(ctx, tx); err != nil {
		return err
	}
	var (
		missing []unhandled
		beside  = make(map[directory.Key][]entry)
	)
	add := func(e entry, module bool) {
		if e.handle != "" {
			at := e.placement().directory
			beside[at] = append(beside[at], e)
			return
		}
		missing = append(missing, unhandled{entry: e, turn: turnOf(e, module)})
	}
	for _, d := range dirs {
		add(directoryEntry(d), true)
	}
	for _, a := range arcs {
		add(arcEntry(a), a.Type() == TypeModule)
	}
	slices.SortFunc(missing, unhandled.compare)
	w := s.NewWriter(tx)
	for _, u := range missing {
		e, at := u.entry, u.placement()
		if u.turn == turnNamed {
			e.handle = e.name
		} else {
			e.handle = s.neighborsOf(at, beside[at.directory]).freeHandle(e)
		}
		beside[at.directory] = append(beside[at.directory], e)
		if err := w.storeHandle(ctx, e); err != nil {
			return err
		}
	}
	return nil
}

// neighborsOf returns the entries of beside that share names with an entry at.
func (s *Service) neighborsOf(at placement, beside []entry) neighbors {
	near := neighbors{at: at, reserved: make(set.Set[string])}
	if at.directory == s.root {
		near.reserved = s.reserved
	}
	for _, e := range beside {
		if meets(e.project, at.project) {
			near.entries = append(near.entries, e)
		}
	}
	return near
}

// turn is when an entry chooses its handle in FillHandles.
type turn uint8

const (
	// turnNamed is a module or a directory whose name can be a handle.
	turnNamed turn = iota
	// turnModule is any other module or directory.
	turnModule
	turnAutomation
)

func turnOf(e entry, module bool) turn {
	switch {
	case !module:
		return turnAutomation
	case handle.FitsCased(e.name):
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

// storeHandle writes the handle of e to its stored Arc or directory.
func (w Writer) storeHandle(ctx context.Context, e entry) error {
	key, err := resource.ParseUUIDKey(e.id)
	if err != nil {
		return err
	}
	if e.id.Type == resource.TypeArcDirectory {
		return w.directories.NewWriter(w.tx).Update(ctx, key, func(
			d directory.Directory,
		) (directory.Directory, error) {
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
