// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package iterator_test

import (
	"fmt"
	"testing"

	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/telem"
)

type benchIterEnv struct {
	node        testutil.Node
	closer      io.MultiCloser
	channelSvc  *channel.Service
	creator     calctestutil.Creator
	iteratorSvc *iterator.Service
}

func newBenchIterEnv(b *testing.B) *benchIterEnv {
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

	labelSvc, err := label.OpenService(b.Context(), label.ServiceConfig{
		DB: node.DB,
	})
	if err != nil {
		b.Fatalf("failed to open label service: %v", err)
	}

	statusSvc, err := status.OpenService(b.Context(), status.ServiceConfig{
		DB: node.DB,
	})
	if err != nil {
		b.Fatalf("failed to open status service: %v", err)
	}

	channelSvc, err := channel.OpenService(b.Context(), channel.ServiceConfig{
		Channel: node.Channel,
		TS:      node.Storage.TS,
		Framer:  node.Framer,
		DB:      node.DB,
		HostKey: node.Identity.HostKey,
		Status:  statusSvc,
		Group:   groupSvc,
	})
	if err != nil {
		b.Fatalf("failed to open channel service: %v", err)
	}
	calcSvc, err := calculation.OpenService(b.Context(), calculation.ServiceConfig{
		DB:      node.DB,
		Channel: channelSvc,
		Framer:  node.Framer,
	})
	if err != nil {
		b.Fatalf("failed to open calculation service: %v", err)
	}

	iteratorSvc, err := iterator.NewService(iterator.ServiceConfig{
		DB:          node.DB,
		Framer:      node.Framer,
		Channel:     channelSvc,
		Calculation: calcSvc,
	})
	if err != nil {
		b.Fatalf("failed to open iterator service: %v", err)
	}

	return &benchIterEnv{
		node: node,
		closer: io.MultiCloser{
			node, groupSvc, calcSvc, channelSvc, statusSvc, labelSvc,
		},
		channelSvc: channelSvc,
		creator: calctestutil.Creator{
			DB:          node.DB,
			Channel:     channelSvc,
			Calculation: calcSvc,
		},
		iteratorSvc: iteratorSvc,
	}
}

func (e *benchIterEnv) close(b *testing.B) {
	b.Helper()
	if err := e.closer.Close(); err != nil {
		b.Errorf("failed to close env: %v", err)
	}
}

func (e *benchIterEnv) createChannels(
	b *testing.B,
	prefix string,
	numDataChannels int,
) (*channel.Channel, []*channel.Channel) {
	b.Helper()
	ctx := b.Context()
	indexCh := &channel.Channel{
		Name:     prefix + "_time",
		DataType: telem.TimestampT,
		IsIndex:  true,
	}
	if err := e.node.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return e.channelSvc.NewWriter(tx).Create(ctx, indexCh)
	}); err != nil {
		b.Fatalf("failed to create index channel: %v", err)
	}
	dataChannels := make([]*channel.Channel, numDataChannels)
	for i := range numDataChannels {
		dataChannels[i] = &channel.Channel{
			Name:       fmt.Sprintf("%s_sensor_%d", prefix, i),
			DataType:   telem.Float32T,
			LocalIndex: indexCh.LocalKey,
		}
		if err := e.node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return e.channelSvc.NewWriter(tx).Create(ctx, dataChannels[i])
		}); err != nil {
			b.Fatalf("failed to create data channel: %v", err)
		}
	}
	return indexCh, dataChannels
}

func (e *benchIterEnv) writeData(
	b *testing.B,
	indexCh *channel.Channel,
	dataChannels []*channel.Channel,
	samplesPerChannel int,
) {
	b.Helper()
	ctx := b.Context()
	keys := make([]channel.Key, len(dataChannels)+1)
	keys[0] = indexCh.Key()
	for i, ch := range dataChannels {
		keys[i+1] = ch.Key()
	}
	w, err := e.node.Framer.OpenWriter(ctx, framer.WriterConfig{
		Start:            telem.SecondTS,
		Keys:             keys,
		EnableAutoCommit: new(true),
		ControlSubject:   testSubject,
	})
	if err != nil {
		b.Fatalf("failed to open writer: %v", err)
	}
	timestamps := make([]telem.TimeStamp, samplesPerChannel)
	for i := range samplesPerChannel {
		timestamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
	}
	idxSeries := telem.NewSeriesV(timestamps...)
	series := make([]telem.Series, len(dataChannels)+1)
	series[0] = idxSeries
	for i := range dataChannels {
		data := make([]float32, samplesPerChannel)
		for j := range samplesPerChannel {
			data[j] = float32(i*100 + j)
		}
		series[i+1] = telem.NewSeriesV(data...)
	}
	fr := frame.NewMulti(keys, series)
	if _, err := w.Write(fr); err != nil {
		b.Fatalf("failed to write frame: %v", err)
	}
	if err := w.Close(); err != nil {
		b.Fatalf("failed to close writer: %v", err)
	}
}

