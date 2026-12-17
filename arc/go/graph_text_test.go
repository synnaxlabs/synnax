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
	}
	textGraphDigests = []channels.Digest{
		{Key: pressureKey, DataType: telem.Float32T},
		{Key: armedKey, DataType: telem.Uint8T},
		{Key: okKey, DataType: telem.BooleanT},
		{Key: faultKey, DataType: telem.BooleanT},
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

var _ = Describe("Graph to text", func() {
	DescribeTable("Should write text whose program writes what the graph writes",
		func(ctx SpecContext, g graph.Graph, text string, steps []textGraphStep) {
			root := func() *symbol.Symbol { return NewRoot(textGraphChannels) }
			Expect(graph.ToText(ctx, g, root())).To(Equal(text))
			fromGraph := MustSucceed(arc.CompileGraph(ctx, g, root()))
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
			"pressure -> gt(b=500) -> select() -> armed\n",
			[]textGraphStep{
				{pressureKey, telem.NewSeriesV[float32](100)},
				{pressureKey, telem.NewSeriesV[float32](600)},
				{pressureKey, telem.NewSeriesV[float32](400, 700, 900)},
			},
		),
		Entry(
			"a negation",
			textGraph(
				[]textGraphNode{
					{key: "o", typ: "on", params: map[string]any{"channel": okKey}},
					{key: "n", typ: "not"},
					{
						key:    "w",
						typ:    "write",
						params: map[string]any{"channel": faultKey},
					},
				},
				[4]string{"o", "output", "n", "input"},
				[4]string{"n", "output", "w", "input"},
			),
			"func negate() {input bool} bool {\n\treturn not input\n}\n\nok -> negate() -> fault\n",
			[]textGraphStep{
				{okKey, telem.NewSeriesV[bool](false)},
				{okKey, telem.NewSeriesV[bool](true, false, true)},
			},
		),
	)
})
