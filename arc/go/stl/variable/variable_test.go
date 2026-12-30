// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package variable_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/runtime/node"
	stltestutil "github.com/synnaxlabs/arc/stl/testutil"
	"github.com/synnaxlabs/arc/stl/variable"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// registerState builds a variable node "v" with a value-carrying param and a
// feeder node "f" edged into its second param.
func registerState(ctx SpecContext) *node.ProgramState {
	GinkgoHelper()
	g := graph.Graph{
		Functions: []ir.Function{
			{
				Key:     "feeder",
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.I64()}},
			},
			{
				Key: "variable",
				Inputs: types.Params{
					{Name: "value", Type: types.I64(), Value: int64(42)},
					{Name: "f1", Type: types.I64()},
				},
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.I64()}},
			},
		},
		Nodes: []graph.Node{{Key: "f"}, {Key: "v"}},
		Inputs: map[string]msgpack.EncodedJSON{
			"f": {"type": "feeder"},
			"v": {"type": "variable"},
		},
		Edges: graph.Edges{{
			Source: ir.Handle{Node: "f", Param: ir.DefaultOutputParam},
			Target: ir.Handle{Node: "v", Param: "f1"},
		}},
	}
	analyzed, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
	Expect(diagnostics).To(HaveNoDiagnostics())
	return MustSucceed(node.New(analyzed))
}

// exprReadState builds a variable node "v" fed by a dispatcher stand-in "d" on
// value, with sel fed from a register stand-in "selsrc".
func exprReadState(ctx SpecContext) *node.ProgramState {
	GinkgoHelper()
	g := graph.Graph{
		Functions: []ir.Function{
			{
				Key:     "d",
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.I64()}},
			},
			// The real lowering feeds sel from the register, a variable node, so
			// sel keeps its fires-on-fresh rearm rule and does not replay on Reset.
			{
				Key:     "stateful_variable",
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.U32()}},
			},
			{
				Key: "variable",
				Inputs: types.Params{
					{Name: "value", Type: types.I64()},
					{Name: "sel", Type: types.U32()},
				},
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.I64()}},
			},
		},
		Nodes: []graph.Node{{Key: "d"}, {Key: "selsrc"}, {Key: "v"}},
		Inputs: map[string]msgpack.EncodedJSON{
			"d":      {"type": "d"},
			"selsrc": {"type": "stateful_variable"},
			"v":      {"type": "variable"},
		},
		Edges: graph.Edges{
			{
				Source: ir.Handle{Node: "d", Param: ir.DefaultOutputParam},
				Target: ir.Handle{Node: "v", Param: "value"},
			},
			{
				Source: ir.Handle{Node: "selsrc", Param: ir.DefaultOutputParam},
				Target: ir.Handle{Node: "v", Param: "sel"},
			},
		},
	}
	analyzed, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
	Expect(diagnostics).To(HaveNoDiagnostics())
	return MustSucceed(node.New(analyzed))
}

// emit writes data and a second-precision timestamp to a node's first output.
func emit[T telem.Sample](n *node.State, value T, seconds telem.TimeStamp) {
	*n.Output(0) = telem.NewSeriesV(value)
	*n.OutputTime(0) = telem.NewSeriesSecondsTSV(seconds)
	n.MarkFresh(0)
}

// emitAll writes one sample of data and one second-precision timestamp for each value
// to a node's first output.
func emitAll(n *node.State, values []int64, seconds []telem.TimeStamp) {
	*n.Output(0) = telem.NewSeriesV(values...)
	*n.OutputTime(0) = telem.NewSeriesSecondsTSV(seconds...)
	n.MarkFresh(0)
}

// expectAStampPerSample expects one distinct, increasing timestamp for each sample of
// v's output.
func expectAStampPerSample(v *node.State) {
	GinkgoHelper()
	stamps := v.OutputTime(0).Unmarshal[telem.TimeStamp]()
	Expect(stamps).To(HaveLen(int(v.Output(0).Len())))
	for i := 1; i < len(stamps); i++ {
		Expect(stamps[i]).To(BeNumerically(">", stamps[i-1]))
	}
}