func (e *benchIterEnv) createCalculation(
	b *testing.B,
	name, expression string,
) *channel.Channel {
	b.Helper()
	ctx := b.Context()
	calc, err := e.creator.Create(ctx, calctestutil.Calculation{
		Name:       name,
		DataType:   telem.Float32T,
		Expression: expression,
	})
	if err != nil {
		b.Fatalf("failed to create calculation channel: %v", err)
	}
	return &calc
}

// iterate opens an iterator over keys, reads every frame b.N times, and reports
// samples, the number of samples that one pass reads, per second.
func (e *benchIterEnv) iterate(b *testing.B, keys []channel.Key, samples int) {
	b.Helper()
	ctx := b.Context()
	iter, err := e.iteratorSvc.Open(ctx, iterator.Config{
		Keys:   keys,
		Bounds: telem.TimeRangeMax,
	})
	if err != nil {
		b.Fatalf("failed to open iterator: %v", err)
	}
	defer func() {
		if err := iter.Close(); err != nil {
			b.Errorf("failed to close iterator: %v", err)
		}
	}()

	b.ReportAllocs()
	b.ResetTimer()
	iter.SeekFirst()
	for range b.N {
		for iter.Next(iterator.AutoSpan) {
			_ = iter.Value()
		}
		b.StopTimer()
		iter.SeekFirst()
		b.StartTimer()
	}
	b.StopTimer()
	b.ReportMetric(float64(samples*b.N)/b.Elapsed().Seconds(), "samples/sec")
}

func BenchmarkIteratorCalc_SingleResponse(b *testing.B) {
	env := newBenchIterEnv(b)
	defer env.close(b)

	indexCh, dataChannels := env.createChannels(b, "single", 1)
	env.writeData(b, indexCh, dataChannels, 100)
	calc := env.createCalculation(b, "single_calc", "return single_sensor_0 * 2")

	env.iterate(b, []channel.Key{calc.Key()}, 100)
}

func BenchmarkIteratorCalc_ManyChannels(b *testing.B) {
	for _, count := range []int{1, 10, 20} {
		b.Run(fmt.Sprintf("channels=%d", count), func(b *testing.B) {
			env := newBenchIterEnv(b)
			defer env.close(b)

			prefix := fmt.Sprintf("many%d", count)
			indexCh, dataChannels := env.createChannels(b, prefix, count)
			env.writeData(b, indexCh, dataChannels, 100)
			calc := env.createCalculation(
				b,
				prefix+"_calc",
				fmt.Sprintf("return %s_sensor_0", prefix),
			)

			env.iterate(b, []channel.Key{calc.Key()}, 100)
		})
	}
}

func BenchmarkIteratorCalc_LargeFrames(b *testing.B) {
	for _, size := range []int{100, 1000, 10000} {
		b.Run(fmt.Sprintf("samples=%d", size), func(b *testing.B) {
			env := newBenchIterEnv(b)
			defer env.close(b)

			prefix := fmt.Sprintf("large%d", size)
			indexCh, dataChannels := env.createChannels(b, prefix, 1)
			env.writeData(b, indexCh, dataChannels, size)
			calc := env.createCalculation(
				b,
				prefix+"_calc",
				fmt.Sprintf("return %s_sensor_0 * 2", prefix),
			)

			env.iterate(b, []channel.Key{calc.Key()}, size)
		})
	}
}

func BenchmarkIteratorCalc_CalculatorChain(b *testing.B) {
	for _, length := range []int{1, 3} {
		b.Run(fmt.Sprintf("chain=%d", length), func(b *testing.B) {
			env := newBenchIterEnv(b)
			defer env.close(b)

			prefix := fmt.Sprintf("chain%d", length)
			indexCh, dataChannels := env.createChannels(b, prefix, 1)
			env.writeData(b, indexCh, dataChannels, 100)

			var finalCalc *channel.Channel
			prevName := prefix + "_sensor_0"
			for i := range length {
				name := fmt.Sprintf("%s_calc_%d", prefix, i)
				finalCalc = env.createCalculation(
					b,
					name,
					fmt.Sprintf("return %s + 1", prevName),
				)
				prevName = name
			}

			env.iterate(b, []channel.Key{finalCalc.Key()}, 100)
		})
	}
}

