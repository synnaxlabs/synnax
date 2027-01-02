// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package group

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// nameSpacePrefix starts the name of each space of NewNameIndex.
const nameSpacePrefix = "name."

// NewNameIndex returns the index that keeps the name of each record of a table unique
// at its place, among the records of every table whose index has the same space.
// siblingOf returns the place of a record, and false for a record that can share its
// name. A folder never clashes with a record of the index.
func NewNameIndex[K gorp.Key, E gorp.Entry[K]](
	space string,
	siblingOf func(E) (Sibling, bool),
) *gorp.UniqueIndex[K, E, Sibling] {
	return gorp.NewOwnedUniqueIndex("sibling", nameSpacePrefix+space, siblingOf)
}

// NamedTable is a table whose index keeps each name unique at its place.
type NamedTable[K gorp.Key, E gorp.Entry[K]] struct {
	// Type is the resource type of the entries.
	Type resource.Type
	// Table holds the entries.
	Table *gorp.Table[K, E]
	// Index keeps the names of the entries unique.
	Index *gorp.UniqueIndex[K, E, Sibling]
	// SiblingOf returns the place of an entry, and false when Index exempts it.
	SiblingOf func(E) (Sibling, bool)
	// SetName sets the name of an entry.
	SetName func(e E, name string)
	// RenameIfTaken makes Create give an entry whose name is taken a free name.
	RenameIfTaken bool
}

// Create stores e. When another entry holds its name at its place, Create returns the
// validation error of SiblingError, or, with RenameIfTaken, gives e the first number
// that is free, such as "Overview (1)". It returns an error wrapping
// validate.ErrValidation when an entry with the key of e exists.
func (t NamedTable[K, E]) Create(ctx context.Context, tx gorp.Tx, e E) error {
	if err := t.TakeFreeName(ctx, tx, e); err != nil {
		return err
	}
	return SiblingError(t.Table.NewCreate().Exclusive().Entry(e).Exec(ctx, tx))
}

// TakeFreeName gives e the name that Create stores it with, for a writer that needs the
// name before the create. It changes nothing without RenameIfTaken.
func (t NamedTable[K, E]) TakeFreeName(ctx context.Context, tx gorp.Tx, e E) error {
	s, ok := t.SiblingOf(e)
	if !ok || !t.RenameIfTaken {
		return nil
	}
	name, err := t.FreeName(ctx, tx, e.GorpKey(), s)
	if err != nil {
		return err
	}
	t.SetName(e, name)
	return nil
}

// FreeName returns the name of s, or, when an entry in tx other than the one with key
// holds it at the place of s, the name with the first number that is free, such as
// "Overview (1)".
func (t NamedTable[K, E]) FreeName(
	ctx context.Context,
	tx gorp.Tx,
	key K,
	s Sibling,
) (string, error) {
	self := gorp.NewTarget(string(t.Type), key)
	free, err := firstFree(s, func(s Sibling) (bool, error) {
		clashes, err := t.Index.Clashes(ctx, tx, s)
		return slices.ContainsFunc(clashes, func(c gorp.UniqueError) bool {
			return c.Holder != self
		}), err
	}, numberedName(s.Name))
	return free.Name, err
}

// withoutClash drops the clash from the results of gorp.UniqueIndex.Taken.
func withoutClash(_ gorp.UniqueError, taken bool, err error) (bool, error) {
	return taken, err
}

// firstFree returns s with the first text that is not taken: text(0), text(1), and so
// on.
func firstFree(
	s Sibling,
	taken func(Sibling) (bool, error),
	text func(i int) string,
) (Sibling, error) {
	for i := 0; ; i++ {
		s.Name = text(i)
		held, err := taken(s)
		if err != nil || !held {
			return s, err
		}
	}
}

// numberedName returns the texts that firstFree tries for name: name, "name (1)", and
// so on.
func numberedName(name string) func(i int) string {
	return func(i int) string {
		if i == 0 {
			return name
		}
		return name + " (" + strconv.Itoa(i) + ")"
	}
}

// Rename is a new name that NamedTable.NumberDuplicates gave a record or a group.
type Rename struct {
	// ID is the record or the group.
	ID resource.ID
	// From is its old name, and To its new one.
	From, To string
}

// String returns the rename in Markdown, such as "NI device `PLC` is now `PLC (1)`".
func (r Rename) String() string {
	return fmt.Sprintf("%s `%s` is now `%s`", resource.Noun(r.ID.Type), r.From, r.To)
}

