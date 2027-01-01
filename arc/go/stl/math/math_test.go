// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package math_test

import (
	"context"
	"math"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/program"
	"github.com/synnaxlabs/arc/runtime/node"
	stlmath "github.com/synnaxlabs/arc/stl/math"
	"github.com/synnaxlabs/arc/stl/testutil"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// nodeConfig encodes nodeType and its window params as graph inputs, so the node
// state carries the values Next reads live.
func nodeConfig(nodeType string, inputs types.Params) msgpack.EncodedJSON {
	cfg := msgpack.EncodedJSON{"type": nodeType}
	for _, p := range inputs {
		cfg[p.Name] = p.Value
	}
	return cfg
}

func makeMathGraph(nodeType string, dt types.Type, inputs types.Params) graph.Graph {
	return graph.Graph{
		Nodes: []graph.Node{
			{Key: "input"},
			{Key: "math"},
		},
		Inputs: map[string]msgpack.EncodedJSON{
			"input": {"type": "input"},
			"math":  nodeConfig(nodeType, inputs),
		},
		Edges: graph.Edges{{
			Source: ir.Handle{Node: "input", Param: ir.DefaultOutputParam},
			Target: ir.Handle{Node: "math", Param: ir.DefaultInputParam},
		}},
		Functions: []ir.Function{{
			Key:     "input",
			Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: dt}},
		}},
	}
}

func makeMathGraphWithReset(
	nodeType string,
	dt, resetDt types.Type,
	inputs types.Params,
) graph.Graph {
	return graph.Graph{
		Nodes: []graph.Node{
			{Key: "input"},
			{Key: "reset_signal"},
			{Key: "math"},
		},
		Inputs: map[string]msgpack.EncodedJSON{
			"input":        {"type": "input"},
			"reset_signal": {"type": "reset_signal"},
			"math":         nodeConfig(nodeType, inputs),
		},
		Edges: graph.Edges{
			{
				Source: ir.Handle{Node: "input", Param: ir.DefaultOutputParam},
				Target: ir.Handle{Node: "math", Param: ir.DefaultInputParam},
			},
			{
				Source: ir.Handle{Node: "reset_signal", Param: ir.DefaultOutputParam},
				Target: ir.Handle{Node: "math", Param: "reset"},
			},
		},
		Functions: []ir.Function{
			{
				Key:     "input",
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: dt}},
			},
			{
				Key:     "reset_signal",
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: resetDt}},
			},
		},
	}
}

type mathSetup struct {
	state     *node.ProgramState
	inputNode *node.State
	n         node.Node
}

func openMath(
	ctx SpecContext,
	nodeType string,
	dt types.Type,
	inputs types.Params,
	opts ...stlmath.Option,
) mathSetup {
	GinkgoHelper()
	g := makeMathGraph(nodeType, dt, inputs)
	analyzed, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
	Expect(diagnostics).To(HaveNoDiagnostics())
	s := MustSucceed(node.New(analyzed))
	inputNode := s.Node("input")
	m := MustSucceed(stlmath.NewHost(ctx, nil, opts...))
	n := MustSucceed(m.Create(node.Config{
		Node:    ir.Node{Key: "math", Type: nodeType, Inputs: inputs},
		State:   s.Node("math"),
		Program: program.Program{IR: analyzed},
	}))
	return mathSetup{state: s, inputNode: inputNode, n: n}
}

func openMathWithReset(
	ctx SpecContext,
	nodeType string,
	dt types.Type,
	inputs types.Params,
	opts ...stlmath.Option,
) mathSetup {
	GinkgoHelper()
	g := makeMathGraphWithReset(nodeType, dt, types.Bool(), inputs)
	analyzed, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
	Expect(diagnostics).To(HaveNoDiagnostics())
	s := MustSucceed(node.New(analyzed))
	inputNode := s.Node("input")
	m := MustSucceed(stlmath.NewHost(ctx, nil, opts...))
	n := MustSucceed(m.Create(node.Config{
		Node:    ir.Node{Key: "math", Type: nodeType, Inputs: inputs},
		State:   s.Node("math"),
		Program: program.Program{IR: analyzed},
	}))
	return mathSetup{state: s, inputNode: inputNode, n: n}
}

// openMathWithVar opens nodeType with param bound to variable node w, the way the text
// compiler binds a computed input. w holds no value until a spec writes one.
func openMathWithVar(
	ctx SpecContext,
	nodeType, param string,
	paramType types.Type,
) (mathSetup, *node.State) {
	GinkgoHelper()
	g := makeMathGraph(nodeType, types.F64(), nil)
	analyzed, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
	Expect(diagnostics).To(HaveNoDiagnostics())
	analyzed.Nodes = append(analyzed.Nodes, ir.Node{
		Key:     "w",
		Type:    "variable",
		Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: paramType}},
	})
	var mathNode ir.Node
	for i := range analyzed.Nodes {
		if n := &analyzed.Nodes[i]; n.Key == "math" {
			for j := range n.Inputs {
				if p := &n.Inputs[j]; p.Name == param {
					p.Type = types.VarRef(paramType, "w")
					p.Value = types.Zero(paramType)
				}
			}
			mathNode = *n
		}
	}
	s := MustSucceed(node.New(analyzed))
	host := MustSucceed(stlmath.NewHost(ctx, nil))
	n := MustSucceed(host.Create(node.Config{
		Node:    mathNode,
		State:   s.Node("math"),
		Program: program.Program{IR: analyzed},
	}))
	return mathSetup{state: s, inputNode: s.Node("input"), n: n}, s.Node("w")
}

func nextChanged(ctx SpecContext, n node.Node) set.Set[int] {
	changed := make(set.Set[int])
	n.Next(node.Context{Context: ctx, MarkChanged: func(i int) { changed.Add(i) }})
	return changed
}

// wake is how one pass of a node asked to run again. timed is true when it set a
// deadline.
type wake struct {
	woke     bool
	timed    bool
	deadline telem.TimeSpan
}

// nextWake runs n once at elapsed and reports how it asked to run again.
func nextWake(ctx SpecContext, n node.Node, elapsed telem.TimeSpan) wake {
	var w wake
	n.Next(node.Context{
		Context:         ctx,
		Elapsed:         elapsed,
		MarkChanged:     func(int) {},
		MarkSelfChanged: func() { w.woke = true },
		SetDeadline:     func(d telem.TimeSpan) { w.timed, w.deadline = true, d },
	})
	return w
}

func expectOutput[T telem.NumericSample](s *node.ProgramState, values ...T) {
	GinkgoHelper()
	result := *s.Node("math").Output(0)
	Expect(result.Len()).To(Equal(int64(len(values))))
	vals := result.Unmarshal[T]()
	for i, v := range values {
		Expect(vals[i]).To(BeNumerically("~", v, 0.01))
	}
}

func expectOutputTime(s *node.ProgramState, timestamps ...telem.TimeStamp) {
	GinkgoHelper()
	result := *s.Node("math").OutputTime(0)
	Expect(result.Len()).To(Equal(int64(len(timestamps))))
	vals := result.Unmarshal[telem.TimeStamp]()
	for i, ts := range timestamps {
		Expect(vals[i]).To(Equal(ts))
	}
}

