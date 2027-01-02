// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package icd

import (
	"context"
	"strconv"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/validate"
)

// Writer creates, updates, and deletes ICDs within a transaction.
type Writer struct {
	tx         gorp.Tx
	table      *gorp.Table[Key, *ICD]
	named      group.NamedTable[Key, *ICD]
	handled    group.HandledTable[Key, *ICD]
	dispatcher actions.Dispatcher[Key, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// WithRenameIfTaken returns a copy of the writer. When rename is true, its creates give
// a free name, such as "Overview (1)", to an ICD whose name is taken.
func (w Writer) WithRenameIfTaken(rename bool) Writer {
	w.named.RenameIfTaken = rename
	return w
}

// Create creates the ICD. Create assigns keys to the ICD, its messages, and their
// fields where absent. It returns a validation error when an ICD with its key exists or
// another one has its name in its project, and a path-scoped validation error when the
// ICD breaks a rule of its schema. Problems that Check finds do not stop the save.
// Create attaches a create action that carries the stored ICD to the transaction, so
// its commit broadcasts the action.
func (w Writer) Create(ctx context.Context, ic *ICD) error {
	if ic.Key == uuid.Nil() {
		ic.Key = uuid.New()
	}
	return w.write(ctx, ic, func(ctx context.Context, tx gorp.Tx) error {
		if err := w.handled.Take(ctx, tx, ic, w.named.RenameIfTaken); err != nil {
			return err
		}
		return w.named.Create(ctx, tx, ic)
	})
}

// replace gives ic the key, the project, and the handle of the stored ICD id and writes
// ic in its place, by the rules of Create. It returns an error wrapping
// query.ErrNotFound when there is none.
func (w Writer) replace(ctx context.Context, id resource.ID, ic *ICD) (err error) {
	if ic.Key, err = resource.ParseUUIDKey(id); err != nil {
		return err
	}
	return group.SiblingError(w.write(ctx, ic, w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *ICD](ic.Key)).
		Change(func(_ gorp.Context, stored *ICD) *ICD {
			ic.Handle = stored.Handle
			ic.Project = stored.Project
			return ic
		}).
		Exec))
}

// write gives a key to each part of ic that has none, then checks ic and writes it
// through store.
func (w Writer) write(
	ctx context.Context,
	ic *ICD,
	store func(context.Context, gorp.Tx) error,
) error {
	assignKeys(ic)
	if err := ic.Validate(); err != nil {
		return err
	}
	if err := store(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, ic.Key, NewCreateAction(CreatePayload{ICD: *ic}))
	return nil
}

// CreateMany creates each of the given ICDs as Create does.
func (w Writer) CreateMany(ctx context.Context, ics *[]ICD) error {
	for i := range *ics {
		if err := w.Create(ctx, &(*ics)[i]); err != nil {
			return err
		}
	}
	return nil
}

// Import replaces the messages of the ICD with the given key by those parsed from data
// in the given format. An imported message keeps the key of the message with its name,
// and each of its fields keeps the key of that message's field with its name. Problems
// that Check finds do not stop the import. Import attaches a create action that carries
// the stored ICD to the transaction and returns the ICD. It returns a validation error
// when data does not parse, a path-scoped validation error when the result breaks a
// rule of the ICD's schema, and an error wrapping query.ErrNotFound when no ICD has the
// key.
func (w Writer) Import(
	ctx context.Context,
	key Key,
	format ImportFormat,
	data []byte,
) (ICD, error) {
	messages, err := parse(format, data)
	if err != nil {
		return ICD{}, err
	}
	var ic ICD
	if err := w.table.
		NewUpdate().
		Where(gorp.MatchKeys[Key, *ICD](key)).
		ChangeErr(func(_ gorp.Context, existing *ICD) (*ICD, error) {
			ic = merge(*existing, messages)
			assignKeys(&ic)
			if err := ic.Validate(); err != nil {
				return nil, err
			}
			return &ic, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return ICD{}, err
	}
	w.dispatcher.Attach(w.tx, key, NewCreateAction(CreatePayload{ICD: ic}))
	return ic, nil
}

// ImportNew creates, as Create does, an ICD with the given key and name that holds the
// messages parsed from data in the given format, and returns it. Problems that Check
// finds do not stop the import. It returns a validation error when data does not parse,
// and the errors of Create.
func (w Writer) ImportNew(
	ctx context.Context,
	key Key,
	name string,
	format ImportFormat,
	data []byte,
) (ICD, error) {
	messages, err := parse(format, data)
	if err != nil {
		return ICD{}, err
	}
	ic := ICD{Key: key, Name: name, Messages: messages}
	if err := w.Create(ctx, &ic); err != nil {
		return ICD{}, err
	}
	return ic, nil
}

// Delete deletes the ICDs with the given keys. Delete is idempotent.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	return w.table.NewDelete().
		Where(gorp.MatchKeys[Key, *ICD](keys...)).
		Exec(ctx, w.tx)
}

