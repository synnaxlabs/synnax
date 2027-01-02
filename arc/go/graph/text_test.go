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
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/graph"
	graphtestutil "github.com/synnaxlabs/arc/graph/testutil"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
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
	{Name: "negate", Kind: symbol.KindChannel, Type: types.Chan(types.Bool()), ID: 8},
	{Name: "count", Kind: symbol.KindChannel, Type: types.Chan(types.I64()), ID: 9},
	{
		Name: "stamp",
		Kind: symbol.KindChannel,
		Type: types.Chan(types.TimeStamp()),
		ID:   10,
	},
}

func textRoot() *symbol.Symbol { return NewRoot(textChannels) }

// convert converts g to text, and checks that the text compiles to the program that g
// compiles to.
func convert(ctx context.Context, g graph.Graph) string {
	GinkgoHelper()
	fromGraph := MustSucceed(arc.CompileGraph(ctx, g, textRoot()))
	text := MustSucceed(graph.ToText(ctx, g, fromGraph.Nodes, textRoot()))
	fromText := MustSucceed(arc.CompileText(ctx, arc.Text{Raw: text}, textRoot()))
	Expect(
		graphtestutil.Diff(textRoot(), fromGraph.IR, fromText.IR),
	).To(BeEmpty(), text)
	return text
}

// toText converts g with the nodes of its program, or with none when it does not
// compile.
func toText(ctx context.Context, g graph.Graph, root *symbol.Symbol) (string, error) {
	var nodes ir.Nodes
	if program, err := arc.CompileGraph(ctx, g, root); err == nil {
		nodes = program.Nodes
	}
	return graph.ToText(ctx, g, nodes, root)
}

func edge(src, srcParam, tgt, tgtParam string) graph.Edge {
	return graph.Edge{
		Source: ir.Handle{Node: src, Param: srcParam},
		Target: ir.Handle{Node: tgt, Param: tgtParam},
		Kind:   ir.EdgeKindContinuous,
	}
}

func withFunctions(g graph.Graph, fns ...ir.Function) graph.Graph {
	g.Functions = fns
	return g
}

func f32Params(names ...string) types.Params {
	ps := make(types.Params, len(names))
	for i, n := range names {
		ps[i] = types.Param{Name: n, Type: types.F32()}
	}
	return ps
}

// sensorTo is a graph that reads sensor into param of a node of type typ, and writes
// the output of that node to valve.
func sensorTo(typ, param string, cfg map[string]any) graph.Graph {
	return readTo(1, typ, param, cfg)
}

// readTo is sensorTo for the channel ch.
func readTo(ch int, typ, param string, cfg map[string]any) graph.Graph {
	return flow(
		[]graph.Edge{
			edge("a", "output", "b", param),
			edge("b", "output", "c", "input"),
		},
		nodeSpec{key: "a", typ: "on", cfg: map[string]any{"channel": ch}},
		nodeSpec{key: "b", typ: typ, cfg: cfg},
		nodeSpec{key: "c", typ: "write", cfg: map[string]any{"channel": 2}},
	)
}

// failingResolver is a channel resolver whose storage fails.
type failingResolver struct{ StaticResolver }

var errStorage = errors.New("storage failed")

func (failingResolver) ResolveKey(context.Context, uint32) (*symbol.Symbol, error) {
	return nil, errStorage
}

// failingNames is a channel resolver whose storage fails at each lookup by name.
type failingNames struct{ StaticResolver }