var _ = Describe("Math", func() {
	Describe("pow", func() {
		var rt *testutil.Runtime

		BeforeEach(func(ctx SpecContext) {
			rt = testutil.NewRuntime(ctx)
			MustSucceed(stlmath.NewHost(ctx, rt.Underlying()))
			rt.Passthrough(ctx, "math")
		})

		AfterEach(func(ctx SpecContext) {
			Expect(rt.Close(ctx)).To(Succeed())
		})

		It("Should compute i32 power", func(ctx SpecContext) {
			res := rt.Call(ctx, "math", "pow_i32", testutil.U32(3), testutil.U32(2))
			Expect(testutil.AsU32(res[0])).To(Equal(uint32(9)))
			res = rt.Call(ctx, "math", "pow_i32", testutil.U32(2), testutil.U32(10))
			Expect(testutil.AsU32(res[0])).To(Equal(uint32(1024)))
		})

		It("Should compute i32 power with negative base", func(ctx SpecContext) {
			var negThree int32 = -3
			res := rt.Call(
				ctx,
				"math",
				"pow_i32",
				testutil.I32(negThree),
				testutil.U32(2),
			)
			Expect(testutil.AsU32(res[0])).To(Equal(uint32(9)))
			var negTwo int32 = -2
			var expected int32 = -8
			res = rt.Call(ctx, "math", "pow_i32", testutil.I32(negTwo), testutil.U32(3))
			Expect(testutil.AsU32(res[0])).To(Equal(uint32(expected)))
		})

		It("Should compute u64 power", func(ctx SpecContext) {
			res := rt.Call(ctx, "math", "pow_u64", testutil.U64(2), testutil.U64(10))
			Expect(testutil.AsU64(res[0])).To(Equal(uint64(1024)))
		})

		It("Should compute f32 power", func(ctx SpecContext) {
			res := rt.Call(ctx, "math", "pow_f32", testutil.F32(2.0), testutil.F32(3.0))
			Expect(testutil.AsF32(res[0])).To(BeNumerically("~", 8.0, 0.001))
		})

		It("Should compute f64 power", func(ctx SpecContext) {
			res := rt.Call(ctx, "math", "pow_f64", testutil.F64(2.0), testutil.F64(0.5))
			Expect(testutil.AsF64(res[0])).To(BeNumerically("~", 1.41421356, 0.0001))
		})

		DescribeTable("Should compute a float remainder", func(
			ctx SpecContext,
			a, b, expected float64,
		) {
			match := Equal(expected)
			if math.IsNaN(expected) {
				match = Satisfy(math.IsNaN)
			}
			res := rt.Call(ctx, "math", "mod_f64", testutil.F64(a), testutil.F64(b))
			Expect(testutil.AsF64(res[0])).To(match)
			res = rt.Call(
				ctx, "math", "mod_f32",
				testutil.F32(float32(a)), testutil.F32(float32(b)),
			)
			Expect(float64(testutil.AsF32(res[0]))).To(match)
		},
			Entry("of positive values", 5.5, 2.0, 1.5),
			Entry("with the sign of a negative dividend", -5.5, 2.0, -1.5),
			Entry("with the sign of a positive dividend", 5.5, -2.0, 1.5),
			Entry("by zero", 5.5, 0.0, math.NaN()),
			Entry("by infinity", 5.5, math.Inf(1), 5.5),
			Entry("of infinity", math.Inf(1), 2.0, math.NaN()),
		)

		It("Should truncate negative integer exponents to zero", func(ctx SpecContext) {
			negOne := int32(-1)
			res := rt.Call(
				ctx,
				"math",
				"pow_i32",
				testutil.U32(2),
				testutil.I32(negOne),
			)
			Expect(testutil.AsU32(res[0])).To(Equal(uint32(0)))
		})

		DescribeTable(
			"Should truncate a negative integer exponent",
			func(ctx SpecContext, fn string, base, exp, expected int64) {
				args := []uint64{testutil.I64(base), testutil.I64(exp)}
				if fn != "pow_i64" {
					args = []uint64{
						testutil.I32(int32(base)),
						testutil.I32(int32(exp)),
					}
				}
				res := rt.Call(ctx, "math", fn, args...)
				if fn == "pow_i64" {
					Expect(int64(res[0])).To(Equal(expected))
				} else {
					Expect(int32(testutil.AsU32(res[0]))).To(Equal(int32(expected)))
				}
			},
			Entry("i32 3^-1", "pow_i32", int64(3), int64(-1), int64(0)),
			Entry("i32 -3^-2", "pow_i32", int64(-3), int64(-2), int64(0)),
			Entry("i32 1^-5", "pow_i32", int64(1), int64(-5), int64(1)),
			Entry("i32 -1^-3", "pow_i32", int64(-1), int64(-3), int64(-1)),
			Entry("i32 -1^-2", "pow_i32", int64(-1), int64(-2), int64(1)),
			Entry("i32 0^-1", "pow_i32", int64(0), int64(-1), int64(0)),
			Entry("i16 3^-1", "pow_i16", int64(3), int64(-1), int64(0)),
			Entry("i8 5^-1", "pow_i8", int64(5), int64(-1), int64(0)),
			Entry("i64 3^-1", "pow_i64", int64(3), int64(-1), int64(0)),
			Entry("i64 -1^-3", "pow_i64", int64(-1), int64(-3), int64(-1)),
			Entry("i64 0^-1", "pow_i64", int64(0), int64(-1), int64(0)),
		)

		It(
			"Should wrap a u64 power with an exponent above the i64 range",
			func(ctx SpecContext) {
				res := rt.Call(
					ctx,
					"math",
					"pow_u64",
					testutil.U64(3),
					testutil.U64(1<<63),
				)
				Expect(testutil.AsU64(res[0])).To(Equal(uint64(1)))
			},
		)

		It("Should compute f64 negative exponents", func(ctx SpecContext) {
			res := rt.Call(
				ctx,
				"math",
				"pow_f64",
				testutil.F64(2.0),
				testutil.F64(-1.0),
			)
			Expect(testutil.AsF64(res[0])).To(BeNumerically("~", 0.5, 0.0001))
		})

		It("Should compute f32 negative exponents", func(ctx SpecContext) {
			res := rt.Call(
				ctx,
				"math",
				"pow_f32",
				testutil.F32(4.0),
				testutil.F32(-0.5),
			)
			Expect(testutil.AsF32(res[0])).To(BeNumerically("~", 0.5, 0.001))
		})

		It("Should compute f64 with negative base", func(ctx SpecContext) {
			res := rt.Call(
				ctx,
				"math",
				"pow_f64",
				testutil.F64(-3.0),
				testutil.F64(2.0),
			)
			Expect(testutil.AsF64(res[0])).To(BeNumerically("~", 9.0, 0.0001))
			res = rt.Call(ctx, "math", "pow_f64", testutil.F64(-2.0), testutil.F64(3.0))
			Expect(testutil.AsF64(res[0])).To(BeNumerically("~", -8.0, 0.0001))
			res = rt.Call(
				ctx,
				"math",
				"pow_f64",
				testutil.F64(-2.0),
				testutil.F64(-1.0),
			)
			Expect(testutil.AsF64(res[0])).To(BeNumerically("~", -0.5, 0.0001))
		})

		It("Should compute f32 with negative base", func(ctx SpecContext) {
			res := rt.Call(
				ctx,
				"math",
				"pow_f32",
				testutil.F32(-3.0),
				testutil.F32(2.0),
			)
			Expect(testutil.AsF32(res[0])).To(BeNumerically("~", 9.0, 0.001))
			res = rt.Call(ctx, "math", "pow_f32", testutil.F32(-2.0), testutil.F32(3.0))
			Expect(testutil.AsF32(res[0])).To(BeNumerically("~", -8.0, 0.001))
		})
	})

	Describe("arithmetic WASM", func() {
		var rt *testutil.Runtime

		BeforeEach(func(ctx SpecContext) {
			rt = testutil.NewRuntime(ctx)
			MustSucceed(stlmath.NewHost(ctx, rt.Underlying()))
			rt.Passthrough(ctx, "math")
		})

		AfterEach(func(ctx SpecContext) {
			Expect(rt.Close(ctx)).To(Succeed())
		})

		It("Should negate i32 values", func(ctx SpecContext) {
			var negFive int32 = -5
			res := rt.Call(ctx, "math", "neg_i32", testutil.I32(5))
			Expect(testutil.AsU32(res[0])).To(Equal(uint32(negFive)))
		})
		It("Should negate f64 values", func(ctx SpecContext) {
			res := rt.Call(ctx, "math", "neg_f64", testutil.F64(3.5))
			Expect(testutil.AsF64(res[0])).To(BeNumerically("~", -3.5, 0.001))
		})
		It("Should negate i8 values", func(ctx SpecContext) {
			var negThree int32 = -3
			res := rt.Call(ctx, "math", "neg_i8", testutil.I32(3))
			Expect(testutil.AsU32(res[0])).To(Equal(uint32(negThree)))
		})
		It("Should negate i64 values", func(ctx SpecContext) {
			res := rt.Call(ctx, "math", "neg_i64", testutil.U64(42))
			var expected int64 = -42
			Expect(testutil.AsU64(res[0])).To(Equal(uint64(expected)))
		})
		It("Should negate f32 values", func(ctx SpecContext) {
			res := rt.Call(ctx, "math", "neg_f32", testutil.F32(3.5))
			Expect(testutil.AsF32(res[0])).To(BeNumerically("~", -3.5, 0.001))
		})
	})

	Describe("Symbols", func() {
		var root *symbol.Symbol
		BeforeEach(func() { root = symbol.NewRoot(nil, stlmath.NewSymbols()) })
		math := func(ctx context.Context, member string) *symbol.Symbol {
			GinkgoHelper()
			mod := MustSucceed(root.Resolve(ctx, "math", symbol.IncludeInternal))
			return MustSucceed(mod.Resolve(ctx, member, symbol.IncludeInternal))
		}
		It("Should expose bare avg symbol (deprecated)", func(ctx SpecContext) {
			sym := MustSucceed(root.Resolve(ctx, "avg", symbol.IncludeInternal))
			Expect(sym.Name).To(Equal("avg"))
			Expect(sym.Kind).To(Equal(symbol.KindFunction))
			Expect(sym.Deprecated).ToNot(BeNil())
		})
		It("Should expose qualified math.avg symbol", func(ctx SpecContext) {
			sym := math(ctx, "avg")
			Expect(sym.Name).To(Equal("avg"))
			Expect(sym.Kind).To(Equal(symbol.KindFunction))
		})
		It("Should expose qualified math.min symbol", func(ctx SpecContext) {
			Expect(math(ctx, "min").Name).To(Equal("min"))
		})
		It("Should expose qualified math.max symbol", func(ctx SpecContext) {
			Expect(math(ctx, "max").Name).To(Equal("max"))
		})
		It("Should expose qualified math.derivative symbol", func(ctx SpecContext) {
			Expect(math(ctx, "derivative").Name).To(Equal("derivative"))
		})
		It("Should expose math.pow symbol as internal", func(ctx SpecContext) {
			sym := math(ctx, "pow")
			Expect(sym.Name).To(Equal("pow"))
			Expect(sym.Internal).To(BeTrue())
		})
		It("Should expose math.abs as a WASM function", func(ctx SpecContext) {
			sym := math(ctx, "abs")
			Expect(sym.Name).To(Equal("abs"))
			Expect(sym.Exec).To(Equal(symbol.ExecWASM))
			Expect(sym.Internal).To(BeFalse())
		})
	})

	Describe("Factory", func() {
		It(
			"Should create node for math.avg via CompoundFactory",
			func(ctx SpecContext) {
				g := makeMathGraph("avg", types.F64(), nil)
				analyzed, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
				Expect(diagnostics).To(HaveNoDiagnostics())
				s := MustSucceed(node.New(analyzed))
				m := MustSucceed(stlmath.NewHost(ctx, nil))
				compound := node.CompoundFactory{m}
				cfg := node.Config{
					Node:    ir.Node{Key: "math", Type: "math.avg"},
					State:   s.Node("math"),
					Program: program.Program{IR: analyzed},
				}
				n := MustSucceed(compound.Create(cfg))
				Expect(n).ToNot(BeNil())
			},
		)
		It(
			"Should create node for the deprecated bare avg via CompoundFactory",
			func(ctx SpecContext) {
				g := makeMathGraph("avg", types.F64(), nil)
				analyzed, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
				Expect(diagnostics).To(HaveNoDiagnostics())
				s := MustSucceed(node.New(analyzed))
				m := MustSucceed(stlmath.NewHost(ctx, nil))
				compound := node.CompoundFactory{m}
				cfg := node.Config{
					Node:    ir.Node{Key: "math", Type: "avg"},
					State:   s.Node("math"),
					Program: program.Program{IR: analyzed},
				}
				n := MustSucceed(compound.Create(cfg))
				Expect(n).ToNot(BeNil())
			},
		)
		It(
			"Should create node for math.derivative via CompoundFactory",
			func(ctx SpecContext) {
				g := makeMathGraph("derivative", types.F64(), nil)
				analyzed, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
				Expect(diagnostics).To(HaveNoDiagnostics())
				s := MustSucceed(node.New(analyzed))
				m := MustSucceed(stlmath.NewHost(ctx, nil))
				compound := node.CompoundFactory{m}
				cfg := node.Config{
					Node:  ir.Node{Key: "math", Type: "math.derivative"},
					State: s.Node("math"),
				}
				n := MustSucceed(compound.Create(cfg))
				Expect(n).ToNot(BeNil())
			},
		)
	})
})

