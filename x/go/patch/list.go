// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package patch

import (
	"encoding/json/v2"
	"fmt"
	"slices"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// Entry is a pointer to a list entry that paths name by its key.
type Entry[T any] interface {
	*T
	// Patch applies the path action at c, which is not done, to the entry.
	Patch(c Cursor) error
	// PatchKey returns the key that paths name the entry by.
	PatchKey() string
}

// List applies the action at c to a list of entries that paths name by key. It copies
// the list before it changes, and does nothing when the path goes through a missing
// entry.
func List[T any, P Entry[T]](dst *[]T, c Cursor) error {
	if c.Done() {
		switch c.kind {
		case kindInsert:
			return insertEntry[T, P](dst, c)
		case kindMove:
			return moveEntry[T, P](dst, c)
		case kindSet, kindRemove:
			return whole(dst, c)
		default:
			panic(fmt.Sprintf("patch: invalid action kind %d", c.kind))
		}
	}
	key := c.Segment()
	next := c.Next()
	if next.Done() && c.kind == kindInsert {
		return c.notList()
	}
	list := *dst
	i := entryAt[T, P](list, key)
	if i < 0 {
		return c.missing()
	}
	if next.Done() {
		switch c.kind {
		case kindSet:
			return setEntry(dst, i, key, c)
		case kindRemove:
			return removeEntry[T, P](dst, key, c)
		case kindInsert, kindMove:
			return c.notList()
		default:
			panic(fmt.Sprintf("patch: invalid action kind %d", c.kind))
		}
	}
	entries := make([]T, len(list))
	copy(entries, list)
	if err := P(&entries[i]).Patch(next); err != nil {
		return err
	}
	*dst = entries
	return nil
}

// EntryFields applies the action at c to a field of one entry of a list whose entries
// take path actions only through their fields. It returns an error wrapping
// validate.ErrValidation for a path that ends at the list or at an entry.
func EntryFields[T any, P Entry[T]](dst *[]T, c Cursor) error {
	if c.Done() || c.Next().Done() {
		return errors.Wrapf(
			validate.ErrValidation,
			"%s: the path must go into an editable field of one entry",
			format(c.path),
		)
	}
	return List[T, P](dst, c)
}

// setEntry replaces the entry at index i, whose key is key.
func setEntry[T any](dst *[]T, i int, key string, c Cursor) error {
	if err := c.unguarded(); err != nil {
		return err
	}
	if keyOf(c.value) != key {
		return errors.Wrapf(
			validate.ErrValidation,
			"%s: the entry must have the key %s",
			format(c.path),
			key,
		)
	}
	list := *dst
	entries := make([]T, len(list))
	copy(entries, list)
	if err := decode(&entries[i], c); err != nil {
		return err
	}
	*dst = entries
	return nil
}

// removeEntry removes every entry with the key.
func removeEntry[T any, P Entry[T]](dst *[]T, key string, c Cursor) error {
	if err := c.unguarded(); err != nil {
		return err
	}
	list := *dst
	entries := make([]T, 0, len(list)-1)
	for i := range list {
		if P(&list[i]).PatchKey() != key {
			entries = append(entries, list[i])
		}
	}
	*dst = entries
	return nil
}

// insertEntry inserts the action's value into the list. When an entry has its key, it
// does nothing if the entry equals the decoded value, and fails if it does not.
func insertEntry[T any, P Entry[T]](dst *[]T, c Cursor) error {
	if err := c.unguarded(); err != nil {
		return err
	}
	key, err := c.entryKey()
	if err != nil {
		return err
	}
	list := *dst
	if i := entryAt[T, P](list, key); i >= 0 {
		return heldEntry(&list[i], key, c)
	}
	at := entryPosition[T, P](list, c.after)
	entries := make([]T, len(list)+1)
	copy(entries, list[:at])
	copy(entries[at+1:], list[at:])
	if err := decode(&entries[at], c); err != nil {
		return err
	}
	*dst = entries
	return nil
}

// heldEntry returns nil when held equals the decoded value of the insert at c, and an
// error wrapping validate.ErrValidation when it does not. They compare in canonical
// JSON form after the decode, so member order and filled defaults do not count.
func heldEntry[T any](held *T, key string, c Cursor) error {
	if c.filled != nil {
		// The document does not change, so it still matches the JSON form.
		c.filled = new(bool)
	}
	var next T
	if err := decode(&next, c); err != nil {
		return err
	}
	b, err := json.Marshal(next)
	if err == nil && sameJSON(*held, b) {
		return nil
	}
	return conflict(c.path, key)
}

// moveEntry moves the entry with the action's key after the entry that it names.
func moveEntry[T any, P Entry[T]](dst *[]T, c Cursor) error {
	list := *dst
	i := entryAt[T, P](list, c.key)
	if i < 0 || (c.after != nil && *c.after == c.key) {
		return nil
	}
	if err := c.unguarded(); err != nil {
		return err
	}
	rest := make([]T, 0, len(list))
	rest = append(rest, list[:i]...)
	rest = append(rest, list[i+1:]...)
	at := entryPosition[T, P](rest, c.after)
	rest = append(rest[:at+1], rest[at:]...)
	rest[at] = list[i]
	*dst = rest
	return nil
}

// entryAt returns the index of the first entry with the key, or -1.
func entryAt[T any, P Entry[T]](list []T, key string) int {
	for i := range list {
		if P(&list[i]).PatchKey() == key {
			return i
		}
	}
	return -1
}

// entryPosition returns the index after the entry with the key after, the first index
// when after is nil, and the end of the list when no entry has the key.
func entryPosition[T any, P Entry[T]](list []T, after *string) int {
	if after == nil {
		return 0
	}
	if i := entryAt[T, P](list, *after); i >= 0 {
		return i + 1
	}
	return len(list)
}

// Values applies the action at c to a list of values whose JSON form is a string. Paths
// name an entry by that string, so an insert or a remove of one value leaves a
// concurrent insert or remove of another value in place. It copies the list before it
// changes.
func Values[T any](dst *[]T, c Cursor) error {
	keys, err := valueKeys(*dst, c)
	if err != nil {
		return err
	}
	if c.Done() {
		switch c.kind {
		case kindInsert:
			return insertValue(dst, keys, c)
		case kindMove:
			return moveValue(dst, keys, c)
		case kindSet, kindRemove:
			return whole(dst, c)
		default:
			panic(fmt.Sprintf("patch: invalid action kind %d", c.kind))
		}
	}
	key := c.Segment()
	i := slices.Index(keys, key)
	if !c.Next().Done() {
		if i < 0 {
			return c.missing()
		}
		return notContainer(c.path[:c.depth+1])
	}
	if c.kind == kindInsert || c.kind == kindMove {
		return c.notList()
	}
	if i < 0 {
		return nil
	}
	if err = c.unguarded(); err != nil {
		return err
	}
	if c.kind == kindRemove {
		entries := make([]T, 0, len(keys)-1)
		for j, k := range keys {
			if k != key {
				entries = append(entries, (*dst)[j])
			}
		}
		*dst = entries
		return nil
	}
	value, err := decodeValue[T](c)
	if err != nil {
		return err
	}
	if value.key != key {
		return errors.Wrapf(
			validate.ErrValidation,
			"%s: the entry must have the key %s",
			format(c.path),
			key,
		)
	}
	entries := slices.Clone(*dst)
	entries[i] = value.v
	*dst = entries
	return nil
}

type keyedValue[T any] struct {
	v   T
	key string
}

// insertValue inserts the action's value into the list, unless an entry has its key.
func insertValue[T any](dst *[]T, keys []string, c Cursor) error {
	if err := c.unguarded(); err != nil {
		return err
	}
	value, err := decodeValue[T](c)
	if err != nil {
		return err
	}
	if slices.Contains(keys, value.key) {
		return nil
	}
	*dst = slices.Insert(slices.Clone(*dst), valuePosition(keys, c.after), value.v)
	return nil
}

// moveValue moves the entry with the action's key after the entry that it names.
func moveValue[T any](dst *[]T, keys []string, c Cursor) error {
	i := slices.Index(keys, c.key)
	if i < 0 || (c.after != nil && *c.after == c.key) {
		return nil
	}
	if err := c.unguarded(); err != nil {
		return err
	}
	list := *dst
	entry := list[i]
	rest := slices.Delete(slices.Clone(list), i, i+1)
	at := valuePosition(slices.Delete(slices.Clone(keys), i, i+1), c.after)
	*dst = slices.Insert(rest, at, entry)
	return nil
}

// decodeValue decodes the action's value and returns it with its key, the string that
// its JSON form holds. The value must be a non-empty string in the form that the entry
// encodes to, as the JSON form compares the string itself.
func decodeValue[T any](c Cursor) (keyedValue[T], error) {
	raw, ok := c.value.(string)
	if !ok || raw == "" {
		return keyedValue[T]{}, noKey(c.path)
	}
	var v T
	if err := decode(&v, c); err != nil {
		return keyedValue[T]{}, err
	}
	keys, err := valueKeys([]T{v}, c)
	if err != nil {
		return keyedValue[T]{}, err
	}
	if keys[0] != raw {
		return keyedValue[T]{}, errors.Wrapf(
			validate.ErrValidation,
			"%s: the entry must be written as %s",
			format(c.path),
			keys[0],
		)
	}
	return keyedValue[T]{v: v, key: raw}, nil
}

// valueKeys returns the key of each entry: the string that its JSON form holds.
func valueKeys[T any](list []T, c Cursor) ([]string, error) {
	keys := make([]string, len(list))
	for i := range list {
		b, err := json.Marshal(list[i])
		if err == nil {
			err = json.Unmarshal(b, &keys[i])
		}
		if err != nil {
			return nil, errors.Wrapf(
				validate.ErrValidation,
				"%s: an entry does not encode as a string: %s",
				format(c.path[:c.depth]),
				err,
			)
		}
	}
	return keys, nil
}

// valuePosition returns the index after the key after, the first index when after is
// nil, and the end of the list when no entry has the key.
func valuePosition(keys []string, after *string) int {
	if after == nil {
		return 0
	}
	if i := slices.Index(keys, *after); i >= 0 {
		return i + 1
	}
	return len(keys)
}
