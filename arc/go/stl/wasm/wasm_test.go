// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package wasm_test

import (
	"context"
	"math"
	"runtime"
	"slices"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/program"
	"github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/stl/channels"
	stlerrors "github.com/synnaxlabs/arc/stl/errors"
	stlmath "github.com/synnaxlabs/arc/stl/math"
	"github.com/synnaxlabs/arc/stl/series"
	"github.com/synnaxlabs/arc/stl/stateful"
	stlstrings "github.com/synnaxlabs/arc/stl/strings"
	"github.com/synnaxlabs/arc/stl/testutil"
	stltime "github.com/synnaxlabs/arc/stl/time"
	"github.com/synnaxlabs/arc/stl/wasm"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

var _ = Describe("ConvertLiteralValue", func() {
	DescribeTable("supported numeric and timestamp types",
		func(v any, expected uint64) {
			Expect(wasm.ConvertLiteralValue(v)).To(Equal(expected))
		},
		Entry("int8", int8(1), uint64(1)),
		Entry("int16", int16(2), uint64(2)),
		Entry("int32", int32(3), uint64(3)),
		Entry("int64", int64(4), uint64(4)),
		Entry("uint8", uint8(5), uint64(5)),
		Entry("uint16", uint16(6), uint64(6)),
		Entry("uint32", uint32(7), uint64(7)),
		Entry("uint64", uint64(8), uint64(8)),
		Entry("float32", float32(1.5), uint64(math.Float32bits(1.5))),
		Entry("float64", float64(2.5), math.Float64bits(2.5)),
		Entry("telem.TimeStamp", telem.TimeStamp(9), uint64(9)),
		Entry("telem.TimeSpan", telem.TimeSpan(10), uint64(10)),
		Entry("bool true", true, uint64(1)),
		Entry("bool false", false, uint64(0)),
	)

	DescribeTable("unsupported types return an error instead of panicking",
		func(v any) {
			Expect(
				wasm.ConvertLiteralValue(v),
			).Error().
				To(MatchError(ContainSubstring("unsupported literal value type")))
		},
		Entry("string", "x"),
	)
})

// testHarness encapsulates common test setup for wasm module tests.
type testHarness struct {
	factory      node.Factory
	module       *wasm.Module
	state        *node.ProgramState
	wasmRT       wazero.Runtime
	guest        api.Module
	channelState *channels.ProgramState
	prog         program.Program
	analyzed     ir.IR
	graph        arc.Graph
	errors       []error
	done         bool
}

func (h *testHarness) ChannelState() *channels.ProgramState { return h.channelState }

// newHarness creates a new test harness from a graph definition.
func newHarness(
	ctx context.Context,
	g arc.Graph,
	chans []symbol.Symbol,
	channelDigests ...channels.Digest,
) *testHarness {
	GinkgoHelper()
	return newHarnessOn(
		ctx, wazero.NewRuntimeConfigCompiler(), g, chans, channelDigests...,
	)
}

// newHarnessOn creates a test harness whose guest runs on a runtime with cfg.
func newHarnessOn(
	ctx context.Context,
	cfg wazero.RuntimeConfig,
	g arc.Graph,
	chans []symbol.Symbol,
	channelDigests ...channels.Digest,
) *testHarness {
	GinkgoHelper()
	prog := MustSucceed(arc.CompileGraph(ctx, g, NewRoot(nil, chans...)))
	parsed := MustSucceed(graph.Parse(g))
	analyzed, diagnostics := graph.Analyze(ctx, parsed, NewGraphRoot(nil, chans...))
	Expect(diagnostics).To(HaveNoDiagnostics())
	h := newProgramHarness(ctx, cfg, prog, analyzed, channelDigests...)
	h.graph = g
	return h
}

// newProgramHarness creates a test harness that runs prog, whose analyzed IR is
// analyzed, on a runtime with cfg.
func newProgramHarness(
	ctx context.Context,
	cfg wazero.RuntimeConfig,
	prog program.Program,
	analyzed ir.IR,
	channelDigests ...channels.Digest,
) *testHarness {
	GinkgoHelper()
	s := MustSucceed(node.New(analyzed))

	stringsState := stlstrings.NewProgramState()
	seriesState := series.NewProgramState()
	outputs := set.New(lo.Map(channelDigests, func(d channels.Digest, _ int) uint32 {
		return d.Key
	})...)
	channelState := channels.NewProgramState(
		channelDigests,
		channels.NewGroups(channelDigests, outputs, prog.TimeGroups),
	)

	wasmRT := wazero.NewRuntimeWithConfig(ctx, cfg)
	statefulMod := MustSucceed(stateful.NewHost(ctx, wasmRT, seriesState, stringsState))
	MustSucceed(series.NewHost(ctx, wasmRT, seriesState, stringsState))
	stringsMod := MustSucceed(stlstrings.NewHost(ctx, wasmRT, stringsState, nil))
	mathMod := MustSucceed(stlmath.NewHost(ctx, wasmRT))
	errorsMod := MustSucceed(stlerrors.NewHost(ctx, wasmRT, nil))
	MustSucceed(stltime.NewHost(
		ctx,
		wasmRT,
		stringsState,
		channelState,
		discardReport,
	))
	channelMod := MustSucceed(channels.NewHost(ctx, wasmRT, channelState, stringsState))

	guest := MustSucceed(wasmRT.Instantiate(ctx, prog.WASM))
	stringsMod.SetMemory(guest.Memory())
	errorsMod.SetMemory(guest.Memory())

	module := &wasm.Module{
		Module:        guest,
		Memory:        guest.Memory(),
		Strings:       stringsState,
		Series:        seriesState,
		Channels:      channelState,
		NodeKeySetter: statefulMod,
		BatchCapacity: wasm.DefaultBatchCapacity,
	}
	factory := node.CompoundFactory{module, channelMod, mathMod}
	return &testHarness{
		module:       module,
		prog:         prog,
		analyzed:     analyzed,
		state:        s,
		wasmRT:       wasmRT,
		guest:        guest,
		channelState: channelState,
		factory:      factory,
	}
}

func (h *testHarness) Close(ctx context.Context) {
	GinkgoHelper()
	Expect(h.guest.Close(ctx)).To(Succeed())
	Expect(h.wasmRT.Close(ctx)).To(Succeed())
}

func (h *testHarness) SetInput(nodeKey string, idx int, data, time telem.Series) {
	n := h.state.Node(nodeKey)
	*n.Output(idx) = data
	*n.OutputTime(idx) = time
	n.MarkFresh(idx)
}

func (h *testHarness) CreateNode(ctx context.Context, nodeKey string) node.Node {
	GinkgoHelper()
	return MustSucceed(h.factory.Create(node.Config{
		Node:    h.analyzed.Nodes.Get(nodeKey),
		State:   h.state.Node(nodeKey),
		Program: h.prog,
	}))
}

// Execute creates and runs the named node, returning the set of output
// names marked changed.
func (h *testHarness) Execute(ctx context.Context, nodeKey string) set.Set[string] {
	GinkgoHelper()
	return h.NextChanged(ctx, h.CreateNode(ctx, nodeKey), nodeKey)
}

// NextChanged calls n.Next and returns the set of output names that were
// marked changed during the call. nodeKey identifies which IR node owns
// n so that the MarkChanged ordinal can be resolved back to a name —
// production runtime nodes only deal in ordinals.
func (h *testHarness) NextChanged(
	ctx context.Context,
	n node.Node,
	nodeKey string,
) set.Set[string] {
	outputs := h.analyzed.Nodes.Get(nodeKey).Outputs
	changed := make(set.Set[string])
	h.errors = nil
	h.done = false
	n.Next(node.Context{
		Context:       ctx,
		ReserveStamps: testutil.ReserveStamps(0),
		MarkDone:      func() { h.done = true },
		MarkChanged: func(i int) {
			if i >= 0 && i < len(outputs) {
				changed.Add(outputs[i].Name)
			}
		},
		ReportError: func(err error) { h.errors = append(h.errors, err) },
	})
	return changed
}

func (h *testHarness) Errors() []error { return h.errors }

func (h *testHarness) Done() bool { return h.done }

func (h *testHarness) Outputs(nodeKey string) types.Params {
	return h.analyzed.Nodes.Get(nodeKey).Outputs
}

func (h *testHarness) Output(nodeKey string, idx int) telem.Series {
	return *h.state.Node(nodeKey).Output(idx)
}

func (h *testHarness) OutputTime(nodeKey string, idx int) telem.Series {
	return *h.state.Node(nodeKey).OutputTime(idx)
}

// newTextHarness creates a test harness from text source code.
func newTextHarness(
	ctx context.Context,
	source string,
	chans []symbol.Symbol,
	channelDigests ...channels.Digest,
) *testHarness {
	GinkgoHelper()
	root := symbol.NewRoot(nil, stl.NewSymbols())
	for i := range chans {
		s := chans[i]
		root.Parent.AddChild(&s)
	}
	prog := MustSucceed(arc.CompileText(ctx, arc.Text{Raw: source}, root))
	return newProgramHarness(
		ctx, wazero.NewRuntimeConfigCompiler(), prog, prog.IR, channelDigests...,
	)
}

// singleFunctionGraph creates a simple graph with one function and one node.
func singleFunctionGraph(key string, outType types.Type, body string) arc.Graph {
	return arc.Graph{
		Functions: []ir.Function{{
			Key:     key,
			Inputs:  types.Params{},
			Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: outType}},
			Body:    ir.Body{Raw: body},
		}},
		Nodes:  []graph.Node{{Key: key}},
		Inputs: map[string]msgpack.EncodedJSON{key: {"type": key}},
	}
}

// binaryTwoOutputGraph mirrors binaryOpGraph for a function with two outputs, which
// never takes the batched path.
func binaryTwoOutputGraph(
	opKey string,
	lhsKey, rhsKey string,
	inType, outType types.Type,
	outA, outB string,
	body string,
) arc.Graph {
	g := binaryOpGraph(opKey, lhsKey, rhsKey, inType, outType, body)
	g.Functions[0].Outputs = types.Params{
		{Name: outA, Type: outType},
		{Name: outB, Type: outType},
	}
	return g
}

// binaryOpGraph creates a graph with two input nodes and one binary operation node.
func binaryOpGraph(
	opKey string,
	lhsKey, rhsKey string,
	inType, outType types.Type,
	body string,
) arc.Graph {
	dummyBody := ir.Body{Raw: `{ return 1 }`}
	if inType.Kind == types.KindF32 || inType.Kind == types.KindF64 {
		dummyBody = ir.Body{Raw: `{ return 1.0 }`}
	}
	return arc.Graph{
		Functions: []ir.Function{
			{
				Key: opKey,
				Inputs: types.Params{
					{Name: "lhs", Type: inType},
					{Name: "rhs", Type: inType},
				},
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: outType}},
				Body:    ir.Body{Raw: body},
			},
			{
				Key:     lhsKey,
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: inType}},
				Body:    dummyBody,
			},
			{
				Key:     rhsKey,
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: inType}},
				Body:    dummyBody,
			},
		},
		Nodes: []graph.Node{
			{Key: lhsKey},
			{Key: rhsKey},
			{Key: opKey},
		},
		Inputs: map[string]msgpack.EncodedJSON{
			lhsKey: {"type": lhsKey},
			rhsKey: {"type": rhsKey},
			opKey:  {"type": opKey},
		},
		Edges: graph.Edges{
			{
				Source: ir.Handle{Node: lhsKey, Param: ir.DefaultOutputParam},
				Target: ir.Handle{Node: opKey, Param: "lhs"},
			},
			{
				Source: ir.Handle{Node: rhsKey, Param: ir.DefaultOutputParam},
				Target: ir.Handle{Node: opKey, Param: "rhs"},
			},
		},
	}
}

// sumProductGraph returns a graph of the function math_ops, which writes a + b to sum
// and a * b to product. The source nodes a and b feed its inputs.
func sumProductGraph() arc.Graph {
	source := func(key string) ir.Function {
		return ir.Function{
			Key:     key,
			Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.I64()}},
			Body:    ir.Body{Raw: `{ return 1 }`},
		}
	}
	return arc.Graph{
		Functions: []ir.Function{
			{
				Key: "math_ops",
				Inputs: types.Params{
					{Name: "a", Type: types.I64()},
					{Name: "b", Type: types.I64()},
				},
				Outputs: types.Params{
					{Name: "sum", Type: types.I64()},
					{Name: "product", Type: types.I64()},
				},
				Body: ir.Body{Raw: `{
					sum = a + b
					product = a * b
				}`},
			},
			source("a"),
			source("b"),
		},
		Nodes: []graph.Node{{Key: "a"}, {Key: "b"}, {Key: "math_ops"}},
		Inputs: map[string]msgpack.EncodedJSON{
			"a":        {"type": "a"},
			"b":        {"type": "b"},
			"math_ops": {"type": "math_ops"},
		},
		Edges: graph.Edges{
			{
				Source: ir.Handle{Node: "a", Param: ir.DefaultOutputParam},
				Target: ir.Handle{Node: "math_ops", Param: "a"},
			},
			{
				Source: ir.Handle{Node: "b", Param: ir.DefaultOutputParam},
				Target: ir.Handle{Node: "math_ops", Param: "b"},
			},
		},
	}
}

// stringInputGraph returns a graph of the function opKey over string inputs. A source
// node named src_<input> feeds each input.
func stringInputGraph(
	opKey string,
	outType types.Type,
	body string,
	inputs ...string,
) arc.Graph {
	fn := ir.Function{
		Key:     opKey,
		Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: outType}},
		Body:    ir.Body{Raw: body},
	}
	g := arc.Graph{Inputs: map[string]msgpack.EncodedJSON{opKey: {"type": opKey}}}
	for _, in := range inputs {
		src := "src_" + in
		fn.Inputs = append(fn.Inputs, types.Param{Name: in, Type: types.String()})
		g.Functions = append(g.Functions, ir.Function{
			Key:     src,
			Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.String()}},
			Body:    ir.Body{Raw: `{ return "" }`},
		})
		g.Nodes = append(g.Nodes, graph.Node{Key: src})
		g.Inputs[src] = msgpack.EncodedJSON{"type": src}
		g.Edges = append(g.Edges, graph.Edge{
			Source: ir.Handle{Node: src, Param: ir.DefaultOutputParam},
			Target: ir.Handle{Node: opKey, Param: in},
		})
	}
	g.Functions = append(g.Functions, fn)
	g.Nodes = append(g.Nodes, graph.Node{Key: opKey})
	return g
}

// expectOutput is a helper that executes a single-function graph and checks the first
// output element.
func expectOutput[T telem.Sample](
	ctx context.Context,
	key string,
	outType types.Type,
	body string,
	chans []symbol.Symbol,
	expected T,
) {
	GinkgoHelper()
	g := singleFunctionGraph(key, outType, body)
	h := newHarness(ctx, g, chans)
	DeferCleanup(h.Close)
	h.Execute(ctx, key)
	result := h.Output(key, 0)
	Expect(result.Unmarshal[T]()[0]).To(Equal(expected))
}

