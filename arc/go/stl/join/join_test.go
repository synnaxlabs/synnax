// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package join_test

import (
	"context"
	"slices"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	arcjoin "github.com/synnaxlabs/arc/join"
	"github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/stl/join"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

const clock uint32 = 7

func secs(
	s float64,
) telem.TimeStamp {
	return telem.TimeStamp(s * float64(telem.Second))
}

// stamps returns a timestamp series of seconds, with the alignment of its first sample.
func stamps(alignment telem.Alignment, seconds ...float64) telem.Series {
	ts := make([]telem.TimeStamp, len(seconds))
	for i, s := range seconds {
		ts[i] = secs(s)
	}
	series := telem.NewSeriesV(ts...)
	series.Alignment = alignment
	return series
}

// values returns a float64 series of the primary's clock.
func values(vs ...float64) telem.Series {
	series := telem.NewSeriesV(vs...)
	series.Clock = clock
	return series
}

// joined returns the data and the time series that an output of a run of the given
// stamps in seconds, starting at alignment, holds.
func joined(alignment telem.Alignment, seconds []float64, vs ...float64) (
	telem.Series,
	telem.Series,
) {
	t := stamps(alignment, seconds...)
	t.Clock = clock
	t.TimeRange = telem.TimeRange{
		Start: secs(seconds[0]),
		End:   secs(seconds[len(seconds)-1]) + 1,
	}
	data := values(vs...)
	data.Alignment, data.TimeRange = alignment, t.TimeRange
	return data, t
}

// program holds the state of a program of one join of sources src_<i>.
type program struct {
	state *node.ProgramState
	ir    ir.IR
}

// joinGraph returns a graph of one join of sources src_<i> of the given types.
func joinGraph(inputs []types.Type) graph.Graph {
	g := graph.Graph{
		Nodes:  []graph.Node{{Key: "join"}},
		Inputs: map[string]msgpack.EncodedJSON{"join": {"type": join.Type}},
	}
	for i, t := range inputs {
		key := "src_" + strconv.Itoa(i)
		g.Nodes = append(g.Nodes, graph.Node{Key: key})
		g.Inputs[key] = msgpack.EncodedJSON{"type": key}
		g.Functions = append(g.Functions, ir.Function{
			Key:     key,
			Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: t}},
		})
		g.Edges = append(g.Edges, graph.Edge{
			Source: ir.Handle{Node: key, Param: ir.DefaultOutputParam},
			Target: ir.Handle{Node: "join", Param: "in_" + strconv.Itoa(i)},
		})
	}
	return g
}

func compile(ctx SpecContext, sym *symbol.Symbol, inputs []types.Type) program {
	GinkgoHelper()
	analyzed, diagnostics := graph.Analyze(
		ctx,
		joinGraph(inputs),
		NewGraphRoot(nil, *sym),
	)
	Expect(diagnostics).To(HaveNoDiagnostics())
	return program{state: MustSucceed(node.New(analyzed)), ir: analyzed}
}

func (p program) create(host *join.Host) (node.Node, error) {
	return host.Create(
		node.Config{Node: p.ir.Nodes.Get("join"), State: p.state.Node("join")},
	)
}

// push gives input i of the join the samples data with stamps t.
func (p program) push(i int, data, t telem.Series) {
	src := p.state.Node("src_" + strconv.Itoa(i))
	*src.Output(0) = data
	*src.OutputTime(0) = t
	src.MarkFresh(0)
}

// output returns the data and the time series of output i.
func (p program) output(i int) (telem.Series, telem.Series) {
	n := p.state.Node("join")
	return *n.Output(i), *n.OutputTime(i)
}

// data returns the data series of output i.
func (p program) data(i int) telem.Series {
	data, _ := p.output(i)
	return data
}

// elapsed is the time since the runtime started in each pass that next runs.
const elapsed = 5 * telem.Second

// pass is what one call to Next of a node did. timed is true when the node set a
// deadline.
type pass struct {
	changed  []int
	woke     bool
	timed    bool
	deadline telem.TimeSpan
	errs     []error
}

