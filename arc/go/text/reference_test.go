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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/text"
)

var _ = Describe("References", func() {
	// names returns the name of each reference of src.
	names := func(src string) []string {
		refs := text.References(src, parser.Config{})
		out := make([]string, 0, len(refs))
		for _, r := range refs {
			out = append(out, r.Name.String())
		}
		return out
	}

	DescribeTable("Should find the names that can name a channel",
		func(src string, want ...string) {
			Expect(names(src)).To(Equal(want))
		},
		Entry("bare and dotted names", "x := pt + stand.sensors.pt_01",
			"x", "pt", "stand.sensors.pt_01"),
		Entry("a name in a placeholder", "s := f\"{stand.pt} and {pt}\"",
			"s", "stand.pt", "pt"),
		Entry("no module name of an import", "import math\nx := math.inf",
			"x", "math.inf"),
		Entry("no callee", "y := math.avg(x) + f(pt)", "y", "x", "pt"),
		Entry("no unit after a number", "x := 5ms + 2.5s", "x"),
		Entry("no unit after a type", "func f(a f64 ms) {}", "a"),
		Entry("no name of a named input value", "pt -> wait(duration=2s, b=c)", "pt",
			"c"),
		Entry("no key of a routing table", "pt -> {high: a, low: b.c}", "pt", "a",
			"b.c"),
		Entry("no name in a comment", "// pt\nx := 1 /* stand.pt */", "x"),
		Entry("text that does not parse", "x := := stand.pt +", "x", "stand.pt"),
	)

	It("Should give each reference its span, line, and column in runes", func() {
		src := "s := \"é\"\ny := f\"é{stand.pt}\" + pt"
		refs := text.References(src, parser.Config{})
		Expect(refs).To(HaveLen(4))
		runes := []rune(src)
		for _, r := range refs {
			Expect(string(runes[r.Start:r.End])).To(Equal(r.Name.String()))
		}
		Expect(refs[2]).To(SatisfyAll(
			HaveField("Line", 2),
			HaveField("Column", 9),
		))
		Expect(refs[3]).To(SatisfyAll(
			HaveField("Line", 2),
			HaveField("Column", 22),
		))
	})

	It("Should keep the dashed names that the config lexes", func() {
		refs := text.References(
			"x := stand-b.pt",
			parser.Config{AllowDashedNames: true},
		)
		Expect(refs[1].Name.String()).To(Equal("stand-b.pt"))
	})
})