var _ = Describe("Avg", func() {
	It("Should compute the average of a single batch", func(ctx SpecContext) {
		s := openMath(ctx, "avg", types.F64(), nil)
		*s.inputNode.Output(0) = telem.NewSeriesV(10.0, 20.0, 30.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2, 3)
		s.inputNode.MarkFresh(0)
		changed := nextChanged(ctx, s.n)
		Expect(changed.Contains(0)).To(BeTrue())
		expectOutput(s.state, 20.0)
		expectOutputTime(s.state, 3*telem.SecondTS)
	})

	It("Should accumulate a weighted average across batches", func(ctx SpecContext) {
		s := openMath(ctx, "avg", types.F64(), nil)
		*s.inputNode.Output(0) = telem.NewSeriesV(10.0, 20.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		*s.inputNode.Output(0) = telem.NewSeriesV(40.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(3)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutput(s.state, 23.333)
		expectOutputTime(s.state, 3*telem.SecondTS)
	})

	It("Should average epoch-scale timestamps without overflow", func(ctx SpecContext) {
		s := openMath(ctx, "avg", types.TimeStamp(), nil)
		base := telem.TimeStamp(1_800_000_000) * telem.SecondTS
		*s.inputNode.Output(0) = telem.NewSeriesV(
			base, base+2, base+4, base+6, base+8, base+10,
		)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6)
		s.inputNode.MarkFresh(0)
		Expect(nextChanged(ctx, s.n).Contains(0)).To(BeTrue())
		Expect(*s.state.Node("math").Output(0)).To(
			MatchSeries(telem.NewSeriesV(base + 5)),
		)
		*s.inputNode.Output(0) = telem.NewSeriesV(base+12, base+14, base+16)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(7, 8, 9)
		s.inputNode.MarkFresh(0)
		Expect(nextChanged(ctx, s.n).Contains(0)).To(BeTrue())
		Expect(*s.state.Node("math").Output(0)).To(
			MatchSeries(telem.NewSeriesV(base + 8)),
		)
	})

	It("Should reset after count threshold", func(ctx SpecContext) {
		s := openMath(ctx, "avg", types.F64(), types.Params{
			{Name: "count", Type: types.I64(), Value: int64(3)},
		})
		*s.inputNode.Output(0) = telem.NewSeriesV(10.0, 20.0, 30.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2, 3)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutput(s.state, 20.0)
		expectOutputTime(s.state, 3*telem.SecondTS)

		*s.inputNode.Output(0) = telem.NewSeriesV(40.0, 50.0, 60.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(4, 5, 6)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutput(s.state, 50.0)
		expectOutputTime(s.state, 6*telem.SecondTS)
	})

	DescribeTable(
		"Should start a window inside a series that crosses its end",
		func(ctx SpecContext, op string, values []float64, want float64) {
			s := openMath(ctx, op, types.F64(), types.Params{
				{Name: "duration", Type: types.TimeSpan(), Value: 5 * telem.Second},
			})
			*s.inputNode.Output(0) = telem.NewSeriesV(values...)
			*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2, 7)
			s.inputNode.MarkFresh(0)
			nextChanged(ctx, s.n)
			expectOutput(s.state, want)
			expectOutputTime(s.state, 7*telem.SecondTS)
		},
		Entry("avg", "avg", []float64{10, 20, 30}, 30.0),
		Entry("min", "min", []float64{10, 20, 30}, 30.0),
		Entry("max", "max", []float64{30, 20, 10}, 10.0),
	)

	It("Should reset after duration threshold", func(ctx SpecContext) {
		s := openMath(ctx, "avg", types.F64(), types.Params{
			{Name: "duration", Type: types.TimeSpan(), Value: 5 * telem.Second},
		})
		*s.inputNode.Output(0) = telem.NewSeriesV(10.0, 20.0, 30.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2, 3)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutput(s.state, 20.0)
		expectOutputTime(s.state, 3*telem.SecondTS)

		*s.inputNode.Output(0) = telem.NewSeriesV(100.0, 200.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(6, 7)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutput(s.state, 150.0)
		expectOutputTime(s.state, 7*telem.SecondTS)
	})

	Describe("Absolute windows", func() {
		fiveSeconds := types.Params{
			{Name: "duration", Type: types.TimeSpan(), Value: 5 * telem.Second},
		}
		push := func(s mathSetup, vs []float64, seconds ...telem.TimeStamp) {
			*s.inputNode.Output(0) = telem.NewSeriesV(vs...)
			*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(seconds...)
			s.inputNode.MarkFresh(0)
		}

		It(
			"Should start a window at a multiple of its duration",
			func(ctx SpecContext) {
				s := openMath(
					ctx,
					"avg",
					types.F64(),
					fiveSeconds,
					stlmath.WithSampleTime(),
				)
				push(s, []float64{10, 20}, 3, 4)
				nextChanged(ctx, s.n)
				expectOutput(s.state, 15.0)
				push(s, []float64{100, 200}, 5, 6)
				nextChanged(ctx, s.n)
				expectOutput(s.state, 150.0)
				expectOutputTime(s.state, 6*telem.SecondTS)
			},
		)

		// emitted is the value and stamp that one pass of a math node emits.
		type emitted struct {
			value float64
			stamp telem.TimeStamp
		}
		// drain runs the node until it stops waking itself, and returns what each pass
		// emitted.
		drain := func(ctx SpecContext, s mathSetup) []emitted {
			GinkgoHelper()
			var out []emitted
			for woke, passes := true, 0; woke; passes++ {
				Expect(passes).To(BeNumerically("<", 16))
				changed := false
				woke = false
				s.n.Next(node.Context{
					Context:         ctx,
					MarkChanged:     func(int) { changed = true },
					MarkSelfChanged: func() { woke = true },
					SetDeadline:     func(telem.TimeSpan) {},
				})
				if changed {
					m := s.state.Node("math")
					out = append(out, emitted{
						value: m.Output(0).ValueAt[float64](0),
						stamp: m.OutputTime(0).ValueAt[telem.TimeStamp](0),
					})
				}
			}
			return out
		}

		DescribeTable(
			"Should give the last value of each window that one series spans, as one "+
				"series for each sample gives it",
			func(ctx SpecContext, nodeType string, last []float64) {
				values := []float64{4, 8, 1, 9, 5, 3}
				seconds := []telem.TimeStamp{1, 2, 6, 7, 11, 12}
				whole := openMath(
					ctx,
					nodeType,
					types.F64(),
					fiveSeconds,
					stlmath.WithSampleTime(),
				)
				// NewSeriesSecondsTSV scales its argument in place.
				push(whole, values, slices.Clone(seconds)...)
				windows := drain(ctx, whole)
				Expect(windows).To(Equal([]emitted{
					{value: last[0], stamp: 2 * telem.SecondTS},
					{value: last[1], stamp: 7 * telem.SecondTS},
					{value: last[2], stamp: 12 * telem.SecondTS},
				}))
				split := openMath(
					ctx,
					nodeType,
					types.F64(),
					fiveSeconds,
					stlmath.WithSampleTime(),
				)
				samples := make([]emitted, 0, len(values))
				for i := range values {
					push(split, values[i:i+1], seconds[i])
					samples = append(samples, drain(ctx, split)...)
				}
				Expect(samples).To(HaveLen(len(values)))
				Expect(windows).To(Equal([]emitted{samples[1], samples[3], samples[5]}))
			},
			Entry("avg", "avg", []float64{6, 5, 4}),
			Entry("min", "min", []float64{4, 1, 3}),
			Entry("max", "max", []float64{8, 9, 5}),
		)

		It(
			"Should wake on a timer that fires at once while window values remain, "+
				"and emit each with no new input",
			func(ctx SpecContext) {
				s := openMath(
					ctx,
					"max",
					types.F64(),
					fiveSeconds,
					stlmath.WithSampleTime(),
				)
				push(s, []float64{4, 8, 1, 9, 5, 3}, 1, 2, 6, 7, 11, 12)
				const elapsed = 3 * telem.Second
				first := nextWake(ctx, s.n, elapsed)
				Expect(first.woke).To(BeTrue())
				Expect(first.timed).To(BeTrue())
				Expect(first.deadline).To(BeNumerically("<=", elapsed))
				expectOutput(s.state, 8.0)
				second := nextWake(ctx, s.n, elapsed)
				Expect(second.timed).To(BeTrue())
				expectOutput(s.state, 9.0)
				Expect(nextWake(ctx, s.n, elapsed)).To(Equal(wake{}))
				expectOutput(s.state, 5.0)
			},
		)

		It(
			"Should keep the tail of a window that a series crosses, with the bounds "+
				"of each window's last sample",
			func(ctx SpecContext) {
				s := openMath(
					ctx,
					"avg",
					types.F64(),
					fiveSeconds,
					stlmath.WithSampleTime(),
				)
				push(s, []float64{10}, 1)
				Expect(drain(ctx, s)).To(Equal([]emitted{
					{value: 10, stamp: telem.SecondTS},
				}))
				push(s, []float64{20, 100}, 3, 6)
				s.inputNode.Output(0).Alignment = telem.NewAlignment(2, 40)
				m := s.state.Node("math")
				Expect(nextWake(ctx, s.n, 0).woke).To(BeTrue())
				expectOutput(s.state, 15.0)
				expectOutputTime(s.state, 3*telem.SecondTS)
				Expect(m.Output(0).Alignment).To(Equal(telem.NewAlignment(2, 40)))
				Expect(m.Output(0).TimeRange).To(Equal(
					(3 * telem.SecondTS).SpanRange(1),
				))
				Expect(nextWake(ctx, s.n, 0).woke).To(BeFalse())
				expectOutput(s.state, 100.0)
				expectOutputTime(s.state, 6*telem.SecondTS)
				Expect(m.Output(0).Alignment).To(Equal(telem.NewAlignment(2, 41)))
				Expect(m.OutputTime(0).TimeRange).To(Equal(
					(6 * telem.SecondTS).SpanRange(1),
				))
			},
		)

		It(
			"Should restart a window's value on a reset, and emit nothing for a reset "+
				"with no new sample",
			func(ctx SpecContext) {
				s := openMathWithReset(
					ctx,
					"avg",
					types.F64(),
					fiveSeconds,
					stlmath.WithSampleTime(),
				)
				reset := s.state.Node("reset_signal")
				signal := func(second telem.TimeStamp) {
					*reset.Output(0) = telem.NewSeriesV(true)
					*reset.OutputTime(0) = telem.NewSeriesSecondsTSV(second)
					reset.MarkFresh(0)
				}
				push(s, []float64{10, 20}, 1, 2)
				Expect(drain(ctx, s)).To(Equal([]emitted{
					{value: 15, stamp: 2 * telem.SecondTS},
				}))
				push(s, []float64{30}, 3)
				signal(3)
				Expect(drain(ctx, s)).To(Equal([]emitted{
					{value: 30, stamp: 3 * telem.SecondTS},
				}))
				signal(4)
				Expect(drain(ctx, s)).To(BeEmpty())
				push(s, []float64{40}, 4)
				Expect(drain(ctx, s)).To(Equal([]emitted{
					{value: 40, stamp: 4 * telem.SecondTS},
				}))
			},
		)

		It(
			"Should apply a reset at the first sample at or after its stamp",
			func(ctx SpecContext) {
				s := openMathWithReset(
					ctx,
					"avg",
					types.F64(),
					fiveSeconds,
					stlmath.WithSampleTime(),
				)
				reset := s.state.Node("reset_signal")
				*reset.Output(0) = telem.NewSeriesV(true)
				*reset.OutputTime(0) = telem.NewSeriesSecondsTSV(3)
				reset.MarkFresh(0)
				push(s, []float64{10, 30}, 1, 3)
				Expect(drain(ctx, s)).To(Equal([]emitted{
					{value: 10, stamp: 1 * telem.SecondTS},
					{value: 30, stamp: 3 * telem.SecondTS},
				}))
			},
		)

		It(
			"Should hold a reset until a sample at or after its stamp",
			func(ctx SpecContext) {
				s := openMathWithReset(
					ctx,
					"avg",
					types.F64(),
					fiveSeconds,
					stlmath.WithSampleTime(),
				)
				reset := s.state.Node("reset_signal")
				*reset.Output(0) = telem.NewSeriesV(true)
				*reset.OutputTime(0) = telem.NewSeriesSecondsTSV(4)
				reset.MarkFresh(0)
				push(s, []float64{10, 20}, 1, 2)
				Expect(drain(ctx, s)).To(Equal([]emitted{
					{value: 15, stamp: 2 * telem.SecondTS},
				}))
				push(s, []float64{30}, 4)
				Expect(drain(ctx, s)).To(Equal([]emitted{
					{value: 30, stamp: 4 * telem.SecondTS},
				}))
			},
		)

		It(
			"Should apply a reset that arrives after a sample past its stamp at the "+
				"next sample",
			func(ctx SpecContext) {
				s := openMathWithReset(
					ctx,
					"avg",
					types.F64(),
					fiveSeconds,
					stlmath.WithSampleTime(),
				)
				push(s, []float64{10, 20, 30}, 1, 2, 3)
				Expect(drain(ctx, s)).To(Equal([]emitted{
					{value: 20, stamp: 3 * telem.SecondTS},
				}))
				reset := s.state.Node("reset_signal")
				*reset.Output(0) = telem.NewSeriesV(true)
				*reset.OutputTime(0) = telem.NewSeriesSecondsTSV(2)
				reset.MarkFresh(0)
				push(s, []float64{40}, 4)
				Expect(drain(ctx, s)).To(Equal([]emitted{
					{value: 40, stamp: 4 * telem.SecondTS},
				}))
			},
		)

		It(
			"Should not restart a window that started after the stamp of a reset that "+
				"arrives after it",
			func(ctx SpecContext) {
				s := openMathWithReset(
					ctx,
					"avg",
					types.F64(),
					fiveSeconds,
					stlmath.WithSampleTime(),
				)
				push(s, []float64{10, 20, 30}, 1, 2, 6)
				Expect(drain(ctx, s)).To(Equal([]emitted{
					{value: 15, stamp: 2 * telem.SecondTS},
					{value: 30, stamp: 6 * telem.SecondTS},
				}))
				reset := s.state.Node("reset_signal")
				*reset.Output(0) = telem.NewSeriesV(true)
				*reset.OutputTime(0) = telem.NewSeriesSecondsTSV(2)
				reset.MarkFresh(0)
				push(s, []float64{40}, 7)
				Expect(drain(ctx, s)).To(Equal([]emitted{
					{value: 35, stamp: 7 * telem.SecondTS},
				}))
			},
		)

		DescribeTable(
			"Should apply each of several resets at its own stamp inside one series",
			func(ctx SpecContext, op string, values, want []float64) {
				s := openMathWithReset(
					ctx,
					op,
					types.F64(),
					fiveSeconds,
					stlmath.WithSampleTime(),
				)
				reset := s.state.Node("reset_signal")
				*reset.Output(0) = telem.NewSeriesV(true, true)
				*reset.OutputTime(0) = telem.NewSeriesSecondsTSV(2, 4)
				reset.MarkFresh(0)
				push(s, values, 1, 2, 3, 4)
				Expect(drain(ctx, s)).To(Equal([]emitted{
					{value: want[0], stamp: 1 * telem.SecondTS},
					{value: want[1], stamp: 3 * telem.SecondTS},
					{value: want[2], stamp: 4 * telem.SecondTS},
				}))
			},
			Entry("avg", "avg", []float64{10, 20, 30, 40}, []float64{10, 25, 40}),
			Entry("min", "min", []float64{10, 20, 30, 40}, []float64{10, 20, 40}),
			Entry("max", "max", []float64{40, 30, 20, 10}, []float64{40, 30, 10}),
		)

		It(
			"Should restart a count inside a series that crosses it",
			func(ctx SpecContext) {
				s := openMath(
					ctx,
					"avg",
					types.F64(),
					types.Params{
						{
							Name:  "duration",
							Type:  types.TimeSpan(),
							Value: 5 * telem.Second,
						},
						{Name: "count", Type: types.I64(), Value: int64(2)},
					},
					stlmath.WithSampleTime(),
				)
				push(s, []float64{10, 20, 30}, 1, 2, 3)
				Expect(drain(ctx, s)).To(Equal([]emitted{
					{value: 15, stamp: 2 * telem.SecondTS},
					{value: 30, stamp: 3 * telem.SecondTS},
				}))
			},
		)

		It(
			"Should split a series at a window end when count is the largest i64",
			func(ctx SpecContext) {
				s := openMath(
					ctx,
					"avg",
					types.F64(),
					types.Params{
						{
							Name:  "duration",
							Type:  types.TimeSpan(),
							Value: 5 * telem.Second,
						},
						{
							Name:  "count",
							Type:  types.I64(),
							Value: int64(math.MaxInt64),
						},
					},
					stlmath.WithSampleTime(),
				)
				push(s, []float64{10, 20, 30}, 1, 2, 7)
				Expect(drain(ctx, s)).To(Equal([]emitted{
					{value: 15, stamp: 2 * telem.SecondTS},
					{value: 30, stamp: 7 * telem.SecondTS},
				}))
			},
		)

		It("Should start a window at the first stamp without the option",
			func(ctx SpecContext) {
				s := openMath(ctx, "avg", types.F64(), fiveSeconds)
				push(s, []float64{10, 20}, 3, 4)
				nextChanged(ctx, s.n)
				push(s, []float64{100, 200}, 5, 6)
				nextChanged(ctx, s.n)
				expectOutput(s.state, 82.5)
			},
		)
	})

	It("Should read a variable-bound count on each batch", func(ctx SpecContext) {
		s, w := openMathWithVar(ctx, "avg", "count", types.I64())
		*s.inputNode.Output(0) = telem.NewSeriesV(10.0, 20.0, 30.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2, 3)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutput(s.state, 20.0)

		*w.Output(0) = telem.NewSeriesV[int64](3)
		*s.inputNode.Output(0) = telem.NewSeriesV(40.0, 50.0, 60.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(4, 5, 6)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutput(s.state, 50.0)
	})

	It("Should read a variable-bound duration on each batch", func(ctx SpecContext) {
		s, w := openMathWithVar(ctx, "avg", "duration", types.TimeSpan())
		*s.inputNode.Output(0) = telem.NewSeriesV(10.0, 20.0, 30.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2, 3)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutput(s.state, 20.0)

		*w.Output(0) = telem.NewSeriesV(int64(2 * telem.Second))
		*s.inputNode.Output(0) = telem.NewSeriesV(100.0, 200.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(6, 7)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutput(s.state, 150.0)
	})

	It("Should keep one window for a duration at the maximum", func(ctx SpecContext) {
		s, w := openMathWithVar(ctx, "avg", "duration", types.TimeSpan())
		*w.Output(0) = telem.NewSeriesV(int64(telem.TimeSpanMax))
		*s.inputNode.Output(0) = telem.NewSeriesV(10.0, 20.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutput(s.state, 15.0)
	})

	It("Should reset on signal", func(ctx SpecContext) {
		s := openMathWithReset(ctx, "avg", types.F64(), nil)
		resetNode := s.state.Node("reset_signal")
		*s.inputNode.Output(0) = telem.NewSeriesV(10.0, 20.0, 30.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2, 3)
		s.inputNode.MarkFresh(0)
		*resetNode.Output(0) = telem.NewSeriesV(false)
		*resetNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1)
		resetNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutput(s.state, 20.0)
		expectOutputTime(s.state, 3*telem.SecondTS)

		*s.inputNode.Output(0) = telem.NewSeriesV(100.0, 200.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(4, 5)
		s.inputNode.MarkFresh(0)
		*resetNode.Output(0) = telem.NewSeriesV(true)
		*resetNode.OutputTime(0) = telem.NewSeriesSecondsTSV(4)
		resetNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutput(s.state, 150.0)
		expectOutputTime(s.state, 5*telem.SecondTS)
	})

	Describe("A reset of a reduction with no window", func() {
		signal := func(s mathSetup, second telem.TimeStamp) {
			resetNode := s.state.Node("reset_signal")
			*resetNode.Output(0) = telem.NewSeriesV(true)
			*resetNode.OutputTime(0) = telem.NewSeriesSecondsTSV(second)
			resetNode.MarkFresh(0)
		}
		send := func(s mathSetup, vs []float64, seconds ...telem.TimeStamp) {
			*s.inputNode.Output(0) = telem.NewSeriesV(vs...)
			*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(seconds...)
			s.inputNode.MarkFresh(0)
		}

		It("Should apply at the first sample at or after its stamp by sample time",
			func(ctx SpecContext) {
				s := openMathWithReset(
					ctx,
					"avg",
					types.F64(),
					nil,
					stlmath.WithSampleTime(),
				)
				send(s, []float64{10, 30}, 1, 3)
				signal(s, 3)
				nextChanged(ctx, s.n)
				expectOutput(s.state, 30.0)
				expectOutputTime(s.state, 3*telem.SecondTS)
			},
		)

		It("Should not fold a sample again on a false reset in an Arc flow",
			func(ctx SpecContext) {
				s := openMathWithReset(ctx, "avg", types.F64(), nil)
				send(s, []float64{10, 20}, 1, 2)
				nextChanged(ctx, s.n)
				expectOutput(s.state, 15.0)
				resetNode := s.state.Node("reset_signal")
				*resetNode.Output(0) = telem.NewSeriesV(false)
				*resetNode.OutputTime(0) = telem.NewSeriesSecondsTSV(3)
				resetNode.MarkFresh(0)
				nextChanged(ctx, s.n)
				expectOutput(s.state, 15.0)
				send(s, []float64{60}, 4)
				nextChanged(ctx, s.n)
				expectOutput(s.state, 30.0)
			},
		)

		It("Should apply on arrival in an Arc flow", func(ctx SpecContext) {
			s := openMathWithReset(ctx, "avg", types.F64(), nil)
			send(s, []float64{10, 30}, 1, 3)
			signal(s, 3)
			nextChanged(ctx, s.n)
			expectOutput(s.state, 20.0)
		})

		It("Should fold nothing for a pass that brings only a reset by sample time",
			func(ctx SpecContext) {
				s := openMathWithReset(
					ctx,
					"avg",
					types.F64(),
					nil,
					stlmath.WithSampleTime(),
				)
				send(s, []float64{10, 20}, 1, 2)
				nextChanged(ctx, s.n)
				expectOutput(s.state, 15.0)
				signal(s, 3)
				Expect(nextChanged(ctx, s.n)).To(BeEmpty())
				send(s, []float64{40}, 4)
				nextChanged(ctx, s.n)
				expectOutput(s.state, 40.0)
			},
		)

		It(
			"Should not restart a reduction that started at the stamp of a reset that "+
				"arrives after it",
			func(ctx SpecContext) {
				s := openMathWithReset(
					ctx,
					"avg",
					types.F64(),
					nil,
					stlmath.WithSampleTime(),
				)
				send(s, []float64{10, 20}, 1, 2)
				nextChanged(ctx, s.n)
				signal(s, 3)
				nextChanged(ctx, s.n)
				send(s, []float64{40}, 4)
				nextChanged(ctx, s.n)
				expectOutput(s.state, 40.0)
				signal(s, 4)
				nextChanged(ctx, s.n)
				send(s, []float64{50}, 5)
				nextChanged(ctx, s.n)
				expectOutput(s.state, 45.0)
			},
		)

		It("Should report an error and drop the oldest reset past the most that wait",
			func(ctx SpecContext) {
				s := openMathWithReset(
					ctx,
					"avg",
					types.F64(),
					nil,
					stlmath.WithSampleTime(),
				)
				send(s, []float64{10}, 1)
				nextChanged(ctx, s.n)
				const most = 1 << 16
				values := make([]bool, most+1)
				stamps := make([]telem.TimeStamp, most+1)
				for i := range values {
					values[i] = true
					stamps[i] = telem.TimeStamp(2+i) * telem.SecondTS
				}
				resetNode := s.state.Node("reset_signal")
				*resetNode.Output(0) = telem.NewSeriesV(values...)
				*resetNode.OutputTime(0) = telem.NewSeriesV(stamps...)
				resetNode.MarkFresh(0)
				var reported []error
				s.n.Next(node.Context{
					Context:     ctx,
					MarkChanged: func(int) {},
					ReportError: func(err error) { reported = append(reported, err) },
				})
				Expect(reported).To(ConsistOf(MatchError(
					"more than 65536 resets wait for an input sample at or after " +
						"their stamps, so the oldest 1 were dropped",
				)))
				send(s, []float64{20}, 2)
				nextChanged(ctx, s.n)
				expectOutput(s.state, 15.0)
			},
		)
	})

	DescribeTable(
		"Should restart a count inside a series that crosses it",
		func(ctx SpecContext, op string, values []float64, want float64) {
			s := openMath(ctx, op, types.F64(), types.Params{
				{Name: "count", Type: types.I64(), Value: int64(2)},
			})
			*s.inputNode.Output(0) = telem.NewSeriesV(values...)
			*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2, 3)
			s.inputNode.MarkFresh(0)
			nextChanged(ctx, s.n)
			expectOutput(s.state, want)
			expectOutputTime(s.state, 3*telem.SecondTS)
		},
		Entry("avg", "avg", []float64{10, 20, 30}, 30.0),
		Entry("min", "min", []float64{10, 20, 30}, 30.0),
		Entry("max", "max", []float64{30, 20, 10}, 10.0),
	)

	It("Should stamp from the data, not a longer reset batch", func(ctx SpecContext) {
		s := openMathWithReset(ctx, "avg", types.F64(), nil)
		resetNode := s.state.Node("reset_signal")
		*s.inputNode.Output(0) = telem.NewSeriesV(10.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
		s.inputNode.MarkFresh(0)
		*resetNode.Output(0) = telem.NewSeriesV(false, false, false)
		*resetNode.OutputTime(0) = telem.NewSeriesSecondsTSV(7, 8, 9)
		resetNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutputTime(s.state, 10*telem.SecondTS)

		*s.inputNode.Output(0) = telem.NewSeriesV(20.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(11)
		s.inputNode.MarkFresh(0)
		*resetNode.Output(0) = telem.NewSeriesV(false, false)
		*resetNode.OutputTime(0) = telem.NewSeriesSecondsTSV(12, 13)
		resetNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutputTime(s.state, 11*telem.SecondTS)
	})

	It("Should not execute on empty input", func(ctx SpecContext) {
		s := openMath(ctx, "avg", types.F64(), nil)
		changed := nextChanged(ctx, s.n)
		Expect(changed.Contains(0)).To(BeFalse())
	})

	It("Should work with int32 type", func(ctx SpecContext) {
		s := openMath(ctx, "avg", types.I32(), nil)
		*s.inputNode.Output(0) = telem.NewSeriesV[int32](10, 20, 30)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2, 3)
		s.inputNode.MarkFresh(0)
		changed := nextChanged(ctx, s.n)
		Expect(changed.Contains(0)).To(BeTrue())
		expectOutput[int32](s.state, 20)
		expectOutputTime(s.state, 3*telem.SecondTS)
	})

	It("Should not drift on a running integer average", func(ctx SpecContext) {
		s := openMath(ctx, "avg", types.I32(), nil)
		for i := range int32(100) {
			*s.inputNode.Output(0) = telem.NewSeriesV(i + 1)
			*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(
				telem.TimeStamp(i) + 1,
			)
			s.inputNode.MarkFresh(0)
			nextChanged(ctx, s.n)
		}
		expectOutput[int32](s.state, 50)
	})

	It("Should clear the running sum after a count reset", func(ctx SpecContext) {
		s := openMath(ctx, "avg", types.I32(), types.Params{
			{Name: "count", Type: types.I64(), Value: int64(2)},
		})
		for i, v := range []int32{1, 2, 10} {
			*s.inputNode.Output(0) = telem.NewSeriesV(v)
			*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(
				telem.TimeStamp(i) + 1,
			)
			s.inputNode.MarkFresh(0)
			nextChanged(ctx, s.n)
		}
		expectOutput[int32](s.state, 10)
	})

	It("Should clear the running sum after a node reset", func(ctx SpecContext) {
		s := openMath(ctx, "avg", types.I32(), nil)
		*s.inputNode.Output(0) = telem.NewSeriesV[int32](1, 2)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)

		s.n.Reset(node.Context{})

		*s.inputNode.Output(0) = telem.NewSeriesV[int32](10)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(3)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutput[int32](s.state, 10)
	})
})

var _ = Describe("Min", func() {
	It("Should compute the minimum of a single batch", func(ctx SpecContext) {
		s := openMath(ctx, "min", types.I32(), nil)
		*s.inputNode.Output(0) = telem.NewSeriesV[int32](50, 10, 70)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2, 3)
		s.inputNode.MarkFresh(0)
		changed := nextChanged(ctx, s.n)
		Expect(changed.Contains(0)).To(BeTrue())
		expectOutput[int32](s.state, 10)
		expectOutputTime(s.state, 3*telem.SecondTS)
	})

	It("Should compute the minimum of a timestamp series", func(ctx SpecContext) {
		s := openMath(ctx, "min", types.TimeStamp(), nil)
		*s.inputNode.Output(0) = telem.NewSeriesSecondsTSV(50, 10, 70)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2, 3)
		s.inputNode.MarkFresh(0)
		Expect(nextChanged(ctx, s.n).Contains(0)).To(BeTrue())
		Expect(*s.state.Node("math").Output(0)).To(
			MatchSeries(telem.NewSeriesSecondsTSV(10)),
		)
	})

	It("Should maintain minimum across batches", func(ctx SpecContext) {
		s := openMath(ctx, "min", types.I32(), nil)
		*s.inputNode.Output(0) = telem.NewSeriesV[int32](50, 30)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)

		*s.inputNode.Output(0) = telem.NewSeriesV[int32](40, 60)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(3, 4)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutput[int32](s.state, 30)
		expectOutputTime(s.state, 4*telem.SecondTS)
	})

	It("Should not update when new batch has larger values", func(ctx SpecContext) {
		s := openMath(ctx, "min", types.F64(), nil)
		*s.inputNode.Output(0) = telem.NewSeriesV(5.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)

		*s.inputNode.Output(0) = telem.NewSeriesV(10.0, 20.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(2, 3)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutput(s.state, 5.0)
		expectOutputTime(s.state, 3*telem.SecondTS)
	})

	It("Should reset after duration threshold", func(ctx SpecContext) {
		s := openMath(ctx, "min", types.I32(), types.Params{
			{Name: "duration", Type: types.TimeSpan(), Value: 5 * telem.Second},
		})
		*s.inputNode.Output(0) = telem.NewSeriesV[int32](50, 10, 70)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2, 3)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutput[int32](s.state, 10)
		expectOutputTime(s.state, 3*telem.SecondTS)

		*s.inputNode.Output(0) = telem.NewSeriesV[int32](80, 40, 60)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(6, 7, 8)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutput[int32](s.state, 40)
		expectOutputTime(s.state, 8*telem.SecondTS)
	})

	It("Should reset after count threshold", func(ctx SpecContext) {
		s := openMath(ctx, "min", types.F64(), types.Params{
			{Name: "count", Type: types.I64(), Value: int64(3)},
		})
		*s.inputNode.Output(0) = telem.NewSeriesV(5.0, 10.0, 15.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2, 3)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutput(s.state, 5.0)
		expectOutputTime(s.state, 3*telem.SecondTS)

		*s.inputNode.Output(0) = telem.NewSeriesV(50.0, 40.0, 30.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(4, 5, 6)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutput(s.state, 30.0)
		expectOutputTime(s.state, 6*telem.SecondTS)
	})

	It("Should reset on signal", func(ctx SpecContext) {
		s := openMathWithReset(ctx, "min", types.I32(), nil)
		resetNode := s.state.Node("reset_signal")
		*s.inputNode.Output(0) = telem.NewSeriesV[int32](50, 10, 70)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2, 3)
		s.inputNode.MarkFresh(0)
		*resetNode.Output(0) = telem.NewSeriesV(false)
		*resetNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1)
		resetNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutput[int32](s.state, 10)
		expectOutputTime(s.state, 3*telem.SecondTS)

		*s.inputNode.Output(0) = telem.NewSeriesV[int32](80, 40, 60)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(4, 5, 6)
		s.inputNode.MarkFresh(0)
		*resetNode.Output(0) = telem.NewSeriesV(true)
		*resetNode.OutputTime(0) = telem.NewSeriesSecondsTSV(4)
		resetNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutput[int32](s.state, 40)
		expectOutputTime(s.state, 6*telem.SecondTS)
	})
})

