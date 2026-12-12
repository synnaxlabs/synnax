// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculator_test

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/calculation/calculator"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/unsafe"
)

type benchEnv struct {
	ctx        context.Context
	node       testutil.Node
	closer     io.MultiCloser
	channelSvc *channel.Service
	creator    calctestutil.Creator
}

func newBenchEnv(b *testing.B) *benchEnv {
	b.Helper()
	gomega.RegisterTestingT(b)
	node := testutil.OpenNode(b.Context())
	groupSvc, err := group.OpenService(b.Context(), group.ServiceConfig{
		NameRules: channeltestutil.NameRules(),
		DB:        node.DB,
	})
	if err != nil {
		b.Fatalf("failed to open group service: %v", err)
	}

	labelSvc := MustSucceed(label.OpenService(b.Context(), label.ServiceConfig{
		DB: node.DB,
	}))
	statusSvc := MustSucceed(status.OpenService(b.Context(), status.ServiceConfig{
		DB: node.DB,
	}))
	channelSvc := MustSucceed(channel.OpenService(b.Context(), channel.ServiceConfig{
		Channel: node.Channel,
		TS:      node.Storage.TS,
		Framer:  node.Framer,
		DB:      node.DB,
		HostKey: node.Identity.HostKey,
		Status:  statusSvc,
		Group:   groupSvc,
	}))
	calcSvc := MustSucceed(calculation.OpenService(
		b.Context(),
		calculation.ServiceConfig{
			DB:      node.DB,
			Channel: channelSvc,
			Framer:  node.Framer,
		},
	))
	return &benchEnv{
		ctx:        b.Context(),
		node:       node,
		channelSvc: channelSvc,
		creator: calctestutil.Creator{
			DB:          node.DB,
			Channel:     channelSvc,
			Calculation: calcSvc,
		},
		closer: io.MultiCloser{
			node, groupSvc, calcSvc, channelSvc, statusSvc, labelSvc,
		},
	}
}

func (e *benchEnv) close(b *testing.B) {
	b.Helper()
	if err := e.closer.Close(); err != nil {
		b.Errorf("failed to close env: %v", err)
	}
}

func (e *benchEnv) openCalculator(
	b *testing.B,
	bases []channel.Channel,
	calc calctestutil.Calculation,
	cfgs ...calculator.Config,
) *calculator.Calculator {
	b.Helper()
	if len(bases) > 0 {
		if err := e.node.DB.WithTx(e.ctx, func(tx gorp.Tx) error {
			return e.channelSvc.NewWriter(tx).CreateMany(e.ctx, &bases)
		}); err != nil {
			b.Fatalf("failed to create base channels: %v", err)
		}
	}
	out, err := e.creator.Create(e.ctx, calc)
	if err != nil {
		b.Fatalf("failed to create calc channel: %v", err)
	}
	record, err := e.creator.CalculationOf(e.ctx, out.Key())
	if err != nil {
		b.Fatalf("failed to retrieve calculation: %v", err)
	}
	mod, err := compiler.Compile(e.ctx, e.node.DB, compiler.Config{
		ChannelService: e.channelSvc,
		Channel:        out,
		Calculation:    record,
	})
	if err != nil {
		b.Fatalf("failed to compile calculator: %v", err)
	}
	c, err := calculator.Open(
		e.ctx,
		append([]calculator.Config{{Module: mod}}, cfgs...)...,
	)
	if err != nil {
		b.Fatalf("failed to open calculator: %v", err)
	}
	return c
}

// advanceAlignment moves every series in f past its own upper bound so the next call to
// the calculator sees fresh data instead of skipping it as already consumed. It runs
// inside the timed loop: a few series updates cost far less than a timer restart.
func advanceAlignment(f frame.Frame) {
	for i, ser := range f.RawSeries() {
		ser.Alignment = ser.AlignmentBounds().Upper
		f.SetRawSeriesAt(i, ser)
	}
}

func BenchmarkCalculator_SingleInput(b *testing.B) {
	env := newBenchEnv(b)
	defer env.close(b)

	base := []channel.Channel{{Name: "input", DataType: telem.Int64T, Virtual: true}}
	calc := calctestutil.Calculation{
		Name:       "output",
		DataType:   telem.Int64T,
		Expression: "return input",
	}

	c := env.openCalculator(b, base, calc)
	defer func() {
		if err := c.Close(); err != nil {
			b.Errorf("failed to close calculator: %v", err)
		}
	}()

	inputFrame := frame.NewUnary(base[0].Key(), telem.NewSeriesV[int64](10, 20, 30))
	outputFrame := frame.Frame{}

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		advanceAlignment(inputFrame)
		if _, _, err := c.Next(env.ctx, inputFrame, outputFrame); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	b.ReportMetric(float64(3*b.N)/b.Elapsed().Seconds(), "samples/sec")
}

