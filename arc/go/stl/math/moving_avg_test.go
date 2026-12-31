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
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/program"
	"github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/stl"
	stlmath "github.com/synnaxlabs/arc/stl/math"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// The input and output vectors match the MovingAvg specs of the C++ runtime.
var _ = Describe("MovingAvg", func() {
	countParam := func(n int64) types.Param {
		return types.Param{Name: "count", Type: types.I64(), Value: n}
	}
	durationParam := func(d telem.TimeSpan) types.Param {
		return types.Param{Name: "duration", Type: types.TimeSpan(), Value: d}
	}
	open := func(ctx SpecContext, dt types.Type, inputs ...types.Param) mathSetup {
		GinkgoHelper()
		g := makeMathGraph("math.moving_avg", dt, inputs)
		analyzed, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
		Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
		s := MustSucceed(node.New(analyzed))
		host := MustSucceed(stlmath.NewHost(ctx, nil))
		n := MustSucceed(host.Create(node.Config{
			Node:    ir.Node{Key: "math", Type: "moving_avg", Inputs: inputs},
			State:   s.Node("math"),
			Program: program.Program{IR: analyzed},
		}))
		return mathSetup{state: s, inputNode: s.Node("input"), n: n}
	}
	send := func(ctx SpecContext, s mathSetup, data, stamps telem.Series) {
		GinkgoHelper()
		*s.inputNode.Output(0), *s.inputNode.OutputTime(0) = data, stamps
		s.inputNode.MarkFresh(0)
		Expect(nextChanged(ctx, s.n).Contains(0)).To(BeTrue())
	}
	expectAvg := func(s mathSetup, values ...float64) {
		GinkgoHelper()
		out := s.state.Node("math").Output(0)
		Expect(out.DataType).To(Equal(telem.Float64T))
		got := out.Unmarshal[float64]()
		Expect(got).To(HaveLen(len(values)))
		for i, v := range values {
			if math.IsNaN(v) {
				Expect(math.IsNaN(got[i])).To(BeTrue(), "sample %d is %v", i, got[i])
				continue
			}
			if math.IsInf(v, 0) {
				Expect(got[i]).To(Equal(v), "sample %d", i)
				continue
			}
			Expect(got[i]).To(BeNumerically("~", v, 1e-9), "sample %d", i)
		}
	}

	It("Should average the last count samples across batches", func(ctx SpecContext) {
		s := open(ctx, types.F64(), countParam(3))
		send(ctx, s, telem.NewSeriesV(1.0, 2.0, 3.0, 4.0),
			telem.NewSeriesSecondsTSV(1, 2, 3, 4))
		expectAvg(s, 1, 1.5, 2, 3)
		expectOutputTime(s.state,
			1*telem.SecondTS, 2*telem.SecondTS, 3*telem.SecondTS, 4*telem.SecondTS)
		send(ctx, s, telem.NewSeriesV(10.0), telem.NewSeriesSecondsTSV(5))
		expectAvg(s, 17.0/3)
	})

	It("Should average the samples in the last duration", func(ctx SpecContext) {
		s := open(ctx, types.F64(), durationParam(2*telem.Second))
		send(ctx, s, telem.NewSeriesV(1.0, 2.0, 3.0, 4.0, 5.0), telem.NewSeriesV(
			1*telem.SecondTS,
			1500*telem.MillisecondTS,
			3*telem.SecondTS,
			3200*telem.MillisecondTS,
			6*telem.SecondTS,
		))
		expectAvg(s, 1, 1.5, 2.5, 3, 5)
	})

	It("Should give f64 for an integer input", func(ctx SpecContext) {
		s := open(ctx, types.I32(), countParam(2))
		send(
			ctx,
			s,
			telem.NewSeriesV[int32](1, 2, 4),
			telem.NewSeriesSecondsTSV(1, 2, 3),
		)
		expectAvg(s, 1, 1.5, 3)
	})

	It("Should give NaN while a NaN is in the window", func(ctx SpecContext) {
		s := open(ctx, types.F64(), countParam(2))
		send(ctx, s, telem.NewSeriesV(1.0, math.NaN(), 3.0, 5.0),
			telem.NewSeriesSecondsTSV(1, 2, 3, 4))
		expectAvg(s, 1, math.NaN(), math.NaN(), 4)
	})

	It(
		"Should give infinity while an infinity is in the window",
		func(ctx SpecContext) {
			s := open(ctx, types.F64(), countParam(2))
			send(ctx, s,
				telem.NewSeriesV(math.Inf(1), 1.0, math.Inf(-1), math.Inf(1), 2.0, 4.0),
				telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6))
			expectAvg(
				s,
				math.Inf(1),
				math.Inf(1),
				math.Inf(-1),
				math.NaN(),
				math.Inf(1),
				3,
			)
		},
	)

	It("Should not drift over many samples", func(ctx SpecContext) {
		s := open(ctx, types.F64(), countParam(4))
		const spikes = 100_000
		values := make([]float64, 0, spikes+4)
		for i := range spikes {
			v := 1e9 + float64(i%7)*0.1
			if i%100 == 0 {
				v = 1e15
			}
			values = append(values, v)
		}
		values = append(values, 1, 2, 3, 4)
		stamps := make([]telem.TimeStamp, len(values))
		for i := range stamps {
			stamps[i] = telem.TimeStamp(i + 1)
		}
		send(ctx, s, telem.NewSeriesV(values...), telem.NewSeriesV(stamps...))
		got := s.state.Node("math").Output(0).Unmarshal[float64]()
		Expect(got[len(got)-1]).To(BeNumerically("~", 2.5, 1e-9))
	})

	It("Should empty the window on a reset", func(ctx SpecContext) {
		s := open(ctx, types.F64(), countParam(3))
		send(
			ctx,
			s,
			telem.NewSeriesV(1.0, 2.0, 3.0),
			telem.NewSeriesSecondsTSV(1, 2, 3),
		)
		s.n.Reset(node.Context{})
		send(ctx, s, telem.NewSeriesV(10.0), telem.NewSeriesSecondsTSV(4))
		expectAvg(s, 10)
	})

	DescribeTable("Should refuse a window that is not exactly one of count or duration",
		func(ctx SpecContext, inputs ...types.Param) {
			g := makeMathGraph("math.moving_avg", types.F64(), inputs)
			analyzed, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
			Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
			s := MustSucceed(node.New(analyzed))
			host := MustSucceed(stlmath.NewHost(ctx, nil))
			Expect(host.Create(node.Config{
				Node:    ir.Node{Key: "math", Type: "moving_avg", Inputs: inputs},
				State:   s.Node("math"),
				Program: program.Program{IR: analyzed},
			})).Error().To(MatchError(validate.ErrValidation))
		},
		Entry("neither"),
		Entry("both", countParam(3), durationParam(telem.Second)),
		Entry("a zero count", countParam(0)),
	)

	It("Should refuse an i64 ns input", func(ctx SpecContext) {
		prog := ir.IR{Nodes: ir.Nodes{{
			Key:  "math",
			Type: "moving_avg",
			Inputs: types.Params{
				{
					Name:  ir.DefaultInputParam,
					Type:  types.TimeStamp(),
					Value: telem.SecondTS,
				},
				countParam(2),
			},
			Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.F64()}},
		}}}
		s := MustSucceed(node.New(prog))
		host := MustSucceed(stlmath.NewHost(ctx, nil))
		Expect(host.Create(node.Config{
			Node:    prog.Nodes[0],
			State:   s.Node("math"),
			Program: program.Program{IR: prog},
		})).Error().To(MatchError(
			"the function moving_avg does not support data type timestamp",
		))
	})

	It("Should report an invalid live window once", func(ctx SpecContext) {
		g := makeMathGraph("math.moving_avg", types.F64(), nil)
		analyzed, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
		Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
		analyzed.Nodes = append(analyzed.Nodes, ir.Node{
			Key:     "w",
			Type:    "variable",
			Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.I64()}},
		})
		var mathNode ir.Node
		for i := range analyzed.Nodes {
			if n := &analyzed.Nodes[i]; n.Key == "math" {
				for j := range n.Inputs {
					if p := &n.Inputs[j]; p.Name == "count" {
						p.Type, p.Value = types.VarRef(types.I64(), "w"), int64(0)
					}
				}
				mathNode = *n
			}
		}
		mathNode.Type = "moving_avg"
		state := MustSucceed(node.New(analyzed))
		host := MustSucceed(stlmath.NewHost(ctx, nil))
		n := MustSucceed(host.Create(node.Config{
			Node:    mathNode,
			State:   state.Node("math"),
			Program: program.Program{IR: analyzed},
		}))
		s := mathSetup{state: state, inputNode: state.Node("input"), n: n}
		var reported []error
		next := func(data, stamps telem.Series) bool {
			*s.inputNode.Output(0), *s.inputNode.OutputTime(0) = data, stamps
			s.inputNode.MarkFresh(0)
			changed := false
			n.Next(node.Context{
				Context:     ctx,
				MarkChanged: func(int) { changed = true },
				ReportError: func(err error) { reported = append(reported, err) },
			})
			return changed
		}
		Expect(next(telem.NewSeriesV(1.0), telem.NewSeriesSecondsTSV(1))).To(BeFalse())
		Expect(next(telem.NewSeriesV(2.0), telem.NewSeriesSecondsTSV(2))).To(BeFalse())
		Expect(reported).To(HaveLen(1))
		Expect(reported[0]).To(MatchError(validate.ErrValidation))

		w := state.Node("w")
		*w.Output(0) = telem.NewSeriesV[int64](2)
		Expect(next(telem.NewSeriesV(3.0, 5.0), telem.NewSeriesSecondsTSV(3, 4))).
			To(BeTrue())
		expectAvg(s, 3, 4)

		*w.Output(0) = telem.NewSeriesV[int64](0)
		Expect(next(telem.NewSeriesV(7.0), telem.NewSeriesSecondsTSV(5))).To(BeFalse())
		Expect(reported).To(HaveLen(2))
	})

	It("Should stamp the cycle when the input is a literal", func(ctx SpecContext) {
		prog := ir.IR{Nodes: ir.Nodes{{
			Key:  "n",
			Type: "moving_avg",
			Inputs: types.Params{
				{Name: ir.DefaultInputParam, Type: types.F64(), Value: 5.0},
				countParam(2),
			},
			Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.F64()}},
		}}}
		s := MustSucceed(node.New(prog))
		host := MustSucceed(stlmath.NewHost(ctx, nil))
		n := MustSucceed(
			host.Create(node.Config{Node: prog.Nodes[0], State: s.Node("n")}),
		)
		n.Next(node.Context{
			Context:     ctx,
			Now:         1234 * telem.SecondTS,
			MarkChanged: func(int) {},
		})
		Expect(*s.Node("n").OutputTime(0)).
			To(MatchSeries(telem.NewSeriesSecondsTSV(1234)))
		Expect(s.Node("n").Output(0).Unmarshal[float64]()).To(Equal([]float64{5}))
	})

	It("Should emit nothing for an empty or stale input", func(ctx SpecContext) {
		s := open(ctx, types.F64(), countParam(2))
		*s.inputNode.Output(0) = telem.NewSeriesV[float64]()
		*s.inputNode.OutputTime(0) = telem.NewSeriesV[telem.TimeStamp]()
		s.inputNode.MarkFresh(0)
		Expect(nextChanged(ctx, s.n)).To(BeEmpty())
		Expect(nextChanged(ctx, s.n)).To(BeEmpty())
	})

	It("Should refuse a window value that is not a number", func(ctx SpecContext) {
		prog := ir.IR{Nodes: ir.Nodes{{
			Key:  "math",
			Type: "moving_avg",
			Inputs: types.Params{
				{Name: ir.DefaultInputParam, Type: types.F64(), Value: 0.0},
				{Name: "count", Type: types.String(), Value: []any{1}},
			},
			Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.F64()}},
		}}}
		s := MustSucceed(node.New(prog))
		host := MustSucceed(stlmath.NewHost(ctx, nil))
		Expect(host.Create(node.Config{
			Node:    prog.Nodes[0],
			State:   s.Node("math"),
			Program: program.Program{IR: prog},
		})).Error().To(BeAValidationPathError())
	})
})

