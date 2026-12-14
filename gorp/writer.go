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
	"reflect"

	"github.com/synnaxlabs/gorp/internal/key"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
)

// Writer wraps a key-value writer to provide a strongly typed interface for writing
// entries to the DB. Writer is NOT safe for concurrent use.
type Writer[K Key, E Entry[K]] struct {
	// tx is the underlying transaction this Writer writes through.
	tx Tx
	// keyCodec encodes K to prefixed pebble keys.
	keyCodec key.Codec[K]
	// indexes is the set of secondary indexes that receive staged
	// mutations for each Set / Delete call. Nil means no per-write index
	// staging.
	indexes []Index[K, E]
	// table checks the references of each entry Set writes. Nil means no checks.
	table *Table[K, E]
	// uniques are the unique indexes whose values Set checks.
	uniques []checkedIndex[K, E]
	// tableName names the table of each record in the change list of tx.
	tableName string
	// references are the references whose links the change list of tx records.
	references []Reference[K, E]
	// derived is true when the writes of the Writer are cascades, detaches, or
	// retargets.
	derived bool
	// relationsDeferred is true when Set leaves the unique and acyclic checks of its
	// references to the caller, which runs them once a batch of writes is in.
	relationsDeferred bool
	// exclusive is true when Set refuses an entry whose key exists.
	exclusive bool
	// err is returned by every write. It is set when an open table under the prefix of
	// the Writer holds the other form of E: a pointer for a value E, or the reverse.
	err error
}

// WrapWriter wraps the given Tx to provide a strongly typed Writer that checks no
// references. The Writer keeps the indexes of each open Table of E on the DB of tx
// current, and records its writes under the name of the table of E, with the links of
// the references of each open Table of E. It skips unique checks, so only a migration
// may write through it to a table with a unique index.
func WrapWriter[K Key, E Entry[K]](tx Tx) *Writer[K, E] {
	w := wrapWriter[K, E](tx, "", nil, nil)
	return &w
}

// wrapWriter constructs a Writer that records writes under the table named name,
// encodes keys under prefix, and stages each Set / Delete against indexes. An empty
// name falls back to the name of the table that stores under prefix. A nil prefix falls
// back to the prefix of E's table. Nil indexes fall back to the indexes and the
// references of the open tables of E. It returns a value so that the Writer of a query
// stays off the heap.
func wrapWriter[K Key, E Entry[K]](
	tx Tx,
	name string,
	prefix []byte,
	indexes []Index[K, E],
) Writer[K, E] {
	if prefix == nil {
		prefix = key.Prefix[E]()
	}
	if name == "" {
		name = tableName[E](tx, prefix)
	}
	w := Writer[K, E]{
		tx:        tx,
		keyCodec:  key.NewCodec[K](prefix),
		indexes:   indexes,
		tableName: name,
	}
	if indexes == nil {
		w.indexes, w.references, w.err = openTables[K, E](tx, prefix)
	}
	return w
}

// tableName returns the name of the table that stores under prefix: the name of the
// registered table that does, or else the type name of E, which an unregistered table
// takes.
func tableName[E any](tx Tx, prefix []byte) string {
	if db := txDB(tx); db != nil {
		if name, ok := db.registry.tableName(prefix); ok {
			return name
		}
	}
	return types.Name[E]()
}

// Set writes the provided entries to the DB. When the Writer wraps a DB, Set writes all
// of them in one transaction.
func (w *Writer[K, E]) Set(ctx context.Context, entries ...E) error {
	if w.err != nil {
		return w.err
	}
	return inTx(ctx, w.tx, func(tx Tx) error {
		bound := w.bind(tx)
		for i, entry := range entries {
			if err := bound.setAt(ctx, i, entry); err != nil {
				return err
			}
		}
		return nil
	})
}