// createDomainChannels creates an index channel and a float32 data channel on it, both
// named with prefix, and returns their keys.
func (e *benchIterEnv) createDomainChannels(b *testing.B, prefix string) []channel.Key {
	b.Helper()
	ctx := b.Context()
	indexCh := &channel.Channel{
		Name:     prefix + "_time",
		DataType: telem.TimestampT,
		IsIndex:  true,
	}
	if err := e.node.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return e.channelSvc.NewWriter(tx).Create(ctx, indexCh)
	}); err != nil {
		b.Fatalf("failed to create index channel: %v", err)
	}
	dataCh := &channel.Channel{
		Name:       prefix + "_sensor",
		DataType:   telem.Float32T,
		LocalIndex: indexCh.LocalKey,
	}
	if err := e.node.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return e.channelSvc.NewWriter(tx).Create(ctx, dataCh)
	}); err != nil {
		b.Fatalf("failed to create data channel: %v", err)
	}
	return []channel.Key{indexCh.Key(), dataCh.Key()}
}

// writeDomains writes 50 samples to each of numDomains domains of keys, an index
// channel and its data channel.
func (e *benchIterEnv) writeDomains(b *testing.B, keys []channel.Key, numDomains int) {
	b.Helper()
	ctx := b.Context()
	for d := range numDomains {
		startTS := telem.TimeStamp(d*1000+1) * telem.SecondTS
		w, err := e.node.Framer.OpenWriter(ctx, framer.WriterConfig{
			Start:            startTS,
			Keys:             keys,
			EnableAutoCommit: new(true),
			ControlSubject:   testSubject,
		})
		if err != nil {
			b.Fatalf("failed to open writer: %v", err)
		}
		timestamps := make([]telem.TimeStamp, 50)
		data := make([]float32, 50)
		for i := range 50 {
			timestamps[i] = telem.TimeStamp(d*1000+i+1) * telem.SecondTS
			data[i] = float32(d*100 + i)
		}
		fr := frame.NewMulti(keys, []telem.Series{
			telem.NewSeriesV(timestamps...),
			telem.NewSeriesV(data...),
		})
		if _, err := w.Write(fr); err != nil {
			b.Fatalf("failed to write: %v", err)
		}
		if err := w.Close(); err != nil {
			b.Fatalf("failed to close writer: %v", err)
		}
	}
}

func BenchmarkIteratorCalc_MultipleDomains(b *testing.B) {
	for _, numDomains := range []int{1, 3, 30} {
		b.Run(fmt.Sprintf("domains=%d", numDomains), func(b *testing.B) {
			env := newBenchIterEnv(b)
			defer env.close(b)

			prefix := fmt.Sprintf("domain%d", numDomains)
			keys := env.createDomainChannels(b, prefix)
			env.writeDomains(b, keys, numDomains)

			calc := env.createCalculation(
				b,
				prefix+"_calc",
				"return "+prefix+"_sensor * 2",
			)
			env.iterate(b, []channel.Key{calc.Key()}, 50*numDomains)
		})
	}
}

func BenchmarkIteratorCalc_TwoInputAdd(b *testing.B) {
	env := newBenchIterEnv(b)
	defer env.close(b)

	indexCh, dataChannels := env.createChannels(b, "twoinput", 2)
	env.writeData(b, indexCh, dataChannels, 100)
	calc := env.createCalculation(
		b,
		"twoinput_calc",
		"return twoinput_sensor_0 + twoinput_sensor_1",
	)

	env.iterate(b, []channel.Key{calc.Key()}, 100)
}

func BenchmarkIteratorCalc_MixedConcreteAndCalc(b *testing.B) {
	env := newBenchIterEnv(b)
	defer env.close(b)

	indexCh, dataChannels := env.createChannels(b, "mixed", 2)
	env.writeData(b, indexCh, dataChannels, 100)
	calc := env.createCalculation(
		b,
		"mixed_calc",
		"return mixed_sensor_0 + mixed_sensor_1",
	)

	requestKeys := []channel.Key{
		dataChannels[0].Key(),
		dataChannels[1].Key(),
		calc.Key(),
	}
	env.iterate(b, requestKeys, 100)
}

