// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package program_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/lsp"
	. "github.com/synnaxlabs/arc/lsp/testutil"
	"github.com/synnaxlabs/arc/runtime/node"
	. "github.com/synnaxlabs/arc/stl/testutil"
	"github.com/synnaxlabs/arc/symbol"
	symboltestutil "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/synnax/pkg/service/arc/program"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	. "github.com/synnaxlabs/x/lsp/testutil"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
)

var exitSpec = NodeSpec{
	Type: "exit",
	Inputs: types.Params{
		{Name: "message", Type: types.String()},
		{Name: "variant", Type: types.String()},
	},
}

var _ = Describe("program", func() {
	exitSymbol := func() *symbol.Symbol {
		GinkgoHelper()
		syms := program.NewSymbols()
		Expect(syms).To(HaveLen(1))
		Expect(syms[0].Name).To(Equal("program"))
		Expect(syms[0].Kind).To(Equal(symbol.KindModule))
		exit := syms[0].FindChild("exit")
		Expect(exit).ToNot(BeNil())
		return exit
	}

	Describe("Symbol", func() {
		It("Should hold exit as a flow-only member of the program module", func() {
			sym := exitSymbol()
			Expect(sym.Kind).To(Equal(symbol.KindFunction))
			Expect(sym.Exec).To(Equal(symbol.ExecFlow))
			Expect(sym.Trigger).To(Equal(symbol.TriggerOnly))
			Expect(sym.Parent.Name).To(Equal("program"))
		})

		It("Should take an optional message and variant, and output nothing", func() {
			typ := exitSymbol().Type
			Expect(typ.Inputs).To(HaveLen(2))
			Expect(typ.Inputs[0].Name).To(Equal("message"))
			Expect(typ.Inputs[0].Value).To(Equal(""))
			Expect(typ.Inputs[1].Name).To(Equal("variant"))
			Expect(typ.Inputs[1].Value).To(Equal(""))
			Expect(typ.Outputs).To(BeEmpty())
		})
	})

	Describe("Analysis", func() {
		trigger := symbol.Symbol{
			Name: "done",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.U8()),
			ID:   1,
		}
		analyze := func(ctx context.Context, src string) *diagnostics.Diagnostics {
			GinkgoHelper()
			root := symboltestutil.NewRoot(nil, trigger)
			for _, s := range program.NewSymbols() {
				root.Parent.AddChild(s)
			}
			parsed := MustSucceed(text.Parse(text.Text{Raw: src}))
			_, diags := text.Analyze(ctx, parsed, root)
			return diags
		}

		DescribeTable(
			"Should accept program.exit as a flow sink",
			func(ctx SpecContext, src string) {
				Expect(analyze(ctx, "import program\n"+src)).To(HaveNoDiagnostics())
			},
			Entry("top-level flow", `done != 0 => program.exit()`),
			Entry(
				"empty variant",
				`done != 0 => program.exit(message="x", variant="")`,
			),
			Entry("empty positional variant", `done != 0 => program.exit("x", "")`),
			Entry(
				"named arguments",
				`done != 0 => program.exit(message="Burn complete", variant="error")`,
			),
			Entry("stage", `sequence main() { stage s { done != 0 => program.exit() } }
done != 0 => main()`),
			Entry("sequence step", `sequence main() { stage s { done != 0 => next }
program.exit(message="Done") }
done != 0 => main()`),
		)

		It("Should reject program.exit without an import", func(ctx SpecContext) {
			diags := analyze(ctx, `done => program.exit()`)
			Expect(diags.Ok()).To(BeFalse())
			Expect(diags.Errors()[0].Message).
				To(ContainSubstring("undefined symbol: program"))
		})

		It("Should reject program.exit inside a function body", func(ctx SpecContext) {
			diags := analyze(ctx, "import program\nfunc f() {\n\tprogram.exit()\n}")
			Expect(diags.Ok()).To(BeFalse())
			Expect(diags.Errors()[0].Code).To(Equal(codes.NotCallable.Code))
			Expect(diags.Errors()[0].Message).
				To(ContainSubstring("cannot be called inside a func block"))
		})

		It("Should reject an unknown variant literal", func(ctx SpecContext) {
			diags := analyze(
				ctx,
				`import program
done => program.exit(message="x", variant="bogus")`,
			)
			Expect(diags.Ok()).To(BeFalse())
			Expect(diags.Errors()[0].Code).To(Equal(codes.FuncArgValue.Code))
			Expect(diags.Errors()[0].Message).
				To(ContainSubstring(`"bogus" is not a valid status variant`))
		})

		It("Should reject an unknown positional variant", func(ctx SpecContext) {
			diags := analyze(
				ctx,
				"import program\ndone => program.exit(\"x\", \"bogus\")",
			)
			Expect(diags.Ok()).To(BeFalse())
			Expect(diags.Errors()[0].Code).To(Equal(codes.FuncArgValue.Code))
		})
	})

	Describe("LSP", func() {
		open := func(ctx SpecContext, src string) *lsp.Server {
			GinkgoHelper()
			server, docURI := SetupTestServer(lsp.Config{
				NewRoot: func() *symbol.Symbol {
					return symbol.NewRoot(nil, program.NewSymbols())
				},
			})
			OpenArcDocument(server, ctx, docURI, src)
			return server
		}

		It("Should show the doc of exit on hover", func(ctx SpecContext) {
			server := open(
				ctx,
				"import program\n\nsequence main() {\n    program.exit()\n}",
			)
			Expect(HoverContents(Hover(server, ctx, "file:///test.arc", 3, 13))).
				To(ContainSubstring("Stops the task that runs the program"))
		})

		It("Should complete exit as a member of program", func(ctx SpecContext) {
			server := open(ctx, "import program\nprogram.ex")
			items := Completion(server, ctx, "file:///test.arc", 1, 10).Items
			Expect(HasCompletion(items, "exit")).To(BeTrue())
		})
	})

	Describe("Node", func() {
		newExitModule := func(exit *program.ExitState) node.Factory {
			GinkgoHelper()
			return MustSucceed(program.NewModule(program.ModuleConfig{Exit: exit}))
		}

		It("Should ask for no exit before it runs", func() {
			_, ok := (&program.ExitState{}).Requested()
			Expect(ok).To(BeFalse())
		})

		It("Should record the exit that it asks for", func(ctx SpecContext) {
			exit := &program.ExitState{}
			n := MustSucceed(
				newExitModule(exit).Create(exitSpec.Config("Done", "info")),
			)
			n.Next(node.Context{Context: ctx})
			Expect(MustBeOK(exit.Requested())).To(Equal(program.Exit{
				Message: "Done",
				Variant: status.VariantInfo,
			}))
		})

		It("Should keep the first exit of a program", func(ctx SpecContext) {
			exit := &program.ExitState{}
			mod := newExitModule(exit)
			first := MustSucceed(mod.Create(exitSpec.Config("first", "")))
			second := MustSucceed(mod.Create(exitSpec.Config("second", "")))
			first.Next(node.Context{Context: ctx})
			second.Next(node.Context{Context: ctx})
			Expect(MustBeOK(exit.Requested()).Message).To(Equal("first"))
		})

		It("Should name its module program", func() {
			Expect(newExitModule(&program.ExitState{})).
				To(HaveField("ModuleName()", "program"))
		})

		It("Should fail to open without an exit state", func() {
			Expect(program.NewModule(program.ModuleConfig{})).Error().
				To(MatchError(ContainSubstring("exit")))
		})

		It("Should not create a node of another type", func() {
			Expect(newExitModule(&program.ExitState{}).Create(
				node.Config{Node: ir.Node{Type: "set"}},
			)).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should fail to create an exit node without its inputs", func() {
			cfg := node.Config{Node: ir.Node{Type: "exit"}}
			Expect(newExitModule(&program.ExitState{}).Create(cfg)).Error().
				To(MatchError(ContainSubstring("program.exit inputs")))
		})
	})
})
