// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channels_test

import (
	"context"
	"fmt"
	"strconv"
	"testing"

	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	rnode "github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/stl/series"
	stltest "github.com/synnaxlabs/arc/stl/testutil"
	symboltest "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
)

const readClock = 100

// readDigests returns the digests of readers channels.
func readDigests(readers int) []channels.Digest {
	digests := make([]channels.Digest, readers)
	for i := range digests {
		digests[i] = channels.Digest{Key: uint32(i + 1), DataType: telem.Float32T}
	}
	return digests
}

// newReadNodes returns the state of a program with one on node for each of readers
// channels, and the keys of the nodes.
func newReadNodes(b *testing.B, readers int) (*rnode.ProgramState, []string) {
	b.Helper()
	var (
		nodes  = make([]graph.Node, readers)
		keys   = make([]string, readers)
		inputs = make(map[string]msgpack.EncodedJSON, readers)
	)
	for i := range readers {
		keys[i] = "on" + strconv.Itoa(i)
		nodes[i] = graph.Node{Key: keys[i]}
		inputs[keys[i]] = msgpack.EncodedJSON{"type": "on"}
	}
	analyzed, diagnostics := graph.Analyze(context.Background(), graph.Graph{
		Nodes:  nodes,
		Inputs: inputs,
		Functions: []ir.Function{{
			Key:     "on",
			Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.F32()}},
		}},
	}, symboltest.NewGraphRoot(nil))
	if !diagnostics.Ok() {
		b.Fatal(diagnostics)
	}
	progState, err := rnode.New(analyzed)
	if err != nil {
		b.Fatal(err)
	}
	return progState, keys
}

// newReadSources returns a state that holds readers channels, with one on node that
// reads each. When timed, the channels share one clock.
func newReadSources(
	b *testing.B,
	readers int,
	timed bool,
) (*channels.ProgramState, []rnode.Node, uint32) {
	b.Helper()
	var clock uint32
	if timed {
		clock = readClock
	}
	progState, keys := newReadNodes(b, readers)
	s := newState(readDigests(readers))
	host, err := channels.NewHost(context.Background(), nil, s, nil, nil)
	if err != nil {
		b.Fatal(err)
	}
	sources := make([]rnode.Node, readers)
	for i := range readers {
		if sources[i], err = host.Create(rnode.Config{
			Node: ir.Node{
				Type: "on",
				Inputs: types.Params{{
					Name:  "channel",
					Type:  types.U32(),
					Value: uint32(i + 1),
				}},
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.F32()}},
			},
			State: progState.Node(keys[i]),
		}); err != nil {
			b.Fatal(err)
		}
	}
	return s, sources, clock
}

// newReadFrame returns a frame with one series of samples for each of readers
// channels, and one time series on clock when clock is not zero.
func newReadFrame(readers, samples int, clock uint32) telem.Frame[uint32] {
	fr := telem.Frame[uint32]{}
	for i := range readers {
		ser := telem.NewSeries(make([]float32, samples))
		ser.Clock = clock
		fr = fr.Append(uint32(i+1), ser)
	}
	if clock != 0 {
		ser := telem.NewSeries(make([]telem.TimeStamp, samples))
		ser.Clock = clock
		fr = fr.Append(clock, ser)
	}
	return fr
}

// benchmarkRead ingests one series of samples for each of readers channels per cycle,
// fires one on node per channel when fire is true, and clears the reads. When timed,
// the channels share one clock, and each cycle also ingests one time series on it.
func benchmarkRead(b *testing.B, readers, samples int, timed, fire bool) {
	b.Helper()
	s, sources, clock := newReadSources(b, readers, timed)
	fr := newReadFrame(readers, samples, clock)
	var emitted int
	nodeCtx := rnode.Context{
		Context:       context.Background(),
		ReserveStamps: stltest.ReserveStamps(0),
		MarkChanged:   func(int) { emitted++ },
		ReportError:   func(err error) { b.Fatal(err) },
	}
	b.ReportAllocs()
	cycles := 0
	for ; b.Loop(); cycles++ {
		alignment := telem.NewAlignment(0, uint32(cycles*samples))
		for i := range fr.RawKeys() {
			ser := fr.RawSeriesAt(i)
			ser.Alignment = alignment
			fr.SetRawSeriesAt(i, ser)
		}
		s.Ingest(fr)
		if fire {
			for _, source := range sources {
				source.Next(nodeCtx)
			}
		}
		s.ClearReads()
	}
	if fire && emitted != cycles*readers {
		b.Fatalf(
			"emitted %d outputs in %d cycles of %d readers",
			emitted,
			cycles,
			readers,
		)
	}
}