// BenchmarkIteratorCalc_TwoClocks reads a calculation of a 10 Hz input and a 1 Hz input
// over 10 chunks of the 1 Hz input, beside a calculation of the 10 Hz input alone and
// one of two 10 Hz inputs on one index. A full read steps every chunk, and a latest
// read
// takes the last chunk, as the latest value of a readout does.
func BenchmarkIteratorCalc_TwoClocks(b *testing.B) {
	const (
		chunk     = 1000
		slowCount = 10 * chunk
		fastCount = 10 * slowCount
	)
	env := newBenchIterEnv(b)
	defer env.close(b)
	fastIdx, fast := env.createChannels(b, "clocks_fast", 1)
	slowIdx, slow := env.createChannels(b, "clocks_slow", 1)
	env.writeHist(b, fastIdx, fast, fastCount, 100*telem.Millisecond)
	env.writeHist(b, slowIdx, slow, slowCount, telem.Second)
	taskIdx, task := env.createChannels(b, "clocks_task", 2)
	env.writeHist(b, taskIdx, task, fastCount, 100*telem.Millisecond)
	calcs := []struct {
		name string
		calc *channel.Channel
	}{
		{"one_clock", env.createCalculation(
			b, "clocks_one", "return clocks_fast_sensor_0 * 2",
		)},
		{"one_task", env.createCalculation(
			b, "clocks_same", "return clocks_task_sensor_0 - clocks_task_sensor_1",
		)},
		{"two_clocks", env.createCalculation(
			b, "clocks_two", "return clocks_fast_sensor_0 + clocks_slow_sensor_0",
		)},
	}
	for _, c := range calcs {
		keys := []channel.Key{c.calc.Key()}
		b.Run("read/"+c.name, func(b *testing.B) {
			runClocksCase(b, env, c.calc.Key(), keys, chunk, false)
		})
		b.Run("latest/"+c.name, func(b *testing.B) {
			runClocksCase(b, env, c.calc.Key(), keys, chunk, true)
		})
	}
}

// BenchmarkIteratorCalc_SlowChain reads calculations of two 1 Hz tasks with equal
// stamps. Each level reads the one before it.
func BenchmarkIteratorCalc_SlowChain(b *testing.B) {
	for _, count := range []int{4096, 32768} {
		b.Run(fmt.Sprintf("samples=%d", count), func(b *testing.B) {
			env := newBenchIterEnv(b)
			defer env.close(b)
			for _, name := range []string{"slow_p", "slow_q"} {
				idx, data := env.createChannels(b, name, 1)
				env.writeHist(b, idx, data, count, telem.Second)
			}
			for level, expression := range []string{
				"return slow_p_sensor_0 + slow_q_sensor_0",
				"return slow_level_0 - slow_p_sensor_0",
				"return slow_level_1 + slow_level_0",
			} {
				name := fmt.Sprintf("slow_level_%d", level)
				key := env.createCalculation(b, name, expression).Key()
				b.Run(fmt.Sprintf("level=%d", level), func(b *testing.B) {
					runClocksCase(b, env, key, []channel.Key{key}, 0, false)
				})
			}
		})
	}
}

func runClocksCase(
	b *testing.B,
	env *benchIterEnv,
	output channel.Key,
	keys []channel.Key,
	chunk int64,
	latest bool,
) {
	b.Helper()
	ctx := b.Context()
	b.ReportAllocs()
	outputs := 0
	count := func(iter *iterator.Iterator) {
		for _, s := range iter.Value().Get(output).Series {
			outputs += int(s.Len())
		}
	}
	b.ResetTimer()
	for range b.N {
		iter, err := env.iteratorSvc.Open(ctx, iterator.Config{
			Keys:      keys,
			Bounds:    telem.TimeRangeMax,
			ChunkSize: chunk,
		})
		if err != nil {
			b.Fatalf("failed to open iterator: %v", err)
		}
		if latest {
			if iter.SeekLast() && iter.Prev(iterator.AutoSpan) {
				count(iter)
			}
		} else {
			iter.SeekFirst()
			for iter.Next(iterator.AutoSpan) {
				count(iter)
			}
		}
		if err := iter.Close(); err != nil {
			b.Fatalf("failed to close iterator: %v", err)
		}
	}
	b.StopTimer()
	if outputs == 0 {
		b.Fatal("the read gave no output")
	}
	b.ReportMetric(float64(outputs)/float64(b.N), "outputs/op")
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(outputs), "ns/output")
}
