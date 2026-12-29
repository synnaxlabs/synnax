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

func next(ctx context.Context, n node.Node) pass { return nextAt(ctx, n, elapsed) }

func nextAt(ctx context.Context, n node.Node, elapsed telem.TimeSpan) pass {
	var p pass
	n.Next(node.Context{
		Context:         ctx,
		Elapsed:         elapsed,
		MarkChanged:     func(i int) { p.changed = append(p.changed, i) },
		MarkSelfChanged: func() { p.woke = true },
		SetDeadline: func(d telem.TimeSpan) {
			if !p.timed || d < p.deadline {
				p.timed, p.deadline = true, d
			}
		},
		ReportError: func(err error) { p.errs = append(p.errs, err) },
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
		until   telem.TimeStamp
		missing [][]int
	)
	BeforeEach(func() {
		until, missing = telem.TimeStampMax, nil
	})
	record := func(m []int) { missing = append(missing, slices.Clone(m)) }
	live := func() join.Config {
		return join.Config{
			Live:    true,
			Missing: record,
		}
	}
	history := func() join.Config {
		return join.Config{
			Until:   func() telem.TimeStamp { return until },
			Missing: record,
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
			Entry("history with no Until", join.Config{}, "until"),
			Entry("Give with no Given", join.Config{
				Live: true,
				Give: func(telem.Alignments, []arcjoin.Domain) telem.Alignment {
					return 0
				},
			}, "given"),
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
			func(ctx SpecContext, arrival []bool, primary int, msg string) {
				p := compile(ctx, join.Symbol(floats(2), arrival, primary), floats(2))
				host := MustSucceed(join.NewHost(join.Config{Live: true}))
				Expect(p.create(host)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(msg)),
				))
			},
			Entry("a primary out of range", []bool{false, false}, 2,
				"primary input 2 is not one of the 2 inputs"),
			Entry("an arrival-timed primary", []bool{true, false}, 0,
				"primary input 0 cannot pair by arrival"),
		)
	})

	Describe("Next with no primary", func() {
		const own uint32 = 3
		// on returns a float64 series on clock.
		on := func(clock uint32, vs ...float64) telem.Series {
			series := telem.NewSeriesV(vs...)
			series.Clock = clock
			return series
		}
		// every returns the seconds from first to last, half a second apart.
		every := func(first, last float64) []float64 {
			var out []float64
			for s := first; s <= last; s += 0.5 {
				out = append(out, s)
			}
			return out
		}
		// drain runs passes at the given time until no run waits. It returns the
		// seconds of the outputs, their clocks, and the last pass.
		drain := func(ctx SpecContext, p program, n node.Node, at telem.TimeSpan) (
			seconds []float64,
			clocks []uint32,
			last pass,
		) {
			GinkgoHelper()
			for {
				last = nextAt(ctx, n, at)
				Expect(last.errs).To(BeEmpty())
				if len(last.changed) > 0 {
					data, t := p.output(0)
					clocks = append(clocks, data.Clock, t.Clock)
					for _, s := range t.Unmarshal[telem.TimeStamp]() {
						seconds = append(seconds, float64(s)/float64(telem.Second))
					}
				}
				if !last.timed || last.deadline > at {
					return seconds, clocks, last
				}
			}
		}

		It("Should refuse a config with no clock for the outputs", func(
			ctx SpecContext,
		) {
			p := compile(
				ctx,
				join.Symbol(floats(2), []bool{false, false}, arcjoin.Automatic),
				floats(2),
			)
			Expect(p.create(MustSucceed(join.NewHost(live())))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("needs a clock for its outputs")),
			))
		})

		It("Should load each input with a clock at the first stamp of any of them",
			func(ctx SpecContext) {
				type load struct {
					input      int
					at, before telem.TimeStamp
					count      int64
				}
				var loads []load
				cfg := live()
				cfg.Clock = own
				cfg.Load = func(
					_ context.Context,
					i int,
					at, before telem.TimeStamp,
					count int64,
				) ([]join.Part, error) {
					loads = append(loads, load{i, at, before, count})
					if i == 0 {
						return nil, nil
					}
					return []join.Part{
						{Data: on(9, 1), Time: stamps(0, 1)},
						{Data: on(9, 2), Time: stamps(telem.NewAlignment(1, 0), 2)},
					}, nil
				}
				p, n := build(ctx, cfg, []bool{false, false, true}, arcjoin.Automatic)
				p.push(2, on(0, 7), telem.Series{DataType: telem.TimestampT})
				Expect(next(ctx, n).changed).To(BeEmpty())
				Expect(loads).To(BeEmpty())
				p.push(0, on(8, 10), stamps(0, 4))
				Expect(next(ctx, n).errs).To(BeEmpty())
				Expect(loads).To(Equal([]load{
					{0, secs(4), secs(4), arcjoin.LookBack},
					{1, secs(4), telem.TimeStampMax, arcjoin.LookBack},
				}))
				Expect(p.data(0)).To(MatchSeriesDataV(10.0))
				Expect(p.data(1)).To(MatchSeriesDataV(2.0))
				Expect(p.data(2)).To(MatchSeriesDataV(7.0))
			},
		)

		It("Should give the outputs that wait for an input once the timer finds that "+
			"it stopped", func(ctx SpecContext) {
			cfg := live()
			cfg.Clock = own
			p, n := build(ctx, cfg, []bool{false, false}, arcjoin.Automatic)
			first, second := every(0, 3), every(0.25, 5.25)
			p.push(0, on(8, first...), stamps(0, first...))
			p.push(1, on(9, second...), stamps(0, second...))
			seconds, _, waiting := drain(ctx, p, n, elapsed)
			Expect(seconds[len(seconds)-1]).To(Equal(3.0))
			Expect(waiting.woke).To(BeTrue())
			// An input has stopped once it is quiet for longer than Stop.
			Expect(waiting.deadline).To(Equal(elapsed + arcjoin.Stop + 1))
			seconds, clocks, last := drain(ctx, p, n, waiting.deadline)
			Expect(seconds).To(Equal(every(3.25, 5.25)))
			Expect(clocks).To(HaveEach(own))
			Expect(last.timed).To(BeFalse())
		})

		It("Should number the outputs by the clocks that ClockOf returns", func(
			ctx SpecContext,
		) {
			numbers := func(cfg join.Config, a, b uint32) []telem.Alignment {
				GinkgoHelper()
				cfg.Clock = own
				p, n := build(ctx, cfg, []bool{false, false}, arcjoin.Automatic)
				p.push(0, on(a, 1), stamps(5, 1))
				p.push(1, on(b, 2), stamps(6, 1))
				Expect(next(ctx, n).errs).To(BeEmpty())
				_, t := p.output(0)
				Expect(t.Len()).To(BeEquivalentTo(1))
				return []telem.Alignment{t.Alignment}
			}
			private := live()
			private.ClockOf = func(clock uint32) uint32 { return clock - 100 }
			Expect(numbers(private, 108, 109)).To(Equal(numbers(live(), 8, 9)))
			Expect(numbers(live(), 108, 109)).ToNot(Equal(numbers(live(), 8, 9)))
		})

		It("Should give the outputs of a pass as one series that Give numbers, and "+
			"take the alignments of an input from Given", func(ctx SpecContext) {
			numbers := func(cfg join.Config) ([]telem.Series, []telem.Alignment) {
				GinkgoHelper()
				cfg.Clock = own
				p, n := build(ctx, cfg, []bool{false, false}, arcjoin.Automatic)
				p.push(0, on(8, 1, 2, 3), stamps(5, 1, 2, 3))
				p.push(1, on(9, 1, 2, 3), stamps(6, 1, 2, 3))
				var (
					runs []telem.Series
					all  []telem.Alignment
				)
				for {
					Expect(next(ctx, n).errs).To(BeEmpty())
					_, t := p.output(0)
					if len(runs) > 0 && t.Alignment == runs[len(runs)-1].Alignment {
						return runs, all
					}
					runs = append(runs, t)
					all = append(all, t.Alignment)
				}
			}
			cut, want := numbers(history())
			Expect(cut).To(HaveLen(3))
			var (
				cfg  = history()
				gave []telem.Alignment
			)
			cfg.Give = func(
				all telem.Alignments,
				domains []arcjoin.Domain,
			) telem.Alignment {
				gave = slices.AppendSeq(gave, all.All())
				Expect(domains).To(HaveLen(1))
				Expect(domains[0].Index).To(Equal(all[0].First.DomainIndex()))
				return telem.NewAlignment(7, 0)
			}
			cfg.Given = func(t telem.Series) telem.Alignments {
				if t.Clock != 9 {
					return nil
				}
				return telem.Alignments{
					{First: 6, Count: 1},
					{First: 16, Step: 1, Count: 2},
				}
			}
			whole, _ := numbers(cfg)
			Expect(whole).To(HaveLen(1))
			Expect(whole[0].Alignment).To(Equal(telem.NewAlignment(7, 0)))
			Expect(whole[0].Len()).To(BeEquivalentTo(3))
			Expect(gave).To(Equal([]telem.Alignment{want[0], want[1] + 9, want[2] + 9}))
		})

		It("Should give no output from To on in a history read", func(ctx SpecContext) {
			cfg := history()
			cfg.Clock, cfg.To = own, secs(3)
			p, n := build(ctx, cfg, []bool{false, false}, arcjoin.Automatic)
			p.push(0, on(8, 0, 1, 2, 3, 4), stamps(0, 0, 1, 2, 3, 4))
			p.push(1, on(8, 0, 1, 2, 3, 4), stamps(0, 0, 1, 2, 3, 4))
			seconds, _, _ := drain(ctx, p, n, elapsed)
			Expect(seconds).To(Equal([]float64{0, 1, 2}))
		})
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

		DescribeTable("Should pair an arrival-timed input by arrival",
			func(ctx SpecContext, cfg func() join.Config) {
				p, n := build(ctx, cfg(), []bool{false, true}, 0)
				p.push(1, values(5), stamps(0, 100))
				p.push(0, values(1, 2), stamps(0, 1, 2))
				Expect(next(ctx, n).changed).To(Equal([]int{0, 1}))
				Expect(p.data(1)).To(MatchSeriesDataV(5.0, 5))
				p.push(0, values(3), stamps(2, 3))
				Expect(next(ctx, n).changed).To(Equal([]int{0, 1}))
				Expect(p.data(1)).To(MatchSeriesDataV(5.0))
			},
			Entry("in a live join", live),
			Entry("in a history join", history),
		)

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

		// jumped pushes primary samples at 16 s and 22 s whose alignments do not touch,
		// so a history join gives two runs. It passes the join once with both, and
		// returns that pass.
		jumped := func(ctx SpecContext, p program, n node.Node) pass {
			GinkgoHelper()
			until = 0
			p.push(1, values(15, 16, 22), stamps(0, 15, 16, 22))
			p.push(0, values(1), stamps(0, 16))
			Expect(next(ctx, n).changed).To(BeEmpty())
			until = telem.TimeStampMax
			p.push(0, values(3), stamps(2, 22))
			first := next(ctx, n)
			Expect(first.changed).To(Equal([]int{0, 1}))
			Expect(first.woke).To(BeTrue())
			want, _ := joined(0, []float64{16}, 16)
			Expect(p.data(1)).To(MatchSeries(want))
			return first
		}

		It("Should emit one run per pass, and start a new output series after a jump "+
			"of the primary's alignments", func(ctx SpecContext) {
			p, n := build(ctx, history(), []bool{false, false}, 0)
			jumped(ctx, p, n)
			second := next(ctx, n)
			Expect(second.changed).To(Equal([]int{0, 1}))
			Expect(second.woke).To(BeFalse())
			want, wantTime := joined(2, []float64{22}, 22)
			b, bTime := p.output(1)
			Expect(b).To(MatchSeries(want))
			Expect(bTime).To(MatchSeries(wantTime))
			Expect(next(ctx, n).changed).To(BeEmpty())
		})

		It(
			"Should give the missing hook each input with no sample at a stamp, in each "+
				"pass that finds it",
			func(ctx SpecContext) {
				p, n := build(ctx, live(), []bool{false, false}, 0)
				for s := range 2 {
					p.push(0, values(1), stamps(telem.Alignment(s), float64(s)))
					Expect(next(ctx, n).changed).To(BeEmpty())
				}
				Expect(missing).To(Equal([][]int{{1}, {1}}))
				p.push(1, values(20), stamps(0, 2))
				p.push(0, values(1), stamps(2, 2))
				Expect(next(ctx, n).changed).To(Equal([]int{0, 1}))
				Expect(missing).To(HaveLen(2))
			},
		)

		It("Should give the missing hook an input once while earlier runs wait",
			func(ctx SpecContext) {
				p, n := build(ctx, history(), []bool{false, false}, 0)
				until = 0
				p.push(1, values(16, 22), stamps(0, 16, 22))
				p.push(0, values(0, 1), stamps(0, 10, 16))
				Expect(next(ctx, n).changed).To(BeEmpty())
				until = telem.TimeStampMax
				p.push(0, values(3), stamps(3, 22))
				Expect(next(ctx, n).woke).To(BeTrue())
				Expect(next(ctx, n).changed).To(Equal([]int{0, 1}))
				Expect(missing).To(Equal([][]int{{1}}))
			},
		)

		It("Should give no output while More reports true, and wake itself", func(
			ctx SpecContext,
		) {
			more, cfg := true, live()
			cfg.More = func() bool { return more }
			p, n := build(ctx, cfg, []bool{false, false}, 0)
			p.push(0, values(1, 2, 3), stamps(0, 1, 2, 3))
			p.push(1, values(10), stamps(0, 1))
			held := next(ctx, n)
			Expect(held.changed).To(BeEmpty())
			Expect(held.woke).To(BeTrue())
			p.push(1, values(20, 30), stamps(1, 2, 3))
			Expect(next(ctx, n).changed).To(BeEmpty())
			// The last pass brings no samples and gives the outputs of all of them.
			more = false
			Expect(next(ctx, n).changed).To(Equal([]int{0, 1}))
			Expect(p.data(0)).To(MatchSeriesDataV[float64](1, 2, 3))
			Expect(p.data(1)).To(MatchSeriesDataV[float64](10, 20, 30))
		})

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
			first := jumped(ctx, p, n)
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
				jumped(ctx, p, n)
				p.push(1, values(23), stamps(19, 23))
				p.push(0, values(4), stamps(3, 23))
				second := next(ctx, n)
				Expect(second.changed).To(Equal([]int{0, 1}))
				Expect(second.woke).To(BeFalse())
				want, _ := joined(2, []float64{22, 23}, 22, 23)
				Expect(p.data(1)).To(MatchSeries(want))
			},
		)

		It("Should pass the pushes of each pass while earlier runs wait, so a fast "+
			"input stays under the join's cap", func(ctx SpecContext) {
			p, n := build(ctx, history(), []bool{false, false}, 0)
			jumped(ctx, p, n)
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
				load func(int, telem.TimeStamp) (telem.Series, telem.Series, error),
			) join.Config {
				cfg := live()
				cfg.Load = func(
					_ context.Context,
					i int,
					at, _ telem.TimeStamp,
					count int64,
				) ([]join.Part, error) {
					Expect(count).To(BeEquivalentTo(1))
					loads = append(loads, i)
					data, time, err := load(i, at)
					if err != nil || time.Len() == 0 {
						return nil, err
					}
					return []join.Part{{Data: data, Time: time}}, nil
				}
				return cfg
			}

			It("Should load each input other than the primary that has a clock once, "+
				"and hold its newest stored sample",
				func(ctx SpecContext) {
					stored := make([]float64, 17)
					for s := range stored {
						stored[s] = float64(s)
					}
					p, n := build(
						ctx,
						loading(
							func(int, telem.TimeStamp) (telem.Series, telem.Series, error) {
								return values(stored...), stamps(0, stored...), nil
							},
						),
						[]bool{false, false, true},
						0,
					)
					p.push(2, values(9), stamps(0, 100))
					p.push(0, values(1, 2, 3, 4), stamps(0, 17, 18, 19, 20))
					ps := next(ctx, n)
					Expect(ps.errs).To(BeEmpty())
					Expect(loads).To(Equal([]int{1}))
					Expect(p.data(1)).To(MatchSeriesDataV(16.0, 16, 16, 16))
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
						at, before telem.TimeStamp,
						count int64,
					) ([]join.Part, error) {
						Expect(at).To(Equal(secs(17)))
						Expect(before).To(Equal(secs(17)))
						Expect(count).To(BeEquivalentTo(1))
						loads = append(loads, i)
						return []join.Part{
							{Data: values(15), Time: stamps(0, 15)},
							{Data: values(16), Time: stamps(1, 16)},
						}, nil
					}
					p, n := build(ctx, cfg, []bool{false, false}, 0)
					p.push(0, values(1, 2), stamps(0, 17, 18))
					p.push(1, values(19), stamps(0, 19))
					Expect(next(ctx, n).errs).To(BeEmpty())
					Expect(loads).To(Equal([]int{1}))
					Expect(p.data(1)).To(MatchSeriesDataV(16.0, 16))
				},
			)

			It("Should convert loaded samples to the data type of the input", func(
				ctx SpecContext,
			) {
				p, n := build(
					ctx,
					loading(
						func(int, telem.TimeStamp) (telem.Series, telem.Series, error) {
							return telem.NewSeriesV[int64](16), stamps(0, 1), nil
						},
					),
					[]bool{false, false},
					0,
				)
				p.push(0, values(1), stamps(0, 2))
				Expect(next(ctx, n).errs).To(BeEmpty())
				Expect(p.data(1)).To(MatchSeriesDataV(16.0))
			})

			It("Should give an output for each stamp of a first frame that the store "+
				"already holds", func(ctx SpecContext) {
				p, n := build(
					ctx,
					loading(
						func(int, telem.TimeStamp) (telem.Series, telem.Series, error) {
							return values(30), stamps(0, 3), nil
						},
					),
					[]bool{false, false},
					0,
				)
				p.push(0, values(1, 2, 3), stamps(0, 1, 2, 3))
				p.push(1, values(10, 20, 30), stamps(0, 1, 2, 3))
				Expect(next(ctx, n).errs).To(BeEmpty())
				Expect(p.data(1)).To(MatchSeriesDataV(10.0, 20, 30))
			})

			It("Should load at the first stamp of the primary, after a pass without it",
				func(ctx SpecContext) {
					var at telem.TimeStamp
					p, n := build(
						ctx,
						loading(func(
							_ int,
							first telem.TimeStamp,
						) (telem.Series, telem.Series, error) {
							at = first
							return values(10, 50), stamps(0, 1, 5), nil
						}),
						[]bool{false, false},
						0,
					)
					p.push(1, values(40, 50), stamps(0, 4, 5))
					Expect(next(ctx, n).errs).To(BeEmpty())
					Expect(loads).To(BeEmpty())
					p.push(0, values(1, 2, 3), stamps(0, 3, 4, 5))
					Expect(next(ctx, n).errs).To(BeEmpty())
					Expect(loads).To(Equal([]int{1}))
					Expect(at).To(Equal(secs(3)))
					Expect(p.data(1)).To(MatchSeriesDataV(10.0, 40, 50))
				},
			)

			It("Should load nothing for an input with no stored samples",
				func(ctx SpecContext) {
					p, n := build(
						ctx,
						loading(
							func(int, telem.TimeStamp) (telem.Series, telem.Series, error) {
								return telem.Series{}, telem.Series{}, nil
							},
						),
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
						loading(
							func(int, telem.TimeStamp) (telem.Series, telem.Series, error) {
								return telem.Series{}, telem.Series{}, failed
							},
						),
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