func BenchmarkReadByClock(b *testing.B) {
	for _, readers := range []int{1, 8} {
		for _, samples := range []int{1, 1000} {
			b.Run(
				fmt.Sprintf("readers=%d/samples=%d", readers, samples),
				func(b *testing.B) {
					benchmarkRead(b, readers, samples, true, true)
				},
			)
		}
	}
}

func BenchmarkReadNoClock(b *testing.B) {
	for _, samples := range []int{1, 1000} {
		b.Run(fmt.Sprintf("samples=%d", samples), func(b *testing.B) {
			benchmarkRead(b, 1, samples, false, true)
		})
	}
}

func BenchmarkIngestAndClearReads(b *testing.B) {
	for _, readers := range []int{1, 8} {
		b.Run(fmt.Sprintf("readers=%d", readers), func(b *testing.B) {
			benchmarkRead(b, readers, 1, true, false)
		})
	}
}

// BenchmarkReadWhileSeriesWait measures a timed read while 1000 series of another
// channel wait for times that do not come.
func BenchmarkReadWhileSeriesWait(b *testing.B) {
	s, sources, clock := newReadSources(b, 2, true)
	waits := telem.NewSeriesV[float32](1)
	waits.Clock = clock + 1
	for i := range 1000 {
		waits.Alignment = telem.Alignment(i)
		s.Ingest(telem.UnaryFrame[uint32](2, waits))
		s.ClearReads()
	}
	fr := newReadFrame(1, 1, clock)
	nodeCtx := rnode.Context{
		Context:       context.Background(),
		ReserveStamps: stltest.ReserveStamps(0),
		MarkChanged:   func(int) {},
		ReportError:   func(err error) { b.Fatal(err) },
	}
	b.ReportAllocs()
	for i := uint32(0); b.Loop(); i++ {
		for j := range fr.RawKeys() {
			ser := fr.RawSeriesAt(j)
			ser.Alignment = telem.NewAlignment(0, i)
			fr.SetRawSeriesAt(j, ser)
		}
		s.Ingest(fr)
		for _, source := range sources {
			source.Next(nodeCtx)
		}
		s.ClearReads()
	}
}

// BenchmarkReadLateTimes measures reads of a channel whose times come behind cycles
// after its samples.
func BenchmarkReadLateTimes(b *testing.B) {
	for _, behind := range []uint32{1, 1000} {
		b.Run(fmt.Sprintf("behind=%d", behind), func(b *testing.B) {
			s, sources, clock := newReadSources(b, 1, true)
			data, times := telem.NewSeriesV[float32](1), telem.NewSeriesSecondsTSV(1)
			data.Clock, times.Clock = clock, clock
			for i := range behind {
				data.Alignment = telem.NewAlignment(0, i)
				s.Ingest(telem.UnaryFrame[uint32](1, data))
				s.ClearReads()
			}
			nodeCtx := rnode.Context{
				Context:       context.Background(),
				ReserveStamps: stltest.ReserveStamps(0),
				MarkChanged:   func(int) {},
				ReportError:   func(err error) { b.Fatal(err) },
			}
			b.ReportAllocs()
			for i := uint32(0); b.Loop(); i++ {
				data.Alignment = telem.NewAlignment(0, i+behind)
				times.Alignment = telem.NewAlignment(0, i)
				s.Ingest(telem.UnaryFrame[uint32](1, data).Append(clock, times))
				sources[0].Next(nodeCtx)
				s.ClearReads()
			}
		})
	}
}

// BenchmarkReadSeries measures a read of a channel as a chan series. The channel gets
// one
// series of samples per cycle, and the function that reads it runs once every slower
// cycles.
func BenchmarkReadSeries(b *testing.B) {
	for _, samples := range []int{1, 1000} {
		for _, slower := range []int{1, 100} {
			b.Run(
				fmt.Sprintf("samples=%d/slower=%d", samples, slower),
				func(b *testing.B) {
					s := newState(readDigests(1))
					ss := series.NewProgramState()
					ctx := context.Background()
					rt := stltest.NewRuntime(ctx)
					if _, err := channels.NewHost(
						ctx,
						rt.Underlying(),
						s,
						ss,
						nil,
					); err != nil {
						b.Fatal(err)
					}
					rt.Passthrough(ctx, "channels")
					key := stltest.U32(1)
					s.SetNode("reader")
					fr := newReadFrame(1, samples, 0)
					held := 0
					b.ReportAllocs()
					for i := 1; b.Loop(); i++ {
						s.Ingest(fr)
						if i%slower == 0 {
							s.StartRun()
							read := rt.Call(ctx, "channels", "read_series_f32", key)
							ser, _ := ss.Get(stltest.AsU32(read[0]))
							held = max(held, len(ser.Data))
							ss.Clear()
						}
						s.ClearReads()
					}
					b.ReportMetric(float64(held), "held-B")
					if err := rt.Close(ctx); err != nil {
						b.Fatal(err)
					}
				},
			)
		}
	}
}
