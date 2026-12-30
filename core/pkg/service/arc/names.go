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
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc/directory"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/task"
)

// NumberDuplicateNames gives a free name, such as "Pump (1)", to each stored automation
// whose name another entry of its directory holds, and to its task, and returns the
// renames of the Arcs. A module or a directory keeps the name, which the text of an Arc
// can import. Of the automations, the global one keeps it, or else the one with the
// lowest key.
func (s *Service) NumberDuplicateNames(
	ctx context.Context,
	tx gorp.Tx,
) ([]group.Rename, error) {
	var (
		arcs []Arc
		dirs []directory.Directory
	)
	if err := gorp.BindValues(s.table.NewRetrieve(), &arcs).Exec(ctx, tx); err != nil {
		return nil, err
	}
	if err := s.directories.NewRetrieve().Entries(&dirs).Exec(ctx, tx); err != nil {
		return nil, err
	}
	stored, kept := make(heldNames), make(heldNames)
	for _, d := range dirs {
		place := placement{directory: lo.FromPtr(d.Parent), project: d.Project}
		stored.add(place, d.Name)
		kept.add(place, d.Name)
	}
	var automations []Arc
	for _, a := range arcs {
		place, name := placementOf(a), a.Base().Name
		stored.add(place, name)
		if a.Type() == TypeModule {
			kept.add(place, name)
		} else {
			automations = append(automations, a)
		}
	}
	slices.SortFunc(automations, func(a, b Arc) int {
		x, y := a.Base(), b.Base()
		return cmp.Or(
			cmp.Compare(projectOrder(x.Project), projectOrder(y.Project)),
			x.Key.Compare(y.Key),
		)
	})
	var renames []group.Rename
	for _, a := range automations {
		place, from := placementOf(a), a.Base().Name
		if !kept.taken(place, from) {
			kept.add(place, from)
			continue
		}
		to := from
		for i := 1; stored.taken(place, to); i++ {
			to = from + " (" + strconv.Itoa(i) + ")"
		}
		stored.add(place, to)
		if err := s.rename(ctx, tx, a.Base().Key, to); err != nil {
			return nil, err
		}
		renames = append(renames, group.Rename{ID: a.ResourceID(), From: from, To: to})
	}
	return renames, nil
}

// rename gives name to the stored Arc with key and to its task, whose name is a copy.
func (s *Service) rename(ctx context.Context, tx gorp.Tx, key Key, name string) error {
	if err := s.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Arc](key)).
		Change(func(_ gorp.Context, a *Arc) *Arc {
			b := a.Base()
			b.Name = name
			a.SetBase(b)
			return a
		}).
		Exec(ctx, tx); err != nil {
		return err
	}
	tasks, err := s.TaskKeys(ctx, tx, key)
	if err != nil {
		return err
	}
	w := s.cfg.Task.NewWriter(tx)
	for _, t := range tasks {
		if _, err = w.Apply(ctx, t, task.NewSetAction(
			task.SetPayload{Path: []string{"name"}, Value: name},
		)); err != nil {
			return err
		}
	}
	return nil
}

func placementOf(a Arc) placement {
	b := a.Base()
	return placement{directory: lo.FromPtr(b.Directory), project: b.Project}
}

// projectOrder puts a global entry before the entries of projects.
func projectOrder(p *project.Key) int { return lo.Ternary(p == nil, 0, 1) }

// heldName is a name in a directory.
type heldName struct {
	directory directory.Key
	name      string
}

// heldNames holds, for each name in a directory, the projects of the entries with it.
type heldNames map[heldName][]*project.Key

func (h heldNames) add(at placement, name string) {
	key := heldName{directory: at.directory, name: name}
	h[key] = append(h[key], at.project)
}

// taken reports whether an entry placed at cannot take name.
func (h heldNames) taken(at placement, name string) bool {
	return slices.ContainsFunc(
		h[heldName{directory: at.directory, name: name}],
		func(p *project.Key) bool { return namesClash(p, at.project) },
	)
}

// namesClash reports whether two entries of one directory with the projects a and b
// need different names. Entries of two projects do not.
func namesClash(a, b *project.Key) bool {
	return a == nil || b == nil || sameProject(a, b)
}
