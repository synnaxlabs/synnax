// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package scale

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Writer creates, changes, and deletes scales in a transaction.
type Writer struct {
	tx         gorp.Tx
	table      *gorp.Table[Key, *Scale]
	named      group.NamedTable[Key, *Scale]
	handled    group.HandledTable[Key, *Scale]
	dispatcher actions.Dispatcher[Key, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// WithRenameIfTaken returns a copy of the writer. When rename is true, its creates give
// a free name, such as "PT-104 (1)", to a scale whose name is taken.
func (w Writer) WithRenameIfTaken(rename bool) Writer {
	w.named.RenameIfTaken = rename
	return w
}

// check returns an error wrapping validate.ErrValidation when s breaks its schema, or
// when a date of its calibration is not midnight UTC. It does not round the date,
// because the day of an instant depends on the time zone of the caller.
func check(s Scale) error {
	const msg = "must be midnight UTC of a day, such as 2027-03-03T00:00:00Z"
	v := validate.New()
	v.Exec(s.Validate)
	v.Ternary("calibrated", !isDay(s.Calibrated), msg)
	v.Ternary("due", !isDay(s.Due), msg)
	return v.Error()
}

// isDay reports whether ts is midnight UTC, or nil.
func isDay(ts *telem.TimeStamp) bool {
	return ts == nil || telem.TimeSpan(*ts)%telem.Day == 0
}

func (w Writer) create(ctx context.Context, s *Scale) error {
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

// replace gives s the key and the handle of the stored scale id and writes s in its
// place, by the rules of CreateMany. It returns an error wrapping query.ErrNotFound
// when there is none.
func (w Writer) replace(ctx context.Context, id resource.ID, s *Scale) (err error) {
	if s.Key, err = resource.ParseUUIDKey(id); err != nil {
		return err
	}
	return group.SiblingError(w.write(ctx, s, w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Scale](s.Key)).
		Change(func(_ gorp.Context, stored *Scale) *Scale {
			s.Handle = stored.Handle
			return s
		}).
		Exec))
}

// write checks s, then writes it through store.
func (w Writer) write(
	ctx context.Context,
	s *Scale,
	store func(context.Context, gorp.Tx) error,
) error {
	if err := check(*s); err != nil {
		return err
	}
	if err := store(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, s.Key, NewCreateAction(CreatePayload{Scale: *s}))
	return nil
}

// CreateMany creates the scales and gives each one with no key a key, stopping at the
// first error. It returns an error wrapping validate.ErrValidation when a scale is not
// valid, a scale with its key exists, or another one has its name in its project. The
// commit broadcasts a create action that holds each stored scale.
func (w Writer) CreateMany(ctx context.Context, scales []Scale) error {
	for i := range scales {
		if err := w.create(ctx, &scales[i]); err != nil {
			return err
		}
	}
	return nil
}

// Apply applies the actions to the scale with the given key, and the commit broadcasts
// them. It returns an error wrapping validate.ErrValidation when an action is a create
// or the result fails the checks of CreateMany, and one wrapping query.ErrNotFound when
// no scale has the key.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) error {
	var followed handle.Handle
	if err := w.table.
		NewUpdate().
		Where(gorp.MatchKeys[Key, *Scale](key)).
		ChangeErr(func(_ gorp.Context, s *Scale) (*Scale, error) {
			next, err := Reduce(*s, acts...)
			if err != nil {
				return nil, err
			}
			if followed, err = w.handled.Follow(ctx, w.tx, s, &next); err != nil {
				return nil, err
			}
			if err := check(next); err != nil {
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

// Delete deletes the scales with the given keys. A key with no scale is not an error.
// It returns an error wrapping validate.ErrValidation for a scale that a record uses,
// and then deletes none of them.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	return w.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Scale](keys...)).
		Exec(ctx, w.tx)
}