var _ = Describe("Max", func() {
	It("Should compute the maximum of a single batch", func(ctx SpecContext) {
		s := openMath(ctx, "max", types.F64(), nil)
		*s.inputNode.Output(0) = telem.NewSeriesV(10.0, 50.0, 30.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2, 3)
		s.inputNode.MarkFresh(0)
		changed := nextChanged(ctx, s.n)
		Expect(changed.Contains(0)).To(BeTrue())
		expectOutput(s.state, 50.0)
		expectOutputTime(s.state, 3*telem.SecondTS)
	})

	It("Should compute the maximum of a timestamp series", func(ctx SpecContext) {
		s := openMath(ctx, "max", types.TimeStamp(), nil)
		*s.inputNode.Output(0) = telem.NewSeriesSecondsTSV(50, 70, 10)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2, 3)
		s.inputNode.MarkFresh(0)
		Expect(nextChanged(ctx, s.n).Contains(0)).To(BeTrue())
		Expect(*s.state.Node("math").Output(0)).To(
			MatchSeries(telem.NewSeriesSecondsTSV(70)),
		)
	})

	It("Should maintain maximum across batches", func(ctx SpecContext) {
		s := openMath(ctx, "max", types.F64(), nil)
		*s.inputNode.Output(0) = telem.NewSeriesV(10.0, 50.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)

		*s.inputNode.Output(0) = telem.NewSeriesV(30.0, 20.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(3, 4)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutput(s.state, 50.0)
		expectOutputTime(s.state, 4*telem.SecondTS)
	})

	It("Should update when new batch has larger values", func(ctx SpecContext) {
		s := openMath(ctx, "max", types.F64(), nil)
		*s.inputNode.Output(0) = telem.NewSeriesV(10.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)

		*s.inputNode.Output(0) = telem.NewSeriesV(50.0, 100.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(2, 3)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutput(s.state, 100.0)
		expectOutputTime(s.state, 3*telem.SecondTS)
	})

	It("Should reset after duration threshold", func(ctx SpecContext) {
		s := openMath(ctx, "max", types.F64(), types.Params{
			{Name: "duration", Type: types.TimeSpan(), Value: 5 * telem.Second},
		})
		*s.inputNode.Output(0) = telem.NewSeriesV(10.0, 50.0, 30.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2, 3)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutput(s.state, 50.0)
		expectOutputTime(s.state, 3*telem.SecondTS)

		*s.inputNode.Output(0) = telem.NewSeriesV(5.0, 15.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(6, 7)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutput(s.state, 15.0)
		expectOutputTime(s.state, 7*telem.SecondTS)
	})

	It("Should reset after count threshold", func(ctx SpecContext) {
		s := openMath(ctx, "max", types.I32(), types.Params{
			{Name: "count", Type: types.I64(), Value: int64(2)},
		})
		*s.inputNode.Output(0) = telem.NewSeriesV[int32](10, 50)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutput[int32](s.state, 50)
		expectOutputTime(s.state, 2*telem.SecondTS)

		*s.inputNode.Output(0) = telem.NewSeriesV[int32](5, 15)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(3, 4)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutput[int32](s.state, 15)
		expectOutputTime(s.state, 4*telem.SecondTS)
	})

	It("Should reset on signal", func(ctx SpecContext) {
		s := openMathWithReset(ctx, "max", types.F64(), nil)
		resetNode := s.state.Node("reset_signal")
		*s.inputNode.Output(0) = telem.NewSeriesV(10.0, 50.0, 30.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2, 3)
		s.inputNode.MarkFresh(0)
		*resetNode.Output(0) = telem.NewSeriesV(false)
		*resetNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1)
		resetNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutput(s.state, 50.0)
		expectOutputTime(s.state, 3*telem.SecondTS)

		*s.inputNode.Output(0) = telem.NewSeriesV(25.0, 15.0, 70.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(4, 5, 6)
		s.inputNode.MarkFresh(0)
		*resetNode.Output(0) = telem.NewSeriesV(true)
		*resetNode.OutputTime(0) = telem.NewSeriesSecondsTSV(4)
		resetNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutput(s.state, 70.0)
		expectOutputTime(s.state, 6*telem.SecondTS)
	})

	It("Should work without optional reset signal connected", func(ctx SpecContext) {
		s := openMath(ctx, "max", types.F64(), nil)
		*s.inputNode.Output(0) = telem.NewSeriesV(10.0, 50.0, 30.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2, 3)
		s.inputNode.MarkFresh(0)
		changed := nextChanged(ctx, s.n)
		Expect(changed.Contains(0)).To(BeTrue())
		expectOutput(s.state, 50.0)
		expectOutputTime(s.state, 3*telem.SecondTS)

		*s.inputNode.Output(0) = telem.NewSeriesV(25.0, 80.0, 40.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(4, 5, 6)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutput(s.state, 80.0)
		expectOutputTime(s.state, 6*telem.SecondTS)
	})

	It("Should catch fast reset pulses (1->0 transition)", func(ctx SpecContext) {
		s := openMathWithReset(ctx, "avg", types.I64(), nil)
		resetNode := s.state.Node("reset_signal")

		*s.inputNode.Output(0) = telem.NewSeriesV[int64](10, 20, 30)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2, 3)
		s.inputNode.MarkFresh(0)
		*resetNode.Output(0) = telem.NewSeriesV(false)
		*resetNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1)
		resetNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutput[int64](s.state, 20)
		expectOutputTime(s.state, 3*telem.SecondTS)

		*s.inputNode.Output(0) = telem.NewSeriesV[int64](40, 50, 60)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(4, 5, 6)
		s.inputNode.MarkFresh(0)
		*resetNode.Output(0) = telem.NewSeriesV(true, false)
		*resetNode.OutputTime(0) = telem.NewSeriesSecondsTSV(4, 5)
		resetNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectOutput[int64](s.state, 50)
		expectOutputTime(s.state, 6*telem.SecondTS)
	})
	It("Should reject a non-boolean reset signal", func(ctx SpecContext) {
		g := makeMathGraphWithReset("max", types.I64(), types.U8(), nil)
		_, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
		Expect(diagnostics.Ok()).To(BeFalse())
		Expect(diagnostics.String()).To(ContainSubstring("type mismatch"))
	})
})

var _ = Describe("Alignment", func() {
	It("Should propagate alignment from input to output", func(ctx SpecContext) {
		s := openMath(ctx, "avg", types.F64(), nil)
		inputSeries := telem.NewSeriesV(10.0, 20.0, 30.0)
		inputSeries.Alignment = 250
		inputSeries.TimeRange = telem.TimeRange{
			Start: 100 * telem.SecondTS,
			End:   300 * telem.SecondTS,
		}
		*s.inputNode.Output(0) = inputSeries
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(100, 200, 300)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)

		result := *s.state.Node("math").Output(0)
		Expect(result.Alignment).To(Equal(telem.Alignment(250)))
		Expect(result.TimeRange.Start).To(Equal(100 * telem.SecondTS))
		Expect(result.TimeRange.End).To(Equal(300 * telem.SecondTS))

		resultTime := *s.state.Node("math").OutputTime(0)
		Expect(resultTime.Alignment).To(Equal(telem.Alignment(250)))
	})

	It("Should sum alignments when reset signal is connected", func(ctx SpecContext) {
		s := openMathWithReset(ctx, "avg", types.I64(), nil)
		resetNode := s.state.Node("reset_signal")

		inputSeries := telem.NewSeriesV[int64](10, 20, 30)
		inputSeries.Alignment = 100
		inputSeries.TimeRange = telem.TimeRange{
			Start: 50 * telem.SecondTS,
			End:   150 * telem.SecondTS,
		}
		*s.inputNode.Output(0) = inputSeries
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(50, 100, 150)
		s.inputNode.MarkFresh(0)

		resetSeries := telem.NewSeriesV(false)
		resetSeries.Alignment = 75
		resetSeries.TimeRange = telem.TimeRange{
			Start: 25 * telem.SecondTS,
			End:   175 * telem.SecondTS,
		}
		*resetNode.Output(0) = resetSeries
		*resetNode.OutputTime(0) = telem.NewSeriesSecondsTSV(25)
		resetNode.MarkFresh(0)
		nextChanged(ctx, s.n)

		result := *s.state.Node("math").Output(0)
		Expect(result.Alignment).To(Equal(telem.Alignment(175)))
		Expect(result.TimeRange.Start).To(Equal(25 * telem.SecondTS))
		Expect(result.TimeRange.End).To(Equal(175 * telem.SecondTS))

		resultTime := *s.state.Node("math").OutputTime(0)
		Expect(resultTime.Alignment).To(Equal(telem.Alignment(175)))
	})

	DescribeTable(
		"Should give the bounds of the last input sample by sample time, not the reset's",
		func(ctx SpecContext, inputs types.Params) {
			s := openMathWithReset(
				ctx,
				"avg",
				types.F64(),
				inputs,
				stlmath.WithSampleTime(),
			)
			input := telem.NewSeriesV(10.0, 20.0, 30.0)
			input.Alignment = telem.NewAlignment(1, 4)
			*s.inputNode.Output(0) = input
			*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2, 3)
			s.inputNode.MarkFresh(0)
			resetNode := s.state.Node("reset_signal")
			reset := telem.NewSeriesV(false)
			reset.Alignment = telem.NewAlignment(1, 2)
			*resetNode.Output(0) = reset
			*resetNode.OutputTime(0) = telem.NewSeriesSecondsTSV(2)
			resetNode.MarkFresh(0)
			nextChanged(ctx, s.n)
			m := s.state.Node("math")
			expectOutput(s.state, 20.0)
			for _, out := range []telem.Series{*m.Output(0), *m.OutputTime(0)} {
				Expect(out.Alignment).To(Equal(telem.NewAlignment(1, 6)))
				Expect(out.TimeRange).To(Equal((3 * telem.SecondTS).SpanRange(1)))
			}
		},
		Entry("a reduction with no window", nil),
		Entry("a window", types.Params{
			{Name: "duration", Type: types.TimeSpan(), Value: 5 * telem.Second},
		}),
	)
})

