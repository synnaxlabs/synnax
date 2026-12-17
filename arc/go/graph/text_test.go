// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package graph_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/graph"
	graphtestutil "github.com/synnaxlabs/arc/graph/testutil"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/testutil"
)

var textChannels = StaticResolver{
	{Name: "sensor", Kind: symbol.KindChannel, Type: types.Chan(types.F32()), ID: 1},
	{Name: "valve", Kind: symbol.KindChannel, Type: types.Chan(types.F32()), ID: 2},
	{Name: "vent", Kind: symbol.KindChannel, Type: types.Chan(types.F32()), ID: 3},
	{Name: "armed", Kind: symbol.KindChannel, Type: types.Chan(types.U8()), ID: 4},
	{Name: "alarm", Kind: symbol.KindChannel, Type: types.Chan(types.U8()), ID: 5},
	{Name: "ok", Kind: symbol.KindChannel, Type: types.Chan(types.Bool()), ID: 6},
	{Name: "fault", Kind: symbol.KindChannel, Type: types.Chan(types.Bool()), ID: 7},
}

func textRoot() *symbol.Symbol { return NewRoot(textChannels) }

// convert converts g to text, and checks that the text compiles to the program that g
// compiles to.
func convert(ctx context.Context, g graph.Graph) string {
	GinkgoHelper()
	fromGraph := MustSucceed(arc.CompileGraph(ctx, g, textRoot()))
	text := MustSucceed(graph.ToText(ctx, g, textRoot()))
	fromText := MustSucceed(arc.CompileText(ctx, arc.Text{Raw: text}, textRoot()))
	Expect(
		graphtestutil.Diff(textRoot(), fromGraph.IR, fromText.IR),
	).To(BeEmpty(), text)
	return text
}

func edge(src, srcParam, tgt, tgtParam string) graph.Edge {
	return graph.Edge{Edge: ir.Edge{
		Source: ir.Handle{Node: src, Param: srcParam},
		Target: ir.Handle{Node: tgt, Param: tgtParam},
		Kind:   ir.EdgeKindContinuous,
	}}
}

func flow(edges []graph.Edge, specs ...nodeSpec) graph.Graph {
	nodes, inputs := buildNodes(specs...)
	return graph.Graph{Nodes: nodes, Edges: edges, Inputs: inputs}
}