// setEntry is Set for one entry, with no slice to hold it.
func (w *Writer[K, E]) setEntry(ctx context.Context, entry E) error {
	if w.err != nil {
		return w.err
	}
	return inTx(ctx, w.tx, func(tx Tx) error {
		bound := w.bind(tx)
		return bound.setAt(ctx, 0, entry)
	})
}

// setAt writes entry, the entry at index i of a write, and returns a validation error
// that names i when entry is a nil pointer.
func (w *Writer[K, E]) setAt(ctx context.Context, i int, entry E) error {
	if isPointer[E]() && isNil(entry) {
		return errors.Wrapf(
			validate.ErrValidation,
			"[gorp] - %s entry %d is nil",
			w.tableName,
			i,
		)
	}
	return w.set(ctx, entry)
}

// Delete deletes the provided keys from the DB. When the Writer wraps a DB, Delete
// deletes all of them in one transaction.
func (w *Writer[K, E]) Delete(ctx context.Context, keys ...K) error {
	if w.err != nil {
		return w.err
	}
	return inTx(ctx, w.tx, func(tx Tx) error {
		bound := w.bind(tx)
		for _, key := range keys {
			if err := bound.delete(ctx, key, nil); err != nil {
				return err
			}
		}
		return nil
	})
}

// deleteEntries deletes entries, the values that a delete read in the transaction that
// w wraps, without reading them again.
func (w *Writer[K, E]) deleteEntries(ctx context.Context, entries []E) error {
	if w.err != nil {
		return w.err
	}
	for i := range entries {
		if err := w.delete(ctx, entries[i].GorpKey(), &entries[i]); err != nil {
			return err
		}
	}
	return nil
}

// openTables returns the indexes and the references of the open tables of E on the DB
// of tx that store under prefix. It returns an error when an open table under prefix
// holds a pointer to E, or E is a pointer to the entries of an open table under prefix,
// since a Writer of one form cannot stage changes to the indexes of the other.
func openTables[K Key, E Entry[K]](
	tx Tx,
	prefix []byte,
) ([]Index[K, E], []Reference[K, E], error) {
	db := txDB(tx)
	if db == nil {
		return nil, nil, nil
	}
	var (
		indexes    []Index[K, E]
		references []Reference[K, E]
	)
	for _, t := range db.registry.indexedTables(prefix) {
		if t, ok := t.(*Table[K, E]); ok {
			indexes = append(indexes, t.indexes...)
			references = append(references, t.references...)
			continue
		}
		if t, ok := t.(entryTyped); ok && otherForm[E](t.entryType()) {
			return nil, nil, errors.Newf(
				"[gorp] - cannot write %s entries to the open table of %s entries",
				reflect.TypeFor[E](),
				t.entryType(),
			)
		}
	}
	return indexes, references, nil
}

// entryTyped is a Table that reports the type of its entries.
type entryTyped interface{ entryType() reflect.Type }

// otherForm reports whether typ is a pointer to E, or E is a pointer to typ.
func otherForm[E any](typ reflect.Type) bool {
	e := reflect.TypeFor[E]()
	return typ == reflect.PointerTo(e) || e == reflect.PointerTo(typ)
}

// bind returns a copy of w that writes through tx.
func (w *Writer[K, E]) bind(tx Tx) Writer[K, E] {
	bound := *w
	bound.tx = tx
	return bound
}

// encode encodes the entry that e points to. It passes the codec a pointer for a value
// E, so the entry is not copied to the heap.
func (w *Writer[K, E]) encode(e *E) ([]byte, error) {
	if isPointer[E]() {
		return w.tx.Encode(*e)
	}
	return w.tx.Encode(e)
}

