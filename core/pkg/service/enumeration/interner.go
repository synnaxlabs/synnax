// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package enumeration

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"slices"
	"strings"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/color"
)

// Interner turns state lists into enumerations in one transaction. Lists with the same
// values, names, and colors share one enumeration, with keys and order ignored. An
// Interner is not safe for concurrent use.
type Interner struct {
	// w is nil for an Interner that keeps its enumerations in pending.
	w       *Writer
	made    map[string]Enumeration
	pending []Enumeration
}

// NewInterner opens an Interner that creates enumerations through w. An enumeration
// whose name is taken gets a free one.
func (w Writer) NewInterner() *Interner {
	w = w.WithRenameIfTaken(true)
	return &Interner{w: &w, made: map[string]Enumeration{}}
}

// NewPendingInterner opens an Interner that stores no enumerations. It gives each one
// that it makes a key and keeps it for Pending.
func NewPendingInterner() *Interner {
	return &Interner{made: map[string]Enumeration{}}
}

// Pending returns the enumerations that an Interner from NewPendingInterner made, in
// the order made. Create them with a writer that has RenameIfTaken set, before a record
// that links them.
func (in *Interner) Pending() []Enumeration { return in.pending }

// Intern returns an enumeration named name with entries. It removes the whitespace at
// the ends of name, and a blank name becomes "Enumeration". It returns the enumeration
// that an earlier call made when the entries are equal, and otherwise makes one. When
// entries repeat a value, the first entry stays. The entries of a returned enumeration
// can carry other keys than entries, so find an entry by its value. It returns an error
// wrapping validate.ErrValidation when the enumeration is not valid.
func (in *Interner) Intern(
	ctx context.Context,
	name string,
	entries []Entry,
) (Enumeration, error) {
	kept := lo.UniqBy(entries, func(e Entry) float64 { return e.Value })
	id, err := contentID(kept)
	if err != nil {
		return Enumeration{}, err
	}
	if e, ok := in.made[id]; ok {
		return e, nil
	}
	e := Enumeration{
		Name:    cmp.Or(strings.TrimSpace(name), "Enumeration"),
		Entries: kept,
	}
	if err := in.add(ctx, &e); err != nil {
		return Enumeration{}, err
	}
	in.made[id] = e
	return e, nil
}

func (in *Interner) add(ctx context.Context, e *Enumeration) error {
	if in.w != nil {
		return in.w.create(ctx, e)
	}
	e.Key = uuid.New()
	if err := check(*e); err != nil {
		return err
	}
	in.pending = append(in.pending, *e)
	return nil
}

// contentID returns a string that is equal for two lists with the same values, names,
// and colors.
func contentID(entries []Entry) (string, error) {
	type content struct {
		Value float64
		Name  string
		Color *color.Ref
	}
	contents := make([]content, len(entries))
	for i, e := range entries {
		contents[i] = content{Value: e.Value, Name: e.Name, Color: e.Color}
	}
	slices.SortFunc(contents, func(a, b content) int {
		return cmp.Compare(a.Value, b.Value)
	})
	b, err := json.Marshal(contents)
	return string(b), err
}
