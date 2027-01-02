// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package streamer_test

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	calcsvc "github.com/synnaxlabs/synnax/pkg/service/calculation"
	calcgraph "github.com/synnaxlabs/synnax/pkg/service/calculation/graph"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/service/framer/streamer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	xtestutil "github.com/synnaxlabs/x/testutil"
)

type benchStreamerEnv struct {
	node        testutil.Node
	closer      io.MultiCloser
	stopGraph   func() error
	stopCalc    func() error
	channelSvc  *channel.Service
	creator     calctestutil.Creator
	streamerSvc *streamer.Service
}

// mustOpen fails the benchmark with a message naming what when err is not nil.
func mustOpen[T any](b *testing.B, what string, v T, err error) T {
	b.Helper()
	if err != nil {
		b.Fatalf("failed to open %s: %v", what, err)
	}
	return v
}

func newBenchStreamerEnv(b *testing.B) *benchStreamerEnv {
	b.Helper()
	RegisterTestingT(b)
	ctx := b.Context()
	node := testutil.OpenNode(ctx)
	records := openBenchRecords(b, node)
	writerSvc, err := writer.NewService(writer.ServiceConfig{
		DB:      node.DB,
		Framer:  node.Framer,
		Channel: records.channel,
	})
	writerSvc = mustOpen(b, "writer service", writerSvc, err)
	iteratorSvc, err := iterator.NewService(iterator.ServiceConfig{
		DB:          node.DB,
		Framer:      node.Framer,
		Channel:     records.channel,
		Calculation: records.calculation,
	})
	iteratorSvc = mustOpen(b, "iterator service", iteratorSvc, err)
	channelGraph, err := calcgraph.Open(ctx, calcgraph.Config{
		DB:          node.DB,
		Calculation: records.calculation,
		Channel:     records.channel,
		Status:      records.status,
		Group:       records.group,
	})
	channelGraph = mustOpen(b, "channel calculation graph", channelGraph, err)
	calc, err := calculation.OpenService(calculation.ServiceConfig{
		DB:           node.DB,
		Framer:       node.Framer,
		Writer:       writerSvc,
		Iterator:     iteratorSvc,
		Channel:      records.channel,
		Calculation:  records.calculation,
		ChannelGraph: channelGraph,
	})
	calc = mustOpen(b, "calculation service", calc, err)
	streamerSvc, err := streamer.NewService(streamer.ServiceConfig{
		DB:          node.DB,
		Framer:      node.Framer,
		Channel:     records.channel,
		Calculation: calc,
	})
	streamerSvc = mustOpen(b, "streamer service", streamerSvc, err)
	return &benchStreamerEnv{
		node: node,
		closer: slices.Concat(
			io.MultiCloser{node},
			records.closer,
			io.MultiCloser{channelGraph, calc},
		),
		channelSvc: records.channel,
		creator: calctestutil.Creator{
			DB:          node.DB,
			Channel:     records.channel,
			Calculation: records.calculation,
		},
		stopGraph:   xtestutil.GoRun(ctx, channelGraph.Run),
		stopCalc:    xtestutil.GoRun(ctx, calc.Run),
		streamerSvc: streamerSvc,
	}
}

// benchRecords holds the services of the records that a benchStreamerEnv uses.
type benchRecords struct {
	group       *group.Service
	status      *status.Service
	channel     *channel.Service
	calculation *calcsvc.Service
	closer      io.MultiCloser
}

// openBenchRecords opens the services of the records on node.
func openBenchRecords(b *testing.B, node testutil.Node) benchRecords {
	b.Helper()
	ctx := b.Context()
	groupSvc, err := group.OpenService(
		ctx,
		group.ServiceConfig{DB: node.DB, NameRules: channeltestutil.NameRules()},
	)
	groupSvc = mustOpen(b, "group service", groupSvc, err)
	labelSvc, err := label.OpenService(ctx, label.ServiceConfig{DB: node.DB})
	labelSvc = mustOpen(b, "label service", labelSvc, err)
	statusSvc, err := status.OpenService(ctx, status.ServiceConfig{DB: node.DB})
	statusSvc = mustOpen(b, "status service", statusSvc, err)
	channelSvc, err := channel.OpenService(ctx, channel.ServiceConfig{
		Channel: node.Channel,
		TS:      node.Storage.TS,
		Framer:  node.Framer,
		DB:      node.DB,
		HostKey: node.Identity.HostKey,
		Status:  statusSvc,
		Group:   groupSvc,
	})
	channelSvc = mustOpen(b, "channel service", channelSvc, err)
	calcSvc, err := calcsvc.OpenService(ctx, calcsvc.ServiceConfig{
		DB:      node.DB,
		Channel: channelSvc,
	})
	calcSvc = mustOpen(b, "calculation record service", calcSvc, err)
	return benchRecords{
		group:       groupSvc,
		status:      statusSvc,
		channel:     channelSvc,
		calculation: calcSvc,
		closer:      io.MultiCloser{groupSvc, labelSvc, statusSvc, channelSvc, calcSvc},
	}
}

