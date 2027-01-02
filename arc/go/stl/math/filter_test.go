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
	"encoding/json"
	"math"
	"os"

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

const vectorsPath = "../../../../x/testdata/filter/butterworth.json"

// alpha is the weight a first-order low-pass stage gives a new sample dt seconds after
// the last one, at the cutoff fc.
func alpha(fc, dt float64) float64 { return 1 - math.Exp(-2*math.Pi*fc*dt) }

// The input and output vectors match the filter specs of the C++ runtime.
var _ = Describe("Filters", func() {
	hz := func(name string, v float64) types.Param {
		return types.Param{Name: name, Type: types.F64(), Value: v}
	}
	order := func(v int64) types.Param {
		return types.Param{Name: "order", Type: types.I64(), Value: v}
	}
	open := func(
		ctx SpecContext,
		nodeType string,
		dt types.Type,
		inputs ...types.Param,
	) mathSetup {
		GinkgoHelper()
		// Lowering gives a call with no order the default.
		if !types.Params(inputs).Has("order") {
			inputs = append(inputs, order(1))
		}
		g := makeMathGraph("math."+nodeType, dt, inputs)
		analyzed, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
		Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
		s := MustSucceed(node.New(analyzed))
		host := MustSucceed(stlmath.NewHost(ctx, nil))
		n := MustSucceed(host.Create(node.Config{
			Node:    ir.Node{Key: "math", Type: nodeType, Inputs: inputs},
			State:   s.Node("math"),
			Program: program.Program{IR: analyzed},
		}))
		return mathSetup{state: s, inputNode: s.Node("input"), n: n}
	}
	// openLive opens a low_pass whose input bound reads the variable node w of type t.
	openLive := func(
		ctx SpecContext,
		bound string,
		t types.Type,
		inputs ...types.Param,
	) mathSetup {
		GinkgoHelper()
		g := makeMathGraph("math.low_pass", types.F64(), inputs)
		analyzed, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
		Expect(diagnostics.Ok()).To(BeTrue(), diagnostics.String())
		analyzed.Nodes = append(analyzed.Nodes, ir.Node{
			Key:     "w",
			Type:    "variable",
			Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: t}},
		})
		var mathNode ir.Node
		for i := range analyzed.Nodes {
			if n := &analyzed.Nodes[i]; n.Key == "math" {
				j := n.Inputs.GetIndex(bound)
				n.Inputs[j].Type, n.Inputs[j].Value = types.VarRef(t, "w"), nil
				mathNode = *n
			}
		}
		mathNode.Type = "low_pass"
		state := MustSucceed(node.New(analyzed))
		host := MustSucceed(stlmath.NewHost(ctx, nil))
		n := MustSucceed(host.Create(node.Config{
			Node:    mathNode,
			State:   state.Node("math"),
			Program: program.Program{IR: analyzed},
		}))
		return mathSetup{state: state, inputNode: state.Node("input"), n: n}
	}
	send := func(ctx SpecContext, s mathSetup, data, stamps telem.Series) {
		GinkgoHelper()
		*s.inputNode.Output(0), *s.inputNode.OutputTime(0) = data, stamps
		s.inputNode.MarkFresh(0)
		Expect(nextChanged(ctx, s.n).Contains(0)).To(BeTrue())
	}
	expectFiltered := func(s mathSetup, values ...float64) {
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
			Expect(got[i]).To(BeNumerically("~", v, 1e-12), "sample %d", i)
		}
	}

	Describe("low_pass", func() {
		It("Should weight each sample by its own time step", func(ctx SpecContext) {
			s := open(ctx, "low_pass", types.F64(), hz("cutoff", 1))
			send(ctx, s, telem.NewSeriesV(0.0, 1.0, 1.0, 1.0), telem.NewSeriesV(
				1*telem.SecondTS,
				1100*telem.MillisecondTS,
				1150*telem.MillisecondTS,
				1450*telem.MillisecondTS,
			))
			y1 := alpha(1, 0.1)
			y2 := y1 + alpha(1, 0.05)*(1-y1)
			y3 := y2 + alpha(1, 0.3)*(1-y2)
			expectFiltered(s, 0, y1, y2, y3)
			expectOutputTime(s.state,
				1*telem.SecondTS,
				1100*telem.MillisecondTS,
				1150*telem.MillisecondTS,
				1450*telem.MillisecondTS,
			)
		})

		It("Should keep its state across batches", func(ctx SpecContext) {
			s := open(ctx, "low_pass", types.F64(), hz("cutoff", 0.2))
			send(ctx, s, telem.NewSeriesV(4.0), telem.NewSeriesSecondsTSV(1))
			expectFiltered(s, 4)
			send(ctx, s, telem.NewSeriesV(0.0), telem.NewSeriesSecondsTSV(2))
			expectFiltered(s, 4-4*alpha(0.2, 1))
		})

		It("Should give f64 for an integer input", func(ctx SpecContext) {
			s := open(ctx, "low_pass", types.I32(), hz("cutoff", 0.2))
			send(ctx, s, telem.NewSeriesV[int32](2, 4), telem.NewSeriesSecondsTSV(1, 2))
			expectFiltered(s, 2, 2+2*alpha(0.2, 1))
		})

		It("Should hold its value for a repeated stamp", func(ctx SpecContext) {
			s := open(ctx, "low_pass", types.F64(), hz("cutoff", 1))
			send(
				ctx,
				s,
				telem.NewSeriesV(1.0, 5.0, 3.0),
				telem.NewSeriesSecondsTSV(2, 2, 1),
			)
			expectFiltered(s, 1, 1, 1)
		})

		It("Should not move back in time for an earlier stamp", func(ctx SpecContext) {
			s := open(ctx, "low_pass", types.F64(), hz("cutoff", 1))
			send(
				ctx,
				s,
				telem.NewSeriesV(1.0, 5.0, 3.0, 3.0, 0.0),
				telem.NewSeriesV(
					1*telem.SecondTS,
					2*telem.SecondTS,
					1*telem.SecondTS,
					1500*telem.MillisecondTS,
					3*telem.SecondTS,
				),
			)
			y := 1 + 4*alpha(1, 1)
			expectFiltered(s, 1, y, y, y, y-y*alpha(1, 1))
		})

		It("Should pass NaN and infinity through without changing the filter",
			func(ctx SpecContext) {
				s := open(ctx, "low_pass", types.F64(), hz("cutoff", 0.1))
				send(ctx, s,
					telem.NewSeriesV(2.0, math.NaN(), math.Inf(1), math.Inf(-1), 4.0),
					telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5))
				expectFiltered(s,
					2, math.NaN(), math.Inf(1), math.Inf(-1), 2+2*alpha(0.1, 4))
			})

		It("Should start over on a reset", func(ctx SpecContext) {
			s := open(ctx, "low_pass", types.F64(), hz("cutoff", 0.2))
			send(ctx, s, telem.NewSeriesV(1.0, 2.0), telem.NewSeriesSecondsTSV(1, 2))
			s.n.Reset(node.Context{})
			send(ctx, s, telem.NewSeriesV(10.0), telem.NewSeriesSecondsTSV(3))
			expectFiltered(s, 10)
		})
	})

	Describe("high_pass", func() {
		It("Should give the input minus its low-pass value", func(ctx SpecContext) {
			s := open(ctx, "high_pass", types.F64(), hz("cutoff", 1))
			send(ctx, s, telem.NewSeriesV(3.0, 5.0, 5.0), telem.NewSeriesV(
				1*telem.SecondTS,
				1100*telem.MillisecondTS,
				1300*telem.MillisecondTS,
			))
			lp1 := 3 + alpha(1, 0.1)*2
			lp2 := lp1 + alpha(1, 0.2)*(5-lp1)
			expectFiltered(s, 0, 5-lp1, 5-lp2)
		})

		It("Should hold its value for a repeated stamp", func(ctx SpecContext) {
			s := open(ctx, "high_pass", types.F64(), hz("cutoff", 1))
			send(
				ctx,
				s,
				telem.NewSeriesV(0.0, 4.0, 9.0),
				telem.NewSeriesSecondsTSV(1, 2, 2),
			)
			expectFiltered(s, 0, 4-4*alpha(1, 1), 4-4*alpha(1, 1))
		})
	})

	Describe("band_pass", func() {
		It("Should low-pass the high-pass of the input", func(ctx SpecContext) {
			s := open(ctx, "band_pass", types.F64(), hz("low", 1), hz("high", 2))
			send(ctx, s, telem.NewSeriesV(3.0, 5.0, 5.0), telem.NewSeriesV(
				1*telem.SecondTS,
				1100*telem.MillisecondTS,
				1300*telem.MillisecondTS,
			))
			lp1 := 3 + alpha(1, 0.1)*2
			lp2 := lp1 + alpha(1, 0.2)*(5-lp1)
			y1 := alpha(2, 0.1) * (5 - lp1)
			y2 := y1 + alpha(2, 0.2)*((5-lp2)-y1)
			expectFiltered(s, 0, y1, y2)
		})
	})

	Describe("Butterworth orders", func() {
		var file struct {
			Values []float64 `json:"values"`
			Cases  []struct {
				Name     string            `json:"name"`
				Filter   string            `json:"filter"`
				Order    int64             `json:"order"`
				Cutoff   *float64          `json:"cutoff"`
				Low      *float64          `json:"low"`
				High     *float64          `json:"high"`
				Stamps   []telem.TimeStamp `json:"stamps"`
				Expected []float64         `json:"expected"`
			} `json:"cases"`
		}
		Expect(json.Unmarshal(MustSucceed(os.ReadFile(vectorsPath)), &file)).
			To(Succeed())
		for _, c := range file.Cases {
			It("Should give the output of "+c.Name, func(ctx SpecContext) {
				inputs := []types.Param{order(c.Order)}
				if c.Cutoff != nil {
					inputs = append(inputs, hz("cutoff", *c.Cutoff))
				} else {
					inputs = append(inputs, hz("low", *c.Low), hz("high", *c.High))
				}
				s := open(ctx, c.Filter, types.F64(), inputs...)
				send(
					ctx,
					s,
					telem.NewSeriesV(file.Values[:9]...),
					telem.NewSeriesV(c.Stamps[:9]...),
				)
				expectFiltered(s, c.Expected[:9]...)
				send(
					ctx,
					s,
					telem.NewSeriesV(file.Values[9:]...),
					telem.NewSeriesV(c.Stamps[9:]...),
				)
				expectFiltered(s, c.Expected[9:]...)
			})
		}

		// last returns the last output for the input values at stamps.
		last := func(
			ctx SpecContext,
			filter string,
			inputs []types.Param,
			values []float64,
			stamps []telem.TimeStamp,
		) float64 {
			GinkgoHelper()
			s := open(ctx, filter, types.F64(), inputs...)
			send(ctx, s, telem.NewSeriesV(values...), telem.NewSeriesV(stamps...))
			out := s.state.Node("math").Output(0).Unmarshal[float64]()
			return out[len(out)-1]
		}
		const ms = telem.MillisecondTS
		// The input steps from 0 to 10, and its next sample comes 200 ms later.
		stallValues := []float64{0, 0, 10, 10}
		stallStamps := []telem.TimeStamp{0, 1 * ms, 2 * ms, 202 * ms}

		DescribeTable("Should settle over a stall as over samples that fill it",
			func(ctx SpecContext, filter string, n int) {
				inputs := []types.Param{hz("cutoff", 5), order(int64(n))}
				values := make([]float64, 203)
				stamps := make([]telem.TimeStamp, 203)
				for i := range values {
					stamps[i] = telem.TimeStamp(i) * ms
					if i > 1 {
						values[i] = 10
					}
				}
				want := last(ctx, filter, inputs, values, stamps)
				Expect(last(ctx, filter, inputs, stallValues, stallStamps)).
					To(BeNumerically("~", want, 1e-11))
			},
			Entry("low_pass at order 1", "low_pass", 1),
			Entry("low_pass at order 2", "low_pass", 2),
			Entry("low_pass at order 3", "low_pass", 3),
			Entry("low_pass at order 4", "low_pass", 4),
			Entry("low_pass at order 5", "low_pass", 5),
			Entry("low_pass at order 6", "low_pass", 6),
			Entry("low_pass at order 7", "low_pass", 7),
			Entry("low_pass at order 8", "low_pass", 8),
			Entry("high_pass at order 1", "high_pass", 1),
			Entry("high_pass at order 2", "high_pass", 2),
			Entry("high_pass at order 3", "high_pass", 3),
			Entry("high_pass at order 4", "high_pass", 4),
			Entry("high_pass at order 5", "high_pass", 5),
			Entry("high_pass at order 6", "high_pass", 6),
			Entry("high_pass at order 7", "high_pass", 7),
			Entry("high_pass at order 8", "high_pass", 8),
		)

		DescribeTable("Should keep band_pass below the step over a stall",
			func(ctx SpecContext, n int) {
				inputs := []types.Param{hz("low", 0.5), hz("high", 5), order(int64(n))}
				Expect(last(ctx, "band_pass", inputs, stallValues, stallStamps)).
					To(BeNumerically("~", 0, 7))
			},
			Entry("order 1", 1),
			Entry("order 2", 2),
			Entry("order 3", 3),
			Entry("order 4", 4),
			Entry("order 5", 5),
			Entry("order 6", 6),
			Entry("order 7", 7),
			Entry("order 8", 8),
		)

		DescribeTable("Should stay finite at an extreme cutoff",
			func(ctx SpecContext, cutoff, want float64) {
				s := open(ctx, "low_pass", types.F64(), hz("cutoff", cutoff), order(3))
				stamps := telem.NewSeriesSecondsTSV(1, 2)
				send(ctx, s, telem.NewSeriesV(1.0, 5.0), stamps)
				expectFiltered(s, 1, want)
			},
			Entry("the largest", math.MaxFloat64, 5.0),
			Entry("the smallest", math.SmallestNonzeroFloat64, 1.0),
		)

		It("Should skip NaN, infinity, and stamps that are not later",
			func(ctx SpecContext) {
				plain := open(ctx, "low_pass", types.F64(), hz("cutoff", 50), order(3))
				send(ctx, plain,
					telem.NewSeriesV(2.0, 4.0, 5.0), telem.NewSeriesV(0, 1*ms, 5*ms))
				want := plain.state.Node("math").Output(0).Unmarshal[float64]()
				s := open(ctx, "low_pass", types.F64(), hz("cutoff", 50), order(3))
				send(ctx, s,
					telem.NewSeriesV(2.0, 4.0, math.NaN(), math.Inf(-1), 9.0, 9.0, 5.0),
					telem.NewSeriesV(0, 1*ms, 2*ms, 3*ms, 1*ms, 0, 5*ms))
				expectFiltered(
					s,
					want[0],
					want[1],
					math.NaN(),
					math.Inf(-1),
					want[1],
					want[1],
					want[2],
				)
			})

		It("Should start over on a reset", func(ctx SpecContext) {
			s := open(ctx, "low_pass", types.F64(), hz("cutoff", 0.1), order(4))
			send(ctx, s, telem.NewSeriesV(1.0, 2.0), telem.NewSeriesSecondsTSV(1, 2))
			s.n.Reset(node.Context{})
			send(ctx, s, telem.NewSeriesV(10.0, 10.0), telem.NewSeriesSecondsTSV(1, 2))
			expectFiltered(s, 10, 10)
		})
	})

	DescribeTable("Should refuse inputs that are not valid",
		func(ctx SpecContext, nodeType, message string, inputs ...types.Param) {
			prog := ir.IR{Nodes: ir.Nodes{{
				Key:  "math",
				Type: nodeType,
				Inputs: append(types.Params{
					{Name: ir.DefaultInputParam, Type: types.F64(), Value: 0.0},
				}, inputs...),
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.F64()}},
			}}}
			s := MustSucceed(node.New(prog))
			host := MustSucceed(stlmath.NewHost(ctx, nil))
			Expect(host.Create(node.Config{
				Node:    prog.Nodes[0],
				State:   s.Node("math"),
				Program: program.Program{IR: prog},
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(message+": validation error"),
			))
		},
		Entry("no cutoff", "low_pass", "low_pass cutoff must be positive and finite"),
		Entry(
			"a zero cutoff",
			"high_pass",
			"high_pass cutoff must be positive and finite",
			hz("cutoff", 0),
		),
		Entry(
			"an infinite cutoff",
			"low_pass",
			"low_pass cutoff must be positive and finite",
			hz("cutoff", math.Inf(1)),
		),
		Entry(
			"a negative low cutoff",
			"band_pass",
			"band_pass low must be positive and finite",
			hz("low", -1),
			hz("high", 2),
		),
		Entry(
			"a zero high cutoff",
			"band_pass",
			"band_pass high must be positive and finite",
			hz("low", 1),
			hz("high", 0),
		),
		Entry(
			"a low cutoff above the high cutoff",
			"band_pass",
			"band_pass high must be above low",
			hz("low", 3),
			hz("high", 2),
		),
		Entry("an order of 0", "low_pass", "low_pass order must be from 1 to 8",
			hz("cutoff", 1), order(0)),
		Entry("an order of 9", "band_pass", "band_pass order must be from 1 to 8",
			hz("low", 1), hz("high", 2), order(9)),
	)

	It("Should refuse a cutoff that is not a number", func(ctx SpecContext) {
		prog := ir.IR{Nodes: ir.Nodes{{
			Key:  "math",
			Type: "low_pass",
			Inputs: types.Params{
				{Name: ir.DefaultInputParam, Type: types.F64(), Value: 0.0},
				{Name: "cutoff", Type: types.String(), Value: []any{1}},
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

	DescribeTable("Should refuse an i64 ns input",
		func(ctx SpecContext, nodeType string, cutoffs ...types.Param) {
			prog := ir.IR{Nodes: ir.Nodes{{
				Key:  "math",
				Type: nodeType,
				Inputs: append(types.Params{{
					Name:  ir.DefaultInputParam,
					Type:  types.TimeStamp(),
					Value: telem.SecondTS,
				}}, cutoffs...),
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.F64()}},
			}}}
			s := MustSucceed(node.New(prog))
			host := MustSucceed(stlmath.NewHost(ctx, nil))
			Expect(host.Create(node.Config{
				Node:    prog.Nodes[0],
				State:   s.Node("math"),
				Program: program.Program{IR: prog},
			})).Error().To(MatchError(
				"the function " + nodeType + " does not support data type timestamp",
			))
		},
		Entry("low_pass", "low_pass", hz("cutoff", 1)),
		Entry("high_pass", "high_pass", hz("cutoff", 1)),
		Entry("band_pass", "band_pass", hz("low", 1), hz("high", 2)),
	)

	Describe("Nyquist warning", func() {
		var (
			s        mathSetup
			reported []error
		)
		BeforeEach(func(ctx SpecContext) {
			s = open(ctx, "low_pass", types.F64(), hz("cutoff", 50))
			reported = nil
		})
		next := func(ctx SpecContext, stamps ...telem.TimeStamp) {
			data := make([]float64, len(stamps))
			*s.inputNode.Output(0) = telem.NewSeriesV(data...)
			*s.inputNode.OutputTime(0) = telem.NewSeriesV(stamps...)
			s.inputNode.MarkFresh(0)
			s.n.Next(node.Context{
				Context:     ctx,
				MarkChanged: func(int) {},
				ReportError: func(err error) { reported = append(reported, err) },
			})
		}

		It("Should warn once after three slow time steps in a row",
			func(ctx SpecContext) {
				ms := telem.MillisecondTS
				next(ctx, 0, 9*ms, 19*ms, 29*ms)
				Expect(reported).To(BeEmpty())
				next(ctx, 39*ms, 49*ms)
				Expect(reported).To(HaveLen(1))
				Expect(reported[0]).To(Equal(node.Warning{
					Message: "Cutoff is near the Nyquist limit",
					Description: "The low_pass cutoff of 50 Hz is 0.49 or more times " +
						"the 100 Hz sample rate, so the filter does not work as designed. " +
						"Lower the cutoff or sample faster.",
				}))
				s.n.Reset(node.Context{})
				next(ctx, 60*ms, 70*ms, 80*ms, 90*ms)
				Expect(reported).To(HaveLen(2))
			})

		It("Should give the same one warning at a higher order",
			func(ctx SpecContext) {
				s = open(ctx, "low_pass", types.F64(), hz("cutoff", 50), order(4))
				ms := telem.MillisecondTS
				next(ctx, 0, 10*ms, 20*ms, 30*ms, 40*ms, 50*ms, 60*ms, 70*ms)
				Expect(reported).To(ConsistOf(
					HaveField("Message", "Cutoff is near the Nyquist limit"),
				))
			})

		It("Should not warn for one long gap in the data", func(ctx SpecContext) {
			ms := telem.MillisecondTS
			next(ctx, 0, 1*ms, 2*ms, 102*ms, 103*ms, 203*ms, 204*ms, 304*ms)
			Expect(reported).To(BeEmpty())
		})
	})

	It("Should report invalid live cutoffs once", func(ctx SpecContext) {
		s := openLive(ctx, "cutoff", types.F64(), hz("cutoff", 1))
		var reported []error
		next := func(data, stamps telem.Series) bool {
			*s.inputNode.Output(0), *s.inputNode.OutputTime(0) = data, stamps
			s.inputNode.MarkFresh(0)
			changed := false
			s.n.Next(node.Context{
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
		Expect(reported[0]).To(
			MatchError(ContainSubstring("low_pass cutoff must be positive and finite")),
		)

		w := s.state.Node("w")
		*w.Output(0) = telem.NewSeriesV(0.2)
		Expect(next(telem.NewSeriesV(3.0, 5.0), telem.NewSeriesSecondsTSV(3, 4))).
			To(BeTrue())
		expectFiltered(s, 3, 3+2*alpha(0.2, 1))

		*w.Output(0) = telem.NewSeriesV(0.0)
		Expect(next(telem.NewSeriesV(7.0), telem.NewSeriesSecondsTSV(5))).To(BeFalse())
		Expect(reported).To(HaveLen(2))
	})

	It("Should start again when a live order changes", func(ctx SpecContext) {
		s := openLive(
			ctx, "order", types.I64(), hz("cutoff", 0.1), order(1),
		)
		w := s.state.Node("w")
		*w.Output(0) = telem.NewSeriesV[int64](2)
		send(ctx, s, telem.NewSeriesV(1.0, 2.0), telem.NewSeriesSecondsTSV(1, 2))
		*w.Output(0) = telem.NewSeriesV[int64](3)
		send(ctx, s, telem.NewSeriesV(7.0, 7.0), telem.NewSeriesSecondsTSV(3, 4))
		expectFiltered(s, 7, 7)
	})

	It("Should stamp the cycle when the input is a literal", func(ctx SpecContext) {
		prog := ir.IR{Nodes: ir.Nodes{{
			Key:  "n",
			Type: "high_pass",
			Inputs: types.Params{
				{Name: ir.DefaultInputParam, Type: types.F64(), Value: 5.0},
				hz("cutoff", 1),
				order(1),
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
		Expect(s.Node("n").Output(0).Unmarshal[float64]()).To(Equal([]float64{0}))
	})

	It("Should emit nothing for an empty or stale input", func(ctx SpecContext) {
		s := open(ctx, "band_pass", types.F64(), hz("low", 1), hz("high", 2))
		*s.inputNode.Output(0) = telem.NewSeriesV[float64]()
		*s.inputNode.OutputTime(0) = telem.NewSeriesV[telem.TimeStamp]()
		s.inputNode.MarkFresh(0)
		Expect(nextChanged(ctx, s.n)).To(BeEmpty())
		Expect(nextChanged(ctx, s.n)).To(BeEmpty())
	})
})

var _ = Describe("Filter arguments", func() {
	compileFrom := func(ctx SpecContext, source, call string) error {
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
		)
		_, err := arc.CompileText(ctx, arc.Text{
			Raw: "import math\n\n" + source + " -> math." + call + " -> out",
		}, root)
		return err
	}
	compile := func(ctx SpecContext, call string) error {
		return compileFrom(ctx, "sensor", call)
	}
	DescribeTable("Should reject an i64 ns input at the call",
		func(ctx SpecContext, name, args string) {
			Expect(compileFrom(ctx, "stamps", name+"("+args+")")).To(
				MatchError(SatisfyAll(
					ContainSubstring("E2001"),
					ContainSubstring("i64 ns does not match func 'math."+name+"'"),
				)),
			)
		},
		Entry("low_pass", "low_pass", "cutoff=5hz"),
		Entry("high_pass", "high_pass", "cutoff=5hz"),
		Entry("band_pass", "band_pass", "low=1hz, high=10hz"),
	)
	DescribeTable("Should accept valid cutoffs",
		func(ctx SpecContext, call string) {
			Expect(compile(ctx, call)).To(Succeed())
		},
		Entry("a cutoff in Hz", "low_pass(cutoff=5hz)"),
		Entry("a plain number", "high_pass(cutoff=0.5)"),
		Entry("a positional cutoff", "low_pass(1khz)"),
		Entry("a computed cutoff", "low_pass(cutoff=2.0*3.0)"),
		Entry("two cutoffs", "band_pass(low=1hz, high=10hz)"),
		Entry("two positional cutoffs", "band_pass(1hz, 10hz)"),
		Entry("an order", "low_pass(cutoff=5hz, order=2)"),
		Entry("the highest order", "band_pass(low=1hz, high=10hz, order=8)"),
		Entry("a positional order", "high_pass(5hz, 3)"),
	)
	DescribeTable(
		"Should reject cutoffs that are not valid",
		func(ctx SpecContext, call, message string) {
			Expect(compile(ctx, call)).To(MatchError(ContainSubstring(message)))
		},
		Entry(
			"no cutoff",
			"low_pass()",
			"missing required argument: parameter 'cutoff' of func 'math.low_pass'",
		),
		Entry("a zero cutoff", "low_pass(cutoff=0hz)", "cutoff must be positive"),
		Entry("a negative cutoff", "high_pass(-1hz)", "cutoff must be positive"),
		Entry("a zero low cutoff", "band_pass(low=0, high=1)", "low must be positive"),
		Entry("a low cutoff at the high cutoff",
			"band_pass(low=2hz, high=2hz)", "high must be above low"),
		Entry("a low cutoff above the high cutoff",
			"band_pass(1khz, 10hz)", "high must be above low"),
		Entry("an order of 0",
			"low_pass(cutoff=5hz, order=0)", "order must be from 1 to 8"),
		Entry("a negative order",
			"high_pass(5hz, -2)", "order must be from 1 to 8"),
		Entry("an order that is too high",
			"band_pass(low=1hz, high=2hz, order=9)", "order must be from 1 to 8"),
		Entry("an order that is not whole",
			"low_pass(cutoff=5hz, order=2.5)", "float is not compatible with i64"),
		Entry(
			"a time",
			"low_pass(cutoff=5s)",
			"incompatible dimensions: cannot write s to parameter 'cutoff' of 'math.low_pass' (Hz)",
		),
	)
})
