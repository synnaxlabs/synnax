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
	"context"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/compiler"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	xdiagnostics "github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/testutil"
)

// searchAll is a StaticResolver whose search finds each of its symbols, whatever the
// term.
type searchAll struct{ StaticResolver }

// Search implements symbol.Resolver.
func (r searchAll) Search(context.Context, string) ([]*symbol.Symbol, error) {
	found := make([]*symbol.Symbol, len(r.StaticResolver))
	for i := range r.StaticResolver {
		found[i] = &r.StaticResolver[i]
	}
	return found, nil
}

var _ = Describe("Bare channel paths", func() {
	channel := func(name string, t types.Type, id int) symbol.Symbol {
		return symbol.Symbol{Name: name, Kind: symbol.KindChannel, Type: t, ID: id}
	}
	channels := []symbol.Symbol{
		channel("stand.sensors.pt_01", types.Chan(types.F64()), 10),
		channel("stand.valve_cmd", types.Chan(types.F64()), 20),
		channel("stand.trig", types.Chan(types.U8()), 30),
		channel("math.inf", types.Chan(types.F64()), 40),
	}
	analyze := func(ctx SpecContext, source string) (ir.IR, *xdiagnostics.Diagnostics) {
		GinkgoHelper()
		return text.Analyze(
			ctx,
			MustSucceed(text.Parse(text.Text{Raw: source})),
			NewRoot(nil, channels...),
		)
	}
	reads := func(inter ir.IR, key uint32) bool {
		for _, n := range inter.Nodes {
			if _, ok := n.Channels.Read[key]; ok {
				return true
			}
		}
		return false
	}
	writes := func(inter ir.IR, key uint32) bool {
		for _, n := range inter.Nodes {
			if _, ok := n.Channels.Write[key]; ok {
				return true
			}
		}
		return false
	}

	It("Should read and write bare paths in a flow", func(ctx SpecContext) {
		inter, diagnostics := analyze(ctx, "stand.sensors.pt_01 -> stand.valve_cmd")
		Expect(*diagnostics).To(BeEmpty(), diagnostics.String())
		Expect(reads(inter, 10)).To(BeTrue())
		Expect(writes(inter, 20)).To(BeTrue())
	})

	It("Should read a bare path in a flow expression", func(ctx SpecContext) {
		inter, diagnostics := analyze(
			ctx,
			"stand.sensors.pt_01 * 2.0 -> stand.valve_cmd",
		)
		Expect(*diagnostics).To(BeEmpty(), diagnostics.String())
		Expect(reads(inter, 10)).To(BeTrue())
		Expect(writes(inter, 20)).To(BeTrue())
	})

	It("Should read and assign bare paths in a function and compile", func(
		ctx SpecContext,
	) {
		inter, diagnostics := analyze(ctx, `
func f() {
	stand.valve_cmd = stand.sensors.pt_01 * 2.0
}
stand.trig -> f()
`)
		Expect(*diagnostics).To(BeEmpty(), diagnostics.String())
		Expect(reads(inter, 10)).To(BeTrue())
		Expect(writes(inter, 20)).To(BeTrue())
		MustSucceed(compiler.Compile(ctx, inter))
	})

	It("Should set the authority of a bare path", func(ctx SpecContext) {
		inter, diagnostics := analyze(
			ctx,
			"authority (stand.valve_cmd 200)\nstand.sensors.pt_01 -> stand.valve_cmd",
		)
		Expect(*diagnostics).To(BeEmpty(), diagnostics.String())
		Expect(inter.Authorities.Channels).To(Equal(map[uint32]uint8{20: 200}))
	})

	It("Should report that a bare path with no channel does not exist", func(
		ctx SpecContext,
	) {
		_, diagnostics := analyze(ctx, "stand.pt_02 -> stand.valve_cmd")
		Expect(*diagnostics).To(ContainElement(HaveField(
			"Message",
			"stand.pt_02 does not exist",
		)), diagnostics.String())
	})

	It("Should offer quotes for a path in a folder named authority", func(
		ctx SpecContext,
	) {
		_, diagnostics := analyze(ctx, "authority.pt_01 -> stand.valve_cmd")
		Expect(*diagnostics).To(ContainElement(HaveField(
			"Message",
			"authority.pt_01 does not exist",
		)), diagnostics.String())
		Expect(diagnostics.String()).To(SatisfyAll(
			ContainSubstring("note: to name a channel, write 'authority.pt_01'"),
			Not(ContainSubstring("own name")),
		))
	})

	DescribeTable("Should fail a module member that a channel path matches",
		func(ctx SpecContext, source string) {
			_, diagnostics := analyze(ctx, source)
			Expect(*diagnostics).To(ContainElement(HaveField(
				"Code",
				codes.PathClash.Code,
			)), diagnostics.String())
			Expect(diagnostics.String()).To(ContainSubstring(
				"member and channel share a name: math.inf (module math)",
			))
		},
		Entry(
			"in a flow expression",
			"import math\n\nmath.inf * 2.0 -> stand.valve_cmd",
		),
		Entry("at a flow node", "import math\n\nmath.inf -> stand.valve_cmd"),
		Entry("at an authority entry", "import math\n\nauthority (math.inf 200)"),
	)

	It("Should fail a member of a copy of a body that a channel path matches", func(
		ctx SpecContext,
	) {
		_, diagnostics := analyze(ctx, `
			sequence run() {
				stage valve_cmd {
					1.0 -> stand.sensors.pt_01
				}
			}
			stand := run()
			stand.trig => stand.valve_cmd
		`)
		Expect(*diagnostics).To(ContainElement(HaveField(
			"Code",
			codes.PathClash.Code,
		)), diagnostics.String())
		Expect(diagnostics.String()).To(ContainSubstring(
			"member and channel share a name: stand.valve_cmd (variable stand)",
		))
	})

	It(
		"Should read and write a path in a folder with the name of a copy of a body",
		func(
			ctx SpecContext,
		) {
			inter, diagnostics := analyze(ctx, `
			sequence run() {
				stage hold {
					1.0 -> stand.sensors.pt_01
				}
			}
			stand := run()
			stand.trig == 1 => stand
			stand.sensors.pt_01 -> stand.valve_cmd
		`)
			Expect(*diagnostics).To(BeEmpty(), diagnostics.String())
			Expect(reads(inter, 10)).To(BeTrue())
			Expect(reads(inter, 30)).To(BeTrue())
			Expect(writes(inter, 10)).To(BeTrue())
			Expect(writes(inter, 20)).To(BeTrue())
		},
	)

	It("Should read a module member that no channel path matches", func(
		ctx SpecContext,
	) {
		_, diagnostics := analyze(
			ctx,
			"import math as m\n\nstand.sensors.pt_01 * m.inf -> stand.valve_cmd",
		)
		Expect(*diagnostics).To(BeEmpty(), diagnostics.String())
	})

	Describe("A root that hides channel names", func() {
		// kelvin is the Kelvin sign, whose NFC form is the letter K.
		kelvin := string(rune(0x212A))
		hint := func(ctx SpecContext, path, source string) string {
			GinkgoHelper()
			root := symbol.NewRoot(
				searchAll{StaticResolver{channel(path, types.Chan(types.F64()), 50)}},
				nil,
				symbol.WithChannelNamesHidden(true),
			)
			// A path with a space also breaks the rule of one statement on a line.
			parsed, _ := text.Parse(text.Text{Raw: source})
			_, diagnostics := text.Analyze(ctx, parsed, root)
			return diagnostics.String()
		}

		DescribeTable("Should offer quotes around the path as the text spells it",
			func(ctx SpecContext, path, written, quoted, absent string) {
				source := "func f() f64 {\n    return " + written + "\n}"
				Expect(hint(ctx, path, source)).To(SatisfyAll(
					ContainSubstring("note: to name a channel, write "+quoted),
					Not(ContainSubstring(absent)),
					Not(ContainSubstring(`no channel has the name "q.pt_01"`)),
				))
			},
			Entry(
				"as the folder is stored",
				"W q.pt_01",
				"W q.pt_01",
				"'W q.pt_01'",
				"did you mean",
			),
			Entry(
				"at the end of a long line",
				"W q.pt_01",
				strings.Repeat("1.0 + ", 50)+"W q.pt_01",
				"'W q.pt_01'",
				"did you mean",
			),
			Entry(
				"in the normal form of a stored path that is not in NFC",
				kelvin+" q.pt_01",
				"K q.pt_01",
				"'K q.pt_01'",
				kelvin,
			),
		)

		DescribeTable(
			"Should point to the editor when the text does not spell the path",
			func(ctx SpecContext, path, written, stored string) {
				source := "func f() f64 {\n    return " + written + "\n}"
				Expect(hint(ctx, path, source)).To(SatisfyAll(
					ContainSubstring(`no channel has the name "q.pt_01". open it in `+
						`the editor to see similar names`),
					Not(ContainSubstring(stored)),
					Not(ContainSubstring("folder")),
				))
			},
			Entry("in another folder", "W q.pt_01", "v q.pt_01", "W q"),
			Entry(
				"in a placeholder of a format string",
				"W q.pt_01",
				`f"{q.pt_01}"`,
				"W q",
			),
			Entry("in another case", "W q.pt_01", "w q.pt_01", "W q"),
			Entry(
				"in a case that only a full case fold matches",
				"Straße q.pt_01",
				"STRASSE q.pt_01",
				"Straße",
			),
		)
	})
})
