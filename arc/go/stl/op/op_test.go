// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package op_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/stl/op"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// runBinary feeds lhs and rhs into one cycle of the operator t and returns the
// operator's node.
func runBinary(
	ctx SpecContext,
	t string,
	lhs, lhsTime, rhs, rhsTime telem.Series,
) *node.State {
	GinkgoHelper()
	g := graph.Graph{
		Nodes: []graph.Node{{Key: "lhs"}, {Key: "rhs"}, {Key: "op"}},
		Inputs: map[string]msgpack.EncodedJSON{
			"lhs": {"type": "lhs"},
			"rhs": {"type": "rhs"},
			"op":  {"type": t},
		},
		Edges: graph.Edges{
			{
				Source: ir.Handle{Node: "lhs", Param: ir.DefaultOutputParam},
				Target: ir.Handle{Node: "op", Param: ir.LHSInputParam},
			},
			{
				Source: ir.Handle{Node: "rhs", Param: ir.DefaultOutputParam},
				Target: ir.Handle{Node: "op", Param: ir.RHSInputParam},
			},
		},
		Functions: []ir.Function{source("lhs", lhs), source("rhs", rhs)},
	}
	return run(ctx, g, t, map[string][2]telem.Series{
		"lhs": {lhs, lhsTime},
		"rhs": {rhs, rhsTime},
	})
}

// runUnary feeds input into one cycle of the operator t and returns the operator's
// node.
func runUnary(ctx SpecContext, t string, input, inputTime telem.Series) *node.State {
	GinkgoHelper()
	g := graph.Graph{
		Nodes: []graph.Node{{Key: "input"}, {Key: "op"}},
		Inputs: map[string]msgpack.EncodedJSON{
			"input": {"type": "input"},
			"op":    {"type": t},
		},
		Edges: graph.Edges{{
			Source: ir.Handle{Node: "input", Param: ir.DefaultOutputParam},
			Target: ir.Handle{Node: "op", Param: ir.DefaultInputParam},
		}},
		Functions: []ir.Function{source("input", input)},
	}
	return run(ctx, g, t, map[string][2]telem.Series{"input": {input, inputTime}})
}

func source(key string, s telem.Series) ir.Function {
	return ir.Function{
		Key: key,
		Outputs: types.Params{
			{Name: ir.DefaultOutputParam, Type: types.FromTelem(s.DataType)},
		},
	}
}

// run marks each source node fresh with its data and time series, runs the operator t
// once, and checks that it changed its output.
func run(
	ctx SpecContext,
	g graph.Graph,
	t string,
	sources map[string][2]telem.Series,
) *node.State {
	GinkgoHelper()
	analyzed, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
	Expect(diagnostics).To(HaveNoDiagnostics())
	s := MustSucceed(node.New(analyzed))
	for key, series := range sources {
		n := s.Node(key)
		*n.Output(0) = series[0]
		*n.OutputTime(0) = series[1]
		n.MarkFresh(0)
	}
	c := MustSucceed(op.NewHost().Create(node.Config{
		Node:  ir.Node{Type: t},
		State: s.Node("op"),
	}))
	changed := make(set.Set[int])
	c.Next(node.Context{Context: ctx, MarkChanged: func(i int) { changed.Add(i) }})
	Expect(changed.Contains(0)).To(BeTrue())
	return s.Node("op")
}

