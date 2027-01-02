// Copyright 2027 Synnax Labs, Inc.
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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/program"
	"github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/stl/math"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// windowGraph is an avg, min, or max node fed by one source node.
type windowGraph struct {
	source *node.State
	state  *node.State
	node   node.Node
	ctx    node.Context
	// emitted is true when the node emitted in its last pass, and woke is true when it
	// asked to run again.
	emitted, woke bool
	// deadlines holds each deadline that the node set.
	deadlines []telem.TimeSpan
}

// windowSpan is the duration of each window.
const windowSpan = 10 * telem.Millisecond

func newWindowGraph(
	ctx context.Context,
	kind string,
	opts ...math.Option,
) *windowGraph {
	GinkgoHelper()
	return newCountGraph(ctx, kind, 0, opts...)
}

// newCountGraph returns a graph whose node resets once it has count samples, or never
// when count is 0.
func newCountGraph(
	ctx context.Context,
	kind string,
	count int64,
	opts ...math.Option,
) *windowGraph {
	GinkgoHelper()
	reduce := ir.Node{
		Key:  "reduce",
		Type: kind,
		Inputs: types.Params{
			{Name: ir.DefaultInputParam, Type: types.F64()},
			{Name: "duration", Type: types.TimeSpan(), Value: windowSpan},
			{Name: "count", Type: types.I64(), Value: count},
			{Name: "reset", Type: types.Bool(), Value: false},
		},
		Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.F64()}},
	}
	source := ir.Node{
		Key:     "source",
		Type:    "source",
		Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.F64()}},
	}
	graph := ir.IR{
		Nodes: ir.Nodes{source, reduce},
		Edges: ir.Edges{{
			Source: ir.Handle{Node: source.Key, Param: ir.DefaultOutputParam},
			Target: ir.Handle{Node: reduce.Key, Param: ir.DefaultInputParam},
			Kind:   ir.EdgeKindContinuous,
		}},
	}
	ps := MustSucceed(node.New(graph))
	g := &windowGraph{source: ps.Node(source.Key), state: ps.Node(reduce.Key)}
	g.ctx = node.Context{
		Context:         ctx,
		Elapsed:         5 * telem.Second,
		MarkChanged:     func(int) { g.emitted = true },
		MarkSelfChanged: func() { g.woke = true },
		MarkDone:        func() {},
		SetDeadline:     func(d telem.TimeSpan) { g.deadlines = append(g.deadlines, d) },
		ReportError:     func(err error) { Fail(err.Error()) },
	}
	host := MustSucceed(math.NewHost(ctx, nil, opts...))
	g.node = MustSucceed(host.Create(node.Config{
		Node:    reduce,
		State:   g.state,
		Program: program.Program{IR: graph},
	}))
	return g
}

// window is one value that the node emitted.
type window struct {
	value     float64
	stamp     telem.TimeStamp
	alignment telem.Alignment
	timeRange telem.TimeRange
}

// push gives the node the samples at the milliseconds in millis, with the value of each
// from valueAt, and returns what the node emits until it stops waking itself.
func (g *windowGraph) push(alignment telem.Alignment, millis []int) []window {
	GinkgoHelper()
	values := make([]float64, len(millis))
	stamps := make([]telem.TimeStamp, len(millis))
	for i, m := range millis {
		values[i], stamps[i] = valueAt(m), ms(m)
	}
	data, time := telem.NewSeriesV(values...), telem.NewSeriesV(stamps...)
	data.Alignment, time.Alignment = alignment, alignment
	*g.source.Output(0), *g.source.OutputTime(0) = data, time
	g.source.Emit(node.Context{MarkChanged: func(int) {}}, 0)
	var out []window
	for range 100 {
		g.emitted, g.woke = false, false
		g.node.Next(g.ctx)
		if g.emitted {
			value, stamp := *g.state.Output(0), *g.state.OutputTime(0)
			Expect(value.Len()).To(BeEquivalentTo(1))
			Expect(stamp.Len()).To(BeEquivalentTo(1))
			out = append(out, window{
				value:     value.ValueAt[float64](0),
				stamp:     stamp.ValueAt[telem.TimeStamp](0),
				alignment: value.Alignment,
				timeRange: value.TimeRange,
			})
		}
		if !g.woke {
			return out
		}
	}
	Fail("the node woke itself 100 times")
	return out
}

func ms(
	m int,
) telem.TimeStamp {
	return telem.TimeStamp(int64(m) * int64(telem.Millisecond))
}

// valueAt is the sample at m milliseconds, which rises and falls within a window.
func valueAt(m int) float64 { return float64((m * 7) % 11) }

func span(first, last int) []int {
	out := make([]int, 0, last-first+1)
	for m := first; m <= last; m++ {
		out = append(out, m)
	}
	return out
}

// reduceWindow returns the reduction of the samples of the window [start, start+10)
// milliseconds.
func reduceWindow(kind string, start int) float64 {
	values := make([]float64, 0, 10)
	for m := start; m < start+10; m++ {
		values = append(values, valueAt(m))
	}
	out := values[0]
	sum := 0.0
	for _, v := range values {
		sum += v
		switch {
		case kind == "min" && v < out, kind == "max" && v > out:
			out = v
		}
	}
	if kind == "avg" {
		return sum / float64(len(values))
	}
	return out
}