var _ = Describe("Derivative", func() {
	makeDerivGraph := func(dt types.Type) graph.Graph {
		return graph.Graph{
			Nodes: []graph.Node{
				{Key: "input"},
				{Key: "deriv"},
			},
			Inputs: map[string]msgpack.EncodedJSON{
				"input": {"type": "input"},
				"deriv": {"type": "derivative"},
			},
			Edges: graph.Edges{{
				Source: ir.Handle{Node: "input", Param: ir.DefaultOutputParam},
				Target: ir.Handle{Node: "deriv", Param: ir.DefaultInputParam},
			}},
			Functions: []ir.Function{{
				Key:     "input",
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: dt}},
			}},
		}
	}

	openDeriv := func(ctx SpecContext, dt types.Type) mathSetup {
		GinkgoHelper()
		g := makeDerivGraph(dt)
		analyzed, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
		Expect(diagnostics).To(HaveNoDiagnostics())
		s := MustSucceed(node.New(analyzed))
		inputNode := s.Node("input")
		m := MustSucceed(stlmath.NewHost(ctx, nil))
		n := MustSucceed(m.Create(node.Config{
			Node:  ir.Node{Type: "derivative"},
			State: s.Node("deriv"),
		}))
		return mathSetup{state: s, inputNode: inputNode, n: n}
	}

	expectDerivOutput := func(s *node.ProgramState, values ...float64) {
		GinkgoHelper()
		result := *s.Node("deriv").Output(0)
		Expect(result.Len()).To(Equal(int64(len(values))))
		vals := result.Unmarshal[float64]()
		for i, v := range values {
			Expect(vals[i]).To(BeNumerically("~", v, 0.01))
		}
	}

	It("Should compute pointwise derivative for float64 input", func(ctx SpecContext) {
		s := openDeriv(ctx, types.F64())
		*s.inputNode.Output(0) = telem.NewSeriesV(10.0, 20.0, 40.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2, 4)
		s.inputNode.MarkFresh(0)
		changed := nextChanged(ctx, s.n)
		Expect(changed.Contains(0)).To(BeTrue())
		expectDerivOutput(s.state, 0.0, 10.0, 10.0)
	})

	It("Should maintain state across batches", func(ctx SpecContext) {
		s := openDeriv(ctx, types.F64())
		*s.inputNode.Output(0) = telem.NewSeriesV(0.0, 10.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)

		*s.inputNode.Output(0) = telem.NewSeriesV(30.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(4)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectDerivOutput(s.state, 10.0)
	})

	It("Should output zero for the first sample", func(ctx SpecContext) {
		s := openDeriv(ctx, types.F64())
		*s.inputNode.Output(0) = telem.NewSeriesV(5.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1)
		s.inputNode.MarkFresh(0)
		changed := nextChanged(ctx, s.n)
		Expect(changed.Contains(0)).To(BeTrue())
		expectDerivOutput(s.state, 0.0)
	})

	It("Should reset state and output zero after reset", func(ctx SpecContext) {
		s := openDeriv(ctx, types.F64())
		*s.inputNode.Output(0) = telem.NewSeriesV(10.0, 20.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)

		s.n.Reset(node.Context{})

		*s.inputNode.Output(0) = telem.NewSeriesV(100.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectDerivOutput(s.state, 0.0)
	})

	It("Should output zero when timestamps are identical", func(ctx SpecContext) {
		s := openDeriv(ctx, types.F64())
		*s.inputNode.Output(0) = telem.NewSeriesV(10.0, 20.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 1)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectDerivOutput(s.state, 0.0, 0.0)
	})

	It("Should output float64 for int32 input type", func(ctx SpecContext) {
		s := openDeriv(ctx, types.I32())
		*s.inputNode.Output(0) = telem.NewSeriesV[int32](0, 100, 300)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2, 4)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectDerivOutput(s.state, 0.0, 100.0, 100.0)
	})

	DescribeTable("Should give nanoseconds per second for a time input",
		func(ctx SpecContext, dt types.Type) {
			s := openDeriv(ctx, dt)
			const start telem.TimeStamp = 1_700_000_000_000_000_001
			stamps := telem.NewSeriesV(start, start+1000, start+3000)
			*s.inputNode.Output(0) = stamps
			*s.inputNode.OutputTime(0) = stamps
			s.inputNode.MarkFresh(0)
			Expect(nextChanged(ctx, s.n).Contains(0)).To(BeTrue())
			expectDerivOutput(s.state, 0, 1e9, 1e9)

			*s.inputNode.Output(0) = telem.NewSeriesV(start + 2000)
			*s.inputNode.OutputTime(0) = telem.NewSeriesV(start + 4000)
			s.inputNode.MarkFresh(0)
			nextChanged(ctx, s.n)
			expectDerivOutput(s.state, -1e9)
		},
		Entry("timestamp", types.TimeStamp()),
		Entry("time span", types.TimeSpan()),
	)

	It("Should compute negative derivatives", func(ctx SpecContext) {
		s := openDeriv(ctx, types.F64())
		*s.inputNode.Output(0) = telem.NewSeriesV(100.0, 80.0, 50.0)
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2, 4)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)
		expectDerivOutput(s.state, 0.0, -20.0, -15.0)
	})

	It("Should propagate alignment from input to output", func(ctx SpecContext) {
		s := openDeriv(ctx, types.F64())
		inputSeries := telem.NewSeriesV(10.0, 20.0)
		inputSeries.Alignment = 250
		inputSeries.TimeRange = telem.TimeRange{
			Start: 100 * telem.SecondTS,
			End:   200 * telem.SecondTS,
		}
		*s.inputNode.Output(0) = inputSeries
		*s.inputNode.OutputTime(0) = telem.NewSeriesSecondsTSV(100, 200)
		s.inputNode.MarkFresh(0)
		nextChanged(ctx, s.n)

		result := *s.state.Node("deriv").Output(0)
		Expect(result.Alignment).To(Equal(telem.Alignment(250)))
		Expect(result.TimeRange.Start).To(Equal(100 * telem.SecondTS))
		Expect(result.TimeRange.End).To(Equal(200 * telem.SecondTS))
	})
})