var _ = Describe("OP", func() {
	DescribeTable(
		"Outputs",
		func(
			ctx SpecContext, t string, lhs, lhsTime, rhs, rhsTime, output, outputTime telem.Series,
		) {
			n := runBinary(ctx, t, lhs, lhsTime, rhs, rhsTime)
			Expect(*n.Output(0)).To(MatchSeries(output))
			Expect(*n.OutputTime(0)).To(MatchSeries(outputTime))
		},
		Entry(
			"Broadcasts the rhs and takes its time when the rhs is longer",
			"gt",
			telem.NewSeriesV[float32](2),
			telem.NewSeriesSecondsTSV(99),
			telem.NewSeriesV[float32](1, 2, 3),
			telem.NewSeriesSecondsTSV(7, 8, 9),
			telem.NewSeriesV[bool](true, false, false),
			telem.NewSeriesSecondsTSV(7, 8, 9),
		),
		Entry(
			"Timestamp GT",
			"gt",
			telem.NewSeriesSecondsTSV(1, 5),
			telem.NewSeriesSecondsTSV(1, 2),
			telem.NewSeriesSecondsTSV(3, 3),
			telem.NewSeriesSecondsTSV(1, 2),
			telem.NewSeriesV[bool](false, true),
			telem.NewSeriesSecondsTSV(1, 2),
		),
		Entry(
			"Timestamp GE",
			"ge",
			telem.NewSeriesSecondsTSV(5, 3, 1),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesSecondsTSV(3, 3, 3),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[bool](true, true, false),
			telem.NewSeriesSecondsTSV(1, 2, 3),
		),
		Entry(
			"Timestamp LT",
			"lt",
			telem.NewSeriesSecondsTSV(5, 3, 1),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesSecondsTSV(3, 3, 3),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[bool](false, false, true),
			telem.NewSeriesSecondsTSV(1, 2, 3),
		),
		Entry(
			"Timestamp LE",
			"le",
			telem.NewSeriesSecondsTSV(5, 3, 1),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesSecondsTSV(3, 3, 3),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[bool](false, true, true),
			telem.NewSeriesSecondsTSV(1, 2, 3),
		),
		Entry(
			"Timestamp EQ",
			"eq",
			telem.NewSeriesSecondsTSV(5, 3, 1),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesSecondsTSV(3, 3, 3),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[bool](false, true, false),
			telem.NewSeriesSecondsTSV(1, 2, 3),
		),
		Entry(
			"Timestamp NE",
			"ne",
			telem.NewSeriesSecondsTSV(5, 3, 1),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesSecondsTSV(3, 3, 3),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[bool](true, false, true),
			telem.NewSeriesSecondsTSV(1, 2, 3),
		),
		Entry(
			"Keeps the lhs time when both inputs are the same length",
			"gt",
			telem.NewSeriesV[float32](2, 2, 2),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[float32](1, 2, 3),
			telem.NewSeriesSecondsTSV(7, 8, 9),
			telem.NewSeriesV[bool](true, false, false),
			telem.NewSeriesSecondsTSV(1, 2, 3),
		),
		Entry(
			"Float32 GE",
			"ge",
			telem.NewSeriesV[float32](1, 2, 3),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[float32](0, 1, 5),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[bool](true, true, false),
			telem.NewSeriesSecondsTSV(1, 2, 3),
		),
		Entry(
			"Float64 GE",
			"ge",
			telem.NewSeriesV[float64](2.5, 3.5, 1.5),
			telem.NewSeriesSecondsTSV(10, 20, 30),
			telem.NewSeriesV[float64](2.5, 3.0, 2.0),
			telem.NewSeriesSecondsTSV(10, 20, 30),
			telem.NewSeriesV[bool](true, true, false),
			telem.NewSeriesSecondsTSV(10, 20, 30),
		),
		Entry(
			"Int64 GE",
			"ge",
			telem.NewSeriesV[int64](10, 20, 30),
			telem.NewSeriesSecondsTSV(5, 10, 15),
			telem.NewSeriesV[int64](5, 20, 35),
			telem.NewSeriesSecondsTSV(5, 10, 15),
			telem.NewSeriesV[bool](true, true, false),
			telem.NewSeriesSecondsTSV(5, 10, 15),
		),
		Entry(
			"Uint32 GE",
			"ge",
			telem.NewSeriesV[uint32](100, 200, 150),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[uint32](100, 150, 200),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[bool](true, true, false),
			telem.NewSeriesSecondsTSV(1, 2, 3),
		),
		Entry(
			"Float32 GT",
			"gt",
			telem.NewSeriesV[float32](5, 10, 15),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[float32](4, 10, 16),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[bool](true, false, false),
			telem.NewSeriesSecondsTSV(1, 2, 3),
		),
		Entry(
			"Int32 GT",
			"gt",
			telem.NewSeriesV[int32](50, 60, 70),
			telem.NewSeriesSecondsTSV(10, 20, 30),
			telem.NewSeriesV[int32](40, 60, 80),
			telem.NewSeriesSecondsTSV(10, 20, 30),
			telem.NewSeriesV[bool](true, false, false),
			telem.NewSeriesSecondsTSV(10, 20, 30),
		),
		Entry(
			"Uint64 GT",
			"gt",
			telem.NewSeriesV[uint64](1000, 2000, 3000),
			telem.NewSeriesSecondsTSV(5, 10, 15),
			telem.NewSeriesV[uint64](999, 2000, 3001),
			telem.NewSeriesSecondsTSV(5, 10, 15),
			telem.NewSeriesV[bool](true, false, false),
			telem.NewSeriesSecondsTSV(5, 10, 15),
		),
		Entry(
			"Float64 LE",
			"le",
			telem.NewSeriesV[float64](1.5, 2.5, 3.5),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[float64](2.0, 2.5, 3.0),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[bool](true, true, false),
			telem.NewSeriesSecondsTSV(1, 2, 3),
		),
		Entry(
			"Int16 LE",
			"le",
			telem.NewSeriesV[int16](10, 20, 30),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[int16](15, 20, 25),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[bool](true, true, false),
			telem.NewSeriesSecondsTSV(1, 2, 3),
		),
		Entry(
			"Uint16 LE",
			"le",
			telem.NewSeriesV[uint16](100, 200, 300),
			telem.NewSeriesSecondsTSV(5, 10, 15),
			telem.NewSeriesV[uint16](150, 200, 250),
			telem.NewSeriesSecondsTSV(5, 10, 15),
			telem.NewSeriesV[bool](true, true, false),
			telem.NewSeriesSecondsTSV(5, 10, 15),
		),
		Entry(
			"Float32 LT",
			"lt",
			telem.NewSeriesV[float32](1.0, 2.0, 3.0),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[float32](2.0, 2.0, 2.0),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[bool](true, false, false),
			telem.NewSeriesSecondsTSV(1, 2, 3),
		),
		Entry(
			"Int8 LT",
			"lt",
			telem.NewSeriesV[int8](5, 10, 15),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[int8](10, 10, 10),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[bool](true, false, false),
			telem.NewSeriesSecondsTSV(1, 2, 3),
		),
		Entry(
			"Uint8 LT",
			"lt",
			telem.NewSeriesV[uint8](1, 2, 3),
			telem.NewSeriesSecondsTSV(10, 20, 30),
			telem.NewSeriesV[uint8](2, 2, 2),
			telem.NewSeriesSecondsTSV(10, 20, 30),
			telem.NewSeriesV[bool](true, false, false),
			telem.NewSeriesSecondsTSV(10, 20, 30),
		),
		Entry(
			"Float64 EQ",
			"eq",
			telem.NewSeriesV[float64](1.5, 2.5, 3.5),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[float64](1.5, 2.0, 3.5),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[bool](true, false, true),
			telem.NewSeriesSecondsTSV(1, 2, 3),
		),
		Entry(
			"Int64 EQ",
			"eq",
			telem.NewSeriesV[int64](100, 200, 300),
			telem.NewSeriesSecondsTSV(5, 10, 15),
			telem.NewSeriesV[int64](100, 150, 300),
			telem.NewSeriesSecondsTSV(5, 10, 15),
			telem.NewSeriesV[bool](true, false, true),
			telem.NewSeriesSecondsTSV(5, 10, 15),
		),
		Entry(
			"Uint32 EQ",
			"eq",
			telem.NewSeriesV[uint32](50, 60, 70),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[uint32](50, 65, 70),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[bool](true, false, true),
			telem.NewSeriesSecondsTSV(1, 2, 3),
		),
		Entry(
			"Float32 NE",
			"ne",
			telem.NewSeriesV[float32](1.0, 2.0, 3.0),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[float32](1.0, 2.5, 3.0),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[bool](false, true, false),
			telem.NewSeriesSecondsTSV(1, 2, 3),
		),
		Entry(
			"Int32 NE",
			"ne",
			telem.NewSeriesV[int32](10, 20, 30),
			telem.NewSeriesSecondsTSV(5, 10, 15),
			telem.NewSeriesV[int32](10, 25, 30),
			telem.NewSeriesSecondsTSV(5, 10, 15),
			telem.NewSeriesV[bool](false, true, false),
			telem.NewSeriesSecondsTSV(5, 10, 15),
		),
		Entry(
			"Uint64 NE",
			"ne",
			telem.NewSeriesV[uint64](1000, 2000, 3000),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[uint64](1000, 2500, 3000),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[bool](false, true, false),
			telem.NewSeriesSecondsTSV(1, 2, 3),
		),
		Entry(
			"Bool OR - all false",
			"or",
			telem.NewSeriesV[bool](false, false, false),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[bool](false, false, false),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[bool](false, false, false),
			telem.NewSeriesSecondsTSV(1, 2, 3),
		),
		Entry(
			"Bool OR - all true",
			"or",
			telem.NewSeriesV[bool](true, true, true),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[bool](true, true, true),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[bool](true, true, true),
			telem.NewSeriesSecondsTSV(1, 2, 3),
		),
		Entry(
			"Bool OR - mixed",
			"or",
			telem.NewSeriesV[bool](false, true, false, true),
			telem.NewSeriesSecondsTSV(1, 2, 3, 4),
			telem.NewSeriesV[bool](false, false, true, true),
			telem.NewSeriesSecondsTSV(1, 2, 3, 4),
			telem.NewSeriesV[bool](false, true, true, true),
			telem.NewSeriesSecondsTSV(1, 2, 3, 4),
		),
		Entry(
			"Bool OR - first true",
			"or",
			telem.NewSeriesV[bool](true, true, true),
			telem.NewSeriesSecondsTSV(5, 10, 15),
			telem.NewSeriesV[bool](false, false, false),
			telem.NewSeriesSecondsTSV(5, 10, 15),
			telem.NewSeriesV[bool](true, true, true),
			telem.NewSeriesSecondsTSV(5, 10, 15),
		),
		Entry(
			"Bool OR - second true",
			"or",
			telem.NewSeriesV[bool](false, false, false),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[bool](true, true, true),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[bool](true, true, true),
			telem.NewSeriesSecondsTSV(1, 2, 3),
		),
		Entry(
			"Bool AND - all false",
			"and",
			telem.NewSeriesV[bool](false, false, false),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[bool](false, false, false),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[bool](false, false, false),
			telem.NewSeriesSecondsTSV(1, 2, 3),
		),
		Entry(
			"Bool AND - all true",
			"and",
			telem.NewSeriesV[bool](true, true, true),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[bool](true, true, true),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[bool](true, true, true),
			telem.NewSeriesSecondsTSV(1, 2, 3),
		),
		Entry(
			"Bool AND - mixed",
			"and",
			telem.NewSeriesV[bool](false, true, false, true),
			telem.NewSeriesSecondsTSV(1, 2, 3, 4),
			telem.NewSeriesV[bool](false, false, true, true),
			telem.NewSeriesSecondsTSV(1, 2, 3, 4),
			telem.NewSeriesV[bool](false, false, false, true),
			telem.NewSeriesSecondsTSV(1, 2, 3, 4),
		),
		Entry(
			"Bool AND - first false",
			"and",
			telem.NewSeriesV[bool](false, false, false),
			telem.NewSeriesSecondsTSV(5, 10, 15),
			telem.NewSeriesV[bool](true, true, true),
			telem.NewSeriesSecondsTSV(5, 10, 15),
			telem.NewSeriesV[bool](false, false, false),
			telem.NewSeriesSecondsTSV(5, 10, 15),
		),
		Entry(
			"Bool AND - second false",
			"and",
			telem.NewSeriesV[bool](true, true, true),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[bool](false, false, false),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[bool](false, false, false),
			telem.NewSeriesSecondsTSV(1, 2, 3),
		),
	)
	DescribeTable(
		"Unary Outputs",
		func(
			ctx SpecContext, t string, input, inputTime, output, outputTime telem.Series,
		) {
			n := runUnary(ctx, t, input, inputTime)
			Expect(*n.Output(0)).To(MatchSeries(output))
			Expect(*n.OutputTime(0)).To(MatchSeries(outputTime))
		},
		Entry(
			"Bool NOT - all false",
			"not",
			telem.NewSeriesV[bool](false, false, false),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[bool](true, true, true),
			telem.NewSeriesSecondsTSV(1, 2, 3),
		),
		Entry(
			"Bool NOT - all true",
			"not",
			telem.NewSeriesV[bool](true, true, true),
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[bool](false, false, false),
			telem.NewSeriesSecondsTSV(1, 2, 3),
		),
		Entry(
			"Bool NOT - mixed",
			"not",
			telem.NewSeriesV[bool](false, true, false, true),
			telem.NewSeriesSecondsTSV(1, 2, 3, 4),
			telem.NewSeriesV[bool](true, false, true, false),
			telem.NewSeriesSecondsTSV(1, 2, 3, 4),
		),
	)
	Describe("Edge Cases", func() {
		It("Should handle lhs longer than rhs", func(ctx SpecContext) {
			n := runBinary(
				ctx,
				"ge",
				telem.NewSeriesV[float32](1, 2, 3, 4, 5, 6, 7),
				telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6, 7),
				telem.NewSeriesV[float32](2, 3, 4),
				telem.NewSeriesSecondsTSV(1, 2, 3),
			)
			Expect(n.Output(0).Len()).To(Equal(int64(7)))
		})
		It("Should handle rhs longer than lhs", func(ctx SpecContext) {
			n := runBinary(
				ctx,
				"eq",
				telem.NewSeriesV[int16](10, 20),
				telem.NewSeriesSecondsTSV(5, 10),
				telem.NewSeriesV[int16](10, 20, 30, 40, 50),
				telem.NewSeriesSecondsTSV(5, 10, 15, 20, 25),
			)
			Expect(n.Output(0).Len()).To(Equal(int64(5)))
		})

		It("Should handle logical OR with mismatched lengths", func(ctx SpecContext) {
			n := runBinary(
				ctx,
				"or",
				telem.NewSeriesV[bool](false, true, false, true, true),
				telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5),
				telem.NewSeriesV[bool](true, false),
				telem.NewSeriesSecondsTSV(1, 2),
			)
			Expect(n.Output(0).Len()).To(Equal(int64(5)))
		})

		It("Should handle logical AND with mismatched lengths", func(ctx SpecContext) {
			n := runBinary(
				ctx,
				"and",
				telem.NewSeriesV[bool](true, true),
				telem.NewSeriesSecondsTSV(1, 2),
				telem.NewSeriesV[bool](true, false, true, true, false),
				telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5),
			)
			Expect(n.Output(0).Len()).To(Equal(int64(5)))
		})

		It("Should handle logical OR with single values", func(ctx SpecContext) {
			n := runBinary(
				ctx,
				"or",
				telem.NewSeriesV[bool](false),
				telem.NewSeriesSecondsTSV(1),
				telem.NewSeriesV[bool](true),
				telem.NewSeriesSecondsTSV(1),
			)
			Expect(*n.Output(0)).To(MatchSeries(telem.NewSeriesV[bool](true)))
		})

		It("Should handle logical AND with single values", func(ctx SpecContext) {
			n := runBinary(
				ctx,
				"and",
				telem.NewSeriesV[bool](true),
				telem.NewSeriesSecondsTSV(1),
				telem.NewSeriesV[bool](true),
				telem.NewSeriesSecondsTSV(1),
			)
			Expect(*n.Output(0)).To(MatchSeries(telem.NewSeriesV[bool](true)))
		})
	})
})

