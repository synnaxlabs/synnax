// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package gorp

import (
	"context"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
)

// Update is a query that updates Entries in the DB.
type Update[K Key, E Entry[K]] struct {
	// retrieve is the underlying scan used to resolve entries to update.
	retrieve Retrieve[K, E]
	// changes is the chain of transformations applied to each matched entry before it
	// is written back.
	changes changes[K, E]
	// table is the Table the query writes through. Nil for a query that no Table
	// built.
	table *Table[K, E]
}

// NewUpdate opens a new Update query.
func NewUpdate[K Key, E Entry[K]]() Update[K, E] {
	return Update[K, E]{retrieve: NewRetrieve[K, E]()}
}

// Where adds the provided filter to the query. To update by primary key, compose
// MatchKeys into the filter (e.g. u.Where(MatchKeys(1, 2, 3))).
func (u Update[K, E]) Where(filter Filter[K, E]) Update[K, E] {
	u.retrieve = u.retrieve.Where(filter)
	return u
}

func (u Update[K, E]) Change(f func(Context, E) E) Update[K, E] {
	return u.ChangeErr(func(ctx Context, e E) (E, error) { return f(ctx, e), nil })
}

func (u Update[K, E]) ChangeErr(f func(Context, E) (E, error)) Update[K, E] {
	u.changes = append(u.changes, f)
	return u
}

func (u Update[K, E]) Exec(ctx context.Context, tx Tx) error {
	checkForNilTx("update.Exec", tx)
	return inTx(ctx, tx, func(tx Tx) error { return u.exec(ctx, tx) })
}

func (u Update[K, E]) exec(ctx context.Context, tx Tx) (err error) {
	var entries []E
	r := u.retrieve.Entries(&entries)
	r.entries.owned = true
	if err = r.Exec(ctx, tx); err != nil {
		return err
	}
	if len(u.changes) == 0 {
		return errors.Wrap(
			query.ErrInvalidParameters,
			"[gorp] - update query must specify at least one change function",
		)
	}
	for i, e := range entries {
		if entries[i], err = u.changes.exec(
			newContext(ctx, tx),
			e,
		); err != nil {
			return err
		}
	}
	if u.table != nil {
		w := u.table.writer(tx, checkAll)
		return w.Set(ctx, entries...)
	}
	w := wrapWriter[K, E](tx, "", u.retrieve.keyPrefix, nil)
	return w.Set(ctx, entries...)
}

type changeFunc[K Key, E Entry[K]] = func(Context, E) (E, error)

type changes[K Key, E Entry[K]] []changeFunc[K, E]

func (c changes[K, E]) exec(ctx Context, entry E) (E, error) {
	for _, change := range c {
		var err error
		if entry, err = change(ctx, entry); err != nil {
			var zero E
			return zero, err
		}
	}
	return entry, nil
}
