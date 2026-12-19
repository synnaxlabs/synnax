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
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/ir"
	basejoin "github.com/synnaxlabs/arc/join"
	"github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/stl/join"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// checkGraph is a join node fed by one source node for each input.
type checkGraph struct {
	sources []*node.State
	state   *node.State
	node    node.Node
	ctx     node.Context
	// emitted holds the outputs that the node marked changed in its last pass.
	emitted []int
	// woke is true when the node asked to run again in its last pass.
	woke bool
	// deadlines holds each deadline that the node set in its last pass.
	deadlines []telem.TimeSpan
	errs      []error
}

func newCheckGraph(
	host *join.Host,
	inputs []types.Type,
	arrival []bool,
	primary int,
) (*checkGraph, error) {
	sym := join.Symbol(inputs, arrival, primary)
	joinNode := ir.Node{
		Key:     "join",
		Type:    join.Type,
		Inputs:  sym.Type.Inputs,
		Outputs: sym.Type.Outputs,
	}
	nodes := make(ir.Nodes, 0, len(inputs)+1)
	edges := make(ir.Edges, 0, len(inputs))
	for i, t := range inputs {
		key := "source_" + strconv.Itoa(i)
		nodes = append(nodes, ir.Node{
			Key:     key,
			Type:    "source",
			Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: t}},
		})
		edges = append(edges, ir.Edge{
			Source: ir.Handle{Node: key, Param: ir.DefaultOutputParam},
			Target: ir.Handle{Node: joinNode.Key, Param: "in_" + strconv.Itoa(i)},
			Kind:   ir.EdgeKindContinuous,
		})
	}
	nodes = append(nodes, joinNode)
	ps, err := node.New(ir.IR{Nodes: nodes, Edges: edges})
	if err != nil {
		return nil, err
	}
	g := &checkGraph{state: ps.Node(joinNode.Key)}
	for i := range inputs {
		g.sources = append(g.sources, ps.Node("source_"+strconv.Itoa(i)))
	}
	g.ctx = node.Context{
		Context:         context.Background(),
		Elapsed:         5 * telem.Second,
		MarkChanged:     func(i int) { g.emitted = append(g.emitted, i) },
		MarkSelfChanged: func() { g.woke = true },
		MarkDone:        func() {},
		SetDeadline:     func(d telem.TimeSpan) { g.deadlines = append(g.deadlines, d) },
		ReportError:     func(err error) { g.errs = append(g.errs, err) },
	}
	if g.node, err = host.Create(
		node.Config{Node: joinNode, State: g.state},
	); err != nil {
		return nil, err
	}
	return g, nil
}

// push gives input i a new series with its stamps.
func (g *checkGraph) push(i int, data, time telem.Series) {
	*g.sources[i].Output(0) = data
	*g.sources[i].OutputTime(0) = time
	g.sources[i].Emit(g.ctx, 0)
}

// next runs one pass of the join node.
func (g *checkGraph) next() {
	g.emitted, g.woke, g.deadlines = g.emitted[:0], false, g.deadlines[:0]
	g.node.Next(g.ctx)
}

// output returns the values and stamps that the node gives at out_<i>.
func (g *checkGraph) output(i int) (telem.Series, telem.Series) {
	return *g.state.Output(i), *g.state.OutputTime(i)
}

// ms returns the stamp ms milliseconds after the epoch.
func ms(m int) telem.TimeStamp {
	return telem.TimeStamp(int64(m) * int64(telem.Millisecond))
}

// stampsAt returns a series of the stamps at each of the milliseconds, at alignment.
func stampsAt(alignment telem.Alignment, millis ...int) telem.Series {
	stamps := make([]telem.TimeStamp, len(millis))
	for i, m := range millis {
		stamps[i] = ms(m)
	}
	s := telem.NewSeriesV(stamps...)
	s.Alignment = alignment
	return s
}

// span returns the milliseconds from first to last, by step.
func span(first, last, step int) []int {
	var out []int
	for m := first; m <= last; m += step {
		out = append(out, m)
	}
	return out
}