// BenchmarkCalculator_TypeChange runs a float64 calculation on an input whose series
// come in int32, as after a type change, so each step converts its series.
func BenchmarkCalculator_TypeChange(b *testing.B) {
	env := newBenchEnv(b)
	defer env.close(b)

	base := []channel.Channel{{Name: "input", DataType: telem.Float64T, Virtual: true}}
	calc := calctestutil.Calculation{
		Name:       "output",
		DataType:   telem.Float64T,
		Expression: "return input",
	}

	c := env.openCalculator(b, base, calc)
	defer func() {
		if err := c.Close(); err != nil {
			b.Errorf("failed to close calculator: %v", err)
		}
	}()

	inputFrame := frame.NewUnary(base[0].Key(), telem.NewSeriesV[int32](10, 20, 30))
	outputFrame := frame.Frame{}

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		advanceAlignment(inputFrame)
		if _, _, err := c.Next(env.ctx, inputFrame, outputFrame); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	b.ReportMetric(float64(3*b.N)/b.Elapsed().Seconds(), "samples/sec")
}

func BenchmarkCalculator_TwoInputs_Add(b *testing.B) {
	env := newBenchEnv(b)
	defer env.close(b)

	bases := []channel.Channel{
		{Name: "a", DataType: telem.Float32T, Virtual: true},
		{Name: "b", DataType: telem.Float32T, Virtual: true},
	}
	calc := calctestutil.Calculation{
		Name:       "sum",
		DataType:   telem.Float32T,
		Expression: "return a + b",
	}

	c := env.openCalculator(b, bases, calc)
	defer func() {
		if err := c.Close(); err != nil {
			b.Errorf("failed to close calculator: %v", err)
		}
	}()

	inputFrame := frame.NewMulti(
		[]channel.Key{bases[0].Key(), bases[1].Key()},
		[]telem.Series{
			telem.NewSeriesV[float32](1.0, 2.0, 3.0),
			telem.NewSeriesV[float32](4.0, 5.0, 6.0),
		},
	)
	outputFrame := frame.Frame{}

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		advanceAlignment(inputFrame)
		if _, _, err := c.Next(env.ctx, inputFrame, outputFrame); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	b.ReportMetric(float64(3*b.N)/b.Elapsed().Seconds(), "samples/sec")
}

func BenchmarkCalculator_MultipleInputs(b *testing.B) {
	env := newBenchEnv(b)
	defer env.close(b)

	bases := []channel.Channel{
		{Name: "w", DataType: telem.Float64T, Virtual: true},
		{Name: "x", DataType: telem.Float64T, Virtual: true},
		{Name: "y", DataType: telem.Float64T, Virtual: true},
		{Name: "z", DataType: telem.Float64T, Virtual: true},
	}
	calc := calctestutil.Calculation{
		Name:       "result",
		DataType:   telem.Float64T,
		Expression: "return w + x + y + z",
	}

	c := env.openCalculator(b, bases, calc)
	defer func() {
		if err := c.Close(); err != nil {
			b.Errorf("failed to close calculator: %v", err)
		}
	}()

	inputFrame := frame.NewMulti(
		[]channel.Key{bases[0].Key(), bases[1].Key(), bases[2].Key(), bases[3].Key()},
		[]telem.Series{
			telem.NewSeriesV(1.0, 2.0, 3.0),
			telem.NewSeriesV(4.0, 5.0, 6.0),
			telem.NewSeriesV(7.0, 8.0, 9.0),
			telem.NewSeriesV(10.0, 11.0, 12.0),
		},
	)
	outputFrame := frame.Frame{}

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		advanceAlignment(inputFrame)
		if _, _, err := c.Next(env.ctx, inputFrame, outputFrame); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	b.ReportMetric(float64(3*b.N)/b.Elapsed().Seconds(), "samples/sec")
}

