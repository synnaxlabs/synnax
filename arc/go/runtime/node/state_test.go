// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package node_test

import (
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ProgramState", func() {
	Describe("Input Alignment", func() {
		It(
			"Should correctly order the inputs regardless of edge order",
			func(ctx SpecContext) {
				g := graph.Graph{
					Nodes: graph.Nodes{
						{Key: "in1"},
						{Key: "in2"},
						{Key: "in3"},
						{Key: "target"},
					},
					Inputs: map[string]msgpack.EncodedJSON{
						"in1":    {"type": "in1"},
						"in2":    {"type": "in2"},
						"in3":    {"type": "in3"},
						"target": {"type": "target"},
					},
					Edges: graph.Edges{
						{
							Source: ir.Handle{
								Node:  "in2",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{Node: "target", Param: "in2"},
						},
						{
							Source: ir.Handle{
								Node:  "in1",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{Node: "target", Param: "in1"},
						},
						{
							Source: ir.Handle{
								Node:  "in3",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{Node: "target", Param: "in3"},
						},
					},
					Functions: []ir.Function{
						{
							Key: "in1",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I32()},
							},
						},
						{
							Key: "in2",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.F32()},
							},
						},
						{
							Key: "in3",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.U8()},
							},
						},
						{
							Key: "target",
							Inputs: types.Params{
								{Name: "in1", Type: types.I32()},
								{Name: "in2", Type: types.F32()},
								{Name: "in3", Type: types.U8()},
							},
						},
					},
				}
				ir, diagnostics := graph.Analyze(ctx, g, nil)
				Expect(diagnostics).To(HaveNoDiagnostics())
				var (
					s      = MustSucceed(node.New(ir))
					in1    = s.Node("in1")
					in2    = s.Node("in2")
					in3    = s.Node("in3")
					target = s.Node("target")
				)
				*in1.Output(0) = telem.NewSeriesV[int32](1)
				*in1.OutputTime(0) = telem.NewSeriesSecondsTSV(1)
				in1.MarkFresh(0)
				*in2.Output(0) = telem.NewSeriesV[float32](2)
				*in2.OutputTime(0) = telem.NewSeriesSecondsTSV(2)
				in2.MarkFresh(0)
				*in3.Output(0) = telem.NewSeriesV[uint8](3)
				*in3.OutputTime(0) = telem.NewSeriesSecondsTSV(3)
				in3.MarkFresh(0)
				target.RefreshInputs()
				target1In1 := target.Input(0)
				Expect(target1In1).To(MatchSeriesDataV[int32](1))
				target1In2 := target.Input(1)
				Expect(target1In2).To(MatchSeriesDataV[float32](2))
				target1In3 := target.Input(2)
				Expect(target1In3).To(MatchSeriesDataV[uint8](3))
			},
		)

		It(
			"Should correctly align outputs of one node with inputs of another",
			func(ctx SpecContext) {
				g := graph.Graph{
					Nodes: graph.Nodes{{Key: "first"}, {Key: "second"}},
					Inputs: map[string]msgpack.EncodedJSON{
						"first":  {"type": "first"},
						"second": {"type": "second"},
					},
					Functions: []ir.Function{
						{
							Key: "first",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.F32()},
							},
						},
						{
							Key: "second",
							Inputs: types.Params{
								{Name: ir.DefaultInputParam, Type: types.F32()},
							},
						},
					},
					Edges: graph.Edges{{
						Source: ir.Handle{Node: "first", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "second", Param: ir.DefaultInputParam},
					}},
				}
				ir, diagnostics := graph.Analyze(ctx, g, nil)
				Expect(diagnostics).To(HaveNoDiagnostics())
				s := MustSucceed(node.New(ir))
				first := s.Node("first")
				second := s.Node("second")
				Expect(first.RefreshInputs()).To(BeTrue())
				Expect(second.RefreshInputs()).To(BeFalse())
				*first.Output(0) = telem.NewSeriesV[float32](1, 2, 3)
				*first.OutputTime(0) = telem.NewSeriesSecondsTSV(1)
				first.MarkFresh(0)
				Expect(first.RefreshInputs()).To(BeTrue())
				Expect(second.RefreshInputs()).To(BeTrue())
				Expect(second.Input(0)).To(MatchSeries(*first.Output(0)))
				Expect(second.InputTime(0)).To(MatchSeries(*first.OutputTime(0)))
			},
		)

		It("Should hold a consumed input at its last sample", func(ctx SpecContext) {
			g := graph.Graph{
				Nodes: graph.Nodes{{Key: "a"}, {Key: "b"}, {Key: "target"}},
				Inputs: map[string]msgpack.EncodedJSON{
					"a":      {"type": "a"},
					"b":      {"type": "b"},
					"target": {"type": "target"},
				},
				Functions: []ir.Function{
					{
						Key: "a",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F32()},
						},
					},
					{
						Key: "b",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F32()},
						},
					},
					{
						Key: "target",
						Inputs: types.Params{
							{Name: "a", Type: types.F32()},
							{Name: "b", Type: types.F32()},
						},
					},
				},
				Edges: graph.Edges{
					{
						Source: ir.Handle{Node: "a", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "target", Param: "a"},
					},
					{
						Source: ir.Handle{Node: "b", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "target", Param: "b"},
					},
				},
			}
			ir, diagnostics := graph.Analyze(ctx, g, nil)
			Expect(diagnostics).To(HaveNoDiagnostics())
			s := MustSucceed(node.New(ir))
			a, b, target := s.Node("a"), s.Node("b"), s.Node("target")
			emit := func(n *node.State, stamps ...telem.TimeStamp) {
				GinkgoHelper()
				values := make([]float32, len(stamps))
				for i, stamp := range stamps {
					values[i] = float32(stamp)
				}
				*n.Output(0) = telem.NewSeriesV[float32](values...)
				*n.OutputTime(0) = telem.NewSeriesSecondsTSV(stamps...)
				n.MarkFresh(0)
			}
			emit(a, 1, 2, 3)
			emit(b, 10)
			Expect(target.RefreshInputs()).To(BeTrue())
			Expect(target.Input(0)).To(MatchSeriesDataV[float32](1, 2, 3))
			Expect(target.InputStale(0)).To(BeFalse())
			Expect(target.InputStale(1)).To(BeFalse())

			emit(b, 20)
			Expect(target.RefreshInputs()).To(BeTrue())
			Expect(target.Input(0)).To(MatchSeriesDataV[float32](3))
			Expect(target.InputTime(0)).To(MatchSeriesData(
				telem.NewSeriesSecondsTSV(3),
			))
			Expect(target.Input(1)).To(MatchSeriesDataV[float32](20))
			Expect(target.InputStale(0)).To(BeTrue())
			Expect(target.InputStale(1)).To(BeFalse())

			emit(a, 4, 5)
			Expect(target.RefreshInputs()).To(BeTrue())
			Expect(target.Input(0)).To(MatchSeriesDataV[float32](4, 5))
			Expect(target.Input(1)).To(MatchSeriesDataV[float32](20))
			Expect(target.InputStale(0)).To(BeFalse())
			Expect(target.InputStale(1)).To(BeTrue())
			Expect(target.InputStale(-1)).To(BeFalse())
			Expect(target.InputStale(2)).To(BeFalse())
		})

		It("Should not trigger recalculation with empty output", func(ctx SpecContext) {
			g := graph.Graph{
				Functions: []ir.Function{
					{
						Key: "src",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.I32()},
						},
					},
					{
						Key: "dest",
						Inputs: types.Params{
							{Name: ir.DefaultInputParam, Type: types.I32()},
						},
					},
				},
				Nodes: []graph.Node{
					{Key: "src"},
					{Key: "dest"},
				},
				Inputs: map[string]msgpack.EncodedJSON{
					"src":  {"type": "src"},
					"dest": {"type": "dest"},
				},
				Edges: graph.Edges{
					{
						Source: ir.Handle{Node: "src", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "dest", Param: ir.DefaultInputParam},
					},
				},
			}
			ir, diagnostics := graph.Analyze(ctx, g, nil)
			Expect(diagnostics).To(HaveNoDiagnostics())
			s := MustSucceed(node.New(ir))
			src := s.Node("src")
			dest := s.Node("dest")
			*src.Output(0) = telem.NewSeriesV[int32]()
			*src.OutputTime(0) = telem.NewSeriesSecondsTSV()
			src.MarkFresh(0)
			Expect(dest.RefreshInputs()).To(BeFalse())
		})

		It("Should track watermark to prevent reprocessing", func(ctx SpecContext) {
			g := graph.Graph{
				Functions: ir.Functions{
					{
						Key: "producer",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F64()},
						},
					},
					{
						Key: "consumer",
						Inputs: types.Params{
							{Name: ir.DefaultInputParam, Type: types.F64()},
						},
					},
				},
				Nodes: graph.Nodes{
					{Key: "producer"},
					{Key: "consumer"},
				},
				Inputs: map[string]msgpack.EncodedJSON{
					"producer": {"type": "producer"},
					"consumer": {"type": "consumer"},
				},
				Edges: graph.Edges{
					{
						Source: ir.Handle{
							Node:  "producer",
							Param: ir.DefaultOutputParam,
						},
						Target: ir.Handle{
							Node:  "consumer",
							Param: ir.DefaultInputParam,
						},
					},
				},
			}
			ir, diagnostics := graph.Analyze(ctx, g, nil)
			Expect(diagnostics).To(HaveNoDiagnostics())
			s := MustSucceed(node.New(ir))
			producer := s.Node("producer")
			consumer := s.Node("consumer")
			*producer.Output(0) = telem.NewSeriesV(1.0)
			*producer.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
			producer.MarkFresh(0)
			Expect(consumer.RefreshInputs()).To(BeTrue())
			Expect(consumer.RefreshInputs()).To(BeFalse())
		})

		It("Should handle multiple inputs to single node", func(ctx SpecContext) {
			g := graph.Graph{
				Functions: []ir.Function{
					{
						Key: "a",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F32()},
						},
					},
					{
						Key: "b",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F32()},
						},
					},
					{
						Key: "target",
						Inputs: types.Params{
							{Name: ir.LHSInputParam, Type: types.F32()},
							{Name: ir.RHSInputParam, Type: types.F32()},
						},
					},
				},
				Nodes: graph.Nodes{
					{Key: "a"},
					{Key: "b"},
					{Key: "target"},
				},
				Inputs: map[string]msgpack.EncodedJSON{
					"a":      {"type": "a"},
					"b":      {"type": "b"},
					"target": {"type": "target"},
				},
				Edges: graph.Edges{
					{
						Source: ir.Handle{Node: "a", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "target", Param: ir.LHSInputParam},
					},
					{
						Source: ir.Handle{Node: "b", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "target", Param: ir.RHSInputParam},
					},
				},
			}
			ir, diagnostics := graph.Analyze(ctx, g, nil)
			Expect(diagnostics).To(HaveNoDiagnostics())
			s := MustSucceed(node.New(ir))
			nodeA := s.Node("a")
			nodeB := s.Node("b")
			target := s.Node("target")
			*nodeA.Output(0) = telem.NewSeriesV[float32](1.0)
			*nodeA.OutputTime(0) = telem.NewSeriesSecondsTSV(5)
			nodeA.MarkFresh(0)
			Expect(target.RefreshInputs()).To(BeFalse())
			*nodeB.Output(0) = telem.NewSeriesV[float32](2.0)
			*nodeB.OutputTime(0) = telem.NewSeriesSecondsTSV(5)
			nodeB.MarkFresh(0)
			Expect(target.RefreshInputs()).To(BeTrue())
			Expect(
				target.Input(0),
			).To(MatchSeries(telem.NewSeriesV[float32](1.0)))
			Expect(
				target.Input(1),
			).To(MatchSeries(telem.NewSeriesV[float32](2.0)))
		})

		It("Should select earliest timestamp as trigger", func(ctx SpecContext) {
			g := graph.Graph{
				Functions: []ir.Function{
					{
						Key: "early",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.I32()},
						},
					},
					{
						Key: "late",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.I32()},
						},
					},
					{
						Key: "target",
						Inputs: types.Params{
							{Name: ir.LHSInputParam, Type: types.I32()},
							{Name: ir.RHSInputParam, Type: types.I32()},
						},
					},
				},
				Nodes: []graph.Node{
					{Key: "early"},
					{Key: "late"},
					{Key: "target"},
				},
				Inputs: map[string]msgpack.EncodedJSON{
					"early":  {"type": "early"},
					"late":   {"type": "late"},
					"target": {"type": "target"},
				},
				Edges: graph.Edges{
					{
						Source: ir.Handle{Node: "early", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "target", Param: ir.LHSInputParam},
					},
					{
						Source: ir.Handle{Node: "late", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "target", Param: ir.RHSInputParam},
					},
				},
			}
			ir, diagnostics := graph.Analyze(ctx, g, nil)
			Expect(diagnostics).To(HaveNoDiagnostics())
			s := MustSucceed(node.New(ir))
			early := s.Node("early")
			late := s.Node("late")
			target := s.Node("target")
			*early.Output(0) = telem.NewSeriesV[int32](10)
			*early.OutputTime(0) = telem.NewSeriesSecondsTSV(100)
			early.MarkFresh(0)
			*late.Output(0) = telem.NewSeriesV[int32](20)
			*late.OutputTime(0) = telem.NewSeriesSecondsTSV(200)
			late.MarkFresh(0)
			Expect(target.RefreshInputs()).To(BeTrue())
			Expect(
				target.InputTime(0),
			).To(MatchSeries(telem.NewSeriesSecondsTSV(100)))
		})

		It(
			"Should accumulate multiple series before triggering",
			func(ctx SpecContext) {
				g := graph.Graph{
					Functions: []ir.Function{
						{
							Key: "source",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I32()},
							},
						},
						{
							Key: "sink",
							Inputs: types.Params{
								{Name: ir.DefaultInputParam, Type: types.I32()},
							},
						},
					},
					Nodes: []graph.Node{
						{Key: "source"},
						{Key: "sink"},
					},
					Inputs: map[string]msgpack.EncodedJSON{
						"source": {"type": "source"},
						"sink":   {"type": "sink"},
					},
					Edges: graph.Edges{
						{
							Source: ir.Handle{
								Node:  "source",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{
								Node:  "sink",
								Param: ir.DefaultInputParam,
							},
						},
					},
				}
				ir, diagnostics := graph.Analyze(ctx, g, nil)
				Expect(diagnostics).To(HaveNoDiagnostics())
				s := MustSucceed(node.New(ir))
				source := s.Node("source")
				sink := s.Node("sink")
				*source.Output(0) = telem.NewSeriesV[int32](1)
				*source.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
				source.MarkFresh(0)
				Expect(sink.RefreshInputs()).To(BeTrue())
				*source.Output(0) = telem.NewSeriesV[int32](2)
				*source.OutputTime(0) = telem.NewSeriesSecondsTSV(20)
				source.MarkFresh(0)
				Expect(sink.RefreshInputs()).To(BeTrue())
				Expect(sink.Input(0)).To(MatchSeries(telem.NewSeriesV[int32](2)))
			},
		)

		It("Should handle partial input updates", func(ctx SpecContext) {
			g := graph.Graph{
				Functions: []ir.Function{
					{
						Key: "a",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F32()},
						},
					},
					{
						Key: "b",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F32()},
						},
					},
					{
						Key: "target",
						Inputs: types.Params{
							{Name: ir.LHSInputParam, Type: types.F32()},
							{Name: ir.RHSInputParam, Type: types.F32()},
						},
					},
				},
				Nodes: []graph.Node{
					{Key: "a"},
					{Key: "b"},
					{Key: "target"},
				},
				Inputs: map[string]msgpack.EncodedJSON{
					"a":      {"type": "a"},
					"b":      {"type": "b"},
					"target": {"type": "target"},
				},
				Edges: graph.Edges{
					{
						Source: ir.Handle{Node: "a", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "target", Param: ir.LHSInputParam},
					},
					{
						Source: ir.Handle{Node: "b", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "target", Param: ir.RHSInputParam},
					},
				},
			}
			ir, diagnostics := graph.Analyze(ctx, g, nil)
			Expect(diagnostics).To(HaveNoDiagnostics())
			s := MustSucceed(node.New(ir))
			nodeA := s.Node("a")
			nodeB := s.Node("b")
			target := s.Node("target")
			*nodeA.Output(0) = telem.NewSeriesV[float32](1.0)
			*nodeA.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
			nodeA.MarkFresh(0)
			*nodeB.Output(0) = telem.NewSeriesV[float32](2.0)
			*nodeB.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
			nodeB.MarkFresh(0)
			Expect(target.RefreshInputs()).To(BeTrue())
			*nodeA.Output(0) = telem.NewSeriesV[float32](3.0)
			*nodeA.OutputTime(0) = telem.NewSeriesSecondsTSV(20)
			nodeA.MarkFresh(0)
			Expect(target.RefreshInputs()).To(BeTrue())
			Expect(
				target.Input(0),
			).To(MatchSeries(telem.NewSeriesV[float32](3.0)))
			Expect(
				target.Input(1),
			).To(MatchSeries(telem.NewSeriesV[float32](2.0)))
		})

		It("Should prune old series after watermark update", func(ctx SpecContext) {
			g := graph.Graph{
				Functions: []ir.Function{
					{
						Key: "src",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.I64()},
						},
					},
					{
						Key: "dst",
						Inputs: types.Params{
							{Name: ir.DefaultInputParam, Type: types.I64()},
						},
					},
				},
				Nodes: []graph.Node{
					{Key: "src"},
					{Key: "dst"},
				},
				Inputs: map[string]msgpack.EncodedJSON{
					"src": {"type": "src"},
					"dst": {"type": "dst"},
				},
				Edges: graph.Edges{
					{
						Source: ir.Handle{Node: "src", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "dst", Param: ir.DefaultInputParam},
					},
				},
			}
			ir, diagnostics := graph.Analyze(ctx, g, nil)
			Expect(diagnostics).To(HaveNoDiagnostics())
			s := MustSucceed(node.New(ir))
			src := s.Node("src")
			dst := s.Node("dst")
			*src.Output(0) = telem.NewSeriesV[int64](10)
			*src.OutputTime(0) = telem.NewSeriesSecondsTSV(5)
			src.MarkFresh(0)
			Expect(dst.RefreshInputs()).To(BeTrue())
			*src.Output(0) = telem.NewSeriesV[int64](20)
			*src.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
			src.MarkFresh(0)
			Expect(dst.RefreshInputs()).To(BeTrue())
			*src.Output(0) = telem.NewSeriesV[int64](30)
			*src.OutputTime(0) = telem.NewSeriesSecondsTSV(15)
			src.MarkFresh(0)
			Expect(dst.RefreshInputs()).To(BeTrue())
			Expect(dst.Input(0)).To(MatchSeries(telem.NewSeriesV[int64](30)))
		})

		Describe("Watermark Regression Tests", func() {
			It("Should update all input watermarks on trigger", func(ctx SpecContext) {
				g := graph.Graph{
					Functions: []ir.Function{
						{
							Key: "lhs",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.F64()},
							},
						},
						{
							Key: "rhs",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.F64()},
							},
						},
						{
							Key: "op",
							Inputs: types.Params{
								{Name: ir.LHSInputParam, Type: types.F64()},
								{Name: ir.RHSInputParam, Type: types.F64()},
							},
						},
					},
					Nodes: []graph.Node{
						{Key: "lhs"},
						{Key: "rhs"},
						{Key: "op"},
					},
					Inputs: map[string]msgpack.EncodedJSON{
						"lhs": {"type": "lhs"},
						"rhs": {"type": "rhs"},
						"op":  {"type": "op"},
					},
					Edges: graph.Edges{
						{
							Source: ir.Handle{
								Node:  "lhs",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{Node: "op", Param: ir.LHSInputParam},
						},
						{
							Source: ir.Handle{
								Node:  "rhs",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{Node: "op", Param: ir.RHSInputParam},
						},
					},
				}
				ir, diagnostics := graph.Analyze(ctx, g, nil)
				Expect(diagnostics).To(HaveNoDiagnostics())
				s := MustSucceed(node.New(ir))
				lhs := s.Node("lhs")
				rhs := s.Node("rhs")
				op := s.Node("op")
				*lhs.Output(0) = telem.NewSeriesV(1.5)
				*lhs.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
				lhs.MarkFresh(0)
				*rhs.Output(0) = telem.NewSeriesV(2.5)
				*rhs.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
				rhs.MarkFresh(0)
				Expect(op.RefreshInputs()).To(BeTrue())
				Expect(op.RefreshInputs()).To(BeFalse())
			})

			It(
				"Should not trigger recalculation when non-trigger input unchanged",
				func(ctx SpecContext) {
					g := graph.Graph{
						Functions: []ir.Function{
							{
								Key: "a",
								Outputs: types.Params{
									{Name: ir.DefaultOutputParam, Type: types.I32()},
								},
							},
							{
								Key: "b",
								Outputs: types.Params{
									{Name: ir.DefaultOutputParam, Type: types.I32()},
								},
							},
							{
								Key: "compute",
								Inputs: types.Params{
									{Name: ir.LHSInputParam, Type: types.I32()},
									{Name: ir.RHSInputParam, Type: types.I32()},
								},
							},
						},
						Nodes: []graph.Node{
							{Key: "a"},
							{Key: "b"},
							{Key: "compute"},
						},
						Inputs: map[string]msgpack.EncodedJSON{
							"a":       {"type": "a"},
							"b":       {"type": "b"},
							"compute": {"type": "compute"},
						},
						Edges: graph.Edges{
							{
								Source: ir.Handle{
									Node:  "a",
									Param: ir.DefaultOutputParam,
								},
								Target: ir.Handle{
									Node:  "compute",
									Param: ir.LHSInputParam,
								},
							},
							{
								Source: ir.Handle{
									Node:  "b",
									Param: ir.DefaultOutputParam,
								},
								Target: ir.Handle{
									Node:  "compute",
									Param: ir.RHSInputParam,
								},
							},
						},
					}
					ir, diagnostics := graph.Analyze(ctx, g, nil)
					Expect(diagnostics).To(HaveNoDiagnostics())
					s := MustSucceed(node.New(ir))
					nodeA := s.Node("a")
					nodeB := s.Node("b")
					compute := s.Node("compute")
					*nodeA.Output(0) = telem.NewSeriesV[int32](100)
					*nodeA.OutputTime(0) = telem.NewSeriesSecondsTSV(5)
					nodeA.MarkFresh(0)
					*nodeB.Output(0) = telem.NewSeriesV[int32](50)
					*nodeB.OutputTime(0) = telem.NewSeriesSecondsTSV(5)
					nodeB.MarkFresh(0)
					Expect(compute.RefreshInputs()).To(BeTrue())
					Expect(compute.RefreshInputs()).To(BeFalse())
					Expect(compute.RefreshInputs()).To(BeFalse())
				},
			)

			It(
				"Should correctly track watermarks with staggered timestamps",
				func(ctx SpecContext) {
					g := graph.Graph{
						Functions: []ir.Function{
							{
								Key: "early",
								Outputs: types.Params{
									{Name: ir.DefaultOutputParam, Type: types.F32()},
								},
							},
							{
								Key: "late",
								Outputs: types.Params{
									{Name: ir.DefaultOutputParam, Type: types.F32()},
								},
							},
							{
								Key: "target",
								Inputs: types.Params{
									{Name: ir.LHSInputParam, Type: types.F32()},
									{Name: ir.RHSInputParam, Type: types.F32()},
								},
							},
						},
						Nodes: []graph.Node{
							{Key: "early"},
							{Key: "late"},
							{Key: "target"},
						},
						Inputs: map[string]msgpack.EncodedJSON{
							"early":  {"type": "early"},
							"late":   {"type": "late"},
							"target": {"type": "target"},
						},
						Edges: graph.Edges{
							{
								Source: ir.Handle{
									Node:  "early",
									Param: ir.DefaultOutputParam,
								},
								Target: ir.Handle{
									Node:  "target",
									Param: ir.LHSInputParam,
								},
							},
							{
								Source: ir.Handle{
									Node:  "late",
									Param: ir.DefaultOutputParam,
								},
								Target: ir.Handle{
									Node:  "target",
									Param: ir.RHSInputParam,
								},
							},
						},
					}
					ir, diagnostics := graph.Analyze(ctx, g, nil)
					Expect(diagnostics).To(HaveNoDiagnostics())
					s := MustSucceed(node.New(ir))
					early := s.Node("early")
					late := s.Node("late")
					target := s.Node("target")
					*early.Output(0) = telem.NewSeriesV[float32](1.0)
					*early.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
					early.MarkFresh(0)
					*late.Output(0) = telem.NewSeriesV[float32](2.0)
					*late.OutputTime(0) = telem.NewSeriesSecondsTSV(20)
					late.MarkFresh(0)
					Expect(target.RefreshInputs()).To(BeTrue())
					Expect(target.RefreshInputs()).To(BeFalse())
					*early.Output(0) = telem.NewSeriesV[float32](3.0)
					*early.OutputTime(0) = telem.NewSeriesSecondsTSV(30)
					early.MarkFresh(0)
					*late.Output(0) = telem.NewSeriesV[float32](4.0)
					*late.OutputTime(0) = telem.NewSeriesSecondsTSV(40)
					late.MarkFresh(0)
					Expect(target.RefreshInputs()).To(BeTrue())
					Expect(target.RefreshInputs()).To(BeFalse())
				},
			)

			It(
				"Should prevent non-trigger input from causing spurious triggers",
				func(ctx SpecContext) {
					g := graph.Graph{
						Functions: []ir.Function{
							{
								Key: "x",
								Outputs: types.Params{
									{Name: ir.DefaultOutputParam, Type: types.U32()},
								},
							},
							{
								Key: "y",
								Outputs: types.Params{
									{Name: ir.DefaultOutputParam, Type: types.U32()},
								},
							},
							{
								Key: "processor",
								Inputs: types.Params{
									{Name: ir.LHSInputParam, Type: types.U32()},
									{Name: ir.RHSInputParam, Type: types.U32()},
								},
							},
						},
						Nodes: []graph.Node{
							{Key: "x"},
							{Key: "y"},
							{Key: "processor"},
						},
						Inputs: map[string]msgpack.EncodedJSON{
							"x":         {"type": "x"},
							"y":         {"type": "y"},
							"processor": {"type": "processor"},
						},
						Edges: graph.Edges{
							{
								Source: ir.Handle{
									Node:  "x",
									Param: ir.DefaultOutputParam,
								},
								Target: ir.Handle{
									Node:  "processor",
									Param: ir.LHSInputParam,
								},
							},
							{
								Source: ir.Handle{
									Node:  "y",
									Param: ir.DefaultOutputParam,
								},
								Target: ir.Handle{
									Node:  "processor",
									Param: ir.RHSInputParam,
								},
							},
						},
					}
					ir, diagnostics := graph.Analyze(ctx, g, nil)
					Expect(diagnostics).To(HaveNoDiagnostics())
					s := MustSucceed(node.New(ir))
					nodeX := s.Node("x")
					nodeY := s.Node("y")
					processor := s.Node("processor")
					*nodeX.Output(0) = telem.NewSeriesV[uint32](10)
					*nodeX.OutputTime(0) = telem.NewSeriesSecondsTSV(100)
					nodeX.MarkFresh(0)
					*nodeY.Output(0) = telem.NewSeriesV[uint32](20)
					*nodeY.OutputTime(0) = telem.NewSeriesSecondsTSV(100)
					nodeY.MarkFresh(0)
					firstRefresh := processor.RefreshInputs()
					Expect(firstRefresh).To(BeTrue())
					secondRefresh := processor.RefreshInputs()
					Expect(secondRefresh).To(BeFalse())
					thirdRefresh := processor.RefreshInputs()
					Expect(thirdRefresh).To(BeFalse())
				},
			)

			It("Should handle three inputs with same timestamp", func(ctx SpecContext) {
				g := graph.Graph{
					Functions: []ir.Function{
						{
							Key: "a",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I64()},
							},
						},
						{
							Key: "b",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I64()},
							},
						},
						{
							Key: "c",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I64()},
							},
						},
						{
							Key: "combiner",
							Inputs: types.Params{
								{Name: "in0", Type: types.I64()},
								{Name: "in1", Type: types.I64()},
								{Name: "in2", Type: types.I64()},
							},
						},
					},
					Nodes: []graph.Node{
						{Key: "a"},
						{Key: "b"},
						{Key: "c"},
						{Key: "combiner"},
					},
					Inputs: map[string]msgpack.EncodedJSON{
						"a":        {"type": "a"},
						"b":        {"type": "b"},
						"c":        {"type": "c"},
						"combiner": {"type": "combiner"},
					},
					Edges: graph.Edges{
						{
							Source: ir.Handle{Node: "a", Param: ir.DefaultOutputParam},
							Target: ir.Handle{Node: "combiner", Param: "in0"},
						},
						{
							Source: ir.Handle{Node: "b", Param: ir.DefaultOutputParam},
							Target: ir.Handle{Node: "combiner", Param: "in1"},
						},
						{
							Source: ir.Handle{Node: "c", Param: ir.DefaultOutputParam},
							Target: ir.Handle{Node: "combiner", Param: "in2"},
						},
					},
				}
				ir, diagnostics := graph.Analyze(ctx, g, nil)
				Expect(diagnostics).To(HaveNoDiagnostics())
				s := MustSucceed(node.New(ir))
				nodeA := s.Node("a")
				nodeB := s.Node("b")
				nodeC := s.Node("c")
				combiner := s.Node("combiner")
				*nodeA.Output(0) = telem.NewSeriesV[int64](1)
				*nodeA.OutputTime(0) = telem.NewSeriesSecondsTSV(50)
				nodeA.MarkFresh(0)
				*nodeB.Output(0) = telem.NewSeriesV[int64](2)
				*nodeB.OutputTime(0) = telem.NewSeriesSecondsTSV(50)
				nodeB.MarkFresh(0)
				*nodeC.Output(0) = telem.NewSeriesV[int64](3)
				*nodeC.OutputTime(0) = telem.NewSeriesSecondsTSV(50)
				nodeC.MarkFresh(0)
				Expect(combiner.RefreshInputs()).To(BeTrue())
				Expect(combiner.RefreshInputs()).To(BeFalse())
			})
		})
	})

	Describe("Optional Input Parameters", func() {
		It(
			"Should use default value for unconnected optional input",
			func(ctx SpecContext) {
				g := graph.Graph{
					Functions: []ir.Function{
						{
							Key: "source",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.F32()},
							},
						},
						{
							Key: "processor",
							Inputs: types.Params{
								{Name: "data", Type: types.F32()},
								{
									Name:  "multiplier",
									Type:  types.F32(),
									Value: float32(2.0),
								},
							},
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.F32()},
							},
						},
					},
					Nodes: []graph.Node{
						{Key: "source"},
						{Key: "processor"},
					},
					Inputs: map[string]msgpack.EncodedJSON{
						"source":    {"type": "source"},
						"processor": {"type": "processor"},
					},
					Edges: graph.Edges{
						{
							Source: ir.Handle{
								Node:  "source",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{Node: "processor", Param: "data"},
						},
						// Note: "multiplier" input is not connected, should use default
					},
				}
				ir, diagnostics := graph.Analyze(ctx, g, nil)
				Expect(diagnostics).To(HaveNoDiagnostics())
				s := MustSucceed(node.New(ir))
				source := s.Node("source")
				processor := s.Node("processor")
				*source.Output(0) = telem.NewSeriesV[float32](5.0)
				*source.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
				source.MarkFresh(0)
				Expect(processor.RefreshInputs()).To(BeTrue())
				Expect(
					processor.Input(0),
				).To(MatchSeries(telem.NewSeriesV[float32](5.0)))
				Expect(
					processor.Input(1),
				).To(MatchSeries(telem.NewSeriesV[float32](2.0)))
			},
		)

		It(
			"Should seed an unconnected TimeSpan literal input as a timestamp series",
			func(ctx SpecContext) {
				g := graph.Graph{
					Functions: []ir.Function{
						{
							Key: "source",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.F32()},
							},
						},
						{
							Key: "windowed",
							Inputs: types.Params{
								{Name: "data", Type: types.F32()},
								{
									Name:  "duration",
									Type:  types.TimeSpan(),
									Value: telem.TimeSpan(5),
								},
							},
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.F32()},
							},
						},
					},
					Nodes: []graph.Node{
						{Key: "source"},
						{Key: "windowed"},
					},
					Inputs: map[string]msgpack.EncodedJSON{
						"source":   {"type": "source"},
						"windowed": {"type": "windowed"},
					},
					Edges: graph.Edges{
						{
							Source: ir.Handle{
								Node:  "source",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{Node: "windowed", Param: "data"},
						},
					},
				}
				inter, diagnostics := graph.Analyze(ctx, g, nil)
				Expect(diagnostics).To(HaveNoDiagnostics())
				s := MustSucceed(node.New(inter))
				source := s.Node("source")
				windowed := s.Node("windowed")
				*source.Output(0) = telem.NewSeriesV[float32](5.0)
				*source.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
				source.MarkFresh(0)
				Expect(windowed.RefreshInputs()).To(BeTrue())
				Expect(
					windowed.Input(1),
				).To(MatchSeries(telem.NewSeriesV[telem.TimeStamp](5)))
			},
		)

		It(
			"Should override default value when input is connected",
			func(ctx SpecContext) {
				g := graph.Graph{
					Functions: []ir.Function{
						{
							Key: "data_source",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I32()},
							},
						},
						{
							Key: "multiplier_source",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I32()},
							},
						},
						{
							Key: "processor",
							Inputs: types.Params{
								{Name: "value", Type: types.I32()},
								{Name: "factor", Type: types.I32(), Value: int32(10)},
							},
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I32()},
							},
						},
					},
					Nodes: []graph.Node{
						{Key: "data_source"},
						{Key: "multiplier_source"},
						{Key: "processor"},
					},
					Inputs: map[string]msgpack.EncodedJSON{
						"data_source":       {"type": "data_source"},
						"multiplier_source": {"type": "multiplier_source"},
						"processor":         {"type": "processor"},
					},
					Edges: graph.Edges{
						{
							Source: ir.Handle{
								Node:  "data_source",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{Node: "processor", Param: "value"},
						},
						{
							Source: ir.Handle{
								Node:  "multiplier_source",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{Node: "processor", Param: "factor"},
						},
					},
				}
				ir, diagnostics := graph.Analyze(ctx, g, nil)
				Expect(diagnostics).To(HaveNoDiagnostics())
				s := MustSucceed(node.New(ir))
				dataSource := s.Node("data_source")
				multiplierSource := s.Node("multiplier_source")
				processor := s.Node("processor")
				*dataSource.Output(0) = telem.NewSeriesV[int32](100)
				*dataSource.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
				dataSource.MarkFresh(0)
				*multiplierSource.Output(0) = telem.NewSeriesV[int32](3)
				*multiplierSource.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
				multiplierSource.MarkFresh(0)
				Expect(processor.RefreshInputs()).To(BeTrue())
				Expect(
					processor.Input(0),
				).To(MatchSeries(telem.NewSeriesV[int32](100)))
				Expect(
					processor.Input(1),
				).To(MatchSeries(telem.NewSeriesV[int32](3)))
			},
		)

		It(
			"Should handle multiple optional parameters with defaults",
			func(ctx SpecContext) {
				g := graph.Graph{
					Functions: []ir.Function{
						{
							Key: "input",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.F64()},
							},
						},
						{
							Key: "calculator",
							Inputs: types.Params{
								{Name: "x", Type: types.F64()},
								{
									Name:  "offset",
									Type:  types.F64(),
									Value: float64(5.0),
								},
								{Name: "scale", Type: types.F64(), Value: float64(2.5)},
							},
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.F64()},
							},
						},
					},
					Nodes: []graph.Node{
						{Key: "input"},
						{Key: "calculator"},
					},
					Inputs: map[string]msgpack.EncodedJSON{
						"input":      {"type": "input"},
						"calculator": {"type": "calculator"},
					},
					Edges: graph.Edges{
						{
							Source: ir.Handle{
								Node:  "input",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{Node: "calculator", Param: "x"},
						},
						// "offset" and "scale" are unconnected, should use defaults
					},
				}
				ir, diagnostics := graph.Analyze(ctx, g, nil)
				Expect(diagnostics).To(HaveNoDiagnostics())
				s := MustSucceed(node.New(ir))
				input := s.Node("input")
				calculator := s.Node("calculator")
				*input.Output(0) = telem.NewSeriesV(10.0)
				*input.OutputTime(0) = telem.NewSeriesSecondsTSV(15)
				input.MarkFresh(0)
				Expect(calculator.RefreshInputs()).To(BeTrue())
				Expect(
					calculator.Input(0),
				).To(MatchSeries(telem.NewSeriesV(10.0)))
				Expect(calculator.Input(1)).To(MatchSeries(telem.NewSeriesV(5.0)))
				Expect(calculator.Input(2)).To(MatchSeries(telem.NewSeriesV(2.5)))
			},
		)

		It(
			"Should handle mix of connected and unconnected optional inputs",
			func(ctx SpecContext) {
				g := graph.Graph{
					Functions: []ir.Function{
						{
							Key: "src1",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I64()},
							},
						},
						{
							Key: "src2",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I64()},
							},
						},
						{
							Key: "combiner",
							Inputs: types.Params{
								{Name: "a", Type: types.I64()},
								{Name: "b", Type: types.I64(), Value: int64(20)},
								{Name: "c", Type: types.I64(), Value: int64(30)},
							},
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I64()},
							},
						},
					},
					Nodes: []graph.Node{
						{Key: "src1"},
						{Key: "src2"},
						{Key: "combiner"},
					},
					Inputs: map[string]msgpack.EncodedJSON{
						"src1":     {"type": "src1"},
						"src2":     {"type": "src2"},
						"combiner": {"type": "combiner"},
					},
					Edges: graph.Edges{
						{
							Source: ir.Handle{
								Node:  "src1",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{Node: "combiner", Param: "a"},
						},
						{
							Source: ir.Handle{
								Node:  "src2",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{Node: "combiner", Param: "c"},
						},
						// "b" is unconnected, should use default value 20
					},
				}
				ir, diagnostics := graph.Analyze(ctx, g, nil)
				Expect(diagnostics).To(HaveNoDiagnostics())
				s := MustSucceed(node.New(ir))
				src1 := s.Node("src1")
				src2 := s.Node("src2")
				combiner := s.Node("combiner")
				*src1.Output(0) = telem.NewSeriesV[int64](100)
				*src1.OutputTime(0) = telem.NewSeriesSecondsTSV(5)
				src1.MarkFresh(0)
				*src2.Output(0) = telem.NewSeriesV[int64](300)
				*src2.OutputTime(0) = telem.NewSeriesSecondsTSV(5)
				src2.MarkFresh(0)
				Expect(combiner.RefreshInputs()).To(BeTrue())
				Expect(
					combiner.Input(0),
				).To(MatchSeries(telem.NewSeriesV[int64](100)))
				Expect(
					combiner.Input(1),
				).To(MatchSeries(telem.NewSeriesV[int64](20)))
				Expect(
					combiner.Input(2),
				).To(MatchSeries(telem.NewSeriesV[int64](300)))
			},
		)

		It("Should allow default values with different types", func(ctx SpecContext) {
			g := graph.Graph{
				Functions: []ir.Function{
					{
						Key: "data",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F32()},
						},
					},
					{
						Key: "processor",
						Inputs: types.Params{
							{Name: "data", Type: types.F32()},
							{Name: "enabled", Type: types.U8(), Value: uint8(1)},
							{Name: "threshold", Type: types.I32(), Value: int32(50)},
						},
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F32()},
						},
					},
				},
				Nodes: []graph.Node{
					{Key: "data"},
					{Key: "processor"},
				},
				Inputs: map[string]msgpack.EncodedJSON{
					"data":      {"type": "data"},
					"processor": {"type": "processor"},
				},
				Edges: graph.Edges{
					{
						Source: ir.Handle{Node: "data", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "processor", Param: "data"},
					},
				},
			}
			ir, diagnostics := graph.Analyze(ctx, g, nil)
			Expect(diagnostics).To(HaveNoDiagnostics())
			s := MustSucceed(node.New(ir))
			data := s.Node("data")
			processor := s.Node("processor")
			*data.Output(0) = telem.NewSeriesV[float32](42.5)
			*data.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
			data.MarkFresh(0)
			Expect(processor.RefreshInputs()).To(BeTrue())
			Expect(
				processor.Input(0),
			).To(MatchSeries(telem.NewSeriesV[float32](42.5)))
			Expect(processor.Input(1)).To(MatchSeries(telem.NewSeriesV[uint8](1)))
			Expect(
				processor.Input(2),
			).To(MatchSeries(telem.NewSeriesV[int32](50)))
		})

		It(
			"Should persist default values across multiple executions",
			func(ctx SpecContext) {
				g := graph.Graph{
					Functions: []ir.Function{
						{
							Key: "source",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.U32()},
							},
						},
						{
							Key: "processor",
							Inputs: types.Params{
								{Name: "value", Type: types.U32()},
								{Name: "offset", Type: types.U32(), Value: uint32(100)},
							},
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.U32()},
							},
						},
					},
					Nodes: []graph.Node{
						{Key: "source"},
						{Key: "processor"},
					},
					Inputs: map[string]msgpack.EncodedJSON{
						"source":    {"type": "source"},
						"processor": {"type": "processor"},
					},
					Edges: graph.Edges{
						{
							Source: ir.Handle{
								Node:  "source",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{Node: "processor", Param: "value"},
						},
						// "offset" is unconnected, will use default
					},
				}
				ir, diagnostics := graph.Analyze(ctx, g, nil)
				Expect(diagnostics).To(HaveNoDiagnostics())
				s := MustSucceed(node.New(ir))
				source := s.Node("source")
				processor := s.Node("processor")
				// First execution with data at t=5
				*source.Output(0) = telem.NewSeriesV[uint32](10)
				*source.OutputTime(0) = telem.NewSeriesSecondsTSV(5)
				source.MarkFresh(0)
				Expect(processor.RefreshInputs()).To(BeTrue())
				Expect(
					processor.Input(0),
				).To(MatchSeries(telem.NewSeriesV[uint32](10)))
				Expect(
					processor.Input(1),
				).To(MatchSeries(telem.NewSeriesV[uint32](100)))
				// Second execution with new data at t=10 - default should persist
				*source.Output(0) = telem.NewSeriesV[uint32](20)
				*source.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
				source.MarkFresh(0)
				Expect(processor.RefreshInputs()).To(BeTrue())
				Expect(
					processor.Input(0),
				).To(MatchSeries(telem.NewSeriesV[uint32](20)))
				Expect(
					processor.Input(1),
				).To(MatchSeries(telem.NewSeriesV[uint32](100)))
				// Third execution with new data at t=15 - default should still persist
				*source.Output(0) = telem.NewSeriesV[uint32](30)
				*source.OutputTime(0) = telem.NewSeriesSecondsTSV(15)
				source.MarkFresh(0)
				Expect(processor.RefreshInputs()).To(BeTrue())
				Expect(
					processor.Input(0),
				).To(MatchSeries(telem.NewSeriesV[uint32](30)))
				Expect(
					processor.Input(1),
				).To(MatchSeries(telem.NewSeriesV[uint32](100)))
				// No new data - should not trigger
				Expect(processor.RefreshInputs()).To(BeFalse())
			},
		)

		It(
			"Should handle optional input with zero value as default",
			func(ctx SpecContext) {
				g := graph.Graph{
					Functions: []ir.Function{
						{
							Key: "input",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I32()},
							},
						},
						{
							Key: "adder",
							Inputs: types.Params{
								{Name: "base", Type: types.I32()},
								{Name: "offset", Type: types.I32(), Value: int32(0)},
							},
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I32()},
							},
						},
					},
					Nodes: []graph.Node{
						{Key: "input"},
						{Key: "adder"},
					},
					Inputs: map[string]msgpack.EncodedJSON{
						"input": {"type": "input"},
						"adder": {"type": "adder"},
					},
					Edges: graph.Edges{
						{
							Source: ir.Handle{
								Node:  "input",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{Node: "adder", Param: "base"},
						},
					},
				}
				ir, diagnostics := graph.Analyze(ctx, g, nil)
				Expect(diagnostics).To(HaveNoDiagnostics())
				s := MustSucceed(node.New(ir))
				input := s.Node("input")
				adder := s.Node("adder")
				*input.Output(0) = telem.NewSeriesV[int32](50)
				*input.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
				input.MarkFresh(0)
				Expect(adder.RefreshInputs()).To(BeTrue())
				Expect(
					adder.Input(0),
				).To(MatchSeries(telem.NewSeriesV[int32](50)))
				Expect(adder.Input(1)).To(MatchSeries(telem.NewSeriesV[int32](0)))
			},
		)

		It("Should handle node with only optional inputs", func(ctx SpecContext) {
			g := graph.Graph{
				Functions: []ir.Function{
					{
						Key: "generator",
						Inputs: types.Params{
							{Name: "seed", Type: types.I64(), Value: int64(42)},
							{Name: "multiplier", Type: types.I64(), Value: int64(7)},
						},
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.I64()},
						},
					},
				},
				Nodes: []graph.Node{
					{Key: "generator"},
				},
				Inputs: map[string]msgpack.EncodedJSON{
					"generator": {"type": "generator"},
				},
				Edges: graph.Edges{},
			}
			ir, diagnostics := graph.Analyze(ctx, g, nil)
			Expect(diagnostics).To(HaveNoDiagnostics())
			s := MustSucceed(node.New(ir))
			generator := s.Node("generator")
			Expect(generator.RefreshInputs()).To(BeTrue())
			Expect(
				generator.Input(0),
			).To(MatchSeries(telem.NewSeriesV[int64](42)))
			Expect(generator.Input(1)).To(MatchSeries(telem.NewSeriesV[int64](7)))
		})
	})

	Describe("IsOutputTruthy", func() {
		// Use string literal "output" to avoid shadowing ir package constant
		const outputParam = "output"

		Describe("isSeriesTruthy helper", func() {
			newOutputNode := func(ctx SpecContext, t types.Type) *node.State {
				GinkgoHelper()
				g := graph.Graph{
					Nodes:  []graph.Node{{Key: "test"}},
					Inputs: map[string]msgpack.EncodedJSON{"test": {"type": "test"}},
					Functions: []ir.Function{{
						Key:     "test",
						Outputs: types.Params{{Name: outputParam, Type: t}},
					}},
				}
				prog, diagnostics := graph.Analyze(ctx, g, nil)
				Expect(diagnostics).To(HaveNoDiagnostics())
				return MustSucceed(node.New(prog)).Node("test")
			}

			It("Should return false for empty series", func(ctx SpecContext) {
				n := newOutputNode(ctx, types.F32())
				// Output is initialized but empty
				*n.Output(0) = telem.Series{DataType: telem.Float32T}
				Expect(n.IsOutputTruthy(0)).To(BeFalse())
			})

			It(
				"Should return false for series with last element 0 (float64)",
				func(ctx SpecContext) {
					n := newOutputNode(ctx, types.F64())
					*n.Output(0) = telem.NewSeriesV(1.0, 2.0, 0.0)
					Expect(n.IsOutputTruthy(0)).To(BeFalse())
				},
			)

			It(
				"Should return true for series with last element non-zero (float64)",
				func(ctx SpecContext) {
					n := newOutputNode(ctx, types.F64())
					*n.Output(0) = telem.NewSeriesV(0.0, 0.0, 3.14)
					Expect(n.IsOutputTruthy(0)).To(BeTrue())
				},
			)

			It(
				"Should return false for series with last element 0 (uint8)",
				func(ctx SpecContext) {
					n := newOutputNode(ctx, types.U8())
					*n.Output(0) = telem.NewSeriesV[uint8](1, 1, 0)
					Expect(n.IsOutputTruthy(0)).To(BeFalse())
				},
			)

			It(
				"Should return true for series with last element non-zero (uint8)",
				func(ctx SpecContext) {
					n := newOutputNode(ctx, types.U8())
					*n.Output(0) = telem.NewSeriesV[uint8](0, 0, 1)
					Expect(n.IsOutputTruthy(0)).To(BeTrue())
				},
			)

			DescribeTable("bool series truthiness follows the last element",
				func(ctx SpecContext, last bool) {
					n := newOutputNode(ctx, types.Bool())
					*n.Output(0) = telem.NewSeriesV(!last, last)
					Expect(n.IsOutputTruthy(0)).To(Equal(last))
				},
				Entry("true last element", true),
				Entry("false last element", false),
			)

			It(
				"Should return false for series with last element 0 (int32)",
				func(ctx SpecContext) {
					n := newOutputNode(ctx, types.I32())
					*n.Output(0) = telem.NewSeriesV[int32](42, -10, 0)
					Expect(n.IsOutputTruthy(0)).To(BeFalse())
				},
			)

			It(
				"Should return true for series with last element non-zero (int32)",
				func(ctx SpecContext) {
					n := newOutputNode(ctx, types.I32())
					*n.Output(0) = telem.NewSeriesV[int32](0, 0, -42)
					Expect(n.IsOutputTruthy(0)).To(BeTrue())
				},
			)

			It(
				"Should return false for out-of-range output ordinal",
				func(ctx SpecContext) {
					n := newOutputNode(ctx, types.F32())
					*n.Output(0) = telem.NewSeriesV[float32](1.0)
					Expect(n.IsOutputTruthy(-1)).To(BeFalse())
					Expect(n.IsOutputTruthy(7)).To(BeFalse())
				},
			)

			It("Should check the last element only", func(ctx SpecContext) {
				n := newOutputNode(ctx, types.I64())
				// Many truthy values followed by falsy
				*n.Output(0) = telem.NewSeriesV[int64](100, 200, 300, 0)
				Expect(n.IsOutputTruthy(0)).To(BeFalse())
				// Many falsy values followed by truthy
				*n.Output(0) = telem.NewSeriesV[int64](0, 0, 0, 42)
				Expect(n.IsOutputTruthy(0)).To(BeTrue())
			})

			It("Should handle timestamp type", func(ctx SpecContext) {
				n := newOutputNode(ctx, types.TimeStamp())
				*n.Output(0) = telem.NewSeriesV[telem.TimeStamp](0)
				Expect(n.IsOutputTruthy(0)).To(BeFalse())
				*n.Output(0) = telem.NewSeriesV(telem.Now())
				Expect(n.IsOutputTruthy(0)).To(BeTrue())
			})

			It(
				"Should treat a non-empty string as truthy and an empty string as falsy",
				func(ctx SpecContext) {
					n := newOutputNode(ctx, types.String())
					*n.Output(0) = telem.NewSeriesV("")
					Expect(n.IsOutputTruthy(0)).To(BeFalse())
					*n.Output(0) = telem.NewSeriesV("ox_alarm")
					Expect(n.IsOutputTruthy(0)).To(BeTrue())
				},
			)
		})
	})

	Describe("ResolveInput", func() {
		buildNode := func(ctx SpecContext) *node.State {
			GinkgoHelper()
			g := graph.Graph{
				Nodes:  []graph.Node{{Key: "n"}},
				Inputs: map[string]msgpack.EncodedJSON{"n": {"type": "n"}},
				Functions: []ir.Function{
					{
						Key: "n",
						Inputs: types.Params{
							{
								Name:  ir.DefaultInputParam,
								Type:  types.F32(),
								Value: float32(0),
							},
							{Name: "reset", Type: types.Bool(), Value: false},
						},
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F32()},
						},
					},
				},
			}
			prog, diagnostics := graph.Analyze(ctx, g, nil)
			Expect(diagnostics).To(HaveNoDiagnostics())
			return MustSucceed(node.New(prog)).Node("n")
		}

		It("Should return the position of a present input", func(ctx SpecContext) {
			n := buildNode(ctx)
			Expect(MustSucceed(n.ResolveInput(ir.DefaultInputParam))).To(Equal(0))
			Expect(MustSucceed(n.ResolveInput("reset"))).To(Equal(1))
		})

		It("Should return ErrInputNotFound for an absent input", func(ctx SpecContext) {
			n := buildNode(ctx)
			Expect(n.ResolveInput("missing")).Error().
				To(MatchError(node.ErrInputNotFound))
		})
	})

	Describe("Reset", func() {
		It("Should not panic on a node with inputs and outputs", func(ctx SpecContext) {
			g := graph.Graph{
				Nodes: []graph.Node{
					{Key: "src"},
					{Key: "target"},
				},
				Inputs: map[string]msgpack.EncodedJSON{
					"src":    {"type": "src"},
					"target": {"type": "target"},
				},
				Edges: graph.Edges{{
					Source: ir.Handle{Node: "src", Param: ir.DefaultOutputParam},
					Target: ir.Handle{Node: "target", Param: "x"},
				}},
				Functions: []ir.Function{
					{
						Key: "src",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.I64()},
						},
					},
					{
						Key:    "target",
						Inputs: types.Params{{Name: "x", Type: types.I64()}},
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.I64()},
						},
					},
				},
			}
			prog, diagnostics := graph.Analyze(ctx, g, nil)
			Expect(diagnostics).To(HaveNoDiagnostics())
			s := MustSucceed(node.New(prog))
			n := s.Node("target")
			Expect(func() { n.Reset(node.Context{}) }).ToNot(Panic())
		})

		It(
			"Should re-arm literal-valued inputs so the node re-runs",
			func(ctx SpecContext) {
				g := graph.Graph{
					Functions: []ir.Function{
						{
							Key: "generator",
							Inputs: types.Params{
								{Name: "start", Type: types.I64(), Value: int64(42)},
							},
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I64()},
							},
						},
					},
					Nodes: []graph.Node{{Key: "generator"}},
					Inputs: map[string]msgpack.EncodedJSON{
						"generator": {"type": "generator"},
					},
				}
				prog, diagnostics := graph.Analyze(ctx, g, nil)
				Expect(diagnostics).To(HaveNoDiagnostics())
				n := MustSucceed(node.New(prog)).Node("generator")
				Expect(n.RefreshInputs()).To(BeTrue())
				Expect(n.RefreshInputs()).To(BeFalse())
				n.Reset(node.Context{})
				Expect(n.RefreshInputs()).To(BeTrue())
			},
		)

		It(
			"Should not re-arm a consumed edge-fed input",
			func(ctx SpecContext) {
				g := graph.Graph{
					Functions: []ir.Function{
						{
							Key: "src",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I64()},
							},
						},
						{
							Key: "dst",
							Inputs: types.Params{
								{Name: ir.DefaultInputParam, Type: types.I64()},
							},
						},
					},
					Nodes: []graph.Node{{Key: "src"}, {Key: "dst"}},
					Inputs: map[string]msgpack.EncodedJSON{
						"src": {"type": "src"},
						"dst": {"type": "dst"},
					},
					Edges: graph.Edges{{
						Source: ir.Handle{Node: "src", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "dst", Param: ir.DefaultInputParam},
					}},
				}
				prog, diagnostics := graph.Analyze(ctx, g, nil)
				Expect(diagnostics).To(HaveNoDiagnostics())
				s := MustSucceed(node.New(prog))
				src, dst := s.Node("src"), s.Node("dst")
				*src.Output(0) = telem.NewSeriesV[int64](1)
				*src.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
				src.MarkFresh(0)
				Expect(dst.RefreshInputs()).To(BeTrue())
				dst.Reset(node.Context{})
				Expect(dst.RefreshInputs()).To(BeFalse())
				*src.Output(0) = telem.NewSeriesV[int64](2)
				*src.OutputTime(0) = telem.NewSeriesSecondsTSV(20)
				src.MarkFresh(0)
				Expect(dst.RefreshInputs()).To(BeTrue())
			},
		)

		It(
			"Should not re-arm a literal on a node that also has an edge-fed input",
			func() {
				prog := ir.IR{
					Nodes: ir.Nodes{
						{
							Key:  "src",
							Type: "f",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I64()},
							},
						},
						{
							Key:  "dst",
							Type: "f",
							Inputs: types.Params{
								{Name: "a", Type: types.I64(), Value: int64(5)},
								{Name: "b", Type: types.I64()},
							},
						},
					},
					Edges: ir.Edges{{
						Source: ir.Handle{Node: "src", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "dst", Param: "b"},
					}},
				}
				s := MustSucceed(node.New(prog))
				src, dst := s.Node("src"), s.Node("dst")
				*src.Output(0) = telem.NewSeriesV[int64](1)
				*src.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
				src.MarkFresh(0)
				Expect(dst.RefreshInputs()).To(BeTrue())
				dst.Reset(node.Context{})
				Expect(dst.RefreshInputs()).To(BeFalse())
				*src.Output(0) = telem.NewSeriesV[int64](2)
				*src.OutputTime(0) = telem.NewSeriesSecondsTSV(20)
				src.MarkFresh(0)
				Expect(dst.RefreshInputs()).To(BeTrue())
			},
		)

		It(
			"Should not re-arm a consumed variable register read",
			func(ctx SpecContext) {
				g := graph.Graph{
					Functions: []ir.Function{
						{
							Key: "variable",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I32()},
							},
						},
						{
							Key: "dst",
							Inputs: types.Params{
								{Name: ir.DefaultInputParam, Type: types.I32()},
							},
						},
					},
					Nodes: []graph.Node{{Key: "v"}, {Key: "reader"}},
					Inputs: map[string]msgpack.EncodedJSON{
						"v":      {"type": "variable"},
						"reader": {"type": "dst"},
					},
					Edges: graph.Edges{{
						Source: ir.Handle{Node: "v", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "reader", Param: ir.DefaultInputParam},
					}},
				}
				prog, diagnostics := graph.Analyze(ctx, g, nil)
				Expect(diagnostics).To(HaveNoDiagnostics())
				s := MustSucceed(node.New(prog))
				v, reader := s.Node("v"), s.Node("reader")
				*v.Output(0) = telem.NewSeriesV[int32](1)
				*v.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
				v.MarkFresh(0)
				Expect(reader.RefreshInputs()).To(BeTrue())
				reader.Reset(node.Context{})
				Expect(reader.RefreshInputs()).To(BeFalse())
				*v.Output(0) = telem.NewSeriesV[int32](2)
				*v.OutputTime(0) = telem.NewSeriesSecondsTSV(20)
				v.MarkFresh(0)
				Expect(reader.RefreshInputs()).To(BeTrue())
			},
		)

		It("Should re-arm a self-write feeder only on Reset", func() {
			// A reader writing back into its source variable is a cycle the
			// analyzer rejects, so build the IR directly.
			inter := ir.IR{
				Nodes: ir.Nodes{
					{
						Key:  "v",
						Type: "variable",
						Inputs: types.Params{
							{Name: ir.DefaultInputParam, Type: types.I32()},
						},
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.I32()},
						},
					},
					{
						Key:  "reader",
						Type: "f",
						Inputs: types.Params{
							{Name: ir.DefaultInputParam, Type: types.I32()},
						},
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.I32()},
						},
					},
				},
				Edges: ir.Edges{
					{
						Source: ir.Handle{Node: "v", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "reader", Param: ir.DefaultInputParam},
					},
					{
						Source: ir.Handle{Node: "reader", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "v", Param: ir.DefaultInputParam},
					},
				},
			}
			s := MustSucceed(node.New(inter))
			v, reader := s.Node("v"), s.Node("reader")
			*v.Output(0) = telem.NewSeriesV[int32](1)
			*v.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
			v.MarkFresh(0)
			Expect(reader.RefreshInputs()).To(BeTrue())
			*v.Output(0) = telem.NewSeriesV[int32](2)
			*v.OutputTime(0) = telem.NewSeriesSecondsTSV(20)
			v.MarkFresh(0)
			Expect(reader.RefreshInputs()).To(BeFalse())
			reader.Reset(node.Context{})
			Expect(reader.RefreshInputs()).To(BeTrue())
		})

		It("Should re-arm the trigger of a node that feeds the variable it reads "+
			"only on Reset", func() {
			value := func(name string) types.Params {
				return types.Params{{Name: name, Type: types.I32()}}
			}
			s := MustSucceed(node.New(ir.IR{
				Nodes: ir.Nodes{
					{
						Key:     "trigger",
						Type:    "trigger",
						Outputs: value(ir.DefaultOutputParam),
					},
					{
						Key:     "v",
						Type:    "stateful_variable",
						Inputs:  value(ir.DefaultInputParam),
						Outputs: value(ir.DefaultOutputParam),
					},
					{
						Key:  "feeder",
						Type: "f",
						Inputs: types.Params{{
							Name:  "count",
							Type:  types.VarRef(types.I32(), "v"),
							Value: int32(0),
						}},
						Outputs: value(ir.DefaultOutputParam),
					},
				},
				Edges: ir.Edges{
					{
						Source: ir.Handle{
							Node:  "trigger",
							Param: ir.DefaultOutputParam,
						},
						Target: ir.Handle{Node: "feeder", Param: ir.DefaultInputParam},
					},
					{
						Source: ir.Handle{Node: "feeder", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "v", Param: ir.DefaultInputParam},
					},
				},
			}))
			trigger, feeder := s.Node("trigger"), s.Node("feeder")
			fire := func(second telem.TimeStamp) {
				*trigger.Output(0) = telem.NewSeriesV[int32](1)
				*trigger.OutputTime(0) = telem.NewSeriesSecondsTSV(second)
				trigger.MarkFresh(0)
			}
			fire(10)
			Expect(feeder.RefreshInputs()).To(BeTrue())
			fire(20)
			Expect(feeder.RefreshInputs()).To(BeFalse())
			feeder.Reset(node.Context{})
			Expect(feeder.RefreshInputs()).To(BeTrue())
		})

		It(
			"Should absorb a derived variable's pending data so only later values fire",
			func(ctx SpecContext) {
				g := graph.Graph{
					Functions: []ir.Function{
						{
							Key: "feeder",
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I32()},
							},
						},
						{
							Key: "variable",
							Inputs: types.Params{
								{Name: ir.DefaultInputParam, Type: types.I32()},
							},
							Outputs: types.Params{
								{Name: ir.DefaultOutputParam, Type: types.I32()},
							},
						},
						{
							Key: "dst",
							Inputs: types.Params{
								{Name: ir.DefaultInputParam, Type: types.I32()},
							},
						},
					},
					Nodes: []graph.Node{{Key: "feeder"}, {Key: "v"}, {Key: "reader"}},
					Inputs: map[string]msgpack.EncodedJSON{
						"feeder": {"type": "feeder"},
						"v":      {"type": "variable"},
						"reader": {"type": "dst"},
					},
					Edges: graph.Edges{
						{
							Source: ir.Handle{
								Node:  "feeder",
								Param: ir.DefaultOutputParam,
							},
							Target: ir.Handle{Node: "v", Param: ir.DefaultInputParam},
						},
						{
							Source: ir.Handle{Node: "v", Param: ir.DefaultOutputParam},
							Target: ir.Handle{
								Node:  "reader",
								Param: ir.DefaultInputParam,
							},
						},
					},
				}
				prog, diagnostics := graph.Analyze(ctx, g, nil)
				Expect(diagnostics).To(HaveNoDiagnostics())
				s := MustSucceed(node.New(prog))
				v, reader := s.Node("v"), s.Node("reader")
				*v.Output(0) = telem.NewSeriesV[int32](1)
				*v.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
				v.MarkFresh(0)
				reader.Reset(node.Context{})
				Expect(reader.RefreshInputs()).To(BeFalse())
				*v.Output(0) = telem.NewSeriesV[int32](2)
				*v.OutputTime(0) = telem.NewSeriesSecondsTSV(20)
				v.MarkFresh(0)
				Expect(reader.RefreshInputs()).To(BeTrue())
			},
		)
	})

	Describe("New", func() {
		It(
			"Should initialize output storage with the declared data types",
			func(ctx SpecContext) {
				s := newLinkedState(ctx)
				src := s.Node("src")
				Expect(src.Output(0).DataType).To(Equal(telem.Int32T))
				Expect(src.Output(0).Len()).To(BeZero())
				Expect(src.OutputTime(0).DataType).To(Equal(telem.TimestampT))
			},
		)
	})

	Describe("Input and InputTime", func() {
		It(
			"Should expose the aligned data and time after a refresh",
			func(ctx SpecContext) {
				s := newLinkedState(ctx)
				src, dst := s.Node("src"), s.Node("dst")
				*src.Output(0) = telem.NewSeriesV[int32](3)
				*src.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
				src.MarkFresh(0)
				Expect(dst.RefreshInputs()).To(BeTrue())
				Expect(dst.Input(0)).To(MatchSeries(telem.NewSeriesV[int32](3)))
				Expect(
					dst.InputTime(0),
				).To(MatchSeries(telem.NewSeriesSecondsTSV(10)))
			},
		)
	})

	Describe("RefSourced and RefInput", func() {
		It(
			"Should report an edge-fed reference input as sourced",
			func(ctx SpecContext) {
				s := newRefState(ctx)
				Expect(s.Node("reader").RefSourced(0)).To(BeTrue())
			},
		)

		It(
			"Should return the source series for an edge-fed reference input",
			func(ctx SpecContext) {
				s := newRefState(ctx)
				reg, reader := s.Node("reg"), s.Node("reader")
				*reg.Output(0) = telem.NewSeriesV[uint32](7)
				Expect(
					reader.RefInput(0),
				).To(MatchSeries(telem.NewSeriesV[uint32](7)))
			},
		)

		It(
			"Should report a reference input with no edge as having no source",
			func() {
				inter := ir.IR{Nodes: ir.Nodes{{
					Key:  "reader",
					Type: "reader",
					Inputs: types.Params{
						{Name: "channel", Type: types.Chan(types.F32())},
					},
				}}}
				reader := MustSucceed(node.New(inter)).Node("reader")
				Expect(reader.RefSourced(0)).To(BeFalse())
				Expect(reader.RefInput(0).Len()).To(BeZero())
			},
		)

		It(
			"Should report false for data inputs and out-of-range indexes",
			func(ctx SpecContext) {
				s := newRefState(ctx)
				reader := s.Node("reader")
				Expect(reader.RefSourced(1)).To(BeFalse())
				Expect(reader.RefSourced(-1)).To(BeFalse())
				Expect(reader.RefSourced(9)).To(BeFalse())
				Expect(reader.RefInput(1).Len()).To(BeZero())
				Expect(reader.RefInput(9).Len()).To(BeZero())
			},
		)
	})

	Describe("AbsorbInputs", func() {
		It(
			"Should mark inputs consumed at the current source revision",
			func(ctx SpecContext) {
				s := newLinkedState(ctx)
				src, dst := s.Node("src"), s.Node("dst")
				*src.Output(0) = telem.NewSeriesV[int32](1)
				*src.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
				src.MarkFresh(0)
				dst.AbsorbInputs()
				Expect(dst.RefreshInputs()).To(BeFalse())
				*src.Output(0) = telem.NewSeriesV[int32](2)
				*src.OutputTime(0) = telem.NewSeriesSecondsTSV(20)
				src.MarkFresh(0)
				Expect(dst.RefreshInputs()).To(BeTrue())
				Expect(dst.Input(0)).To(MatchSeries(telem.NewSeriesV[int32](2)))
			},
		)

		It(
			"Should still fire for data arriving after an empty absorb",
			func(ctx SpecContext) {
				s := newLinkedState(ctx)
				src, dst := s.Node("src"), s.Node("dst")
				dst.AbsorbInputs()
				*src.Output(0) = telem.NewSeriesV[int32](1)
				*src.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
				src.MarkFresh(0)
				Expect(dst.RefreshInputs()).To(BeTrue())
			},
		)

		It("Should mark every data input consumed", func(ctx SpecContext) {
			s := newPairState(ctx)
			a, b, target := s.Node("a"), s.Node("b"), s.Node("target")
			*a.Output(0) = telem.NewSeriesV[int32](1)
			*a.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
			a.MarkFresh(0)
			*b.Output(0) = telem.NewSeriesV[int32](2)
			*b.OutputTime(0) = telem.NewSeriesSecondsTSV(20)
			b.MarkFresh(0)
			target.AbsorbInputs()
			Expect(target.RefreshInputs()).To(BeFalse())
			*a.Output(0) = telem.NewSeriesV[int32](3)
			*a.OutputTime(0) = telem.NewSeriesSecondsTSV(30)
			a.MarkFresh(0)
			Expect(target.RefreshInputs()).To(BeTrue())
		})
	})

	Describe("ConsumeInput", func() {
		It("Should return unconsumed data and mark it consumed", func(ctx SpecContext) {
			s := newLinkedState(ctx)
			src, dst := s.Node("src"), s.Node("dst")
			*src.Output(0) = telem.NewSeriesV[int32](1)
			*src.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
			src.MarkFresh(0)
			data, _, ok := dst.ConsumeInput(0)
			Expect(ok).To(BeTrue())
			Expect(data).To(MatchSeries(telem.NewSeriesV[int32](1)))
			_, _, ok = dst.ConsumeInput(0)
			Expect(ok).To(BeFalse())
			*src.Output(0) = telem.NewSeriesV[int32](2)
			*src.OutputTime(0) = telem.NewSeriesSecondsTSV(20)
			src.MarkFresh(0)
			data, _, ok = dst.ConsumeInput(0)
			Expect(ok).To(BeTrue())
			Expect(data).To(MatchSeries(telem.NewSeriesV[int32](2)))
		})

		It("Should return the stamps of the data it consumes", func(ctx SpecContext) {
			s := newLinkedState(ctx)
			src, dst := s.Node("src"), s.Node("dst")
			*src.Output(0) = telem.NewSeriesV[int32](1, 2)
			*src.OutputTime(0) = telem.NewSeriesSecondsTSV(10, 11)
			src.MarkFresh(0)
			_, stamps, ok := dst.ConsumeInput(0)
			Expect(ok).To(BeTrue())
			Expect(stamps).To(MatchSeries(telem.NewSeriesSecondsTSV(10, 11)))
		})

		It(
			"Should leave nothing for RefreshInputs after consuming",
			func(ctx SpecContext) {
				s := newLinkedState(ctx)
				src, dst := s.Node("src"), s.Node("dst")
				*src.Output(0) = telem.NewSeriesV[int32](1)
				*src.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
				src.MarkFresh(0)
				data, _, ok := dst.ConsumeInput(0)
				Expect(ok).To(BeTrue())
				Expect(data).To(MatchSeries(telem.NewSeriesV[int32](1)))
				Expect(dst.RefreshInputs()).To(BeFalse())
			},
		)

		It("Should return false when the input has no data", func(ctx SpecContext) {
			s := newLinkedState(ctx)
			_, _, ok := s.Node("dst").ConsumeInput(0)
			Expect(ok).To(BeFalse())
		})

		It("Should return false for an out-of-range index", func(ctx SpecContext) {
			s := newLinkedState(ctx)
			dst := s.Node("dst")
			_, _, ok := dst.ConsumeInput(-1)
			Expect(ok).To(BeFalse())
			_, _, ok = dst.ConsumeInput(9)
			Expect(ok).To(BeFalse())
		})

		It("Should return false for a reference input", func(ctx SpecContext) {
			s := newRefState(ctx)
			reg, reader := s.Node("reg"), s.Node("reader")
			*reg.Output(0) = telem.NewSeriesV[uint32](7)
			_, _, ok := reader.ConsumeInput(0)
			Expect(ok).To(BeFalse())
		})
	})

	Describe("LastChanged", func() {
		It(
			"Should return the most recently changed input and consume every input",
			func(ctx SpecContext) {
				s := newPairState(ctx)
				a, b, target := s.Node("a"), s.Node("b"), s.Node("target")
				*a.Output(0) = telem.NewSeriesV[int32](1)
				*a.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
				a.MarkFresh(0)
				*b.Output(0) = telem.NewSeriesV[int32](2)
				*b.OutputTime(0) = telem.NewSeriesSecondsTSV(20)
				b.MarkFresh(0)
				Expect(MustBeOK(target.LastChanged())).
					To(MatchSeries(telem.NewSeriesV[int32](2)))
				_, ok := target.LastChanged()
				Expect(ok).To(BeFalse())
			},
		)

		It("Should return false when no input has data", func(ctx SpecContext) {
			s := newPairState(ctx)
			_, ok := s.Node("target").LastChanged()
			Expect(ok).To(BeFalse())
		})

		It("Should skip reference inputs", func(ctx SpecContext) {
			s := newRefState(ctx)
			reg, reader := s.Node("reg"), s.Node("reader")
			*reg.Output(0) = telem.NewSeriesV[uint32](7)
			*reg.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
			reg.MarkFresh(0)
			// Only the defaulted data input is eligible; the reference never is.
			Expect(MustBeOK(reader.LastChanged())).
				To(MatchSeries(telem.NewSeriesV[float32](0)))
			_, ok := reader.LastChanged()
			Expect(ok).To(BeFalse())
		})
	})

	Describe("TimeSourceIdx and StampCycle", func() {
		literalAndEdge := func(literalValue any) ir.IR {
			return ir.IR{
				Nodes: ir.Nodes{
					{
						Key:  "src",
						Type: "f",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.I64()},
						},
					},
					{
						Key:  "sink",
						Type: "f",
						Inputs: types.Params{
							{Name: "a", Type: types.I64(), Value: literalValue},
							{Name: "b", Type: types.I64()},
						},
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.I64()},
						},
					},
				},
				Edges: ir.Edges{{
					Source: ir.Handle{Node: "src", Param: ir.DefaultOutputParam},
					Target: ir.Handle{Node: "sink", Param: "b"},
				}},
			}
		}

		It("Should skip a literal input and pick the edge-fed one", func() {
			s := MustSucceed(node.New(literalAndEdge(int64(5))))
			src, sink := s.Node("src"), s.Node("sink")
			*src.Output(0) = telem.NewSeriesV[int64](1)
			*src.OutputTime(0) = telem.NewSeriesSecondsTSV(777)
			src.MarkFresh(0)
			Expect(sink.RefreshInputs()).To(BeTrue())
			Expect(sink.TimeSourceIdx()).To(Equal(1))
		})

		It("Should report that only the edge-fed input has time", func() {
			s := MustSucceed(node.New(literalAndEdge(int64(5))))
			src, sink := s.Node("src"), s.Node("sink")
			*src.Output(0) = telem.NewSeriesV[int64](1)
			*src.OutputTime(0) = telem.NewSeriesSecondsTSV(777)
			src.MarkFresh(0)
			Expect(sink.RefreshInputs()).To(BeTrue())
			Expect(sink.HasTime(0)).To(BeFalse())
			Expect(sink.HasTime(1)).To(BeTrue())
		})

		It("Should pick the longest input when several are edge-fed", func() {
			inter := ir.IR{
				Nodes: ir.Nodes{
					{
						Key:  "short",
						Type: "f",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.I64()},
						},
					},
					{
						Key:  "long",
						Type: "f",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.I64()},
						},
					},
					{
						Key:  "sink",
						Type: "f",
						Inputs: types.Params{
							{Name: "a", Type: types.I64()},
							{Name: "b", Type: types.I64()},
						},
					},
				},
				Edges: ir.Edges{
					{
						Source: ir.Handle{
							Node:  "short",
							Param: ir.DefaultOutputParam,
						},
						Target: ir.Handle{Node: "sink", Param: "a"},
					},
					{
						Source: ir.Handle{Node: "long", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "sink", Param: "b"},
					},
				},
			}
			s := MustSucceed(node.New(inter))
			short, long, sink := s.Node("short"), s.Node("long"), s.Node("sink")
			*short.Output(0) = telem.NewSeriesV[int64](1)
			*short.OutputTime(0) = telem.NewSeriesSecondsTSV(1)
			short.MarkFresh(0)
			*long.Output(0) = telem.NewSeriesV[int64](1, 2, 3)
			*long.OutputTime(0) = telem.NewSeriesSecondsTSV(7, 8, 9)
			long.MarkFresh(0)
			Expect(sink.RefreshInputs()).To(BeTrue())
			Expect(sink.TimeSourceIdx()).To(Equal(1))
		})

		It("Should report no time source when every input is a literal", func() {
			inter := ir.IR{Nodes: ir.Nodes{{
				Key:  "sink",
				Type: "f",
				Inputs: types.Params{
					{Name: "a", Type: types.I64(), Value: int64(5)},
				},
				Outputs: types.Params{
					{Name: ir.DefaultOutputParam, Type: types.I64()},
				},
			}}}
			sink := MustSucceed(node.New(inter)).Node("sink")
			Expect(sink.RefreshInputs()).To(BeTrue())
			Expect(sink.TimeSourceIdx()).To(Equal(-1))
		})

		It("Should overwrite the output time with the cycle stamp", func() {
			inter := ir.IR{Nodes: ir.Nodes{{
				Key:  "sink",
				Type: "f",
				Outputs: types.Params{
					{Name: ir.DefaultOutputParam, Type: types.I64()},
				},
			}}}
			sink := MustSucceed(node.New(inter)).Node("sink")
			*sink.OutputTime(0) = telem.NewSeriesSecondsTSV(1, 2, 3)
			sink.StampCycle(node.Context{Now: 1234 * telem.SecondTS}, 0)
			Expect(*sink.OutputTime(0)).
				To(MatchSeries(telem.NewSeriesSecondsTSV(1234)))
		})
	})

	Describe("Emit and MarkFresh", func() {
		It("Should leave an unpublished write invisible to the reader", func(
			ctx SpecContext,
		) {
			s := newLinkedState(ctx)
			src, dst := s.Node("src"), s.Node("dst")
			*src.Output(0) = telem.NewSeriesV[int32](1)
			*src.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
			Expect(dst.RefreshInputs()).To(BeFalse())
		})

		It("Should make a published write visible to the reader", func(
			ctx SpecContext,
		) {
			s := newLinkedState(ctx)
			src, dst := s.Node("src"), s.Node("dst")
			*src.Output(0) = telem.NewSeriesV[int32](1)
			*src.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
			src.MarkFresh(0)
			Expect(dst.RefreshInputs()).To(BeTrue())
			Expect(dst.Input(0)).To(MatchSeries(telem.NewSeriesV[int32](1)))
		})

		It("Should wake the reader through the scheduler callback", func(
			ctx SpecContext,
		) {
			s := newLinkedState(ctx)
			src, dst := s.Node("src"), s.Node("dst")
			marked := make([]int, 0, 1)
			nodeCtx := node.Context{
				Context:     ctx,
				MarkChanged: func(i int) { marked = append(marked, i) },
			}
			*src.Output(0) = telem.NewSeriesV[int32](1)
			*src.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
			src.Emit(nodeCtx, 0)
			Expect(marked).To(Equal([]int{0}))
			Expect(dst.RefreshInputs()).To(BeTrue())
		})

		// Every producer in a cycle stamps that cycle's single timestamp, so two
		// writes one pass apart carry the same one. The reader must still see the
		// second.
		It("Should see a second write carrying the same timestamp", func(
			ctx SpecContext,
		) {
			s := newLinkedState(ctx)
			src, dst := s.Node("src"), s.Node("dst")
			*src.Output(0) = telem.NewSeriesV[int32](1)
			*src.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
			src.MarkFresh(0)
			Expect(dst.RefreshInputs()).To(BeTrue())
			Expect(dst.Input(0)).To(MatchSeries(telem.NewSeriesV[int32](1)))
			*src.Output(0) = telem.NewSeriesV[int32](2)
			*src.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
			src.MarkFresh(0)
			Expect(dst.RefreshInputs()).To(BeTrue())
			Expect(dst.Input(0)).To(MatchSeries(telem.NewSeriesV[int32](2)))
		})

		It("Should not re-fire the reader without a second publish", func(
			ctx SpecContext,
		) {
			s := newLinkedState(ctx)
			src, dst := s.Node("src"), s.Node("dst")
			*src.Output(0) = telem.NewSeriesV[int32](1)
			*src.OutputTime(0) = telem.NewSeriesSecondsTSV(10)
			src.MarkFresh(0)
			Expect(dst.RefreshInputs()).To(BeTrue())
			Expect(dst.RefreshInputs()).To(BeFalse())
		})

		It("Should reach a reader whose source carries no timestamps", func(
			ctx SpecContext,
		) {
			s := newLinkedState(ctx)
			src, dst := s.Node("src"), s.Node("dst")
			*src.Output(0) = telem.NewSeriesV[int32](5)
			src.MarkFresh(0)
			Expect(dst.RefreshInputs()).To(BeTrue())
			Expect(dst.Input(0)).To(MatchSeries(telem.NewSeriesV[int32](5)))
		})

		It("Should reach a reader when the new batch stamps earlier", func(
			ctx SpecContext,
		) {
			s := newLinkedState(ctx)
			src, dst := s.Node("src"), s.Node("dst")
			*src.Output(0) = telem.NewSeriesV[int32](1)
			*src.OutputTime(0) = telem.NewSeriesSecondsTSV(20)
			src.MarkFresh(0)
			Expect(dst.RefreshInputs()).To(BeTrue())
			*src.Output(0) = telem.NewSeriesV[int32](2)
			*src.OutputTime(0) = telem.NewSeriesSecondsTSV(5)
			src.MarkFresh(0)
			Expect(dst.RefreshInputs()).To(BeTrue())
			Expect(dst.Input(0)).To(MatchSeries(telem.NewSeriesV[int32](2)))
		})
	})

	Describe("InitInput", func() {
		It(
			"Should populate the input's source so the node fires",
			func(ctx SpecContext) {
				s := newLinkedState(ctx)
				dst := s.Node("dst")
				dst.InitInput(
					0,
					telem.NewSeriesV[int32](7),
					telem.NewSeriesSecondsTSV(5),
				)
				Expect(dst.RefreshInputs()).To(BeTrue())
				Expect(dst.Input(0)).To(MatchSeries(telem.NewSeriesV[int32](7)))
			},
		)

		It("Should ignore an out-of-range index", func(ctx SpecContext) {
			s := newLinkedState(ctx)
			dst := s.Node("dst")
			Expect(func() {
				dst.InitInput(
					9,
					telem.NewSeriesV[int32](7),
					telem.NewSeriesSecondsTSV(5),
				)
			}).ToNot(Panic())
		})
	})

	Describe("Output slots", func() {
		DescribeTable("Should give each slot the data type of its samples",
			func(t types.Type, expected telem.DataType) {
				n := ir.Node{Key: "n", Type: "source", Outputs: types.Params{
					{Name: ir.DefaultOutputParam, Type: t},
				}}
				s := MustSucceed(node.New(ir.IR{Nodes: ir.Nodes{n}}))
				Expect(s.Node("n").Output(0).DataType).To(Equal(expected))
			},
			Entry("float", types.F32(), telem.Float32T),
			Entry("channel keys", types.Chan(types.U8()), telem.Uint32T),
			Entry("whole series", types.Series(types.I16()), telem.BytesT),
		)

		It("Should fail for an output type that holds no samples", func() {
			n := ir.Node{Key: "n", Type: "source", Outputs: types.Params{
				{
					Name: ir.DefaultOutputParam,
					Type: types.Function(types.FunctionProperties{}),
				},
			}}
			Expect(node.New(ir.IR{Nodes: ir.Nodes{n}})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"node n output output has type function, which has no data type",
				)),
			))
		})
	})

	Describe("StringInput", func() {
		// build wires consumer c with a var-bound "tag" (variable node v) and a
		// literal "plain".
		build := func() *node.ProgramState {
			GinkgoHelper()
			v := ir.Node{Key: "v", Type: "variable", Outputs: types.Params{
				{Name: ir.DefaultOutputParam, Type: types.String()},
			}}
			c := ir.Node{Key: "c", Type: "consumer", Inputs: types.Params{
				{Name: "tag", Type: types.VarRef(types.String(), "v"), Value: "init"},
				{Name: "plain", Type: types.String(), Value: "cfg"},
			}}
			return MustSucceed(node.New(ir.IR{Nodes: ir.Nodes{v, c}}))
		}

		It("Should return the referenced variable's latest value", func() {
			s := build()
			*s.Node("v").Output(0) = telem.NewSeriesV("first", "live")
			Expect(s.Node("c").StringInput("tag")).To(Equal("live"))
		})

		It("Should read the declared initial before any write", func() {
			Expect(build().Node("c").StringInput("tag")).To(Equal("init"))
		})

		It("Should return a literal param's configured value", func() {
			Expect(build().Node("c").StringInput("plain")).To(Equal("cfg"))
		})

		It("Should return empty for an unknown input", func() {
			Expect(build().Node("c").StringInput("nope")).To(BeEmpty())
		})
	})

	Describe("NumericInput", func() {
		// build wires consumer c with a var-bound "gain" (variable node v) and a
		// literal "offset".
		build := func() *node.ProgramState {
			GinkgoHelper()
			v := ir.Node{Key: "v", Type: "variable", Outputs: types.Params{
				{Name: ir.DefaultOutputParam, Type: types.U8()},
			}}
			c := ir.Node{Key: "c", Type: "consumer", Inputs: types.Params{
				{Name: "gain", Type: types.VarRef(types.U8(), "v"), Value: uint8(5)},
				{Name: "offset", Type: types.U8(), Value: uint8(9)},
			}}
			return MustSucceed(node.New(ir.IR{Nodes: ir.Nodes{v, c}}))
		}

		It("Should return the referenced variable's latest value", func() {
			s := build()
			*s.Node("v").Output(0) = telem.NewSeriesV[uint8](3, 7)
			Expect(s.Node("c").NumericInput[uint8]("gain")).To(Equal(uint8(7)))
		})

		It("Should read the declared initial before any write", func() {
			Expect(build().Node("c").NumericInput[uint8]("gain")).
				To(Equal(uint8(5)))
		})

		It("Should return a literal param's configured value", func() {
			Expect(build().Node("c").NumericInput[uint8]("offset")).
				To(Equal(uint8(9)))
		})

		Describe("A variable of another unit", func() {
			unit := func(name string, scale float64) *types.Unit {
				return &types.Unit{Dimensions: types.DimTime, Scale: scale, Name: name}
			}
			// build binds "span" of c to variable v, in the units from and to.
			build := func(elem types.Type, from, to *types.Unit, initial any) *node.ProgramState {
				GinkgoHelper()
				elem.Unit = from
				ref := types.VarRef(elem, "v")
				ref.Unit = to
				v := ir.Node{Key: "v", Type: "variable", Outputs: types.Params{
					{Name: ir.DefaultOutputParam, Type: elem},
				}}
				c := ir.Node{Key: "c", Type: "consumer", Inputs: types.Params{
					{Name: "span", Type: ref, Value: initial},
				}}
				return MustSucceed(node.New(ir.IR{Nodes: ir.Nodes{v, c}}))
			}

			It("Should convert the latest value to the unit of the input", func() {
				s := build(
					types.I64(),
					unit("s", 1e9),
					unit("ns", 1),
					int64(5_000_000_000),
				)
				*s.Node("v").Output(0) = telem.NewSeriesV[int64](5, 2)
				Expect(s.Node("c").NumericInput[int64]("span")).
					To(Equal(int64(2_000_000_000)))
			})

			It("Should read the declared initial in the unit of the input", func() {
				s := build(
					types.I64(),
					unit("s", 1e9),
					unit("ns", 1),
					int64(5_000_000_000),
				)
				Expect(s.Node("c").NumericInput[int64]("span")).
					To(Equal(int64(5_000_000_000)))
			})

			It("Should keep a large integer exact", func() {
				s := build(types.I64(), unit("s", 1e9), unit("ns", 1), int64(0))
				*s.Node("v").Output(0) = telem.NewSeriesV[int64](9_007_199_255)
				Expect(s.Node("c").NumericInput[int64]("span")).
					To(Equal(int64(9_007_199_255_000_000_000)))
			})

			DescribeTable("Should wrap a value that does not fit in the smaller unit",
				func(days, want int64) {
					s := build(
						types.I64(),
						unit("day", 86400e9),
						unit("ns", 1),
						int64(0),
					)
					*s.Node("v").Output(0) = telem.NewSeriesV(days)
					Expect(s.Node("c").NumericInput[int64]("span")).To(Equal(want))
				},
				Entry("a positive value",
					int64(200_000), int64(-1_166_744_073_709_551_616)),
				Entry("a negative value",
					int64(-200_000), int64(1_166_744_073_709_551_616)),
			)

			DescribeTable("Should stop at the bounds for a factor that is not whole",
				func(inches, want int64) {
					in := &types.Unit{
						Dimensions: types.DimLength,
						Scale:      0.0254,
						Name:       "in",
					}
					mm := &types.Unit{
						Dimensions: types.DimLength,
						Scale:      1e-3,
						Name:       "mm",
					}
					s := build(types.I64(), in, mm, int64(0))
					*s.Node("v").Output(0) = telem.NewSeriesV(inches)
					Expect(s.Node("c").NumericInput[int64]("span")).To(Equal(want))
				},
				Entry("a value that fits", int64(10), int64(254)),
				Entry("a value above the maximum",
					int64(1_000_000_000_000_000_000), int64(math.MaxInt64)),
				Entry("a value below the minimum",
					int64(-1_000_000_000_000_000_000), int64(math.MinInt64)),
			)

			It("Should stop at the bounds for a factor above them", func() {
				s := build(types.I32(), unit("day", 86400e9), unit("ns", 1), int32(0))
				*s.Node("v").Output(0) = telem.NewSeriesV[int32](1)
				Expect(s.Node("c").NumericInput[int32]("span")).
					To(Equal(int32(math.MaxInt32)))
			})

			It("Should convert to a larger unit", func() {
				s := build(types.I64(), unit("ns", 1), unit("s", 1e9), int64(0))
				*s.Node("v").Output(0) = telem.NewSeriesV[int64](3_000_000_000)
				Expect(s.Node("c").NumericInput[int64]("span")).To(Equal(int64(3)))
			})

			It("Should keep an integer exact for a larger unit", func() {
				s := build(types.I64(), unit("ms", 1e6), unit("h", 3600e9), int64(0))
				*s.Node("v").Output(0) = telem.NewSeriesV[int64](3_600_000, 7_200_000)
				Expect(s.Node("c").NumericInput[int64]("span")).To(Equal(int64(2)))
			})

			It("Should convert a float", func() {
				s := build(types.F64(), unit("ms", 1e6), unit("s", 1e9), 0.0)
				*s.Node("v").Output(0) = telem.NewSeriesV(1500.0)
				Expect(s.Node("c").NumericInput[float64]("span")).To(Equal(1.5))
			})

			It("Should convert a pressure by a factor that is not whole", func() {
				bar := &types.Unit{
					Dimensions: types.DimPressure,
					Scale:      1e5,
					Name:       "bar",
				}
				psi := &types.Unit{
					Dimensions: types.DimPressure,
					Scale:      6894.76,
					Name:       "psi",
				}
				s := build(types.F64(), bar, psi, 0.0)
				*s.Node("v").Output(0) = telem.NewSeriesV(2.0)
				Expect(s.Node("c").NumericInput[float64]("span")).
					To(BeNumerically("~", 29.0075361579, 1e-9))
			})

			It("Should keep an integer length exact", func() {
				um := &types.Unit{Dimensions: types.DimLength, Scale: 1e-6, Name: "um"}
				nm := &types.Unit{Dimensions: types.DimLength, Scale: 1e-9, Name: "nm"}
				s := build(types.I64(), um, nm, int64(0))
				*s.Node("v").Output(0) = telem.NewSeriesV[int64](3)
				Expect(s.Node("c").NumericInput[int64]("span")).To(Equal(int64(3000)))
			})

			DescribeTable("Should give a time span input the period of a rate",
				func(scale float64, to *types.Unit, rate, want int64) {
					hz := &types.Unit{Dimensions: types.DimFrequency, Scale: scale}
					s := build(types.I64(), hz, to, int64(0))
					*s.Node("v").Output(0) = telem.NewSeriesV(rate)
					Expect(s.Node("c").NumericInput[int64]("span")).To(Equal(want))
				},
				Entry("hertz", 1.0, unit("ns", 1), int64(10), int64(100_000_000)),
				Entry("kilohertz", 1e3, unit("ns", 1), int64(2), int64(500_000)),
				Entry("a larger time span",
					1.0, unit("ms", 1e6), int64(10), int64(100)),
				Entry("a period that rounds up",
					1.0, unit("ns", 1), int64(60), int64(16_666_667)),
				Entry("a period that rounds down",
					1.0, unit("ns", 1), int64(3), int64(333_333_333)),
				Entry("a rate of zero", 1.0, unit("ns", 1), int64(0), int64(0)),
				Entry("a negative rate",
					1.0, unit("ns", 1), int64(-4), int64(-250_000_000)),
			)

			DescribeTable("Should give a time span input the period of a float rate",
				func(t types.Type, rate telem.Series, want int64) {
					hz := &types.Unit{Dimensions: types.DimFrequency, Scale: 1}
					s := build(t, hz, unit("ns", 1), int64(0))
					*s.Node("v").Output(0) = rate
					Expect(s.Node("c").NumericInput[int64]("span")).To(Equal(want))
				},
				Entry("an f64",
					types.F64(), telem.NewSeriesV(0.5), int64(2_000_000_000)),
				Entry("an f32",
					types.F32(), telem.NewSeriesV[float32](0.5), int64(2_000_000_000)),
				Entry("an i32",
					types.I32(), telem.NewSeriesV[int32](10), int64(100_000_000)),
				Entry("a period that rounds up",
					types.F64(), telem.NewSeriesV(1.5), int64(666_666_667)),
				Entry("a rate of zero", types.F64(), telem.NewSeriesV(0.0), int64(0)),
				Entry("a negative rate",
					types.F64(), telem.NewSeriesV(-0.5), int64(-2_000_000_000)),
				Entry("NaN", types.F64(), telem.NewSeriesV(math.NaN()), int64(0)),
				Entry("an infinite rate",
					types.F64(), telem.NewSeriesV(math.Inf(1)), int64(0)),
				Entry("a period above the range of the input",
					types.F64(), telem.NewSeriesV(1e-12), int64(math.MaxInt64)),
			)

			It("Should give a time span input a period of 0 for a value with no number",
				func() {
					hz := &types.Unit{Dimensions: types.DimFrequency, Scale: 1}
					s := build(types.F64(), hz, unit("ns", 1), int64(0))
					*s.Node("v").Output(0) = telem.NewSeriesV("fast")
					Expect(s.Node("c").NumericInput[int64]("span")).To(BeZero())
				})

			It("Should give a float time span input the period of a rate", func() {
				hz := &types.Unit{Dimensions: types.DimFrequency, Scale: 1, Name: "hz"}
				s := build(types.F64(), hz, unit("s", 1e9), 0.0)
				*s.Node("v").Output(0) = telem.NewSeriesV(4.0)
				Expect(s.Node("c").NumericInput[float64]("span")).To(Equal(0.25))
			})

			It("Should read the declared initial of a rate as its period", func() {
				hz := &types.Unit{Dimensions: types.DimFrequency, Scale: 1, Name: "hz"}
				s := build(types.I64(), hz, unit("ns", 1), int64(100_000_000))
				Expect(s.Node("c").NumericInput[int64]("span")).
					To(Equal(int64(100_000_000)))
			})
		})

		It("Should return zero for an unknown input", func() {
			Expect(build().Node("c").NumericInput[uint8]("nope")).To(BeZero())
		})

		It("Should decode a stored non-finite value", func() {
			c := ir.Node{Key: "c", Type: "consumer", Inputs: types.Params{
				{Name: "high", Type: types.F64(), Value: "Infinity"},
				{Name: "low", Type: types.F32(), Value: "-Infinity"},
				{Name: "missing", Type: types.F64(), Value: "NaN"},
			}}
			n := MustSucceed(node.New(ir.IR{Nodes: ir.Nodes{c}})).Node("c")
			Expect(n.NumericInput[float64]("high")).To(Equal(math.Inf(1)))
			Expect(n.NumericInput[float32]("low")).To(Equal(float32(math.Inf(-1))))
			Expect(math.IsNaN(n.NumericInput[float64]("missing"))).To(BeTrue())
		})
	})

	It("Should seed an unconnected input with its decoded stored value", func() {
		c := ir.Node{Key: "c", Type: "consumer", Inputs: types.Params{
			{Name: "high", Type: types.F32(), Value: "Infinity"},
		}}
		n := MustSucceed(node.New(ir.IR{Nodes: ir.Nodes{c}})).Node("c")
		Expect(n.Input(0)).To(MatchSeries(telem.NewSeriesV(float32(math.Inf(1)))))
	})
})