var _ = Describe("Literal inputs", func() {
	It(
		"Should stamp the edge-fed input's time, not the literal's",
		func(ctx SpecContext) {
			g := graph.Graph{
				Nodes: []graph.Node{{Key: "rhs"}, {Key: "op"}},
				Inputs: map[string]msgpack.EncodedJSON{
					"rhs": {"type": "rhs"},
					"op":  {"type": "gt", "a": 5.0},
				},
				Edges: graph.Edges{
					{
						Source: ir.Handle{Node: "rhs", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "op", Param: ir.RHSInputParam},
					},
				},
				Functions: []ir.Function{{
					Key: "rhs",
					Outputs: types.Params{
						{Name: ir.DefaultOutputParam, Type: types.F64()},
					},
				}},
			}
			analyzed, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
			Expect(diagnostics).To(HaveNoDiagnostics())
			s := MustSucceed(node.New(analyzed))
			rhsNode := s.Node("rhs")
			*rhsNode.Output(0) = telem.NewSeriesV[float64](1)
			*rhsNode.OutputTime(0) = telem.NewSeriesSecondsTSV(777)
			rhsNode.MarkFresh(0)
			c := MustSucceed(op.NewHost().Create(node.Config{
				Node:  analyzed.Nodes.Get("op"),
				State: s.Node("op"),
			}))
			c.Next(node.Context{
				Context:     ctx,
				Now:         1234 * telem.SecondTS,
				MarkChanged: func(int) {},
			})
			Expect(*s.Node("op").OutputTime(0)).
				To(MatchSeries(telem.NewSeriesSecondsTSV(777)))
		},
	)

	It("Should stamp the cycle when every input is a literal", func(ctx SpecContext) {
		prog := ir.IR{Nodes: ir.Nodes{{
			Key:  "op",
			Type: "gt",
			Inputs: types.Params{
				{Name: ir.LHSInputParam, Type: types.F64(), Value: 5.0},
				{Name: ir.RHSInputParam, Type: types.F64(), Value: 1.0},
			},
			Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.U8()}},
		}}}
		s := MustSucceed(node.New(prog))
		c := MustSucceed(op.NewHost().Create(node.Config{
			Node:  prog.Nodes[0],
			State: s.Node("op"),
		}))
		c.Next(node.Context{
			Context:     ctx,
			Now:         1234 * telem.SecondTS,
			MarkChanged: func(int) {},
		})
		Expect(*s.Node("op").OutputTime(0)).
			To(MatchSeries(telem.NewSeriesSecondsTSV(1234)))
	})

	It("Should stamp the cycle when a unary input is a literal", func(ctx SpecContext) {
		prog := ir.IR{Nodes: ir.Nodes{{
			Key:  "op",
			Type: "not",
			Inputs: types.Params{
				{Name: ir.DefaultInputParam, Type: types.U8(), Value: uint8(1)},
			},
			Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.U8()}},
		}}}
		s := MustSucceed(node.New(prog))
		c := MustSucceed(op.NewHost().Create(node.Config{
			Node:  prog.Nodes[0],
			State: s.Node("op"),
		}))
		c.Next(node.Context{
			Context:     ctx,
			Now:         1234 * telem.SecondTS,
			MarkChanged: func(int) {},
		})
		Expect(*s.Node("op").OutputTime(0)).
			To(MatchSeries(telem.NewSeriesSecondsTSV(1234)))
	})
})