func (w *Writer[K, E]) set(ctx context.Context, entry E) error {
	k := entry.GorpKey()
	encoded := w.keyCodec.Encode(k)
	state := w.tx.txIdentity()
	changes := &state.changes
	s, err := w.find(changes, k, encoded, nil)
	if err != nil {
		return err
	}
	if w.exclusive && changes.present(s) {
		return errors.Wrapf(
			validate.ErrValidation,
			"%s %s already exists",
			w.tableName,
			key.Format(k),
		)
	}
	var current bool
	if w.table != nil {
		current, err = w.table.check(ctx, w.tx, &entry, !w.relationsDeferred)
		if err != nil {
			return err
		}
	}
	for _, u := range w.uniques {
		if err = u.check(ctx, w.tx, &entry); err != nil {
			return err
		}
	}
	data, err := w.encode(&entry)
	if err != nil {
		return err
	}
	if err = w.tx.Set(ctx, encoded, data); err != nil {
		return err
	}
	for _, idx := range w.indexes {
		// The check found the index of each reference current.
		if _, ok := idx.(Reference[K, E]); ok && current {
			continue
		}
		idx.stageSet(w.tx, &entry)
	}
	links, indexed := s.indexedBefore()
	if !current || !indexed {
		links = w.links(k, &entry)
	}
	changes.set(s, data, links, w.derived || state.deriving > 0)
	db := txDB(w.tx)
	if db == nil {
		return nil
	}
	plan := db.registry.watchPlan(w.tableName)
	if plan.refs == nil {
		return nil
	}
	target := Target{Table: w.tableName, Key: key.Format(k)}
	return db.registry.targetSet(ctx, w.tx, plan, target)
}

// delete deletes the record with key k. e is the record as the transaction holds it, or
// nil to read it.
func (w *Writer[K, E]) delete(ctx context.Context, k K, e *E) error {
	encoded := w.keyCodec.Encode(k)
	state := w.tx.txIdentity()
	changes := &state.changes
	s, err := w.find(changes, k, encoded, e)
	if err != nil {
		return err
	}
	if err = w.tx.Delete(ctx, encoded); err != nil {
		return err
	}
	changes.delete(s, w.derived || state.deriving > 0)
	for _, idx := range w.indexes {
		idx.stageDelete(w.tx, k)
	}
	return nil
}

// find returns the slot in changes of a write to the record with key k, which encoded
// stores. e is the record as the transaction holds it, or nil to read it.
func (w *Writer[K, E]) find(
	changes *changeList,
	k K,
	encoded []byte,
	e *E,
) (slot, error) {
	record := NewTarget(w.tableName, k)
	if e != nil {
		return changes.findExisting(
			record,
			func() ([]Link, bool, error) { return w.storedLinks(k, e, nil) },
		)
	}
	return changes.find(
		w.tx,
		record,
		encoded,
		func(stored []byte) ([]Link, bool, error) {
			return w.storedLinks(k, nil, stored)
		},
	)
}

// storedLinks returns the links that the record with key k holds at its first write in
// tx, and whether the index of every reference gave them. It reads them from the index
// of each reference that has loaded, and else from e. When e is nil, it decodes e from
// stored, the encoded record. A record that cannot be decoded fails the write, so that
// no change misses a removed link.
func (w *Writer[K, E]) storedLinks(k K, e *E, stored []byte) ([]Link, bool, error) {
	var (
		links   []Link
		known   bool
		indexed = true
	)
	for _, r := range w.references {
		if links, known = r.indexedLinks(links, w.tx, k); known {
			continue
		}
		indexed = false
		if e == nil {
			e = new(E)
			if err := decode(w.tx, stored, e); err != nil {
				return nil, false, errors.Wrapf(
					err,
					"[gorp] - read the links of %s %s",
					w.tableName,
					FormatKey(k),
				)
			}
		}
		links = r.links(links, e)
	}
	return links, indexed, nil
}

// links returns the links that e, written with key k, holds. It reads them from the
// index of each reference that has loaded, which holds the targets of e once the write
// has staged them.
func (w *Writer[K, E]) links(k K, e *E) []Link {
	var (
		links []Link
		known bool
	)
	for _, r := range w.references {
		if links, known = r.indexedLinks(links, w.tx, k); !known {
			links = r.links(links, e)
		}
	}
	return links
}