var _ = Describe("ToText", func() {
	DescribeTable("Should write text that compiles to the program of the graph",
		func(ctx SpecContext, g graph.Graph, text string) {
			Expect(convert(ctx, g)).To(Equal(text))
		},
		Entry("a channel written to a channel",
			flow(
				[]graph.Edge{edge("a", "output", "b", "input")},
				nodeSpec{key: "a", typ: "on", cfg: map[string]any{"channel": 1}},
				nodeSpec{key: "b", typ: "write", cfg: map[string]any{"channel": 2}},
			),
			"sensor -> valve\n",
		),
		Entry("a constant written to a channel",
			flow(
				[]graph.Edge{edge("a", "output", "b", "input")},
				nodeSpec{key: "a", typ: "constant", cfg: map[string]any{"value": 5}},
				nodeSpec{key: "b", typ: "write", cfg: map[string]any{"channel": 2}},
			),
			"5 -> valve\n",
		),
		Entry("a debounce under its deprecated name",
			flow(
				[]graph.Edge{
					edge("a", "output", "b", "input"),
					edge("b", "output", "c", "input"),
				},
				nodeSpec{key: "a", typ: "on", cfg: map[string]any{"channel": 1}},
				nodeSpec{
					key: "b",
					typ: "stable_for",
					cfg: map[string]any{"duration": 250000000},
				},
				nodeSpec{key: "c", typ: "write", cfg: map[string]any{"channel": 2}},
			),
			"import ( stable )\n\nsensor -> stable.for(duration=250000000) -> valve\n",
		),
		Entry("both outputs of a select",
			flow(
				[]graph.Edge{
					edge("a", "output", "b", "output"),
					edge("b", "true", "c", "input"),
					edge("b", "false", "d", "input"),
				},
				nodeSpec{key: "a", typ: "on", cfg: map[string]any{"channel": 6}},
				nodeSpec{key: "b", typ: "select"},
				nodeSpec{key: "c", typ: "write", cfg: map[string]any{"channel": 4}},
				nodeSpec{key: "d", typ: "write", cfg: map[string]any{"channel": 5}},
			),
			"ok -> select() -> { true: armed, false: alarm }\n",
		),
		Entry("a channel written to two channels",
			flow(
				[]graph.Edge{
					edge("a", "output", "b", "input"),
					edge("a", "output", "c", "input"),
				},
				nodeSpec{key: "a", typ: "on", cfg: map[string]any{"channel": 1}},
				nodeSpec{key: "b", typ: "write", cfg: map[string]any{"channel": 2}},
				nodeSpec{key: "c", typ: "write", cfg: map[string]any{"channel": 3}},
			),
			"sensor -> valve\nsensor -> vent\n",
		),
		Entry("one output of a select written to two channels",
			flow(
				[]graph.Edge{
					edge("a", "output", "b", "output"),
					edge("b", "true", "c", "input"),
					edge("b", "true", "d", "input"),
				},
				nodeSpec{key: "a", typ: "on", cfg: map[string]any{"channel": 6}},
				nodeSpec{key: "b", typ: "select"},
				nodeSpec{key: "c", typ: "write", cfg: map[string]any{"channel": 4}},
				nodeSpec{key: "d", typ: "write", cfg: map[string]any{"channel": 5}},
			),
			"ok -> select() -> { true: armed, true: alarm }\n",
		),
		Entry("an operator that one edge feeds",
			flow(
				[]graph.Edge{
					edge("a", "output", "b", "a"),
					edge("b", "output", "c", "output"),
					edge("c", "true", "d", "input"),
				},
				nodeSpec{key: "a", typ: "on", cfg: map[string]any{"channel": 1}},
				nodeSpec{key: "b", typ: "gt", cfg: map[string]any{"b": 10.5}},
				nodeSpec{key: "c", typ: "select"},
				nodeSpec{key: "d", typ: "write", cfg: map[string]any{"channel": 4}},
			),
			"sensor -> gt(b=10.5) -> select() -> armed\n",
		),
		Entry("a function of the graph",
			func() graph.Graph {
				g := flow(
					[]graph.Edge{
						edge("a", "output", "b", "x"),
						edge("b", "output", "c", "input"),
					},
					nodeSpec{key: "a", typ: "on", cfg: map[string]any{"channel": 1}},
					nodeSpec{
						key: "b",
						typ: "scale",
						cfg: map[string]any{"factor": 2.5},
					},
					nodeSpec{key: "c", typ: "write", cfg: map[string]any{"channel": 2}},
				)
				g.Functions = ir.Functions{
					{
						Key: "scale",
						Inputs: types.Params{
							{Name: "factor", Type: types.F32()},
							{Name: "x", Type: types.F32()},
						},
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F32()},
						},
						Body: ir.Body{Raw: "{\n\treturn x * factor\n}"},
					},
				}
				return g
			}(),
			"func scale(factor f32) {x f32} f32 {\n\treturn x * factor\n}\n\n"+
				"sensor -> scale(factor=2.5) -> valve\n",
		),
		Entry("a channel read with no edges, which does nothing",
			flow(
				nil,
				nodeSpec{key: "a", typ: "on", cfg: map[string]any{"channel": 1}},
			),
			"",
		),
	)

	DescribeTable("Should not write text for a graph that has no text form",
		func(ctx SpecContext, g graph.Graph, problem string) {
			Expect(graph.ToText(ctx, g, textRoot())).Error().To(SatisfyAll(
				MatchError(graph.ErrNoText),
				MatchError(ContainSubstring(problem)),
			))
		},
		Entry("an operator that two edges feed",
			flow(
				[]graph.Edge{
					edge("a", "output", "c", "a"),
					edge("b", "output", "c", "b"),
					edge("c", "output", "d", "input"),
				},
				nodeSpec{key: "a", typ: "on", cfg: map[string]any{"channel": 1}},
				nodeSpec{key: "b", typ: "constant", cfg: map[string]any{"value": 10}},
				nodeSpec{key: "c", typ: "gt"},
				nodeSpec{key: "d", typ: "write", cfg: map[string]any{"channel": 6}},
			),
			"edges feed 2 params of node c (gt)",
		),
		Entry("a negation, whose name is a keyword",
			flow(
				[]graph.Edge{
					edge("a", "output", "b", "input"),
					edge("b", "output", "c", "input"),
				},
				nodeSpec{key: "a", typ: "on", cfg: map[string]any{"channel": 6}},
				nodeSpec{key: "b", typ: "not"},
				nodeSpec{key: "c", typ: "write", cfg: map[string]any{"channel": 7}},
			),
			"node b (not) names a function that text cannot call",
		),
		Entry("a function whose param has the name of a function",
			func() graph.Graph {
				g := flow(
					[]graph.Edge{edge("a", "output", "b", "x")},
					nodeSpec{key: "a", typ: "x"},
					nodeSpec{key: "b", typ: "double"},
				)
				f32 := types.Params{{Name: ir.DefaultOutputParam, Type: types.F32()}}
				g.Functions = ir.Functions{
					{
						Key:     "double",
						Inputs:  types.Params{{Name: "x", Type: types.F32()}},
						Outputs: f32,
						Body:    ir.Body{Raw: "{ return x * 2 }"},
					},
					{Key: "x", Outputs: f32, Body: ir.Body{Raw: "{ return 1 }"}},
				}
				return g
			}(),
			"param x of function double has the name of a function",
		),
		Entry("a channel that does not exist",
			flow(
				[]graph.Edge{edge("a", "output", "b", "input")},
				nodeSpec{key: "a", typ: "on", cfg: map[string]any{"channel": 99}},
				nodeSpec{key: "b", typ: "write", cfg: map[string]any{"channel": 2}},
			),
			"param channel of node a (on)",
		),
	)
})