var _ = Describe("Construction validation", func() {
	DescribeTable("Should error at construction when an input param is missing",
		func(nodeType string) {
			prog := ir.IR{Nodes: ir.Nodes{{
				Key:     "op",
				Type:    nodeType,
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.F32()}},
			}}}
			s := MustSucceed(node.New(prog))
			cfg := node.Config{Node: prog.Nodes[0], State: s.Node("op")}
			Expect(op.NewHost().Create(cfg)).Error().
				To(MatchError(node.ErrInputNotFound))
		},
		Entry("binary ge", "ge"),
		Entry("logical and", "and"),
		Entry("logical or", "or"),
		Entry("unary not", "not"),
	)
	It("Should error at construction for a data type that is not numeric", func() {
		prog := ir.IR{Nodes: ir.Nodes{{
			Key:  "op",
			Type: "ge",
			Inputs: types.Params{
				{Name: ir.LHSInputParam, Type: types.String(), Value: "a"},
				{Name: ir.RHSInputParam, Type: types.String(), Value: "b"},
			},
			Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.U8()}},
		}}}
		s := MustSucceed(node.New(prog))
		cfg := node.Config{Node: prog.Nodes[0], State: s.Node("op")}
		Expect(op.NewHost().Create(cfg)).Error().
			To(MatchError("the operator ge does not support data type string"))
	})
})
