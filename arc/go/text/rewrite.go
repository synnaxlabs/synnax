// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text

import (
	"cmp"
	"slices"
	"unicode/utf8"

	"github.com/synnaxlabs/x/crdt"
	"github.com/synnaxlabs/x/set"
)

// Edit replaces the runes of a text from Start up to End with Text.
type Edit struct {
	// Start is the offset in runes of the first rune that the edit replaces.
	Start int
	// End is the offset in runes after the last rune that the edit replaces.
	End int
	// Text replaces the runes.
	Text string
}

// Rewrite returns src with edits applied. The edits must not overlap.
func Rewrite(src string, edits []Edit) string {
	runes := []rune(src)
	for _, e := range fromEnd(edits) {
		runes = slices.Replace(runes, e.Start, e.End, []rune(e.Text)...)
	}
	return string(runes)
}

// EditDocument returns the operations that apply edits to doc, whose materialized text
// the offsets of edits count runes of. The edits must not overlap. Each operation
// carries the first replica that replica draws which is neither the root, nor
// SeedReplica, nor a replica of an operation of doc, so that no editor that holds doc
// drops an operation as one that it already holds.
func EditDocument(
	doc Document,
	edits []Edit,
	replica func() uint32,
) ([]crdt.Insert, []crdt.Delete) {
	t := crdt.New(fresh(doc, replica))
	t.Load(doc.Inserts, doc.Deletes)
	var added, removed int
	for _, e := range edits {
		added += utf8.RuneCountInString(e.Text)
		removed += e.End - e.Start
	}
	inserts := make([]crdt.Insert, 0, added)
	deletes := make([]crdt.Delete, 0, removed)
	for _, e := range fromEnd(edits) {
		deletes = append(deletes, t.Delete(e.Start, e.End-e.Start)...)
		inserts = append(inserts, t.Insert(e.Start, e.Text)...)
	}
	return inserts, deletes
}

// fresh returns the first replica that replica draws which is above SeedReplica and
// which no operation of doc holds.
func fresh(doc Document, replica func() uint32) uint32 {
	held := make(set.Set[uint32])
	for _, op := range doc.Inserts {
		held.Add(op.ID.Replica)
	}
	for _, op := range doc.Deletes {
		held.Add(op.ID.Replica)
	}
	for {
		if r := replica(); r > SeedReplica && !held.Contains(r) {
			return r
		}
	}
}

// fromEnd returns a copy of edits from the highest offset down, so that each edit
// leaves the offsets of the edits after it in place.
func fromEnd(edits []Edit) []Edit {
	sorted := slices.Clone(edits)
	slices.SortFunc(
		sorted,
		func(a, b Edit) int { return cmp.Compare(b.Start, a.Start) },
	)
	return sorted
}