// newLinkedState builds src (i32 output) -> dst (i32 input) and returns the state.
func newLinkedState(ctx SpecContext) *node.ProgramState {
	GinkgoHelper()
	g := graph.Graph{
		Functions: []ir.Function{
			{
				Key:     "src",
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.I32()}},
			},
			{
				Key:    "dst",
				Inputs: types.Params{{Name: ir.DefaultInputParam, Type: types.I32()}},
			},
		},
		Nodes: []graph.Node{{Key: "src"}, {Key: "dst"}},
		Inputs: map[string]msgpack.EncodedJSON{
			"src": {"type": "src"},
			"dst": {"type": "dst"},
		},
		Edges: graph.Edges{{
			Source: ir.Handle{Node: "src", Param: ir.DefaultOutputParam},
			Target: ir.Handle{Node: "dst", Param: ir.DefaultInputParam},
		}},
	}
	prog, diagnostics := graph.Analyze(ctx, g, nil)
	Expect(diagnostics).To(HaveNoDiagnostics())
	return MustSucceed(node.New(prog))
}

// newPairState builds a and b (i32 outputs) -> target (two i32 inputs).
func newPairState(ctx SpecContext) *node.ProgramState {
	GinkgoHelper()
	g := graph.Graph{
		Functions: []ir.Function{
			{
				Key:     "a",
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.I32()}},
			},
			{
				Key:     "b",
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.I32()}},
			},
			{
				Key: "target",
				Inputs: types.Params{
					{Name: ir.LHSInputParam, Type: types.I32()},
					{Name: ir.RHSInputParam, Type: types.I32()},
				},
			},
		},
		Nodes: []graph.Node{{Key: "a"}, {Key: "b"}, {Key: "target"}},
		Inputs: map[string]msgpack.EncodedJSON{
			"a": {"type": "a"}, "b": {"type": "b"}, "target": {"type": "target"},
		},
		Edges: graph.Edges{
			{
				Source: ir.Handle{Node: "a", Param: ir.DefaultOutputParam},
				Target: ir.Handle{Node: "target", Param: ir.LHSInputParam},
			},
			{
				Source: ir.Handle{Node: "b", Param: ir.DefaultOutputParam},
				Target: ir.Handle{Node: "target", Param: ir.RHSInputParam},
			},
		},
	}
	prog, diagnostics := graph.Analyze(ctx, g, nil)
	Expect(diagnostics).To(HaveNoDiagnostics())
	return MustSucceed(node.New(prog))
}