var _ = Describe("WASM", func() {
	Describe("Param count validation", func() {
		// withInputCount returns a copy of prog whose "add" function declares n inputs,
		// simulating a compiler that miscounts against the WASM export.
		withInputCount := func(prog program.Program, n int) program.Program {
			functions := slices.Clone(prog.Functions)
			for i := range functions {
				if functions[i].Key != "add" {
					continue
				}
				inputs := make(types.Params, n)
				for j := range inputs {
					inputs[j] = types.Param{Name: "lhs", Type: types.I64()}
				}
				functions[i].Inputs = inputs
			}
			prog.Functions = functions
			return prog
		}

		DescribeTable("Should reject an input count the WASM export cannot accept",
			func(ctx SpecContext, declared int) {
				g := binaryOpGraph(
					"add",
					"lhs",
					"rhs",
					types.I64(),
					types.I64(),
					`{ return lhs + rhs }`,
				)
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)

				Expect(h.factory.Create(node.Config{
					Node:    h.analyzed.Nodes.Get("add"),
					State:   h.state.Node("add"),
					Program: withInputCount(h.prog, declared),
				})).Error().To(MatchError(ContainSubstring(
					"node add declares " + strconv.Itoa(declared) +
						" inputs, but \"add\" takes 2 params",
				)))
			},
			Entry("too few", 1),
			Entry("too many", 3),
		)

		It("Should accept a matching input count", func(ctx SpecContext) {
			g := binaryOpGraph(
				"add",
				"lhs",
				"rhs",
				types.I64(),
				types.I64(),
				`{ return lhs + rhs }`,
			)
			h := newHarness(ctx, g, nil)
			DeferCleanup(h.Close)

			Expect(MustSucceed(h.factory.Create(node.Config{
				Node:    h.analyzed.Nodes.Get("add"),
				State:   h.state.Node("add"),
				Program: withInputCount(h.prog, 2),
			}))).ToNot(BeNil())
		})
	})

	Describe("Next with mismatched input lengths", func() {
		It(
			"Should repeat shorter input values to match longest input",
			func(ctx SpecContext) {
				g := binaryOpGraph(
					"add",
					"lhs",
					"rhs",
					types.I64(),
					types.I64(),
					`{ return lhs + rhs }`,
				)
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)

				h.SetInput(
					"lhs",
					0,
					telem.NewSeriesV[int64](1, 2, 3, 4, 5),
					telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5),
				)
				h.SetInput(
					"rhs",
					0,
					telem.NewSeriesV[int64](10, 20),
					telem.NewSeriesSecondsTSV(1, 2),
				)

				changed := h.Execute(ctx, "add")
				Expect(changed.Contains(ir.DefaultOutputParam)).To(BeTrue())

				result := h.Output("add", 0)
				Expect(result.Len()).To(Equal(int64(5)))
				Expect(
					result.Unmarshal[int64](),
				).To(Equal([]int64{11, 22, 13, 24, 15}))
				Expect(
					h.OutputTime("add", 0),
				).To(MatchSeries(telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5)))
			},
		)

		It("Should handle equal length inputs correctly", func(ctx SpecContext) {
			g := binaryOpGraph(
				"multiply",
				"a",
				"b",
				types.I32(),
				types.I32(),
				`{ return lhs * rhs }`,
			)
			h := newHarness(ctx, g, nil)
			DeferCleanup(h.Close)

			h.SetInput(
				"a",
				0,
				telem.NewSeriesV[int32](2, 3, 4),
				telem.NewSeriesSecondsTSV(10, 20, 30),
			)
			h.SetInput(
				"b",
				0,
				telem.NewSeriesV[int32](5, 6, 7),
				telem.NewSeriesSecondsTSV(10, 20, 30),
			)

			h.Execute(ctx, "multiply")
			result := h.Output("multiply", 0)
			Expect(result.Len()).To(Equal(int64(3)))
			Expect(result.Unmarshal[int32]()).To(Equal([]int32{10, 18, 28}))
		})

		It(
			"Should repeat single value input across all iterations",
			func(ctx SpecContext) {
				g := binaryOpGraph(
					"subtract",
					"x",
					"y",
					types.F32(),
					types.F32(),
					`{ return lhs - rhs }`,
				)
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)

				h.SetInput(
					"x",
					0,
					telem.NewSeriesV[float32](100.0, 200.0, 300.0, 400.0),
					telem.NewSeriesSecondsTSV(5, 10, 15, 20),
				)
				h.SetInput(
					"y",
					0,
					telem.NewSeriesV[float32](25.0),
					telem.NewSeriesSecondsTSV(5),
				)

				h.Execute(ctx, "subtract")
				result := h.Output("subtract", 0)
				Expect(result.Len()).To(Equal(int64(4)))
				Expect(
					result.Unmarshal[float32](),
				).To(Equal([]float32{75.0, 175.0, 275.0, 375.0}))
			},
		)
	})

	Describe("Done marks", func() {
		It(
			"Should mark done only after a function without outputs runs",
			func(ctx SpecContext) {
				g := binaryOpGraph("sink", "lhs", "rhs", types.I64(), types.I64(), `{}`)
				g.Functions[0].Outputs = nil
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)
				n := h.CreateNode(ctx, "sink")
				h.SetInput(
					"lhs",
					0,
					telem.NewSeriesV[int64](1),
					telem.NewSeriesSecondsTSV(1),
				)
				h.NextChanged(ctx, n, "sink")
				Expect(h.Done()).To(BeFalse())
				h.SetInput(
					"rhs",
					0,
					telem.NewSeriesV[int64](2),
					telem.NewSeriesSecondsTSV(1),
				)
				h.NextChanged(ctx, n, "sink")
				Expect(h.Done()).To(BeTrue())
			},
		)

		It("Should not mark done when the function traps", func(ctx SpecContext) {
			g := binaryOpGraph(
				"div",
				"lhs",
				"rhs",
				types.I32(),
				types.I32(),
				`{ return lhs / rhs }`,
			)
			h := newHarness(ctx, g, nil)
			DeferCleanup(h.Close)
			h.SetInput(
				"lhs",
				0,
				telem.NewSeriesV[int32](1),
				telem.NewSeriesSecondsTSV(1),
			)
			h.SetInput(
				"rhs",
				0,
				telem.NewSeriesV[int32](0),
				telem.NewSeriesSecondsTSV(1),
			)
			h.Execute(ctx, "div")
			Expect(h.Errors()).To(HaveLen(1))
			Expect(h.Errors()[0]).To(MatchError(
				"WASM execution failed in node div at sample 0/1: integer divide by zero",
			))
			Expect(h.Done()).To(BeFalse())
		})
	})

	Describe("Next with multiple outputs", func() {
		It(
			"Should handle functions with multiple outputs and mismatched input lengths",
			func(ctx SpecContext) {
				g := sumProductGraph()
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)

				h.SetInput(
					"a",
					0,
					telem.NewSeriesV[int64](10, 20, 30),
					telem.NewSeriesSecondsTSV(1, 2, 3),
				)
				h.SetInput(
					"b",
					0,
					telem.NewSeriesV[int64](5),
					telem.NewSeriesSecondsTSV(1),
				)

				changed := h.Execute(ctx, "math_ops")
				Expect(changed.Contains("sum")).To(BeTrue())
				Expect(changed.Contains("product")).To(BeTrue())

				sumResult := h.Output("math_ops", 0)
				Expect(
					sumResult.Unmarshal[int64](),
				).To(Equal([]int64{15, 25, 35}))

				productResult := h.Output("math_ops", 1)
				Expect(
					productResult.Unmarshal[int64](),
				).To(Equal([]int64{50, 100, 150}))
			},
		)

		Describe("Outputs that a run does not write", func() {
			var (
				h    *testHarness
				n    node.Node
				send func(...int64) set.Set[string]
			)
			BeforeEach(func(ctx SpecContext) {
				h = newTextHarness(ctx, `
func split() {x i64} (high i64, low i64, label str) {
	y := 100 / x
	if x > 5 {
		high = y
		label = f"{y}"
	} else {
		low = y
	}
}
x -> split() -> {high: high, low: low, label: label}
`, []symbol.Symbol{
					{
						Name: "x",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I64()),
						ID:   100,
					},
					{
						Name: "high",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I64()),
						ID:   101,
					},
					{
						Name: "low",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I64()),
						ID:   102,
					},
					{
						Name: "label",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.String()),
						ID:   103,
					},
				},
					channels.Digest{Key: 100, DataType: telem.Int64T},
					channels.Digest{Key: 101, DataType: telem.Int64T},
					channels.Digest{Key: 102, DataType: telem.Int64T},
					channels.Digest{Key: 103, DataType: telem.StringT},
				)
				DeferCleanup(h.Close)
				n = h.CreateNode(ctx, "split_0")
				send = func(values ...int64) set.Set[string] {
					h.SetInput(
						"on_x_0",
						0,
						telem.NewSeriesV(values...),
						stamps(int64(len(values))),
					)
					return h.NextChanged(ctx, n, "split_0")
				}
			})

			It("Should keep the last value of each", func() {
				Expect(send(10, 20)).To(HaveLen(2))
				Expect(send(2)).To(Equal(set.New("low")))
				Expect(h.Output("split_0", 0)).To(MatchSeriesDataV[int64](10, 5))
				Expect(h.OutputTime("split_0", 0).Len()).To(Equal(int64(2)))
				Expect(h.Output("split_0", 1)).To(MatchSeriesDataV[int64](50))
				Expect(h.Output("split_0", 2)).To(MatchSeriesDataV("10", "5"))
			})

			It("Should not give a reader the samples before a trap", func() {
				send(10)
				held := h.Output("split_0", 0)
				Expect(send(20, 0)).To(BeEmpty())
				Expect(h.Errors()).To(HaveLen(1))
				Expect(held).To(MatchSeriesDataV[int64](10))
				Expect(h.Output("split_0", 0).Len()).To(BeZero())
				Expect(h.Output("split_0", 2).Len()).To(BeZero())
			})
		})

		Describe("A node that joins an output with another input", func() {
			var (
				h          *testHarness
				split, sum node.Node
				at         func(context.Context, int64) telem.Series
			)
			BeforeEach(func(ctx SpecContext) {
				i64 := types.I64()
				source := func(key string) ir.Function {
					return ir.Function{
						Key: key,
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: i64},
						},
						Body: ir.Body{Raw: `{ return 1 }`},
					}
				}
				h = newHarness(ctx, arc.Graph{
					Functions: []ir.Function{
						source("x"),
						source("other"),
						{
							Key:    "split",
							Inputs: types.Params{{Name: "v", Type: i64}},
							Outputs: types.Params{
								{Name: "high", Type: i64},
								{Name: "low", Type: i64},
							},
							Body: ir.Body{Raw: `{
								y := 100 / v
								if v > 5 {
									high = y
								} else {
									low = y
								}
							}`},
						},
						{
							Key: "sum",
							Inputs: types.Params{
								{Name: "lhs", Type: i64},
								{Name: "rhs", Type: i64},
							},
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: i64},
							},
							Body: ir.Body{Raw: `{ return lhs + rhs }`},
						},
					},
					Nodes: []graph.Node{
						{Key: "x"}, {Key: "other"}, {Key: "split"}, {Key: "sum"},
					},
					Inputs: map[string]msgpack.EncodedJSON{
						"x":     {"type": "x"},
						"other": {"type": "other"},
						"split": {"type": "split"},
						"sum":   {"type": "sum"},
					},
					Edges: graph.Edges{
						{
							Source: ir.Handle{Node: "x", Param: ir.DefaultOutputParam},
							Target: ir.Handle{Node: "split", Param: "v"},
						},
						{
							Source: ir.Handle{Node: "split", Param: "high"},
							Target: ir.Handle{Node: "sum", Param: "lhs"},
						},
						{
							Source: ir.Handle{
								Node: "other", Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{Node: "sum", Param: "rhs"},
						},
					},
				}, nil)
				DeferCleanup(h.Close)
				split, sum = h.CreateNode(ctx, "split"), h.CreateNode(ctx, "sum")
				at = func(ctx context.Context, other int64) telem.Series {
					h.SetInput("other", 0, telem.NewSeriesV(other), stamps(1))
					h.NextChanged(ctx, sum, "sum")
					return h.Output("sum", 0)
				}
			})
			send := func(ctx context.Context, values ...int64) {
				h.SetInput(
					"x",
					0,
					telem.NewSeriesV(values...),
					stamps(int64(len(values))),
				)
				h.NextChanged(ctx, split, "split")
			}

			It(
				"Should read the last value of an unwritten output",
				func(ctx SpecContext) {
					send(ctx, 10)
					Expect(at(ctx, 1)).To(MatchSeriesDataV[int64](11))
					send(ctx, 2)
					Expect(at(ctx, 2)).To(MatchSeriesDataV[int64](12))
				},
			)

			It("Should not read the samples before a trap", func(ctx SpecContext) {
				send(ctx, 10, 10)
				send(ctx, 10)
				Expect(at(ctx, 1)).To(MatchSeriesDataV[int64](11))
				send(ctx, 20, 0)
				Expect(at(ctx, 2)).To(MatchSeriesDataV[int64](12))
			})
		})
	})

	Describe("Runtime Operations - ProgramState Persistence", func() {
		It("Should re-initialize stateful variables on reset", func(ctx SpecContext) {
			g := singleFunctionGraph("counter", types.I64(), `{
				count i64 $= 0
				count = count + 1
				return count
			}`)
			h := newHarness(ctx, g, nil)
			DeferCleanup(h.Close)

			n := h.CreateNode(ctx, "counter")

			h.NextChanged(ctx, n, "counter")
			Expect(
				h.Output("counter", 0).Unmarshal[int64]()[0],
			).To(Equal(int64(1)))

			n.Reset(node.Context{})
			h.NextChanged(ctx, n, "counter")
			Expect(
				h.Output("counter", 0).Unmarshal[int64]()[0],
			).To(Equal(int64(1)))

			n.Reset(node.Context{})
			h.NextChanged(ctx, n, "counter")
			Expect(
				h.Output("counter", 0).Unmarshal[int64]()[0],
			).To(Equal(int64(1)))
		})

		It(
			"Should isolate stateful variables between different functions",
			func(ctx SpecContext) {
				g := arc.Graph{
					Functions: []ir.Function{
						{
							Key: "counter1",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I64()},
							},
							Body: ir.Body{Raw: `{
							count i64 $= 0
							count = count + 1
							return count
						}`},
						},
						{
							Key: "counter2",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I64()},
							},
							Body: ir.Body{Raw: `{
							count i64 $= 0
							count = count + 10
							return count
						}`},
						},
					},
					Nodes: []graph.Node{
						{Key: "c1"},
						{Key: "c2"},
					},
					Inputs: map[string]msgpack.EncodedJSON{
						"c1": {"type": "counter1"},
						"c2": {"type": "counter2"},
					},
				}
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)

				n1 := h.CreateNode(ctx, "c1")
				n2 := h.CreateNode(ctx, "c2")
				nCtx := node.Context{
					Context:       ctx,
					ReserveStamps: testutil.ReserveStamps(0),
					MarkDone:      func() {},
					MarkChanged:   func(int) {},
				}

				n1.Next(nCtx)
				Expect(
					h.Output("c1", 0).Unmarshal[int64]()[0],
				).To(Equal(int64(1)))

				n2.Next(nCtx)
				Expect(
					h.Output("c2", 0).Unmarshal[int64]()[0],
				).To(Equal(int64(10)))

				n1.Reset(node.Context{})
				n1.Next(nCtx)
				Expect(
					h.Output("c1", 0).Unmarshal[int64]()[0],
				).To(Equal(int64(1)))

				n2.Reset(node.Context{})
				n2.Next(nCtx)
				Expect(
					h.Output("c2", 0).Unmarshal[int64]()[0],
				).To(Equal(int64(10)))
			},
		)

		It(
			"Should isolate stateful variables between nodes of the same function",
			func(ctx SpecContext) {
				// This test verifies that two node instances of the same function type
				// have separate state storage (important fix for node instance
				// isolation)
				g := arc.Graph{
					Functions: []ir.Function{
						{
							Key: "counter",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I64()},
							},
							Body: ir.Body{Raw: `{
							count i64 $= 0
							count = count + 1
							return count
						}`},
						},
					},
					Nodes: []graph.Node{
						{Key: "counter_a"},
						{Key: "counter_b"},
					},
					Inputs: map[string]msgpack.EncodedJSON{
						"counter_a": {"type": "counter"},
						"counter_b": {"type": "counter"},
					},
				}
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)

				n1 := h.CreateNode(ctx, "counter_a")
				n2 := h.CreateNode(ctx, "counter_b")
				nCtx := node.Context{
					Context:       ctx,
					ReserveStamps: testutil.ReserveStamps(0),
					MarkDone:      func() {},
					MarkChanged:   func(int) {},
				}

				// First execution of counter_a should return 1
				n1.Next(nCtx)
				Expect(
					h.Output("counter_a", 0).Unmarshal[int64]()[0],
				).To(Equal(int64(1)))

				// First execution of counter_b should ALSO return 1 (not 2!)
				// because it has its own separate state
				n2.Next(nCtx)
				Expect(
					h.Output("counter_b", 0).Unmarshal[int64]()[0],
				).To(Equal(int64(1)))

				// Reset re-initializes counter_a's own state, leaving counter_b's
				// intact
				n1.Reset(node.Context{})
				n1.Next(nCtx)
				Expect(
					h.Output("counter_a", 0).Unmarshal[int64]()[0],
				).To(Equal(int64(1)))

				n2.Reset(node.Context{})
				n2.Next(nCtx)
				Expect(
					h.Output("counter_b", 0).Unmarshal[int64]()[0],
				).To(Equal(int64(1)))

				n1.Reset(node.Context{})
				n1.Next(nCtx)
				Expect(
					h.Output("counter_a", 0).Unmarshal[int64]()[0],
				).To(Equal(int64(1)))

				// counter_b was not reset or re-executed, so its output stands
				Expect(
					h.Output("counter_b", 0).Unmarshal[int64]()[0],
				).To(Equal(int64(1)))
			},
		)
	})

	Describe("Optional Parameters", func() {
		It(
			"Should use default value for unconnected optional input",
			func(ctx SpecContext) {
				g := arc.Graph{
					Functions: []ir.Function{
						{
							Key: "add",
							Inputs: types.Params{
								{Name: "x", Type: types.I64()},
								{Name: "y", Type: types.I64(), Value: int64(10)},
							},
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I64()},
							},
							Body: ir.Body{Raw: `{ return x + y }`},
						},
						{
							Key: "x",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I64()},
							},
							Body: ir.Body{Raw: `{ return 1 }`},
						},
					},
					Nodes: []graph.Node{{Key: "x"}, {Key: "add"}},
					Inputs: map[string]msgpack.EncodedJSON{
						"x":   {"type": "x"},
						"add": {"type": "add"},
					},
					Edges: graph.Edges{
						{
							Source: ir.Handle{
								Node:  "x",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{Node: "add", Param: "x"},
						},
					},
				}
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)

				h.SetInput(
					"x",
					0,
					telem.NewSeriesV[int64](5, 15, 25),
					telem.NewSeriesSecondsTSV(1, 2, 3),
				)
				h.Execute(ctx, "add")
				Expect(
					h.Output("add", 0).Unmarshal[int64](),
				).To(Equal([]int64{15, 25, 35}))
			},
		)

		It("Should handle multiple optional parameters", func(ctx SpecContext) {
			g := arc.Graph{
				Functions: []ir.Function{
					{
						Key: "compute",
						Inputs: types.Params{
							{Name: "a", Type: types.I32()},
							{Name: "b", Type: types.I32(), Value: int32(2)},
							{Name: "c", Type: types.I32(), Value: int32(3)},
						},
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.I32()},
						},
						Body: ir.Body{Raw: `{ return a * b + c }`},
					},
					{
						Key: "a",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.I32()},
						},
						Body: ir.Body{Raw: `{ return 1 }`},
					},
				},
				Nodes: []graph.Node{{Key: "a"}, {Key: "compute"}},
				Inputs: map[string]msgpack.EncodedJSON{
					"a":       {"type": "a"},
					"compute": {"type": "compute"},
				},
				Edges: graph.Edges{
					{
						Source: ir.Handle{Node: "a", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "compute", Param: "a"},
					},
				},
			}
			h := newHarness(ctx, g, nil)
			DeferCleanup(h.Close)

			h.SetInput(
				"a",
				0,
				telem.NewSeriesV[int32](5, 10),
				telem.NewSeriesSecondsTSV(1, 2),
			)
			h.Execute(ctx, "compute")
			Expect(
				h.Output("compute", 0).Unmarshal[int32](),
			).To(Equal([]int32{13, 23}))
		})

		It("Should handle float64 optional parameters", func(ctx SpecContext) {
			g := arc.Graph{
				Functions: []ir.Function{
					{
						Key: "scale",
						Inputs: types.Params{
							{Name: "value", Type: types.F64()},
							{Name: "factor", Type: types.F64(), Value: 2.5},
						},
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F64()},
						},
						Body: ir.Body{Raw: `{ return value * factor }`},
					},
					{
						Key: "value",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F64()},
						},
						Body: ir.Body{Raw: `{ return 1.0 }`},
					},
				},
				Nodes: []graph.Node{{Key: "value"}, {Key: "scale"}},
				Inputs: map[string]msgpack.EncodedJSON{
					"value": {"type": "value"},
					"scale": {"type": "scale"},
				},
				Edges: graph.Edges{
					{
						Source: ir.Handle{
							Node:  "value",
							Param: ir.DefaultOutputParam,
						},
						Target: ir.Handle{Node: "scale", Param: "value"},
					},
				},
			}
			h := newHarness(ctx, g, nil)
			DeferCleanup(h.Close)

			h.SetInput(
				"value",
				0,
				telem.NewSeriesV(10.0, 20.0),
				telem.NewSeriesSecondsTSV(1, 2),
			)
			h.Execute(ctx, "scale")
			Expect(
				h.Output("scale", 0).Unmarshal[float64](),
			).To(Equal([]float64{25.0, 50.0}))
		})

		It("Should decode a stored non-finite parameter", func(ctx SpecContext) {
			g := arc.Graph{
				Functions: []ir.Function{
					{
						Key: "scale",
						Inputs: types.Params{
							{Name: "value", Type: types.F64()},
							{Name: "factor", Type: types.F64(), Value: "-Infinity"},
						},
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F64()},
						},
						Body: ir.Body{Raw: `{ return value * factor }`},
					},
					{
						Key: "value",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F64()},
						},
						Body: ir.Body{Raw: `{ return 1.0 }`},
					},
				},
				Nodes: []graph.Node{{Key: "value"}, {Key: "scale"}},
				Inputs: map[string]msgpack.EncodedJSON{
					"value": {"type": "value"},
					"scale": {"type": "scale"},
				},
				Edges: graph.Edges{
					{
						Source: ir.Handle{
							Node:  "value",
							Param: ir.DefaultOutputParam,
						},
						Target: ir.Handle{Node: "scale", Param: "value"},
					},
				},
			}
			h := newHarness(ctx, g, nil)
			DeferCleanup(h.Close)
			h.SetInput("value", 0, telem.NewSeriesV(2.0), telem.NewSeriesSecondsTSV(1))
			h.Execute(ctx, "scale")
			Expect(h.Output("scale", 0).Unmarshal[float64]()).
				To(Equal([]float64{math.Inf(-1)}))
		})

		It(
			"Should allow overriding optional parameter with connected edge",
			func(ctx SpecContext) {
				g := binaryOpGraph(
					"add",
					"x",
					"y",
					types.I64(),
					types.I64(),
					`{ return lhs + rhs }`,
				)
				// Modify to add optional value
				g.Functions[0].Inputs[1].Value = int64(10)

				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)

				h.SetInput(
					"x",
					0,
					telem.NewSeriesV[int64](5),
					telem.NewSeriesSecondsTSV(1),
				)
				h.SetInput(
					"y",
					0,
					telem.NewSeriesV[int64](100),
					telem.NewSeriesSecondsTSV(1),
				)
				h.Execute(ctx, "add")
				Expect(
					h.Output("add", 0).Unmarshal[int64](),
				).To(Equal([]int64{105}))
			},
		)

		It(
			"Should bind a literal input ordered before an edge-fed input",
			func(ctx SpecContext) {
				g := arc.Graph{
					Functions: []ir.Function{
						{
							Key: "scale",
							Inputs: types.Params{
								{Name: "gain", Type: types.F64(), Value: 3.0},
								{Name: "value", Type: types.F64()},
							},
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.F64()},
							},
							Body: ir.Body{Raw: `{ return gain * value }`},
						},
						{
							Key: "value",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.F64()},
							},
							Body: ir.Body{Raw: `{ return 1.0 }`},
						},
					},
					Nodes: []graph.Node{{Key: "value"}, {Key: "scale"}},
					Inputs: map[string]msgpack.EncodedJSON{
						"value": {"type": "value"},
						"scale": {"type": "scale"},
					},
					Edges: graph.Edges{
						{
							Source: ir.Handle{
								Node:  "value",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{Node: "scale", Param: "value"},
						},
					},
				}
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)

				h.SetInput(
					"value",
					0,
					telem.NewSeriesV(10.0, 20.0),
					telem.NewSeriesSecondsTSV(1, 2),
				)
				h.Execute(ctx, "scale")
				Expect(
					h.Output("scale", 0).Unmarshal[float64](),
				).To(Equal([]float64{30.0, 60.0}))
			},
		)
	})

	Describe("TimeSpan Input Values", func() {
		It(
			"Should thread duration literal input values through the analyzer, compiler, and runtime",
			func(ctx SpecContext) {
				chans := []symbol.Symbol{
					{
						Name: "trigger_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   100,
					},
				}

				source := `
func emit_period(period i64 ns) {trigger f32} i64 ns {
    return period
}

trigger_ch -> emit_period(period=1s)
`
				h := newTextHarness(ctx, source, chans,
					channels.Digest{Key: 100, DataType: telem.Float32T},
				)
				DeferCleanup(h.Close)

				h.SetInput(
					"on_trigger_ch_0",
					0,
					telem.NewSeriesV[float32](1.0),
					telem.NewSeriesSecondsTSV(1),
				)
				h.Execute(ctx, "emit_period_0")
				Expect(
					h.Output("emit_period_0", 0).Unmarshal[int64](),
				).To(Equal([]int64{int64(telem.Second)}))
			},
		)
	})

	Describe("Dispatcher stamps", func() {
		It("Should stamp each sample of a batch 1 ns apart", func(ctx SpecContext) {
			chans := []symbol.Symbol{{
				Name: "count_ch",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.I64()),
				ID:   100,
			}}
			source := `
sequence main() {
	r := count_ch + 1
	r = count_ch + 2
}
stage {
    main()
}`
			h := newTextHarness(ctx, source, chans,
				channels.Digest{Key: 100, DataType: telem.Int64T},
			)
			DeferCleanup(h.Close)

			h.SetInput(
				"bind_r_0",
				0,
				telem.NewSeriesV[uint32](0),
				telem.NewSeriesSecondsTSV(1),
			)
			h.SetInput(
				"on_count_ch_0",
				0,
				telem.NewSeriesV[int64](10, 20, 30),
				telem.NewSeriesSecondsTSV(1, 2, 3),
			)
			n := h.CreateNode(ctx, "disp_r_0")
			now := 50 * telem.SecondTS
			n.Next(node.Context{
				Context:       ctx,
				Now:           now,
				ReserveStamps: testutil.ReserveStamps(now),
				MarkDone:      func() {},
				MarkChanged:   func(int) {},
			})
			Expect(h.Output("disp_r_0", 0).Len()).To(Equal(int64(3)))
			Expect(
				h.OutputTime("disp_r_0", 0).Unmarshal[telem.TimeStamp](),
			).To(Equal([]telem.TimeStamp{now, now + 1, now + 2}))
		})
	})

	Describe("Alignment and TimeRange Propagation", func() {
		It(
			"Should sum alignments from multiple inputs and propagate to outputs",
			func(ctx SpecContext) {
				g := binaryOpGraph(
					"add",
					"lhs",
					"rhs",
					types.I64(),
					types.I64(),
					`{ return lhs + rhs }`,
				)
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)

				lhsSeries := telem.NewSeriesV[int64](1, 2, 3)
				lhsSeries.Alignment = 100
				lhsSeries.TimeRange = telem.TimeRange{
					Start: 10 * telem.SecondTS,
					End:   30 * telem.SecondTS,
				}
				h.SetInput("lhs", 0, lhsSeries, telem.NewSeriesSecondsTSV(10, 20, 30))

				rhsSeries := telem.NewSeriesV[int64](10, 20, 30)
				rhsSeries.Alignment = 50
				rhsSeries.TimeRange = telem.TimeRange{
					Start: 5 * telem.SecondTS,
					End:   25 * telem.SecondTS,
				}
				h.SetInput("rhs", 0, rhsSeries, telem.NewSeriesSecondsTSV(5, 15, 25))

				h.Execute(ctx, "add")

				result := h.Output("add", 0)
				Expect(
					result.Unmarshal[int64](),
				).To(Equal([]int64{11, 22, 33}))
				Expect(result.Alignment).To(Equal(telem.Alignment(150)))
				Expect(result.TimeRange.Start).To(Equal(5 * telem.SecondTS))
				Expect(result.TimeRange.End).To(Equal(30 * telem.SecondTS))
			},
		)

		It(
			"Should give the outputs the bounds of the input at stamps when the "+
				"inputs are joined",
			func(ctx SpecContext) {
				g := binaryOpGraph(
					"add",
					"lhs",
					"rhs",
					types.I64(),
					types.I64(),
					`{ return lhs + rhs }`,
				)
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)
				h.module.InputsJoined = true
				lhsSeries := telem.NewSeriesV[int64](1, 2, 3)
				lhsSeries.Alignment = 100
				lhsSeries.TimeRange = telem.TimeRange{
					Start: 10 * telem.SecondTS,
					End:   30 * telem.SecondTS,
				}
				h.SetInput("lhs", 0, lhsSeries, telem.NewSeriesSecondsTSV(10, 20, 30))
				rhsSeries := telem.NewSeriesV[int64](10, 20, 30, 40)
				rhsSeries.Alignment = 40
				rhsSeries.TimeRange = telem.TimeRange{
					Start: 12 * telem.SecondTS,
					End:   25 * telem.SecondTS,
				}
				h.SetInput(
					"rhs",
					0,
					rhsSeries,
					telem.NewSeriesSecondsTSV(12, 15, 20, 25),
				)
				h.Execute(ctx, "add")
				want := telem.TimeRange{
					Start: 12 * telem.SecondTS,
					End:   25 * telem.SecondTS,
				}
				result := h.Output("add", 0)
				Expect(result.Alignment).To(Equal(telem.Alignment(40)))
				Expect(result.TimeRange).To(Equal(want))
				resultTime := h.OutputTime("add", 0)
				Expect(resultTime.Alignment).To(Equal(telem.Alignment(40)))
				Expect(resultTime.TimeRange).To(Equal(want))
			},
		)

		It(
			"Should propagate alignment and time range to multiple outputs",
			func(ctx SpecContext) {
				g := sumProductGraph()
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)

				aSeries := telem.NewSeriesV[int64](2, 3)
				aSeries.Alignment = 200
				aSeries.TimeRange = telem.TimeRange{
					Start: 100 * telem.SecondTS,
					End:   200 * telem.SecondTS,
				}
				h.SetInput("a", 0, aSeries, telem.NewSeriesSecondsTSV(100, 150))

				bSeries := telem.NewSeriesV[int64](5, 10)
				bSeries.Alignment = 300
				bSeries.TimeRange = telem.TimeRange{
					Start: 50 * telem.SecondTS,
					End:   250 * telem.SecondTS,
				}
				h.SetInput("b", 0, bSeries, telem.NewSeriesSecondsTSV(50, 200))

				h.Execute(ctx, "math_ops")

				expectedAlignment := telem.Alignment(500)
				expectedTimeRange := telem.TimeRange{
					Start: 50 * telem.SecondTS,
					End:   250 * telem.SecondTS,
				}

				sumResult := h.Output("math_ops", 0)
				Expect(sumResult.Alignment).To(Equal(expectedAlignment))
				Expect(sumResult.TimeRange).To(Equal(expectedTimeRange))

				productResult := h.Output("math_ops", 1)
				Expect(productResult.Alignment).To(Equal(expectedAlignment))
				Expect(productResult.TimeRange).To(Equal(expectedTimeRange))
			},
		)
	})

	Describe("Stateful Series Variables", func() {
		It(
			"Should persist stateful series variables across calls",
			func(ctx SpecContext) {
				g := singleFunctionGraph(
					"series_state",
					types.F64(),
					`{ history series f64 $= [0.0]
							return history[0] }`,
				)
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)

				n := h.CreateNode(ctx, "series_state")

				// First call
				h.NextChanged(ctx, n, "series_state")
				Expect(
					h.Output("series_state", 0).Unmarshal[float64]()[0],
				).To(Equal(float64(0.0)))

				// Second call - state persists
				h.NextChanged(ctx, n, "series_state")
				Expect(
					h.Output("series_state", 0).Unmarshal[float64]()[0],
				).To(Equal(float64(0.0)))
			},
		)
	})

	Describe("Series Literal Edge Cases", func() {
		DescribeTable("empty series",
			func(ctx SpecContext, elemType string, outType types.Type) {
				expectOutput(ctx, "empty_series", types.I64(), `{
				s series `+elemType+` := []
				return len(s)
			}`, nil, int32(0))
			},
			Entry("i32", "i32", types.I32()),
			Entry("f64", "f64", types.F64()),
		)

		DescribeTable("single element series",
			expectOutput[int32],
			Entry("i32", "single_elem", types.I32(), `{
				s series i32 := [42]
				return s[0]
			}`, nil, int32(42)),
		)

		It("Should handle single element f64 series", func(ctx SpecContext) {
			expectOutput(ctx, "single_elem", types.F64(), `{
				s series f64 := [3.14]
				return s[0]
			}`, nil, 3.14)
		})

		It("Should handle 10 element series access", func(ctx SpecContext) {
			expectOutput(ctx, "ten_elem", types.I32(), `{
				s series i32 := [0, 1, 2, 3, 4, 5, 6, 7, 8, 9]
				return s[9]
			}`, nil, int32(9))
		})

		It("Should sum elements from 10 element series", func(ctx SpecContext) {
			expectOutput(ctx, "sum_ten", types.I32(), `{
				s series i32 := [1, 1, 1, 1, 1, 1, 1, 1, 1, 1]
				return s[0] + s[1] + s[2] + s[3] + s[4] + s[5] + s[6] + s[7] + s[8] + s[9]
			}`, nil, int32(10))
		})
	})

	Describe("Series Arithmetic Per Type", func() {
		DescribeTable("i32 arithmetic",
			expectOutput[int32],
			Entry("add", "add_i32", types.I32(), `{
				a series i32 := [1, 2, 3]
				b series i32 := [10, 20, 30]
				c series i32 := a + b
				return c[0]
			}`, nil, int32(11)),
			Entry("subtract", "sub_i32", types.I32(), `{
				a series i32 := [10, 20, 30]
				b series i32 := [1, 2, 3]
				c series i32 := a - b
				return c[2]
			}`, nil, int32(27)),
			Entry("multiply", "mul_i32", types.I32(), `{
				a series i32 := [2, 3, 4]
				b series i32 := [5, 6, 7]
				c series i32 := a * b
				return c[1]
			}`, nil, int32(18)),
			Entry("divide", "div_i32", types.I32(), `{
				a series i32 := [10, 20, 30]
				b series i32 := [2, 4, 5]
				c series i32 := a / b
				return c[0]
			}`, nil, int32(5)),
		)

		It("Should add i64 series", func(ctx SpecContext) {
			expectOutput(ctx, "add_i64", types.I64(), `{
				a series i64 := [1, 2, 3]
				b series i64 := [10, 20, 30]
				c series i64 := a + b
				return c[0]
			}`, nil, int64(11))
		})

		DescribeTable("f32 arithmetic",
			expectOutput[float32],
			Entry("add", "add_f32", types.F32(), `{
				a series f32 := [1.0, 2.0, 3.0]
				b series f32 := [0.5, 0.5, 0.5]
				c series f32 := a + b
				return c[0]
			}`, nil, float32(1.5)),
			Entry("multiply", "mul_f32", types.F32(), `{
				a series f32 := [2.0, 3.0]
				b series f32 := [1.5, 2.5]
				c series f32 := a * b
				return c[0]
			}`, nil, float32(3.0)),
		)

		It("Should mod f64 series", func(ctx SpecContext) {
			expectOutput(ctx, "mod_f64", types.F64(), `{
				a series f64 := [10.0, 20.0]
				b series f64 := [3.0, 7.0]
				c series f64 := a % b
				return c[0]
			}`, nil, 1.0)
		})
	})

	Describe("Series-Scalar Operations", func() {
		DescribeTable("series op scalar (i32)",
			expectOutput[int32],
			Entry("add", "series_scalar_add", types.I32(), `{
				s series i32 := [1, 2, 3]
				r series i32 := s + 10
				return r[0]
			}`, nil, int32(11)),
			Entry("subtract", "series_scalar_sub", types.I32(), `{
				s series i32 := [10, 20, 30]
				r series i32 := s - 5
				return r[1]
			}`, nil, int32(15)),
		)

		DescribeTable("series op scalar (f64)",
			expectOutput[float64],
			Entry("multiply", "series_scalar_mul", types.F64(), `{
				s series f64 := [1.0, 2.0, 3.0]
				r series f64 := s * 2.0
				return r[2]
			}`, nil, 6.0),
			Entry("divide", "series_scalar_div", types.F64(), `{
				s series f64 := [10.0, 20.0]
				r series f64 := s / 2.0
				return r[0]
			}`, nil, 5.0),
		)

		DescribeTable("scalar op series (i32)",
			expectOutput[int32],
			Entry("add", "scalar_series_add", types.I32(), `{
				s series i32 := [1, 2, 3]
				r series i32 := 10 + s
				return r[0]
			}`, nil, int32(11)),
			Entry("subtract", "scalar_series_sub", types.I32(), `{
				s series i32 := [1, 2, 3]
				r series i32 := 10 - s
				return r[0]
			}`, nil, int32(9)),
		)

		DescribeTable("scalar op series (f64)",
			expectOutput[float64],
			Entry("multiply", "scalar_series_mul", types.F64(), `{
				s series f64 := [1.0, 2.0, 3.0]
				r series f64 := 2.0 * s
				return r[1]
			}`, nil, 4.0),
			Entry("divide", "scalar_series_div", types.F64(), `{
				s series f64 := [2.0, 4.0, 5.0]
				r series f64 := 10.0 / s
				return r[0]
			}`, nil, 5.0),
		)
	})

	Describe("Series Comparison Operations", func() {
		DescribeTable("comparison operators",
			expectOutput[bool],
			Entry("less than", "series_lt", types.Bool(), `{
				a series f64 := [1.0, 5.0, 3.0]
				b series f64 := [2.0, 4.0, 3.0]
				c := a < b
				return c[0]
			}`, nil, true),
			Entry("greater than", "series_gt", types.Bool(), `{
				a series f64 := [1.0, 5.0, 3.0]
				b series f64 := [2.0, 4.0, 3.0]
				c := a > b
				return c[1]
			}`, nil, true),
			Entry("equal", "series_eq", types.Bool(), `{
				a series f64 := [1.0, 5.0, 3.0]
				b series f64 := [2.0, 4.0, 3.0]
				c := a == b
				return c[2]
			}`, nil, true),
			Entry("not equal", "series_ne", types.Bool(), `{
				a series f64 := [1.0, 5.0, 3.0]
				b series f64 := [1.0, 4.0, 3.0]
				c := a != b
				return c[1]
			}`, nil, true),
			Entry("less than or equal", "series_le", types.Bool(), `{
				a series f64 := [1.0, 5.0, 3.0]
				b series f64 := [2.0, 4.0, 3.0]
				c := a <= b
				return c[2]
			}`, nil, true),
			Entry("greater than or equal", "series_ge", types.Bool(), `{
				a series f64 := [1.0, 5.0, 3.0]
				b series f64 := [2.0, 4.0, 3.0]
				c := a >= b
				return c[1]
			}`, nil, true),
		)
	})

	Describe("Series Length Operations", func() {
		DescribeTable("len() function",
			expectOutput[int32],
			Entry("empty series", "len_empty", types.I64(), `{
				s series f64 := []
				return len(s)
			}`, nil, int32(0)),
			Entry("single element", "len_one", types.I64(), `{
				s series f64 := [1.0]
				return len(s)
			}`, nil, int32(1)),
			Entry("five elements", "len_five", types.I64(), `{
				s series f64 := [1.0, 2.0, 3.0, 4.0, 5.0]
				return len(s)
			}`, nil, int32(5)),
			Entry("after operation", "len_after_op", types.I64(), `{
				a series f64 := [1.0, 2.0, 3.0]
				b series f64 := [4.0, 5.0, 6.0]
				c series f64 := a + b
				return len(c)
			}`, nil, int32(3)),
		)
	})

	Describe("len() with series", func() {
		DescribeTable("len() function",
			expectOutput[int32],
			Entry("empty series", "qslen_empty", types.I64(), `{
				s series f64 := []
				return len(s)
			}`, nil, int32(0)),
			Entry("single element", "qslen_one", types.I64(), `{
				s series f64 := [1.0]
				return len(s)
			}`, nil, int32(1)),
			Entry("five elements", "qslen_five", types.I64(), `{
				s series f64 := [1.0, 2.0, 3.0, 4.0, 5.0]
				return len(s)
			}`, nil, int32(5)),
			Entry("after operation", "qslen_after_op", types.I64(), `{
				a series f64 := [1.0, 2.0, 3.0]
				b series f64 := [4.0, 5.0, 6.0]
				c series f64 := a + b
				return len(c)
			}`, nil, int32(3)),
		)
	})

	Describe("String Operations Extended", func() {
		DescribeTable("string len() function",
			expectOutput[int32],
			Entry("empty string", "len_empty_str", types.I64(), `{
				return len("")
			}`, nil, int32(0)),
			Entry("simple string", "len_str", types.I64(), `{
				return len("hello")
			}`, nil, int32(5)),
			Entry("concatenated strings", "len_concat", types.I64(), `{
				return len("ab" + "cd")
			}`, nil, int32(4)),
			Entry("triple concatenation", "len_triple", types.I64(), `{
				return len("a" + "b" + "c")
			}`, nil, int32(3)),
			Entry("variable concatenation", "len_var_concat", types.I64(), `{
				a str := "hello"
				b str := " world"
				return len(a + b)
			}`, nil, int32(11)),
		)
	})

	Describe("^ Operator (math.pow)", func() {
		DescribeTable("const, const (i64)",
			expectOutput[int32],
			Entry("i64 literals", "pow_ii", types.I64(), `{
				return 2 ^ 10
			}`, nil, int32(1024)),
		)

		DescribeTable("const, const (f64)",
			expectOutput[float64],
			Entry("f64 literals", "pow_ff64", types.F64(), `{
				return 2.0 ^ 3.0
			}`, nil, float64(8.0)),
			Entry("f64 fractional exp", "pow_ff64_frac", types.F64(), `{
				return 9.0 ^ 0.5
			}`, nil, float64(3.0)),
		)

		It("chan, const (i64)", func(ctx SpecContext) {
			g := binaryOpGraph(
				"pow_ci",
				"base_src",
				"exp_src",
				types.I64(),
				types.I64(),
				`{ return lhs ^ rhs }`,
			)
			h := newHarness(ctx, g, nil)
			DeferCleanup(h.Close)

			h.SetInput(
				"base_src",
				0,
				telem.NewSeriesV[int64](2, 3, 5),
				telem.NewSeriesSecondsTSV(1, 2, 3),
			)
			h.SetInput(
				"exp_src",
				0,
				telem.NewSeriesV[int64](3),
				telem.NewSeriesSecondsTSV(1),
			)

			changed := h.Execute(ctx, "pow_ci")
			Expect(changed.Contains(ir.DefaultOutputParam)).To(BeTrue())

			result := h.Output("pow_ci", 0)
			Expect(result.Unmarshal[int64]()).To(Equal([]int64{8, 27, 125}))
		})

		It("chan, const (f64)", func(ctx SpecContext) {
			g := binaryOpGraph(
				"pow_cf",
				"base_src",
				"exp_src",
				types.F64(),
				types.F64(),
				`{ return lhs ^ rhs }`,
			)
			h := newHarness(ctx, g, nil)
			DeferCleanup(h.Close)

			h.SetInput(
				"base_src",
				0,
				telem.NewSeriesV(2.0, 3.0, 4.0),
				telem.NewSeriesSecondsTSV(1, 2, 3),
			)
			h.SetInput(
				"exp_src",
				0,
				telem.NewSeriesV(2.0),
				telem.NewSeriesSecondsTSV(1),
			)

			changed := h.Execute(ctx, "pow_cf")
			Expect(changed.Contains(ir.DefaultOutputParam)).To(BeTrue())

			result := h.Output("pow_cf", 0)
			Expect(
				result.Unmarshal[float64](),
			).To(Equal([]float64{4.0, 9.0, 16.0}))
		})

		It("const, chan (i64)", func(ctx SpecContext) {
			g := binaryOpGraph(
				"pow_ic",
				"base_src",
				"exp_src",
				types.I64(),
				types.I64(),
				`{ return lhs ^ rhs }`,
			)
			h := newHarness(ctx, g, nil)
			DeferCleanup(h.Close)

			h.SetInput(
				"base_src",
				0,
				telem.NewSeriesV[int64](2),
				telem.NewSeriesSecondsTSV(1),
			)
			h.SetInput(
				"exp_src",
				0,
				telem.NewSeriesV[int64](1, 2, 3, 4),
				telem.NewSeriesSecondsTSV(1, 2, 3, 4),
			)

			changed := h.Execute(ctx, "pow_ic")
			Expect(changed.Contains(ir.DefaultOutputParam)).To(BeTrue())

			result := h.Output("pow_ic", 0)
			Expect(result.Unmarshal[int64]()).To(Equal([]int64{2, 4, 8, 16}))
		})

		It("const, chan (f64)", func(ctx SpecContext) {
			g := binaryOpGraph(
				"pow_fc",
				"base_src",
				"exp_src",
				types.F64(),
				types.F64(),
				`{ return lhs ^ rhs }`,
			)
			h := newHarness(ctx, g, nil)
			DeferCleanup(h.Close)

			h.SetInput(
				"base_src",
				0,
				telem.NewSeriesV(3.0),
				telem.NewSeriesSecondsTSV(1),
			)
			h.SetInput(
				"exp_src",
				0,
				telem.NewSeriesV(1.0, 2.0, 3.0),
				telem.NewSeriesSecondsTSV(1, 2, 3),
			)

			changed := h.Execute(ctx, "pow_fc")
			Expect(changed.Contains(ir.DefaultOutputParam)).To(BeTrue())

			result := h.Output("pow_fc", 0)
			Expect(
				result.Unmarshal[float64](),
			).To(Equal([]float64{3.0, 9.0, 27.0}))
		})

		It("chan, chan (i64)", func(ctx SpecContext) {
			g := binaryOpGraph(
				"pow_cc_i",
				"base_src",
				"exp_src",
				types.I64(),
				types.I64(),
				`{ return lhs ^ rhs }`,
			)
			h := newHarness(ctx, g, nil)
			DeferCleanup(h.Close)

			h.SetInput(
				"base_src",
				0,
				telem.NewSeriesV[int64](2, 3, 10),
				telem.NewSeriesSecondsTSV(1, 2, 3),
			)
			h.SetInput(
				"exp_src",
				0,
				telem.NewSeriesV[int64](3, 2, 4),
				telem.NewSeriesSecondsTSV(1, 2, 3),
			)

			changed := h.Execute(ctx, "pow_cc_i")
			Expect(changed.Contains(ir.DefaultOutputParam)).To(BeTrue())

			result := h.Output("pow_cc_i", 0)
			Expect(result.Unmarshal[int64]()).To(Equal([]int64{8, 9, 10000}))
		})

		It("chan, chan (f64)", func(ctx SpecContext) {
			g := binaryOpGraph(
				"pow_cc_f",
				"base_src",
				"exp_src",
				types.F64(),
				types.F64(),
				`{ return lhs ^ rhs }`,
			)
			h := newHarness(ctx, g, nil)
			DeferCleanup(h.Close)

			h.SetInput(
				"base_src",
				0,
				telem.NewSeriesV(4.0, 27.0),
				telem.NewSeriesSecondsTSV(1, 2),
			)
			h.SetInput(
				"exp_src",
				0,
				telem.NewSeriesV(0.5, 1.0/3.0),
				telem.NewSeriesSecondsTSV(1, 2),
			)

			changed := h.Execute(ctx, "pow_cc_f")
			Expect(changed.Contains(ir.DefaultOutputParam)).To(BeTrue())

			result := h.Output("pow_cc_f", 0)
			values := result.Unmarshal[float64]()
			Expect(values[0]).To(BeNumerically("~", 2.0, 1e-9))
			Expect(values[1]).To(BeNumerically("~", 3.0, 1e-9))
		})
	})

	Describe("Unary minus", func() {
		DescribeTable("const",
			expectOutput[int64],
			Entry("i64 literal", "neg_i", types.I64(), `{
				return -5
			}`, nil, int64(-5)),
		)

		DescribeTable("const (f64)",
			expectOutput[float64],
			Entry("f64 literal", "neg_f", types.F64(), `{
				return -3.5
			}`, nil, float64(-3.5)),
		)

		It("chan (i64)", func(ctx SpecContext) {
			g := arc.Graph{
				Functions: []ir.Function{
					{
						Key:    "neg_c",
						Inputs: types.Params{{Name: "val", Type: types.I64()}},
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.I64()},
						},
						Body: ir.Body{Raw: `{ return -val }`},
					},
					{
						Key: "val_src",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.I64()},
						},
						Body: ir.Body{Raw: `{ return 1 }`},
					},
				},
				Nodes: []graph.Node{
					{Key: "val_src"},
					{Key: "neg_c"},
				},
				Inputs: map[string]msgpack.EncodedJSON{
					"val_src": {"type": "val_src"},
					"neg_c":   {"type": "neg_c"},
				},
				Edges: graph.Edges{{
					Source: ir.Handle{Node: "val_src", Param: ir.DefaultOutputParam},
					Target: ir.Handle{Node: "neg_c", Param: "val"},
				}},
			}
			h := newHarness(ctx, g, nil)
			DeferCleanup(h.Close)
			h.SetInput(
				"val_src",
				0,
				telem.NewSeriesV[int64](10, -20, 30),
				telem.NewSeriesSecondsTSV(1, 2, 3),
			)
			changed := h.Execute(ctx, "neg_c")
			Expect(changed.Contains(ir.DefaultOutputParam)).To(BeTrue())
			Expect(
				h.Output("neg_c", 0).Unmarshal[int64](),
			).To(Equal([]int64{-10, 20, -30}))
		})

		It("chan (f64)", func(ctx SpecContext) {
			g := arc.Graph{
				Functions: []ir.Function{
					{
						Key:    "neg_cf",
						Inputs: types.Params{{Name: "val", Type: types.F64()}},
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F64()},
						},
						Body: ir.Body{Raw: `{ return -val }`},
					},
					{
						Key: "val_src",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F64()},
						},
						Body: ir.Body{Raw: `{ return 1.0 }`},
					},
				},
				Nodes: []graph.Node{
					{Key: "val_src"},
					{Key: "neg_cf"},
				},
				Inputs: map[string]msgpack.EncodedJSON{
					"val_src": {"type": "val_src"},
					"neg_cf":  {"type": "neg_cf"},
				},
				Edges: graph.Edges{{
					Source: ir.Handle{Node: "val_src", Param: ir.DefaultOutputParam},
					Target: ir.Handle{Node: "neg_cf", Param: "val"},
				}},
			}
			h := newHarness(ctx, g, nil)
			DeferCleanup(h.Close)
			h.SetInput(
				"val_src",
				0,
				telem.NewSeriesV(1.5, -2.5, 3.5),
				telem.NewSeriesSecondsTSV(1, 2, 3),
			)
			changed := h.Execute(ctx, "neg_cf")
			Expect(changed.Contains(ir.DefaultOutputParam)).To(BeTrue())
			Expect(
				h.Output("neg_cf", 0).Unmarshal[float64](),
			).To(Equal([]float64{-1.5, 2.5, -3.5}))
		})
	})

	Describe("String Channel Input", func() {
		It(
			"Should convert string channel data to handles for function parameters",
			func(ctx SpecContext) {
				g := arc.Graph{
					Functions: []ir.Function{
						{
							Key:    "str_len",
							Inputs: types.Params{{Name: "s", Type: types.String()}},
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I64()},
							},
							Body: ir.Body{Raw: `{ return len(s) }`},
						},
						{
							Key: "source",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.String()},
							},
							Body: ir.Body{Raw: `{ return "" }`},
						},
					},
					Nodes: []graph.Node{
						{Key: "source"},
						{Key: "str_len"},
					},
					Inputs: map[string]msgpack.EncodedJSON{
						"source":  {"type": "source"},
						"str_len": {"type": "str_len"},
					},
					Edges: graph.Edges{
						{
							Source: ir.Handle{
								Node:  "source",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{Node: "str_len", Param: "s"},
						},
					},
				}
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)

				h.SetInput("source", 0,
					telem.NewSeriesV("hello", "world!", ""),
					telem.NewSeriesSecondsTSV(1, 2, 3),
				)

				changed := h.Execute(ctx, "str_len")
				Expect(changed.Contains(ir.DefaultOutputParam)).To(BeTrue())

				result := h.Output("str_len", 0)
				Expect(result.Unmarshal[int64]()).To(Equal([]int64{5, 6, 0}))
			},
		)

		It(
			"Should convert string channel data to handles for qualified string.len()",
			func(ctx SpecContext) {
				g := arc.Graph{
					Functions: []ir.Function{
						{
							Key:    "qstr_len",
							Inputs: types.Params{{Name: "s", Type: types.String()}},
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I64()},
							},
							Body: ir.Body{Raw: `{ return len(s) }`},
						},
						{
							Key: "source",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.String()},
							},
							Body: ir.Body{Raw: `{ return "" }`},
						},
					},
					Nodes: []graph.Node{
						{Key: "source"},
						{Key: "qstr_len"},
					},
					Inputs: map[string]msgpack.EncodedJSON{
						"source":   {"type": "source"},
						"qstr_len": {"type": "qstr_len"},
					},
					Edges: graph.Edges{
						{
							Source: ir.Handle{
								Node:  "source",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{Node: "qstr_len", Param: "s"},
						},
					},
				}
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)

				h.SetInput("source", 0,
					telem.NewSeriesV("hello", "world!", ""),
					telem.NewSeriesSecondsTSV(1, 2, 3),
				)

				changed := h.Execute(ctx, "qstr_len")
				Expect(changed.Contains(ir.DefaultOutputParam)).To(BeTrue())

				result := h.Output("qstr_len", 0)
				Expect(result.Unmarshal[int64]()).To(Equal([]int64{5, 6, 0}))
			},
		)

		It(
			"Should convert string channel data to handles for + concatenation",
			func(ctx SpecContext) {
				g := arc.Graph{
					Functions: []ir.Function{
						{
							Key: "qstr_concat",
							Inputs: types.Params{
								{Name: "a", Type: types.String()},
								{Name: "b", Type: types.String()},
							},
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I64()},
							},
							Body: ir.Body{Raw: `{ return len(a + b) }`},
						},
						{
							Key: "src_a",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.String()},
							},
							Body: ir.Body{Raw: `{ return "" }`},
						},
						{
							Key: "src_b",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.String()},
							},
							Body: ir.Body{Raw: `{ return "" }`},
						},
					},
					Nodes: []graph.Node{
						{Key: "src_a"},
						{Key: "src_b"},
						{Key: "qstr_concat"},
					},
					Inputs: map[string]msgpack.EncodedJSON{
						"src_a":       {"type": "src_a"},
						"src_b":       {"type": "src_b"},
						"qstr_concat": {"type": "qstr_concat"},
					},
					Edges: graph.Edges{
						{
							Source: ir.Handle{
								Node:  "src_a",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{Node: "qstr_concat", Param: "a"},
						},
						{
							Source: ir.Handle{
								Node:  "src_b",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{Node: "qstr_concat", Param: "b"},
						},
					},
				}
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)

				h.SetInput("src_a", 0,
					telem.NewSeriesV("hello"),
					telem.NewSeriesSecondsTSV(1),
				)
				h.SetInput("src_b", 0,
					telem.NewSeriesV(" world"),
					telem.NewSeriesSecondsTSV(1),
				)

				changed := h.Execute(ctx, "qstr_concat")
				Expect(changed.Contains(ir.DefaultOutputParam)).To(BeTrue())

				result := h.Output("qstr_concat", 0)
				Expect(result.Unmarshal[int64]()).To(Equal([]int64{11}))
			},
		)

		It("Should keep a stateful string across samples whose strings are freed",
			func(ctx SpecContext) {
				g := stringInputGraph("delay", types.String(), `{
					prev str $= "none"
					out := prev
					prev = s
					return out
				}`, "s")
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)
				h.SetInput("src_s", 0,
					telem.NewSeriesV("a", "bb", "ccc"),
					telem.NewSeriesSecondsTSV(1, 2, 3),
				)
				h.Execute(ctx, "delay")
				Expect(h.Errors()).To(BeEmpty())
				Expect(h.Output("delay", 0)).To(MatchSeriesDataV("none", "a", "bb"))
			},
		)

		It("Should pass through a string input of more bytes than the strings limit",
			func(ctx SpecContext) {
				g := stringInputGraph("echo", types.String(), `{ return s }`, "s")
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)
				const n = 32768
				values := make([]string, n)
				for i := range n {
					values[i] = strings.Repeat(strconv.Itoa(i%10), 600+i%13)
				}
				h.SetInput("src_s", 0, telem.NewSeriesV(values...), stamps(n))
				h.Execute(ctx, "echo")
				Expect(h.Errors()).To(BeEmpty())
				Expect(h.Output("echo", 0)).To(MatchSeriesDataV(values...))
			},
		)

		It("Should credit a repeated string input at each sample that loads it",
			func(ctx SpecContext) {
				g := stringInputGraph(
					"pick", types.String(), `{ return big + small }`, "big", "small",
				)
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)
				big := strings.Repeat("a", 1<<20)
				h.SetInput(
					"src_big",
					0,
					telem.NewSeriesV(big),
					telem.NewSeriesSecondsTSV(1),
				)
				small := make([]string, 32)
				expected := make([]string, 32)
				for i := range small {
					small[i] = strconv.Itoa(i)
					expected[i] = big + small[i]
				}
				h.SetInput("src_small", 0, telem.NewSeriesV(small...), stamps(32))
				h.Execute(ctx, "pick")
				Expect(h.Errors()).To(BeEmpty())
				Expect(h.Output("pick", 0)).To(MatchSeriesDataV(expected...))
			},
		)

		It("Should fail a cycle whose string outputs pass its string inputs by more "+
			"than MaxBytes", func(ctx SpecContext) {
			g := stringInputGraph("double", types.String(), `{
				out := s
				for i := range(20) {
					out = out + out
				}
				return out
			}`, "s")
			h := newHarness(ctx, g, nil)
			DeferCleanup(h.Close)
			values := make([]string, 32)
			for i := range values {
				values[i] = "a"
			}
			h.SetInput("src_s", 0, telem.NewSeriesV(values...), stamps(32))
			h.Execute(ctx, "double")
			Expect(h.Errors()).To(HaveExactElements(MatchError(stlstrings.ErrLimit)))
			Expect(h.Output("double", 0).Len()).To(BeZero())
			Expect(h.Done()).To(BeFalse())
		})

		It("Should keep the data of the last string output after a cycle with none",
			func(ctx SpecContext) {
				g := stringInputGraph("echo", types.String(), `{
					if s == "trap" {
						items := [1]
						i i64 := len(s)
						items[i] = 2
					}
					return s
				}`, "s")
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)
				n := h.CreateNode(ctx, "echo")
				send := func(value string, second telem.TimeStamp) {
					h.SetInput(
						"src_s",
						0,
						telem.NewSeriesV(value),
						telem.NewSeriesSecondsTSV(second),
					)
					h.NextChanged(ctx, n, "echo")
				}
				send("a1", 1)
				held := h.Output("echo", 0)
				send("trap", 2)
				Expect(h.Errors()).To(HaveLen(1))
				for i, value := range []string{"b2-long", "c3", "d4"} {
					send(value, telem.TimeStamp(3+i))
					Expect(h.Output("echo", 0)).To(MatchSeriesDataV(value))
					Expect(held).To(MatchSeriesDataV("a1"))
				}
			},
		)

		It("Should repeat a shorter string input over two cycles",
			func(ctx SpecContext) {
				g := stringInputGraph(
					"join", types.String(), `{ return a + b }`, "a", "b",
				)
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)
				n := h.CreateNode(ctx, "join")
				h.SetInput("src_a", 0,
					telem.NewSeriesV("a1", "a2", "a3"),
					telem.NewSeriesSecondsTSV(1, 2, 3),
				)
				h.SetInput("src_b", 0,
					telem.NewSeriesV("b1", "b2"),
					telem.NewSeriesSecondsTSV(1, 2),
				)
				h.NextChanged(ctx, n, "join")
				Expect(h.Output("join", 0)).To(MatchSeriesDataV("a1b1", "a2b2", "a3b1"))
				h.SetInput("src_a", 0,
					telem.NewSeriesV("x", "y"),
					telem.NewSeriesSecondsTSV(4, 5),
				)
				h.SetInput("src_b", 0,
					telem.NewSeriesV("p", "q", "r", "s"),
					telem.NewSeriesSecondsTSV(4, 5, 6, 7),
				)
				h.NextChanged(ctx, n, "join")
				Expect(h.Errors()).To(BeEmpty())
				Expect(h.Output("join", 0)).To(MatchSeriesDataV("xp", "yq", "xr", "ys"))
			},
		)

		It("Should hold no view of an earlier, longer string input",
			func(ctx SpecContext) {
				g := stringInputGraph("echo", types.String(), `{ return s }`, "s")
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)
				n := h.CreateNode(ctx, "echo")
				freed := make(chan struct{})
				func() {
					values := make([]string, 1024)
					for i := range values {
						values[i] = strings.Repeat("a", 64)
					}
					long := telem.NewSeriesV(values...)
					runtime.AddCleanup(
						&long.Data[0],
						func(c chan struct{}) { close(c) },
						freed,
					)
					h.SetInput("src_s", 0, long, stamps(1024))
					h.NextChanged(ctx, n, "echo")
				}()
				h.SetInput(
					"src_s",
					0,
					telem.NewSeriesV("b"),
					telem.NewSeriesSecondsTSV(2000),
				)
				h.NextChanged(ctx, n, "echo")
				Expect(h.Errors()).To(BeEmpty())
				Expect(h.Output("echo", 0)).To(MatchSeriesDataV("b"))
				Eventually(func(g Gomega) {
					runtime.GC()
					g.Expect(freed).To(BeClosed())
				}).Should(Succeed())
				runtime.KeepAlive(n)
			},
		)
	})

	Describe("Series inputs", func() {
		It("Should give each sample its own copy of a series", func(ctx SpecContext) {
			chans := []symbol.Symbol{{
				Name: "x",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F64()),
				ID:   100,
			}}
			h := newTextHarness(ctx, `
func add(a series f64) {v f64} series f64 {
	a[0] = a[0] + v
	return a
}
func total() {s series f64} f64 {
	return s[0] + s[1]
}
x -> add(a=[1.0, 2.0] * 2.0) -> total()
`, chans, channels.Digest{Key: 100, DataType: telem.Float64T})
			DeferCleanup(h.Close)
			// The type of the argument names the node that computes it.
			argument := MustBeOK(h.analyzed.Nodes.Get("add_0").Inputs.Get("a"))
			shared := telem.NewSeriesV(telem.NewSeriesV(2.0, 4.0).Data)
			h.SetInput(argument.Type.Name, 0, shared, stamps(1))
			h.SetInput("on_x_0", 0, telem.NewSeriesV(1.0, 10.0), stamps(2))

			Expect(h.Execute(ctx, "add_0")).To(HaveKey(ir.DefaultOutputParam))
			Expect(h.Errors()).To(BeEmpty())
			Expect(h.Output("add_0", 0)).To(MatchSeriesDataV(
				telem.NewSeriesV(3.0, 4.0).Data, telem.NewSeriesV(12.0, 4.0).Data,
			))
			Expect(shared).To(MatchSeriesDataV(telem.NewSeriesV(2.0, 4.0).Data))

			h.Execute(ctx, "total_0")
			Expect(h.Output("total_0", 0)).To(MatchSeriesDataV(7.0, 16.0))
		})
	})

	It("Should give a function the value of a computed str argument", func(
		ctx SpecContext,
	) {
		chans := []symbol.Symbol{{
			Name: "x",
			Kind: symbol.KindChannel,
			Type: types.Chan(types.F64()),
			ID:   100,
		}}
		h := newTextHarness(ctx, `
func tag(v f64) str { return "tag" }
func join(s str) {v f64} str { return s + f"{v}" }
x -> join(s=tag(x))
`, chans, channels.Digest{Key: 100, DataType: telem.Float64T})
		DeferCleanup(h.Close)
		// The type of the argument names the node that computes it.
		argument := MustBeOK(h.analyzed.Nodes.Get("join_0").Inputs.Get("s"))
		h.SetInput(argument.Type.Name, 0, telem.NewSeriesV("n"), stamps(1))
		h.SetInput("on_x_0", 0, telem.NewSeriesV(1.0, 2.0), stamps(2))
		h.Execute(ctx, "join_0")
		Expect(h.Errors()).To(BeEmpty())
		Expect(h.Output("join_0", 0)).To(MatchSeriesDataV("n1", "n2"))
	})

	DescribeTable("Should write nothing for a result handle that has no value",
		func(ctx SpecContext, out types.Type, body string) {
			h := newHarness(
				ctx, binaryOpGraph("make", "a", "b", types.F64(), out, body), nil,
			)
			DeferCleanup(h.Close)
			// The host keeps its own state, so the node does not know its handles.
			h.module.Strings = stlstrings.NewProgramState()
			h.module.Series = series.NewProgramState()
			h.SetInput("a", 0, telem.NewSeriesV(1.0), stamps(1))
			h.SetInput("b", 0, telem.NewSeriesV(2.0), stamps(1))
			Expect(h.Execute(ctx, "make")).To(BeEmpty())
			Expect(h.Output("make", 0).Len()).To(BeZero())
		},
		Entry("a str", types.String(), `{ return f"{lhs}" }`),
		Entry("a series", types.Series(types.F64()), `{ return [lhs, rhs] }`),
	)

	Describe("Series outputs", func() {
		// stateful returns the graph of a function that gives the same series of 1 MiB
		// for each sample. The series stays in a stateful variable, so only the output
		// holds a copy for each sample.
		stateful := func() arc.Graph {
			return stringInputGraph("hold", types.Series(types.String()), `{
				held series str $= [""]
				if held[0] == "" {
					out := "a"
					for i := range(20) {
						out = out + out
					}
					held = [out]
				}
				return held
			}`, "s")
		}

		It("Should give one sample for each series", func(ctx SpecContext) {
			h := newHarness(ctx, stateful(), nil)
			DeferCleanup(h.Close)
			h.SetInput("src_s", 0, telem.NewSeriesV("a", "b"), stamps(2))
			h.Execute(ctx, "hold")
			Expect(h.Errors()).To(BeEmpty())
			out := h.Output("hold", 0)
			Expect(out.DataType).To(Equal(telem.BytesT))
			Expect(out.Len()).To(Equal(int64(2)))
		})

		It("Should free the series of each sample", func(ctx SpecContext) {
			g := stringInputGraph("count", types.I64(), `{
				out := "a"
				for i := range(20) {
					out = out + out
				}
				made := [out]
				return len(made)
			}`, "s")
			h := newHarness(ctx, g, nil)
			DeferCleanup(h.Close)
			values := make([]string, 65)
			h.SetInput("src_s", 0, telem.NewSeriesV(values...), stamps(65))
			h.Execute(ctx, "count")
			Expect(h.Errors()).To(BeEmpty())
			Expect(h.Output("count", 0).Len()).To(Equal(int64(65)))
		})

		It("Should fail a cycle whose series outputs pass its series inputs by more "+
			"than MaxBytes", func(ctx SpecContext) {
			h := newHarness(ctx, stateful(), nil)
			DeferCleanup(h.Close)
			values := make([]string, 65)
			h.SetInput("src_s", 0, telem.NewSeriesV(values...), stamps(65))
			h.Execute(ctx, "hold")
			Expect(h.Errors()).To(HaveExactElements(MatchError(series.ErrLimit)))
			Expect(h.Output("hold", 0).Len()).To(BeZero())
		})
	})

	Describe("Named String Output Memory Layout", func() {
		It(
			"Should compute correct memory offsets for string outputs in graph nodes",
			func(ctx SpecContext) {
				g := arc.Graph{
					Functions: []ir.Function{
						{
							Key:    "labeler",
							Inputs: types.Params{{Name: "x", Type: types.I64()}},
							Outputs: types.Params{
								{Name: "label", Type: types.String()},
								{Name: "value", Type: types.I64()},
							},
							Body: ir.Body{Raw: `{
							label = "ok"
							value = x * 2
						}`},
						},
						{
							Key: "source",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I64()},
							},
							Body: ir.Body{Raw: `{ return 0 }`},
						},
					},
					Nodes: []graph.Node{
						{Key: "source"},
						{Key: "labeler"},
					},
					Inputs: map[string]msgpack.EncodedJSON{
						"source":  {"type": "source"},
						"labeler": {"type": "labeler"},
					},
					Edges: graph.Edges{
						{
							Source: ir.Handle{
								Node:  "source",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{Node: "labeler", Param: "x"},
						},
					},
				}
				// The key assertion: this must not panic on Density() for
				// string-typed named outputs in either the compiler or runtime.
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)

				h.SetInput("labeler", 0,
					telem.NewSeriesV[int64](5),
					telem.NewSeriesSecondsTSV(1),
				)

				Expect(func() { h.Execute(ctx, "labeler") }).ToNot(Panic())
			},
		)

		It(
			"Should handle multiple string outputs without panicking",
			func(ctx SpecContext) {
				g := arc.Graph{
					Functions: []ir.Function{
						{
							Key:    "tagger",
							Inputs: types.Params{{Name: "x", Type: types.I64()}},
							Outputs: types.Params{
								{Name: "first", Type: types.String()},
								{Name: "second", Type: types.String()},
								{Name: "count", Type: types.I64()},
							},
							Body: ir.Body{Raw: `{
							first = "a"
							second = "b"
							count = x
						}`},
						},
						{
							Key: "source",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I64()},
							},
							Body: ir.Body{Raw: `{ return 0 }`},
						},
					},
					Nodes: []graph.Node{
						{Key: "source"},
						{Key: "tagger"},
					},
					Inputs: map[string]msgpack.EncodedJSON{
						"source": {"type": "source"},
						"tagger": {"type": "tagger"},
					},
					Edges: graph.Edges{
						{
							Source: ir.Handle{
								Node:  "source",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{Node: "tagger", Param: "x"},
						},
					},
				}
				// Must not panic even with multiple string outputs
				// contributing to the memory offset calculation.
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)

				h.SetInput("tagger", 0,
					telem.NewSeriesV[int64](42),
					telem.NewSeriesSecondsTSV(1),
				)

				Expect(func() { h.Execute(ctx, "tagger") }).ToNot(Panic())
			},
		)

		It(
			"Should accumulate string output values across multiple input samples",
			func(ctx SpecContext) {
				g := arc.Graph{
					Functions: []ir.Function{
						{
							Key:    "stringify",
							Inputs: types.Params{{Name: "x", Type: types.I64()}},
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.String()},
							},
							Body: ir.Body{Raw: `{ return str(x) }`},
						},
						{
							Key: "source",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I64()},
							},
							Body: ir.Body{Raw: `{ return 0 }`},
						},
					},
					Nodes: []graph.Node{
						{Key: "source"},
						{Key: "stringify"},
					},
					Inputs: map[string]msgpack.EncodedJSON{
						"source":    {"type": "source"},
						"stringify": {"type": "stringify"},
					},
					Edges: graph.Edges{
						{
							Source: ir.Handle{
								Node:  "source",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{Node: "stringify", Param: "x"},
						},
					},
				}
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)

				h.SetInput("source", 0,
					telem.NewSeriesV[int64](1, 22, 333),
					telem.NewSeriesSecondsTSV(1, 2, 3),
				)

				changed := h.Execute(ctx, "stringify")
				Expect(changed.Contains(ir.DefaultOutputParam)).To(BeTrue())

				result := h.Output("stringify", 0)
				Expect(
					result.Unmarshal[string](),
				).To(Equal([]string{"1", "22", "333"}))
			},
		)

		It(
			"Should accumulate string and numeric outputs in lockstep",
			func(ctx SpecContext) {
				g := arc.Graph{
					Functions: []ir.Function{
						{
							Key:    "labeler",
							Inputs: types.Params{{Name: "x", Type: types.I64()}},
							Outputs: types.Params{
								{Name: "label", Type: types.String()},
								{Name: "doubled", Type: types.I64()},
							},
							Body: ir.Body{Raw: `{
							label = str(x)
							doubled = x * 2
						}`},
						},
						{
							Key: "source",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I64()},
							},
							Body: ir.Body{Raw: `{ return 0 }`},
						},
					},
					Nodes: []graph.Node{
						{Key: "source"},
						{Key: "labeler"},
					},
					Inputs: map[string]msgpack.EncodedJSON{
						"source":  {"type": "source"},
						"labeler": {"type": "labeler"},
					},
					Edges: graph.Edges{
						{
							Source: ir.Handle{
								Node:  "source",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{Node: "labeler", Param: "x"},
						},
					},
				}
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)

				h.SetInput("source", 0,
					telem.NewSeriesV[int64](5, 10, 15),
					telem.NewSeriesSecondsTSV(1, 2, 3),
				)

				changed := h.Execute(ctx, "labeler")
				Expect(changed.Contains("label")).To(BeTrue())
				Expect(changed.Contains("doubled")).To(BeTrue())

				Expect(
					h.Output("labeler", 0).Unmarshal[string](),
				).To(Equal([]string{"5", "10", "15"}))
				Expect(
					h.Output("labeler", 1).Unmarshal[int64](),
				).To(Equal([]int64{10, 20, 30}))
			},
		)
	})

	Describe("No-Input Node Execution", func() {
		It(
			"Should execute on every Next call for nodes with no inputs",
			func(ctx SpecContext) {
				// Create a stateful counter function with no inputs
				g := singleFunctionGraph("init_counter", types.I64(), `{
				count i64 $= 0
				count = count + 1
				return count
			}`)
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)

				n := h.CreateNode(ctx, "init_counter")

				// First call - should execute and return 1
				changed := h.NextChanged(ctx, n, "init_counter")
				Expect(changed.Contains(ir.DefaultOutputParam)).To(BeTrue())
				Expect(
					h.Output("init_counter", 0).Unmarshal[int64]()[0],
				).To(Equal(int64(1)))

				// Second call - with no data inputs RefreshInputs never gates,
				// so the node runs again and the counter advances
				changed = h.NextChanged(ctx, n, "init_counter")
				Expect(changed.Contains(ir.DefaultOutputParam)).To(BeTrue())
				Expect(
					h.Output("init_counter", 0).Unmarshal[int64]()[0],
				).To(Equal(int64(2)))

				// Reset the node (simulating stage re-entry)
				n.Reset(node.Context{})

				// Third call - Reset cleared the stateful scope, so the counter
				// restarts
				changed = h.NextChanged(ctx, n, "init_counter")
				Expect(changed.Contains(ir.DefaultOutputParam)).To(BeTrue())
				Expect(
					h.Output("init_counter", 0).Unmarshal[int64]()[0],
				).To(Equal(int64(1)))
			},
		)

		It(
			"Should execute every time for nodes with edge-fed inputs",
			func(ctx SpecContext) {
				g := binaryOpGraph(
					"add",
					"lhs",
					"rhs",
					types.I64(),
					types.I64(),
					`{ return lhs + rhs }`,
				)
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)

				n := h.CreateNode(ctx, "add")

				h.SetInput(
					"lhs",
					0,
					telem.NewSeriesV[int64](1),
					telem.NewSeriesSecondsTSV(1),
				)
				h.SetInput(
					"rhs",
					0,
					telem.NewSeriesV[int64](2),
					telem.NewSeriesSecondsTSV(1),
				)

				changed := h.NextChanged(ctx, n, "add")
				Expect(changed.Contains(ir.DefaultOutputParam)).To(BeTrue())
				Expect(
					h.Output("add", 0).Unmarshal[int64]()[0],
				).To(Equal(int64(3)))

				h.SetInput(
					"lhs",
					0,
					telem.NewSeriesV[int64](10),
					telem.NewSeriesSecondsTSV(2),
				)
				h.SetInput(
					"rhs",
					0,
					telem.NewSeriesV[int64](20),
					telem.NewSeriesSecondsTSV(2),
				)

				// Nodes with incoming edges should execute every time they have new
				// input
				changed = h.NextChanged(ctx, n, "add")
				Expect(changed.Contains(ir.DefaultOutputParam)).To(BeTrue())
				Expect(
					h.Output("add", 0).Unmarshal[int64]()[0],
				).To(Equal(int64(30)))
			},
		)
	})

	Describe("Input Parameters", func() {
		It("Should pass input values to WASM function", func(ctx SpecContext) {
			g := arc.Graph{
				Functions: []ir.Function{
					{
						Key: "add_input",
						Inputs: types.Params{
							{Name: "x", Type: types.I64()},
							{Name: "y", Type: types.I64()},
						},
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.I64()},
						},
						Body: ir.Body{Raw: `{ return x + y }`},
					},
					{
						Key: "input_source",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.I64()},
						},
						Body: ir.Body{Raw: `{ return 1 }`},
					},
				},
				Nodes: []graph.Node{
					{Key: "input_source"},
					{Key: "add_input"},
				},
				Inputs: map[string]msgpack.EncodedJSON{
					"input_source": {"type": "input_source"},
					"add_input":    {"type": "add_input", "x": int64(10)},
				},
				Edges: graph.Edges{
					{
						Source: ir.Handle{
							Node:  "input_source",
							Param: ir.DefaultOutputParam,
						},
						Target: ir.Handle{Node: "add_input", Param: "y"},
					},
				},
			}
			h := newHarness(ctx, g, nil)
			DeferCleanup(h.Close)

			// Set up input source output
			h.SetInput(
				"input_source",
				0,
				telem.NewSeriesV[int64](5),
				telem.NewSeriesSecondsTSV(1),
			)

			n := h.CreateNode(ctx, "add_input")
			h.NextChanged(ctx, n, "add_input")

			output := h.Output("add_input", 0)
			Expect(output.Len()).To(Equal(int64(1)))
			Expect(output.Unmarshal[int64]()[0]).To(Equal(int64(15)))
		})

		It("Should handle multiple input parameters", func(ctx SpecContext) {
			g := arc.Graph{
				Functions: []ir.Function{
					{
						Key: "multi_input",
						Inputs: types.Params{
							{Name: "a", Type: types.I32()},
							{Name: "b", Type: types.I32()},
							{Name: "c", Type: types.I32()},
						},
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.I32()},
						},
						Body: ir.Body{Raw: `{ return a + b + c }`},
					},
					{
						Key: "input_source",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.I32()},
						},
						Body: ir.Body{Raw: `{ return 1 }`},
					},
				},
				Nodes: []graph.Node{
					{Key: "input_source"},
					{Key: "multi_input"},
				},
				Inputs: map[string]msgpack.EncodedJSON{
					"input_source": {"type": "input_source"},
					"multi_input": {
						"type": "multi_input",
						"a":    int32(5),
						"b":    int32(10),
					},
				},
				Edges: graph.Edges{
					{
						Source: ir.Handle{
							Node:  "input_source",
							Param: ir.DefaultOutputParam,
						},
						Target: ir.Handle{Node: "multi_input", Param: "c"},
					},
				},
			}
			h := newHarness(ctx, g, nil)
			DeferCleanup(h.Close)

			h.SetInput(
				"input_source",
				0,
				telem.NewSeriesV[int32](3),
				telem.NewSeriesSecondsTSV(1),
			)

			n := h.CreateNode(ctx, "multi_input")
			h.NextChanged(ctx, n, "multi_input")

			output := h.Output("multi_input", 0)
			Expect(output.Len()).To(Equal(int64(1)))
			Expect(output.Unmarshal[int32]()[0]).To(Equal(int32(18)))
		})

		It("Should handle float64 input parameters", func(ctx SpecContext) {
			g := arc.Graph{
				Functions: []ir.Function{
					{
						Key: "scale_input",
						Inputs: types.Params{
							{Name: "factor", Type: types.F64()},
							{Name: "value", Type: types.F64()},
						},
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F64()},
						},
						Body: ir.Body{Raw: `{ return value * factor }`},
					},
					{
						Key: "input_source",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F64()},
						},
						Body: ir.Body{Raw: `{ return 1.0 }`},
					},
				},
				Nodes: []graph.Node{
					{Key: "input_source"},
					{Key: "scale_input"},
				},
				Inputs: map[string]msgpack.EncodedJSON{
					"input_source": {"type": "input_source"},
					"scale_input":  {"type": "scale_input", "factor": 2.5},
				},
				Edges: graph.Edges{
					{
						Source: ir.Handle{
							Node:  "input_source",
							Param: ir.DefaultOutputParam,
						},
						Target: ir.Handle{Node: "scale_input", Param: "value"},
					},
				},
			}
			h := newHarness(ctx, g, nil)
			DeferCleanup(h.Close)

			h.SetInput(
				"input_source",
				0,
				telem.NewSeriesV(10.0),
				telem.NewSeriesSecondsTSV(1),
			)

			n := h.CreateNode(ctx, "scale_input")
			h.NextChanged(ctx, n, "scale_input")

			output := h.Output("scale_input", 0)
			Expect(output.Len()).To(Equal(int64(1)))
			Expect(output.Unmarshal[float64]()[0]).To(Equal(25.0))
		})

		It("Should handle negative i64 input parameter", func(ctx SpecContext) {
			g := arc.Graph{
				Functions: []ir.Function{
					{
						Key: "offset_func",
						Inputs: types.Params{
							{Name: "offset", Type: types.I64()},
							{Name: "value", Type: types.I64()},
						},
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.I64()},
						},
						Body: ir.Body{Raw: `{ return value + offset }`},
					},
					{
						Key: "input_source",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.I64()},
						},
						Body: ir.Body{Raw: `{ return 1 }`},
					},
				},
				Nodes: []graph.Node{
					{Key: "input_source"},
					{Key: "offset_func"},
				},
				Inputs: map[string]msgpack.EncodedJSON{
					"input_source": {"type": "input_source"},
					"offset_func":  {"type": "offset_func", "offset": int64(-50)},
				},
				Edges: graph.Edges{
					{
						Source: ir.Handle{
							Node:  "input_source",
							Param: ir.DefaultOutputParam,
						},
						Target: ir.Handle{Node: "offset_func", Param: "value"},
					},
				},
			}
			h := newHarness(ctx, g, nil)
			DeferCleanup(h.Close)

			h.SetInput(
				"input_source",
				0,
				telem.NewSeriesV[int64](100),
				telem.NewSeriesSecondsTSV(1),
			)

			n := h.CreateNode(ctx, "offset_func")
			changed := make(set.Set[int])
			n.Next(
				node.Context{
					Context:       ctx,
					ReserveStamps: testutil.ReserveStamps(0),
					MarkDone:      func() {},
					MarkChanged:   func(i int) { changed.Add(i) },
				},
			)

			output := h.Output("offset_func", 0)
			Expect(output.Len()).To(Equal(int64(1)))
			Expect(output.Unmarshal[int64]()[0]).To(Equal(int64(50)))
		})

		It("Should handle negative f64 input parameter", func(ctx SpecContext) {
			g := arc.Graph{
				Functions: []ir.Function{
					{
						Key: "scale_neg",
						Inputs: types.Params{
							{Name: "factor", Type: types.F64()},
							{Name: "value", Type: types.F64()},
						},
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F64()},
						},
						Body: ir.Body{Raw: `{ return value * factor }`},
					},
					{
						Key: "input_source",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F64()},
						},
						Body: ir.Body{Raw: `{ return 1.0 }`},
					},
				},
				Nodes: []graph.Node{
					{Key: "input_source"},
					{Key: "scale_neg"},
				},
				Inputs: map[string]msgpack.EncodedJSON{
					"input_source": {"type": "input_source"},
					"scale_neg":    {"type": "scale_neg", "factor": -3.0},
				},
				Edges: graph.Edges{
					{
						Source: ir.Handle{
							Node:  "input_source",
							Param: ir.DefaultOutputParam,
						},
						Target: ir.Handle{Node: "scale_neg", Param: "value"},
					},
				},
			}
			h := newHarness(ctx, g, nil)
			DeferCleanup(h.Close)

			h.SetInput(
				"input_source",
				0,
				telem.NewSeriesV(10.0),
				telem.NewSeriesSecondsTSV(1),
			)

			n := h.CreateNode(ctx, "scale_neg")
			changed := make(set.Set[int])
			n.Next(
				node.Context{
					Context:       ctx,
					ReserveStamps: testutil.ReserveStamps(0),
					MarkDone:      func() {},
					MarkChanged:   func(i int) { changed.Add(i) },
				},
			)

			output := h.Output("scale_neg", 0)
			Expect(output.Len()).To(Equal(int64(1)))
			Expect(output.Unmarshal[float64]()[0]).To(Equal(-30.0))
		})
	})

	Describe("Imperative Channel Writes", func() {
		Describe("Writing to Non-Indexed Channels", func() {
			It(
				"Should write only data channel when index is not configured",
				func(ctx SpecContext) {
					chans := []symbol.Symbol{
						{
							Name: "output_ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.I32()),
							ID:   100,
						},
					}

					g := singleFunctionGraph("write_test", types.I32(), `{
					output_ch = 42
					return 42
				}`)

					h := newHarness(ctx, g, chans,
						channels.Digest{Key: 100, DataType: telem.Int32T},
					)
					DeferCleanup(h.Close)

					h.Execute(ctx, "write_test")

					fr, _, changed := h.ChannelState().
						Flush(telem.Frame[uint32]{}, flushNow)
					Expect(changed).To(BeTrue())
					Expect(fr.Get(100).Series).To(HaveLen(1))
					Expect(fr.Get(100).Series[0]).To(MatchSeriesDataV[int32](42))
				},
			)
		})

		Describe("Writing to Indexed Channels", func() {
			It(
				"Should write both data and index channel when index is configured",
				func(ctx SpecContext) {
					chans := []symbol.Symbol{
						{
							Name: "output_ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.I32()),
							ID:   100,
						},
					}

					g := singleFunctionGraph("write_indexed", types.I32(), `{
					output_ch = 99
					return 99
				}`)

					h := newHarness(ctx, g, chans,
						channels.Digest{Key: 100, DataType: telem.Int32T},
					)
					h.ChannelState().SetClock(100, 101)
					DeferCleanup(h.Close)

					h.Execute(ctx, "write_indexed")

					fr, _, changed := h.ChannelState().
						Flush(telem.Frame[uint32]{}, flushNow)
					Expect(changed).To(BeTrue())
					Expect(fr.Get(100).Series).To(HaveLen(1))
					Expect(fr.Get(100).Series[0]).To(MatchSeriesDataV[int32](99))
					Expect(fr.Get(101).Series).To(HaveLen(1))
					Expect(fr.Get(101).Series[0].Len()).To(Equal(int64(1)))
					ts := fr.Get(101).Series[0].Unmarshal[telem.TimeStamp]()
					Expect(ts[0]).To(BeNumerically(">", 0))
				},
			)

			It(
				"Should stamp the index from the cycle stamp",
				func(ctx SpecContext) {
					chans := []symbol.Symbol{
						{
							Name: "sensor_out",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.I32()),
							ID:   200,
						},
					}

					g := singleFunctionGraph("write_ts", types.I32(), `{
					sensor_out = 42
					return 42
				}`)

					h := newHarness(ctx, g, chans,
						channels.Digest{Key: 200, DataType: telem.Int32T},
					)
					h.ChannelState().SetClock(200, 201)
					DeferCleanup(h.Close)

					h.Execute(ctx, "write_ts")

					fr, highest, changed := h.ChannelState().Flush(
						telem.Frame[uint32]{},
						flushNow,
					)
					Expect(changed).To(BeTrue())
					Expect(highest).To(Equal(flushNow))
					Expect(fr.Get(201).Series).To(HaveLen(1))
					Expect(
						fr.Get(201).Series[0],
					).To(MatchSeries(telem.NewSeriesV(flushNow)))
				},
			)

			It(
				"Should write to multiple indexed channels independently",
				func(ctx SpecContext) {
					chans := []symbol.Symbol{
						{
							Name: "ch_a",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.I32()),
							ID:   10,
						},
						{
							Name: "ch_b",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.I32()),
							ID:   20,
						},
					}
					g := singleFunctionGraph("multi_write", types.I32(), `{
					ch_a = 15
					ch_b = 100
					return 0
				}`)

					h := newHarness(ctx, g, chans,
						channels.Digest{Key: 10, DataType: telem.Int32T},
						channels.Digest{Key: 20, DataType: telem.Int32T},
					)
					h.ChannelState().SetClock(10, 11)
					h.ChannelState().SetClock(20, 21)
					DeferCleanup(h.Close)

					h.Execute(ctx, "multi_write")

					fr, _, changed := h.ChannelState().
						Flush(telem.Frame[uint32]{}, flushNow)
					Expect(changed).To(BeTrue())
					Expect(fr.Get(10).Series).To(HaveLen(1))
					Expect(fr.Get(10).Series[0]).To(MatchSeriesDataV[int32](15))
					Expect(fr.Get(11).Series).To(HaveLen(1))
					Expect(fr.Get(20).Series).To(HaveLen(1))
					Expect(fr.Get(20).Series[0]).To(MatchSeriesDataV[int32](100))
					Expect(fr.Get(21).Series).To(HaveLen(1))
				},
			)
		})

		Describe("Sequential Writes with Timestamps", func() {
			It(
				"Should produce increasing timestamps for sequential writes",
				func(ctx SpecContext) {
					chans := []symbol.Symbol{
						{
							Name: "counter_ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.I32()),
							ID:   300,
						},
					}

					g := singleFunctionGraph("seq_write", types.I32(), `{
					count i32 $= 0
					count = count + 1
					counter_ch = count
					return count
				}`)

					h := newHarness(ctx, g, chans,
						channels.Digest{Key: 300, DataType: telem.Int32T},
					)
					h.ChannelState().SetClock(300, 301)
					DeferCleanup(h.Close)

					n := h.CreateNode(ctx, "seq_write")
					timestamps := make([]telem.TimeStamp, 3)

					for i := range 3 {
						n.Reset(node.Context{})
						n.Next(
							node.Context{
								Context:       ctx,
								ReserveStamps: testutil.ReserveStamps(0),
								MarkDone:      func() {},
								MarkChanged:   func(int) {},
							},
						)
						fr, _, changed := h.ChannelState().
							Flush(telem.Frame[uint32]{}, flushNow)
						Expect(changed).To(BeTrue())
						ts := fr.Get(301).Series[0].Unmarshal[telem.TimeStamp]()
						timestamps[i] = ts[0]
					}

					Expect(timestamps[1]).To(BeNumerically(">=", timestamps[0]))
					Expect(timestamps[2]).To(BeNumerically(">=", timestamps[1]))
				},
			)
		})

		Describe("Integer Type Channel Writes", func() {
			It("Should write i32 with index", func(ctx SpecContext) {
				chans := []symbol.Symbol{
					{
						Name: "i32_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I32()),
						ID:   700,
					},
				}

				g := singleFunctionGraph("i32_write", types.I32(), `{
					i32_ch = -50000
					return -50000
				}`)

				h := newHarness(ctx, g, chans,
					channels.Digest{Key: 700, DataType: telem.Int32T},
				)
				h.ChannelState().SetClock(700, 701)
				DeferCleanup(h.Close)

				h.Execute(ctx, "i32_write")

				fr, _, changed := h.ChannelState().
					Flush(telem.Frame[uint32]{}, flushNow)
				Expect(changed).To(BeTrue())
				Expect(fr.Get(700).Series).To(HaveLen(1))
				Expect(fr.Get(700).Series[0]).To(MatchSeriesDataV[int32](-50000))
				Expect(fr.Get(701).Series).To(HaveLen(1))
			})

			It("Should write u8 with index", func(ctx SpecContext) {
				chans := []symbol.Symbol{
					{
						Name: "u8_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   800,
					},
				}

				g := singleFunctionGraph("u8_write", types.U8(), `{
					u8_ch = 255
					return 255
				}`)

				h := newHarness(ctx, g, chans,
					channels.Digest{Key: 800, DataType: telem.Uint8T},
				)
				h.ChannelState().SetClock(800, 801)
				DeferCleanup(h.Close)

				h.Execute(ctx, "u8_write")

				fr, _, changed := h.ChannelState().
					Flush(telem.Frame[uint32]{}, flushNow)
				Expect(changed).To(BeTrue())
				Expect(fr.Get(800).Series).To(HaveLen(1))
				Expect(fr.Get(800).Series[0]).To(MatchSeriesDataV[uint8](255))
				Expect(fr.Get(801).Series).To(HaveLen(1))
			})
		})

		Describe("Float Type Channel Writes", func() {
			It("Should write f64 with index", func(ctx SpecContext) {
				chans := []symbol.Symbol{
					{
						Name: "f64_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   1100,
					},
				}

				g := singleFunctionGraph("f64_write", types.F64(), `{
					f64_ch = 3.14159
					return 3.14159
				}`)

				h := newHarness(ctx, g, chans,
					channels.Digest{Key: 1100, DataType: telem.Float64T},
				)
				h.ChannelState().SetClock(1100, 1101)
				DeferCleanup(h.Close)

				h.Execute(ctx, "f64_write")

				fr, _, changed := h.ChannelState().
					Flush(telem.Frame[uint32]{}, flushNow)
				Expect(changed).To(BeTrue())
				Expect(fr.Get(1100).Series).To(HaveLen(1))
				Expect(fr.Get(1100).Series[0]).To(MatchSeriesDataV(3.14159))
				Expect(fr.Get(1101).Series).To(HaveLen(1))
			})

			It("Should write f32 with index", func(ctx SpecContext) {
				chans := []symbol.Symbol{
					{
						Name: "f32_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   1200,
					},
				}

				g := singleFunctionGraph("f32_write", types.F32(), `{
					f32_ch = 2.718
					return 2.718
				}`)

				h := newHarness(ctx, g, chans,
					channels.Digest{Key: 1200, DataType: telem.Float32T},
				)
				h.ChannelState().SetClock(1200, 1201)
				DeferCleanup(h.Close)

				h.Execute(ctx, "f32_write")

				fr, _, changed := h.ChannelState().
					Flush(telem.Frame[uint32]{}, flushNow)
				Expect(changed).To(BeTrue())
				Expect(fr.Get(1200).Series).To(HaveLen(1))
				Expect(
					fr.Get(1200).Series[0],
				).To(MatchSeriesDataV[float32](2.718))
				Expect(fr.Get(1201).Series).To(HaveLen(1))
			})
		})

		Describe("Edge Cases", func() {
			It("Should handle empty flush when no writes occur", func(ctx SpecContext) {
				g := singleFunctionGraph("no_write", types.I32(), `{ return 42 }`)
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)

				h.Execute(ctx, "no_write")

				fr, _, changed := h.ChannelState().
					Flush(telem.Frame[uint32]{}, flushNow)
				Expect(changed).To(BeFalse())
				Expect(fr.RawKeys()).To(BeEmpty())
			})

			It(
				"Should handle channel with zero as index (no index)",
				func(ctx SpecContext) {
					chans := []symbol.Symbol{
						{
							Name: "no_idx_ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.I32()),
							ID:   900,
						},
					}

					g := singleFunctionGraph("zero_idx", types.I32(), `{
					no_idx_ch = 123
					return 123
				}`)

					h := newHarness(ctx, g, chans,
						channels.Digest{Key: 900, DataType: telem.Int32T},
					)
					DeferCleanup(h.Close)

					h.Execute(ctx, "zero_idx")

					fr, _, changed := h.ChannelState().
						Flush(telem.Frame[uint32]{}, flushNow)
					Expect(changed).To(BeTrue())
					Expect(fr.Get(900).Series).To(HaveLen(1))
					Expect(fr.Get(0).Series).To(BeEmpty())
				},
			)
		})

		DescribeTable(
			"Should refuse to create a node without a required state",
			func(m *wasm.Module, msg string) {
				Expect(m.Create(node.Config{})).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(msg),
				))
			},
			Entry(
				"strings",
				&wasm.Module{
					Series:        series.NewProgramState(),
					Channels:      channels.NewProgramState(nil, nil),
					BatchCapacity: wasm.DefaultBatchCapacity,
				},
				"strings: must be non-nil",
			),
			Entry(
				"series",
				&wasm.Module{
					Strings:       stlstrings.NewProgramState(),
					Channels:      channels.NewProgramState(nil, nil),
					BatchCapacity: wasm.DefaultBatchCapacity,
				},
				"series: must be non-nil",
			),
			Entry(
				"channels",
				&wasm.Module{
					Strings:       stlstrings.NewProgramState(),
					Series:        series.NewProgramState(),
					BatchCapacity: wasm.DefaultBatchCapacity,
				},
				"channels: must be non-nil",
			),
		)

		Describe("Writes that do not convert", func() {
			const badErr = `write to channel 950: value "not-a-uuid" of a string ` +
				`series is not a uuid`
			chans := []symbol.Symbol{
				{
					Name: "bad_ch",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.String()),
					ID:   950,
				},
				{
					Name: "later_ch",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F32()),
					ID:   951,
				},
			}
			digests := []channels.Digest{
				{Key: 950, DataType: telem.UUIDT},
				{Key: 951, DataType: telem.Float32T},
			}
			f32Out := types.Params{{Name: ir.DefaultOutputParam, Type: types.F32()}}

			DescribeTable(
				"Should drop the write, report it, and run the rest of the call",
				func(ctx SpecContext, in telem.Series) {
					g := arc.Graph{
						Functions: []ir.Function{
							{
								Key:     "write",
								Inputs:  types.Params{{Name: "x", Type: types.F32()}},
								Outputs: f32Out,
								Body: ir.Body{Raw: `{
									bad_ch = "not-a-uuid"
									later_ch = x
									return x
								}`},
							},
							{
								Key:     "src",
								Outputs: f32Out,
								Body:    ir.Body{Raw: `{ return 1.0 }`},
							},
						},
						Nodes: []graph.Node{{Key: "src"}, {Key: "write"}},
						Inputs: map[string]msgpack.EncodedJSON{
							"src":   {"type": "src"},
							"write": {"type": "write"},
						},
						Edges: graph.Edges{{
							Source: ir.Handle{
								Node:  "src",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{Node: "write", Param: "x"},
						}},
					}
					h := newHarness(ctx, g, chans, digests...)
					DeferCleanup(h.Close)
					h.SetInput("src", 0, in, stamps(in.Len()))
					h.Execute(ctx, "write")
					Expect(h.Errors()).To(HaveExactElements(MatchError(badErr)))
					Expect(h.Done()).To(BeTrue())
					Expect(h.Output("write", 0).Data).To(Equal(in.Data))
					fr, _, _ := h.ChannelState().Flush(telem.Frame[uint32]{}, flushNow)
					Expect(fr.Get(950).Series).To(BeEmpty())
					var later []byte
					for _, s := range fr.Get(951).Series {
						later = append(later, s.Data...)
					}
					Expect(later).To(Equal(in.Data))
				},
				Entry("per-sample", telem.NewSeriesV[float32](7)),
				Entry("batched", telem.NewSeriesV[float32](7, 8, 9)),
			)

			It("Should report the write only to the node that made it", func(
				ctx SpecContext,
			) {
				g := arc.Graph{
					Functions: []ir.Function{
						{
							Key:     "bad",
							Outputs: f32Out,
							Body: ir.Body{Raw: `{
								bad_ch = "not-a-uuid"
								return 1.0
							}`},
						},
						{
							Key:     "good",
							Outputs: f32Out,
							Body:    ir.Body{Raw: `{ return 2.0 }`},
						},
					},
					Nodes: []graph.Node{{Key: "bad"}, {Key: "good"}},
					Inputs: map[string]msgpack.EncodedJSON{
						"bad":  {"type": "bad"},
						"good": {"type": "good"},
					},
				}
				h := newHarness(ctx, g, chans, digests...)
				DeferCleanup(h.Close)
				h.Execute(ctx, "bad")
				Expect(h.Errors()).To(HaveExactElements(MatchError(badErr)))
				h.Execute(ctx, "good")
				Expect(h.Errors()).To(BeEmpty())
			})
		})

		Describe("Comparison with Declarative Writes", func() {
			It(
				"Should produce same output structure as WriteChan for indexed channels",
				func(ctx SpecContext) {
					chans := []symbol.Symbol{
						{
							Name: "test_ch",
							Kind: symbol.KindChannel,
							Type: types.Chan(types.I32()),
							ID:   1000,
						},
					}

					g := singleFunctionGraph("imperative_vs_decl", types.I32(), `{
					test_ch = 123
					return 123
				}`)

					h := newHarness(ctx, g, chans,
						channels.Digest{Key: 1000, DataType: telem.Int32T},
					)
					h.ChannelState().SetClock(1000, 1001)
					DeferCleanup(h.Close)

					h.Execute(ctx, "imperative_vs_decl")

					fr, _, _ := h.ChannelState().Flush(telem.Frame[uint32]{}, flushNow)
					dataKeys := make(set.Set[uint32])
					for _, key := range fr.RawKeys() {
						dataKeys.Add(key)
					}
					Expect(dataKeys.Contains(1000)).To(BeTrue())
					Expect(dataKeys.Contains(1001)).To(BeTrue())
				},
			)
		})
	})

	Describe("Void Functions (No Outputs)", func() {
		It(
			"Should execute without panic when function has no outputs",
			func(ctx SpecContext) {
				g := arc.Graph{
					Functions: []ir.Function{
						{
							Key:     "void_func",
							Inputs:  types.Params{{Name: "trigger", Type: types.U8()}},
							Outputs: types.Params{},
							Body:    ir.Body{Raw: `{}`},
						},
						{
							Key: "trigger_source",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.U8()},
							},
							Body: ir.Body{Raw: `{ return 1 }`},
						},
					},
					Nodes: []graph.Node{
						{Key: "trigger_source"},
						{Key: "void_func"},
					},
					Inputs: map[string]msgpack.EncodedJSON{
						"trigger_source": {"type": "trigger_source"},
						"void_func":      {"type": "void_func"},
					},
					Edges: graph.Edges{
						{
							Source: ir.Handle{
								Node:  "trigger_source",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{Node: "void_func", Param: "trigger"},
						},
					},
				}
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)

				h.SetInput(
					"trigger_source",
					0,
					telem.NewSeriesV[uint8](1),
					telem.NewSeriesSecondsTSV(1),
				)

				changed := h.Execute(ctx, "void_func")
				Expect(changed).To(BeEmpty())
			},
		)

		It(
			"Should execute void function with stateful variables",
			func(ctx SpecContext) {
				chans := []symbol.Symbol{
					{
						Name: "output_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.I32()),
						ID:   100,
					},
				}

				g := arc.Graph{
					Functions: []ir.Function{
						{
							Key:     "void_with_state",
							Inputs:  types.Params{{Name: "trigger", Type: types.U8()}},
							Outputs: types.Params{},
							Body: ir.Body{Raw: `{
							count i32 $= 0
							count = count + 1
							output_ch = count
						}`},
						},
						{
							Key: "trigger_source",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.U8()},
							},
							Body: ir.Body{Raw: `{ return 1 }`},
						},
					},
					Nodes: []graph.Node{
						{Key: "trigger_source"},
						{Key: "void_with_state"},
					},
					Inputs: map[string]msgpack.EncodedJSON{
						"trigger_source":  {"type": "trigger_source"},
						"void_with_state": {"type": "void_with_state"},
					},
					Edges: graph.Edges{
						{
							Source: ir.Handle{
								Node:  "trigger_source",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{
								Node:  "void_with_state",
								Param: "trigger",
							},
						},
					},
				}
				h := newHarness(
					ctx,
					g,
					chans,
					channels.Digest{Key: 100, DataType: telem.Int32T},
				)
				DeferCleanup(h.Close)

				h.SetInput(
					"trigger_source",
					0,
					telem.NewSeriesV[uint8](1),
					telem.NewSeriesSecondsTSV(1),
				)

				n := h.CreateNode(ctx, "void_with_state")
				nCtx := node.Context{
					Context:       ctx,
					ReserveStamps: testutil.ReserveStamps(0),
					MarkDone:      func() {},
					MarkChanged:   func(int) {},
				}

				n.Reset(node.Context{})
				n.Next(nCtx)
				fr, _, changed := h.ChannelState().
					Flush(telem.Frame[uint32]{}, flushNow)
				Expect(changed).To(BeTrue())
				Expect(fr.Get(100).Series[0]).To(MatchSeriesDataV[int32](1))

				h.SetInput(
					"trigger_source",
					0,
					telem.NewSeriesV[uint8](1),
					telem.NewSeriesSecondsTSV(2),
				)
				n.Next(nCtx)
				fr, _, changed = h.ChannelState().Flush(telem.Frame[uint32]{}, flushNow)
				Expect(changed).To(BeTrue())
				Expect(fr.Get(100).Series[0]).To(MatchSeriesDataV[int32](2))
			},
		)
	})

	Describe("Flow Expression Execution", func() {
		It(
			"Should execute on every Next for a flow expression node with no inputs",
			func(ctx SpecContext) {
				g := singleFunctionGraph("expression_0", types.I64(), `{
				count i64 $= 0
				count = count + 1
				return count
			}`)
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)

				n := h.CreateNode(ctx, "expression_0")
				nCtx := node.Context{
					Context:       ctx,
					ReserveStamps: testutil.ReserveStamps(0),
					MarkDone:      func() {},
					MarkChanged:   func(int) {},
				}

				n.Next(nCtx)
				Expect(
					h.Output("expression_0", 0).Unmarshal[int64]()[0],
				).To(Equal(int64(1)))

				n.Next(nCtx)
				Expect(
					h.Output("expression_0", 0).Unmarshal[int64]()[0],
				).To(Equal(int64(2)))

				n.Next(nCtx)
				Expect(
					h.Output("expression_0", 0).Unmarshal[int64]()[0],
				).To(Equal(int64(3)))
			},
		)

		It(
			"Should re-initialize stateful variables on Reset for a flow expression node",
			func(ctx SpecContext) {
				g := singleFunctionGraph("expression_0", types.I64(), `{
				count i64 $= 0
				count = count + 1
				return count
			}`)
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)

				n := h.CreateNode(ctx, "expression_0")
				var executions int
				nCtx := node.Context{
					Context:       ctx,
					ReserveStamps: testutil.ReserveStamps(0),
					MarkDone:      func() {},
					MarkChanged:   func(int) { executions++ },
				}

				n.Next(nCtx)
				Expect(
					h.Output("expression_0", 0).Unmarshal[int64]()[0],
				).To(Equal(int64(1)))
				Expect(executions).To(Equal(1))

				n.Next(nCtx)
				Expect(
					h.Output("expression_0", 0).Unmarshal[int64]()[0],
				).To(Equal(int64(2)))
				Expect(executions).To(Equal(2))

				n.Reset(node.Context{})

				n.Next(nCtx)
				Expect(executions).To(Equal(3))
				Expect(
					h.Output("expression_0", 0).Unmarshal[int64]()[0],
				).To(Equal(int64(1)))
			},
		)
	})

	Describe("Channel Input Parameter Arithmetic", func() {
		// Regression test for: "cannot pop the 2nd f32 operand for f32.add: type
		// mismatch: expected f32, but was i32" Bug occurred when reading from a channel
		// input parameter and performing arithmetic.
		It(
			"Should read from channel input param and perform f32 arithmetic",
			func(ctx SpecContext) {
				chans := []symbol.Symbol{
					{
						Name: "do_0_counter",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   100,
					},
				}

				g := arc.Graph{
					Functions: []ir.Function{
						{
							Key: "increment_counter",
							Inputs: types.Params{
								{Name: "counter", Type: types.Chan(types.F32())},
							},
							Outputs: types.Params{},
							Body: ir.Body{Raw: `{
							counter = counter + 1.0
						}`},
						},
					},
					Nodes: []graph.Node{
						{Key: "increment_counter"},
					},
					Inputs: map[string]msgpack.EncodedJSON{
						"increment_counter": {
							"type":    "increment_counter",
							"counter": uint32(100),
						},
					},
					Edges: graph.Edges{},
				}

				h := newHarness(ctx, g, chans,
					channels.Digest{Key: 100, DataType: telem.Float32T},
				)
				DeferCleanup(h.Close)

				// Ingest initial channel value (5.0), execute, expect write (6.0)
				fr := telem.Frame[uint32]{}
				fr = fr.Append(100, telem.NewSeriesV[float32](5.0))
				h.ChannelState().Ingest(fr)
				h.Execute(ctx, "increment_counter")
				outFr, _, changed := h.ChannelState().
					Flush(telem.Frame[uint32]{}, flushNow)
				Expect(changed).To(BeTrue())
				Expect(outFr.Get(100).Series).To(HaveLen(1))
				Expect(
					outFr.Get(100).Series[0].Unmarshal[float32]()[0],
				).To(Equal(float32(6.0)))
			},
		)

		// Test matching the user's original example with stateful variable and
		// conditional
		It(
			"Should handle channel input param with stateful variable and conditional",
			func(ctx SpecContext) {
				chans := []symbol.Symbol{
					{
						Name: "do_0_counter",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   100,
					},
				}

				// Original example: func count_rising(counter chan f32) {input u8} {
				//     prev u8 $= input
				//     if input != 0 and prev == 0 { counter = counter + 1.0 }
				//     prev = input
				// }
				g := arc.Graph{
					Functions: []ir.Function{
						{
							Key: "count_rising",
							Inputs: types.Params{
								{Name: "counter", Type: types.Chan(types.F32())},
								{Name: "input", Type: types.U8()},
							},
							Outputs: types.Params{},
							Body: ir.Body{Raw: `{
							prev u8 $= input
							if input != 0 and prev == 0 {
								counter = counter + 1.0
							}
							prev = input
						}`},
						},
						{
							Key: "input_source",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.U8()},
							},
							Body: ir.Body{Raw: `{ return 0 }`},
						},
					},
					Nodes: []graph.Node{
						{Key: "input_source"},
						{Key: "count_rising"},
					},
					Inputs: map[string]msgpack.EncodedJSON{
						"input_source": {"type": "input_source"},
						"count_rising": {
							"type":    "count_rising",
							"counter": uint32(100),
						},
					},
					Edges: graph.Edges{
						{
							Source: ir.Handle{
								Node:  "input_source",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{Node: "count_rising", Param: "input"},
						},
					},
				}

				h := newHarness(ctx, g, chans,
					channels.Digest{Key: 100, DataType: telem.Float32T},
				)
				DeferCleanup(h.Close)

				// Initial state: counter=0, input=0, prev initializes to 0
				fr := telem.Frame[uint32]{}
				fr = fr.Append(100, telem.NewSeriesV[float32](0.0))
				h.ChannelState().Ingest(fr)
				h.SetInput(
					"input_source",
					0,
					telem.NewSeriesV[uint8](0),
					telem.NewSeriesSecondsTSV(1),
				)
				h.Execute(ctx, "count_rising")
				outFr, _, changed := h.ChannelState().
					Flush(telem.Frame[uint32]{}, flushNow)
				Expect(changed).To(BeFalse()) // input=0, no rising edge
				Expect(outFr.Get(100).Series).To(BeEmpty())

				// Rising edge: input goes 0->1, prev=0, should increment
				fr = telem.Frame[uint32]{}
				fr = fr.Append(100, telem.NewSeriesV[float32](0.0))
				h.ChannelState().Ingest(fr)
				h.SetInput(
					"input_source",
					0,
					telem.NewSeriesV[uint8](1),
					telem.NewSeriesSecondsTSV(2),
				)
				h.Execute(ctx, "count_rising")
				outFr, _, changed = h.ChannelState().
					Flush(telem.Frame[uint32]{}, flushNow)
				Expect(changed).To(BeTrue())
				Expect(outFr.Get(100).Series).To(HaveLen(1))
				Expect(
					outFr.Get(100).Series[0].Unmarshal[float32]()[0],
				).To(Equal(float32(1.0)))

				// Stay high: input=1, prev=1, no rising edge
				fr = telem.Frame[uint32]{}
				fr = fr.Append(100, telem.NewSeriesV[float32](1.0))
				h.ChannelState().Ingest(fr)
				h.SetInput(
					"input_source",
					0,
					telem.NewSeriesV[uint8](1),
					telem.NewSeriesSecondsTSV(3),
				)
				h.Execute(ctx, "count_rising")
				outFr, _, changed = h.ChannelState().
					Flush(telem.Frame[uint32]{}, flushNow)
				Expect(changed).To(BeFalse()) // No rising edge
				Expect(outFr.Get(100).Series).To(BeEmpty())

				// Falling edge then rising: input 1->0->1
				fr = telem.Frame[uint32]{}
				fr = fr.Append(100, telem.NewSeriesV[float32](1.0))
				h.ChannelState().Ingest(fr)
				h.SetInput(
					"input_source",
					0,
					telem.NewSeriesV[uint8](0),
					telem.NewSeriesSecondsTSV(4),
				)
				h.Execute(ctx, "count_rising")
				outFr, _, changed = h.ChannelState().
					Flush(telem.Frame[uint32]{}, flushNow)
				Expect(changed).To(BeFalse()) // Falling edge, no increment
				Expect(outFr.Get(100).Series).To(BeEmpty())

				// Another rising edge
				fr = telem.Frame[uint32]{}
				fr = fr.Append(100, telem.NewSeriesV[float32](1.0))
				h.ChannelState().Ingest(fr)
				h.SetInput(
					"input_source",
					0,
					telem.NewSeriesV[uint8](1),
					telem.NewSeriesSecondsTSV(5),
				)
				h.Execute(ctx, "count_rising")
				outFr, _, changed = h.ChannelState().
					Flush(telem.Frame[uint32]{}, flushNow)
				Expect(changed).To(BeTrue())
				Expect(outFr.Get(100).Series).To(HaveLen(1))
				Expect(
					outFr.Get(100).Series[0].Unmarshal[float32]()[0],
				).To(Equal(float32(2.0)))
			},
		)

		It("Should handle multiple channel input parameters", func(ctx SpecContext) {
			chans := []symbol.Symbol{
				{
					Name: "temp_sensor",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F32()),
					ID:   100,
				},
				{
					Name: "pressure_sensor",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F32()),
					ID:   101,
				},
				{
					Name: "output_sum",
					Kind: symbol.KindChannel,
					Type: types.Chan(types.F32()),
					ID:   102,
				},
			}

			// Function that reads from two channel input params and writes their sum to
			// a third
			g := arc.Graph{
				Functions: []ir.Function{
					{
						Key: "combine_sensors",
						Inputs: types.Params{
							{Name: "temp", Type: types.Chan(types.F32())},
							{Name: "pressure", Type: types.Chan(types.F32())},
							{Name: "result", Type: types.Chan(types.F32())},
						},
						Outputs: types.Params{},
						Body: ir.Body{Raw: `{
							result = temp + pressure
						}`},
					},
				},
				Nodes: []graph.Node{
					{Key: "combine_sensors"},
				},
				Inputs: map[string]msgpack.EncodedJSON{
					"combine_sensors": {
						"type":     "combine_sensors",
						"temp":     uint32(100),
						"pressure": uint32(101),
						"result":   uint32(102),
					},
				},
				Edges: graph.Edges{},
			}

			h := newHarness(ctx, g, chans,
				channels.Digest{Key: 100, DataType: telem.Float32T},
				channels.Digest{Key: 101, DataType: telem.Float32T},
				channels.Digest{Key: 102, DataType: telem.Float32T},
			)
			DeferCleanup(h.Close)

			// Test: temp=25.5, pressure=101.3, expect result=126.8
			fr := telem.Frame[uint32]{}
			fr = fr.Append(100, telem.NewSeriesV[float32](25.5))
			fr = fr.Append(101, telem.NewSeriesV[float32](101.3))
			h.ChannelState().Ingest(fr)
			h.Execute(ctx, "combine_sensors")
			outFr, _, changed := h.ChannelState().Flush(telem.Frame[uint32]{}, flushNow)
			Expect(changed).To(BeTrue())
			Expect(outFr.Get(102).Series).To(HaveLen(1))
			Expect(
				outFr.Get(102).Series[0].Unmarshal[float32]()[0],
			).To(BeNumerically("~", float32(126.8), 0.01))
		})

		It(
			"Should handle multiple channel input params with different operations",
			func(ctx SpecContext) {
				chans := []symbol.Symbol{
					{
						Name: "input_a",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   200,
					},
					{
						Name: "input_b",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   201,
					},
					{
						Name: "out_sum",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   202,
					},
					{
						Name: "out_diff",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   203,
					},
					{
						Name: "out_product",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F64()),
						ID:   204,
					},
				}

				// Function that performs multiple operations on channel input params
				g := arc.Graph{
					Functions: []ir.Function{
						{
							Key: "multi_op",
							Inputs: types.Params{
								{Name: "a", Type: types.Chan(types.F64())},
								{Name: "b", Type: types.Chan(types.F64())},
								{Name: "sum", Type: types.Chan(types.F64())},
								{Name: "diff", Type: types.Chan(types.F64())},
								{Name: "product", Type: types.Chan(types.F64())},
							},
							Outputs: types.Params{},
							Body: ir.Body{Raw: `{
							sum = a + b
							diff = a - b
							product = a * b
						}`},
						},
					},
					Nodes: []graph.Node{
						{Key: "multi_op"},
					},
					Inputs: map[string]msgpack.EncodedJSON{
						"multi_op": {
							"type":    "multi_op",
							"a":       uint32(200),
							"b":       uint32(201),
							"sum":     uint32(202),
							"diff":    uint32(203),
							"product": uint32(204),
						},
					},
					Edges: graph.Edges{},
				}

				h := newHarness(ctx, g, chans,
					channels.Digest{Key: 200, DataType: telem.Float64T},
					channels.Digest{Key: 201, DataType: telem.Float64T},
					channels.Digest{Key: 202, DataType: telem.Float64T},
					channels.Digest{Key: 203, DataType: telem.Float64T},
					channels.Digest{Key: 204, DataType: telem.Float64T},
				)
				DeferCleanup(h.Close)

				// Test: a=10.0, b=3.0
				// Expected: sum=13.0, diff=7.0, product=30.0
				fr := telem.Frame[uint32]{}
				fr = fr.Append(200, telem.NewSeriesV(10.0))
				fr = fr.Append(201, telem.NewSeriesV(3.0))
				h.ChannelState().Ingest(fr)
				h.Execute(ctx, "multi_op")
				outFr, _, changed := h.ChannelState().
					Flush(telem.Frame[uint32]{}, flushNow)
				Expect(changed).To(BeTrue())

				Expect(outFr.Get(202).Series).To(HaveLen(1))
				Expect(
					outFr.Get(202).Series[0].Unmarshal[float64]()[0],
				).To(Equal(float64(13.0)))

				Expect(outFr.Get(203).Series).To(HaveLen(1))
				Expect(
					outFr.Get(203).Series[0].Unmarshal[float64]()[0],
				).To(Equal(float64(7.0)))

				Expect(outFr.Get(204).Series).To(HaveLen(1))
				Expect(
					outFr.Get(204).Series[0].Unmarshal[float64]()[0],
				).To(Equal(float64(30.0)))
			},
		)

		It(
			"Should handle channel input param used multiple times in expression",
			func(ctx SpecContext) {
				chans := []symbol.Symbol{
					{
						Name: "value_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   300,
					},
					{
						Name: "squared_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   301,
					},
				}

				// Function that reads from a channel input param twice (squaring it)
				g := arc.Graph{
					Functions: []ir.Function{
						{
							Key: "square_value",
							Inputs: types.Params{
								{Name: "value", Type: types.Chan(types.F32())},
								{Name: "squared", Type: types.Chan(types.F32())},
							},
							Outputs: types.Params{},
							Body: ir.Body{Raw: `{
							squared = value * value
						}`},
						},
					},
					Nodes: []graph.Node{
						{Key: "square_value"},
					},
					Inputs: map[string]msgpack.EncodedJSON{
						"square_value": {
							"type":    "square_value",
							"value":   uint32(300),
							"squared": uint32(301),
						},
					},
					Edges: graph.Edges{},
				}

				h := newHarness(ctx, g, chans,
					channels.Digest{Key: 300, DataType: telem.Float32T},
					channels.Digest{Key: 301, DataType: telem.Float32T},
				)
				DeferCleanup(h.Close)

				// Test: value=7.0, expect squared=49.0
				fr := telem.Frame[uint32]{}
				fr = fr.Append(300, telem.NewSeriesV[float32](7.0))
				h.ChannelState().Ingest(fr)
				h.Execute(ctx, "square_value")
				outFr, _, changed := h.ChannelState().
					Flush(telem.Frame[uint32]{}, flushNow)
				Expect(changed).To(BeTrue())
				Expect(outFr.Get(301).Series).To(HaveLen(1))
				Expect(
					outFr.Get(301).Series[0].Unmarshal[float32]()[0],
				).To(Equal(float32(49.0)))

				// Test: value=0.5, expect squared=0.25
				fr = telem.Frame[uint32]{}
				fr = fr.Append(300, telem.NewSeriesV[float32](0.5))
				h.ChannelState().Ingest(fr)
				h.Execute(ctx, "square_value")
				outFr, _, changed = h.ChannelState().
					Flush(telem.Frame[uint32]{}, flushNow)
				Expect(changed).To(BeTrue())
				Expect(outFr.Get(301).Series).To(HaveLen(1))
				Expect(
					outFr.Get(301).Series[0].Unmarshal[float32]()[0],
				).To(Equal(float32(0.25)))
			},
		)

		It(
			"Should handle mixed channel and non-channel input params",
			func(ctx SpecContext) {
				// This tests the tolerance_alarm pattern: some input params are
				// channels, others are plain values (f32, i64)
				chans := []symbol.Symbol{
					{
						Name: "set_point_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   400,
					},
				}

				// Simplified tolerance alarm: checks if value is above set_point +
				// tolerance
				g := arc.Graph{
					Functions: []ir.Function{
						{
							Key: "tolerance_check",
							Inputs: types.Params{
								{Name: "tolerance_upper", Type: types.F32()},
								{Name: "tolerance_lower", Type: types.F32()},
								{Name: "set_point", Type: types.Chan(types.F32())},
								{Name: "samples", Type: types.I64()},
								{Name: "value", Type: types.F32()},
							},
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.U8()},
							},
							Body: ir.Body{Raw: `{
							count i64 $= 0
							upper_limit f32 := set_point + tolerance_upper
							lower_limit f32 := set_point - tolerance_lower
							if value >= upper_limit {
								count = count + 1
							} else if value <= lower_limit {
								count = count + 1
							} else {
								count = 0
							}
							if count >= samples {
								return 1
							}
							return 0
						}`},
						},
						{
							Key: "value_source",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.F32()},
							},
							Body: ir.Body{Raw: `{ return 0.0 }`},
						},
					},
					Nodes: []graph.Node{
						{Key: "value_source"},
						{Key: "tolerance_check"},
					},
					Inputs: map[string]msgpack.EncodedJSON{
						"value_source": {"type": "value_source"},
						"tolerance_check": {
							"type":            "tolerance_check",
							"tolerance_upper": float32(10.0),
							"tolerance_lower": float32(5.0),
							"set_point":       uint32(400),
							"samples":         int64(3),
						},
					},
					Edges: graph.Edges{
						{
							Source: ir.Handle{
								Node:  "value_source",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{
								Node:  "tolerance_check",
								Param: "value",
							},
						},
					},
				}

				h := newHarness(ctx, g, chans,
					channels.Digest{Key: 400, DataType: telem.Float32T},
				)
				DeferCleanup(h.Close)

				// set_point=100.0, tolerance_upper=10.0, tolerance_lower=5.0
				// upper_limit = 110.0, lower_limit = 95.0
				// samples=3 means we need 3 consecutive violations to alarm

				// Test 1: value=105 (within limits), should return 0
				fr := telem.Frame[uint32]{}
				fr = fr.Append(400, telem.NewSeriesV[float32](100.0))
				h.ChannelState().Ingest(fr)
				h.SetInput(
					"value_source",
					0,
					telem.NewSeriesV[float32](105.0),
					telem.NewSeriesSecondsTSV(1),
				)
				h.Execute(ctx, "tolerance_check")
				result := h.Output("tolerance_check", 0)
				Expect(result.Unmarshal[uint8]()[0]).To(Equal(uint8(0)))

				// Test 2: value=115 (above upper limit), count=1, should return 0
				fr = telem.Frame[uint32]{}
				fr = fr.Append(400, telem.NewSeriesV[float32](100.0))
				h.ChannelState().Ingest(fr)
				h.SetInput(
					"value_source",
					0,
					telem.NewSeriesV[float32](115.0),
					telem.NewSeriesSecondsTSV(2),
				)
				h.Execute(ctx, "tolerance_check")
				result = h.Output("tolerance_check", 0)
				Expect(result.Unmarshal[uint8]()[0]).To(Equal(uint8(0)))

				// Test 3: value=115 again, count=2, should return 0
				fr = telem.Frame[uint32]{}
				fr = fr.Append(400, telem.NewSeriesV[float32](100.0))
				h.ChannelState().Ingest(fr)
				h.SetInput(
					"value_source",
					0,
					telem.NewSeriesV[float32](115.0),
					telem.NewSeriesSecondsTSV(3),
				)
				h.Execute(ctx, "tolerance_check")
				result = h.Output("tolerance_check", 0)
				Expect(result.Unmarshal[uint8]()[0]).To(Equal(uint8(0)))

				// Test 4: value=115 again, count=3 >= samples, should return 1 (alarm!)
				fr = telem.Frame[uint32]{}
				fr = fr.Append(400, telem.NewSeriesV[float32](100.0))
				h.ChannelState().Ingest(fr)
				h.SetInput(
					"value_source",
					0,
					telem.NewSeriesV[float32](115.0),
					telem.NewSeriesSecondsTSV(4),
				)
				h.Execute(ctx, "tolerance_check")
				result = h.Output("tolerance_check", 0)
				Expect(result.Unmarshal[uint8]()[0]).To(Equal(uint8(1)))
			},
		)

		It(
			"Should handle intermediate variable assignment from channel input param",
			func(ctx SpecContext) {
				// This is the EXACT user code that was failing.
				// The key pattern is: sp := set_point (where set_point is chan f32)
				chans := []symbol.Symbol{
					{
						Name: "input_val",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   100,
					},
					{
						Name: "set_point_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   200,
					},
					{
						Name: "output_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   300,
					},
				}

				source := `
func tolerance_alarm(
    tolerance_upper f32,
    tolerance_lower f32,
    set_point chan f32,
    samples i64
) {value f32} u8 {
    count i64 $= 0
    sp := set_point

    if value >= (sp + tolerance_upper) {
        count = count + 1
    } else if value <= (sp - tolerance_lower) {
        count = count + 1
    } else {
        count = 0
    }

    if count >= samples {
        return 1
    }
    return 0
}

input_val -> tolerance_alarm(tolerance_upper=10.0, tolerance_lower=5.0, set_point=set_point_ch, samples=3) -> output_ch
`
				h := newTextHarness(ctx, source, chans,
					channels.Digest{Key: 100, DataType: telem.Float32T},
					channels.Digest{Key: 200, DataType: telem.Float32T},
					channels.Digest{Key: 300, DataType: telem.Uint8T},
				)
				DeferCleanup(h.Close)

				// set_point_ch has value 100.0
				// tolerance_upper=10.0, tolerance_lower=5.0, samples=3
				// upper = sp + tolerance_upper = 100.0 + 10.0 = 110.0
				// lower = sp - tolerance_lower = 100.0 - 5.0 = 95.0

				// Test 1: value=105 (within limits), should return 0
				fr := telem.Frame[uint32]{}
				fr = fr.Append(
					200,
					telem.NewSeriesV[float32](100.0),
				) // set_point_ch = 100.0
				h.ChannelState().Ingest(fr)
				h.SetInput(
					"on_input_val_0",
					0,
					telem.NewSeriesV[float32](105.0),
					telem.NewSeriesSecondsTSV(1),
				)
				h.Execute(ctx, "tolerance_alarm_0")
				result := h.Output("tolerance_alarm_0", 0)
				Expect(result.Unmarshal[uint8]()[0]).To(Equal(uint8(0)))

				// Test 2: value=115 (above upper=110), count=1, should return 0
				fr = telem.Frame[uint32]{}
				fr = fr.Append(200, telem.NewSeriesV[float32](100.0))
				h.ChannelState().Ingest(fr)
				h.SetInput(
					"on_input_val_0",
					0,
					telem.NewSeriesV[float32](115.0),
					telem.NewSeriesSecondsTSV(2),
				)
				h.Execute(ctx, "tolerance_alarm_0")
				result = h.Output("tolerance_alarm_0", 0)
				Expect(result.Unmarshal[uint8]()[0]).To(Equal(uint8(0)))

				// Test 3: value=115 again, count=2, should return 0
				fr = telem.Frame[uint32]{}
				fr = fr.Append(200, telem.NewSeriesV[float32](100.0))
				h.ChannelState().Ingest(fr)
				h.SetInput(
					"on_input_val_0",
					0,
					telem.NewSeriesV[float32](115.0),
					telem.NewSeriesSecondsTSV(3),
				)
				h.Execute(ctx, "tolerance_alarm_0")
				result = h.Output("tolerance_alarm_0", 0)
				Expect(result.Unmarshal[uint8]()[0]).To(Equal(uint8(0)))

				// Test 4: value=115 again, count=3 >= samples, should return 1 (alarm!)
				fr = telem.Frame[uint32]{}
				fr = fr.Append(200, telem.NewSeriesV[float32](100.0))
				h.ChannelState().Ingest(fr)
				h.SetInput(
					"on_input_val_0",
					0,
					telem.NewSeriesV[float32](115.0),
					telem.NewSeriesSecondsTSV(4),
				)
				h.Execute(ctx, "tolerance_alarm_0")
				result = h.Output("tolerance_alarm_0", 0)
				Expect(result.Unmarshal[uint8]()[0]).To(Equal(uint8(1)))

				// Test 5: Change set_point to 200.0, value=198 now within limits
				// upper = 200.0 + 10.0 = 210.0
				// lower = 200.0 - 5.0 = 195.0
				// value = 198.0 is between 195 and 210, so count resets to 0
				fr = telem.Frame[uint32]{}
				fr = fr.Append(
					200,
					telem.NewSeriesV[float32](200.0),
				) // set_point_ch = 200.0
				h.ChannelState().Ingest(fr)
				h.SetInput(
					"on_input_val_0",
					0,
					telem.NewSeriesV[float32](198.0),
					telem.NewSeriesSecondsTSV(5),
				)
				h.Execute(ctx, "tolerance_alarm_0")
				result = h.Output("tolerance_alarm_0", 0)
				Expect(result.Unmarshal[uint8]()[0]).To(Equal(uint8(0)))
			},
		)

		It(
			"Should handle writing to channel through intermediate variable",
			func(ctx SpecContext) {
				// Test that writing to an intermediate variable correctly writes to the
				// channel out := output (input param with channel type) out = value *
				// 2.0 (write to channel through intermediate variable)
				chans := []symbol.Symbol{
					{
						Name: "input_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   100,
					},
					{
						Name: "write_target",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   200,
					},
					{
						Name: "sink_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   300,
					},
				}

				source := `
func writer(
    output chan f32
) {value f32} u8 {
    out := output
    out = value * 2.0
    return 0
}

input_ch -> writer(output=write_target) -> sink_ch
`
				h := newTextHarness(ctx, source, chans,
					channels.Digest{Key: 100, DataType: telem.Float32T},
					channels.Digest{Key: 200, DataType: telem.Float32T},
					channels.Digest{Key: 300, DataType: telem.Uint8T},
				)
				DeferCleanup(h.Close)

				// Set input value to 25.0, expect write_target to receive 50.0 (25 * 2)
				h.SetInput(
					"on_input_ch_0",
					0,
					telem.NewSeriesV[float32](25.0),
					telem.NewSeriesSecondsTSV(1),
				)
				h.Execute(ctx, "writer_0")

				// Check that the channel was written to with the correct value
				fr, _, changed := h.ChannelState().
					Flush(telem.Frame[uint32]{}, flushNow)
				Expect(changed).To(BeTrue())
				Expect(fr.Get(200).Series).To(HaveLen(1))
				Expect(fr.Get(200).Series[0]).To(MatchSeriesDataV[float32](50.0))
			},
		)

		It(
			"Should handle nested intermediate variable assignments from channel input param",
			func(ctx SpecContext) {
				// Test that we can chain intermediate variable assignments:
				// out := output      (from input param)
				// out2 := out        (from intermediate variable)
				// out2 = value * 3.0 (write through second intermediate)
				chans := []symbol.Symbol{
					{
						Name: "input_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   100,
					},
					{
						Name: "write_target",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   200,
					},
					{
						Name: "sink_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   300,
					},
				}

				source := `
func writer(
    output chan f32
) {value f32} u8 {
    out := output
    out2 := out
    out2 = value * 3.0
    return 0
}

input_ch -> writer(output=write_target) -> sink_ch
`
				h := newTextHarness(ctx, source, chans,
					channels.Digest{Key: 100, DataType: telem.Float32T},
					channels.Digest{Key: 200, DataType: telem.Float32T},
					channels.Digest{Key: 300, DataType: telem.Uint8T},
				)
				DeferCleanup(h.Close)

				// Set input value to 10.0, expect write_target to receive 30.0 (10 * 3)
				h.SetInput(
					"on_input_ch_0",
					0,
					telem.NewSeriesV[float32](10.0),
					telem.NewSeriesSecondsTSV(1),
				)
				h.Execute(ctx, "writer_0")

				// Check that the channel was written to with the correct value
				fr, _, changed := h.ChannelState().
					Flush(telem.Frame[uint32]{}, flushNow)
				Expect(changed).To(BeTrue())
				Expect(fr.Get(200).Series).To(HaveLen(1))
				Expect(fr.Get(200).Series[0]).To(MatchSeriesDataV[float32](30.0))
			},
		)

		It(
			"Should handle writing to channel through global channel read/write",
			func(ctx SpecContext) {
				// Test that writing through an alias of a global channel works
				// correctly out := output_ch   (global channel read/write) out = value
				// * 4.0  (write to channel through alias)
				chans := []symbol.Symbol{
					{
						Name: "input_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   100,
					},
					{
						Name: "output_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   200,
					},
					{
						Name: "sink_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   300,
					},
				}

				source := `
func writer() {value f32} u8 {
    out := output_ch
    out = value * 4.0
    return 0
}

input_ch -> writer() -> sink_ch
`
				h := newTextHarness(ctx, source, chans,
					channels.Digest{Key: 100, DataType: telem.Float32T},
					channels.Digest{Key: 200, DataType: telem.Float32T},
					channels.Digest{Key: 300, DataType: telem.Uint8T},
				)
				DeferCleanup(h.Close)

				// Set input value to 5.0, expect output_ch to receive 20.0 (5 * 4)
				h.SetInput(
					"on_input_ch_0",
					0,
					telem.NewSeriesV[float32](5.0),
					telem.NewSeriesSecondsTSV(1),
				)
				h.Execute(ctx, "writer_0")

				// Check that the channel was written to with the correct value
				fr, _, changed := h.ChannelState().
					Flush(telem.Frame[uint32]{}, flushNow)
				Expect(changed).To(BeTrue())
				Expect(fr.Get(200).Series).To(HaveLen(1))
				Expect(fr.Get(200).Series[0]).To(MatchSeriesDataV[float32](20.0))
			},
		)

		It(
			"Should handle triple nested aliases from global channel",
			func(ctx SpecContext) {
				// Test deeply nested alias chain:
				// a := global_ch
				// b := a
				// c := b
				// c = value * 5.0
				chans := []symbol.Symbol{
					{
						Name: "input_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   100,
					},
					{
						Name: "output_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   200,
					},
					{
						Name: "sink_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   300,
					},
				}

				source := `
func writer() {value f32} u8 {
    a := output_ch
    b := a
    c := b
    c = value * 5.0
    return 0
}

input_ch -> writer() -> sink_ch
`
				h := newTextHarness(ctx, source, chans,
					channels.Digest{Key: 100, DataType: telem.Float32T},
					channels.Digest{Key: 200, DataType: telem.Float32T},
					channels.Digest{Key: 300, DataType: telem.Uint8T},
				)
				DeferCleanup(h.Close)

				// Set input value to 4.0, expect output_ch to receive 20.0 (4 * 5)
				h.SetInput(
					"on_input_ch_0",
					0,
					telem.NewSeriesV[float32](4.0),
					telem.NewSeriesSecondsTSV(1),
				)
				h.Execute(ctx, "writer_0")

				fr, _, changed := h.ChannelState().
					Flush(telem.Frame[uint32]{}, flushNow)
				Expect(changed).To(BeTrue())
				Expect(fr.Get(200).Series).To(HaveLen(1))
				Expect(fr.Get(200).Series[0]).To(MatchSeriesDataV[float32](20.0))
			},
		)

		It(
			"Should handle multiple aliases to same global channel",
			func(ctx SpecContext) {
				// Test multiple independent aliases to the same channel:
				// out1 := output_ch
				// out2 := output_ch
				// out1 = value * 2.0  (first write)
				// out2 = value * 3.0  (second write, overwrites)
				chans := []symbol.Symbol{
					{
						Name: "input_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   100,
					},
					{
						Name: "output_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   200,
					},
					{
						Name: "sink_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   300,
					},
				}

				source := `
func writer() {value f32} u8 {
    out1 := output_ch
    out2 := output_ch
    out1 = value * 2.0
    out2 = value * 3.0
    return 0
}

input_ch -> writer() -> sink_ch
`
				h := newTextHarness(ctx, source, chans,
					channels.Digest{Key: 100, DataType: telem.Float32T},
					channels.Digest{Key: 200, DataType: telem.Float32T},
					channels.Digest{Key: 300, DataType: telem.Uint8T},
				)
				DeferCleanup(h.Close)

				// Set input value to 10.0
				// First write: 10 * 2 = 20
				// Second write: 10 * 3 = 30
				// Both writes go to the same channel - the runtime accumulates them
				h.SetInput(
					"on_input_ch_0",
					0,
					telem.NewSeriesV[float32](10.0),
					telem.NewSeriesSecondsTSV(1),
				)
				h.Execute(ctx, "writer_0")

				fr, _, changed := h.ChannelState().
					Flush(telem.Frame[uint32]{}, flushNow)
				Expect(changed).To(BeTrue())
				// Both writes are preserved in a single output series for the channel.
				Expect(fr.Get(200).Series).To(HaveLen(1))
				Expect(
					fr.Get(200).Series[0],
				).To(MatchSeriesDataV[float32](20.0, 30.0))
			},
		)

		It(
			"Should handle reading from global channel read/write",
			func(ctx SpecContext) {
				// Test reading through a global channel read/write:
				// sp := set_point_ch  (alias to global channel)
				// threshold := sp     (read from the channel through alias)
				chans := []symbol.Symbol{
					{
						Name: "input_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   100,
					},
					{
						Name: "set_point_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   200,
					},
					{
						Name: "output_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   300,
					},
				}

				source := `
func checker() {value f32} u8 {
    sp := set_point_ch
    threshold := sp
    if (value > threshold) {
        return 1
    }
    return 0
}

input_ch -> checker() -> output_ch
`
				h := newTextHarness(ctx, source, chans,
					channels.Digest{Key: 100, DataType: telem.Float32T},
					channels.Digest{Key: 200, DataType: telem.Float32T},
					channels.Digest{Key: 300, DataType: telem.Uint8T},
				)
				DeferCleanup(h.Close)

				// Set set_point_ch to 50.0
				fr := telem.Frame[uint32]{}
				fr = fr.Append(200, telem.NewSeriesV[float32](50.0))
				h.ChannelState().Ingest(fr)

				// Test with value=60 (above threshold), should return 1
				h.SetInput(
					"on_input_ch_0",
					0,
					telem.NewSeriesV[float32](60.0),
					telem.NewSeriesSecondsTSV(1),
				)
				h.Execute(ctx, "checker_0")
				result := h.Output("checker_0", 0)
				Expect(result.Unmarshal[uint8]()[0]).To(Equal(uint8(1)))

				// Test with value=40 (below threshold), should return 0
				h.SetInput(
					"on_input_ch_0",
					0,
					telem.NewSeriesV[float32](40.0),
					telem.NewSeriesSecondsTSV(2),
				)
				h.Execute(ctx, "checker_0")
				result = h.Output("checker_0", 0)
				Expect(result.Unmarshal[uint8]()[0]).To(Equal(uint8(0)))
			},
		)

		It(
			"Should write to separate channels when function with channel input is used multiple times",
			func(ctx SpecContext) {
				chans := []symbol.Symbol{
					{
						Name: "input_1",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   101,
					},
					{
						Name: "input_2",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   102,
					},
					{
						Name: "counter_1",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   201,
					},
					{
						Name: "counter_2",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   202,
					},
					{
						Name: "sink_1",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   301,
					},
					{
						Name: "sink_2",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   302,
					},
				}

				source := `
func increment(
    counter chan f32
) {trigger u8} u8 {
    if trigger != 0 {
        counter = counter + 1.0
    }
    return 0
}

input_1 -> increment(counter=counter_1) -> sink_1
input_2 -> increment(counter=counter_2) -> sink_2
`
				h := newTextHarness(ctx, source, chans,
					channels.Digest{Key: 101, DataType: telem.Uint8T},
					channels.Digest{Key: 102, DataType: telem.Uint8T},
					channels.Digest{Key: 201, DataType: telem.Float32T},
					channels.Digest{Key: 202, DataType: telem.Float32T},
					channels.Digest{Key: 301, DataType: telem.Uint8T},
					channels.Digest{Key: 302, DataType: telem.Uint8T},
				)
				DeferCleanup(h.Close)

				fr := telem.Frame[uint32]{}
				fr = fr.Append(201, telem.NewSeriesV[float32](0.0))
				fr = fr.Append(202, telem.NewSeriesV[float32](0.0))
				h.ChannelState().Ingest(fr)

				h.SetInput(
					"on_input_1_0",
					0,
					telem.NewSeriesV[uint8](1),
					telem.NewSeriesSecondsTSV(1),
				)
				h.SetInput(
					"on_input_2_0",
					0,
					telem.NewSeriesV[uint8](1),
					telem.NewSeriesSecondsTSV(1),
				)
				h.Execute(ctx, "increment_0")
				h.Execute(ctx, "increment_1")

				outFr, _, changed := h.ChannelState().
					Flush(telem.Frame[uint32]{}, flushNow)
				Expect(changed).To(BeTrue())
				Expect(
					outFr.Get(201).Series,
				).To(HaveLen(1), "counter_1 should have been written")
				Expect(
					outFr.Get(201).Series[0].Unmarshal[float32]()[0],
				).To(Equal(float32(1.0)))
				Expect(
					outFr.Get(202).Series,
				).To(HaveLen(1), "counter_2 should have been written")
				Expect(
					outFr.Get(202).Series[0].Unmarshal[float32]()[0],
				).To(Equal(float32(1.0)))
			},
		)

		It(
			"Should not write to channel when stateful variable initialized from channel is modified",
			func(ctx SpecContext) {
				chans := []symbol.Symbol{
					{
						Name: "input_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   100,
					},
					{
						Name: "counter_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.F32()),
						ID:   200,
					},
					{
						Name: "sink_ch",
						Kind: symbol.KindChannel,
						Type: types.Chan(types.U8()),
						ID:   300,
					},
				}

				source := `
func count_local() {trigger u8} u8 {
    counter $= counter_ch
    prev $= trigger
    if trigger != 0 and prev == 0 {
        counter = counter + 1.0
    }
    prev = trigger
    return 0
}

input_ch -> count_local() -> sink_ch
`
				h := newTextHarness(ctx, source, chans,
					channels.Digest{Key: 100, DataType: telem.Uint8T},
					channels.Digest{Key: 200, DataType: telem.Float32T},
					channels.Digest{Key: 300, DataType: telem.Uint8T},
				)
				DeferCleanup(h.Close)

				fr := telem.Frame[uint32]{}
				fr = fr.Append(200, telem.NewSeriesV[float32](5.0))
				h.ChannelState().Ingest(fr)

				h.SetInput(
					"on_input_ch_0",
					0,
					telem.NewSeriesV[uint8](0),
					telem.NewSeriesSecondsTSV(1),
				)
				h.Execute(ctx, "count_local_0")

				outFr, _, _ := h.ChannelState().Flush(telem.Frame[uint32]{}, flushNow)
				Expect(outFr.Get(200).Series).To(BeEmpty())

				fr = telem.Frame[uint32]{}
				fr = fr.Append(200, telem.NewSeriesV[float32](5.0))
				h.ChannelState().Ingest(fr)
				h.SetInput(
					"on_input_ch_0",
					0,
					telem.NewSeriesV[uint8](1),
					telem.NewSeriesSecondsTSV(2),
				)
				h.Execute(ctx, "count_local_0")

				outFr, _, _ = h.ChannelState().Flush(telem.Frame[uint32]{}, flushNow)
				Expect(outFr.Get(200).Series).To(BeEmpty())
			},
		)
	})

	Describe("String input params", func() {
		It(
			"should create and execute a node with a string input param without error",
			func(ctx SpecContext) {
				g := arc.Graph{
					Functions: []ir.Function{{
						Key:     "log_fn",
						Inputs:  types.Params{{Name: "msg", Type: types.String()}},
						Outputs: types.Params{},
						Body:    ir.Body{Raw: `{}`},
					}},
					Nodes: []graph.Node{{Key: "log_fn"}},
					Inputs: map[string]msgpack.EncodedJSON{
						"log_fn": {"type": "log_fn", "msg": "hello"},
					},
				}
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)
				h.Execute(ctx, "log_fn")
			},
		)
	})

	Describe("For Loops", func() {
		Describe("Range loops", func() {
			DescribeTable(
				"should compute correct sums",
				expectOutput[int64],
				Entry("1-arg range", "range1", types.I64(), `{
					sum i64 := 0
					for i := range(5) {
						sum = sum + i
					}
					return sum
				}`, nil, int64(10)),
				Entry("2-arg range", "range2", types.I64(), `{
					sum i64 := 0
					for i := range(5, 10) {
						sum = sum + i
					}
					return sum
				}`, nil, int64(35)),
				Entry("3-arg range with step", "range3", types.I64(), `{
					sum i64 := 0
					for i := range(0, 10, 2) {
						sum = sum + i
					}
					return sum
				}`, nil, int64(20)),
				Entry("empty range", "range_empty", types.I64(), `{
					sum i64 := 99
					for i := range(0) {
						sum = sum + i
					}
					return sum
				}`, nil, int64(99)),
				Entry("reversed bounds", "range_rev", types.I64(), `{
					sum i64 := 99
					for i := range(10, 5) {
						sum = sum + i
					}
					return sum
				}`, nil, int64(99)),
				Entry("step of 3", "range_step3", types.I64(), `{
					sum i64 := 0
					for i := range(0, 10, 3) {
						sum = sum + i
					}
					return sum
				}`, nil, int64(18)),
				Entry("explicit step of 1", "range_step1", types.I64(), `{
					sum i64 := 0
					for i := range(0, 5, 1) {
						sum = sum + i
					}
					return sum
				}`, nil, int64(10)),
				Entry("step larger than range", "range_big_step", types.I64(), `{
					sum i64 := 0
					for i := range(0, 5, 10) {
						sum = sum + i
					}
					return sum
				}`, nil, int64(0)),
				Entry("step equals range", "range_step_eq", types.I64(), `{
					sum i64 := 0
					for i := range(0, 10, 10) {
						sum = sum + i
					}
					return sum
				}`, nil, int64(0)),
				Entry("negative step", "range_neg_step", types.I64(), `{
					sum i64 := 0
					for i := range(10, 0, -2) {
						sum = sum + i
					}
					return sum
				}`, nil, int64(30)),
				Entry("negative step of -1", "range_neg1", types.I64(), `{
					sum i64 := 0
					for i := range(10, 0, -1) {
						sum = sum + i
					}
					return sum
				}`, nil, int64(55)),
				Entry("negative step with large gap", "range_neg_big", types.I64(), `{
					sum i64 := 0
					for i := range(20, 0, -5) {
						sum = sum + i
					}
					return sum
				}`, nil, int64(50)),
				Entry("negative step empty", "range_neg_empty", types.I64(), `{
					sum i64 := 99
					for i := range(0, 10, -1) {
						sum = sum + i
					}
					return sum
				}`, nil, int64(99)),
				Entry("negative start positive end", "range_neg_start", types.I64(), `{
					sum i64 := 0
					for i := range(-5, 5) {
						sum = sum + i
					}
					return sum
				}`, nil, int64(-5)),
				Entry("both bounds negative", "range_neg_both", types.I64(), `{
					sum i64 := 0
					for i := range(-5, -1) {
						sum = sum + i
					}
					return sum
				}`, nil, int64(-14)),
				Entry(
					"positive to negative descending",
					"range_pos_to_neg",
					types.I64(),
					`{
					sum i64 := 0
					for i := range(3, -3, -1) {
						sum = sum + i
					}
					return sum
				}`,
					nil,
					int64(3),
				),
			)

			It("Should handle u8 range bounds", func(ctx SpecContext) {
				expectOutput(ctx, "range_u8_only", types.U8(), `{
					sum u8 := 0
					for i := range(u8(5)) {
						sum = sum + i
					}
					return sum
				}`, nil, uint8(10))
			})

			It("Should handle i8 range bounds", func(ctx SpecContext) {
				expectOutput(ctx, "range_i8_only", types.I8(), `{
					sum i8 := 0
					for i := range(i8(1), i8(5)) {
						sum = sum + i
					}
					return sum
				}`, nil, int8(10))
			})

			It("Should handle u16 range bounds", func(ctx SpecContext) {
				expectOutput(ctx, "range_u16_only", types.U16(), `{
					sum u16 := 0
					for i := range(u16(10)) {
						sum = sum + i
					}
					return sum
				}`, nil, uint16(45))
			})

			It("Should handle i16 range bounds", func(ctx SpecContext) {
				expectOutput(ctx, "range_i16_only", types.I16(), `{
					sum i16 := 0
					for i := range(i16(1), i16(6)) {
						sum = sum + i
					}
					return sum
				}`, nil, int16(15))
			})
		})

		Describe("Series iteration", func() {
			It("Should sum elements with single-ident form", func(ctx SpecContext) {
				expectOutput(ctx, "series_sum", types.I32(), `{
					data series i32 := [1, 2, 3, 4, 5]
					sum i32 := 0
					for x := data {
						sum = sum + x
					}
					return sum
				}`, nil, int32(15))
			})

			It(
				"Should compute weighted sum with two-ident form",
				func(ctx SpecContext) {
					expectOutput(ctx, "series_weighted", types.I32(), `{
					data series i32 := [10, 20, 30]
					sum i32 := 0
					for i, x := data {
						sum = sum + x * (i + 1)
					}
					return sum
				}`, nil, int32(140))
				},
			)

			It(
				"Should produce zero iterations for empty series",
				func(ctx SpecContext) {
					expectOutput(ctx, "series_empty", types.I32(), `{
					data series i32 := []
					sum i32 := 99
					for x := data {
						sum = sum + x
					}
					return sum
				}`, nil, int32(99))
				},
			)
		})

		Describe("Break and continue", func() {
			It("Should break on threshold in series iteration", func(ctx SpecContext) {
				expectOutput(ctx, "break_thresh", types.I32(), `{
					data series i32 := [1, 2, 3, 100, 5]
					sum i32 := 0
					for x := data {
						if x > 50 {
							break
						}
						sum = sum + x
					}
					return sum
				}`, nil, int32(6))
			})

			It(
				"Should continue to skip odd indices in range loop",
				func(ctx SpecContext) {
					expectOutput(ctx, "cont_skip", types.I32(), `{
					sum i32 := 0
					for i := range(i32(6)) {
						if i % 2 != 0 {
							continue
						}
						sum = sum + i
					}
					return sum
				}`, nil, int32(6))
				},
			)

			It(
				"Should continue to skip elements in series iteration",
				func(ctx SpecContext) {
					expectOutput(ctx, "cont_series", types.I32(), `{
					data series i32 := [10, -1, 20, -1, 30]
					sum i32 := 0
					for x := data {
						if x < 0 {
							continue
						}
						sum = sum + x
					}
					return sum
				}`, nil, int32(60))
				},
			)

			It(
				"Should continue only the inner loop when nested",
				func(ctx SpecContext) {
					expectOutput(ctx, "cont_nested", types.I64(), `{
					sum i64 := 0
					for i := range(3) {
						for j := range(4) {
							if j == 2 {
								continue
							}
							sum = sum + 1
						}
					}
					return sum
				}`, nil, int64(9))
				},
			)

			It("Should break only the inner loop when nested", func(ctx SpecContext) {
				expectOutput(ctx, "break_inner_only", types.I64(), `{
					sum i64 := 0
					for i := range(3) {
						for j := range(10) {
							if j >= 2 {
								break
							}
							sum = sum + 1
						}
						sum = sum + 100
					}
					return sum
				}`, nil, int64(306))
			})
		})

		Describe("Conditional and infinite", func() {
			It("Should execute while-style countdown", func(ctx SpecContext) {
				expectOutput(ctx, "while_count", types.I32(), `{
					n i32 := 5
					sum i32 := 0
					for n > 0 {
						sum = sum + n
						n = n - 1
					}
					return sum
				}`, nil, int32(15))
			})

			It("Should execute infinite loop with break", func(ctx SpecContext) {
				expectOutput(ctx, "inf_break", types.I32(), `{
					val i32 := 1
					for {
						val = val * 2
						if val > 100 {
							break
						}
					}
					return val
				}`, nil, int32(128))
			})
		})

		Describe("Nested loops", func() {
			It("Should compute matrix iteration count", func(ctx SpecContext) {
				expectOutput(ctx, "nested_count", types.I64(), `{
					count i64 := 0
					for i := range(3) {
						for j := range(4) {
							count = count + 1
						}
					}
					return count
				}`, nil, int64(12))
			})

			It(
				"Should handle inner break with outer running fully",
				func(ctx SpecContext) {
					expectOutput(ctx, "inner_break", types.I64(), `{
					count i64 := 0
					for i := range(3) {
						for j := range(4) {
							if j > 1 {
								break
							}
							count = count + 1
						}
					}
					return count
				}`, nil, int64(6))
				},
			)

			It("Should handle 3-deep nested range loops", func(ctx SpecContext) {
				expectOutput(ctx, "nested_3deep", types.I64(), `{
					count i64 := 0
					for i := range(2) {
						for j := range(3) {
							for k := range(4) {
								count = count + 1
							}
						}
					}
					return count
				}`, nil, int64(24))
			})

			It("Should nest range loop inside series iteration", func(ctx SpecContext) {
				expectOutput(ctx, "series_range_nested", types.I32(), `{
					data series i32 := [10, 20, 30]
					sum i32 := 0
					for x := data {
						for j := range(i32(x / 10)) {
							sum = sum + 1
						}
					}
					return sum
				}`, nil, int32(6))
			})
		})

		Describe("Stateful across calls", func() {
			It("Should re-initialize across resets", func(ctx SpecContext) {
				g := singleFunctionGraph("loop_state", types.I64(), `{
					total i64 $= 0
					for i := range(3) {
						total = total + 1
					}
					return total
				}`)
				h := newHarness(ctx, g, nil)
				DeferCleanup(h.Close)

				n := h.CreateNode(ctx, "loop_state")
				nCtx := node.Context{
					Context:       ctx,
					ReserveStamps: testutil.ReserveStamps(0),
					MarkDone:      func() {},
					MarkChanged:   func(int) {},
				}

				n.Next(nCtx)
				Expect(
					h.Output("loop_state", 0).Unmarshal[int64]()[0],
				).To(Equal(int64(3)))

				n.Reset(node.Context{})
				n.Next(nCtx)
				Expect(
					h.Output("loop_state", 0).Unmarshal[int64]()[0],
				).To(Equal(int64(3)))

				n.Reset(node.Context{})
				n.Next(nCtx)
				Expect(
					h.Output("loop_state", 0).Unmarshal[int64]()[0],
				).To(Equal(int64(3)))
			})
		})
	})
})