var _ = Describe("Check: absolute windows of avg, min, and max", func() {
	DescribeTable(
		"Should end each window with the reduction of its samples, however "+
			"the input splits into series",
		func(ctx SpecContext, kind string, splits [][2]int) {
			g := newWindowGraph(ctx, kind, math.WithSampleTime())
			last := map[int]float64{}
			for _, s := range splits {
				for _, w := range g.push(telem.Alignment(s[0]), span(s[0], s[1])) {
					last[int(w.stamp/ms(10))] = w.value
				}
			}
			Expect(last).To(Equal(map[int]float64{
				0: reduceWindow(kind, 0),
				1: reduceWindow(kind, 10),
				2: reduceWindow(kind, 20),
			}))
		},
		Entry("avg in one series", "avg", [][2]int{{0, 29}}),
		Entry("avg split inside windows", "avg", [][2]int{{0, 4}, {5, 14}, {15, 29}}),
		Entry("avg split at each sample", "avg", func() [][2]int {
			out := make([][2]int, 30)
			for m := range out {
				out[m] = [2]int{m, m}
			}
			return out
		}()),
		Entry(
			"avg split at the window starts",
			"avg",
			[][2]int{{0, 9}, {10, 19}, {20, 29}},
		),
		Entry("min in one series", "min", [][2]int{{0, 29}}),
		Entry("min split inside windows", "min", [][2]int{{0, 4}, {5, 14}, {15, 29}}),
		Entry("max in one series", "max", [][2]int{{0, 29}}),
		Entry("max split inside windows", "max", [][2]int{{0, 4}, {5, 14}, {15, 29}}),
	)

	It("Should emit one value per pass for each window that a series spans, at the "+
		"last sample of the window in the series", func(ctx SpecContext) {
		g := newWindowGraph(ctx, "avg", math.WithSampleTime())
		windows := g.push(1000, span(3, 25))
		Expect(windows).To(HaveLen(3))
		for i, end := range []int{9, 19, 25} {
			Expect(windows[i].stamp).To(Equal(ms(end)))
			Expect(windows[i].alignment).To(Equal(telem.Alignment(1000 + end - 3)))
			Expect(windows[i].timeRange).To(Equal(telem.TimeRange{
				Start: ms(end),
				End:   ms(end) + 1,
			}))
		}
		Expect(windows[0].value).To(Equal(func() float64 {
			sum := 0.0
			for m := 3; m <= 9; m++ {
				sum += valueAt(m)
			}
			return sum / 7
		}()))
		Expect(windows[1].value).To(Equal(reduceWindow("avg", 10)))
	})

	It("Should ask to run again at once while it holds windows it has not "+
		"emitted", func(ctx SpecContext) {
		g := newWindowGraph(ctx, "avg", math.WithSampleTime())
		g.push(0, span(0, 29))
		Expect(g.deadlines).ToNot(BeEmpty())
		Expect(g.deadlines).To(HaveEach(BeNumerically("<=", g.ctx.Elapsed)))
	})

	It("Should restart the value of a window in the pass after the window holds the "+
		"count of samples", func(ctx SpecContext) {
		g := newCountGraph(ctx, "avg", 3, math.WithSampleTime())
		for _, pass := range []struct {
			millis []int
			value  float64
		}{
			{span(0, 2), (valueAt(0) + valueAt(1) + valueAt(2)) / 3},
			{span(3, 4), (valueAt(3) + valueAt(4)) / 2},
			{span(5, 5), (valueAt(3) + valueAt(4) + valueAt(5)) / 3},
		} {
			windows := g.push(telem.Alignment(pass.millis[0]), pass.millis)
			Expect(windows).To(HaveLen(1))
			Expect(windows[0].value).To(BeNumerically("~", pass.value, 1e-9))
		}
	})

	It("Should end a window at the first sample a duration after its start without "+
		"the option", func(ctx SpecContext) {
		g := newWindowGraph(ctx, "avg")
		mean := func(first, last int) float64 {
			sum := 0.0
			for m := first; m <= last; m++ {
				sum += valueAt(m)
			}
			return sum / float64(last-first+1)
		}
		// The windows start at 3, 13, 23, 33, and 43 milliseconds, not at multiples of
		// the duration, and each pass emits the window open at its last sample.
		for _, pass := range []struct{ first, last, start int }{
			{first: 3, last: 8, start: 3},
			{first: 9, last: 15, start: 13},
			{first: 16, last: 25, start: 23},
			{first: 26, last: 47, start: 43},
		} {
			windows := g.push(
				telem.Alignment(pass.first),
				span(pass.first, pass.last),
			)
			Expect(windows).To(HaveLen(1))
			Expect(windows[0].value).To(
				BeNumerically("~", mean(pass.start, pass.last), 1e-9),
			)
			Expect(windows[0].stamp).To(Equal(ms(pass.last)))
		}
	})
})