// newRefState builds reader with a chan-typed reference input edge-fed from reg's
// chan-typed output.
func newRefState(ctx SpecContext) *node.ProgramState {
	GinkgoHelper()
	g := graph.Graph{
		Functions: []ir.Function{
			{
				Key: "reg",
				Outputs: types.Params{
					{Name: ir.DefaultOutputParam, Type: types.Chan(types.F32())},
				},
			},
			{
				Key: "reader",
				Inputs: types.Params{
					{Name: "channel", Type: types.Chan(types.F32())},
					{Name: "data", Type: types.F32(), Value: float32(0)},
				},
			},
		},
		Nodes: []graph.Node{{Key: "reg"}, {Key: "reader"}},
		Inputs: map[string]msgpack.EncodedJSON{
			"reg": {"type": "reg"}, "reader": {"type": "reader"},
		},
		Edges: graph.Edges{{
			Source: ir.Handle{Node: "reg", Param: ir.DefaultOutputParam},
			Target: ir.Handle{Node: "reader", Param: "channel"},
		}},
	}
	prog, diagnostics := graph.Analyze(ctx, g, nil)
	Expect(diagnostics).To(HaveNoDiagnostics())
	return MustSucceed(node.New(prog))
}

var _ = Describe("Gating and Absorb Edge Cases", func() {
	It(
		"Should gate a value-fed node on an edge into an undeclared param",
		func() {
			prog := ir.IR{
				Nodes: ir.Nodes{
					{
						Key: "trigger",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.U8()},
						},
					},
					{
						Key: "target",
						Inputs: types.Params{
							{Name: "value", Type: types.I64(), Value: int64(5)},
						},
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.I64()},
						},
					},
				},
				Edges: ir.Edges{{
					Source: ir.Handle{Node: "trigger", Param: ir.DefaultOutputParam},
					Target: ir.Handle{Node: "target", Param: ir.DefaultInputParam},
				}},
			}
			s := MustSucceed(node.New(prog))
			target := s.Node("target")
			Expect(target.RefreshInputs()).To(BeFalse(),
				"the gate has no data yet, so the node must not fire")
			trigger := s.Node("trigger")
			*trigger.Output(0) = telem.NewSeriesV[uint8](1)
			*trigger.OutputTime(0) = telem.NewSeriesSecondsTSV(100)
			trigger.MarkFresh(0)
			Expect(target.RefreshInputs()).To(BeTrue())
			Expect(target.RefreshInputs()).To(BeFalse())
		},
	)

	It(
		"Should skip reference and unsourced inputs when absorbing",
		func() {
			prog := ir.IR{
				Nodes: ir.Nodes{
					{
						Key:  "bind",
						Type: "variable",
						Inputs: types.Params{
							{Name: "f0", Type: types.U32(), Value: uint32(7)},
						},
						Outputs: types.Params{
							{
								Name: ir.DefaultOutputParam,
								Type: types.Chan(types.F32()),
							},
						},
					},
					{
						Key:  "reader",
						Type: "on",
						Inputs: types.Params{
							{
								Name:  "channel",
								Type:  types.Chan(types.F32()),
								Value: uint32(7),
							},
						},
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.F32()},
						},
					},
				},
				Edges: ir.Edges{
					{
						Source: ir.Handle{Node: "bind", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "reader", Param: "channel"},
					},
					{
						Source: ir.Handle{Node: "ghost", Param: ir.DefaultOutputParam},
						Target: ir.Handle{Node: "reader", Param: "gate"},
					},
				},
			}
			s := MustSucceed(node.New(prog))
			reader := s.Node("reader")
			*s.Node("bind").Output(0) = telem.NewSeriesV[uint32](9)
			reader.AbsorbInputs()
			Expect(reader.RefSourced(0)).To(BeTrue())
			Expect(reader.RefInput(0).ValueAt[uint32](-1)).To(Equal(uint32(9)))
		},
	)
})