// Graph mode has no flow-level variable declarations; function bodies are its
// only variable surface and must match text-mode function semantics.
var _ = Describe("Graph function variable parity", func() {
	It(
		"Should compute a local with a const-expression initializer",
		func(ctx SpecContext) {
			g := singleFunctionGraph("calc", types.I64(), `{
			x := 1 + 2
			return x * 10
		}`)
			h := newHarness(ctx, g, nil)
			DeferCleanup(h.Close)
			h.Execute(ctx, "calc")
			Expect(
				h.Output("calc", 0).Unmarshal[int64]()[0],
			).To(Equal(int64(30)))
		},
	)

	It("Should re-initialize a := local on every activation", func(ctx SpecContext) {
		g := singleFunctionGraph("fresh", types.I64(), `{
			count i64 := 0
			count = count + 1
			return count
		}`)
		h := newHarness(ctx, g, nil)
		DeferCleanup(h.Close)
		n := h.CreateNode(ctx, "fresh")
		for range 3 {
			h.NextChanged(ctx, n, "fresh")
			Expect(
				h.Output("fresh", 0).Unmarshal[int64]()[0],
			).To(Equal(int64(1)))
			n.Reset(node.Context{})
		}
	})

	It("Should return a string local", func(ctx SpecContext) {
		g := singleFunctionGraph("greet", types.String(), `{
			msg := "hello"
			return msg
		}`)
		h := newHarness(ctx, g, nil)
		DeferCleanup(h.Close)
		h.Execute(ctx, "greet")
		Expect(
			h.Output("greet", 0).Unmarshal[string]()[0],
		).To(Equal("hello"))
	})

	It(
		"Should reset a stateful local seeded from a := local on reset",
		func(ctx SpecContext) {
			g := singleFunctionGraph("acc", types.I64(), `{
			x := 1 + 2
			y i64 $= 0
			y = y + x
			return y
		}`)
			h := newHarness(ctx, g, nil)
			DeferCleanup(h.Close)
			n := h.CreateNode(ctx, "acc")
			h.NextChanged(ctx, n, "acc")
			Expect(
				h.Output("acc", 0).Unmarshal[int64]()[0],
			).To(Equal(int64(3)))
			n.Reset(node.Context{})
			h.NextChanged(ctx, n, "acc")
			Expect(
				h.Output("acc", 0).Unmarshal[int64]()[0],
			).To(Equal(int64(3)))
		},
	)

	It("Should reject a body reading an undeclared name", func(ctx SpecContext) {
		g := singleFunctionGraph("bad", types.I64(), `{ return k }`)
		Expect(arc.CompileGraph(ctx, g, NewRoot(nil))).Error().
			To(MatchError(ContainSubstring("undefined")))
	})
})
