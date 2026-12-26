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
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
)

type Writer struct {
	tx         gorp.Tx
	table      *gorp.Table[Key, *Panel]
	named      group.NamedTable[Key, *Panel]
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

// Create creates a new panel, assigning a new key when p.Key is uuid.Nil(). The panel
// must belong to a project. Create returns an error wrapping validate.ErrValidation
// when a panel with p.Key exists, or another one in its project has its name. A draft
// can share its name.
func (w Writer) Create(ctx context.Context, p *Panel) error {
	if p.Key == uuid.Nil() {
		p.Key = uuid.New()
	}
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
	if err := project.CheckMember(p.Project); err != nil {
		return err
	}
	if err := w.named.Create(ctx, w.tx, p); err != nil {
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
	if err := w.table.NewUpdate().Where(gorp.MatchKeys[Key, *Panel](key)).
		ChangeErr(func(_ gorp.Context, prev *Panel) (*Panel, error) {
			next, err := Reduce(*prev, acts...)
			if err != nil {
				return nil, err
			}
			if err := validateTree(next.Root); err != nil {
				return nil, err
			}
			if err := next.Validate(); err != nil {
				return nil, err
			}
			return &next, project.CheckMember(next.Project)
		}).Exec(ctx, w.tx); err != nil {
		return group.SiblingError(err)
	}
	w.dispatcher.Attach(w.tx, key, acts...)
	return nil
}
