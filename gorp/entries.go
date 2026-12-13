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
	"reflect"

	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/types"
)

// Key is a unique key for an entry of a particular type.
type Key interface {
	types.Primitive
	comparable
}

// Entry is a go type that can be queried against a DB. All go types must implement the
// Entry interface so that they can be stored. Entry must be serializable by the
// Encodings and decoder provided to the WithCodec option when instantiating a DB.
type Entry[K Key] interface {
	// GorpKey returns a unique key for the entry. gorp.DB will not raise an error if
	// the key is a duplicate. Key must be serializable by encoder and decoder.
	GorpKey() K
}

// Entries is a query option used to bind entities from a retrieve query or
// write values to a create query.
type Entries[K Key, E Entry[K]] struct {
	// entry is set when the client binds a single entry. Mutually
	// exclusive with entries.
	entry *E
	// entries is set when the client binds a slice. Mutually exclusive
	// with entry.
	entries *[]E
	// values is set when BindValues binds a slice of the values that E points to.
	// Mutually exclusive with entry and entries.
	values valueBind[E]
	// value is set when BindValue binds the value that E points to. Mutually exclusive
	// with entry, entries, and values.
	value valueRef[E]
	// changes counts the number of writes applied to the bound
	// entry/entries since the last bind.
	changes int
	// isMultiple is true when the query was bound via bindMultiple.
	isMultiple bool
}

func (e *Entries[K, E]) replace(entries []E) {
	if e.values != nil {
		e.values.replace(entries)
		e.changes += len(entries)
		return
	}
	if e.isMultiple {
		*e.entries = entries
		e.changes += len(entries)
		return
	}
	if len(entries) == 0 {
		return
	}
	switch {
	case e.value != nil:
		e.value.set(entries[0])
	case e.entry != nil:
		*e.entry = entries[0]
	default:
		return
	}
	e.changes++
}

// MapInPlace iterates over all entries in the provided query and applies the given
// function to each entry. If the function returns true, the entry will be replaced
// with the new entry. If the function returns false, the entry will be removed from
// the query. If the function returns an error, the iteration will stop and the error
// will be returned.
func (e *Entries[K, E]) MapInPlace(f func(E) (E, bool, error)) error {
	if e.values != nil {
		n, err := e.values.mapInPlace(f)
		e.changes += n
		return err
	}
	if e.isMultiple {
		nEntries := make([]E, 0, len(*e.entries))
		for _, entry := range *e.entries {
			n, ok, err := f(entry)
			if err != nil {
				return err
			}
			if ok {
				nEntries = append(nEntries, n)
			}
		}
		*e.entries = nEntries
		e.changes += len(nEntries)
		return nil
	}
	if e.value != nil {
		n, ok, err := f(e.value.get())
		if err != nil {
			return err
		}
		if ok {
			e.value.set(n)
		} else {
			e.value = nil
		}
		e.changes++
		return nil
	}
	if e.entry == nil {
		return nil
	}
	n, ok, err := f(*e.entry)
	if err != nil {
		return err
	}
	if ok {
		*e.entry = n
	} else {
		e.entry = nil
	}
	e.changes++
	return nil
}

// All returns a slice of all entries currently bound to the query.
func (e *Entries[K, E]) All() []E {
	if e.values != nil {
		return e.values.all()
	}
	if e.isMultiple {
		if e.entries == nil {
			return nil
		}
		return *e.entries
	}
	if e.value != nil {
		return []E{e.value.get()}
	}
	if e.entry == nil {
		return nil
	}
	return []E{*e.entry}
}

// Bound returns true if entries binding was set on the query.
func (e *Entries[K, E]) Bound() bool {
	if e.isMultiple {
		return e.entries != nil || e.values != nil
	}
	return e.entry != nil || e.value != nil
}

// IsMultiple returns true if multiple entries were bound to the query.
func (e *Entries[K, E]) IsMultiple() bool { return e.isMultiple }

func (e *Entries[K, E]) bindMultiple(entries *[]E) {
	e.entries = entries
	e.entry = nil
	e.values = nil
	e.value = nil
	e.isMultiple = true
	e.changes = 0
}

func (e *Entries[K, E]) bindSingle(entry *E) {
	e.entry = entry
	e.entries = nil
	e.values = nil
	e.value = nil
	e.isMultiple = false
	e.changes = 0
}

func (e *Entries[K, E]) bindValues(values valueBind[E]) {
	e.values = values
	e.entry = nil
	e.entries = nil
	e.value = nil
	e.isMultiple = true
	e.changes = 0
}

func (e *Entries[K, E]) bindValue(value valueRef[E]) {
	e.value = value
	e.entry = nil
	e.entries = nil
	e.values = nil
	e.isMultiple = false
	e.changes = 0
}

func (e *Entries[K, E]) ensureCap(n int) {
	if e.values != nil {
		e.values.reset(n)
		return
	}
	if e.isMultiple && e.entries != nil {
		resetIn(e.entries, n)
	}
}

// isPointer reports whether E is a pointer type.
func isPointer[E any]() bool { return reflect.TypeFor[E]().Kind() == reflect.Pointer }

// isNil reports whether e, of a pointer type E, is nil.
func isNil[E any](e E) bool {
	var zero E
	return any(e) == any(zero)
}

// decode decodes data into e. For a pointer E, it decodes into a new value and points e
// at it, so the result of an earlier decode does not change.
func decode[E any](d encoding.Decoder, data []byte, e *E) error {
	if !isPointer[E]() {
		return d.Decode(data, e)
	}
	return decodePointer(d, data, e)
}

// decodePointer is decode for a pointer E.
func decodePointer[E any](d encoding.Decoder, data []byte, e *E) error {
	v := reflect.New(reflect.TypeFor[E]().Elem())
	if err := d.Decode(data, v.Interface()); err != nil {
		return err
	}
	reflect.ValueOf(e).Elem().Set(v)
	return nil
}
