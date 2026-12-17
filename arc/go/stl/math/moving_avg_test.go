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
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/program"
	"github.com/synnaxlabs/arc/runtime/node"
	stlmath "github.com/synnaxlabs/arc/stl/math"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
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
		values := make([]float64, 100_000)
		for i := range values {
			values[i] = 1e9 + float64(i%7)*0.1
			if i%100 == 0 {
				values[i] = 1e15
			}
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
})
