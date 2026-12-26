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
	"fmt"
)

// Create is a query that creates Entries in the DB.
type Create[K Key, E Entry[K]] struct {
	// entries is the bound slice, or nil.
	entries *[]E
	// entry is the bound entry when single is true.
	entry E
	// single is true when Entry bound the query to one entry.
	single bool
	// keyPrefix is the Gorp key prefix for entry type E.
	keyPrefix []byte
	// table is the Table the query writes through. Nil for a query that no Table
	// built.
	table *Table[K, E]
	// exclusive is true when Exec refuses an entry whose key exists.
	exclusive bool
	// nilEntries is true when Entries bound a nil slice.
	nilEntries bool
}

// NewCreate opens a new Create query. A query that no Table built skips unique checks,
// so only a migration may write through it to a table with a unique index.
func NewCreate[K Key, E Entry[K]]() Create[K, E] {
	return Create[K, E]{}
}

// Entries sets the Entries to write to the DB. Exec fails when entries is nil.
func (c Create[K, E]) Entries(entries *[]E) Create[K, E] {
	c.entries, c.single = entries, false
	var zero E
	c.entry = zero
	c.nilEntries = entries == nil
	return c
}

// Entry sets the entry to write to the DB.
func (c Create[K, E]) Entry(entry E) Create[K, E] {
	c.entry, c.single, c.entries = entry, true, nil
	c.nilEntries = false
	return c
}

// ExistsError is the cause of the error of an exclusive Create whose key exists.
type ExistsError struct {
	// Holder is the entry that holds the key.
	Holder Target
	// Index is the position of the refused entry in the Create.
	Index int
}

// Error implements error.
func (e ExistsError) Error() string {
	return fmt.Sprintf("%s %s already exists", e.Holder.Table, e.Holder.Key)
}

// Exclusive makes Exec refuse an entry whose key exists in the transaction, including
// one that an earlier write in the transaction created.
func (c Create[K, E]) Exclusive() Create[K, E] {
	c.exclusive = true
	return c
}

// Exec executes the query against the provided transaction. It returns any errors
// encountered during execution. An exclusive query returns a validation error that
// names the table and the key of an entry that exists, and errors.As finds an
// ExistsError in it. A query that Entries bound to a nil slice returns an error
// wrapping validate.ErrValidation.
func (c Create[K, E]) Exec(ctx context.Context, tx Tx) error {
	checkForNilTx("Create.Exec", tx)
	if c.nilEntries {
		return errNilEntries[E]()
	}
	var w Writer[K, E]
	if c.table != nil {
		w = c.table.writer(tx, checkAll)
	} else {
		w = wrapWriter[K, E](tx, "", c.keyPrefix, nil)
	}
	w.exclusive = c.exclusive
	if c.single {
		return w.setEntry(ctx, c.entry)
	}
	if c.entries == nil {
		return w.Set(ctx)
	}
	return w.Set(ctx, *c.entries...)
}
