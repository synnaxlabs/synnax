// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package project

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/x/handle"
)

type Writer struct {
	tx         gorp.Tx
	table      *gorp.Table[Key, *Project]
	named      group.NamedTable[Key, *Project]
	handled    group.HandledTable[Key, *Project]
	dispatcher actions.Dispatcher[Key, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// WithRenameIfTaken returns a copy of the writer. When rename is true, its creates give
// a free name, such as "Overview (1)", to a project whose name is taken.
func (w Writer) WithRenameIfTaken(rename bool) Writer {
	w.named.RenameIfTaken = rename
	return w
}

// Create creates p, assigning a new key when p.Key is zero. The commit carries a create
// action that holds the stored project. Create returns an error wrapping
// validate.ErrValidation when a project with p.Key or p.Name exists.
func (w Writer) Create(ctx context.Context, p *Project) error {
	if p.Key == uuid.Nil() {
		p.Key = uuid.New()
	}
	if err := w.handled.Take(ctx, w.tx, p, w.named.RenameIfTaken); err != nil {
		return err
	}
	if err := p.Validate(); err != nil {
		return err
	}
	if err := w.named.Create(ctx, w.tx, p); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, p.Key, NewCreateAction(CreatePayload{Project: *p}))
	return nil
}

// Apply applies the actions to the project with the given key and attaches them to the
// transaction of w, so its commit broadcasts them with the dispatch key of w. Apply
// returns an error wrapping validate.ErrValidation when an action is a create, the
// result fails to decode or validate, and an error wrapping query.ErrNotFound when no
// project has the key.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) error {
	var followed handle.Handle
	if err := w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Project](key)).
		ChangeErr(func(_ gorp.Context, p *Project) (*Project, error) {
			next, err := Reduce(*p, acts...)
			if err != nil {
				return nil, err
			}
			if followed, err = w.handled.Follow(ctx, w.tx, p, &next); err != nil {
				return nil, err
			}
			if err := next.Validate(); err != nil {
				return nil, err
			}
			return &next, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return group.SiblingError(err)
	}
	w.dispatcher.Attach(w.tx, key, acts...)
	group.AttachFollowed(w.dispatcher, w.tx, key, followed, NewSetAction)
	return nil
}

// CreateMany creates the given projects. It returns an error wrapping
// validate.ErrValidation when a project with one of their keys exists.
func (w Writer) CreateMany(
	ctx context.Context,
	projects *[]Project,
) error {
	for i := range *projects {
		if err := w.Create(ctx, &(*projects)[i]); err != nil {
			return err
		}
	}
	return nil
}

// Rename renames the project with the given key by applying a set of the name. It
// returns query.ErrNotFound if no project with the key exists and a validation error if
// name is empty.
func (w Writer) Rename(ctx context.Context, key Key, name string) error {
	return w.Apply(
		ctx,
		key,
		NewSetAction(SetPayload{Path: []string{"name"}, Value: name}),
	)
}

// Delete deletes the projects with keys and each record that they hold, as Gorp
// cascades. It stops no running task and calls no delete of the service of a record, so
// delete a project that can hold tasks or Arcs through impact.Service, which does both.
func (w Writer) Delete(
	ctx context.Context,
	keys ...Key,
) error {
	return w.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Project](keys...)).
		Exec(ctx, w.tx)
}