var _ = Describe("moving_avg arguments", func() {
	compileFlow := func(ctx SpecContext, flow string) error {
		root := symbol.NewRoot(nil, stl.NewSymbols())
		root.Parent.AddChild(
			&symbol.Symbol{
				Name: "sensor",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F64()),
				ID:   1,
			},
			&symbol.Symbol{
				Name: "out",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.F64()),
				ID:   2,
			},
			&symbol.Symbol{
				Name: "stamps",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.TimeStamp()),
				ID:   3,
			},
			&symbol.Symbol{
				Name: "counts",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.I64()),
				ID:   4,
			},
		)
		_, err := arc.CompileText(ctx, arc.Text{
			Raw: "import math\nimport time\n\n" + flow + " -> out",
		}, root)
		return err
	}
	compile := func(ctx SpecContext, args string) error {
		return compileFlow(ctx, "sensor -> math.moving_avg("+args+")")
	}
	DescribeTable("Should reject an i64 ns input at the call",
		func(ctx SpecContext, flow string) {
			Expect(compileFlow(ctx, flow)).To(MatchError(SatisfyAll(
				ContainSubstring("E2001"),
				ContainSubstring("i64 ns does not match func 'math.moving_avg'"),
			)))
		},
		Entry("a timestamp channel", "stamps -> math.moving_avg(count=2)"),
		Entry("a time span expression", "stamps - stamps -> math.moving_avg(count=2)"),
		Entry("the output of a generic function",
			"stamps -> math.avg(count=2) -> math.moving_avg(count=2)"),
	)
	DescribeTable("Should accept a numeric input that is not i64 ns",
		func(ctx SpecContext, flow string) {
			Expect(compileFlow(ctx, flow)).To(Succeed())
		},
		Entry("i64", "counts -> math.moving_avg(count=2)"),
		Entry("a timestamp cast to f64", "f64(stamps) -> math.moving_avg(count=2)"),
	)
	DescribeTable("Should accept exactly one window",
		func(ctx SpecContext, args string) {
			Expect(compile(ctx, args)).To(Succeed())
		},
		Entry("count", "count=10"),
		Entry("duration", "duration=5s"),
		Entry("positional duration", "5s"),
		Entry("computed count", "count=2+3"),
	)
	DescribeTable("Should reject a call without exactly one positive window",
		func(ctx SpecContext, args, message string) {
			Expect(compile(ctx, args)).To(MatchError(ContainSubstring(message)))
		},
		Entry("neither", "", "moving_avg needs a count or a duration"),
		Entry(
			"both",
			"count=10, duration=5s",
			"moving_avg takes a count or a duration, not both",
		),
		Entry(
			"both by position",
			"5s, 10",
			"moving_avg takes a count or a duration, not both",
		),
		Entry("an extra argument", "5s, 10, 3", "too many arguments"),
		Entry("a zero count", "count=0", "count must be positive"),
		Entry("a negative duration", "duration=-1s", "duration must be positive"),
	)
	DescribeTable("Should leave a mistyped window to the type checks",
		func(ctx SpecContext, args string) {
			Expect(compile(ctx, args)).To(MatchError(SatisfyAll(
				ContainSubstring("[E2001]: type mismatch"),
				Not(ContainSubstring("must be positive")),
			)))
		},
		Entry("a string count", `count="a"`),
		Entry("a float count", "count=1.5"),
	)
})
