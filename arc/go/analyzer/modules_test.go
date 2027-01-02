// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package analyzer_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/testutil"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Modules", func() {
	channels := StaticResolver{
		{Name: "in", Kind: symbol.KindChannel, Type: types.Chan(types.U8()), ID: 10},
		{Name: "out", Kind: symbol.KindChannel, Type: types.Chan(types.U8()), ID: 11},
	}
	analyze := func(
		bCtx SpecContext,
		source string,
		module bool,
	) context.Context[parser.IProgramContext] {
		GinkgoHelper()
		prog := MustSucceed(parser.Parse(source))
		ctx := context.NewRoot(bCtx, prog, NewRoot(channels)).WithModule(module)
		analyzer.AnalyzeProgram(ctx)
		return ctx
	}

	Describe("Module rules", func() {
		It("Should reject an authority block in a module", func(bCtx SpecContext) {
			ctx := analyze(bCtx, "authority 255", true)
			Expect(ctx.Diagnostics.String()).To(
				ContainSubstring("[E4006]: a module cannot have an authority block"),
			)
		})

		DescribeTable(
			"Should give a fix that removes an authority block from a module",
			func(bCtx SpecContext, source, fixed string) {
				ctx := analyze(bCtx, source, true)
				var fixes []diagnostics.Fix
				for _, d := range *ctx.Diagnostics {
					if d.Code == codes.ModuleAuthority.Code {
						fixes = append(fixes, d.Fixes...)
					}
				}
				Expect(fixes).To(HaveLen(1))
				Expect(fixes[0].Title).To(Equal("Remove authority block"))
				Expect(testutil.ApplyFix(source, fixes[0])).To(Equal(fixed))
			},
			Entry("one value", "authority 255\nfunc f() {}", "func f() {}"),
			Entry(
				"a block of entries",
				"authority (\n    200\n    out 255\n)\n\nfunc f() {}",
				"\nfunc f() {}",
			),
			Entry("the last line", "authority 255", ""),
		)

		DescribeTable("Should accept an export with the name of a built-in function",
			func(bCtx SpecContext, source string) {
				Expect(analyze(bCtx, source, true).Diagnostics).To(HaveNoDiagnostics())
			},
			Entry("select", "export func select() {v bool} bool { return not v }"),
			Entry("len, which the module calls by its own signature",
				"export func len(x i64) i64 { return x * 2 }\n"+
					"func f() i64 { return len(21) }"),
			Entry("len with no parameters",
				"export func len() i64 { return 0 }\nfunc f() i64 { return len() }"),
		)

		It("Should reject a name of a built-in function with no export", func(
			bCtx SpecContext,
		) {
			ctx := analyze(bCtx, "func len() i64 { return 0 }", true)
			Expect(ctx.Diagnostics.String()).To(ContainSubstring(
				"[E4005]: name conflict: len is the name of a built-in function",
			))
		})

		It("Should reject a top-level flow in a module", func(bCtx SpecContext) {
			ctx := analyze(bCtx, "in -> out", true)
			Expect(ctx.Diagnostics.String()).To(
				ContainSubstring("[E4007]: a module cannot have a top-level flow"),
			)
		})

		DescribeTable(
			"Should give a fix that removes a top-level flow from a module",
			func(bCtx SpecContext, source, fixed string) {
				ctx := analyze(bCtx, source, true)
				var fixes []diagnostics.Fix
				for _, d := range *ctx.Diagnostics {
					if d.Code == codes.ModuleFlow.Code {
						fixes = append(fixes, d.Fixes...)
					}
				}
				Expect(fixes).To(HaveLen(1))
				Expect(fixes[0].Title).To(Equal("Remove flow"))
				Expect(testutil.ApplyFix(source, fixes[0])).To(Equal(fixed))
			},
			Entry("flow before a function", "in -> out\nfunc f() {}", "func f() {}"),
			Entry("flow after a function", "func f() {}\nin -> out\n", "func f() {}\n"),
			Entry("the last line", "in -> out", ""),
		)

		It(
			"Should allow an authority block and a top-level flow outside a module",
			func(bCtx SpecContext) {
				ctx := analyze(bCtx, "authority 255\nin -> out", false)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			},
		)

		It("Should allow a top-level stage with no name outside a module", func(
			bCtx SpecContext,
		) {
			ctx := analyze(bCtx, "stage {\n    1 -> out\n}", false)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
		})

		It("Should reject export outside a module", func(bCtx SpecContext) {
			ctx := analyze(bCtx, "export func f() {}", false)
			Expect(ctx.Diagnostics.String()).To(
				ContainSubstring("export is only valid in a module"),
			)
		})

		DescribeTable(
			"Should give a fix that removes export outside a module",
			func(bCtx SpecContext, source, fixed string) {
				ctx := analyze(bCtx, source, false)
				Expect(*ctx.Diagnostics).To(HaveLen(1))
				fixes := (*ctx.Diagnostics)[0].Fixes
				Expect(fixes).To(HaveLen(1))
				Expect(fixes[0].Title).To(Equal("Remove export"))
				Expect(testutil.ApplyFix(source, fixes[0])).To(Equal(fixed))
			},
			Entry("function", "export func f() {}", "func f() {}"),
			Entry(
				"sequence",
				"export sequence s() { stage a {} }",
				"sequence s() { stage a {} }",
			),
			Entry("stage", "export stage s() {}", "stage s() {}"),
			Entry("variable", "export x := 1", "x := 1"),
			Entry(
				"declaration after another",
				"func g() {}\nexport func f() {}",
				"func g() {}\nfunc f() {}",
			),
			Entry("declaration on the next line", "export\nfunc f() {}", "func f() {}"),
			Entry(
				"comment after export",
				"export // why\nfunc f() {}",
				"// why\nfunc f() {}",
			),
		)

		DescribeTable(
			"Should give a fix that removes export from a declaration with no name",
			func(bCtx SpecContext, source, fixed string) {
				ctx := analyze(bCtx, source, true)
				Expect(*ctx.Diagnostics).To(HaveLen(1))
				Expect((*ctx.Diagnostics)[0].Code).To(Equal(codes.UnnamedExport.Code))
				fixes := (*ctx.Diagnostics)[0].Fixes
				Expect(fixes).To(HaveLen(1))
				Expect(fixes[0].Title).To(Equal("Remove export"))
				result := testutil.ApplyFix(source, fixes[0])
				Expect(result).To(Equal(fixed))
				after := *analyze(bCtx, result, true).Diagnostics
				Expect(after).To(HaveLen(1), after.String())
				Expect(after[0].Code).To(Equal(codes.ModuleFlow.Code))
			},
			Entry(
				"sequence",
				"export sequence { stage s {} }",
				"sequence { stage s {} }",
			),
			Entry("stage", "export stage {}", "stage {}"),
		)

		DescribeTable(
			"Should ask for a name on a top-level stage or sequence with no name",
			func(bCtx SpecContext, source, noun string) {
				diag := *analyze(bCtx, source, true).Diagnostics
				Expect(diag).To(HaveLen(1), diag.String())
				Expect(diag[0].Code).To(Equal(codes.ModuleFlow.Code))
				Expect(diag[0].Message).To(Equal(
					"a module cannot have a top-level flow: a " + noun +
						" in a module needs a name",
				))
				Expect(diag[0].Fixes).To(BeEmpty())
			},
			Entry("stage", "stage {}", "stage"),
			Entry("sequence", "sequence { stage s {} }", "sequence"),
		)

		It("Should reject an unnamed exported declaration", func(bCtx SpecContext) {
			ctx := analyze(bCtx, "export sequence { stage s {} }", true)
			Expect(ctx.Diagnostics.String()).To(
				ContainSubstring("an exported declaration needs a name"),
			)
		})
	})

	Describe("Export marking", func() {
		DescribeTable(
			"Should mark an exported declaration",
			func(bCtx SpecContext, source, name string) {
				ctx := analyze(bCtx, source, true)
				Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
				Expect(ctx.Scope.FindChild(name).Exported).To(BeTrue())
			},
			Entry("function", "export func f() {}", "f"),
			Entry("sequence", "export sequence s() { stage a {} }", "s"),
			Entry("stage", "export stage s() {}", "s"),
			Entry("variable", "export x := 1", "x"),
		)

		It("Should leave an unexported declaration unmarked", func(bCtx SpecContext) {
			ctx := analyze(bCtx, "export func f() {}\nfunc g() {}", true)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			Expect(ctx.Scope.FindChild("g").Exported).To(BeFalse())
		})

		It("Should reject an exported stateful variable", func(bCtx SpecContext) {
			ctx := analyze(bCtx, "export s $= 1", true)
			Expect(ctx.Diagnostics.String()).To(ContainSubstring(
				"stateful variables cannot be declared at the top level",
			))
		})

		It("Should mark an exported struct", func(bCtx SpecContext) {
			ctx := analyze(
				bCtx,
				"export struct tank { level chan u8 }\nstruct pump { level chan u8 }",
				true,
			)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			Expect(ctx.Scope.FindChild("tank").Exported).To(BeTrue())
			Expect(ctx.Scope.FindChild("pump").Exported).To(BeFalse())
		})

		It("Should mark each field of an exported struct variable", func(
			bCtx SpecContext,
		) {
			ctx := analyze(
				bCtx,
				"struct tank { level chan u8, limit u8 }\n"+
					"export a := tank{level = in, limit = 3}\n"+
					"b := tank{level = in, limit = 3}",
				true,
			)
			Expect(ctx.Diagnostics).To(HaveNoDiagnostics())
			Expect(ctx.Scope.FindChild("a").Exported).To(BeTrue())
			Expect(ctx.Scope.FindChild("a.level").Exported).To(BeTrue())
			Expect(ctx.Scope.FindChild("a.limit").Exported).To(BeTrue())
			Expect(ctx.Scope.FindChild("b.level").Exported).To(BeFalse())
		})

		It("Should give a fix that removes export from a struct outside a module", func(
			bCtx SpecContext,
		) {
			source := "export struct tank { level chan u8 }"
			ctx := analyze(bCtx, source, false)
			Expect(*ctx.Diagnostics).To(HaveLen(1), ctx.Diagnostics.String())
			d := (*ctx.Diagnostics)[0]
			Expect(d.Code).To(Equal(codes.ExportOutsideModule.Code))
			Expect(d.Fixes).To(HaveLen(1))
			Expect(d.Fixes[0].Title).To(Equal("Remove export"))
			Expect(testutil.ApplyFix(source, d.Fixes[0])).
				To(Equal("struct tank { level chan u8 }"))
		})
	})
})