func BenchmarkCalculator_NestedTwoLevel(b *testing.B) {
	env := newBenchEnv(b)
	defer env.close(b)

	base := []channel.Channel{{Name: "base", DataType: telem.Int64T, Virtual: true}}
	calc1 := calctestutil.Calculation{
		Name:       "calc1",
		DataType:   telem.Int64T,
		Expression: "return base + 1",
	}
	c1 := env.openCalculator(b, base, calc1)

	calc2 := calctestutil.Calculation{
		Name:       "calc2",
		DataType:   telem.Int64T,
		Expression: "return calc1 * 2",
	}
	c2 := env.openCalculator(b, nil, calc2)

	group := calculator.Group{c1, c2}
	defer func() {
		if err := group.Close(); err != nil {
			b.Errorf("failed to close calculator group: %v", err)
		}
	}()

	inputFrame := frame.NewUnary(base[0].Key(), telem.NewSeriesV[int64](10, 20, 30))

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		advanceAlignment(inputFrame)
		_, _ = group.Next(env.ctx, inputFrame, saveReport)
	}
	b.StopTimer()
	b.ReportMetric(float64(3*b.N)/b.Elapsed().Seconds(), "samples/sec")
}

func BenchmarkCalculator_SampleCount(b *testing.B) {
	for _, count := range []int{100, 1000, 10000, 100000} {
		b.Run(fmt.Sprintf("samples=%d", count), func(b *testing.B) {
			env := newBenchEnv(b)
			defer env.close(b)

			bases := []channel.Channel{
				{Name: "a", DataType: telem.Float64T, Virtual: true},
				{Name: "b", DataType: telem.Float64T, Virtual: true},
			}
			calc := calctestutil.Calculation{
				Name:       "result",
				DataType:   telem.Float64T,
				Expression: "return a * b",
			}

			c := env.openCalculator(b, bases, calc)
			defer func() {
				if err := c.Close(); err != nil {
					b.Errorf("failed to close calculator: %v", err)
				}
			}()

			aData := make([]float64, count)
			bData := make([]float64, count)
			for i := range count {
				aData[i] = float64(i)
				bData[i] = float64(i + 1)
			}

			inputFrame := frame.NewMulti(
				[]channel.Key{bases[0].Key(), bases[1].Key()},
				[]telem.Series{telem.NewSeriesV(aData...), telem.NewSeriesV(bData...)},
			)
			outputFrame := frame.Frame{}

			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				advanceAlignment(inputFrame)
				if _, _, err := c.Next(env.ctx, inputFrame, outputFrame); err != nil {
					b.Fatal(err)
				}
			}
			b.StopTimer()
			b.ReportMetric(float64(count*b.N)/b.Elapsed().Seconds(), "samples/sec")
		})
	}
}

func BenchmarkCalculator_ComplexExpression(b *testing.B) {
	env := newBenchEnv(b)
	defer env.close(b)

	bases := []channel.Channel{
		{Name: "a", DataType: telem.Float64T, Virtual: true},
		{Name: "b", DataType: telem.Float64T, Virtual: true},
	}
	calc := calctestutil.Calculation{
		Name:       "result",
		DataType:   telem.Float64T,
		Expression: "if a > b { return a * 2 } else { return b * 3 }",
	}

	c := env.openCalculator(b, bases, calc)
	defer func() {
		if err := c.Close(); err != nil {
			b.Errorf("failed to close calculator: %v", err)
		}
	}()

	inputFrame := frame.NewMulti(
		[]channel.Key{bases[0].Key(), bases[1].Key()},
		[]telem.Series{
			telem.NewSeriesV(10.0, 5.0, 15.0),
			telem.NewSeriesV(5.0, 10.0, 10.0),
		},
	)
	outputFrame := frame.Frame{}

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		advanceAlignment(inputFrame)
		if _, _, err := c.Next(env.ctx, inputFrame, outputFrame); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	b.ReportMetric(float64(3*b.N)/b.Elapsed().Seconds(), "samples/sec")
}

func BenchmarkCalculator_GroupScaling(b *testing.B) {
	for _, size := range []int{1, 3, 5} {
		b.Run(fmt.Sprintf("calculators=%d", size), func(b *testing.B) {
			env := newBenchEnv(b)
			defer env.close(b)

			base := []channel.Channel{
				{Name: "base", DataType: telem.Int64T, Virtual: true},
			}

			group := make(calculator.Group, 0, size)
			prevName := "base"
			for i := range size {
				calcCh := calctestutil.Calculation{
					Name:       fmt.Sprintf("calc_%d", i),
					DataType:   telem.Int64T,
					Expression: fmt.Sprintf("return %s + 1", prevName),
				}
				var bases []channel.Channel
				if i == 0 {
					bases = base
				}
				c := env.openCalculator(b, bases, calcCh)
				group = append(group, c)
				prevName = calcCh.Name
			}
			defer func() {
				if err := group.Close(); err != nil {
					b.Errorf("failed to close calculator group: %v", err)
				}
			}()

			inputFrame := frame.NewUnary(
				base[0].Key(),
				telem.NewSeriesV[int64](10, 20, 30),
			)

			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				advanceAlignment(inputFrame)
				_, _ = group.Next(env.ctx, inputFrame, saveReport)
			}
			b.StopTimer()
			b.ReportMetric(float64(3*b.N)/b.Elapsed().Seconds(), "samples/sec")
		})
	}
}

