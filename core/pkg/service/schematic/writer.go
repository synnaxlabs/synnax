// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package schematic

import (
	"context"
	"slices"
	"strconv"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/symbol"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// Writer is used to create, update, and delete schematics within Synnax. The writer
// executes all operations within the transaction provided to the Service.NewWriter
// method.
type Writer struct {
	tx         gorp.Tx
	table      *gorp.Table[Key, *Schematic]
	named      group.NamedTable[Key, *Schematic]
	handled    group.HandledTable[Key, *Schematic]
	symbols    *symbol.Service
	builtins   map[string]symbol.Builtin
	lines      map[EdgeConfigType]symbol.Builtin
	outlines   set.Set[string]
	dispatcher actions.Dispatcher[Key, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// WithRenameIfTaken returns a copy of the writer. When rename is true, its creates give
// a free name, such as "Overview (1)", to a schematic whose name is taken.
func (w Writer) WithRenameIfTaken(rename bool) Writer {
	w.named.RenameIfTaken = rename
	return w
}

// Create creates the given schematic, assigning a new key when s.Key is zero. A
// schematic with no project is global, and one in a group belongs to the project that
// holds the group. Create returns an error wrapping validate.ErrValidation when a
// schematic with s.Key exists, another one has its name in its group or project, or an
// off-page reference links to a page of another project.
func (w Writer) Create(ctx context.Context, s *Schematic) error {
	if s.Key == uuid.Nil() {
		s.Key = uuid.New()
	}
	return w.write(ctx, nil, s, func(ctx context.Context, tx gorp.Tx) error {
		if err := w.handled.Take(ctx, tx, s, w.named.RenameIfTaken); err != nil {
			return err
		}
		return w.named.Create(ctx, tx, s)
	})
}

// replace gives s the key and the handle of the stored schematic id and writes s in its
// place, by the rules of Apply. It returns an error wrapping query.ErrNotFound when
// there is none.
func (w Writer) replace(ctx context.Context, id resource.ID, s *Schematic) (err error) {
	if s.Key, err = resource.ParseUUIDKey(id); err != nil {
		return err
	}
	where := gorp.MatchKeys[Key, *Schematic](s.Key)
	var prev *Schematic
	if err = w.table.NewRetrieve().
		Where(where).
		Entry(&prev).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	return group.SiblingError(w.write(ctx, prev, s, w.table.NewUpdate().
		Where(where).
		Change(func(_ gorp.Context, stored *Schematic) *Schematic {
			s.Handle = stored.Handle
			return s
		}).
		Exec))
}

// write fills in and checks s, then writes it through store. prev is the stored
// schematic that s replaces, or nil for a new one.
func (w Writer) write(
	ctx context.Context,
	prev, s *Schematic,
	store func(context.Context, gorp.Tx) error,
) error {
	if err := w.prepare(ctx, s); err != nil {
		return err
	}
	if err := w.checkBindings(ctx, *s, nil); err != nil {
		return err
	}
	if err := w.checkOutlines(*s, nil); err != nil {
		return err
	}
	if err := w.checkPages(ctx, prev, s); err != nil {
		return err
	}
	if err := store(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Attach(
		w.tx,
		s.Key,
		NewCreateAction(CreatePayload{Schematic: *s}),
	)
	return nil
}

// prepare gives s the project of its group, then validates it.
func (w Writer) prepare(ctx context.Context, s *Schematic) error {
	if s.Group != nil {
		proj, err := project.GroupProject(ctx, w.tx, s.Group, resource.TypeSchematic)
		if err != nil {
			return err
		}
		s.Project = proj
	}
	return validateDocument(*s)
}

// setProject moves the schematics with keys into p, or makes them global when p is nil.
// It attaches the action of each one that moves.
func (w Writer) setProject(ctx context.Context, p *project.Key, keys ...Key) error {
	act := NewRemoveAction(RemovePayload{Key: "project"})
	if p != nil {
		act = NewSetAction(SetPayload{Path: []string{"project"}, Value: *p})
	}
	var moved []Key
	if err := w.table.NewUpdate().
		Where(gorp.And(
			gorp.MatchKeys[Key, *Schematic](keys...),
			gorp.Match(func(_ gorp.Context, e *Schematic) (bool, error) {
				return lo.FromPtr(e.Project) != lo.FromPtr(p), nil
			}),
		)).
		Change(func(_ gorp.Context, e *Schematic) *Schematic {
			moved = append(moved, e.Key)
			e.Project = p
			return e
		}).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	for _, k := range moved {
		w.dispatcher.Attach(w.tx, k, act)
	}
	return nil
}

// CreateMany creates the given schematics. It returns an error wrapping
// validate.ErrValidation when a schematic with one of their keys exists.
func (w Writer) CreateMany(ctx context.Context, schematics *[]Schematic) error {
	for i := range *schematics {
		if err := w.Create(ctx, &(*schematics)[i]); err != nil {
			return err
		}
	}
	return nil
}

// Delete deletes the schematics with the given keys.
func (w Writer) Delete(
	ctx context.Context,
	keys ...Key,
) error {
	return w.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Schematic](keys...)).
		Exec(ctx, w.tx)
}

// Apply applies a sequence of actions to the schematic with the given key and attaches
// them to the transaction of w, so its commit broadcasts them with the dispatch key of
// w. A move into a group also moves the schematic into the project that holds the
// group, and a move into another project moves it out of its group. Apply attaches the
// actions of each such move after acts and returns them. It returns a validation error,
// and stores nothing, if the actions leave the schematic invalid.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) ([]Action, error) {
	var added []Action
	if err := w.table.NewUpdate().Where(gorp.MatchKeys[Key, *Schematic](key)).
		ChangeErr(func(_ gorp.Context, prev *Schematic) (*Schematic, error) {
			next, err := Reduce(*prev, acts...)
			if err != nil {
				return nil, err
			}
			if err := w.handled.CheckChange(prev, &next); err != nil {
				return nil, err
			}
			only, err := rebound(acts)
			if err != nil {
				return nil, err
			}
			var placed project.Placement
			if placed, added, err = project.Place(
				ctx,
				w.tx,
				resource.TypeSchematic,
				project.Placement{Group: prev.Group, Project: prev.Project},
				project.Placement{Group: next.Group, Project: next.Project},
				newSetAction,
				newRemoveAction,
			); err != nil {
				return nil, err
			}
			next.Group, next.Project = placed.Group, placed.Project
			if err := validateDocument(next); err != nil {
				return nil, err
			}
			if err := w.checkBindings(ctx, next, only); err != nil {
				return nil, err
			}
			if err := w.checkOutlines(next, only); err != nil {
				return nil, err
			}
			if err := w.checkPages(ctx, prev, &next); err != nil {
				return nil, err
			}
			return &next, nil
		}).Exec(ctx, w.tx); err != nil {
		return nil, group.SiblingError(err)
	}
	w.dispatcher.Attach(w.tx, key, slices.Concat(acts, added)...)
	return added, nil
}

// checkPages returns a gorp.OwnerError when an off-page reference of next links to a
// page of another project that no node of prev links to. prev is nil for a new
// schematic. A page is one of several types, so no reference of the table covers it.
// The pages stay when the schematic moves into another project, as the tabs of a panel
// do.
func (w Writer) checkPages(ctx context.Context, prev, next *Schematic) error {
	var held set.Set[Page]
	for i, n := range next.Nodes {
		page, ok := pageOf(n)
		if !ok {
			continue
		}
		if held == nil {
			held = pagesOf(prev)
		}
		if held.Contains(page) {
			continue
		}
		if err := w.table.CheckOwners(
			ctx,
			w.tx,
			next,
			"nodes.config.page",
			gorp.Target{Table: string(page.Type), Key: page.Key},
		); err != nil {
			return validate.PathedError(err, "nodes", strconv.Itoa(i), "config", "page")
		}
	}
	return nil
}

// pagesOf returns the pages that the nodes of s link to. It is never nil.
func pagesOf(s *Schematic) set.Set[Page] {
	pages := make(set.Set[Page])
	if s == nil {
		return pages
	}
	for _, n := range s.Nodes {
		if page, ok := pageOf(n); ok {
			pages.Add(page)
		}
	}
	return pages
}

// pageOf returns the page that n links to, and false when it links to none.
func pageOf(n Node) (Page, bool) {
	ref, ok := n.Config.Variant.(OffPageReferenceNodeConfig)
	return ref.Page, ok && ref.Page.Key != ""
}

// validateDocument returns an error when s breaks a rule that needs no other record.
func validateDocument(s Schematic) error {
	if err := s.Validate(); err != nil {
		return err
	}
	if err := validateKeys(s); err != nil {
		return err
	}
	if err := validateNozzles(s); err != nil {
		return err
	}
	return validateParents(s)
}

// validateKeys returns an error wrapping validate.ErrValidation when a node or edge of
// s has the key of an earlier node or edge of s.
func validateKeys(s Schematic) error {
	held := make(set.Set[string], len(s.Nodes)+len(s.Edges))
	hold := func(list string, i int, key string) error {
		if held.Contains(key) {
			return errors.Wrapf(
				validate.ErrValidation,
				"the key %q of %s.%d is the key of another element of the schematic",
				key,
				list,
				i,
			)
		}
		held.Add(key)
		return nil
	}
	for i, n := range s.Nodes {
		if err := hold("nodes", i, n.Key); err != nil {
			return err
		}
	}
	for i, e := range s.Edges {
		if err := hold("edges", i, e.Key); err != nil {
			return err
		}
	}
	return nil
}

// validateNozzles returns an error wrapping validate.ErrValidation when a tank of s
// keys a nozzle by an empty string, which names no handle.
func validateNozzles(s Schematic) error {
	for i, n := range s.Nodes {
		tank, ok := n.Config.Variant.(TankNodeConfig)
		if !ok {
			continue
		}
		if _, ok = tank.Nozzles[""]; ok {
			return errors.Wrapf(
				validate.ErrValidation,
				"nodes.%d.config.nozzles: a nozzle needs a key",
				i,
			)
		}
	}
	return nil
}

// validateParents returns an error wrapping validate.ErrValidation when the parent of a
// node of s is not a group box node of s, or when the parents of s form a cycle.
func validateParents(s Schematic) error {
	parentOf := make(map[string]*string)
	for _, n := range s.Nodes {
		if _, ok := n.Config.Variant.(GroupBoxNodeConfig); ok {
			parentOf[n.Key] = n.Parent
		}
	}
	for i, n := range s.Nodes {
		if n.Parent == nil {
			continue
		}
		if _, ok := parentOf[*n.Parent]; !ok {
			return errors.Wrapf(
				validate.ErrValidation,
				"nodes.%d.parent: %s is not a group box of the schematic",
				i,
				*n.Parent,
			)
		}
		// A chain without a cycle has at most one step for each group box.
		for p, steps := n.Parent, 0; p != nil; p, steps = parentOf[*p], steps+1 {
			if steps == len(parentOf) {
				return errors.Wrapf(
					validate.ErrValidation,
					"nodes.%d.parent: the parents of %s form a cycle",
					i,
					n.Key,
				)
			}
		}
	}
	return nil
}
