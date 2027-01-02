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
	"fmt"
	"math/rand/v2"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
)

var _ = Describe("Diff", func() {
	DescribeTable("Should replace only the lines that differ",
		func(from, to string, expected []text.Edit) {
			edits := text.Diff(from, to)
			Expect(edits).To(Equal(expected))
			Expect(text.Rewrite(from, edits)).To(Equal(to))
		},
		Entry("the same text", "a\nb\n", "a\nb\n", nil),
		Entry("two empty texts", "", "", nil),
		Entry("a first text", "", "a\nb\n", []text.Edit{{Text: "a\nb\n"}}),
		Entry("a text that goes", "a\nb\n", "", []text.Edit{{End: 4}}),
		Entry("a changed line", "a\nb\nc\n", "a\nx\nc\n",
			[]text.Edit{{Start: 2, End: 4, Text: "x\n"}}),
		Entry("an added line", "a\nc\n", "a\nb\nc\n",
			[]text.Edit{{Start: 2, End: 2, Text: "b\n"}}),
		Entry("a removed line", "a\nb\nc\n", "a\nc\n",
			[]text.Edit{{Start: 2, End: 4}}),
		Entry("two changes with a kept line between them",
			"a\nb\nc\nd\ne\n", "a\nx\nc\ny\ne\n", []text.Edit{
				{Start: 2, End: 4, Text: "x\n"}, {Start: 6, End: 8, Text: "y\n"},
			}),
		Entry("a line break that goes from the end", "a\nb\n", "a\nb",
			[]text.Edit{{Start: 2, End: 4, Text: "b"}}),
		Entry("offsets that count runes", "é° \nb\n", "é° \nx\n",
			[]text.Edit{{Start: 4, End: 6, Text: "x\n"}}),
	)

	It("Should turn any text into any other", func() {
		r := rand.New(rand.NewPCG(1, 2))
		random := func() string {
			var b strings.Builder
			for range r.IntN(12) {
				fmt.Fprintf(&b, "é%d\n", r.IntN(4))
			}
			return b.String()
		}
		for range 500 {
			from, to := random(), random()
			Expect(text.Rewrite(from, text.Diff(from, to))).To(Equal(to))
		}
	})

	It("Should replace a change of too many lines with one edit", func() {
		many := func(name string) string {
			var b strings.Builder
			for i := range 2100 {
				fmt.Fprintf(&b, "%s_%d\n", name, i)
			}
			return b.String()
		}
		from, to := "a\n"+many("x")+"b\n", "a\n"+many("y")+"b\n"
		edits := text.Diff(from, to)
		Expect(edits).To(HaveLen(1))
		Expect(edits[0].Start).To(Equal(2))
		Expect(text.Rewrite(from, edits)).To(Equal(to))
	})
})