func (e *benchStreamerEnv) close(b *testing.B) {
	b.Helper()
	if err := e.stopCalc(); err != nil {
		b.Errorf("failed to stop calculations: %v", err)
	}
	if err := e.stopGraph(); err != nil {
		b.Errorf("failed to stop the calculation graph: %v", err)
	}
	if err := e.closer.Close(); err != nil {
		b.Errorf("failed to close env: %v", err)
	}
}

func (e *benchStreamerEnv) createVirtualChannel(
	b *testing.B,
	name string,
) *channel.Channel {
	b.Helper()
	ctx := b.Context()
	ch := &channel.Channel{
		Name:     name,
		DataType: telem.Float32T,
		Virtual:  true,
	}
	if err := e.node.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return e.channelSvc.NewWriter(tx).Create(ctx, ch)
	}); err != nil {
		b.Fatalf("failed to create channel: %v", err)
	}
	return ch
}

func (e *benchStreamerEnv) createStoredChannels(
	b *testing.B,
	prefix string,
	numDataChannels int,
) []*channel.Channel {
	b.Helper()
	ctx := b.Context()
	dataChannels := make([]*channel.Channel, numDataChannels)
	for i := range numDataChannels {
		dataChannels[i] = &channel.Channel{
			Name:     fmt.Sprintf("%s_sensor_%d", prefix, i),
			DataType: telem.Float32T,
		}
		if err := e.node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return e.channelSvc.NewWriter(tx).Create(ctx, dataChannels[i])
		}); err != nil {
			b.Fatalf("failed to create data channel: %v", err)
		}
	}
	return dataChannels
}

func (e *benchStreamerEnv) createCalculation(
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

// benchPipeline is a writer on writerKeys and a running streamer that has sent its
// open ack.
type benchPipeline struct {
	w      *framer.Writer
	inlet  confluence.Inlet[streamer.Request]
	outlet confluence.Outlet[streamer.Response]
	cancel context.CancelFunc
}

// openPipeline opens a writer on writerKeys and a streamer with cfg, waits for the
// open ack, then waits for settle.
func (e *benchStreamerEnv) openPipeline(
	b *testing.B,
	writerKeys []channel.Key,
	cfg streamer.Config,
	settle time.Duration,
) *benchPipeline {
	b.Helper()
	ctx := b.Context()
	w, err := e.node.Framer.OpenWriter(ctx, framer.WriterConfig{
		Start:          telem.SecondTS,
		Keys:           writerKeys,
		ControlSubject: testSubject,
	})
	if err != nil {
		b.Fatalf("failed to open writer: %v", err)
	}
	p := &benchPipeline{w: w}
	cfg.SendOpenAck = true
	s, err := e.streamerSvc.New(ctx, cfg)
	if err != nil {
		p.closeWriter(b)
		b.Fatalf("failed to create streamer: %v", err)
	}
	var sCtx signal.Context
	sCtx, p.cancel = signal.WithCancel(ctx)
	p.inlet, p.outlet = confluencetestutil.Attach(s)
	s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
	<-p.outlet.Outlet()
	time.Sleep(settle)
	return p
}

func (p *benchPipeline) closeWriter(b *testing.B) {
	b.Helper()
	if err := p.w.Close(); err != nil {
		b.Errorf("failed to close writer: %v", err)
	}
}

func (p *benchPipeline) close(b *testing.B) {
	b.Helper()
	p.cancel()
	p.closeWriter(b)
}

// writeAndAwait writes fr and waits for one streamer response, failing the benchmark
// on a timeout.
func (p *benchPipeline) writeAndAwait(b *testing.B, fr frame.Frame, iteration int) {
	b.Helper()
	if _, err := p.w.Write(fr); err != nil {
		b.Fatalf("failed to write: %v", err)
	}
	select {
	case <-p.outlet.Outlet():
	case <-time.After(500 * time.Millisecond):
		b.Fatalf("timeout waiting for streamer response on iteration %d", iteration)
	}
}

func BenchmarkStreamerCalc_Throughput(b *testing.B) {
	env := newBenchStreamerEnv(b)
	defer env.close(b)
	env.benchVirtual(b, "throughput", 100, 0)
}

// benchVirtual writes frames of samples values to a new virtual channel named name and
// measures the rate at which a streamer with the given downsample factor receives them.
func (e *benchStreamerEnv) benchVirtual(
	b *testing.B,
	name string,
	samples int,
	factor uint32,
) {
	b.Helper()
	ch := e.createVirtualChannel(b, name)
	keys := []channel.Key{ch.Key()}
	p := e.openPipeline(
		b,
		keys,
		streamer.Config{Keys: keys, DownsampleFactor: factor},
		5*time.Millisecond,
	)
	defer p.close(b)
	data := make([]float32, samples)
	for j := range samples {
		data[j] = float32(j)
	}
	fr := frame.NewUnary(ch.Key(), telem.NewSeriesV(data...))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, err := p.w.Write(fr); err != nil {
			b.Fatalf("failed to write: %v", err)
		}
		<-p.outlet.Outlet()
	}
	b.StopTimer()
	p.inlet.Close()
	b.ReportMetric(float64(samples*b.N)/b.Elapsed().Seconds(), "samples/sec")
}

