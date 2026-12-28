// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package authority_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer"
	"github.com/synnaxlabs/arc/analyzer/authority"
	"github.com/synnaxlabs/arc/analyzer/codes"
	acontext "github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/testutil"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

// failedKeys is a StaticResolver that fails each lookup by key.
type failedKeys struct{ StaticResolver }

// ResolveKey implements symbol.Resolver.
func (failedKeys) ResolveKey(context.Context, uint32) (*symbol.Symbol, error) {
	return nil, errors.New("lookup failed")
}

var _ = Describe("Authority Analyzer", func() {
	var (
		channels = []symbol.Symbol{
			{
				Name: "valve",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F64()),
				ID:   100,
			},
			{
				Name: "vent",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F64()),
				ID:   200,
			},
		}
		root *symbol.Symbol
	)
	BeforeEach(func() {
		root = NewRoot(nil, channels...)
	})

	Describe("Simple Form", func() {
		It("Should parse a simple authority declaration", func(specCtx SpecContext) {
			prog := MustSucceed(parser.Parse(`authority 200`))
			ctx := acontext.NewRoot(specCtx, prog, root)
			config := authority.Analyze(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			Expect(config.Default).ToNot(BeNil())
			Expect(*config.Default).To(Equal(uint8(200)))
		})

		It("Should accept authority 0", func(specCtx SpecContext) {
			prog := MustSucceed(parser.Parse(`authority 0`))
			ctx := acontext.NewRoot(specCtx, prog, root)
			config := authority.Analyze(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			Expect(config.Default).ToNot(BeNil())
			Expect(*config.Default).To(Equal(uint8(0)))
		})

		It("Should accept authority 255", func(specCtx SpecContext) {
			prog := MustSucceed(parser.Parse(`authority 255`))
			ctx := acontext.NewRoot(specCtx, prog, root)
			config := authority.Analyze(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			Expect(config.Default).ToNot(BeNil())
			Expect(*config.Default).To(Equal(uint8(255)))
		})

		It("Should reject authority value > 255", func(specCtx SpecContext) {
			prog := MustSucceed(parser.Parse(`authority 256`))
			ctx := acontext.NewRoot(specCtx, prog, root)
			authority.Analyze(ctx)
			Expect(ctx.Diagnostics.Ok()).To(BeFalse())
			Expect(ctx.Diagnostics.String()).To(ContainSubstring("0-255"))
		})
	})

	Describe("Grouped Form", func() {
		It(
			"Should parse grouped authority with default only",
			func(specCtx SpecContext) {
				prog := MustSucceed(parser.Parse(`authority (200)`))
				ctx := acontext.NewRoot(specCtx, prog, root)
				config := authority.Analyze(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
				Expect(config.Default).ToNot(BeNil())
				Expect(*config.Default).To(Equal(uint8(200)))
			},
		)

		It(
			"Should parse grouped authority with default and channel overrides",
			func(specCtx SpecContext) {
				prog := MustSucceed(parser.Parse(`authority (200 valve 100 vent 150)`))
				ctx := acontext.NewRoot(specCtx, prog, root)
				config := authority.Analyze(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
				Expect(config.Default).ToNot(BeNil())
				Expect(*config.Default).To(Equal(uint8(200)))
				Expect(config.Channels).To(HaveLen(2))
				Expect(config.Channels[100]).To(Equal(uint8(100)))
				Expect(config.Channels[200]).To(Equal(uint8(150)))
			},
		)

		It(
			"Should parse grouped authority with channel overrides only",
			func(specCtx SpecContext) {
				prog := MustSucceed(parser.Parse(`authority (valve 100)`))
				ctx := acontext.NewRoot(specCtx, prog, root)
				config := authority.Analyze(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
				Expect(config.Default).To(BeNil())
				Expect(config.Channels).To(HaveLen(1))
				Expect(config.Channels[100]).To(Equal(uint8(100)))
			},
		)

		It("Should parse empty grouped authority", func(specCtx SpecContext) {
			prog := MustSucceed(parser.Parse(`authority ()`))
			ctx := acontext.NewRoot(specCtx, prog, root)
			config := authority.Analyze(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			Expect(config.Default).To(BeNil())
			Expect(config.Channels).To(BeNil())
		})
	})

	Describe("Validation", func() {
		It(
			"Should reject multiple default authority values (simple form)",
			func(specCtx SpecContext) {
				prog := MustSucceed(parser.Parse("authority 200\nauthority 100"))
				ctx := acontext.NewRoot(specCtx, prog, root)
				authority.Analyze(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(
					ctx.Diagnostics.String(),
				).To(ContainSubstring("[E5001]: multiple default"))
			},
		)

		It(
			"Should reject multiple default authority values (grouped form)",
			func(specCtx SpecContext) {
				prog := MustSucceed(parser.Parse(`authority (200 100)`))
				ctx := acontext.NewRoot(specCtx, prog, root)
				authority.Analyze(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(
					ctx.Diagnostics.String(),
				).To(ContainSubstring("multiple default"))
			},
		)

		It("Should reject duplicate channel entries", func(specCtx SpecContext) {
			prog := MustSucceed(parser.Parse(`authority (valve 100 valve 200)`))
			ctx := acontext.NewRoot(specCtx, prog, root)
			authority.Analyze(ctx)
			Expect(ctx.Diagnostics.Ok()).To(BeFalse())
			Expect(ctx.Diagnostics.String()).To(ContainSubstring("duplicate"))
		})

		It(
			"Should reject a bare name and a path that name one channel",
			func(specCtx SpecContext) {
				pt01 := symbol.Symbol{
					Name: "pt_01",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F64()),
					ID:   300,
				}
				inStand := pt01
				inStand.Name = "stand.pt_01"
				prog := MustSucceed(
					parser.Parse(`authority (pt_01 200 stand.pt_01 100)`),
				)
				ctx := acontext.NewRoot(
					specCtx,
					prog,
					NewRoot(StaticResolver{pt01, inStand}),
				)
				config := authority.Analyze(ctx)
				Expect(ctx.Diagnostics.String()).To(
					ContainSubstring("duplicate authority: 'stand.pt_01'"),
				)
				Expect(config.Channels).To(Equal(map[uint32]uint8{300: 200}))
			},
		)

		It(
			"Should reject a channel and its alias as duplicates",
			func(specCtx SpecContext) {
				prog := MustSucceed(parser.Parse(`
				authority (cmd 150 valve 100)
				cmd := valve
			`))
				ctx := acontext.NewRoot(specCtx, prog, root)
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
				config := authority.Analyze(ctx)
				Expect(ctx.Diagnostics.String()).To(
					ContainSubstring(
						"duplicate authority: 'valve' is the same channel as 'cmd'",
					),
				)
				Expect(config.Channels).To(Equal(map[uint32]uint8{100: 150}))
			},
		)

		DescribeTable(
			"Should reject an entry that names a symbol that is not a channel",
			func(specCtx SpecContext, name, declaration string) {
				// Only a channel that a variable hides gets a note.
				notes := 0
				if name == "valve" {
					notes = 1
				}
				source := "import math\nauthority (" + name + " 100)\n" + declaration
				ctx := acontext.NewRoot(
					specCtx,
					MustSucceed(parser.Parse(source)),
					symbol.NewRoot(StaticResolver(channels), stl.NewSymbols()),
				)
				analyzer.AnalyzeProgram(ctx)
				Expect(ctx.Diagnostics.Errors()).To(BeEmpty())
				config := authority.Analyze(ctx)
				Expect(ctx.Diagnostics.Errors()).To(HaveExactElements(And(
					HaveField("Code", codes.ChannelExpected.Code),
					HaveField(
						"Message",
						"channel expected: "+name+" is not a channel",
					),
					HaveField("Notes", HaveLen(notes)),
				)))
				Expect(config.Channels).To(BeNil())
			},
			Entry("a variable with a value", "x", "x := 5"),
			Entry("the second variable of a program", "y", "x := 5\ny := 6"),
			Entry("a variable with the name of a channel", "valve", "valve := 5"),
			Entry("a calculation", "x", "x := valve * 2"),
			Entry("a variable that holds a calculation", "y", "x := valve * 2\ny := x"),
			Entry("a function", "f", "func f() {\n}"),
			Entry("a deprecated global function", "set_authority", ""),
			Entry("a stage", "run", "stage run() {\n    1.0 -> valve\n}"),
			Entry(
				"a sequence",
				"run",
				"sequence run() {\n    stage a {\n        1.0 -> valve\n    }\n}",
			),
			Entry(
				"a copy of a stage",
				"r",
				"stage run() {\n    1.0 -> valve\n}\nr := run()",
			),
			Entry("a module", "math", ""),
			Entry("a module member", "math.inf", ""),
		)

		It("Should tell how to name a channel that a variable hides", func(
			specCtx SpecContext,
		) {
			analyze := func(entry string) (ir.Authorities, *diagnostics.Diagnostics) {
				GinkgoHelper()
				ctx := acontext.NewRoot(
					specCtx,
					MustSucceed(parser.Parse("authority ("+entry+" 100)\nvalve := 5")),
					NewRoot(nil, channels...),
				)
				analyzer.AnalyzeProgram(ctx)
				return authority.Analyze(ctx), ctx.Diagnostics
			}
			_, diag := analyze("valve")
			Expect(*diag).To(HaveLen(1))
			Expect((*diag)[0].Notes).To(HaveExactElements(
				HaveField("Message", "to name a channel, write 'valve'"),
			))
			config, diag := analyze("'valve'")
			Expect(diag).To(HaveNoDiagnostics())
			Expect(config.Channels).To(Equal(map[uint32]uint8{100: 100}))
		})

		It("Should report a variable whose declaration fails once", func(
			specCtx SpecContext,
		) {
			prog := MustSucceed(parser.Parse("authority (cmd 100)\ncmd := missing"))
			ctx := acontext.NewRoot(specCtx, prog, root)
			analyzer.AnalyzeProgram(ctx)
			Expect(*ctx.Diagnostics).To(HaveLen(1))
			config := authority.Analyze(ctx)
			Expect(*ctx.Diagnostics).To(HaveLen(1))
			Expect(config.Channels).To(BeNil())
		})

		It("Should report a failed lookup of the channel of an alias", func(
			specCtx SpecContext,
		) {
			prog := MustSucceed(parser.Parse("authority (cmd 100)\ncmd := valve"))
			ctx := acontext.NewRoot(
				specCtx,
				prog,
				NewRoot(failedKeys{StaticResolver(channels)}),
			)
			analyzer.AnalyzeProgram(ctx)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			config := authority.Analyze(ctx)
			Expect(*ctx.Diagnostics).To(HaveExactElements(
				HaveField("Message", ContainSubstring("lookup failed")),
			))
			Expect(config.Channels).To(BeNil())
		})

		DescribeTable(
			"Should give a fix that removes the second authority",
			func(specCtx SpecContext, source, fixed string) {
				ctx := acontext.NewRoot(
					specCtx,
					MustSucceed(parser.Parse(source)),
					root,
				)
				authority.Analyze(ctx)
				Expect(*ctx.Diagnostics).To(HaveLen(1))
				fixes := (*ctx.Diagnostics)[0].Fixes
				Expect(fixes).To(HaveLen(1))
				Expect(fixes[0].Title).To(Equal("Remove authority"))
				Expect(testutil.ApplyFix(source, fixes[0])).To(Equal(fixed))
			},
			Entry(
				"second default value",
				"authority 200\nauthority 100\n",
				"authority 200\n",
			),
			Entry(
				"second default value in a block",
				"authority (\n    200\n    100\n)\n",
				"authority (\n    200\n)\n",
			),
			Entry(
				"second value of a channel",
				"authority (\n    valve 100\n    valve 200\n)\n",
				"authority (\n    valve 100\n)\n",
			),
			Entry(
				"second value of a channel on one line",
				"authority (valve 100 valve 200)",
				"authority (valve 100 )",
			),
		)

		It("Should reject non-existent channel", func(specCtx SpecContext) {
			prog := MustSucceed(parser.Parse(`authority (nonexistent 100)`))
			ctx := acontext.NewRoot(specCtx, prog, root)
			authority.Analyze(ctx)
			Expect(ctx.Diagnostics.Ok()).To(BeFalse())
			Expect(ctx.Diagnostics.String()).To(ContainSubstring("not found"))
		})

		It(
			"Should reject authority block after function declaration",
			func(specCtx SpecContext) {
				prog := MustSucceed(parser.Parse(`
				func test() {}
				authority 200
			`))
				ctx := acontext.NewRoot(specCtx, prog, root)
				authority.Analyze(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(ctx.Diagnostics.String()).To(ContainSubstring("before"))
			},
		)

		It(
			"Should allow an import block before the authority declaration",
			func(specCtx SpecContext) {
				prog := MustSucceed(parser.Parse(`
				import time
				authority 200
			`))
				ctx := acontext.NewRoot(specCtx, prog, root)
				config := authority.Analyze(ctx)
				Expect(ctx.Diagnostics.String()).ToNot(ContainSubstring("before"))
				Expect(config.Default).ToNot(BeNil())
				Expect(*config.Default).To(Equal(uint8(200)))
			},
		)

		It(
			"Should allow multiple imports before the authority declaration",
			func(specCtx SpecContext) {
				prog := MustSucceed(parser.Parse(`
				import time
				import math
				authority 200
			`))
				ctx := acontext.NewRoot(specCtx, prog, root)
				config := authority.Analyze(ctx)
				Expect(ctx.Diagnostics.String()).ToNot(ContainSubstring("before"))
				Expect(config.Default).ToNot(BeNil())
				Expect(*config.Default).To(Equal(uint8(200)))
			},
		)

		It(
			"Should still reject authority appearing after a function even with imports first",
			func(specCtx SpecContext) {
				prog := MustSucceed(parser.Parse(`
				import time
				func test() {}
				authority 200
			`))
				ctx := acontext.NewRoot(specCtx, prog, root)
				authority.Analyze(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(ctx.Diagnostics.String()).To(ContainSubstring("before"))
			},
		)

		It(
			"Should reject channel-specific authority value > 255",
			func(specCtx SpecContext) {
				prog := MustSucceed(parser.Parse(`authority (valve 300)`))
				ctx := acontext.NewRoot(specCtx, prog, root)
				authority.Analyze(ctx)
				Expect(ctx.Diagnostics.Ok()).To(BeFalse())
				Expect(ctx.Diagnostics.String()).To(ContainSubstring("0-255"))
			},
		)
	})

	Describe("No Authority", func() {
		It(
			"Should return zero config when no authority blocks exist",
			func(specCtx SpecContext) {
				prog := MustSucceed(parser.Parse(`func test() {}`))
				ctx := acontext.NewRoot(specCtx, prog, root)
				config := authority.Analyze(ctx)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
				Expect(config.Default).To(BeNil())
				Expect(config.Channels).To(BeNil())
			},
		)
	})
})
