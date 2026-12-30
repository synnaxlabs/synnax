// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	"context"
	"maps"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/stl/op"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	pressureKey = 1
	armedKey    = 2
	okKey       = 3
	faultKey    = 4
	safeKey     = 5
)

var (
	textGraphChannels = StaticResolver{
		{
			Name: "pressure",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.F32()),
			ID:   pressureKey,
		},
		{
			Name: "armed",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.U8()),
			ID:   armedKey,
		},
		{
			Name: "ok",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.Bool()),
			ID:   okKey,
		},
		{
			Name: "fault",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.Bool()),
			ID:   faultKey,
		},
		{
			Name: "safe",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.U8()),
			ID:   safeKey,
		},
	}
	textGraphDigests = []channels.Digest{
		{Key: pressureKey, DataType: telem.Float32T},
		{Key: armedKey, DataType: telem.Uint8T},
		{Key: okKey, DataType: telem.BooleanT},
		{Key: faultKey, DataType: telem.BooleanT},
		{Key: safeKey, DataType: telem.Uint8T},
	}
)

// textGraphNode is a node of a graph, with the type of its function and its params.
type textGraphNode struct {
	key    string
	typ    string
	params map[string]any
}

// textGraph returns a graph of nodes, joined by edges given as source node, source
// param, target node, and target param.
func textGraph(nodes []textGraphNode, edges ...[4]string) graph.Graph {
	g := graph.Graph{Inputs: make(map[string]msgpack.EncodedJSON, len(nodes))}
	for _, n := range nodes {
		g.Nodes = append(g.Nodes, graph.Node{Key: n.key})
		inputs := msgpack.EncodedJSON{"type": n.typ}
		maps.Copy(inputs, n.params)
		g.Inputs[n.key] = inputs
	}
	for _, e := range edges {
		g.Edges = append(g.Edges, graph.Edge{
			Key:    e[0] + "-" + e[2],
			Source: ir.Handle{Node: e[0], Param: e[1]},
			Target: ir.Handle{Node: e[2], Param: e[3]},
			Kind:   ir.EdgeKindContinuous,
		})
	}
	return g
}

// textGraphStep is one series ingested on the channel with key.
type textGraphStep struct {
	key  uint32
	data telem.Series
}

// run runs prog on steps, and returns the bytes that it writes to each channel after
// each step.
func run(
	ctx context.Context,
	prog arc.Program,
	steps []textGraphStep,
) []map[uint32][]byte {
	GinkgoHelper()
	h := newProgramHarness(ctx, prog, textGraphDigests...)
	defer h.Close(ctx)
	out := make([]map[uint32][]byte, len(steps))
	for i, s := range steps {
		h.Step(ctx, s.key, s.data)
		fr, _ := h.Flush()
		written := make(map[uint32][]byte)
		for k, ser := range fr.Entries() {
			written[k] = append(written[k], ser.Data...)
		}
		out[i] = written
	}
	return out
}

// comparison returns a graph that compares pressure with a constant of 500 by op, and
// sends the result through each node of then, in order.
func comparison(op string, then []textGraphNode, edges ...[4]string) graph.Graph {
	nodes := append([]textGraphNode{
		{key: "p", typ: "on", params: map[string]any{"channel": pressureKey}},
		{key: "c", typ: "constant", params: map[string]any{"value": 500}},
		{key: "cmp", typ: op},
	}, then...)
	return textGraph(nodes, append([][4]string{
		{"p", "output", "cmp", "a"},
		{"c", "output", "cmp", "b"},
	}, edges...)...)
}

// faultBy returns a graph that writes the comparison by op to fault.
func faultBy(op string) graph.Graph {
	return comparison(
		op,
		[]textGraphNode{
			{key: "w", typ: "write", params: map[string]any{"channel": faultKey}},
		},
		[4]string{"cmp", "output", "w", "input"},
	)
}

// faultFrom is faultBy with the constant as the first input of op.
func faultFrom(op string) graph.Graph {
	g := faultBy(op)
	g.Edges[0].Target.Param, g.Edges[1].Target.Param = "b", "a"
	return g
}

// declared returns the declaration that text holds for the comparison name of f32
// values.
func declared(name string) string {
	return op.Declaration(name, name+"_f32", types.F32()) + "\n\n"
}

// pressureSteps holds samples below, at, and above 500.
var pressureSteps = []textGraphStep{
	{pressureKey, telem.NewSeriesV[float32](100)},
	{pressureKey, telem.NewSeriesV[float32](500)},
	{pressureKey, telem.NewSeriesV[float32](400, 500, 900)},
}

