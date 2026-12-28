// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package flow_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer"
	"github.com/synnaxlabs/arc/analyzer/codes"
	acontext "github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Input with a numeric to f64 constraint", func() {
	input := func(t types.Type) types.Params {
		return types.Params{{Name: ir.DefaultInputParam, Type: t}}
	}
	function := func(name string, in types.Type, outputs types.Params) symbol.Symbol {
		return symbol.Symbol{
			Name:    name,
			Kind:    symbol.KindFunction,
			Exec:    symbol.ExecBoth,
			Trigger: symbol.TriggerInput(ir.DefaultInputParam),
			Type: types.Function(types.FunctionProperties{
				Inputs: input(in), Outputs: outputs,
			}),
		}
	}
	analyze := func(ctx SpecContext, source string, t types.Type) diagnostics.Diagnostics {
		GinkgoHelper()
		channel := func(name string, id int) symbol.Symbol {
			return symbol.Symbol{
				Name: name, Kind: symbol.KindChannel, Type: types.Chan(t), ID: id,
			}
		}
		ast := MustSucceed(parser.Parse(source))
		aCtx := acontext.NewRoot(ctx, ast, NewRoot(
			nil,
			function(
				"smooth",
				types.Variable("T", new(types.NumericToF64Constraint())),
				types.Params{{Name: ir.DefaultOutputParam, Type: types.F64()}},
			),
			function("route", t, types.Params{{Name: "high", Type: t}}),
			channel("sensor", 1),
		))
		analyzer.AnalyzeProgram(aCtx)
		return *aCtx.Diagnostics
	}
	DescribeTable("Should reject only an i64 ns value",
		func(ctx SpecContext, source string) {
			Expect(analyze(ctx, source, types.I64())).To(BeEmpty())
			diags := analyze(ctx, source, types.TimeStamp())
			Expect(diags).To(HaveLen(1))
			Expect(diags[0].Code).To(Equal(codes.TypeMismatch.Code))
			Expect(diags[0].Message).To(ContainSubstring("i64 ns"))
		},
		Entry("in a flow node", "sensor -> smooth()"),
		Entry("in a routing table target", `
sensor -> route() -> {
    high: smooth()
}`),
		Entry("in a single invocation", `
sequence main() {
    stage first {
        smooth(input=sensor)
    }
}`),
	)
})