// Apply applies the actions to the ICD with the given key, stores the result, and
// attaches the actions to the transaction, so its commit broadcasts them. Problems that
// Check finds do not stop it. It returns an error wrapping validate.ErrValidation when
// an action is a create or the ICD cannot hold its value, a path-scoped validation
// error when the result breaks a rule of the ICD's schema or has a message or field
// with no key, and an error wrapping query.ErrNotFound when no ICD has the key.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) error {
	var followed handle.Handle
	if err := w.table.
		NewUpdate().
		Where(gorp.MatchKeys[Key, *ICD](key)).
		ChangeErr(func(_ gorp.Context, ic *ICD) (*ICD, error) {
			next, err := Reduce(*ic, acts...)
			if err != nil {
				return nil, err
			}
			if followed, err = w.handled.Follow(ctx, w.tx, ic, &next); err != nil {
				return nil, err
			}
			if err := next.Validate(); err != nil {
				return nil, err
			}
			return &next, requireKeys(next)
		}).
		Exec(ctx, w.tx); err != nil {
		return group.SiblingError(err)
	}
	w.dispatcher.Attach(w.tx, key, acts...)
	group.AttachFollowed(w.dispatcher, w.tx, key, followed, NewSetAction)
	return nil
}

// requireKeys returns a path-scoped validation error for each message, field, and HTTP
// parameter of ic with no key. Apply cannot assign keys, as the actions it broadcasts
// would not carry them.
func requireKeys(ic ICD) error {
	v := validate.New()
	for i, m := range ic.Messages {
		path := "messages." + strconv.Itoa(i)
		v.Ternary(path+".key", m.Key == uuid.Nil(), "required")
		for j, b := range m.Payload.FieldBases() {
			fieldPath := path + ".payload.fields." + strconv.Itoa(j) + ".key"
			v.Ternary(fieldPath, b.Key == uuid.Nil(), "required")
		}
		if m.HTTP == nil {
			continue
		}
		for j, p := range m.HTTP.Parameters {
			paramPath := path + ".http.parameters." + strconv.Itoa(j) + ".key"
			v.Ternary(paramPath, p.Key == uuid.Nil(), "required")
		}
	}
	return v.Error()
}

// assignKeys gives a new key to every message, field, and HTTP parameter that has none.
// It skips text fields with no encoding and JSON fields with no type, which Check
// rejects.
func assignKeys(ic *ICD) {
	for i := range ic.Messages {
		m := &ic.Messages[i]
		if m.Key == uuid.Nil() {
			m.Key = uuid.New()
		}
		m.Payload.UpdateFieldBases(func(fb *BaseField) {
			if fb.Key == uuid.Nil() {
				fb.Key = uuid.New()
			}
		})
		if m.HTTP == nil {
			continue
		}
		for j := range m.HTTP.Parameters {
			if p := &m.HTTP.Parameters[j]; p.Key == uuid.Nil() {
				p.Key = uuid.New()
			}
		}
	}
}