func (failingNames) Resolve(context.Context, string) (*symbol.Symbol, error) {
	return nil, errStorage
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
		Entry("a function of the graph with two outputs",
			withFunctions(
				flow(
					[]graph.Edge{
						edge("a", "output", "b", "x"),
						edge("b", "hi", "c", "input"),
						edge("b", "lo", "d", "input"),
					},
					nodeSpec{key: "a", typ: "on", cfg: map[string]any{"channel": 1}},
					nodeSpec{key: "b", typ: "split"},
					nodeSpec{key: "c", typ: "write", cfg: map[string]any{"channel": 2}},
					nodeSpec{key: "d", typ: "write", cfg: map[string]any{"channel": 3}},
				),
				ir.Function{
					Key:     "split",
					Inputs:  f32Params("x"),
					Outputs: f32Params("hi", "lo"),
					Body:    ir.Body{Raw: "{\n\thi = x\n\tlo = -x\n}"},
				},
			),
			"func split() {x f32} (hi f32, lo f32) {\n\thi = x\n\tlo = -x\n}\n\n"+
				"sensor -> split() -> { hi: valve, lo: vent }\n",
		),
		Entry("a function of the graph with a named output that uses a module",
			withFunctions(
				sensorTo("mag", "x", nil),
				ir.Function{
					Key:     "mag",
					Inputs:  f32Params("x"),
					Outputs: f32Params("output"),
					Body:    ir.Body{Raw: "{\n\treturn math.abs(x)\n}"},
				},
			),
			"import ( math )\n\nfunc mag() {x f32} f32 {\n\treturn math.abs(x)\n}"+
				"\n\nsensor -> mag() -> valve\n",
		),
		Entry(
			"a string default with escapes that Arc decodes",
			withFunctions(
				sensorTo("tag", "x", nil),
				ir.Function{
					Key: "tag",
					Inputs: types.Params{
						{
							Name:  "label",
							Type:  types.String(),
							Value: "a\x1b\"\\\n\t\u00e9",
						},
						{Name: "n", Type: types.I32(), Value: int32(-3)},
						{Name: "x", Type: types.F32()},
					},
					Outputs: f32Params("output"),
					Body:    ir.Body{Raw: "{ return x }"},
				},
			),
			"func tag(label str = \"a\\u001b\\\"\\\\\\n\\t\u00e9\", n i32 = -3) {x f32} f32 "+
				"{ return x }\n\nsensor -> tag() -> valve\n",
		),
		Entry("a channel read with no edges, which does nothing",
			flow(
				nil,
				nodeSpec{key: "a", typ: "on", cfg: map[string]any{"channel": 1}},
			),
			"",
		),
	)

	DescribeTable("Should call a function that it declares for a comparison",
		func(ctx SpecContext, g graph.Graph, text string) {
			Expect(toText(ctx, g, textRoot())).To(Equal(text))
			MustSucceed(arc.CompileText(ctx, arc.Text{Raw: text}, textRoot()))
		},
		Entry("a comparison that one edge feeds, as a call of a declared function",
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
			"func gt_f32(b f32) {a f32} bool {\n\treturn a > b\n}\n\n"+
				"sensor -> gt_f32(b=10.5) -> select() -> armed\n",
		),
		Entry("a float param too large for a signed integer literal",
			flow(
				[]graph.Edge{
					edge("a", "output", "b", "a"),
					edge("b", "output", "c", "output"),
					edge("c", "true", "d", "input"),
				},
				nodeSpec{key: "a", typ: "on", cfg: map[string]any{"channel": 1}},
				nodeSpec{key: "b", typ: "gt", cfg: map[string]any{"b": 1e19}},
				nodeSpec{key: "c", typ: "select"},
				nodeSpec{key: "d", typ: "write", cfg: map[string]any{"channel": 4}},
			),
			"func gt_f32(b f32) {a f32} bool {\n\treturn a > b\n}\n\n"+
				"sensor -> gt_f32(b=10000000000000000000.0) -> select() -> armed\n",
		),
		Entry("a float param too large for an integer literal",
			flow(
				[]graph.Edge{
					edge("a", "output", "b", "a"),
					edge("b", "output", "c", "output"),
					edge("c", "true", "d", "input"),
				},
				nodeSpec{key: "a", typ: "on", cfg: map[string]any{"channel": 1}},
				nodeSpec{key: "b", typ: "gt", cfg: map[string]any{"b": 1e21}},
				nodeSpec{key: "c", typ: "select"},
				nodeSpec{key: "d", typ: "write", cfg: map[string]any{"channel": 4}},
			),
			"func gt_f32(b f32) {a f32} bool {\n\treturn a > b\n}\n\n"+
				"sensor -> gt_f32(b=1000000000000000000000.0) -> select() -> armed\n",
		),
	)

	It("Should give comparisons of types that differ by unit their own functions", func(
		ctx SpecContext,
	) {
		text := MustSucceed(toText(ctx, flow(
			[]graph.Edge{
				edge("a", "output", "b", "a"),
				edge("b", "output", "c", "input"),
				edge("d", "output", "e", "a"),
				edge("e", "output", "f", "input"),
			},
			nodeSpec{key: "a", typ: "on", cfg: map[string]any{"channel": 9}},
			nodeSpec{key: "b", typ: "gt", cfg: map[string]any{"b": 5}},
			nodeSpec{key: "c", typ: "write", cfg: map[string]any{"channel": 6}},
			nodeSpec{key: "d", typ: "on", cfg: map[string]any{"channel": 10}},
			nodeSpec{key: "e", typ: "gt", cfg: map[string]any{"b": 5}},
			nodeSpec{key: "f", typ: "write", cfg: map[string]any{"channel": 7}},
		), textRoot()))
		Expect(text).To(SatisfyAll(
			ContainSubstring("func gt_i64(b i64) {a i64} bool"),
			ContainSubstring("func gt_i64_1(b i64 ns) {a i64 ns} bool"),
			ContainSubstring("stamp -> gt_i64_1(b=5) -> fault"),
		))
		MustSucceed(arc.CompileText(ctx, arc.Text{Raw: text}, textRoot()))
	})

	DescribeTable("Should not write text for a graph that has no text form",
		func(ctx SpecContext, g graph.Graph, problem string) {
			Expect(toText(ctx, g, textRoot())).Error().To(SatisfyAll(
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
				nodeSpec{key: "b", typ: "on", cfg: map[string]any{"channel": 3}},
				nodeSpec{key: "c", typ: "gt"},
				nodeSpec{key: "d", typ: "write", cfg: map[string]any{"channel": 6}},
			),
			"edges feed 2 params of node c (gt)",
		),
		Entry("a node that sets an authority",
			flow(
				[]graph.Edge{edge("a", "output", "b", "output")},
				nodeSpec{key: "a", typ: "on", cfg: map[string]any{"channel": 4}},
				nodeSpec{key: "b", typ: "set_authority", cfg: map[string]any{
					"value": 200.0, "channel": 2,
				}},
			),
			"node b (control.set_authority) does not start on the Core in a graph, "+
				"but would as text",
		),
		Entry("a negation with no comparison",
			readTo(6, "not", "input", nil),
			"node b (not) does not start on the Driver in a graph, but would as text",
		),
		Entry("a negation whose helper has the name of a function of the graph",
			withFunctions(
				sensorTo("not", "input", nil),
				ir.Function{
					Key:     "negate",
					Outputs: f32Params("output"),
					Body:    ir.Body{Raw: "{ return 1 }"},
				},
			),
			"function negate of the graph has the name that not needs",
		),
		Entry("a negation whose helper has the name of a channel",
			sensorTo("not", "input", nil),
			"negate has the name that not needs",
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
			"node a: ",
		),
		Entry("a channel param that is not a key",
			flow(
				[]graph.Edge{edge("a", "output", "b", "input")},
				nodeSpec{key: "a", typ: "on", cfg: map[string]any{"channel": "x"}},
				nodeSpec{key: "b", typ: "write", cfg: map[string]any{"channel": 2}},
			),
			"param channel of node a (on) is not a channel key",
		),
		Entry("a node with no type",
			flow(nil, nodeSpec{key: "a", typ: ""}),
			"node a has no function type",
		),
		Entry("a node of a type that does not exist",
			flow(nil, nodeSpec{key: "a", typ: "nope"}),
			"node a: ",
		),
		Entry("an edge from a node that does not exist",
			flow(
				[]graph.Edge{edge("z", "output", "b", "input")},
				nodeSpec{key: "b", typ: "write", cfg: map[string]any{"channel": 2}},
			),
			"joins a node that does not exist",
		),
		Entry("a conditional edge",
			func() graph.Graph {
				g := sensorTo("select", "output", nil)
				g.Edges[0].Kind = ir.EdgeKindConditional
				return g
			}(),
			"a conditional edge enters node b (select)",
		),
		Entry("an edge into a channel read",
			flow(
				[]graph.Edge{edge("a", "output", "b", "input")},
				nodeSpec{key: "a", typ: "constant", cfg: map[string]any{"value": 1}},
				nodeSpec{key: "b", typ: "on", cfg: map[string]any{"channel": 1}},
			),
			"an edge enters node b (on)",
		),
		Entry("a channel write with an edge out",
			sensorTo("write", "input", map[string]any{"channel": 3}),
			"node b (write) has edges that leave it",
		),
		Entry("a channel write that heads a flow",
			flow(
				[]graph.Edge{edge("a", "output", "b", "input")},
				nodeSpec{key: "a", typ: "write", cfg: map[string]any{"channel": 1}},
				nodeSpec{key: "b", typ: "write", cfg: map[string]any{"channel": 2}},
			),
			"node a (write) has edges that leave it",
		),
		Entry("a node that does something with no edges",
			flow(nil, nodeSpec{key: "a", typ: "select"}),
			"node a (select) has no edges",
		),
		Entry("a cycle",
			flow(
				[]graph.Edge{
					edge("a", "output", "b", "output"),
					edge("b", "true", "a", "output"),
				},
				nodeSpec{key: "a", typ: "select"},
				nodeSpec{key: "b", typ: "select"},
			),
			"node a (select) is in a cycle",
		),
		Entry("an edge into a param that is not the trigger",
			sensorTo("stable_for", "duration", nil),
			"an edge feeds param duration of node b (stable.for), not its trigger",
		),
		Entry("a comparison that does not compile",
			sensorTo("gt", "a", map[string]any{"b": math.NaN()}),
			"node b (gt) has no type",
		),
		Entry("a param with no literal",
			sensorTo("stable_for", "input", map[string]any{"duration": []any{}}),
			"param duration of node b (stable.for) has no text form",
		),
		Entry("a constant with no literal",
			flow(
				[]graph.Edge{edge("a", "output", "b", "input")},
				nodeSpec{
					key: "a",
					typ: "constant",
					cfg: map[string]any{"value": math.Inf(1)},
				},
				nodeSpec{key: "b", typ: "write", cfg: map[string]any{"channel": 2}},
			),
			"node a (constant) has a value with no text form",
		),
		Entry("a routing table in a routing table",
			flow(
				[]graph.Edge{
					edge("a", "output", "b", "output"),
					edge("b", "true", "c", "output"),
					edge("b", "false", "d", "input"),
					edge("c", "true", "e", "input"),
					edge("c", "false", "f", "input"),
				},
				nodeSpec{key: "a", typ: "on", cfg: map[string]any{"channel": 6}},
				nodeSpec{key: "b", typ: "select"},
				nodeSpec{key: "c", typ: "select"},
				nodeSpec{key: "d", typ: "write", cfg: map[string]any{"channel": 4}},
				nodeSpec{key: "e", typ: "write", cfg: map[string]any{"channel": 4}},
				nodeSpec{key: "f", typ: "write", cfg: map[string]any{"channel": 5}},
			),
			"node c (select) needs a routing table in a routing table",
		),
		Entry("a function of the graph that edges feed on two params",
			withFunctions(
				flow(
					[]graph.Edge{
						edge("a", "output", "c", "x"),
						edge("b", "output", "d", "y"),
					},
					nodeSpec{key: "a", typ: "on", cfg: map[string]any{"channel": 1}},
					nodeSpec{key: "b", typ: "on", cfg: map[string]any{"channel": 1}},
					nodeSpec{key: "c", typ: "add"},
					nodeSpec{key: "d", typ: "add"},
				),
				ir.Function{
					Key:     "add",
					Inputs:  f32Params("x", "y"),
					Outputs: f32Params("output"),
					Body:    ir.Body{Raw: "{ return x + y }"},
				},
			),
			"edges feed more than one param of function add",
		),
		Entry("a function of the graph that an edge feeds on a param it does not have",
			withFunctions(
				sensorTo("id", "z", nil),
				ir.Function{
					Key:     "id",
					Inputs:  f32Params("x"),
					Outputs: f32Params("output"),
					Body:    ir.Body{Raw: "{ return x }"},
				},
			),
			"an edge feeds param z that function id does not have",
		),
		Entry("a function of the graph with a default that has no literal",
			withFunctions(
				sensorTo("id", "x", nil),
				ir.Function{
					Key: "id",
					Inputs: types.Params{
						{Name: "k", Type: types.F32(), Value: math.NaN()},
						{Name: "x", Type: types.F32()},
					},
					Outputs: f32Params("output"),
					Body:    ir.Body{Raw: "{ return x }"},
				},
			),
			"function id param k has a default with no text form",
		),
		Entry("a function of the graph with a string default that is not UTF-8",
			withFunctions(
				sensorTo("id", "x", nil),
				ir.Function{
					Key: "id",
					Inputs: types.Params{
						{Name: "k", Type: types.String(), Value: "\xff"},
						{Name: "x", Type: types.F32()},
					},
					Outputs: f32Params("output"),
					Body:    ir.Body{Raw: "{ return x }"},
				},
			),
			"function id param k has a default with no text form",
		),
	)

	DescribeTable("Should write a channel path that Arc reads as its channel",
		func(ctx SpecContext, path, text string) {
			root := NewRoot(textChannels.With(symbol.Symbol{
				Name: path,
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F32()),
				ID:   20,
			}))
			g := readTo(20, "stable_for", "input", map[string]any{"duration": 0})
			raw := MustSucceed(toText(ctx, g, root))
			Expect(raw).To(ContainSubstring(text + " -> "))
			Expect(arc.CompileText(ctx, arc.Text{Raw: raw}, root)).
				Error().ToNot(HaveOccurred())
		},
		Entry("a channel in a folder",
			"tanks.sensor", "tanks.sensor"),
		Entry("a channel in a folder whose name is not an identifier",
			"tanks.my-sensor", "'tanks.my-sensor'"),
		Entry("a channel in a folder whose name an imported module has",
			"stable.sensor", "'stable.sensor'"),
	)

	It(
		"Should not write the name of a channel in a folder that a top-level channel has",
		func(ctx SpecContext) {
			root := NewRoot(textChannels.With(symbol.Symbol{
				Name: "sensor",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F32()),
				ID:   20,
			}))
			Expect(toText(ctx, readTo(20, "select", "output", nil), root)).
				Error().To(SatisfyAll(
				MatchError(graph.ErrNoText),
				MatchError(ContainSubstring(
					"the name sensor of the channel of node a (on)",
				)),
			))
		},
	)

	DescribeTable(
		"Should quote a channel name that Arc does not read as its channel",
		func(ctx SpecContext, ch symbol.Symbol, g graph.Graph) {
			ch.Kind, ch.Type = symbol.KindChannel, types.Chan(types.F32())
			root := NewRoot(textChannels.With(ch))
			Expect(toText(ctx, g, root)).
				To(ContainSubstring("'" + ch.Name + "' -> "))
		},
		Entry("a channel whose name is not an identifier",
			symbol.Symbol{Name: "my-sensor", ID: 20},
			readTo(20, "select", "output", nil),
		),
		Entry("a channel whose name an imported module has",
			symbol.Symbol{Name: "stable", ID: 20},
			readTo(20, "stable_for", "input", nil),
		),
		Entry("a channel whose name a function of the graph has",
			symbol.Symbol{Name: "id", ID: 20},
			withFunctions(
				readTo(20, "id", "x", nil),
				ir.Function{
					Key:     "id",
					Inputs:  f32Params("x"),
					Outputs: f32Params("output"),
					Body:    ir.Body{Raw: "{ return x }"},
				},
			),
		),
	)

	DescribeTable("Should return a lookup error that is not about a missing symbol",
		func(ctx SpecContext, r symbol.Resolver) {
			Expect(toText(ctx, sensorTo("select", "output", nil), NewRoot(r))).
				Error().To(MatchError(errStorage))
		},
		Entry("a lookup by key", failingResolver{textChannels}),
		Entry("a lookup by name", failingNames{textChannels}),
	)
})
