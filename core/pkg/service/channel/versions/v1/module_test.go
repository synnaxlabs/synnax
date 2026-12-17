// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/x/set"
)

var _ = Describe("ModuleReads", func() {
	DescribeTable("Should find each member read through a module in scope",
		func(src v1.Source, reads []parser.Name) {
			Expect(v1.ModuleReads(src, parser.Config{}, stl.NewSymbols())).
				To(Equal(reads))
		},
		Entry("a program that imports the module",
			v1.Source{Text: "import math\nx := math.inf", Form: v1.FormProgram},
			[]parser.Name{{Head: "math", Tail: "inf"}}),
		Entry("a program that imports the module under an alias",
			v1.Source{Text: "import math as m\nx := m.inf", Form: v1.FormProgram},
			[]parser.Name{{Head: "m", Tail: "inf"}}),
		Entry("a graph body, which reads each module with no import",
			v1.Source{Text: "{ return math.inf }", Form: v1.FormBody},
			[]parser.Name{{Head: "math", Tail: "inf"}}),
		Entry("a format string placeholder in a program",
			v1.Source{Text: "import math\nx := f\"{math.inf}\"", Form: v1.FormProgram},
			[]parser.Name{{Head: "math", Tail: "inf"}}),
		Entry("a format string placeholder in a graph body",
			v1.Source{Text: "{ return f\"a {math.inf:.2f} b\" }", Form: v1.FormBody},
			[]parser.Name{{Head: "math", Tail: "inf"}}),
		Entry("a format string placeholder in a multi-line string",
			v1.Source{Text: "{ return f`{math.inf}` }", Form: v1.FormBody},
			[]parser.Name{{Head: "math", Tail: "inf"}}),
	)

	DescribeTable("Should find no member read",
		func(src v1.Source) {
			Expect(v1.ModuleReads(src, parser.Config{}, stl.NewSymbols())).
				To(BeEmpty())
		},
		Entry("in a program that imports no module",
			v1.Source{Text: "x := math.inf", Form: v1.FormProgram}),
		Entry("through a head that names no module",
			v1.Source{Text: "{ return stand.inf }", Form: v1.FormBody}),
		Entry("in a call",
			v1.Source{Text: "{ return math.sqrt(2.0) }", Form: v1.FormBody}),
		Entry("in a name of three segments",
			v1.Source{Text: "{ return math.a.b }", Form: v1.FormBody}),
		Entry("in a calculation, which a v0.62 Core gave no module",
			v1.Source{Text: "return math.inf", Form: v1.FormCalculation}),
		Entry("in a text that does not parse",
			v1.Source{Text: "{ return math.inf +", Form: v1.FormBody}),
		Entry("in a string that is not a format string",
			v1.Source{Text: "{ return \"{math.inf}\" }", Form: v1.FormBody}),
		Entry("in a format string placeholder that does not parse",
			v1.Source{Text: "{ return f\"{math.inf +}\" }", Form: v1.FormBody}),
	)

	It("Should fail on an unknown form", func() {
		Expect(v1.ModuleReads(v1.Source{Text: "x"}, parser.Config{}, nil)).Error().
			To(MatchError(ContainSubstring("unknown text form 0")))
	})
})

var _ = Describe("FreeName", func() {
	DescribeTable("Should return the base or its first free suffix",
		func(taken []string, name string) {
			Expect(v1.FreeName("math", set.New(taken...).Contains)).To(Equal(name))
		},
		Entry("a free base", []string{"stand"}, "math"),
		Entry("a taken base", []string{"math"}, "math_2"),
		Entry("a taken first suffix", []string{"math", "math_2"}, "math_3"),
	)
})