// valuesOf returns a series of one float64 for each millisecond, equal to it.
func valuesOf(millis []int) telem.Series {
	values := make([]float64, len(millis))
	for i, m := range millis {
		values[i] = float64(m)
	}
	return telem.NewSeriesV(values...)
}

func historyHost(until *telem.TimeStamp, stale func([]basejoin.Stale)) *join.Host {
	GinkgoHelper()
	return MustSucceed(join.NewHost(join.Config{
		Until: func() telem.TimeStamp { return *until },
		Stale: stale,
	}))
}

func liveHost(now *telem.TimeStamp, cfg join.Config) *join.Host {
	GinkgoHelper()
	cfg.Live = true
	cfg.Now = func() telem.TimeStamp { return *now }
	return MustSucceed(join.NewHost(cfg))
}

func twoFloats() []types.Type { return []types.Type{types.F64(), types.F64()} }

var _ = Describe("Check: the join node", func() {
	It("Should give each output the values of its input held at the primary's stamps, "+
		"with the primary's stamps, alignment, time range, and clock", func() {
		now := telem.TimeStamp(0)
		g := MustSucceed(newCheckGraph(
			liveHost(&now, join.Config{}),
			twoFloats(),
			[]bool{false, false},
			0,
		))
		primaryMillis := span(0, 9, 1)
		primary := valuesOf(primaryMillis)
		primary.Clock = 7
		primaryTime := stampsAt(1000, primaryMillis...)
		primaryTime.Clock = 7
		g.push(0, primary, primaryTime)
		other := telem.NewSeriesV(42.0)
		other.Alignment, other.Clock = 500, 9
		otherTime := stampsAt(500, 0)
		otherTime.Clock = 9
		g.push(1, other, otherTime)
		g.next()
		Expect(g.errs).To(BeEmpty())
		Expect(g.emitted).To(ConsistOf(0, 1))
		for i, want := range []float64{0, 42} {
			values, time := g.output(i)
			Expect(values.Len()).To(BeEquivalentTo(10))
			if i == 0 {
				Expect(values.Unmarshal[float64]()).
					To(Equal([]float64{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}))
			} else {
				Expect(values.Unmarshal[float64]()).
					To(HaveEach(want))
			}
			Expect(values.Alignment).To(Equal(telem.Alignment(1000)))
			Expect(values.Clock).To(BeEquivalentTo(7))
			Expect(values.TimeRange).To(Equal(telem.TimeRange{
				Start: ms(0),
				End:   ms(9) + 1,
			}))
			Expect(time.Unmarshal[telem.TimeStamp]()).
				To(Equal(primaryTime.Unmarshal[telem.TimeStamp]()))
			Expect(time.Alignment).To(Equal(telem.Alignment(1000)))
			Expect(time.Clock).To(BeEquivalentTo(7))
		}
	})

	It("Should report a refused push with the index of its input, and still take the "+
		"pushes of the other inputs", func() {
		until := telem.TimeStampMax
		g := MustSucceed(newCheckGraph(
			historyHost(&until, nil),
			[]types.Type{types.F64(), types.F64(), types.F64()},
			[]bool{false, false, false},
			0,
		))
		g.push(0, valuesOf(span(1, 3, 1)), stampsAt(0, 1, 2, 3))
		g.push(1, telem.NewSeriesV[int32](1, 2, 3), stampsAt(0, 1, 2, 3))
		g.push(2, telem.NewSeriesV(10.0, 20.0, 30.0), stampsAt(0, 1, 2, 3))
		g.next()
		Expect(g.errs).To(HaveLen(1))
		Expect(g.errs[0]).To(MatchError(validate.ErrValidation))
		Expect(g.errs[0]).To(MatchError(ContainSubstring("input 1")))
		g.push(0, valuesOf(span(4, 6, 1)), stampsAt(3, 4, 5, 6))
		g.push(1, valuesOf(span(4, 6, 1)), stampsAt(0, 4, 5, 6))
		g.next()
		Expect(g.errs).To(HaveLen(1))
		Expect(g.emitted).To(ConsistOf(0, 1, 2))
		values, time := g.output(2)
		Expect(values.Unmarshal[float64]()).To(Equal([]float64{30, 30, 30}))
		Expect(time.Unmarshal[telem.TimeStamp]()).
			To(Equal([]telem.TimeStamp{ms(4), ms(5), ms(6)}))
	})

	It("Should give no output for a stamp after the stamp that a history read has "+
		"stepped to, and give it once the read steps past it with no new frame", func() {
		until := ms(5)
		g := MustSucceed(newCheckGraph(
			historyHost(&until, nil),
			twoFloats(),
			[]bool{false, false},
			0,
		))
		millis := span(1, 10, 1)
		g.push(0, valuesOf(millis), stampsAt(0, millis...))
		g.push(1, valuesOf(millis), stampsAt(0, millis...))
		g.next()
		Expect(g.emitted).To(ConsistOf(0, 1))
		_, time := g.output(0)
		Expect(time.Unmarshal[telem.TimeStamp]()).
			To(Equal([]telem.TimeStamp{ms(1), ms(2), ms(3), ms(4), ms(5)}))
		Expect(g.woke).To(BeTrue())
		until = telem.TimeStampMax
		g.next()
		Expect(g.emitted).To(ConsistOf(0, 1))
		values, time := g.output(1)
		Expect(time.Unmarshal[telem.TimeStamp]()).
			To(Equal([]telem.TimeStamp{ms(6), ms(7), ms(8), ms(9), ms(10)}))
		Expect(values.Unmarshal[float64]()).
			To(Equal([]float64{6, 7, 8, 9, 10}))
		Expect(time.Alignment).To(Equal(telem.Alignment(5)))
		Expect(g.woke).To(BeFalse())
		g.next()
		Expect(g.emitted).To(BeEmpty())
		Expect(g.woke).To(BeFalse())
	})

	It("Should emit one run of joined samples per pass, and wake itself until it has "+
		"emitted each run", func() {
		until := telem.TimeStamp(0)
		g := MustSucceed(newCheckGraph(
			historyHost(&until, nil),
			twoFloats(),
			[]bool{false, false},
			0,
		))
		g.push(0, valuesOf(span(1, 3, 1)), stampsAt(0, 1, 2, 3))
		g.push(1, valuesOf(span(1, 3, 1)), stampsAt(0, 1, 2, 3))
		g.next()
		Expect(g.emitted).To(BeEmpty())
		Expect(g.woke).To(BeTrue())
		until = telem.TimeStampMax
		g.push(0, valuesOf(span(4, 6, 1)), stampsAt(100, 4, 5, 6))
		g.push(1, valuesOf(span(4, 6, 1)), stampsAt(0, 4, 5, 6))
		g.next()
		Expect(g.emitted).To(ConsistOf(0, 1))
		Expect(g.woke).To(BeTrue())
		values, time := g.output(0)
		Expect(time.Alignment).To(Equal(telem.Alignment(0)))
		Expect(values.Unmarshal[float64]()).To(Equal([]float64{1, 2, 3}))
		g.next()
		Expect(g.emitted).To(ConsistOf(0, 1))
		Expect(g.woke).To(BeFalse())
		values, time = g.output(1)
		Expect(time.Alignment).To(Equal(telem.Alignment(100)))
		Expect(values.Unmarshal[float64]()).To(Equal([]float64{4, 5, 6}))
		g.next()
		Expect(g.emitted).To(BeEmpty())
	})

	It("Should take the pushes of a history read while runs wait to be emitted, past "+
		"the samples that a join holds unpassed", func() {
		until := telem.TimeStamp(0)
		g := MustSucceed(newCheckGraph(
			historyHost(&until, nil),
			twoFloats(),
			[]bool{false, false},
			0,
		))
		g.push(0, valuesOf(span(1, 3, 1)), stampsAt(0, 1, 2, 3))
		g.push(1, valuesOf(span(1, 3, 1)), stampsAt(0, 1, 2, 3))
		g.next()
		g.push(0, valuesOf(span(10, 12, 1)), stampsAt(100, 10, 11, 12))
		g.push(1, valuesOf(span(10, 12, 1)), stampsAt(0, 10, 11, 12))
		g.next()
		until = telem.TimeStampMax
		g.next()
		Expect(g.woke).To(BeTrue())
		var (
			joined int64
			last   telem.TimeStamp
		)
		for pass, first := range []int{13, 40013} {
			millis := span(first, first+39_999, 1)
			g.push(
				0,
				valuesOf(millis),
				stampsAt(telem.Alignment(103+40_000*pass), millis...),
			)
			g.push(1, valuesOf(millis), stampsAt(0, millis...))
			g.next()
			Expect(g.emitted).To(ConsistOf(0, 1))
			_, time := g.output(0)
			joined += time.Len()
			last = time.ValueAt[telem.TimeStamp](-1)
		}
		Expect(g.errs).To(BeEmpty())
		Expect(joined).To(BeEquivalentTo(80_003))
		Expect(last).To(Equal(ms(80_012)))
	})

	It(
		"Should ask to run again at once while runs wait to be emitted, and only on the "+
			"next cycle while a history read waits for its stamps",
		func() {
			until := telem.TimeStamp(0)
			g := MustSucceed(newCheckGraph(
				historyHost(&until, nil),
				twoFloats(),
				[]bool{false, false},
				0,
			))
			g.push(0, valuesOf(span(1, 3, 1)), stampsAt(0, 1, 2, 3))
			g.push(1, valuesOf(span(1, 3, 1)), stampsAt(0, 1, 2, 3))
			g.next()
			Expect(g.woke).To(BeTrue())
			Expect(g.deadlines).To(BeEmpty())
			until = telem.TimeStampMax
			g.push(0, valuesOf(span(4, 6, 1)), stampsAt(100, 4, 5, 6))
			g.push(1, valuesOf(span(4, 6, 1)), stampsAt(0, 4, 5, 6))
			g.next()
			Expect(g.woke).To(BeTrue())
			Expect(
				g.deadlines,
			).To(HaveExactElements(BeNumerically("<=", g.ctx.Elapsed)))
			g.next()
			Expect(g.emitted).To(ConsistOf(0, 1))
			Expect(g.woke).To(BeFalse())
			Expect(g.deadlines).To(BeEmpty())
		},
	)

	It("Should load the stored samples of each input other than the primary that has "+
		"a clock, once, and hold the last of them for the first primary stamps", func() {
		var (
			now    = telem.TimeStamp(0)
			loaded []int
		)
		g := MustSucceed(newCheckGraph(
			liveHost(&now, join.Config{
				Load: func(
					_ context.Context,
					input int,
				) (telem.Series, telem.Series, error) {
					loaded = append(loaded, input)
					return telem.NewSeriesV(1.0, 2.0, 3.0), stampsAt(0, 0, 10, 20), nil
				},
			}),
			[]types.Type{types.F64(), types.F64(), types.F64(), types.F64()},
			[]bool{false, false, true, false},
			3,
		))
		g.push(3, valuesOf(span(25, 29, 1)), stampsAt(0, span(25, 29, 1)...))
		g.push(2, telem.NewSeriesV(7.0), stampsAt(0, 0))
		g.next()
		Expect(loaded).To(Equal([]int{0, 1}))
		Expect(g.errs).To(BeEmpty())
		Expect(g.emitted).To(ConsistOf(0, 1, 2, 3))
		for i, want := range []float64{3, 3, 7} {
			values, _ := g.output(i)
			Expect(values.Unmarshal[float64]()).
				To(Equal([]float64{want, want, want, want, want}))
		}
		g.push(3, valuesOf(span(30, 34, 1)), stampsAt(5, span(30, 34, 1)...))
		g.next()
		Expect(loaded).To(Equal([]int{0, 1}))
	})

	It("Should report a failed load, and still join the inputs", func() {
		now := telem.TimeStamp(0)
		g := MustSucceed(newCheckGraph(
			liveHost(&now, join.Config{
				Load: func(context.Context, int) (telem.Series, telem.Series, error) {
					return telem.Series{}, telem.Series{}, query.ErrNotFound
				},
			}),
			twoFloats(),
			[]bool{false, false},
			0,
		))
		g.push(0, valuesOf(span(1, 3, 1)), stampsAt(0, 1, 2, 3))
		g.push(1, valuesOf(span(1, 3, 1)), stampsAt(0, 1, 2, 3))
		g.next()
		Expect(g.errs).To(HaveLen(1))
		Expect(g.errs[0]).To(MatchError(query.ErrNotFound))
		Expect(g.emitted).To(ConsistOf(0, 1))
	})

	It("Should give a history read the same outputs from samples loaded before From "+
		"as from the same samples pushed, and load each input other than the primary "+
		"once", func() {
		until := telem.TimeStampMax
		var loads []int
		loaded := MustSucceed(newCheckGraph(
			MustSucceed(join.NewHost(join.Config{
				From:  ms(17),
				Until: func() telem.TimeStamp { return until },
				Load: func(
					_ context.Context,
					input int,
				) (telem.Series, telem.Series, error) {
					loads = append(loads, input)
					return valuesOf([]int{15, 16}), stampsAt(0, 15, 16), nil
				},
			})),
			twoFloats(),
			[]bool{false, false},
			0,
		))
		pushed := MustSucceed(newCheckGraph(
			MustSucceed(join.NewHost(join.Config{
				From:  ms(17),
				Until: func() telem.TimeStamp { return until },
			})),
			twoFloats(),
			[]bool{false, false},
			0,
		))
		loaded.push(0, valuesOf([]int{17, 18}), stampsAt(0, 17, 18))
		loaded.push(1, valuesOf([]int{19}), stampsAt(2, 19))
		pushed.push(0, valuesOf([]int{17, 18}), stampsAt(0, 17, 18))
		pushed.push(1, valuesOf([]int{15, 16, 19}), stampsAt(0, 15, 16, 19))
		loaded.next()
		pushed.next()
		Expect(loads).To(Equal([]int{1}))
		Expect(loaded.errs).To(BeEmpty())
		Expect(pushed.errs).To(BeEmpty())
		Expect(loaded.emitted).To(ConsistOf(0, 1))
		for i := range 2 {
			gotValues, gotStamps := loaded.output(i)
			wantValues, wantStamps := pushed.output(i)
			Expect(gotValues.Unmarshal[float64]()).
				To(Equal(wantValues.Unmarshal[float64]()), "values of out_%d", i)
			Expect(gotStamps.Unmarshal[telem.TimeStamp]()).
				To(Equal(wantStamps.Unmarshal[telem.TimeStamp]()), "stamps of out_%d", i)
		}
		heldValues, heldStamps := loaded.output(1)
		Expect(heldValues.Unmarshal[float64]()).To(Equal([]float64{16, 16}))
		Expect(heldStamps.Unmarshal[telem.TimeStamp]()).
			To(Equal([]telem.TimeStamp{ms(17), ms(18)}))
		loaded.push(0, valuesOf([]int{20}), stampsAt(2, 20))
		loaded.push(1, valuesOf([]int{21}), stampsAt(3, 21))
		loaded.next()
		Expect(loads).To(Equal([]int{1}))
		Expect(loaded.errs).To(BeEmpty())
	})

	It("Should report a failed load of a history read, and still join the inputs",
		func() {
			until := telem.TimeStampMax
			g := MustSucceed(newCheckGraph(
				MustSucceed(join.NewHost(join.Config{
					From:  ms(1),
					Until: func() telem.TimeStamp { return until },
					Load: func(context.Context, int) (telem.Series, telem.Series, error) {
						return telem.Series{}, telem.Series{}, query.ErrNotFound
					},
				})),
				twoFloats(),
				[]bool{false, false},
				0,
			))
			g.push(0, valuesOf(span(1, 3, 1)), stampsAt(0, 1, 2, 3))
			g.push(1, valuesOf(span(1, 4, 1)), stampsAt(0, 1, 2, 3, 4))
			g.next()
			Expect(g.errs).To(HaveLen(1))
			Expect(g.errs[0]).To(MatchError(query.ErrNotFound))
			Expect(g.emitted).To(ConsistOf(0, 1))
		},
	)

	Describe("Stale inputs", func() {
		It("Should give the stale hook each input past its hold limit once per pass, "+
			"with the limit", func() {
			var (
				until = telem.TimeStampMax
				calls [][]basejoin.Stale
			)
			g := MustSucceed(newCheckGraph(
				historyHost(&until, func(stale []basejoin.Stale) {
					calls = append(calls, append([]basejoin.Stale(nil), stale...))
				}),
				twoFloats(),
				[]bool{false, false},
				0,
			))
			primaryMillis := span(0, 100, 10)
			g.push(0, valuesOf(primaryMillis), stampsAt(0, primaryMillis...))
			g.push(1, valuesOf(span(0, 30, 10)), stampsAt(0, span(0, 30, 10)...))
			g.next()
			Expect(calls).To(Equal([][]basejoin.Stale{
				{{Input: 1, Limit: 30 * telem.Millisecond}},
			}))
			_, time := g.output(0)
			Expect(time.Unmarshal[telem.TimeStamp]()).To(HaveLen(7))
		})

		It("Should give the stale inputs in the order that the join finds them, "+
			"each once", func() {
			var (
				until = telem.TimeStampMax
				calls [][]basejoin.Stale
			)
			g := MustSucceed(newCheckGraph(
				historyHost(&until, func(stale []basejoin.Stale) {
					calls = append(calls, append([]basejoin.Stale(nil), stale...))
				}),
				[]types.Type{types.F64(), types.F64(), types.F64()},
				[]bool{false, false, false},
				0,
			))
			primaryMillis := span(0, 100, 10)
			g.push(0, valuesOf(primaryMillis), stampsAt(0, primaryMillis...))
			g.push(1, valuesOf(span(0, 20, 10)), stampsAt(0, span(0, 20, 10)...))
			g.push(2, valuesOf(span(40, 50, 10)), stampsAt(0, span(40, 50, 10)...))
			g.next()
			Expect(calls).To(Equal([][]basejoin.Stale{{
				{Input: 2},
				{Input: 1, Limit: 30 * telem.Millisecond},
			}}))
		})

		It(
			"Should give the hook each stale input once while runs wait to be emitted, "+
				"and again in a pass after they are emitted",
			func() {
				var (
					until = telem.TimeStamp(0)
					calls [][]basejoin.Stale
				)
				g := MustSucceed(newCheckGraph(
					historyHost(&until, func(stale []basejoin.Stale) {
						calls = append(calls, append([]basejoin.Stale(nil), stale...))
					}),
					twoFloats(),
					[]bool{false, false},
					0,
				))
				g.push(0, valuesOf(span(1, 3, 1)), stampsAt(0, 1, 2, 3))
				g.push(1, valuesOf(span(1, 3, 1)), stampsAt(0, 1, 2, 3))
				g.next()
				g.push(0, valuesOf(span(10, 12, 1)), stampsAt(100, 10, 11, 12))
				g.next()
				g.push(0, valuesOf(span(20, 22, 1)), stampsAt(200, 20, 21, 22))
				g.push(1, valuesOf(span(20, 22, 1)), stampsAt(0, 20, 21, 22))
				g.next()
				until = telem.TimeStampMax
				g.next()
				stale := []basejoin.Stale{{Input: 1, Limit: 3 * telem.Millisecond}}
				Expect(calls).To(Equal([][]basejoin.Stale{stale}))
				Expect(g.woke).To(BeTrue())
				g.push(0, valuesOf(span(30, 32, 1)), stampsAt(300, 30, 31, 32))
				g.next()
				for range 10 {
					if !g.woke {
						break
					}
					g.next()
				}
				Expect(g.woke).To(BeFalse())
				Expect(calls).To(Equal([][]basejoin.Stale{stale}))
				g.push(0, valuesOf(span(40, 42, 1)), stampsAt(400, 40, 41, 42))
				g.next()
				Expect(calls).To(Equal([][]basejoin.Stale{stale, stale}))
			},
		)

		It("Should give the hook only the inputs that go stale in a later pass while "+
			"runs wait to be emitted", func() {
			var (
				until = telem.TimeStamp(0)
				calls [][]basejoin.Stale
			)
			g := MustSucceed(newCheckGraph(
				historyHost(&until, func(stale []basejoin.Stale) {
					calls = append(calls, append([]basejoin.Stale(nil), stale...))
				}),
				[]types.Type{types.F64(), types.F64(), types.F64()},
				[]bool{false, false, false},
				0,
			))
			for i := range 3 {
				g.push(i, valuesOf(span(1, 3, 1)), stampsAt(0, 1, 2, 3))
			}
			g.next()
			g.push(0, valuesOf(span(10, 12, 1)), stampsAt(100, 10, 11, 12))
			g.push(2, valuesOf(span(10, 12, 1)), stampsAt(100, 10, 11, 12))
			g.next()
			for i := range 3 {
				g.push(i, valuesOf(span(20, 22, 1)), stampsAt(200, 20, 21, 22))
			}
			g.next()
			until = telem.TimeStampMax
			g.next()
			Expect(calls).To(HaveExactElements(
				HaveExactElements(HaveField("Input", 1)),
			))
			Expect(g.woke).To(BeTrue())
			g.push(0, valuesOf(span(30, 32, 1)), stampsAt(300, 30, 31, 32))
			g.push(1, valuesOf(span(30, 32, 1)), stampsAt(300, 30, 31, 32))
			g.next()
			Expect(calls).To(HaveExactElements(
				HaveExactElements(HaveField("Input", 1)),
				HaveExactElements(HaveField("Input", 2)),
			))
		})

		It("Should not give the stale inputs of an earlier pass again", func() {
			var (
				until = telem.TimeStampMax
				calls int
			)
			g := MustSucceed(newCheckGraph(
				historyHost(&until, func([]basejoin.Stale) { calls++ }),
				twoFloats(),
				[]bool{false, false},
				0,
			))
			g.push(0, valuesOf(span(0, 30, 10)), stampsAt(0, span(0, 30, 10)...))
			g.push(1, valuesOf(span(20, 30, 10)), stampsAt(0, span(20, 30, 10)...))
			g.next()
			Expect(calls).To(Equal(1))
			g.push(0, valuesOf(span(40, 50, 10)), stampsAt(4, span(40, 50, 10)...))
			g.push(1, valuesOf(span(40, 50, 10)), stampsAt(0, span(40, 50, 10)...))
			g.next()
			Expect(g.emitted).To(ConsistOf(0, 1))
			Expect(calls).To(Equal(1))
		})

		It("Should give a live input that stops arriving with its arrival window as "+
			"its limit", func() {
			var (
				now   = telem.TimeStamp(0)
				calls [][]basejoin.Stale
				// frames holds the pass in which each call came.
				frames []int
			)
			frame := 0
			g := MustSucceed(newCheckGraph(
				liveHost(&now, join.Config{
					Stale: func(stale []basejoin.Stale) {
						calls = append(calls, append([]basejoin.Stale(nil), stale...))
						frames = append(frames, frame)
					},
				}),
				twoFloats(),
				[]bool{false, false},
				0,
			))
			for ; frame < 5; frame++ {
				now = ms(100 * frame)
				millis := span(100*frame, 100*frame+90, 10)
				g.push(0, valuesOf(millis), stampsAt(
					telem.Alignment(10*frame),
					millis...,
				))
				if frame == 0 {
					g.push(1, telem.NewSeriesV(1.0), stampsAt(0, 0))
				}
				g.next()
			}
			Expect(frames).To(Equal([]int{4}))
			Expect(calls).To(Equal([][]basejoin.Stale{
				{{Input: 1, Limit: 300 * telem.Millisecond}},
			}))
		})

		It("Should not call the stale hook in a pass where no stamp drops", func() {
			var (
				until = telem.TimeStampMax
				calls int
			)
			g := MustSucceed(newCheckGraph(
				historyHost(&until, func([]basejoin.Stale) { calls++ }),
				twoFloats(),
				[]bool{false, false},
				0,
			))
			millis := span(0, 30, 10)
			g.push(0, valuesOf(millis), stampsAt(0, millis...))
			g.push(1, valuesOf(millis), stampsAt(0, millis...))
			g.next()
			Expect(calls).To(BeZero())
		})

		It("Should give a live join's stale inputs only once its primary has "+
			"settled", func() {
			var (
				now   = telem.TimeStamp(0)
				calls [][]basejoin.Stale
				// frames holds the pass in which each call came.
				frames []int
			)
			frame := 0
			g := MustSucceed(newCheckGraph(
				liveHost(&now, join.Config{
					Stale: func(stale []basejoin.Stale) {
						calls = append(calls, append([]basejoin.Stale(nil), stale...))
						frames = append(frames, frame)
					},
				}),
				twoFloats(),
				[]bool{false, false},
				0,
			))
			for ; frame < 5; frame++ {
				now = ms(100 * frame)
				millis := span(100*frame, 100*frame+90, 10)
				g.push(0, valuesOf(millis), stampsAt(
					telem.Alignment(10*frame),
					millis...,
				))
				g.next()
			}
			Expect(frames).To(Equal([]int{3, 4}))
			Expect(calls).To(HaveEach(Equal([]basejoin.Stale{{Input: 1}})))
		})
	})

	It("Should pair an arrival-timed input of a live join by its arrival", func() {
		now := telem.TimeStamp(0)
		g := MustSucceed(newCheckGraph(
			liveHost(&now, join.Config{}),
			twoFloats(),
			[]bool{false, true},
			0,
		))
		g.push(1, telem.NewSeriesV(5.0, 6.0), stampsAt(0, 500, 600))
		g.push(0, valuesOf(span(1, 3, 1)), stampsAt(0, 1, 2, 3))
		g.next()
		Expect(g.errs).To(BeEmpty())
		values, _ := g.output(1)
		Expect(values.Unmarshal[float64]()).To(Equal([]float64{6, 6, 6}))
	})

	It("Should join string inputs", func() {
		until := telem.TimeStampMax
		g := MustSucceed(newCheckGraph(
			historyHost(&until, nil),
			[]types.Type{types.F64(), types.String()},
			[]bool{false, false},
			0,
		))
		g.push(0, valuesOf(span(1, 3, 1)), stampsAt(0, 1, 2, 3))
		g.push(1, telem.NewSeriesV("a", "bb"), stampsAt(0, 1, 3))
		g.next()
		values, _ := g.output(1)
		Expect(values.Unmarshal[string]()).To(Equal([]string{"a", "a", "bb"}))
	})

	DescribeTable(
		"Should refuse a node that the join cannot take",
		func(live bool, arrival []bool, primary int) {
			var host *join.Host
			now, until := telem.TimeStamp(0), telem.TimeStampMax
			if live {
				host = liveHost(&now, join.Config{})
			} else {
				host = historyHost(&until, nil)
			}
			Expect(newCheckGraph(host, twoFloats(), arrival, primary)).Error().
				To(MatchError(validate.ErrValidation))
		},
		Entry("a primary past the last input", true, []bool{false, false}, 2),
		Entry("a negative primary", true, []bool{false, false}, -1),
		Entry("an arrival-timed primary", true, []bool{true, false}, 0),
		Entry(
			"an arrival-timed input of a history join",
			false,
			[]bool{false, true},
			0,
		),
	)

	It("Should leave a node of another type to another factory", func() {
		until := telem.TimeStampMax
		Expect(historyHost(&until, nil).Create(node.Config{
			Node: ir.Node{Key: "other", Type: "join"},
		})).Error().To(MatchError(query.ErrNotFound))
	})

	DescribeTable("Should refuse a host that cannot run",
		func(cfg join.Config) {
			Expect(join.NewHost(cfg)).Error().To(MatchError(validate.ErrValidation))
		},
		Entry("a live host with no clock", join.Config{Live: true}),
		Entry("a history host with no pacing", join.Config{}),
	)

	It("Should name the node with a character that no channel name or Arc identifier "+
		"holds", func() {
		Expect(join.Type).To(ContainSubstring("\x00"))
		sym := join.Symbol(twoFloats(), []bool{false, true}, 1)
		Expect(sym.Name).To(Equal(join.Type))
		names := make([]string, 0, len(sym.Type.Inputs))
		for _, p := range sym.Type.Inputs {
			names = append(names, p.Name)
		}
		Expect(names).To(Equal([]string{
			"in_0", "in_1", "primary", "arrival_0", "arrival_1",
		}))
		Expect(sym.Type.Outputs).To(HaveLen(2))
		Expect(sym.Type.Outputs[1].Name).To(Equal("out_1"))
	})
})
