// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text_test

import (
	"unicode/utf8"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/x/crdt"
)

var _ = Describe("Rewrite", func() {
	DescribeTable("Should apply each edit at its offsets in runes",
		func(src string, edits []text.Edit, want string) {
			Expect(text.Rewrite(src, edits)).To(Equal(want))
		},
		Entry(
			"edits that change the length of the text",
			"a.b + c",
			[]text.Edit{
				{Start: 0, End: 3, Text: "xyz.w"},
				{Start: 6, End: 7, Text: "dd"},
			},
			"xyz.w + dd",
		),
		Entry(
			"edits out of order",
			"a.b + c",
			[]text.Edit{
				{Start: 6, End: 7, Text: "dd"},
				{Start: 0, End: 3, Text: "xyz.w"},
			},
			"xyz.w + dd",
		),
		Entry("an edit in a placeholder",
			`s := f"{a.b} {c}"`,
			[]text.Edit{{Start: 8, End: 11, Text: "rig.tc"}},
			`s := f"{rig.tc} {c}"`,
		),
		Entry("an edit after a rune of two bytes",
			"é + pt",
			[]text.Edit{{Start: 4, End: 6, Text: "q"}},
			"é + q",
		),
		Entry("no edit", "a + b", nil, "a + b"),
	)
})

var _ = Describe("EditDocument", func() {
	const session = 7
	var (
		doc text.Document
		src string
	)
	BeforeEach(func() {
		// The stored document holds a session's typing, a deleted character included.
		seeded := crdt.New(text.SeedReplica)
		seeded.Load(text.Create("x := a.b\ny := é + c").Inserts, nil)
		typed := crdt.New(session)
		inserts, deletes := seeded.Snapshot()
		typed.Load(inserts, deletes)
		end := utf8.RuneCountInString(typed.String())
		typed.Insert(end, " + dd")
		typed.Delete(end+4, 1)
		inserts, deletes = typed.Snapshot()
		doc = text.Document{Inserts: inserts, Deletes: deletes}
		src = typed.String()
		Expect(src).To(Equal("x := a.b\ny := é + c + d"))
	})
	edits := []text.Edit{
		{Start: 5, End: 8, Text: "rig.tc"},
		{Start: 22, End: 23, Text: "dd"},
	}
	// draws returns a replica source that gives each of replicas in turn.
	draws := func(replicas ...uint32) func() uint32 {
		return func() uint32 {
			r := replicas[0]
			replicas = replicas[1:]
			return r
		}
	}
	materialize := func(
		doc text.Document,
		ops ...func(*crdt.Text),
	) string {
		t := crdt.New(99)
		t.Load(doc.Inserts, doc.Deletes)
		for _, op := range ops {
			op(t)
		}
		return t.String()
	}

	It("Should give operations that apply the edits to the stored document", func() {
		inserts, deletes := text.EditDocument(doc, edits, draws(42))
		Expect(materialize(doc, func(t *crdt.Text) {
			t.ApplyDelete(deletes...)
			t.ApplyInsert(inserts...)
		})).To(Equal(text.Rewrite(src, edits)))
		Expect(text.Rewrite(src, edits)).To(Equal("x := rig.tc\ny := é + c + dd"))
	})

	It("Should author with the first replica that the document does not hold", func() {
		inserts, _ := text.EditDocument(
			doc,
			edits,
			draws(0, text.SeedReplica, session, 42),
		)
		Expect(inserts).ToNot(BeEmpty())
		for _, op := range inserts {
			Expect(op.ID.Replica).To(Equal(uint32(42)))
		}
	})

	It("Should keep an insert that another editor makes at the same time", func() {
		inserts, deletes := text.EditDocument(doc, edits, draws(42))
		editor := crdt.New(session + 1)
		editor.Load(doc.Inserts, doc.Deletes)
		concurrent := editor.Insert(0, "// note\n")
		Expect(materialize(doc, func(t *crdt.Text) {
			t.ApplyInsert(concurrent...)
			t.ApplyDelete(deletes...)
			t.ApplyInsert(inserts...)
		})).To(Equal("// note\nx := rig.tc\ny := é + c + dd"))
	})
})