// BenchmarkCalculator_Chain runs a chain of depth int64 calculations, each the one
// before it plus one, on frames of the given sample count. The Driver's
// calculator_bench runs the same chain.
func BenchmarkCalculator_Chain(b *testing.B) {
	for _, depth := range []int{1, 3} {
		for _, count := range []int{1, 40, 400} {
			b.Run(fmt.Sprintf("samples=%d/depth=%d", count, depth), func(b *testing.B) {
				env := newBenchEnv(b)
				defer env.close(b)
				base := []channel.Channel{
					{Name: "chain_base", DataType: telem.Int64T, Virtual: true},
				}
				group := make(calculator.Group, depth)
				prev := "chain_base"
				for i := range depth {
					var bases []channel.Channel
					if i == 0 {
						bases = base
					}
					name := fmt.Sprintf("chain_%d", i)
					group[i] = env.openCalculator(b, bases, calctestutil.Calculation{
						Name:       name,
						DataType:   telem.Int64T,
						Expression: "return " + prev + " + 1",
					})
					prev = name
				}
				defer func() {
					if err := group.Close(); err != nil {
						b.Errorf("failed to close calculator group: %v", err)
					}
				}()
				data := make([]int64, count)
				for i := range count {
					data[i] = int64(i)
				}
				inputFrame := frame.NewUnary(base[0].Key(), telem.NewSeriesV(data...))
				b.ReportAllocs()
				b.ResetTimer()
				for range b.N {
					advanceAlignment(inputFrame)
					_, _ = group.Next(env.ctx, inputFrame, saveReport)
				}
				b.StopTimer()
				b.ReportMetric(float64(count*b.N)/b.Elapsed().Seconds(), "samples/sec")
			})
		}
	}
}

// BenchmarkCalculator_Clocks steps a live calculator of two stored inputs, fast + slow,
// on frames of 100 ms. With one clock, both inputs share the index of fast. With two
// clocks, slow has its own index at 1 Hz, with one sample in every tenth frame.
func BenchmarkCalculator_Clocks(b *testing.B) {
	for _, bc := range []struct {
		name      string
		rate      int
		twoClocks bool
	}{
		{"one_clock/rate=1khz", 1000, false},
		{"one_clock/rate=10khz", 10000, false},
		{"two_clocks/rate=1khz+1hz", 1000, true},
		{"two_clocks/rate=10khz+1hz", 10000, true},
	} {
		b.Run(bc.name, func(b *testing.B) { benchClocks(b, bc.rate, bc.twoClocks) })
	}
}

// createClockIndexes creates the index of the fast input, and a second index for the
// slow input when twoClocks is true. It returns the indexes, and the inputs on them for
// openCalculator to create.
func (e *benchEnv) createClockIndexes(
	b *testing.B,
	twoClocks bool,
) ([]channel.Channel, []channel.Channel) {
	b.Helper()
	indexes := []channel.Channel{{
		Name: "fast_time", DataType: telem.TimestampT, IsIndex: true,
	}}
	if twoClocks {
		indexes = append(indexes, channel.Channel{
			Name: "slow_time", DataType: telem.TimestampT, IsIndex: true,
		})
	}
	if err := e.node.DB.WithTx(e.ctx, func(tx gorp.Tx) error {
		return e.channelSvc.NewWriter(tx).CreateMany(e.ctx, &indexes)
	}); err != nil {
		b.Fatalf("failed to create index channels: %v", err)
	}
	return indexes, []channel.Channel{
		{Name: "fast", DataType: telem.Float32T, LocalIndex: indexes[0].LocalKey},
		{
			Name:       "slow",
			DataType:   telem.Float32T,
			LocalIndex: indexes[len(indexes)-1].LocalKey,
		},
	}
}