var _ = Describe("Graph to text", func() {
	DescribeTable("Should write text whose program writes what the graph writes",
		func(ctx SpecContext, g graph.Graph, text string, steps []textGraphStep) {
			root := func() *symbol.Symbol { return NewRoot(textGraphChannels) }
			fromGraph := MustSucceed(arc.CompileGraph(ctx, g, root()))
			Expect(graph.ToText(ctx, g, fromGraph.Nodes, root())).To(Equal(text))
			fromText := MustSucceed(arc.CompileText(ctx, arc.Text{Raw: text}, root()))
			want := run(ctx, fromGraph, steps)
			Expect(want).To(ContainElement(Not(BeEmpty())))
			Expect(run(ctx, fromText, steps)).To(Equal(want))
		},
		Entry("a constant wired into a comparison",
			textGraph(
				[]textGraphNode{
					{
						key:    "p",
						typ:    "on",
						params: map[string]any{"channel": pressureKey},
					},
					{key: "c", typ: "constant", params: map[string]any{"value": 500}},
					{key: "gt", typ: "gt"},
					{key: "s", typ: "select"},
					{
						key:    "w",
						typ:    "write",
						params: map[string]any{"channel": armedKey},
					},
				},
				[4]string{"p", "output", "gt", "a"},
				[4]string{"c", "output", "gt", "b"},
				[4]string{"gt", "output", "s", "output"},
				[4]string{"s", "true", "w", "input"},
			),
			declared("gt")+"pressure -> gt_f32(b=500) -> select() -> armed\n",
			[]textGraphStep{
				{pressureKey, telem.NewSeriesV[float32](100)},
				{pressureKey, telem.NewSeriesV[float32](600)},
				{pressureKey, telem.NewSeriesV[float32](400, 700, 900)},
			},
		),
		Entry("gt written to a channel", faultBy("gt"),
			declared("gt")+"pressure -> gt_f32(b=500) -> fault\n", pressureSteps),
		Entry("lt written to a channel", faultBy("lt"),
			declared("lt")+"pressure -> lt_f32(b=500) -> fault\n", pressureSteps),
		Entry("ge written to a channel", faultBy("ge"),
			declared("ge")+"pressure -> ge_f32(b=500) -> fault\n", pressureSteps),
		Entry("le written to a channel", faultBy("le"),
			declared("le")+"pressure -> le_f32(b=500) -> fault\n", pressureSteps),
		Entry("eq written to a channel", faultBy("eq"),
			declared("eq")+"pressure -> eq_f32(b=500) -> fault\n", pressureSteps),
		Entry("gt of a constant and a channel", faultFrom("gt"),
			declared("lt")+"pressure -> lt_f32(b=500) -> fault\n", pressureSteps),
		Entry("lt of a constant and a channel", faultFrom("lt"),
			declared("gt")+"pressure -> gt_f32(b=500) -> fault\n", pressureSteps),
		Entry("ge of a constant and a channel", faultFrom("ge"),
			declared("le")+"pressure -> le_f32(b=500) -> fault\n", pressureSteps),
		Entry("le of a constant and a channel", faultFrom("le"),
			declared("ge")+"pressure -> ge_f32(b=500) -> fault\n", pressureSteps),
		Entry("eq of a constant and a channel", faultFrom("eq"),
			declared("eq")+"pressure -> eq_f32(b=500) -> fault\n", pressureSteps),
		Entry("ne of a constant and a channel", faultFrom("ne"),
			declared("ne")+"pressure -> ne_f32(b=500) -> fault\n", pressureSteps),
		Entry(
			"a comparison that a stable_for follows",
			comparison(
				"gt",
				[]textGraphNode{
					{
						key:    "st",
						typ:    "stable_for",
						params: map[string]any{"duration": 0},
					},
					{
						key:    "w",
						typ:    "write",
						params: map[string]any{"channel": faultKey},
					},
				},
				[4]string{"cmp", "output", "st", "input"},
				[4]string{"st", "output", "w", "input"},
			),
			"import ( stable )\n\n"+declared("gt")+
				"pressure -> gt_f32(b=500) -> stable.for(duration=0) -> fault\n",
			pressureSteps,
		),
		Entry(
			"a select that routes to two channels",
			comparison(
				"gt",
				[]textGraphNode{
					{key: "s", typ: "select"},
					{
						key:    "t",
						typ:    "write",
						params: map[string]any{"channel": armedKey},
					},
					{
						key:    "f",
						typ:    "write",
						params: map[string]any{"channel": safeKey},
					},
				},
				[4]string{"cmp", "output", "s", "output"},
				[4]string{"s", "true", "t", "input"},
				[4]string{"s", "false", "f", "input"},
			),
			declared(
				"gt",
			)+"pressure -> gt_f32(b=500) -> select() -> { true: armed, false: safe }\n",
			pressureSteps,
		),
		Entry(
			"a negation",
			comparison(
				"gt",
				[]textGraphNode{
					{key: "n", typ: "not"},
					{
						key:    "w",
						typ:    "write",
						params: map[string]any{"channel": faultKey},
					},
				},
				[4]string{"cmp", "output", "n", "input"},
				[4]string{"n", "output", "w", "input"},
			),
			"func negate() {input bool} bool {\n\treturn not input\n}\n\n"+
				declared("gt")+"pressure -> gt_f32(b=500) -> negate() -> fault\n",
			pressureSteps,
		),
	)
})