var _ = Describe("Variable", func() {
	var (
		factory *variable.Host
		marked  []int
		nodeCtx node.Context
	)
	BeforeEach(func(ctx SpecContext) {
		factory = variable.NewHost()
		marked = nil
		nodeCtx = node.Context{
			Context:       ctx,
			MarkChanged:   func(i int) { marked = append(marked, i) },
			ReserveStamps: stltestutil.ReserveStamps(0),
		}
	})

	Describe("Create", func() {
		var s *node.ProgramState
		BeforeEach(func(ctx SpecContext) { s = registerState(ctx) })

		It("Should return NotFound for an unknown node type", func() {
			cfg := node.Config{Node: ir.Node{Type: "unknown"}, State: s.Node("v")}
			Expect(factory.Create(cfg)).Error().To(MatchError(query.ErrNotFound))
		})

		It(
			"Should create a node for a value-initialized variable",
			func() {
				cfg := node.Config{
					Node: ir.Node{
						Type: "variable",
						Inputs: types.Params{
							{Name: "value", Type: types.I64(), Value: int64(1)},
						},
					},
					State: s.Node("v"),
				}
				Expect(MustSucceed(factory.Create(cfg))).ToNot(BeNil())
			},
		)

		It(
			"Should create a node for a value-initialized stateful_variable",
			func() {
				cfg := node.Config{
					Node: ir.Node{
						Type: "stateful_variable",
						Inputs: types.Params{
							{Name: "value", Type: types.I64(), Value: int64(1)},
						},
					},
					State: s.Node("v"),
				}
				Expect(MustSucceed(factory.Create(cfg))).ToNot(BeNil())
			},
		)

		It("Should create a node for an edge-fed variable", func() {
			cfg := node.Config{
				Node: ir.Node{
					Type:   "variable",
					Inputs: types.Params{{Name: "f0", Type: types.I64()}},
				},
				State: s.Node("v"),
			}
			Expect(MustSucceed(factory.Create(cfg))).ToNot(BeNil())
		})

		It("Should create a node for a variable with no inputs", func() {
			cfg := node.Config{Node: ir.Node{Type: "variable"}, State: s.Node("v")}
			Expect(MustSucceed(factory.Create(cfg))).ToNot(BeNil())
		})

		It(
			"Should create a node for an edge-fed stateful_variable",
			func() {
				cfg := node.Config{
					Node: ir.Node{
						Type:   "stateful_variable",
						Inputs: types.Params{{Name: "f0", Type: types.I64()}},
					},
					State: s.Node("v"),
				}
				Expect(MustSucceed(factory.Create(cfg))).ToNot(BeNil())
			},
		)
	})

	Describe("Register", func() {
		var (
			s *node.ProgramState
			v *node.State
			f *node.State
		)
		mk := func(nodeType string) node.Node {
			GinkgoHelper()
			cfg := node.Config{
				Node: ir.Node{
					Type: nodeType,
					Inputs: types.Params{
						{Name: "value", Type: types.I64(), Value: int64(42)},
					},
				},
				State: v,
			}
			return MustSucceed(factory.Create(cfg))
		}
		BeforeEach(func(ctx SpecContext) {
			s = registerState(ctx)
			v, f = s.Node("v"), s.Node("f")
		})

		It(
			"Should emit its pending initial value on first Next",
			func() {
				n := mk("variable")
				n.Next(nodeCtx)
				Expect(marked).To(ConsistOf(0))
				Expect(*v.Output(0)).To(MatchSeriesDataV[int64](42))
				Expect(v.OutputTime(0).Len()).To(Equal(int64(1)))
			},
		)

		It("Should not re-emit without new data", func() {
			n := mk("variable")
			n.Next(nodeCtx)
			n.Next(nodeCtx)
			Expect(marked).To(HaveLen(1))
		})

		It("Should emit a feeder's value", func() {
			n := mk("variable")
			n.Next(nodeCtx)
			emit(f, int64(7), 10)
			n.Next(nodeCtx)
			Expect(marked).To(HaveLen(2))
			Expect(*v.Output(0)).To(MatchSeriesDataV[int64](7))
		})

		It(
			"Should take the newest value when multiple are pending",
			func() {
				n := mk("variable")
				emit(f, int64(7), 10)
				n.Next(nodeCtx)
				Expect(marked).To(ConsistOf(0))
				Expect(*v.Output(0)).To(MatchSeriesDataV[int64](7))
			},
		)

		It("Should drop the pending values that a newer one replaces", func() {
			n := mk("stateful_variable")
			emit(f, int64(7), 10)
			n.Next(nodeCtx)
			n.Next(nodeCtx)
			Expect(marked).To(ConsistOf(0))
			Expect(*v.Output(0)).To(MatchSeriesDataV[int64](7))
		})

		It("Should stamp each sample of a feeder's value", func() {
			n := mk("variable")
			emitAll(f, []int64{1, 2, 3}, []telem.TimeStamp{10, 11, 12})
			n.Next(nodeCtx)
			Expect(*v.Output(0)).To(MatchSeriesDataV[int64](1, 2, 3))
			expectAStampPerSample(v)
		})

		It("Should not alias the feeder's output buffer", func() {
			n := mk("variable")
			n.Next(nodeCtx)
			emit(f, int64(7), 10)
			n.Next(nodeCtx)
			f.Output(0).Data[0] = 9
			Expect(*v.Output(0)).To(MatchSeriesDataV[int64](7))
		})

		Context("with a := variable", func() {
			It("Should restore the initial value on Reset", func() {
				n := mk("variable")
				n.Reset(node.Context{})
				Expect(*v.Output(0)).To(MatchSeriesDataV[int64](42))
				Expect(v.OutputTime(0).Len()).To(Equal(int64(1)))
			})

			It(
				"Should not double-emit the initial value on Next after Reset",
				func() {
					n := mk("variable")
					n.Reset(node.Context{})
					n.Next(nodeCtx)
					Expect(marked).To(BeEmpty())
				},
			)

			It(
				"Should supersede a pending feeder value on Reset",
				func() {
					n := mk("variable")
					emit(f, int64(99), 10)
					n.Reset(node.Context{})
					Expect(*v.Output(0)).To(MatchSeriesDataV[int64](42))
					n.Next(nodeCtx)
					Expect(marked).To(BeEmpty())
				},
			)

			It(
				"Should restore the initial value on scope re-entry",
				func() {
					n := mk("variable")
					n.Reset(node.Context{})
					emit(f, int64(7), 10)
					n.Next(nodeCtx)
					Expect(*v.Output(0)).To(MatchSeriesDataV[int64](7))
					n.Reset(node.Context{})
					Expect(*v.Output(0)).To(MatchSeriesDataV[int64](42))
				},
			)

			It("Should not alias the initial value on Reset", func() {
				n := mk("variable")
				n.Reset(node.Context{})
				v.Output(0).Data[0] = 9
				n.Reset(node.Context{})
				Expect(*v.Output(0)).To(MatchSeriesDataV[int64](42))
			})
		})

		Context("with a $= variable", func() {
			It("Should emit its initial value on first Next", func() {
				n := mk("stateful_variable")
				n.Next(nodeCtx)
				Expect(marked).To(ConsistOf(0))
				Expect(*v.Output(0)).To(MatchSeriesDataV[int64](42))
			})

			It("Should persist its value across Reset", func() {
				n := mk("stateful_variable")
				emit(f, int64(7), 10)
				n.Next(nodeCtx)
				Expect(*v.Output(0)).To(MatchSeriesDataV[int64](7))
				n.Reset(node.Context{})
				Expect(*v.Output(0)).To(MatchSeriesDataV[int64](7))
			})

			It("Should stay a register when its first input has no value", func() {
				n := MustSucceed(factory.Create(node.Config{
					Node: ir.Node{
						Type:   "stateful_variable",
						Inputs: types.Params{{Name: "f0", Type: types.I64()}},
					},
					State: v,
				}))
				emit(f, int64(7), 10)
				n.Reset(node.Context{})
				n.Next(nodeCtx)
				Expect(marked).To(ConsistOf(0))
				Expect(*v.Output(0)).To(MatchSeriesDataV[int64](7))
			})

			It(
				"Should leave pending feeder values consumable after Reset",
				func() {
					n := mk("stateful_variable")
					emit(f, int64(7), 10)
					n.Reset(node.Context{})
					n.Next(nodeCtx)
					Expect(marked).To(ConsistOf(0))
					Expect(*v.Output(0)).To(MatchSeriesDataV[int64](7))
				},
			)
		})

		Context("with a string variable", func() {
			var (
				ss *node.ProgramState
				sv *node.State
				sf *node.State
			)
			BeforeEach(func(ctx SpecContext) {
				g := graph.Graph{
					Functions: []ir.Function{
						{
							Key: "feeder",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.String()},
							},
						},
						{
							Key: "variable",
							Inputs: types.Params{
								{Name: "value", Type: types.String(), Value: "hello"},
								{Name: "f1", Type: types.String()},
							},
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.String()},
							},
						},
					},
					Nodes: []graph.Node{{Key: "f"}, {Key: "v"}},
					Inputs: map[string]msgpack.EncodedJSON{
						"f": {"type": "feeder"},
						"v": {"type": "variable"},
					},
					Edges: graph.Edges{{
						Source: ir.Handle{Node: "f", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "v", Param: "f1"},
					}},
				}
				analyzed, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
				Expect(diagnostics).To(HaveNoDiagnostics())
				ss = MustSucceed(node.New(analyzed))
				sv, sf = ss.Node("v"), ss.Node("f")
			})

			It("Should initialize and emit string values", func() {
				cfg := node.Config{
					Node: ir.Node{
						Type: "variable",
						Inputs: types.Params{
							{Name: "value", Type: types.String(), Value: "hello"},
						},
					},
					State: sv,
				}
				n := MustSucceed(factory.Create(cfg))
				n.Reset(node.Context{})
				Expect(*sv.Output(0)).To(MatchSeriesDataV("hello"))
				emit(sf, "world", 10)
				n.Next(nodeCtx)
				Expect(marked).To(ConsistOf(0))
				Expect(*sv.Output(0)).To(MatchSeriesDataV("world"))
				n.Reset(node.Context{})
				Expect(*sv.Output(0)).To(MatchSeriesDataV("hello"))
			})
		})
	})

	Describe("ExprRead", func() {
		var (
			s      *node.ProgramState
			v      *node.State
			d      *node.State
			selsrc *node.State
			n      node.Node
		)
		BeforeEach(func(ctx SpecContext) {
			s = exprReadState(ctx)
			v, d, selsrc = s.Node("v"), s.Node("d"), s.Node("selsrc")
			cfg := node.Config{
				Node: ir.Node{
					Type:   "variable",
					Inputs: types.Params{{Name: "value", Type: types.I64()}},
				},
				State: v,
			}
			n = MustSucceed(factory.Create(cfg))
		})

		It("Should emit the dispatcher's value", func() {
			emit(d, int64(5), 10)
			n.Next(nodeCtx)
			Expect(marked).To(ConsistOf(0))
			Expect(*v.Output(0)).To(MatchSeriesDataV[int64](5))
		})

		It("Should re-emit an unchanged recompute", func() {
			emit(d, int64(5), 10)
			n.Next(nodeCtx)
			emit(d, int64(5), 20)
			n.Next(nodeCtx)
			Expect(marked).To(HaveLen(2),
				"a fresh recompute fires even when the value is unchanged")
			emit(d, int64(6), 30)
			n.Next(nodeCtx)
			Expect(marked).To(HaveLen(3))
			Expect(*v.Output(0)).To(MatchSeriesDataV[int64](6))
		})

		It("Should absorb the value arriving with a re-point", func() {
			emit(d, int64(5), 10)
			n.Next(nodeCtx)
			Expect(marked).To(ConsistOf(0))
			emit(selsrc, uint32(1), 20)
			emit(d, int64(9), 20)
			n.Next(nodeCtx)
			Expect(marked).To(HaveLen(1), "the re-point's own recompute must not fire")
			emit(d, int64(11), 30)
			n.Next(nodeCtx)
			Expect(marked).To(HaveLen(2))
			Expect(*v.Output(0)).To(MatchSeriesDataV[int64](11))
		})

		It("Should fire the value after a value-less re-point", func() {
			emit(selsrc, uint32(1), 10)
			n.Next(nodeCtx)
			Expect(marked).To(BeEmpty())
			emit(d, int64(9), 20)
			n.Next(nodeCtx)
			Expect(
				marked,
			).To(ConsistOf(0), "the dispatcher only emits data-driven values")
			Expect(*v.Output(0)).To(MatchSeriesDataV[int64](9))
		})

		It("Should stamp each sample of the dispatcher's value", func() {
			emitAll(d, []int64{1, 2, 3}, []telem.TimeStamp{10, 11, 12})
			n.Next(nodeCtx)
			Expect(*v.Output(0)).To(MatchSeriesDataV[int64](1, 2, 3))
			expectAStampPerSample(v)
		})

		It("Should not alias the dispatcher's output buffer", func() {
			emit(d, int64(5), 10)
			n.Next(nodeCtx)
			d.Output(0).Data[0] = 9
			Expect(*v.Output(0)).To(MatchSeriesDataV[int64](5))
		})

		Describe("Reset", func() {
			It(
				"Should fire the first value after a Reset-absorbed initial sel",
				func() {
					emit(selsrc, uint32(0), 5)
					n.Reset(node.Context{})
					emit(d, int64(7), 10)
					n.Next(nodeCtx)
					Expect(marked).To(ConsistOf(0))
					Expect(*v.Output(0)).To(MatchSeriesDataV[int64](7))
				},
			)

			It("Should coalesce values replayed by Reset", func() {
				emit(d, int64(5), 10)
				n.Next(nodeCtx)
				Expect(marked).To(ConsistOf(0))
				n.Reset(node.Context{})
				n.Next(nodeCtx)
				Expect(marked).To(HaveLen(1))
				emit(d, int64(6), 20)
				n.Next(nodeCtx)
				Expect(marked).To(HaveLen(2))
				Expect(*v.Output(0)).To(MatchSeriesDataV[int64](6))
			})

			It("Should keep sel consumed across Reset", func() {
				emit(selsrc, uint32(1), 10)
				emit(d, int64(9), 10)
				n.Next(nodeCtx)
				Expect(marked).To(BeEmpty())
				n.Reset(node.Context{})
				emit(d, int64(11), 20)
				// A replayed sel would count as a re-point and swallow the 11.
				n.Next(nodeCtx)
				Expect(marked).To(ConsistOf(0))
				Expect(*v.Output(0)).To(MatchSeriesDataV[int64](11))
			})
		})

		It(
			"Should emit the sole derivation when no sel input exists",
			func(ctx SpecContext) {
				g := graph.Graph{
					Functions: []ir.Function{
						{
							Key: "d",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I64()},
							},
						},
						{
							Key:    "variable",
							Inputs: types.Params{{Name: "value", Type: types.I64()}},
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I64()},
							},
						},
					},
					Nodes: []graph.Node{{Key: "d"}, {Key: "v"}},
					Inputs: map[string]msgpack.EncodedJSON{
						"d": {"type": "d"},
						"v": {"type": "variable"},
					},
					Edges: graph.Edges{{
						Source: ir.Handle{Node: "d", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "v", Param: "value"},
					}},
				}
				analyzed, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
				Expect(diagnostics).To(HaveNoDiagnostics())
				ps := MustSucceed(node.New(analyzed))
				vNode, feeder := ps.Node("v"), ps.Node("d")
				cfg := node.Config{
					Node: ir.Node{
						Type:   "variable",
						Inputs: types.Params{{Name: "value", Type: types.I64()}},
					},
					State: vNode,
				}
				soleN := MustSucceed(factory.Create(cfg))
				emit(feeder, int64(5), 10)
				soleN.Next(nodeCtx)
				Expect(marked).To(ConsistOf(0))
				Expect(*vNode.Output(0)).To(MatchSeriesDataV[int64](5))
			},
		)
	})
})