// clockFrameSpan is the span of the samples of each frame of
// BenchmarkCalculator_Clocks.
const clockFrameSpan = 100 * telem.Millisecond

func benchClocks(b *testing.B, rate int, twoClocks bool) {
	b.Helper()
	env := newBenchEnv(b)
	defer env.close(b)
	indexes, bases := env.createClockIndexes(b, twoClocks)
	// Each frame arrives at the end of its 100 ms, as it would live.
	var now telem.TimeStamp
	c := env.openCalculator(b, bases, calctestutil.Calculation{
		Name:       "sum",
		DataType:   telem.Float32T,
		Expression: "return fast + slow",
	}, calculator.Config{Now: func() telem.TimeStamp { return now }})
	defer func() {
		if err := c.Close(); err != nil {
			b.Errorf("failed to close calculator: %v", err)
		}
	}()
	frames := newClockFrames(indexes, bases, rate, twoClocks)
	var (
		outputFrame frame.Frame
		outputs     int64
	)
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		start := telem.SecondTS + telem.TimeStamp(i)*telem.TimeStamp(clockFrameSpan)
		now = start + telem.TimeStamp(clockFrameSpan)
		out, _, err := c.Next(env.ctx, frames.at(i, start), outputFrame)
		if err != nil {
			b.Fatal(err)
		}
		for _, s := range out.Get(c.Channel().Key()).Series {
			outputs += s.Len()
		}
	}
	b.StopTimer()
	if outputs == 0 {
		b.Fatal("the calculator gave no output")
	}
	b.ReportMetric(float64(outputs)/float64(b.N), "outputs/frame")
	b.ReportMetric(float64(frames.n*b.N)/b.Elapsed().Seconds(), "samples/sec")
}

// clockFrames holds the frames of BenchmarkCalculator_Clocks. plain carries the samples
// of the fast clock, and withSlow also carries one sample of the slow clock. Each frame
// reuses the series of the frames before it.
type clockFrames struct {
	plain, withSlow      frame.Frame
	fastStamp, slowStamp []telem.TimeStamp
	// fastSeries is the count of series of the fast clock in each frame.
	fastSeries int
	n          int
	interval   telem.TimeSpan
	twoClocks  bool
}

func newClockFrames(
	indexes, bases []channel.Channel,
	rate int,
	twoClocks bool,
) clockFrames {
	var (
		n        = rate / 10
		fastTime = telem.NewSeries(make([]telem.TimeStamp, n))
		slowTime = telem.NewSeries(make([]telem.TimeStamp, 1))
		keys     = []channel.Key{indexes[0].Key(), bases[0].Key(), bases[1].Key()}
		series   = []telem.Series{
			fastTime,
			telem.NewSeries(make([]float32, n)),
			telem.NewSeries(make([]float32, n)),
		}
	)
	if twoClocks {
		keys = []channel.Key{indexes[0].Key(), bases[0].Key()}
		series = series[:2]
	}
	return clockFrames{
		plain: frame.NewMulti(keys, series),
		withSlow: frame.NewMulti(
			append(slices.Clone(keys), indexes[len(indexes)-1].Key(), bases[1].Key()),
			append(
				slices.Clone(series),
				slowTime,
				telem.NewSeries(make([]float32, 1)),
			),
		),
		fastStamp:  unsafe.CastSlice[byte, telem.TimeStamp](fastTime.Data),
		slowStamp:  unsafe.CastSlice[byte, telem.TimeStamp](slowTime.Data),
		fastSeries: len(keys),
		n:          n,
		interval:   telem.Second / telem.TimeSpan(rate),
		twoClocks:  twoClocks,
	}
}

// at returns frame i of the benchmark, which holds the samples of the 100 ms from
// start. One frame in 10 carries a sample of the slow clock.
func (f clockFrames) at(i int, start telem.TimeStamp) frame.Frame {
	for k := range f.fastStamp {
		f.fastStamp[k] = start + telem.TimeStamp(k)*telem.TimeStamp(f.interval)
	}
	fr := f.plain
	if f.twoClocks && i%10 == 0 {
		fr = f.withSlow
		f.slowStamp[0] = start
	}
	fastAlignment := telem.NewAlignment(1, uint32(i*f.n))
	for k, ser := range fr.RawSeries() {
		ser.Alignment = fastAlignment
		if k >= f.fastSeries {
			ser.Alignment = telem.NewAlignment(2, uint32(i/10))
		}
		fr.SetRawSeriesAt(k, ser)
	}
	return fr
}
