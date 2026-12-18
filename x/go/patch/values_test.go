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
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

type tag string

// tagged carries the Patch method that Oracle generates for a list of strings.
type tagged struct {
	Tags  []tag `json:"tags"`
	Count int   `json:"count"`
}

func (tv *tagged) Patch(c patch.Cursor) error {
	switch c.Segment() {
	case "tags":
		return patch.Values(&tv.Tags, c.Next())
	case "count":
		return patch.Value(&tv.Count, c.Next())
	default:
		return c.UnknownField()
	}
}

var _ = Describe("Values", func() {
	var base tagged
	BeforeEach(func() { base = tagged{Tags: []tag{"a", "b"}} })
	after := func(key string) *string { return &key }
	insert := func(value any) patch.Insert {
		return patch.Insert{Path: []string{"tags"}, Value: value}
	}
	remove := func(key string) patch.Remove {
		return patch.Remove{Path: []string{"tags"}, Key: key}
	}

	DescribeTable("Should give the result of an edit of the JSON form",
		func(a patch.Action) { expectLikeEdit(base, a) },
		Entry("an insert of a new value", insert("c")),
		Entry("an insert of a value after another", patch.Insert{
			Path: []string{"tags"}, Value: "c", After: after("a"),
		}),
		Entry("an insert after a missing value", patch.Insert{
			Path: []string{"tags"}, Value: "c", After: after("z"),
		}),
		Entry("an insert of a typed value", insert(tag("c"))),
		Entry("a set of an entry to a typed value", patch.Set{
			Path: []string{"tags", "a"}, Value: tag("a"),
		}),
		Entry("an insert of a held value", insert("a")),
		Entry("an insert of a number", insert(1.0)),
		Entry("an insert of an empty string", insert("")),
		Entry("an insert of an object", insert(map[string]any{"key": "c"})),
		Entry("an insert at an entry", patch.Insert{
			Path: []string{"tags", "a"}, Value: "c",
		}),
		Entry("an insert of a number through a missing entry", patch.Insert{
			Path: []string{"tags", "z", "x"}, Value: 1.0,
		}),
		Entry("a remove of a value", remove("a")),
		Entry("a remove of a missing value", remove("z")),
		Entry("a remove of the list", patch.Remove{Key: "tags"}),
		Entry("a set of the list", patch.Set{
			Path: []string{"tags"}, Value: []any{"x"},
		}),
		Entry("a set of an entry to its own value", patch.Set{
			Path: []string{"tags", "a"}, Value: "a",
		}),
		Entry("a set of an entry to another value", patch.Set{
			Path: []string{"tags", "a"}, Value: "c",
		}),
		Entry("a set into an entry", patch.Set{
			Path: []string{"tags", "a", "x"}, Value: "c",
		}),
		Entry("a set into a missing entry", patch.Set{
			Path: []string{"tags", "z", "x"}, Value: "c",
		}),
		Entry("a move of a value", patch.Move{
			Path: []string{"tags"}, Key: "a", After: after("b"),
		}),
		Entry("a move of a missing value", patch.Move{
			Path: []string{"tags"}, Key: "z",
		}),
	)

	It("Should keep both of two concurrent inserts", func() {
		doc := base
		Expect(apply(&doc, insert("c"))).To(Succeed())
		Expect(apply(&doc, insert("d"))).To(Succeed())
		Expect(doc.Tags).To(ConsistOf(tag("a"), tag("b"), tag("c"), tag("d")))
	})

	It("Should keep a concurrent insert when another value is removed", func() {
		doc := base
		Expect(apply(&doc, insert("c"))).To(Succeed())
		Expect(apply(&doc, remove("a"))).To(Succeed())
		Expect(doc.Tags).To(ConsistOf(tag("b"), tag("c")))
	})

	It("Should insert a value once when two clients insert it", func() {
		doc := base
		Expect(apply(&doc, insert("c"))).To(Succeed())
		Expect(apply(&doc, insert("c"))).To(Succeed())
		Expect(doc.Tags).To(Equal([]tag{"c", "a", "b"}))
	})

	It("Should not change the list that the document held", func() {
		held := base.Tags
		doc := base
		Expect(apply(&doc, insert("c"))).To(Succeed())
		Expect(apply(&doc, remove("a"))).To(Succeed())
		Expect(held).To(Equal([]tag{"a", "b"}))
	})

	It("Should reject a value that is not in the form its entry encodes to",
		func() {
			list := []hexByte{{V: 255}}
			c := MustSucceed(patch.Begin(patch.Insert{
				Path: []string{"list"}, Value: "FF",
			}))
			Expect(patch.Values(&list, c.Next())).To(MatchError(ContainSubstring(
				"the entry must be written as ff",
			)))
			Expect(list).To(Equal([]hexByte{{V: 255}}))
		})

	It("Should reject an insert of a value that is not a string", func() {
		doc := base
		Expect(apply(&doc, insert(1.0))).To(MatchError(validate.ErrValidation))
		Expect(doc).To(Equal(base))
	})
})