func next(ctx context.Context, n node.Node) pass {
	var p pass
	n.Next(node.Context{
		Context:         ctx,
		Elapsed:         elapsed,
		MarkChanged:     func(i int) { p.changed = append(p.changed, i) },
		MarkSelfChanged: func() { p.woke = true },
		SetDeadline:     func(d telem.TimeSpan) { p.timed, p.deadline = true, d },
		ReportError:     func(err error) { p.errs = append(p.errs, err) },
	})
	return p
}

func floats(n int) []types.Type {
	inputs := make([]types.Type, n)
	for i := range inputs {
		inputs[i] = types.F64()
	}
	return inputs
}

var _ = Describe("Join", func() {
	var (
		now   telem.TimeStamp
		until telem.TimeStamp
		stale [][]arcjoin.Stale
	)
	BeforeEach(func() {
		now, until, stale = 0, telem.TimeStampMax, nil
	})
	record := func(s []arcjoin.Stale) { stale = append(stale, slices.Clone(s)) }
	live := func() join.Config {
		return join.Config{
			Live:  true,
			Now:   func() telem.TimeStamp { return now },
			Stale: record,
		}
	}
	history := func() join.Config {
		return join.Config{
			Until: func() telem.TimeStamp { return until },
			Stale: record,
		}
	}
	build := func(ctx SpecContext, cfg join.Config, arrival []bool, primary int) (
		program,
		node.Node,
	) {
		GinkgoHelper()
		inputs := floats(len(arrival))
		p := compile(ctx, join.Symbol(inputs, arrival, primary), inputs)
		return p, MustSucceed(p.create(MustSucceed(join.NewHost(cfg))))
	}

	Describe("Type", func() {
		It("Should hold U+0000, which no channel name holds", func() {
			Expect(join.Type).To(ContainSubstring("\x00"))
		})
	})

	Describe("Symbol", func() {
		It("Should give a node an input and an output of each type, the primary, and "+
			"an arrival flag for each input", func() {
			sym := join.Symbol(
				[]types.Type{types.F64(), types.String()},
				[]bool{false, true},
				0,
			)
			Expect(sym.Name).To(Equal(join.Type))
			Expect(sym.Kind).To(Equal(symbol.KindFunction))
			Expect(sym.Exec).To(Equal(symbol.ExecFlow))
			Expect(sym.Type.Inputs).To(Equal(types.Params{
				{Name: "in_0", Type: types.F64()},
				{Name: "in_1", Type: types.String()},
				{Name: "primary", Type: types.I64(), Value: int64(0)},
				{Name: "arrival_0", Type: types.U8(), Value: uint8(0)},
				{Name: "arrival_1", Type: types.U8(), Value: uint8(1)},
			}))
			Expect(sym.Type.Outputs).To(Equal(types.Params{
				{Name: "out_0", Type: types.F64()},
				{Name: "out_1", Type: types.String()},
			}))
		})
	})

	Describe("NewHost", func() {
		DescribeTable("Should refuse a config that is not complete",
			func(cfg join.Config, field string) {
				Expect(join.NewHost(cfg)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(field)),
				))
			},
			Entry("live with no Now", join.Config{Live: true}, "now"),
			Entry("history with no Until", join.Config{}, "until"),
		)

		It("Should take a complete live or history config", func() {
			Expect(join.NewHost(live())).ToNot(BeNil())
			Expect(join.NewHost(history())).ToNot(BeNil())
		})
	})

	Describe("Host.Create", func() {
		It("Should return query.ErrNotFound for another type", func(ctx SpecContext) {
			p := compile(ctx, join.Symbol(floats(1), []bool{false}, 0), floats(1))
			host := MustSucceed(join.NewHost(live()))
			Expect(host.Create(node.Config{
				Node:  ir.Node{Type: "join"},
				State: p.state.Node("join"),
			})).Error().To(MatchError(query.ErrNotFound))
		})

		DescribeTable("Should refuse inputs that the join refuses",
			func(ctx SpecContext, live bool, arrival []bool, primary int, msg string) {
				cfg := history()
				if live {
					cfg = join.Config{
						Live: true,
						Now:  func() telem.TimeStamp { return 0 },
					}
				}
				p := compile(ctx, join.Symbol(floats(2), arrival, primary), floats(2))
				Expect(p.create(MustSucceed(join.NewHost(cfg)))).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(msg)),
				))
			},
			Entry("a primary out of range", true, []bool{false, false}, 2,
				"primary input 2 is not one of the 2 inputs"),
			Entry("an arrival-timed primary", true, []bool{true, false}, 0,
				"primary input 0 cannot pair by arrival"),
			Entry("an arrival-timed input in history", false, []bool{false, true}, 0,
				"only a live join pairs by arrival"),
		)
	})

	Describe("Next", func() {
		It(
			"Should pair each primary stamp with the last value of a slower input "+
				"at or before it, with the primary's alignment and clock",
			func(ctx SpecContext) {
				p, n := build(ctx, live(), []bool{false, false}, 0)
				p.push(1, values(10), stamps(0, 0))
				p.push(0, values(0, 1, 2, 3), stamps(5, 0, 0.25, 0.5, 0.75))
				ps := next(ctx, n)
				Expect(ps.errs).To(BeEmpty())
				Expect(ps.changed).To(Equal([]int{0, 1}))
				Expect(ps.woke).To(BeFalse())
				wantA, wantT := joined(5, []float64{0, 0.25, 0.5, 0.75}, 0, 1, 2, 3)
				wantB, _ := joined(5, []float64{0, 0.25, 0.5, 0.75}, 10, 10, 10, 10)
				a, aTime := p.output(0)
				b, bTime := p.output(1)
				Expect(a).To(MatchSeries(wantA))
				Expect(b).To(MatchSeries(wantB))
				Expect(aTime).To(MatchSeries(wantT))
				Expect(bTime).To(MatchSeries(wantT))
			},
		)

		It("Should pair the inputs of one clock one to one", func(ctx SpecContext) {
			p, n := build(ctx, live(), []bool{false, false}, 1)
			p.push(0, values(1, 2, 3), stamps(0, 1, 2, 3))
			p.push(1, values(4, 5, 6), stamps(0, 1, 2, 3))
			Expect(next(ctx, n).changed).To(Equal([]int{0, 1}))
			Expect(p.data(0)).To(MatchSeriesDataV(1.0, 2, 3))
			Expect(p.data(1)).To(MatchSeriesDataV(4.0, 5, 6))
		})

		It("Should pair an arrival-timed input by arrival", func(ctx SpecContext) {
			p, n := build(ctx, live(), []bool{false, true}, 0)
			p.push(1, values(5), stamps(0, 100))
			p.push(0, values(1, 2), stamps(0, 1, 2))
			Expect(next(ctx, n).changed).To(Equal([]int{0, 1}))
			Expect(p.data(1)).To(MatchSeriesDataV(5.0, 5))
		})

		DescribeTable("Should pair a string input on another clock with the primary's "+
			"stamps",
			func(ctx SpecContext, cfg func() join.Config) {
				inputs := []types.Type{types.F64(), types.String()}
				p := compile(ctx, join.Symbol(inputs, []bool{false, false}, 0), inputs)
				n := MustSucceed(p.create(MustSucceed(join.NewHost(cfg()))))
				strs, strTime := telem.NewSeriesV("a", "bb"), stamps(0, 0, 0.5)
				strs.Clock, strTime.Clock = clock+1, clock+1
				p.push(1, strs, strTime)
				p.push(0, values(0, 1, 2, 3), stamps(5, 0, 0.25, 0.5, 0.75))
				ps := next(ctx, n)
				Expect(ps.errs).To(BeEmpty())
				Expect(ps.changed).To(Equal([]int{0, 1}))
				_, wantTime := joined(5, []float64{0, 0.25, 0.5, 0.75}, 0, 1, 2, 3)
				want := telem.NewSeriesV("a", "a", "bb", "bb")
				want.Alignment, want.TimeRange = 5, wantTime.TimeRange
				want.Clock = clock
				data, dataTime := p.output(1)
				Expect(data).To(MatchSeries(want))
				Expect(dataTime).To(MatchSeries(wantTime))
			},
			Entry("live", live),
			Entry("in history", history),
		)

		// gapped pushes samples that give a history join two runs, with a gap after 16
		// s, passes the join once, and returns that pass.
		gapped := func(ctx SpecContext, p program, n node.Node) pass {
			GinkgoHelper()
			held := make([]float64, 0, 19)
			for s := range 17 {
				held = append(held, float64(s))
			}
			held = append(held, 21, 22)
			p.push(1, values(held...), stamps(0, held...))
			p.push(0, values(1, 2, 3), stamps(0, 16, 20, 22))
			first := next(ctx, n)
			Expect(first.changed).To(Equal([]int{0, 1}))
			Expect(first.woke).To(BeTrue())
			want, _ := joined(0, []float64{16}, 16)
			Expect(p.data(1)).To(MatchSeries(want))
			return first
		}

		It("Should emit one run per pass, and start a new output series after a gap "+
			"past the hold limit", func(ctx SpecContext) {
			p, n := build(ctx, history(), []bool{false, false}, 0)
			gapped(ctx, p, n)
			second := next(ctx, n)
			Expect(second.changed).To(Equal([]int{0, 1}))
			Expect(second.woke).To(BeFalse())
			want, wantTime := joined(2, []float64{22}, 22)
			b, bTime := p.output(1)
			Expect(b).To(MatchSeries(want))
			Expect(bTime).To(MatchSeries(wantTime))
			Expect(next(ctx, n).changed).To(BeEmpty())
		})

		It("Should give the stale hook each input past its hold limit, with the "+
			"limit", func(ctx SpecContext) {
			p, n := build(ctx, history(), []bool{false, false}, 0)
			held := make([]float64, 17)
			for s := range held {
				held[s] = float64(s)
			}
			p.push(1, values(held...), stamps(0, held...))
			p.push(0, values(1, 2, 3), stamps(0, 16, 18, 20))
			Expect(next(ctx, n).changed).To(Equal([]int{0, 1}))
			Expect(
				stale,
			).To(Equal([][]arcjoin.Stale{{{Input: 1, Limit: 3 * telem.Second}}}))
			Expect(p.data(0)).To(MatchSeriesDataV(1.0, 2))
		})

		It("Should give the stale hook nothing before a live join settles",
			func(ctx SpecContext) {
				p, n := build(ctx, live(), []bool{false, false}, 0)
				for s := range 4 {
					now = secs(float64(s))
					p.push(0, values(1), stamps(telem.Alignment(s), float64(s)))
					Expect(next(ctx, n).changed).To(BeEmpty())
					if s < 3 {
						Expect(stale).To(BeEmpty())
					}
				}
				// Three frame gaps of 1 s settle the join at 3 s.
				Expect(stale).To(Equal([][]arcjoin.Stale{{{Input: 1, Limit: 0}}}))
			},
		)

		It("Should give no output after Until, and give it once Until moves",
			func(ctx SpecContext) {
				p, n := build(ctx, history(), []bool{false, false}, 0)
				until = secs(18)
				p.push(1, values(16, 17, 18, 19, 20), stamps(0, 16, 17, 18, 19, 20))
				p.push(0, values(1, 2, 3), stamps(0, 16, 18, 20))
				first := next(ctx, n)
				Expect(first.woke).To(BeTrue())
				Expect(p.data(1)).To(MatchSeriesDataV(16.0, 18))
				waiting := next(ctx, n)
				Expect(waiting.changed).To(BeEmpty())
				Expect(waiting.woke).To(BeTrue())
				Expect(waiting.timed).To(BeFalse())
				until = telem.TimeStampMax
				last := next(ctx, n)
				Expect(last.changed).To(Equal([]int{0, 1}))
				Expect(last.woke).To(BeFalse())
				want, _ := joined(2, []float64{20}, 20)
				Expect(p.data(1)).To(MatchSeries(want))
			},
		)

		It("Should wake on a timer that fires at once while runs remain, and emit "+
			"each with no new input", func(ctx SpecContext) {
			p, n := build(ctx, history(), []bool{false, false}, 0)
			first := gapped(ctx, p, n)
			Expect(first.timed).To(BeTrue())
			Expect(first.deadline).To(BeNumerically("<=", elapsed))
			second := next(ctx, n)
			Expect(second.changed).To(Equal([]int{0, 1}))
			Expect(second.woke).To(BeFalse())
			Expect(second.timed).To(BeFalse())
			want, _ := joined(2, []float64{22}, 22)
			Expect(p.data(1)).To(MatchSeries(want))
		})

		It("Should join the pushes of a pass that emits an earlier run",
			func(ctx SpecContext) {
				p, n := build(ctx, history(), []bool{false, false}, 0)
				gapped(ctx, p, n)
				p.push(1, values(23), stamps(19, 23))
				p.push(0, values(4), stamps(3, 23))
				second := next(ctx, n)
				Expect(second.changed).To(Equal([]int{0, 1}))
				Expect(second.woke).To(BeFalse())
				want, _ := joined(2, []float64{22, 23}, 22, 23)
				Expect(p.data(1)).To(MatchSeries(want))
			},
		)

		It("Should give the stale hook each input once while earlier runs wait",
			func(ctx SpecContext) {
				p, n := build(ctx, history(), []bool{false, false}, 0)
				gapped(ctx, p, n)
				first := []arcjoin.Stale{{Input: 1, Limit: 3 * telem.Second}}
				Expect(stale).To(Equal([][]arcjoin.Stale{first}))
				p.push(0, values(4), stamps(3, 30))
				Expect(next(ctx, n).changed).To(Equal([]int{0, 1}))
				Expect(stale).To(Equal([][]arcjoin.Stale{first}))
				p.push(0, values(5), stamps(4, 40))
				Expect(next(ctx, n).changed).To(BeEmpty())
				Expect(stale).To(Equal([][]arcjoin.Stale{first, first}))
			},
		)

		It("Should give the stale hook nothing that a live join found before it "+
			"settled, while earlier runs wait", func(ctx SpecContext) {
			p, n := build(ctx, live(), []bool{false, false}, 0)
			// Input 1 has four gaps of 5 s, past its hold limit of 3 s, so one pass of
			// the primary gives five runs.
			held := make([]float64, 0, 26)
			for s := range 17 {
				held = append(held, float64(s))
			}
			held = append(held, 21, 22, 27, 28, 33, 34, 39, 40, 41)
			p.push(1, values(held...), stamps(0, held...))
			p.push(
				0,
				values(1, 2, 3, 4, 5, 6, 7, 8, 9),
				stamps(0, 16, 20, 22, 26, 28, 32, 34, 38, 40),
			)
			Expect(next(ctx, n).changed).To(Equal([]int{0, 1}))
			// Three frame gaps of 1 s settle the join at 3 s, while one run waits.
			for s := 1; s <= 3; s++ {
				now = secs(float64(s))
				p.push(1, values(1), stamps(telem.Alignment(25+s), float64(41+s)))
				p.push(0, values(1), stamps(telem.Alignment(8+s), float64(41+s)))
				Expect(next(ctx, n).changed).To(Equal([]int{0, 1}))
			}
			Expect(stale).To(BeEmpty())
		})

		It("Should pass the pushes of each pass while earlier runs wait, so a fast "+
			"input stays under the join's limit", func(ctx SpecContext) {
			p, n := build(ctx, history(), []bool{false, false}, 0)
			gapped(ctx, p, n)
			// fast returns count samples of an input at 1 kHz, from the stamp from.
			fast := func(alignment telem.Alignment, from telem.TimeStamp, count int) (
				telem.Series,
				telem.Series,
			) {
				vs := make([]float64, count)
				ts := make([]telem.TimeStamp, count)
				for i := range count {
					vs[i] = float64(i)
					ts[i] = from + telem.TimeStamp(i)*telem.MillisecondTS
				}
				t := telem.NewSeriesV(ts...)
				t.Alignment = alignment
				return values(vs...), t
			}
			data, t := fast(19, secs(23), 40_000)
			p.push(1, data, t)
			primary := make([]float64, 41)
			seconds := make([]float64, 41)
			for i := range primary {
				primary[i], seconds[i] = float64(i), float64(23+i)
			}
			p.push(0, values(primary...), stamps(3, seconds...))
			Expect(next(ctx, n).errs).To(BeEmpty())
			data, t = fast(40_019, secs(63), 30_000)
			p.push(1, data, t)
			Expect(next(ctx, n).errs).To(BeEmpty())
		})

		It("Should report a refused push, and still push the other inputs",
			func(ctx SpecContext) {
				p, n := build(ctx, history(), []bool{false, false}, 0)
				p.push(0, telem.NewSeriesV[float32](1), stamps(0, 1))
				p.push(1, values(10, 20), stamps(0, 1, 2))
				refused := next(ctx, n)
				Expect(refused.errs).To(HaveLen(1))
				Expect(refused.errs[0]).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(
						ContainSubstring("input 0 has data type float64, not float32"),
					),
				))
				p.push(1, values(30), stamps(2, 3))
				p.push(0, values(1, 2, 3), stamps(0, 1, 2, 3))
				Expect(next(ctx, n).errs).To(BeEmpty())
				Expect(p.data(1)).To(MatchSeriesDataV(10.0, 20, 30))
			},
		)

		Describe("Load", func() {
			var loads []int
			BeforeEach(func() { loads = nil })
			loading := func(
				load func(int) (telem.Series, telem.Series, error),
			) join.Config {
				cfg := live()
				cfg.Load = func(
					_ context.Context,
					i int,
				) (telem.Series, telem.Series, error) {
					loads = append(loads, i)
					return load(i)
				}
				return cfg
			}

			It("Should load each input other than the primary that has a clock once, "+
				"and hold its newest stored sample within one hold limit",
				func(ctx SpecContext) {
					stored := make([]float64, 17)
					for s := range stored {
						stored[s] = float64(s)
					}
					p, n := build(
						ctx,
						loading(func(int) (telem.Series, telem.Series, error) {
							return values(stored...), stamps(0, stored...), nil
						}),
						[]bool{false, false, true},
						0,
					)
					p.push(2, values(9), stamps(0, 100))
					p.push(0, values(1, 2, 3, 4), stamps(0, 17, 18, 19, 20))
					ps := next(ctx, n)
					Expect(ps.errs).To(BeEmpty())
					Expect(loads).To(Equal([]int{1}))
					Expect(p.data(1)).To(MatchSeriesDataV(16.0, 16, 16))
					p.push(0, values(5), stamps(4, 21))
					next(ctx, n)
					Expect(loads).To(Equal([]int{1}))
				},
			)

			It("Should hold a sample loaded before From in a history read",
				func(ctx SpecContext) {
					cfg := history()
					cfg.From = secs(17)
					cfg.Load = func(
						_ context.Context,
						i int,
					) (telem.Series, telem.Series, error) {
						loads = append(loads, i)
						return values(15, 16), stamps(0, 15, 16), nil
					}
					p, n := build(ctx, cfg, []bool{false, false}, 0)
					p.push(0, values(1, 2), stamps(0, 17, 18))
					p.push(1, values(19), stamps(0, 19))
					Expect(next(ctx, n).errs).To(BeEmpty())
					Expect(loads).To(Equal([]int{1}))
					Expect(p.data(1)).To(MatchSeriesDataV(16.0, 16))
				},
			)

			It("Should load nothing for an input with no stored samples",
				func(ctx SpecContext) {
					p, n := build(
						ctx,
						loading(func(int) (telem.Series, telem.Series, error) {
							return telem.Series{}, telem.Series{}, nil
						}),
						[]bool{false, false},
						0,
					)
					p.push(1, values(10), stamps(0, 1))
					p.push(0, values(1), stamps(0, 1))
					ps := next(ctx, n)
					Expect(ps.errs).To(BeEmpty())
					Expect(loads).To(Equal([]int{1}))
					Expect(p.data(1)).To(MatchSeriesDataV(10.0))
				},
			)

			It(
				"Should report a load that fails, and still join",
				func(ctx SpecContext) {
					failed := errors.New("stored read failed")
					p, n := build(
						ctx,
						loading(func(int) (telem.Series, telem.Series, error) {
							return telem.Series{}, telem.Series{}, failed
						}),
						[]bool{false, false},
						0,
					)
					p.push(1, values(10), stamps(0, 1))
					p.push(0, values(1), stamps(0, 1))
					ps := next(ctx, n)
					Expect(ps.errs).To(HaveLen(1))
					Expect(ps.errs[0]).To(MatchError(failed))
					Expect(p.data(1)).To(MatchSeriesDataV(10.0))
				},
			)
		})
	})
})
