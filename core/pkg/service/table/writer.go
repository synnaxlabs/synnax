// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package table

import (
	"context"
	"slices"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// Writer is used to create, update, and delete tables within Synnax. The writer
// executes all operations within the transaction provided to the Service.NewWriter
// method.
type Writer struct {
	tx         gorp.Tx
	tbl        *gorp.Table[Key, *Table]
	named      group.NamedTable[Key, *Table]
	handled    group.HandledTable[Key, *Table]
	dispatcher actions.Dispatcher[Key, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// WithRenameIfTaken returns a copy of the writer. When rename is true, its creates give
// a free name, such as "Overview (1)", to a table whose name is taken.
func (w Writer) WithRenameIfTaken(rename bool) Writer {
	w.named.RenameIfTaken = rename
	return w
}

// Create creates the given table, assigning a new key when t.Key is zero. The table
// must belong to a project. A table in a group belongs to the project that holds the
// group. Create returns an error wrapping validate.ErrValidation when a table with
// t.Key exists, or another one has its name in its group or project.
func (w Writer) Create(ctx context.Context, t *Table) error {
	if t.Key == uuid.Nil() {
		t.Key = uuid.New()
	}
	return w.write(ctx, t, func(ctx context.Context, tx gorp.Tx) error {
		if err := w.handled.Take(ctx, tx, t, w.named.RenameIfTaken); err != nil {
			return err
		}
		return w.named.Create(ctx, tx, t)
	})
}

// replace gives t the key and the handle of the stored table id and writes t in its
// place, by the rules of Create. It returns an error wrapping query.ErrNotFound when
// there is none.
func (w Writer) replace(ctx context.Context, id resource.ID, t *Table) (err error) {
	if t.Key, err = resource.ParseUUIDKey(id); err != nil {
		return err
	}
	return group.SiblingError(w.write(ctx, t, w.tbl.NewUpdate().
		Where(gorp.MatchKeys[Key, *Table](t.Key)).
		Change(func(_ gorp.Context, stored *Table) *Table {
			t.Handle = stored.Handle
			return t
		}).
		Exec))
}

// write fills in and checks t, then writes it through store.
func (w Writer) write(
	ctx context.Context,
	t *Table,
	store func(context.Context, gorp.Tx) error,
) error {
	if t.Group != nil {
		proj, err := project.GroupProject(ctx, w.tx, t.Group, resource.TypeTable)
		if err != nil {
			return err
		}
		t.Project = proj
	}
	if err := t.Validate(); err != nil {
		return err
	}
	if err := project.CheckMember(t.Project); err != nil {
		return err
	}
	if err := validateUniqueKeys(*t); err != nil {
		return err
	}
	if err := validateRowLengths(*t); err != nil {
		return err
	}
	if err := store(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Attach(
		w.tx,
		t.Key,
		NewCreateAction(CreatePayload{Table: *t}),
	)
	return nil
}

// setProject moves the tables with keys that are not in the project p into p, and
// attaches a set project action for each one.
func (w Writer) setProject(ctx context.Context, p project.Key, keys ...Key) error {
	var moved []Key
	if err := w.tbl.NewUpdate().
		Where(gorp.And(
			gorp.MatchKeys[Key, *Table](keys...),
			gorp.Match(func(_ gorp.Context, e *Table) (bool, error) {
				return e.Project == nil || *e.Project != p, nil
			}),
		)).
		Change(func(_ gorp.Context, e *Table) *Table {
			moved = append(moved, e.Key)
			e.Project = &p
			return e
		}).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	for _, k := range moved {
		w.dispatcher.Attach(
			w.tx,
			k,
			NewSetAction(SetPayload{Path: []string{"project"}, Value: p}),
		)
	}
	return nil
}

// CreateMany creates the given tables. It returns an error wrapping
// validate.ErrValidation when a table with one of their keys exists.
func (w Writer) CreateMany(ctx context.Context, tables *[]Table) error {
	for i := range *tables {
		if err := w.Create(ctx, &(*tables)[i]); err != nil {
			return err
		}
	}
	return nil
}

// Delete deletes the tables with the given keys.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	return w.tbl.NewDelete().
		Where(gorp.MatchKeys[Key, *Table](keys...)).Exec(ctx, w.tx)
}

func validateUniqueKeys(t Table) error {
	if k, ok := duplicateKey(t.Rows, func(r Row) string { return r.Key }); ok {
		return errors.Wrapf(validate.ErrValidation, "duplicate row key %q", k)
	}
	if k, ok := duplicateKey(t.Columns, func(c Column) string { return c.Key }); ok {
		return errors.Wrapf(validate.ErrValidation, "duplicate column key %q", k)
	}
	var cells []Cell
	for _, r := range t.Rows {
		cells = append(cells, r.Cells...)
	}
	if k, ok := duplicateKey(cells, func(c Cell) string { return c.Key }); ok {
		return errors.Wrapf(validate.ErrValidation, "duplicate cell key %q", k)
	}
	return nil
}

// validateRowLengths returns a validation error unless every row holds one cell per
// column, since a cell's column is its index in the row.
func validateRowLengths(t Table) error {
	for _, r := range t.Rows {
		if len(r.Cells) != len(t.Columns) {
			return errors.Wrapf(
				validate.ErrValidation,
				"row %q holds %d cells, but the table has %d columns",
				r.Key,
				len(r.Cells),
				len(t.Columns),
			)
		}
	}
	return nil
}

func duplicateKey[T any](items []T, keyOf func(T) string) (string, bool) {
	seen := make(set.Set[string], len(items))
	for _, item := range items {
		k := keyOf(item)
		if seen.Contains(k) {
			return k, true
		}
		seen.Add(k)
	}
	return "", false
}

// Apply applies a sequence of actions to the table with the given key and attaches them
// to the transaction of w, so its commit broadcasts them with the dispatch key of w. A
// move into a group also moves the table into the project that holds the group, and a
// move into another project moves it out of its group. Apply attaches the actions of
// each such move after acts and returns them. It returns a validation error, and stores
// nothing, if the actions leave the table invalid.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) ([]Action, error) {
	var (
		added    []Action
		followed handle.Handle
	)
	if err := w.tbl.NewUpdate().Where(gorp.MatchKeys[Key, *Table](key)).
		ChangeErr(func(_ gorp.Context, prev *Table) (*Table, error) {
			next, err := reduceBatch(*prev, acts...)
			if err != nil {
				return nil, err
			}
			if followed, err = w.handled.Follow(ctx, w.tx, prev, &next); err != nil {
				return nil, err
			}
			var placed project.Placement
			if placed, added, err = project.Place(
				ctx,
				w.tx,
				resource.TypeTable,
				project.Placement{Group: prev.Group, Project: prev.Project},
				project.Placement{Group: next.Group, Project: next.Project},
				newSetAction,
				newRemoveAction,
			); err != nil {
				return nil, err
			}
			next.Group, next.Project = placed.Group, placed.Project
			if err := next.Validate(); err != nil {
				return nil, err
			}
			if err := validateUniqueKeys(next); err != nil {
				return nil, err
			}
			return &next, project.CheckMember(next.Project)
		}).Exec(ctx, w.tx); err != nil {
		return nil, group.SiblingError(err)
	}
	group.AttachFollowed(w.dispatcher, w.tx, key, followed, NewSetAction)
	w.dispatcher.Attach(w.tx, key, slices.Concat(acts, added)...)
	return added, nil
}
