// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text

import (
	"context"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/validate"
)

// Writer creates, changes, and deletes text styles in a transaction.
type Writer struct {
	tx         gorp.Tx
	table      *gorp.Table[Key, *Style]
	named      group.NamedTable[Key, *Style]
	handled    group.HandledTable[Key, *Style]
	dispatcher actions.Dispatcher[Key, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// WithRenameIfTaken returns a copy of the writer. When rename is true, its creates give
// a free name, such as "Heading (1)", to a text style whose name is taken.
func (w Writer) WithRenameIfTaken(rename bool) Writer {
	w.named.RenameIfTaken = rename
	return w
}

func (w Writer) create(ctx context.Context, s *Style) error {
	if s.Key == uuid.Nil() {
		s.Key = uuid.New()
	}
	return w.write(ctx, s, func(ctx context.Context, tx gorp.Tx) error {
		if err := w.handled.Take(ctx, tx, s, w.named.RenameIfTaken); err != nil {
			return err
		}
		return w.named.Create(ctx, tx, s)
	})
}

// replace gives s the key and the handle of the stored text style id and writes s in
// its place, by the rules of CreateMany. It returns an error wrapping query.ErrNotFound
// when there is none, and one wrapping validate.ErrValidation when a built-in would
// move into a project.
func (w Writer) replace(ctx context.Context, id resource.ID, s *Style) (err error) {
	if s.Key, err = resource.ParseUUIDKey(id); err != nil {
		return err
	}
	return group.SiblingError(w.write(ctx, s, w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Style](s.Key)).
		ChangeErr(func(_ gorp.Context, stored *Style) (*Style, error) {
			s.Handle = stored.Handle
			return s, checkBuiltinMove(*stored, s.Project)
		}).
		Exec))
}

// write checks s, then writes it through store.
func (w Writer) write(
	ctx context.Context,
	s *Style,
	store func(context.Context, gorp.Tx) error,
) error {
	if err := s.Validate(); err != nil {
		return err
	}
	if err := store(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, s.Key, NewCreateAction(CreatePayload{Style: *s}))
	return nil
}

// CreateMany creates the text styles and gives each one with no key a key, stopping at
// the first error. It returns an error wrapping validate.ErrValidation when a text
// style is not valid, a text style with its key exists, or another one has its name in
// its project. The commit broadcasts a create action that holds each stored text style.
func (w Writer) CreateMany(ctx context.Context, styles []Style) error {
	for i := range styles {
		if err := w.create(ctx, &styles[i]); err != nil {
			return err
		}
	}
	return nil
}

// Apply applies the actions to the text style with the given key, and the commit
// broadcasts them. It returns an error wrapping validate.ErrValidation when an action
// is a create, the result fails the checks of CreateMany, or a built-in would move into
// a project, and an error wrapping query.ErrNotFound when no text style has the key.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) error {
	var followed handle.Handle
	if err := w.table.
		NewUpdate().
		Where(gorp.MatchKeys[Key, *Style](key)).
		ChangeErr(func(_ gorp.Context, s *Style) (*Style, error) {
			next, err := Reduce(*s, acts...)
			if err != nil {
				return nil, err
			}
			if followed, err = w.handled.Follow(ctx, w.tx, s, &next); err != nil {
				return nil, err
			}
			if err := next.Validate(); err != nil {
				return nil, err
			}
			if err := checkBuiltinMove(*s, next.Project); err != nil {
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

// checkBuiltinMove returns a validation error when s is a built-in and to is another
// project than its own.
func checkBuiltinMove(s Style, to *project.Key) error {
	if !isBuiltin(s.Key) || lo.FromPtr(to) == lo.FromPtr(s.Project) {
		return nil
	}
	return errors.Wrapf(
		validate.ErrValidation,
		"cannot move built-in text style %s into a project",
		s.Name,
	)
}

// Delete deletes the text styles with the given keys. A key with no text style is not
// an error. It returns an error wrapping validate.ErrValidation for a built-in text
// style, and then deletes none of them.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	return w.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Style](keys...)).
		Guard(func(_ gorp.Context, s *Style) error {
			if isBuiltin(s.Key) {
				return errors.Wrapf(
					validate.ErrValidation,
					"cannot delete built-in text style %s",
					s.Name,
				)
			}
			return nil
		}).
		Exec(ctx, w.tx)
}