func BenchmarkStreamerCalc_WithDownsample(b *testing.B) {
	for _, factor := range []uint32{2, 10} {
		b.Run(fmt.Sprintf("factor=%d", factor), func(b *testing.B) {
			env := newBenchStreamerEnv(b)
			defer env.close(b)
			env.benchVirtual(b, fmt.Sprintf("ds%d", factor), 1000, factor)
		})
	}
}

func BenchmarkStreamerCalc_WithCalculation(b *testing.B) {
	env := newBenchStreamerEnv(b)
	defer env.close(b)

	dataChannels := env.createStoredChannels(b, "calc", 2)
	calc := env.createCalculation(b, "calc_sum", "return calc_sensor_0 + calc_sensor_1")
	keys := channel.Keys{dataChannels[0].Key(), dataChannels[1].Key()}

	p := env.openPipeline(
		b,
		keys,
		streamer.Config{Keys: []channel.Key{calc.Key()}},
		100*time.Millisecond,
	)
	defer p.close(b)
	keys = append(channel.Keys{p.w.Clocks()[keys[0]]}, keys...)

	const samplesPerFrame = 100
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		baseTS := telem.TimeStamp(i*samplesPerFrame+1) * telem.SecondTS
		timestamps := make([]telem.TimeStamp, samplesPerFrame)
		data1 := make([]float32, samplesPerFrame)
		data2 := make([]float32, samplesPerFrame)
		for j := range samplesPerFrame {
			timestamps[j] = baseTS + telem.TimeStamp(j)*telem.SecondTS
			data1[j] = float32(j)
			data2[j] = float32(j * 2)
		}
		p.writeAndAwait(b, frame.NewMulti(keys, []telem.Series{
			telem.NewSeriesV(timestamps...),
			telem.NewSeriesV(data1...),
			telem.NewSeriesV(data2...),
		}), i)
	}
	b.StopTimer()
	p.inlet.Close()
	b.ReportMetric(float64(samplesPerFrame*b.N)/b.Elapsed().Seconds(), "samples/sec")
}

func BenchmarkStreamerCalc_FrameSize(b *testing.B) {
	for _, size := range []int{100, 1000, 10000} {
		b.Run(fmt.Sprintf("samples=%d", size), func(b *testing.B) {
			env := newBenchStreamerEnv(b)
			defer env.close(b)
			env.benchVirtual(b, fmt.Sprintf("size%d", size), size, 0)
		})
	}
}

func BenchmarkStreamerCalc_CalculationChain(b *testing.B) {
	for _, length := range []int{1, 3} {
		b.Run(fmt.Sprintf("chain=%d", length), func(b *testing.B) {
			env := newBenchStreamerEnv(b)
			defer env.close(b)

			dataChannels := env.createStoredChannels(
				b,
				fmt.Sprintf("chain%d", length),
				1,
			)

			var finalCalc *channel.Channel
			prevName := fmt.Sprintf("chain%d_sensor_0", length)
			for i := range length {
				name := fmt.Sprintf("chain%d_calc_%d", length, i)
				finalCalc = env.createCalculation(
					b,
					name,
					fmt.Sprintf("return %s + 1", prevName),
				)
				prevName = name
			}

			keys := channel.Keys{dataChannels[0].Key()}

			p := env.openPipeline(
				b,
				keys,
				streamer.Config{Keys: []channel.Key{finalCalc.Key()}},
				100*time.Millisecond,
			)
			defer p.close(b)
			keys = append(channel.Keys{p.w.Clocks()[keys[0]]}, keys...)

			const samplesPerFrame = 100
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				baseTS := telem.TimeStamp(i*samplesPerFrame+1) * telem.SecondTS
				timestamps := make([]telem.TimeStamp, samplesPerFrame)
				data := make([]float32, samplesPerFrame)
				for j := range samplesPerFrame {
					timestamps[j] = baseTS + telem.TimeStamp(j)*telem.SecondTS
					data[j] = float32(j)
				}
				p.writeAndAwait(b, frame.NewMulti(keys, []telem.Series{
					telem.NewSeriesV(timestamps...),
					telem.NewSeriesV(data...),
				}), i)
			}
			b.StopTimer()
			p.inlet.Close()
			b.ReportMetric(
				float64(samplesPerFrame*b.N)/b.Elapsed().Seconds(),
				"samples/sec",
			)
		})
	}
}

// BenchmarkConfigValidate measures the validation of a config that marks each of its
// keys untimed.
func BenchmarkConfigValidate(b *testing.B) {
	for _, n := range []int{10, 1000, 10000} {
		b.Run(fmt.Sprintf("keys=%d", n), func(b *testing.B) {
			keys := make(channel.Keys, n)
			for i := range keys {
				keys[i] = channel.Key(i + 1)
			}
			cfg := streamer.Config{Keys: keys, UntimedKeys: keys}
			b.ReportAllocs()
			for b.Loop() {
				if err := cfg.Validate(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
