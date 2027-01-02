// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package analyzer_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer"
	"github.com/synnaxlabs/arc/analyzer/constraints"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("ResolveNodeTypes", func() {
	var (
		cs   *constraints.System
		diag *diagnostics.Diagnostics
	)

	BeforeEach(func() {
		cs = constraints.New()
		diag = &diagnostics.Diagnostics{}
	})

	It("Should resolve type variables across edges", func() {
		nodes := ir.Nodes{
			{
				Key:     "source",
				Type:    "on",
				Outputs: types.Params{{Name: "output", Type: types.F64()}},
			},
			{
				Key:  "stat",
				Type: "avg",
				Inputs: types.Params{
					{Name: "input", Type: types.Variable("avg_0_T", nil)},
				},
				Outputs: types.Params{
					{Name: "output", Type: types.Variable("avg_0_T", nil)},
				},
			},
		}
		edges := ir.Edges{{
			Source: ir.Handle{Node: "source", Param: "output"},
			Target: ir.Handle{Node: "stat", Param: "input"},
		}}
		Expect(analyzer.ResolveNodeTypes(nodes, edges, cs, diag)).To(BeTrue())
		Expect(diag).To(HaveNoDiagnostics())
		Expect(nodes[1].Inputs[0].Type).To(Equal(types.F64()))
		Expect(nodes[1].Outputs[0].Type).To(Equal(types.F64()))
	})

	Describe("An output in the unit of its input", func() {
		psi := types.Unit{Dimensions: types.DimPressure, Scale: 6894.757, Name: "psi"}
		bar := types.Unit{Dimensions: types.DimPressure, Scale: 1e5, Name: "bar"}
		smooth := func(key string) ir.Node {
			constraint := types.NumericConstraint()
			input := types.Variable(key+"_T", &constraint)
			return ir.Node{
				Key:    key,
				Type:   "smooth",
				Inputs: types.Params{{Name: "input", Type: input}},
				Outputs: types.Params{
					{Name: "output", Type: types.WithUnitOf(types.F64(), input)},
				},
			}
		}
		sensor := func() ir.Node {
			output := types.WithUnit(types.I32(), &psi)
			return ir.Node{
				Key:     "sensor",
				Type:    "on",
				Outputs: types.Params{{Name: "output", Type: output}},
			}
		}
		sink := func(input types.Type) ir.Node {
			return ir.Node{
				Key:    "sink",
				Type:   "sink",
				Inputs: types.Params{{Name: "input", Type: input}},
			}
		}
		connect := func(source, target string) ir.Edge {
			return ir.Edge{
				Source: ir.Handle{Node: source, Param: "output"},
				Target: ir.Handle{Node: target, Param: "input"},
			}
		}

		DescribeTable("Should reach a generic input in each edge order",
			func(edges ...ir.Edge) {
				constraint := types.NumericConstraint()
				nodes := ir.Nodes{
					sensor(),
					smooth("first"),
					smooth("second"),
					sink(types.Variable("sink_T", &constraint)),
				}
				Expect(analyzer.ResolveNodeTypes(nodes, edges, cs, diag)).To(BeTrue())
				Expect(diag).To(HaveNoDiagnostics())
				expected := types.WithUnit(types.F64(), &psi)
				Expect(nodes[1].Outputs[0].Type).To(Equal(expected))
				Expect(nodes[2].Outputs[0].Type).To(Equal(expected))
				Expect(nodes[3].Inputs[0].Type).To(Equal(expected))
			},
			Entry("from the source",
				connect("sensor", "first"),
				connect("first", "second"),
				connect("second", "sink")),
			Entry("from the sink",
				connect("second", "sink"),
				connect("first", "second"),
				connect("sensor", "first")),
		)

		DescribeTable("Should refuse an input in another unit in each edge order",
			func(edges ...ir.Edge) {
				nodes := ir.Nodes{
					sensor(),
					smooth("first"),
					sink(types.WithUnit(types.F64(), &bar)),
				}
				Expect(analyzer.ResolveNodeTypes(nodes, edges, cs, diag)).To(BeFalse())
				Expect(diag.String()).To(ContainSubstring(
					"edge from 'smooth' output 'output' to 'sink' input 'input'",
				))
			},
			Entry("from the source",
				connect("sensor", "first"), connect("first", "sink")),
			Entry("from the sink",
				connect("first", "sink"), connect("sensor", "first")),
		)

		It("Should refuse another number type before its input has a type", func() {
			nodes := ir.Nodes{sensor(), smooth("first"), sink(types.I32())}
			edges := ir.Edges{connect("first", "sink"), connect("sensor", "first")}
			Expect(analyzer.ResolveNodeTypes(nodes, edges, cs, diag)).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring(
				"type mismatch: expected i32, got f64",
			))
		})
	})

	It("Should error on missing source node", func() {
		nodes := ir.Nodes{
			{
				Key:    "target",
				Type:   "sink",
				Inputs: types.Params{{Name: "input", Type: types.F64()}},
			},
		}
		edges := ir.Edges{{
			Source: ir.Handle{Node: "nonexistent", Param: "output"},
			Target: ir.Handle{Node: "target", Param: "input"},
		}}
		Expect(analyzer.ResolveNodeTypes(nodes, edges, cs, diag)).To(BeFalse())
		Expect(
			diag.String(),
		).To(ContainSubstring("source node 'nonexistent' not found"))
	})

	It("Should error on missing source output param", func() {
		nodes := ir.Nodes{
			{
				Key:     "source",
				Type:    "on",
				Outputs: types.Params{{Name: "output", Type: types.F64()}},
			},
			{
				Key:    "target",
				Type:   "sink",
				Inputs: types.Params{{Name: "input", Type: types.F64()}},
			},
		}
		edges := ir.Edges{{
			Source: ir.Handle{Node: "source", Param: "bad_param"},
			Target: ir.Handle{Node: "target", Param: "input"},
		}}
		Expect(analyzer.ResolveNodeTypes(nodes, edges, cs, diag)).To(BeFalse())
		Expect(diag.String()).To(ContainSubstring("output 'bad_param' not found"))
	})

	It("Should error on missing target node", func() {
		nodes := ir.Nodes{
			{
				Key:     "source",
				Type:    "on",
				Outputs: types.Params{{Name: "output", Type: types.F64()}},
			},
		}
		edges := ir.Edges{{
			Source: ir.Handle{Node: "source", Param: "output"},
			Target: ir.Handle{Node: "nonexistent", Param: "input"},
		}}
		Expect(analyzer.ResolveNodeTypes(nodes, edges, cs, diag)).To(BeFalse())
		Expect(
			diag.String(),
		).To(ContainSubstring("target node 'nonexistent' not found"))
	})

	It("Should skip edges with missing target input param", func() {
		nodes := ir.Nodes{
			{
				Key:     "source",
				Type:    "on",
				Outputs: types.Params{{Name: "output", Type: types.F64()}},
			},
			{
				Key:  "target",
				Type: "func",
				Inputs: types.Params{
					{Name: "value", Type: types.F64(), Value: float64(0)},
				},
			},
		}
		edges := ir.Edges{{
			Source: ir.Handle{Node: "source", Param: "output"},
			Target: ir.Handle{Node: "target", Param: "input"},
		}}
		Expect(analyzer.ResolveNodeTypes(nodes, edges, cs, diag)).To(BeTrue())
		Expect(diag).To(HaveNoDiagnostics())
	})

	DescribeTable("Should error when a required input has no incoming edge",
		func(nodeType, name string) {
			nodes := ir.Nodes{
				{
					Key:    "sel",
					Type:   nodeType,
					Inputs: types.Params{{Name: "output", Type: types.U8()}},
				},
			}
			Expect(analyzer.ResolveNodeTypes(nodes, ir.Edges{}, cs, diag)).
				To(BeFalse())
			Expect(diag.String()).To(ContainSubstring(
				"node 'sel' (" + name + ") missing required input 'output'",
			))
		},
		Entry("of a built-in function", "select", "select"),
		Entry("of a function with the name of a built-in one", "write$user", "write"),
	)

	It("Should give a configured value the Go type of its input", func() {
		nodes := ir.Nodes{{
			Key:  "auth",
			Type: "set_authority",
			Inputs: types.Params{
				{Name: "value", Type: types.U8(), Value: 200.0},
				{Name: "channel", Type: types.WriteChan(types.F32()), Value: 42.0},
				{Name: "span", Type: types.TimeSpan(), Value: 5e9},
			},
		}}
		Expect(analyzer.ResolveNodeTypes(nodes, ir.Edges{}, cs, diag)).To(BeTrue())
		Expect(diag).To(HaveNoDiagnostics())
		Expect(nodes[0].Inputs[0].Value).To(Equal(uint8(200)))
		Expect(nodes[0].Inputs[1].Value).To(Equal(uint32(42)))
		Expect(nodes[0].Inputs[2].Value).To(Equal(5 * telem.Second))
	})

	It("Should convert a value to the type that an edge gives its input", func() {
		v := types.Variable("T", new(types.NumericConstraint()))
		nodes := ir.Nodes{
			{
				Key:     "c",
				Type:    "constant",
				Inputs:  types.Params{{Name: "value", Type: v, Value: 5.0}},
				Outputs: types.Params{{Name: "output", Type: v}},
			},
			{
				Key:    "w",
				Type:   "write",
				Inputs: types.Params{{Name: "input", Type: types.I32()}},
			},
		}
		edges := ir.Edges{{
			Source: ir.Handle{Node: "c", Param: "output"},
			Target: ir.Handle{Node: "w", Param: "input"},
		}}
		Expect(analyzer.ResolveNodeTypes(nodes, edges, cs, diag)).To(BeTrue())
		Expect(diag).To(HaveNoDiagnostics())
		Expect(nodes[0].Inputs[0].Value).To(Equal(int32(5)))
	})

	It("Should leave the first value of a variable as it is", func() {
		nodes := ir.Nodes{{
			Key:  "auth",
			Type: "set_authority",
			Inputs: types.Params{
				{Name: "value", Type: types.VarRef(types.U8(), "x"), Value: 200.0},
			},
		}}
		Expect(analyzer.ResolveNodeTypes(nodes, ir.Edges{}, cs, diag)).To(BeTrue())
		Expect(nodes[0].Inputs[0].Value).To(Equal(200.0))
	})

	It("Should report each value that its input cannot hold", func() {
		nodes := ir.Nodes{{
			Key:  "auth",
			Type: "set_authority",
			Inputs: types.Params{
				{Name: "value", Type: types.U8(), Value: 300.0},
				{Name: "label", Type: types.String(), Value: 1.0},
			},
		}}
		Expect(analyzer.ResolveNodeTypes(nodes, ir.Edges{}, cs, diag)).To(BeFalse())
		Expect(diag.Errors()).To(HaveLen(2))
		Expect(diag.String()).To(SatisfyAll(
			ContainSubstring("value 300 out of range for u8"),
			ContainSubstring("input 'value' of node 'auth'"),
			ContainSubstring("cannot use 1 as str"),
			ContainSubstring("input 'label' of node 'auth'"),
		))
	})

	It("Should not error when an unconnected input has a default value", func() {
		nodes := ir.Nodes{
			{
				Key:  "gen",
				Type: "gen",
				Inputs: types.Params{
					{Name: "seed", Type: types.I64(), Value: int64(1)},
				},
			},
		}
		Expect(analyzer.ResolveNodeTypes(nodes, ir.Edges{}, cs, diag)).To(BeTrue())
		Expect(diag).To(HaveNoDiagnostics())
	})

	It("Should not error when a required input is satisfied by an edge", func() {
		nodes := ir.Nodes{
			{
				Key:     "source",
				Type:    "on",
				Outputs: types.Params{{Name: "output", Type: types.U8()}},
			},
			{
				Key:    "sel",
				Type:   "select",
				Inputs: types.Params{{Name: "input", Type: types.U8()}},
			},
		}
		edges := ir.Edges{{
			Source: ir.Handle{Node: "source", Param: "output"},
			Target: ir.Handle{Node: "sel", Param: "input"},
		}}
		Expect(analyzer.ResolveNodeTypes(nodes, edges, cs, diag)).To(BeTrue())
		Expect(diag).To(HaveNoDiagnostics())
	})

	DescribeTable("Should error on type mismatch between concrete types",
		func(src, target types.Type) {
			nodes := ir.Nodes{
				{
					Key:     "source",
					Type:    "on",
					Outputs: types.Params{{Name: "output", Type: src}},
				},
				{
					Key:    "target",
					Type:   "write$user",
					Inputs: types.Params{{Name: "input", Type: target}},
				},
			}
			edges := ir.Edges{{
				Source: ir.Handle{Node: "source", Param: "output"},
				Target: ir.Handle{Node: "target", Param: "input"},
			}}
			Expect(analyzer.ResolveNodeTypes(nodes, edges, cs, diag)).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring(
				"type mismatch: expected " + target.String() + ", got " + src.String() +
					" in edge from 'on' output 'output' to 'write' input 'input'",
			))
		},
		Entry("f64 into u8", types.F64(), types.U8()),
		Entry("f32 into f64", types.F32(), types.F64()),
		Entry("u8 into i32", types.U8(), types.I32()),
		Entry("i64 into u8", types.I64(), types.U8()),
		Entry("f32 into bool", types.F32(), types.Bool()),
		Entry("bool into f32", types.Bool(), types.F32()),
		Entry("f32 into str", types.F32(), types.String()),
		Entry("str into f64", types.String(), types.F64()),
	)

	It("Should hint a comparison for a numeric edge into a bool input", func() {
		nodes := ir.Nodes{
			{
				Key:     "source",
				Type:    "on",
				Outputs: types.Params{{Name: "output", Type: types.U8()}},
			},
			{
				Key:    "gate",
				Type:   "select",
				Inputs: types.Params{{Name: "output", Type: types.Bool()}},
			},
		}
		edges := ir.Edges{{
			Source: ir.Handle{Node: "source", Param: "output"},
			Target: ir.Handle{Node: "gate", Param: "output"},
		}}
		Expect(analyzer.ResolveNodeTypes(nodes, edges, cs, diag)).To(BeFalse())
		Expect(diag.String()).To(ContainSubstring(
			"note: hint: compare the value to get a bool, such as value != 0",
		))
	})

	DescribeTable("Should describe the edge when a resolved type variable mismatches",
		func(src types.Type) {
			nodes := ir.Nodes{
				{
					Key:     "source",
					Type:    "on",
					Outputs: types.Params{{Name: "output", Type: src}},
				},
				{
					Key:  "stat",
					Type: "avg",
					Inputs: types.Params{
						{Name: "input", Type: types.Variable("avg_0_T", nil)},
					},
					Outputs: types.Params{
						{Name: "output", Type: types.Variable("avg_0_T", nil)},
					},
				},
				{
					Key:    "gate",
					Type:   "select",
					Inputs: types.Params{{Name: "output", Type: types.Bool()}},
				},
			}
			edges := ir.Edges{
				{
					Source: ir.Handle{Node: "source", Param: "output"},
					Target: ir.Handle{Node: "stat", Param: "input"},
				},
				{
					Source: ir.Handle{Node: "stat", Param: "output"},
					Target: ir.Handle{Node: "gate", Param: "output"},
				},
			}
			Expect(analyzer.ResolveNodeTypes(nodes, edges, cs, diag)).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring(
				"type mismatch: " + src.String() + " is not compatible with bool in " +
					"edge from 'avg' output 'output' to 'select' input 'output'",
			))
		},
		Entry("f32", types.F32()),
		Entry("f64", types.F64()),
		Entry("u8", types.U8()),
		Entry("i32", types.I32()),
		Entry("str", types.String()),
	)

	It("Should succeed with no edges", func() {
		nodes := ir.Nodes{
			{
				Key:     "source",
				Type:    "on",
				Outputs: types.Params{{Name: "output", Type: types.F64()}},
			},
		}
		Expect(analyzer.ResolveNodeTypes(nodes, ir.Edges{}, cs, diag)).To(BeTrue())
		Expect(diag).To(HaveNoDiagnostics())
	})

	It("Should apply substitutions to input params", func() {
		nodes := ir.Nodes{
			{
				Key:     "source",
				Type:    "on",
				Outputs: types.Params{{Name: "output", Type: types.F32()}},
			},
			{
				Key:  "func",
				Type: "transform",
				Inputs: types.Params{
					{
						Name:  "threshold",
						Type:  types.Variable("T_0", nil),
						Value: float32(0),
					},
					{Name: "input", Type: types.Variable("T_0", nil)},
				},
				Outputs: types.Params{
					{Name: "output", Type: types.Variable("T_0", nil)},
				},
			},
		}
		edges := ir.Edges{{
			Source: ir.Handle{Node: "source", Param: "output"},
			Target: ir.Handle{Node: "func", Param: "input"},
		}}
		Expect(analyzer.ResolveNodeTypes(nodes, edges, cs, diag)).To(BeTrue())
		Expect(nodes[1].Inputs[0].Type).To(Equal(types.F32()))
	})

	DescribeTable("stable.for input types",
		func(input types.Type, wantOK bool) {
			nodes := ir.Nodes{
				{
					Key:     "source",
					Type:    "on",
					Outputs: types.Params{{Name: "output", Type: input}},
				},
				{
					Key:  "stable",
					Type: "stable_for",
					Inputs: types.Params{
						{Name: ir.DefaultInputParam, Type: input},
						{Name: "duration", Type: types.TimeSpan(), Value: int64(1)},
					},
					Outputs: types.Params{
						{Name: ir.DefaultOutputParam, Type: input},
					},
				},
			}
			edges := ir.Edges{{
				Source: ir.Handle{Node: "source", Param: "output"},
				Target: ir.Handle{Node: "stable", Param: ir.DefaultInputParam},
			}}
			Expect(
				analyzer.ResolveNodeTypes(nodes, edges, cs, diag),
			).To(Equal(wantOK))
			if !wantOK {
				Expect(diag.String()).To(
					ContainSubstring("must be a numeric or bool type"),
				)
			}
		},
		Entry("accepts f64", types.F64(), true),
		Entry("accepts bool", types.Bool(), true),
		Entry("rejects str", types.String(), false),
		Entry("rejects series str", types.Series(types.String()), false),
	)
})