var _ = Describe("Literal inputs", func() {
	DescribeTable("Should stamp the cycle when the input is a literal",
		func(ctx SpecContext, nodeType string) {
			prog := ir.IR{Nodes: ir.Nodes{{
				Key:  "n",
				Type: nodeType,
				Inputs: types.Params{
					{Name: ir.DefaultInputParam, Type: types.F64(), Value: 5.0},
				},
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.F64()}},
			}}}
			s := MustSucceed(node.New(prog))
			m := MustSucceed(stlmath.NewHost(ctx, nil))
			n := MustSucceed(m.Create(node.Config{
				Node:  prog.Nodes[0],
				State: s.Node("n"),
			}))
			n.Next(node.Context{
				Context:     ctx,
				Now:         1234 * telem.SecondTS,
				MarkChanged: func(int) {},
			})
			Expect(*s.Node("n").OutputTime(0)).
				To(MatchSeries(telem.NewSeriesSecondsTSV(1234)))
		},
		Entry("avg", "avg"),
		Entry("min", "min"),
		Entry("max", "max"),
		Entry("derivative", "derivative"),
	)
})

var _ = Describe("Construction validation", func() {
	DescribeTable("Should error at construction when the input param is missing",
		func(ctx SpecContext, nodeType string) {
			prog := ir.IR{Nodes: ir.Nodes{{
				Key:     "math",
				Type:    nodeType,
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.F32()}},
			}}}
			s := MustSucceed(node.New(prog))
			m := MustSucceed(stlmath.NewHost(ctx, nil))
			cfg := node.Config{
				Node:    prog.Nodes[0],
				State:   s.Node("math"),
				Program: program.Program{IR: prog},
			}
			Expect(m.Create(cfg)).Error().To(MatchError(node.ErrInputNotFound))
		},
		Entry("avg", "avg"),
		Entry("min", "min"),
		Entry("max", "max"),
		Entry("derivative", "derivative"),
		Entry("moving_avg", "moving_avg"),
	)
	createWith := func(
		ctx SpecContext,
		nodeType string,
		input types.Param,
	) (node.Node, error) {
		GinkgoHelper()
		prog := ir.IR{Nodes: ir.Nodes{{
			Key:     "math",
			Type:    nodeType,
			Inputs:  types.Params{input},
			Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.F64()}},
		}}}
		s := MustSucceed(node.New(prog))
		m := MustSucceed(stlmath.NewHost(ctx, nil))
		return m.Create(node.Config{
			Node:    prog.Nodes[0],
			State:   s.Node("math"),
			Program: program.Program{IR: prog},
		})
	}
	DescribeTable("Should error at construction for a data type that is not numeric",
		func(ctx SpecContext, nodeType string) {
			input := types.Param{
				Name:  ir.DefaultInputParam,
				Type:  types.String(),
				Value: "a",
			}
			Expect(createWith(ctx, nodeType, input)).Error().
				To(MatchError(
					"the function " + nodeType + " does not support data type string",
				))
		},
		Entry("avg", "avg"),
		Entry("min", "min"),
		Entry("max", "max"),
		Entry("moving_avg", "moving_avg"),
	)
	It("Should not take the derivative of a string", func(ctx SpecContext) {
		Expect(createWith(ctx, "derivative", types.Param{
			Name:  ir.DefaultInputParam,
			Type:  types.String(),
			Value: "a",
		})).Error().To(MatchError(query.ErrNotFound))
	})
	It(
		"Should error at construction when the window count value is invalid",
		func(ctx SpecContext) {
			prog := ir.IR{Nodes: ir.Nodes{{
				Key:  "math",
				Type: "avg",
				Inputs: types.Params{
					{Name: ir.DefaultInputParam, Type: types.F64(), Value: 0.0},
					{Name: "count", Type: types.String(), Value: []any{1}},
				},
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.F64()}},
			}}}
			s := MustSucceed(node.New(prog))
			m := MustSucceed(stlmath.NewHost(ctx, nil))
			cfg := node.Config{
				Node:    prog.Nodes[0],
				State:   s.Node("math"),
				Program: program.Program{IR: prog},
			}
			Expect(m.Create(cfg)).Error().To(BeAValidationPathError())
		},
	)
})