// NumberDuplicates gives a free name, as Create does, to each stored entry whose name
// another entry holds at its place, and returns the renames. An entry of builtins keeps
// the name, or else the global entry, or else the entry with the lowest key. An entry
// whose name another table of the space of Index holds gives it up, so the last table
// that numbers its duplicates keeps the name.
func (t NamedTable[K, E]) NumberDuplicates(
	ctx context.Context,
	tx gorp.Tx,
	builtins ...K,
) ([]Rename, error) {
	entries, err := placedEntries(ctx, tx, t.SiblingOf, func(e E) bool {
		return slices.Contains(builtins, e.GorpKey())
	}, nil)
	if err != nil {
		return nil, err
	}
	stored, kept := newPlaces(len(entries)), newPlaces(len(entries))
	for _, e := range entries {
		stored.add(e.place)
	}
	var renames []Rename
	for _, e := range entries {
		taken := kept.taken(e.place)
		if !taken {
			if taken, err = t.heldElsewhere(ctx, tx, e.place); err != nil {
				return nil, err
			}
		}
		if !taken {
			kept.add(e.place)
			continue
		}
		// A write outside the table does not reach the index before the commit, so the
		// stored places answer for the table, and the index for the rest of its space.
		free, err := firstFree(e.place, func(s Sibling) (bool, error) {
			if stored.taken(s) {
				return true, nil
			}
			return withoutClash(t.Index.Taken(ctx, tx, s))
		}, numberedName(e.place.Name))
		if err != nil {
			return nil, err
		}
		stored.add(free)
		if err := t.Table.NewUpdate().
			Where(gorp.MatchKeys[K, E](e.key)).
			Change(func(_ gorp.Context, entry E) E {
				t.SetName(entry, free.Name)
				return entry
			}).
			Exec(ctx, tx); err != nil {
			return nil, err
		}
		renames = append(renames, Rename{
			ID:   resource.ID{Type: t.Type, Key: gorp.FormatKey(e.key)},
			From: e.place.Name,
			To:   free.Name,
		})
	}
	return renames, nil
}

// heldElsewhere reports whether an entry of another table of the space of the index
// refuses s.
func (t NamedTable[K, E]) heldElsewhere(
	ctx context.Context,
	tx gorp.Tx,
	s Sibling,
) (bool, error) {
	clashes, err := t.Index.Clashes(ctx, tx, s)
	return slices.ContainsFunc(clashes, func(c gorp.UniqueError) bool {
		return c.Holder.Table != string(t.Type)
	}), err
}

// placedEntry is the key and the place of an entry.
type placedEntry[K gorp.Key] struct {
	key   K
	place Sibling
	order string
}

// placedEntries returns the stored entries that have a place: first those that
// isBuiltin reports, then the others with no project, then those of a project, each in
// the order of the text that orderOf returns, then of their keys. A nil isBuiltin
// reports none, and a nil orderOf orders by key alone.
func placedEntries[K gorp.Key, E gorp.Entry[K]](
	ctx context.Context,
	tx gorp.Tx,
	siblingOf func(E) (Sibling, bool),
	isBuiltin func(E) bool,
	orderOf func(E) string,
) (placed []placedEntry[K], err error) {
	stored, closer, err := gorp.WrapReader[K, E](tx).OpenNexter(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Combine(err, closer.Close()) }()
	var global, owned []placedEntry[K]
	for e := range stored {
		place, ok := siblingOf(e)
		if !ok {
			continue
		}
		entry := placedEntry[K]{key: e.GorpKey(), place: place}
		if orderOf != nil {
			entry.order = orderOf(e)
		}
		if isBuiltin != nil && isBuiltin(e) {
			placed = append(placed, entry)
		} else if _, isOwned := place.Unowned(); isOwned {
			owned = append(owned, entry)
		} else {
			global = append(global, entry)
		}
	}
	for _, tier := range [][]placedEntry[K]{placed, global, owned} {
		slices.SortStableFunc(tier, func(a, b placedEntry[K]) int {
			return strings.Compare(a.order, b.order)
		})
	}
	return slices.Concat(placed, global, owned), nil
}

// places is a set of siblings that answers which place a new one can take.
type places struct {
	// held holds each sibling, and shared the same siblings without their projects.
	held, shared set.Set[Sibling]
}

func newPlaces(size int) places {
	return places{
		held:   make(set.Set[Sibling], size),
		shared: make(set.Set[Sibling], size),
	}
}

func (p places) add(s Sibling) {
	p.held.Add(s)
	unowned, _ := s.Unowned()
	p.shared.Add(unowned)
}

// taken reports whether a sibling of p refuses s: the same one, or the same name in the
// other tier.
func (p places) taken(s Sibling) bool {
	unowned, owned := s.Unowned()
	if !owned {
		return p.shared.Contains(s)
	}
	return p.held.Contains(s) || p.held.Contains(unowned)
}
