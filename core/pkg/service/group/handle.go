// Copyright 2026 Synnax Labs, Inc.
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
	"strings"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/validate"
)

// handleSpacePrefix starts the name of each space of handles.
const handleSpacePrefix = "handle."

// NewHandleIndex returns the index that keeps the handle of each record unique at its
// place among the records of space. siblingOf returns the place of a record with its
// handle as the Name, and false when the index exempts the record. A record with no
// handle, as an older release stored it, holds no place.
func NewHandleIndex[K gorp.Key, E gorp.Entry[K]](
	space string,
	siblingOf func(E) (Sibling, bool),
) *gorp.UniqueIndex[K, E, Sibling] {
	return gorp.NewOwnedUniqueIndex(
		"handle",
		handleSpacePrefix+space,
		func(e E) (Sibling, bool) {
			s, ok := siblingOf(e)
			return s, ok && s.Name != ""
		},
	)
}

// HandledTable is a table whose index keeps each handle unique at its place.
type HandledTable[K gorp.Key, E gorp.Entry[K]] struct {
	// Type is the resource type of the entries.
	Type resource.Type
	// Table holds the entries.
	Table *gorp.Table[K, E]
	// Index keeps the handles of the entries unique.
	Index *gorp.UniqueIndex[K, E, Sibling]
	// SiblingOf returns the place of an entry with its handle as the Name, and false
	// when Index exempts it.
	SiblingOf func(E) (Sibling, bool)
	// NameOf returns the name of an entry.
	NameOf func(E) string
	// SetHandle sets the handle of an entry.
	SetHandle func(E, handle.Handle)
	// SourceOf returns the text that the handle of an entry comes from. A nil SourceOf
	// takes the name.
	SourceOf func(ctx context.Context, tx gorp.Tx, e E) (HandleSource, error)
	// OrderOf returns the text that Fill orders the entries of a tier by, before their
	// keys. A nil OrderOf orders them by key alone.
	OrderOf func(E) string
	// FillLater makes Take leave a handle empty, for an upgrade that calls Fill after
	// it creates its entries.
	FillLater bool
}

// HandleSource is the text that a handle comes from.
type HandleSource struct {
	// Text is what the handle says, such as the NI-MAX alias of a card.
	Text string
	// IfTaken goes after Text when another entry has the handle, such as the name of a
	// rack. When it is empty, a number goes there.
	IfTaken string
}

// Clashed returns the handle that s gives a record of type t when another entry has the
// handle of its Text.
func (s HandleSource) Clashed(t resource.Type) handle.Handle {
	word := handle.Handle(t)
	return handle.From(handle.From(s.Text, word)+" "+s.IfTaken, word)
}

// Take gives e a handle from its name when it has none. When another entry holds that
// handle at the place of e, Take gives e the first number that is free, such as
// daq_read_2. It leaves a handle that e has as it is, and the create of e fails when
// that one is taken. With numberIfTaken, Take numbers that one too. With FillLater, it
// leaves an empty handle empty. It returns an error wrapping validate.ErrValidation for
// a handle that cannot name a file.
func (t HandledTable[K, E]) Take(
	ctx context.Context,
	tx gorp.Tx,
	e E,
	numberIfTaken bool,
) error {
	s, ok := t.SiblingOf(e)
	if !ok {
		return nil
	}
	taken := func(s Sibling) (bool, error) {
		return withoutClash(t.Index.Taken(ctx, tx, s))
	}
	var (
		free Sibling
		err  error
	)
	switch {
	case s.Name != "":
		err = validate.PathedError(handle.Check(s.Name), "handle")
		if err != nil || !numberIfTaken {
			return err
		}
		free, err = firstFree(s, taken, numberedHandle(s.Name))
	case t.FillLater:
		return nil
	default:
		free, err = t.free(ctx, tx, e, s, taken)
	}
	if err != nil {
		return err
	}
	t.SetHandle(e, free.Name)
	return nil
}

// CheckChange returns an error wrapping validate.ErrValidation when next, the changed
// form of the stored entry prev, clears its handle or has a new one that cannot name a
// file. The write of next fails when another entry has the new one.
func (t HandledTable[K, E]) CheckChange(prev, next E) error {
	from, _ := t.SiblingOf(prev)
	to, ok := t.SiblingOf(next)
	if !ok || to.Name == from.Name {
		return nil
	}
	if to.Name == "" {
		return validate.PathedError(errClearedHandle, "handle")
	}
	return validate.PathedError(handle.Check(to.Name), "handle")
}

// errClearedHandle refuses a change that leaves a record with no handle.
var errClearedHandle = errors.Wrap(
	validate.ErrValidation,
	"a handle can change, but it cannot be empty",
)

// free returns s, the place of e, with the first handle for e that is not taken.
func (t HandledTable[K, E]) free(
	ctx context.Context,
	tx gorp.Tx,
	e E,
	s Sibling,
	taken func(Sibling) (bool, error),
) (Sibling, error) {
	source := HandleSource{Text: t.NameOf(e)}
	if t.SourceOf != nil {
		var err error
		if source, err = t.SourceOf(ctx, tx, e); err != nil {
			return s, err
		}
	}
	base := handle.From(source.Text, handle.Handle(t.Type))
	if source.IfTaken != "" {
		s.Name = base
		if held, err := taken(s); err != nil || !held {
			return s, err
		}
		base = source.Clashed(t.Type)
	}
	return firstFree(s, taken, numberedHandle(base))
}

// numberedHandle returns the texts that firstFree tries for the handle h: h, "h_2", and
// so on.
func numberedHandle(h handle.Handle) func(i int) string {
	return func(i int) string {
		if i == 0 {
			return h
		}
		return handle.Numbered(h, i+1)
	}
}

// Fill gives each stored entry with no handle the one that Take gives it. The entries
// that isBuiltin reports choose first, then the global ones, then those of a project,
// each in the order of OrderOf. A nil isBuiltin reports none.
func (t HandledTable[K, E]) Fill(
	ctx context.Context,
	tx gorp.Tx,
	isBuiltin func(E) bool,
) error {
	entries, err := placedEntries(ctx, tx, t.SiblingOf, isBuiltin, t.OrderOf)
	if err != nil {
		return err
	}
	// A write outside the table does not reach the index before the commit, so the
	// stored places answer for the table, and the index for the rest of its space.
	held := newPlaces(len(entries))
	for _, e := range entries {
		if e.place.Name != "" {
			held.add(e.place)
		}
	}
	taken := func(s Sibling) (bool, error) {
		if held.taken(s) {
			return true, nil
		}
		return withoutClash(t.Index.Taken(ctx, tx, s))
	}
	for _, e := range entries {
		if e.place.Name != "" {
			continue
		}
		var free Sibling
		if err := t.Table.NewUpdate().
			Where(gorp.MatchKeys[K, E](e.key)).
			ChangeErr(func(_ gorp.Context, entry E) (E, error) {
				var err error
				if free, err = t.free(ctx, tx, entry, e.place, taken); err != nil {
					return entry, err
				}
				t.SetHandle(entry, free.Name)
				return entry, nil
			}).
			Exec(ctx, tx); err != nil {
			return err
		}
		held.add(free)
	}
	return nil
}

// isHandleSpace reports whether space is the space of an index of NewHandleIndex.
func isHandleSpace(space string) bool {
	return strings.HasPrefix(space, handleSpacePrefix)
}
