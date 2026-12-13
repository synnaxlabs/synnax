// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package patch_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/validate"
)

type slot string

// mapped carries the Patch method that Oracle generates for a map with string keys.
type mapped struct {
	Spans map[slot]span `json:"spans"`
	Count int           `json:"count"`
}

func (mv *mapped) Patch(c patch.Cursor) error {
	switch c.Segment() {
	case "spans":
		if c = c.Next(); c.Done() {
			return patch.Value(&mv.Spans, c)
		}
		return patch.Map(&mv.Spans, c)
	case "count":
		return patch.Value(&mv.Count, c.Next())
	default:
		return c.UnknownField()
	}
}

var _ = Describe("Map", func() {
	var base mapped
	BeforeEach(func() {
		base = mapped{Spans: map[slot]span{"a": {Start: 1, End: 2}}}
	})
	set := func(key string, value any) patch.Set {
		return patch.Set{Path: []string{"spans", key}, Value: value}
	}
	remove := func(key string) patch.Remove {
		return patch.Remove{Path: []string{"spans"}, Key: key}
	}
	value := func(start, end float64) map[string]any {
		return map[string]any{"start": start, "end": end}
	}

	DescribeTable("Should give the result of an edit of the JSON form",
		func(a patch.Action) { expectLikeEdit(base, a) },
		Entry("a set of a new entry", set("b", value(3, 4))),
		Entry("a set of a held entry", set("a", value(5, 6))),
		Entry("a set of an entry with an empty key", set("", value(3, 4))),
		Entry("a remove of an entry", remove("a")),
		Entry("a remove of a missing entry", remove("z")),
		Entry("a set of the map", patch.Set{
			Path: []string{"spans"}, Value: map[string]any{"b": value(3, 4)},
		}),
	)

	It("Should keep both of two concurrent sets of other entries", func() {
		doc := base
		Expect(apply(&doc, set("b", value(3, 4)))).To(Succeed())
		Expect(apply(&doc, set("c", value(5, 6)))).To(Succeed())
		Expect(doc.Spans).To(Equal(map[slot]span{
			"a": {Start: 1, End: 2},
			"b": {Start: 3, End: 4},
			"c": {Start: 5, End: 6},
		}))
	})

	It("Should keep a concurrent set when another entry is removed", func() {
		doc := base
		Expect(apply(&doc, set("b", value(3, 4)))).To(Succeed())
		Expect(apply(&doc, remove("a"))).To(Succeed())
		Expect(doc.Spans).To(Equal(map[slot]span{"b": {Start: 3, End: 4}}))
	})

	It("Should set an entry of a nil map", func() {
		var doc mapped
		Expect(apply(&doc, set("b", value(3, 4)))).To(Succeed())
		Expect(doc.Spans).To(Equal(map[slot]span{"b": {Start: 3, End: 4}}))
	})

	It("Should not change the map that the document held", func() {
		held := base.Spans
		doc := base
		Expect(apply(&doc, set("b", value(3, 4)))).To(Succeed())
		Expect(apply(&doc, remove("a"))).To(Succeed())
		Expect(held).To(Equal(map[slot]span{"a": {Start: 1, End: 2}}))
	})

	DescribeTable("Should reject an action that the map cannot hold",
		func(a patch.Action, msg string) {
			doc := base
			Expect(apply(&doc, a)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(msg)),
			))
			Expect(doc).To(Equal(base))
		},
		Entry("a set of a null entry", set("b", nil), "a map entry needs a value"),
		Entry("a set of an entry that lacks a member",
			set("b", map[string]any{"start": 3.0}), "requires a value"),
		Entry("a set into an entry", patch.Set{
			Path: []string{"spans", "a", "start"}, Value: 3.0,
		}, "takes only a whole set"),
		Entry("an insert at an entry", patch.Insert{
			Path: []string{"spans", "a"}, Value: "x",
		}, "not a list"),
		Entry("a move at an entry", patch.Move{
			Path: []string{"spans", "a"}, Key: "x",
		}, "not a list"),
		Entry("a guard that names no union", patch.Set{
			Path:   []string{"spans", "b"},
			Value:  value(3, 4),
			Guards: []patch.Guard{{Path: []string{"spans", "type"}, Value: "x"}},
		}, "the guard names no union"),
	)
})
