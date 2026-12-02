// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package status_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc"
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
	arcstatus "github.com/synnaxlabs/synnax/pkg/service/arc/status"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/lsp/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var exitSpec = NodeSpec{
	Type: "exit",
	Inputs: types.Params{
		{Name: "message", Type: types.String()},
		{Name: "variant", Type: types.String()},
	},
}

var _ = Describe("exit", func() {
	exitSymbol := func() *symbol.Symbol {
		GinkgoHelper()
		for _, s := range arcstatus.NewSymbols() {
			if s.Name == "exit" {
				return s
			}
		}
		Fail("no exit symbol")
		return nil
	}

	Describe("Symbol", func() {
		It("Should be a flow-only function at the root", func() {
			sym := exitSymbol()
			Expect(sym.Kind).To(Equal(symbol.KindFunction))
			Expect(sym.Exec).To(Equal(symbol.ExecFlow))
			Expect(sym.Trigger).To(Equal(symbol.TriggerOnly))
			Expect(sym.Parent).To(BeNil())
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
			for _, s := range arcstatus.NewSymbols() {
				root.Parent.AddChild(s)
			}
			parsed := MustSucceed(text.Parse(text.Text{Raw: src}))
			_, diags := text.Analyze(ctx, parsed, root)
			return diags
		}

		DescribeTable("Should accept exit as a flow sink",
			func(ctx SpecContext, src string) {
				Expect(analyze(ctx, src).Ok()).To(BeTrue())
			},
			Entry("top-level flow", `done => exit()`),
			Entry(
				"named arguments",
				`done => exit(message="Burn complete", variant="error")`,
			),
			Entry("stage", `sequence main { stage s { done => exit() } }
done => main`),
			Entry("sequence step", `sequence main { stage s { done => next }
exit(message="Done") }
done => main`),
		)

		It("Should reject exit inside a function body", func(ctx SpecContext) {
			diags := analyze(ctx, "func f() {\n\texit()\n}")
			Expect(diags.Ok()).To(BeFalse())
			Expect(diags.Errors()[0].Code).To(Equal(codes.NotCallable.Code))
			Expect(diags.Errors()[0].Message).
				To(ContainSubstring("'exit' cannot be called inside a func block"))
		})

		It("Should reject an unknown variant literal", func(ctx SpecContext) {
			diags := analyze(ctx, `done => exit(message="x", variant="bogus")`)
			Expect(diags.Ok()).To(BeFalse())
			Expect(diags.Errors()[0].Code).To(Equal(codes.FuncArgValue.Code))
			Expect(diags.Errors()[0].Message).
				To(ContainSubstring(`"bogus" is not a valid status variant`))
		})

		It("Should reject an unknown positional variant", func(ctx SpecContext) {
			diags := analyze(ctx, `done => exit("x", "bogus")`)
			Expect(diags.Ok()).To(BeFalse())
			Expect(diags.Errors()[0].Code).To(Equal(codes.FuncArgValue.Code))
		})

		It("Should let a user stage named exit shadow it", func(ctx SpecContext) {
			Expect(analyze(ctx, `sequence main {
    stage fire { done => exit }
    stage exit { }
}
done => main`).Ok()).To(BeTrue())
		})
	})

	Describe("LSP", func() {
		open := func(ctx SpecContext, src string) *lsp.Server {
			GinkgoHelper()
			server, docURI := SetupTestServer(lsp.Config{
				NewRoot: func() *symbol.Symbol {
					return arc.NewRoot(nil, arcstatus.NewSymbols()...)
				},
			})
			OpenArcDocument(server, ctx, docURI, src)
			return server
		}

		It("Should show the doc of exit on hover", func(ctx SpecContext) {
			server := open(ctx, `exit()`)
			Expect(HoverContents(Hover(server, ctx, "file:///test.arc", 0, 1))).
				To(ContainSubstring("Stops the task that runs the program"))
		})

		It("Should complete exit", func(ctx SpecContext) {
			server := open(ctx, `ex`)
			items := Completion(server, ctx, "file:///test.arc", 0, 2).Items
			Expect(HasCompletion(items, "exit")).To(BeTrue())
		})
	})

	Describe("Node", func() {
		newExitModule := func(ctx context.Context, exit *arcstatus.ExitState) node.Factory {
			GinkgoHelper()
			return MustSucceed(arcstatus.NewModule(ctx, arcstatus.ModuleConfig{
				Status:   statSvc,
				Reporter: (&recordingReporter{}).report,
				Exit:     exit,
			}))
		}

		It("Should ask for no exit before it runs", func() {
			_, ok := (&arcstatus.ExitState{}).Requested()
			Expect(ok).To(BeFalse())
		})

		It("Should record the exit that it asks for", func(ctx SpecContext) {
			exit := &arcstatus.ExitState{}
			n := MustSucceed(
				newExitModule(ctx, exit).Create(exitSpec.Config("Done", "info")),
			)
			n.Next(node.Context{Context: ctx})
			Expect(MustBeOk(exit.Requested())).To(Equal(arcstatus.Exit{
				Message: "Done",
				Variant: status.VariantInfo,
			}))
		})

		It("Should keep the first exit of a program", func(ctx SpecContext) {
			exit := &arcstatus.ExitState{}
			mod := newExitModule(ctx, exit)
			first := MustSucceed(mod.Create(exitSpec.Config("first", "")))
			second := MustSucceed(mod.Create(exitSpec.Config("second", "")))
			first.Next(node.Context{Context: ctx})
			second.Next(node.Context{Context: ctx})
			Expect(MustBeOk(exit.Requested()).Message).To(Equal("first"))
		})

		It("Should fail to create an exit node without an exit state", func(
			ctx SpecContext,
		) {
			Expect(newExitModule(ctx, nil).Create(exitSpec.Config("", ""))).Error().
				To(MatchError(ContainSubstring("exit state")))
		})

		It("Should fail to create an exit node without its inputs", func(
			ctx SpecContext,
		) {
			cfg := node.Config{Node: ir.Node{Type: "exit"}}
			Expect(newExitModule(ctx, &arcstatus.ExitState{}).Create(cfg)).Error().
				To(MatchError(ContainSubstring("exit inputs")))
		})
	})
})
