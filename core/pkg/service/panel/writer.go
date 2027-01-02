// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package panel

import (
	"context"
	"slices"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/validate"
)

type Writer struct {
	tx         gorp.Tx
	table      *gorp.Table[Key, *Panel]
	named      group.NamedTable[Key, *Panel]
	handled    group.HandledTable[Key, *Panel]
	dispatcher actions.Dispatcher[Key, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// WithRenameIfTaken returns a copy of the writer. When rename is true, its creates give
// a free name, such as "Overview (1)", to a panel whose name is taken.
func (w Writer) WithRenameIfTaken(rename bool) Writer {
	w.named.RenameIfTaken = rename
	return w
}

// Create creates a new panel, assigning a new key when p.Key is uuid.Nil(). A draft
// must belong to a project, and a shared panel with no project is global. Create
// returns an error wrapping validate.ErrValidation when a panel with p.Key exists,
// another one in its project has its name, or a tab shows a record of another project.
// A draft can share its name.
func (w Writer) Create(ctx context.Context, p *Panel) error {
	if p.Key == uuid.Nil() {
		p.Key = uuid.New()
	}
	return w.write(ctx, nil, p, func(ctx context.Context, tx gorp.Tx) error {
		if err := w.handled.Take(ctx, tx, p, w.named.RenameIfTaken); err != nil {
			return err
		}
		return w.named.Create(ctx, tx, p)
	})
}

// replace gives p the key and the handle of the stored panel id and writes p in its
// place, by the rules of Apply. It returns an error wrapping query.ErrNotFound when
// there is none.
func (w Writer) replace(ctx context.Context, id resource.ID, p *Panel) (err error) {
	if p.Key, err = resource.ParseUUIDKey(id); err != nil {
		return err
	}
	where := gorp.MatchKeys[Key, *Panel](p.Key)
	var prev *Panel
	if err = w.table.NewRetrieve().
		Where(where).
		Entry(&prev).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	return group.SiblingError(w.write(ctx, prev, p, w.table.NewUpdate().
		Where(where).
		Change(func(_ gorp.Context, stored *Panel) *Panel {
			p.Handle = stored.Handle
			return p
		}).
		Exec))
}

// write fills in and checks p, then writes it through store. prev is the stored panel
// that p replaces, or nil for a new one.
func (w Writer) write(
	ctx context.Context,
	prev, p *Panel,
	store func(context.Context, gorp.Tx) error,
) error {
	// Default a freshly-created panel to a single empty leaf so action dispatchers
	// always operate against a well-formed tree.
	if p.Root.Variant == nil {
		p.Root = Node{Variant: LeafNode{Tabs: []Tab{}}}
	}
	if err := validateTree(p.Root); err != nil {
		return err
	}
	if err := p.Validate(); err != nil {
		return err
	}
	if err := checkProject(p); err != nil {
		return err
	}
	if err := w.checkTabs(ctx, prev, p); err != nil {
		return err
	}
	if err := store(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Attach(
		w.tx,
		p.Key,
		NewCreateAction(CreatePayload{Panel: *p}),
	)
	return nil
}

// CreateMany creates the given panels, applying the same key assignment, tree
// defaulting, and validation as Create to each. It returns an error wrapping
// validate.ErrValidation when a panel with one of their keys exists.
func (w Writer) CreateMany(ctx context.Context, ps *[]Panel) error {
	for i := range *ps {
		if err := w.Create(ctx, &(*ps)[i]); err != nil {
			return err
		}
	}
	return nil
}

// Delete deletes the panels with the given keys.
func (w Writer) Delete(
	ctx context.Context,
	keys ...Key,
) error {
	return w.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Panel](keys...)).
		Exec(ctx, w.tx)
}

// Apply applies a sequence of actions to the panel with the given key and attaches them
// to the transaction of w, so its commit broadcasts them with the dispatch key of w. It
// returns a validation error, and stores nothing, if the actions leave the panel
// invalid.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) error {
	var followed handle.Handle
	if err := w.table.NewUpdate().Where(gorp.MatchKeys[Key, *Panel](key)).
		ChangeErr(func(_ gorp.Context, prev *Panel) (*Panel, error) {
			next, err := Reduce(*prev, acts...)
			if err != nil {
				return nil, err
			}
			if followed, err = w.handled.Follow(ctx, w.tx, prev, &next); err != nil {
				return nil, err
			}
			if err := validateTree(next.Root); err != nil {
				return nil, err
			}
			if err := next.Validate(); err != nil {
				return nil, err
			}
			if err := checkProject(&next); err != nil {
				return nil, err
			}
			return &next, w.checkTabs(ctx, prev, &next)
		}).Exec(ctx, w.tx); err != nil {
		return group.SiblingError(err)
	}
	w.dispatcher.Attach(w.tx, key, acts...)
	group.AttachFollowed(w.dispatcher, w.tx, key, followed, NewSetAction)
	return nil
}

// checkProject returns a validation error when p is a draft with no project. A shared
// panel with no project is global.
func checkProject(p *Panel) error {
	if p.Owner == nil || p.Project != nil {
		return nil
	}
	return validate.PathedError(
		errors.Wrap(validate.ErrValidation, "a draft must belong to a project"),
		"project",
	)
}

// checkTabs returns a gorp.OwnerError when a tab of next that prev does not hold shows
// a record of another project. prev is nil for a new panel. A tab holds any resource,
// so no reference of the table covers it. A move of the panel into another project
// keeps its tabs, because most of them show records of the project that it leaves.
func (w Writer) checkTabs(ctx context.Context, prev, next *Panel) error {
	var held []resource.ID
	if prev != nil {
		held = tabResources(prev.Root)
	}
	var added []gorp.Target
	for _, id := range tabResources(next.Root) {
		if !slices.Contains(held, id) {
			added = append(added, gorp.Target{Table: string(id.Type), Key: id.Key})
		}
	}
	return validate.PathedError(
		w.table.CheckOwners(ctx, w.tx, next, "tabs", added...),
		"root",
	)
}
