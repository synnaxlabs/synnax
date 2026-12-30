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
	"cmp"
	"context"
	"math"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	rnode "github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/stl/strings"
	stltest "github.com/synnaxlabs/arc/stl/testutil"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// newWriteNode returns a function that writes to key through a write node, the way a
// flow program writes a channel.
func newWriteNode(
	ctx context.Context,
	s *channels.ProgramState,
	key uint32,
	dt telem.DataType,
) (func(data, time telem.Series), error) {
	t := types.FromTelem(dt)
	g := graph.Graph{
		Nodes: []graph.Node{{Key: "upstream"}, {Key: "sink"}},
		Inputs: map[string]msgpack.EncodedJSON{
			"upstream": {"type": "producer"},
			"sink":     {"type": "write"},
		},
		Edges: graph.Edges{{
			Source: ir.Handle{Node: "upstream", Param: ir.DefaultOutputParam},
			Target: ir.Handle{Node: "sink", Param: ir.DefaultInputParam},
		}},
		Functions: []ir.Function{
			{
				Key:     "producer",
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: t}},
			},
			{
				Key:     "write",
				Inputs:  types.Params{{Name: ir.DefaultInputParam, Type: t}},
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.U8()}},
			},
		},
	}
	analyzed, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
	if !diagnostics.Ok() {
		return nil, diagnostics
	}
	host, err := channels.NewHost(ctx, nil, s, nil)
	if err != nil {
		return nil, err
	}
	state, err := rnode.New(analyzed)
	if err != nil {
		return nil, err
	}
	sink, err := host.Create(rnode.Config{
		Node: ir.Node{
			Type:   "write",
			Inputs: types.Params{{Name: "channel", Type: types.U32(), Value: key}},
		},
		State: state.Node("sink"),
	})
	if err != nil {
		return nil, err
	}
	upstream := state.Node("upstream")
	nodeCtx := rnode.Context{Context: ctx, MarkChanged: func(int) {}}
	return func(data, time telem.Series) {
		*upstream.Output(0) = data
		*upstream.OutputTime(0) = time
		upstream.MarkFresh(0)
		sink.Next(nodeCtx)
	}, nil
}

// writeChannel writes data and its timestamps to key through a write node.
func writeChannel(s *channels.ProgramState, key uint32, data, time telem.Series) {
	GinkgoHelper()
	write := MustSucceed(newWriteNode(context.Background(), s, key, data.DataType))
	write(data, time)
}

// openHost binds the channel host functions to s and returns a runtime that calls them.
func openHost(s *channels.ProgramState) (*stltest.Runtime, *strings.ProgramState) {
	GinkgoHelper()
	ctx := context.Background()
	rt := stltest.NewRuntime(ctx)
	DeferCleanup(func(ctx context.Context) { Expect(rt.Close(ctx)).To(Succeed()) })
	ss := strings.NewProgramState()
	MustSucceed(channels.NewHost(ctx, rt.Underlying(), s, ss))
	rt.Passthrough(ctx, channels.Name)
	return rt, ss
}

// writeValue writes each sample of value to key through the host functions that a
// function body calls.
func writeValue(s *channels.ProgramState, key uint32, value telem.Series) {
	GinkgoHelper()
	ctx := context.Background()
	rt, ss := openHost(s)
	if value.DataType == telem.StringT {
		for v := range value.Samples() {
			h := stltest.U32(ss.Create(string(v)))
			rt.CallVoid(ctx, channels.Name, "write_str", stltest.U32(key), h)
		}
		return
	}
	for i := range int(value.Len()) {
		var fn string
		var arg uint64
		switch value.DataType {
		case telem.Int32T:
			fn, arg = "write_i32", stltest.I32(value.ValueAt[int32](i))
		case telem.Float32T:
			fn, arg = "write_f32", stltest.F32(value.ValueAt[float32](i))
		case telem.Float64T:
			fn, arg = "write_f64", stltest.F64(value.ValueAt[float64](i))
		case telem.Uint8T, telem.Uint16T, telem.Uint32T,
			telem.Uint64T, telem.Int8T, telem.Int16T, telem.Int64T, telem.TimestampT,
			telem.UUIDT, telem.StringT, telem.BytesT, telem.JSONT, telem.BooleanT,
			telem.VideoT:
			Fail("unsupported data type " + string(value.DataType))
		default:
			Fail("unsupported data type " + string(value.DataType))
		}
		rt.CallVoid(ctx, channels.Name, fn, stltest.U32(key), arg)
	}
}

// readSeries returns the data and time series that an on node of output type t emits
// for key.
func readSeries(
	s *channels.ProgramState,
	key uint32,
	t types.Type,
) (data, time []telem.Series) {
	GinkgoHelper()
	return newSource(s, key, t).read()
}

// testSource is an on node.
type testSource struct {
	// read returns the data and time series that the node emits until it has none.
	read  func() (data, time []telem.Series)
	reset func()
}

// newSource creates an on node of output type t for key.
func newSource(s *channels.ProgramState, key uint32, t types.Type) testSource {
	GinkgoHelper()
	ctx := context.Background()
	g := graph.Graph{
		Nodes:  []graph.Node{{Key: "source"}},
		Inputs: map[string]msgpack.EncodedJSON{"source": {"type": "on"}},
		Functions: []ir.Function{{
			Key:     "on",
			Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.F32()}},
		}},
	}
	analyzed, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
	Expect(diagnostics).To(HaveNoDiagnostics())
	state := MustSucceed(rnode.New(analyzed)).Node("source")
	source := MustSucceed(MustSucceed(channels.NewHost(ctx, nil, s, nil)).Create(
		rnode.Config{
			Node: ir.Node{
				Type:    "on",
				Inputs:  types.Params{{Name: "channel", Type: types.U32(), Value: key}},
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: t}},
			},
			State: state,
		},
	))
	read := func() (data, time []telem.Series) {
		for {
			emitted := false
			source.Next(rnode.Context{
				Context:       ctx,
				ReserveStamps: stltest.ReserveStamps(0),
				MarkChanged:   func(int) { emitted = true },
			})
			if !emitted {
				return data, time
			}
			data = append(data, *state.Output(0))
			time = append(time, *state.OutputTime(0))
		}
	}
	return testSource{read: read, reset: func() {
		source.Reset(rnode.Context{Context: ctx})
	}}
}

// aligned returns s at alignment a, so that reads tell apart ingested series.
func aligned(s telem.Series, a telem.Alignment) telem.Series {
	s.Alignment = a
	return s
}

var _ = Describe("ProgramState", func() {
	var (
		s       *channels.ProgramState
		digests = []channels.Digest{
			{Key: 1, DataType: telem.Float32T},
			{Key: 3, DataType: telem.Int32T, Virtual: true},
			{Key: 5, DataType: telem.Float64T},
		}
		clocks = map[uint32]uint32{1: 2, 5: 6}
	)

	BeforeEach(func() {
		s = newState(
			digests,
			channels.Group{Channels: []uint32{1}, Clock: 2},
			channels.Group{Channels: []uint32{5}, Clock: 6},
		)
	})

	Describe("NewProgramState", func() {
		It("Should handle nil digests", func() {
			cs := newState(nil)
			Expect(cs).ToNot(BeNil())
			_, ok := cs.ReadValue(1)
			Expect(ok).To(BeFalse())
		})

		It("Should handle empty digests", func() {
			cs := newState([]channels.Digest{})
			Expect(cs).ToNot(BeNil())
			_, ok := cs.ReadValue(1)
			Expect(ok).To(BeFalse())
		})
	})

	Describe("JoinSeries", func() {
		type part struct {
			key       uint32
			alignment telem.Alignment
			series    telem.Series
		}
		// ingest gives s one frame that holds parts, each on clock 2.
		ingest := func(s *channels.ProgramState, parts ...part) {
			var fr telem.Frame[uint32]
			for _, p := range parts {
				fr = fr.Append(p.key, onClock(aligned(p.series, p.alignment), 2))
			}
			s.Ingest(fr)
		}
		floats := func(v ...float32) telem.Series { return telem.NewSeries(v) }
		seconds := func(v ...telem.TimeStamp) telem.Series {
			return telem.NewSeriesSecondsTSV(v...)
		}
		BeforeEach(func() {
			s = newState(
				[]channels.Digest{
					{Key: 1, DataType: telem.Float32T},
					{Key: 3, DataType: telem.Float32T},
					{Key: 5, DataType: telem.Float32T},
				},
				channels.Group{Channels: []uint32{1, 3}, Clock: 2},
				channels.Group{Channels: []uint32{5}, Clock: 6},
			)
		})

		It("Should give the samples of all series with their times at once", func() {
			ingest(
				s,
				part{1, 0, floats(11)}, part{2, 0, seconds(1)},
				part{1, 2, floats(22)}, part{2, 2, seconds(2)},
				part{1, 4, floats(33)}, part{2, 4, seconds(3)},
			)
			s.JoinSeries()
			data, time := readSeries(s, 1, types.F32())
			Expect(data).To(HaveLen(1))
			Expect(data[0]).To(MatchSeriesDataV[float32](11, 22, 33))
			Expect(time).To(HaveLen(1))
			Expect(time[0]).To(MatchSeriesData(seconds(1, 2, 3)))
			Expect(s.ReadStamp(1)).To(Equal(3 * telem.SecondTS))
		})

		It(
			"Should give all samples of each channel and of a channel that is its own clock",
			func() {
				s = newState([]channels.Digest{
					{Key: 1, DataType: telem.Float32T},
					{Key: 2, DataType: telem.TimestampT},
					{Key: 3, DataType: telem.Float32T},
				})
				ingest(
					s,
					part{
						1,
						0,
						floats(11),
					},
					part{3, 0, floats(1)},
					part{2, 0, seconds(1)},
					part{1, 2, floats(22)},
					part{2, 2, seconds(2)},
					part{1, 4, floats(33)},
					part{2, 4, seconds(3)},
				)
				s.JoinSeries()
				data, time := readSeries(s, 1, types.F32())
				Expect(data).To(HaveLen(1))
				Expect(data[0]).To(MatchSeriesDataV[float32](11, 22, 33))
				Expect(time[0]).To(MatchSeriesData(seconds(1, 2, 3)))
				data, _ = readSeries(s, 2, types.TimeStamp())
				Expect(data).To(HaveLen(1))
				Expect(data[0]).To(MatchSeriesData(seconds(1, 2, 3)))
				data, _ = readSeries(s, 3, types.F32())
				Expect(data).To(HaveLen(1))
				Expect(data[0]).To(MatchSeriesDataV[float32](1))
			},
		)

		DescribeTable("Should give each sample its own time",
			func(time telem.Series, parts ...part) {
				ingest(s, parts...)
				s.JoinSeries()
				data, times := readSeries(s, 1, types.F32())
				Expect(data).To(HaveLen(1))
				Expect(data[0]).To(MatchSeriesDataV[float32](11, 22))
				Expect(times).To(HaveLen(1))
				Expect(times[0]).To(MatchSeriesData(time))
			},
			Entry("in one time series over all of them", seconds(1, 3),
				part{1, 0, floats(11)}, part{1, 2, floats(22)},
				part{2, 0, seconds(1, 2, 3)},
			),
			Entry("in one time series for each", seconds(1, 2),
				part{1, 0, floats(11)}, part{1, 2, floats(22)},
				part{2, 0, seconds(1)}, part{2, 2, seconds(2)},
			),
			Entry("for series of two data types", seconds(1, 2),
				part{1, 0, floats(11)}, part{1, 2, telem.NewSeriesV(22.0)},
				part{2, 0, seconds(1)}, part{2, 2, seconds(2)},
			),
		)

		It("Should not write to the bytes of the frame", func() {
			// The bytes of the first series have room for the second.
			held := telem.NewSeriesV[float32](11, 22, 33)
			first := held
			first.Data = held.Data[:4]
			ingest(
				s,
				part{1, 0, first}, part{2, 0, seconds(1)},
				part{1, 2, floats(44)}, part{2, 2, seconds(2)},
			)
			s.JoinSeries()
			data, _ := readSeries(s, 1, types.F32())
			Expect(data[0]).To(MatchSeriesDataV[float32](11, 44))
			Expect(held).To(MatchSeriesDataV[float32](11, 22, 33))
		})

		It("Should not give the times of earlier sessions again", func() {
			s = newState([]channels.Digest{
				{Key: 1, DataType: telem.Float32T},
				{Key: 2, DataType: telem.TimestampT},
			})
			times := newSource(s, 2, types.TimeStamp())
			at := func(session uint32) telem.Alignment {
				return telem.NewAlignment(session, 0)
			}
			for i := range uint32(3) {
				ingest(s, part{2, at(3 + i), seconds(telem.TimeStamp(i + 1))})
				s.JoinSeries()
				data, _ := times.read()
				Expect(data).To(HaveLen(1))
				s.ClearReads()
			}
			ingest(
				s,
				part{1, at(3), floats(11)}, part{2, at(3), seconds(1)},
				part{1, at(4), floats(22)}, part{2, at(4), seconds(2)},
				part{1, at(5), floats(33)}, part{2, at(5), seconds(3)},
			)
			s.JoinSeries()
			data, _ := times.read()
			Expect(data).To(BeEmpty())
			data, _ = readSeries(s, 1, types.F32())
			Expect(data).To(HaveLen(1))
			Expect(data[0]).To(MatchSeriesDataV[float32](11, 22, 33))
		})

		It("Should give the next samples of the first stretch of a frame", func() {
			values := newSource(s, 1, types.F32())
			next := func(parts ...part) telem.Series {
				GinkgoHelper()
				ingest(s, parts...)
				s.JoinSeries()
				data, _ := values.read()
				Expect(data).To(HaveLen(1))
				s.ClearReads()
				return data[0]
			}
			first, second := telem.NewAlignment(1, 5), telem.NewAlignment(2, 0)
			Expect(next(
				part{1, first, floats(1)}, part{2, first, seconds(1)},
				part{1, second, floats(2, 3, 4)}, part{2, second, seconds(2, 3, 4)},
			)).To(MatchSeriesDataV[float32](1, 2, 3, 4))
			Expect(next(
				part{1, first + 1, floats(5)}, part{2, first + 1, seconds(5)},
			)).To(MatchSeriesDataV[float32](5))
		})

		// step is one frame of a live program, the samples of channel 1 that its
		// source then gives, and their times in seconds.
		type step struct {
			parts  []part
			values []float32
			times  []telem.TimeStamp
		}
		DescribeTable("Should give each sample that waited for its time once",
			func(steps ...step) {
				values := newSource(s, 1, types.F32())
				for i, st := range steps {
					ingest(s, st.parts...)
					s.JoinSeries()
					data, time := values.read()
					got := lo.FlatMap(data, func(s telem.Series, _ int) []float32 {
						return s.Unmarshal[float32]()
					})
					times := lo.FlatMap(
						time, func(s telem.Series, _ int) []telem.TimeStamp {
							return s.Unmarshal[telem.TimeStamp]()
						},
					)
					for j := range times {
						times[j] /= telem.SecondTS
					}
					Expect(
						got,
					).To(HaveExactElements(st.values), "values after frame %d", i)
					Expect(
						times,
					).To(HaveExactElements(st.times), "times after frame %d", i)
					s.ClearReads()
				}
			},
			Entry("when its time comes twice in one frame",
				step{parts: []part{{1, 0, floats(1)}}},
				step{
					parts:  []part{{2, 0, seconds(1)}, {2, 0, seconds(1)}},
					values: []float32{1}, times: []telem.TimeStamp{1},
				},
			),
			Entry("when its time comes again in later frames",
				step{parts: []part{{1, 0, floats(1)}}},
				step{
					parts:  []part{{2, 0, seconds(1, 2)}},
					values: []float32{1}, times: []telem.TimeStamp{1},
				},
				step{parts: []part{{2, 0, seconds(1)}}},
				step{
					parts:  []part{{1, 1, floats(2)}, {2, 1, seconds(2)}},
					values: []float32{2}, times: []telem.TimeStamp{2},
				},
			),
			Entry("when some of its times come again before the last one",
				step{parts: []part{{1, 0, floats(1, 2, 3)}}},
				step{parts: []part{{2, 0, seconds(1, 2)}}},
				step{parts: []part{{2, 0, seconds(1, 2)}}},
				step{
					parts:  []part{{2, 1, seconds(2, 3)}},
					values: []float32{1, 2, 3}, times: []telem.TimeStamp{1, 2, 3},
				},
			),
			Entry("when one time series holds two that wait",
				step{parts: []part{{1, 0, floats(1)}}},
				step{parts: []part{{1, 1, floats(2)}}},
				step{
					parts:  []part{{2, 0, seconds(1, 2)}},
					values: []float32{1, 2}, times: []telem.TimeStamp{1, 2},
				},
			),
			Entry("when each of two that wait has a time series",
				step{parts: []part{{1, 0, floats(1)}}},
				step{parts: []part{{1, 1, floats(2)}}},
				step{
					parts:  []part{{2, 0, seconds(1)}, {2, 1, seconds(2)}},
					values: []float32{1, 2}, times: []telem.TimeStamp{1, 2},
				},
			),
			Entry("when the times come one frame for each sample",
				step{parts: []part{{1, 0, floats(1, 2, 3)}}},
				step{parts: []part{{2, 0, seconds(1)}}},
				step{parts: []part{{2, 1, seconds(2)}}},
				step{
					parts:  []part{{2, 2, seconds(3)}},
					values: []float32{1, 2, 3}, times: []telem.TimeStamp{1, 2, 3},
				},
			),
			Entry("when the times come in parts of one frame",
				step{parts: []part{{1, 0, floats(1, 2, 3)}}},
				step{
					parts: []part{
						{2, 0, seconds(1)}, {2, 1, seconds(2)}, {2, 2, seconds(3)},
					},
					values: []float32{1, 2, 3}, times: []telem.TimeStamp{1, 2, 3},
				},
			),
			Entry("when a time series ends inside the second that waits",
				step{parts: []part{{1, 0, floats(1, 2)}}},
				step{parts: []part{{1, 2, floats(3, 4)}}},
				step{
					parts:  []part{{2, 0, seconds(1, 2, 3)}},
					values: []float32{1, 2}, times: []telem.TimeStamp{1, 2},
				},
				step{
					parts:  []part{{2, 3, seconds(4)}},
					values: []float32{3, 4}, times: []telem.TimeStamp{3, 4},
				},
			),
			Entry("when the last time comes beside the next sample",
				step{parts: []part{{1, 0, floats(1, 2)}}},
				step{parts: []part{{2, 0, seconds(1)}}},
				step{
					parts:  []part{{2, 1, seconds(2, 3)}, {1, 2, floats(3)}},
					values: []float32{1, 2, 3}, times: []telem.TimeStamp{1, 2, 3},
				},
			),
			Entry("when two time series overlap",
				step{parts: []part{{1, 0, floats(1, 2, 3)}}},
				step{parts: []part{{2, 0, seconds(1, 2)}}},
				step{
					parts:  []part{{2, 1, seconds(2, 3)}},
					values: []float32{1, 2, 3}, times: []telem.TimeStamp{1, 2, 3},
				},
			),
			Entry("but not one whose clock is in a later domain",
				step{parts: []part{{1, 0, floats(1, 2)}}},
				step{parts: []part{{2, 0, seconds(1)}}},
				step{
					parts: []part{
						{1, telem.NewAlignment(1, 0), floats(3)},
						{2, telem.NewAlignment(1, 0), seconds(3)},
					},
					values: []float32{3}, times: []telem.TimeStamp{3},
				},
				step{parts: []part{{2, 1, seconds(2)}}},
			),
			Entry("but not one whose time the clock passed",
				step{parts: []part{{1, 0, floats(1, 2)}}},
				step{parts: []part{{2, 0, seconds(1)}}},
				step{parts: []part{{2, 4, seconds(5)}}},
				step{
					parts:  []part{{1, 5, floats(6)}, {2, 5, seconds(6)}},
					values: []float32{6}, times: []telem.TimeStamp{6},
				},
			),
		)

		It(
			"Should not hold a series with its times for an older one that waits",
			func() {
				values := newSource(s, 1, types.F32())
				next := func(fr telem.Frame[uint32]) []telem.Series {
					s.Ingest(fr)
					s.JoinSeries()
					data, _ := values.read()
					s.ClearReads()
					return data
				}
				Expect(
					next(telem.UnaryFrame[uint32](1, onClock(floats(1), 2))),
				).To(BeEmpty())
				data := next(
					telem.UnaryFrame[uint32](1, onClock(aligned(floats(2), 9), 7)).
						Append(7, onClock(aligned(seconds(2), 9), 7)),
				)
				Expect(data).To(HaveLen(1))
				Expect(data[0]).To(MatchSeriesDataV[float32](2))
				Expect(
					next(telem.UnaryFrame[uint32](2, onClock(seconds(1), 2))),
				).To(BeEmpty())
			},
		)

		It("Should not write to the times of a frame that it joins", func() {
			// The bytes of the first time series have room for the second.
			held := seconds(1, 7, 7)
			first := held
			first.Data = held.Data[:8]
			values := newSource(s, 1, types.F32())
			for _, parts := range [][]part{
				{{1, 0, floats(1, 2)}}, {{2, 0, first}}, {{2, 1, seconds(2)}},
			} {
				ingest(s, parts...)
				s.JoinSeries()
				values.read()
				s.ClearReads()
			}
			Expect(held).To(MatchSeriesData(seconds(1, 7, 7)))
		})

		It("Should give nothing of a frame that came before a reset", func() {
			values := newSource(s, 1, types.F32())
			ingest(
				s,
				part{1, 0, floats(11)}, part{2, 0, seconds(1)},
				part{1, 2, floats(22)}, part{2, 2, seconds(2)},
			)
			s.JoinSeries()
			values.reset()
			data, _ := values.read()
			Expect(data).To(BeEmpty())
			s.ClearReads()
			ingest(
				s,
				part{1, 4, floats(33)}, part{2, 4, seconds(3)},
				part{1, 6, floats(44)}, part{2, 6, seconds(4)},
			)
			s.JoinSeries()
			data, _ = values.read()
			Expect(data).To(HaveLen(1))
			Expect(data[0]).To(MatchSeriesDataV[float32](33, 44))
		})

		It("Should leave series with no clock apart", func() {
			fr := telem.UnaryFrame[uint32](1, floats(1))
			s.Ingest(fr.Append(1, aligned(floats(2), 5)))
			s.JoinSeries()
			data, _ := readSeries(s, 1, types.F32())
			Expect(data).To(HaveLen(2))
		})
	})

	Describe("IngestArrival", func() {
		floats := func(v ...float32) telem.Series { return telem.NewSeries(v) }
		// read returns the newest value of each channel, or 0 for none, in each cycle
		// that reads fr.
		read := func(fr telem.Frame[uint32], keys ...uint32) [][]float32 {
			var cycles [][]float32
			s.IngestArrival(fr)
			for {
				values := make([]float32, len(keys))
				for i, key := range keys {
					if ser, ok := s.ReadValue(key); ok {
						values[i] = ser.ValueAt[float32](-1)
					}
				}
				cycles = append(cycles, values)
				s.ClearReads()
				if !s.IngestHeld() {
					return cycles
				}
			}
		}

		It("Should read a frame with one series of each channel in one cycle", func() {
			fr := telem.UnaryFrame[uint32](1, floats(1)).Append(2, floats(2))
			Expect(read(fr, 1, 2)).To(Equal([][]float32{{1, 2}}))
		})

		It("Should read channels in any order in one cycle", func() {
			fr := telem.UnaryFrame[uint32](3, floats(3)).
				Append(1, floats(1)).
				Append(2, floats(2))
			Expect(read(fr, 1, 2, 3)).To(Equal([][]float32{{1, 2, 3}}))
		})

		It("Should read one series with no clock of a channel each cycle", func() {
			fr := telem.UnaryFrame[uint32](1, floats(1)).
				Append(1, floats(2)).
				Append(1, floats(3))
			Expect(read(fr, 1)).To(Equal([][]float32{{1}, {2}, {3}}))
		})

		It("Should read the newest series of each channel in the last cycle", func() {
			fr := telem.UnaryFrame[uint32](1, floats(1)).
				Append(2, floats(5)).
				Append(1, floats(2)).
				Append(2, floats(6)).
				Append(1, floats(3)).
				Append(3, floats(9))
			Expect(read(fr, 1, 2, 3)).
				To(Equal([][]float32{{1, 0, 0}, {2, 5, 0}, {3, 6, 9}}))
		})

		It("Should read series with a clock in the last cycle", func() {
			timed := floats(7)
			timed.Clock = 4
			fr := telem.UnaryFrame[uint32](2, timed).
				Append(1, floats(1)).
				Append(1, floats(2))
			Expect(read(fr, 1, 2)).To(Equal([][]float32{{1, 0}, {2, 7}}))
		})

		It("Should drop the rest of an arrival when the next one comes", func() {
			s.IngestArrival(
				telem.UnaryFrame[uint32](1, floats(1)).Append(1, floats(2)),
			)
			s.ClearReads()
			Expect(read(telem.UnaryFrame[uint32](1, floats(3)), 1)).
				To(Equal([][]float32{{3}}))
		})
	})

	Describe("Ingest", func() {
		It("Should buffer ingested frame data for later reads", func() {
			s.Ingest(telem.UnaryFrame[uint32](1, telem.NewSeriesV[float32](1.5, 2.5)))
			ser := MustBeOK(s.ReadValue(1))
			Expect(ser).To(MatchSeries(telem.NewSeriesV[float32](1.5, 2.5)))
		})

		It("Should accumulate multiple ingestions into MultiSeries", func() {
			s.Ingest(telem.UnaryFrame[uint32](3, telem.NewSeriesV[int32](1)))
			s.Ingest(
				telem.UnaryFrame[uint32](3, aligned(telem.NewSeriesV[int32](2), 1)),
			)
			data, _ := readSeries(s, 3, types.I32())
			Expect(data).To(HaveLen(2))
		})

		It(
			"Should count the most series added to one channel since ClearReads",
			func() {
				Expect(s.MostAdded()).To(BeZero())
				fr := telem.UnaryFrame[uint32](1, telem.NewSeriesV[float32](1))
				for i := range 3 {
					fr = fr.Append(
						3,
						aligned(telem.NewSeriesV(int32(i)), telem.Alignment(i)),
					)
				}
				s.Ingest(fr)
				Expect(s.MostAdded()).To(Equal(uint64(3)))
				s.ClearReads()
				Expect(s.MostAdded()).To(BeZero())
				s.Ingest(telem.UnaryFrame[uint32](3, telem.NewSeriesV[int32](1)))
				Expect(s.MostAdded()).To(Equal(uint64(1)))
			},
		)

		It("Should not count the series of a channel that no digest names", func() {
			fr := telem.UnaryFrame[uint32](1, telem.NewSeriesV[float32](1))
			for i := range 5 {
				fr = fr.Append(
					9,
					aligned(telem.NewSeriesV(int32(i)), telem.Alignment(i)),
				)
			}
			s.Ingest(fr.KeepKeys(set.New[uint32](9)))
			Expect(s.MostAdded()).To(BeZero())
			s.Ingest(fr)
			Expect(s.MostAdded()).To(Equal(uint64(1)))
		})

		DescribeTable(
			"Should count a kept series once its stamps come beside a new one",
			func(count int, parts ...telem.Series) {
				put := func(series ...telem.Series) {
					var fr telem.Frame[uint32]
					for _, ser := range series {
						key := uint32(1)
						if ser.DataType == telem.TimestampT {
							key = 9
						}
						fr = fr.Append(key, onClock(ser, 9))
					}
					s.Ingest(fr)
				}
				put(aligned(telem.NewSeriesV[float32](1), 5))
				s.ClearReads()
				Expect(s.MostAdded()).To(BeZero())
				put(parts...)
				Expect(s.MostAdded()).To(Equal(uint64(count)))
				put()
				Expect(s.MostAdded()).To(Equal(uint64(count)))
			},
			Entry("one time series over both, first", 2,
				aligned(telem.NewSeriesSecondsTSV(1, 2), 5),
				aligned(telem.NewSeriesV[float32](2), 6),
			),
			Entry("one time series over both, last", 2,
				aligned(telem.NewSeriesV[float32](2), 6),
				aligned(telem.NewSeriesSecondsTSV(1, 2), 5),
			),
			Entry("a time series for each, first", 2,
				aligned(telem.NewSeriesSecondsTSV(1), 5),
				aligned(telem.NewSeriesSecondsTSV(2), 6),
				aligned(telem.NewSeriesV[float32](2), 6),
			),
			Entry("a time series for each, last", 2,
				aligned(telem.NewSeriesV[float32](2), 6),
				aligned(telem.NewSeriesSecondsTSV(1), 5),
				aligned(telem.NewSeriesSecondsTSV(2), 6),
			),
			Entry("only the stamps of the new one", 1,
				aligned(telem.NewSeriesV[float32](2), 6),
				aligned(telem.NewSeriesSecondsTSV(2), 6),
			),
			Entry("only its own stamps", 1, aligned(telem.NewSeriesSecondsTSV(1), 5)),
		)

		DescribeTable(
			"Should count the newest series that gave up once its stamps come",
			func(count int, parts ...telem.Series) {
				put := func(series ...telem.Series) {
					var fr telem.Frame[uint32]
					for _, ser := range series {
						key := uint32(1)
						if ser.DataType == telem.TimestampT {
							key = 9
						}
						fr = fr.Append(key, onClock(ser, 9))
					}
					s.Ingest(fr)
				}
				put(aligned(telem.NewSeriesV[float32](1), 5))
				s.ClearReads()
				put(aligned(telem.NewSeriesSecondsTSV(9), 9))
				s.ClearReads()
				Expect(s.TakeSkips()).To(HaveLen(1))
				put()
				s.ClearReads()
				Expect(s.MostAdded()).To(BeZero())
				put(parts...)
				Expect(s.MostAdded()).To(Equal(uint64(count)))
				put()
				Expect(s.MostAdded()).To(Equal(uint64(count)))
				s.ClearReads()
				put(aligned(telem.NewSeriesSecondsTSV(1), 5))
				Expect(s.MostAdded()).To(BeZero())
			},
			Entry("beside a new one", 2,
				aligned(telem.NewSeriesV[float32](2), 6),
				aligned(telem.NewSeriesSecondsTSV(1, 2), 5),
			),
			Entry("beside a new one that comes last", 2,
				aligned(telem.NewSeriesSecondsTSV(1), 5),
				aligned(telem.NewSeriesSecondsTSV(2), 6),
				aligned(telem.NewSeriesV[float32](2), 6),
			),
			Entry("alone", 1, aligned(telem.NewSeriesSecondsTSV(1), 5)),
			Entry("only the stamps of a new one", 1,
				aligned(telem.NewSeriesV[float32](2), 6),
				aligned(telem.NewSeriesSecondsTSV(2), 6),
			),
		)

		It("Should keep no times for a series that gave up", func() {
			put := func(key uint32, ser telem.Series, at telem.Alignment) {
				s.Ingest(telem.UnaryFrame(key, onClock(aligned(ser, at), 9)))
			}
			stamp := telem.NewSeriesSecondsTSV(1)
			put(1, telem.NewSeriesV[float32](1, 2), 0)
			s.ClearReads()
			put(9, stamp, 8)
			s.ClearReads()
			put(9, stamp, 0)
			s.ClearReads()
			put(9, stamp, 1)
			Expect(s.MostAdded()).To(BeZero())
		})

		It("Should handle multiple channels in a single frame", func() {
			fr := telem.Frame[uint32]{}
			fr = fr.Append(1, telem.NewSeriesV[float32](10.0))
			fr = fr.Append(3, telem.NewSeriesV[int32](42))
			s.Ingest(fr)
			Expect(MustBeOK(s.ReadValue(1))).To(
				MatchSeries(telem.NewSeriesV[float32](10.0)),
			)
			Expect(MustBeOK(s.ReadValue(3))).To(
				MatchSeries(telem.NewSeriesV[int32](42)),
			)
		})

		It("Should handle ingestion of channels not in digests", func() {
			s.Ingest(telem.UnaryFrame[uint32](999, telem.NewSeriesV(1.0)))
			ser := MustBeOK(s.ReadValue(999))
			Expect(ser).To(MatchSeries(telem.NewSeriesV(1.0)))
		})

		Describe("TakeSkips", func() {
			// put gives s one frame with ser of the channel key on clock.
			put := func(key, clock uint32, ser telem.Series, at telem.Alignment) {
				s.Ingest(telem.UnaryFrame(key, onClock(aligned(ser, at), clock)))
			}
			value := telem.NewSeriesV[float32](1)
			stamp := telem.NewSeriesSecondsTSV(1)
			skipOf := func(key uint32) OmegaMatcher {
				return ConsistOf(HaveField("Key", key))
			}

			It(
				"Should return nothing for a series that waits and gets its times",
				func() {
					put(1, 2, value, 0)
					s.ClearReads()
					put(2, 2, stamp, 0)
					s.ClearReads()
					Expect(s.TakeSkips()).To(BeEmpty())
				},
			)

			It("Should return a channel once when its clock passed a series", func() {
				put(1, 2, value, 0)
				s.ClearReads()
				Expect(s.TakeSkips()).To(BeEmpty())
				put(2, 2, stamp, 4)
				s.ClearReads()
				Expect(s.TakeSkips()).To(skipOf(1))
				Expect(s.TakeSkips()).To(BeEmpty())
				put(1, 2, value, 5)
				s.ClearReads()
				put(2, 2, stamp, 8)
				s.ClearReads()
				Expect(s.TakeSkips()).To(BeEmpty())
			})

			It(
				"Should return a channel whose stamps passed before older ones came again",
				func() {
					first := telem.NewSeriesSecondsTSV(1, 2, 3)
					put(1, 2, value, 0)
					put(2, 2, first, 0)
					s.ClearReads()
					put(2, 2, telem.NewSeriesSecondsTSV(4, 5, 6), 3)
					s.ClearReads()
					put(2, 2, first, 0)
					s.ClearReads()
					Expect(s.TakeSkips()).To(BeEmpty())
					put(1, 2, telem.NewSeriesV[float32](3, 4), 2)
					s.ClearReads()
					Expect(s.TakeSkips()).To(skipOf(1))
				},
			)

			It("Should not judge a frame before all of it is in", func() {
				put(1, 2, telem.NewSeriesV[float32](1, 2), 0)
				s.ClearReads()
				put(2, 2, stamp, 0)
				s.ClearReads()
				put(2, 2, stamp, 7)
				put(2, 2, stamp, 1)
				s.ClearReads()
				Expect(s.TakeSkips()).To(BeEmpty())
			})

			It(
				"Should return a channel whose newer series on another clock has its times",
				func() {
					put(1, 2, value, 0)
					s.ClearReads()
					put(1, 7, value, 9)
					put(7, 7, stamp, 9)
					s.ClearReads()
					Expect(s.TakeSkips()).To(skipOf(1))
				},
			)

			It("Should not return a channel that no digest names", func() {
				put(9, 2, value, 0)
				s.ClearReads()
				put(2, 2, stamp, 4)
				s.ClearReads()
				Expect(s.TakeSkips()).To(BeEmpty())
			})

			It("Should keep the newest series and 1024 older ones", func() {
				values := newSource(s, 1, types.F32())
				for i := range 1025 {
					put(1, 2, value, telem.Alignment(i))
					s.ClearReads()
				}
				Expect(s.TakeSkips()).To(BeEmpty())
				put(1, 2, value, 1025)
				s.ClearReads()
				Expect(s.TakeSkips()).To(skipOf(1))
				put(2, 2, telem.NewSeries(make([]telem.TimeStamp, 1026)), 0)
				s.JoinSeries()
				data, _ := values.read()
				Expect(data).To(HaveLen(1))
				Expect(data[0].Len()).To(Equal(int64(1025)))
				Expect(data[0].Alignment).To(Equal(telem.Alignment(1)))
			})

			It("Should keep 16 MiB of older series over all channels", func() {
				// Each series is 4 MiB, and the newest of each channel does not count.
				large := telem.NewSeries(make([]float32, 1<<20))
				for i := range 3 {
					put(1, 2, large, telem.Alignment(i<<20))
					put(3, 2, large, telem.Alignment(i<<20))
					s.ClearReads()
				}
				Expect(s.TakeSkips()).To(BeEmpty())
				put(3, 2, large, 3<<20)
				s.ClearReads()
				Expect(s.TakeSkips()).To(skipOf(3))
			})
		})

		Describe("TakeTruncations", func() {
			It("Should return a channel once when its samples lose their fraction",
				func() {
					fr := telem.UnaryFrame[uint32](3, telem.NewSeriesV[float32](2.5))
					s.Ingest(telem.UnaryFrame[uint32](3, telem.NewSeriesV[int32](1)))
					Expect(s.TakeTruncations()).To(BeEmpty())
					s.Ingest(fr)
					s.Ingest(fr)
					Expect(s.TakeTruncations()).To(ConsistOf(And(
						HaveField("Key", uint32(3)),
						HaveField("From", telem.Float32T),
						HaveField("To", telem.Int32T),
					)))
					s.Ingest(fr)
					Expect(s.TakeTruncations()).To(BeEmpty())
				},
			)

			It("Should skip a float channel and a channel in no digest", func() {
				s.Ingest(telem.UnaryFrame[uint32](1, telem.NewSeriesV(1.5)))
				s.Ingest(telem.UnaryFrame[uint32](999, telem.NewSeriesV(1.5)))
				Expect(s.TakeTruncations()).To(BeEmpty())
			})
		})

		It("Should handle an empty frame without panicking", func() {
			Expect(func() { s.Ingest(telem.Frame[uint32]{}) }).ToNot(Panic())
		})

		It("Should handle series with boundary float values", func() {
			s.Ingest(telem.UnaryFrame[uint32](
				5,
				telem.NewSeriesV(
					math.MaxFloat64,
					math.SmallestNonzeroFloat64,
					math.Inf(1),
					math.Inf(-1),
				),
			))
			ser := MustBeOK(s.ReadValue(5))
			Expect(ser.Len()).To(Equal(int64(4)))
		})

		It("Should handle series with NaN values", func() {
			s.Ingest(telem.UnaryFrame[uint32](5, telem.NewSeriesV(math.NaN())))
			ser := MustBeOK(s.ReadValue(5))
			Expect(ser.Len()).To(Equal(int64(1)))
			Expect(math.IsNaN(ser.ValueAt[float64](0))).To(BeTrue())
		})

		It("Should handle series with max/min integer values", func() {
			s.Ingest(telem.UnaryFrame[uint32](
				3, telem.NewSeriesV[int32](math.MaxInt32, math.MinInt32, 0),
			))
			ser := MustBeOK(s.ReadValue(3))
			Expect(ser.ValueAt[int32](0)).To(Equal(int32(math.MaxInt32)))
			Expect(ser.ValueAt[int32](1)).To(Equal(int32(math.MinInt32)))
			Expect(ser.ValueAt[int32](2)).To(Equal(int32(0)))
		})

		It("Should handle empty series", func() {
			s.Ingest(telem.UnaryFrame[uint32](3, telem.NewSeriesV[int32]()))
			ser := MustBeOK(s.ReadValue(3))
			Expect(ser.Len()).To(Equal(int64(0)))
		})
	})

	Describe("ReadValue", func() {
		It("Should return an empty series ingested for a channel", func() {
			s.Ingest(telem.UnaryFrame[uint32](3, telem.Series{}))
			Expect(MustBeOK(s.ReadValue(3)).Len()).To(BeZero())
		})

		It("Should return the last series from the read buffer", func() {
			s.Ingest(telem.UnaryFrame[uint32](1, telem.NewSeriesV[float32](1.0)))
			s.Ingest(telem.UnaryFrame[uint32](1, telem.NewSeriesV[float32](2.0)))
			ser := MustBeOK(s.ReadValue(1))
			Expect(ser).To(MatchSeries(telem.NewSeriesV[float32](2.0)))
		})

		It("Should return false for an unknown channel", func() {
			_, ok := s.ReadValue(999)
			Expect(ok).To(BeFalse())
		})

		It("Should return false for a channel with no data", func() {
			s = newState([]channels.Digest{{Key: 10}})
			_, ok := s.ReadValue(10)
			Expect(ok).To(BeFalse())
		})

		It("Should return false for channel key zero", func() {
			_, ok := s.ReadValue(0)
			Expect(ok).To(BeFalse())
		})

		It("Should return the latest series after many ingestions", func() {
			for i := range 100 {
				s.Ingest(telem.UnaryFrame[uint32](3, telem.NewSeriesV(int32(i))))
			}
			ser := MustBeOK(s.ReadValue(3))
			Expect(ser.ValueAt[int32](0)).To(Equal(int32(99)))
		})
	})

	Describe("ClearReads", func() {
		It("Should drop a clock that the program does not name once every channel "+
			"left it", func() {
			s := channels.NewProgramState([]channels.Digest{
				{Key: 1, DataType: telem.Float32T},
				{Key: 2, DataType: telem.Float32T},
			}, nil)
			write := func(clock uint32, keys ...uint32) {
				time := telem.NewSeriesSecondsTSV(1)
				time.Clock = clock
				fr := telem.UnaryFrame(clock, time)
				for _, key := range keys {
					data := telem.NewSeriesV[float32](1)
					data.Clock = clock
					fr = fr.Append(key, data)
				}
				s.Ingest(fr)
				s.ClearReads()
			}
			write(8, 1, 2)
			write(9, 1)
			MustBeOK(s.ReadValue(8))
			write(9, 2)
			_, ok := s.ReadValue(8)
			Expect(ok).To(BeFalse())
			MustBeOK(s.ReadValue(9))
		})
	})

	Describe("Writes from a function body", func() {
		It("Should buffer the write for later flushing", func() {
			writeValue(s, 3, telem.NewSeriesV[int32](100))
			fr, _, changed := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(changed).To(BeTrue())
			Expect(fr.Get(3).Series[0]).To(
				MatchSeries(telem.NewSeriesV[int32](100)),
			)
		})

		It("Should send the time of a write under the clock of its group", func() {
			writeValue(s, 1, telem.NewSeriesV[float32](5.0))
			fr, _, changed := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(changed).To(BeTrue())
			Expect(fr.Get(1).Series).To(HaveLen(1))
			Expect(fr.Get(2).Series).To(HaveLen(1))
			Expect(fr.Get(2).Series[0].DataType).To(Equal(telem.TimestampT))
		})

		It("Should send no time for a virtual channel", func() {
			writeValue(s, 3, telem.NewSeriesV[int32](50))
			fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(fr.Get(3).Series).To(HaveLen(1))
			Expect(fr.Get(0).Series).To(BeEmpty())
		})

		It("Should label a write after a flush with its own data type", func() {
			writeValue(s, 888, telem.NewSeriesV[int32](1))
			s.Flush(telem.Frame[uint32]{}, flushNow)
			writeValue(s, 888, telem.NewSeriesV[float32](2.5))
			fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(fr.Get(888).Series[0]).To(
				MatchSeries(telem.NewSeriesV[float32](2.5)),
			)
		})

		It("Should accumulate multiple writes in same cycle", func() {
			writeValue(s, 3, telem.NewSeriesV[int32](1))
			writeValue(s, 3, telem.NewSeriesV[int32](2))
			fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(fr.Get(3).Series[0]).To(
				MatchSeries(telem.NewSeriesV[int32](1, 2)),
			)
		})

		It("Should handle writes to channels not in digests", func() {
			writeValue(s, 888, telem.NewSeriesV(3.14))
			fr, _, changed := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(changed).To(BeTrue())
			Expect(fr.Get(888).Series[0]).To(
				MatchSeries(telem.NewSeriesV(3.14)),
			)
		})
	})

	Describe("Clock stamping", func() {
		It("Should stamp one sample per data sample, 1ns apart", func() {
			writeValue(s, 1, telem.NewSeriesV[float32](1, 2, 3))
			fr, highest, changed := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(changed).To(BeTrue())
			Expect(fr.Get(2).Series[0]).To(MatchSeries(telem.NewSeriesV(
				flushNow,
				flushNow+1,
				flushNow+2,
			)))
			Expect(highest).To(Equal(flushNow + 2))
		})

		It("Should stamp a first body write at a now below zero", func() {
			writeValue(s, 1, telem.NewSeriesV[float32](1))
			fr, _, _ := s.Flush(telem.Frame[uint32]{}, -100)
			Expect(fr.Get(2).Series[0]).
				To(MatchSeries(telem.NewSeriesV[telem.TimeStamp](-100)))
		})

		It("Should start every member of a group at the same stamp", func() {
			grouped := newState([]channels.Digest{
				{Key: 1, DataType: telem.Float32T},
				{Key: 3, DataType: telem.Float32T},
			},
				channels.Group{Channels: []uint32{1, 3}, Clock: 2})
			writeValue(grouped, 1, telem.NewSeriesV[float32](1, 2))
			writeValue(grouped, 3, telem.NewSeriesV[float32](3, 4))
			fr, _, _ := grouped.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(fr.Get(2).Series).To(HaveLen(1))
			Expect(fr.Get(2).Series[0]).To(MatchSeries(telem.NewSeriesV(
				flushNow,
				flushNow+1,
			)))
		})

		It("Should start a group after its last stamp", func() {
			grouped := newState([]channels.Digest{
				{Key: 1, DataType: telem.Float32T},
				{Key: 3, DataType: telem.Float32T},
			},
				channels.Group{Channels: []uint32{1, 3}, Clock: 2})
			later := flushNow + 5*telem.SecondTS
			writeChannel(
				grouped,
				1,
				telem.NewSeriesV[float32](1),
				telem.NewSeriesV(later),
			)
			grouped.Flush(telem.Frame[uint32]{}, flushNow)
			writeValue(grouped, 1, telem.NewSeriesV[float32](2, 3))
			writeValue(grouped, 3, telem.NewSeriesV[float32](4, 5))
			fr, highest, _ := grouped.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(fr.Get(2).Series[0]).To(
				MatchSeries(telem.NewSeriesV(later+1, later+2)),
			)
			Expect(highest).To(Equal(later + 2))
		})

		Describe("After a group supplied timestamps", func() {
			var (
				grouped *channels.ProgramState
				later   telem.TimeStamp
			)
			BeforeEach(func() {
				grouped = newState([]channels.Digest{
					{Key: 1, DataType: telem.Float32T},
					{Key: 3, DataType: telem.Float32T},
				},
					channels.Group{Channels: []uint32{1, 3}, Clock: 2})
				later = flushNow + 5*telem.SecondTS
				writeChannel(
					grouped,
					1,
					telem.NewSeriesV[float32](1),
					telem.NewSeriesV(later),
				)
				writeChannel(
					grouped,
					3,
					telem.NewSeriesV[float32](2),
					telem.NewSeriesV(later),
				)
				grouped.Flush(telem.Frame[uint32]{}, flushNow)
			})

			It("Should start the next group after the supplied timestamps", func() {
				writeValue(grouped, 1, telem.NewSeriesV[float32](3))
				writeValue(grouped, 3, telem.NewSeriesV[float32](4))
				fr, _, _ := grouped.Flush(telem.Frame[uint32]{}, flushNow)
				Expect(fr.Get(2).Series[0]).To(
					MatchSeries(telem.NewSeriesV(later + 1)),
				)
			})

			It("Should stamp a channel alone after the supplied timestamps", func() {
				writeValue(grouped, 1, telem.NewSeriesV[float32](3))
				fr, _, _ := grouped.Flush(telem.Frame[uint32]{}, flushNow)
				Expect(fr.Get(2).Series[0]).To(
					MatchSeries(telem.NewSeriesV(later + 1)),
				)
			})
		})

		It("Should keep the timestamps a write supplied", func() {
			writeChannel(
				s,
				1,
				telem.NewSeriesV[float32](1, 2),
				telem.NewSeriesSecondsTSV(7, 8),
			)
			fr, highest, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(fr.Get(2).Series[0]).To(
				MatchSeries(telem.NewSeriesSecondsTSV(7, 8)),
			)
			Expect(highest).To(Equal(telem.TimeStamp(0)))
		})

		It("Should not stamp a virtual channel", func() {
			writeValue(s, 3, telem.NewSeriesV[int32](1))
			fr, highest, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(fr.Get(0).Series).To(BeEmpty())
			Expect(highest).To(Equal(telem.TimeStamp(0)))
		})
	})

	Describe("Mixed writes", func() {
		supplied := flushNow - 5*telem.SecondTS

		DescribeTable(
			"Should give a body write its own stamp and order values by time",
			func(bodyFirst bool) {
				write := func() {
					writeChannel(
						s,
						1,
						telem.NewSeriesV[float32](1),
						telem.NewSeriesV(supplied),
					)
				}
				if !bodyFirst {
					write()
				}
				writeValue(s, 1, telem.NewSeriesV[float32](2))
				if bodyFirst {
					write()
				}
				fr, highest, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
				Expect(fr.Get(1).Series[0]).To(
					MatchSeries(telem.NewSeriesV[float32](1, 2)),
				)
				Expect(fr.Get(2).Series[0]).To(
					MatchSeries(telem.NewSeriesV(supplied, flushNow)),
				)
				Expect(highest).To(Equal(flushNow))
			},
			Entry("flow write first", false),
			Entry("body write first", true),
		)

		It("Should put a body write before a supplied stamp later than now", func() {
			later := flushNow + 5*telem.SecondTS
			writeChannel(s, 1, telem.NewSeriesV[float32](1), telem.NewSeriesV(later))
			writeValue(s, 1, telem.NewSeriesV[float32](2))
			fr, highest, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(fr.Get(1).Series[0]).To(
				MatchSeries(telem.NewSeriesV[float32](2, 1)),
			)
			Expect(fr.Get(2).Series[0]).To(
				MatchSeries(telem.NewSeriesV(flushNow, later)),
			)
			Expect(highest).To(Equal(flushNow))
		})

		DescribeTable(
			"Should keep the write order of a body write and a supplied write at now",
			func(bodyFirst bool, values []float32) {
				write := func() {
					writeChannel(
						s,
						1,
						telem.NewSeriesV[float32](0),
						telem.NewSeriesV(flushNow),
					)
				}
				if !bodyFirst {
					write()
				}
				writeValue(s, 1, telem.NewSeriesV[float32](0.7))
				if bodyFirst {
					write()
				}
				fr, highest, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
				Expect(fr.Get(1).Series[0]).To(
					MatchSeries(telem.NewSeriesV(values...)),
				)
				Expect(fr.Get(2).Series[0]).To(
					MatchSeries(telem.NewSeriesV(flushNow, flushNow+1)),
				)
				Expect(highest).To(Equal(flushNow + 1))
			},
			Entry("body write first", true, []float32{0.7, 0}),
			Entry("supplied write first", false, []float32{0, 0.7}),
		)

		It("Should move equal supplied stamps 1ns apart in write order", func() {
			writeChannel(s, 1, telem.NewSeriesV[float32](1), telem.NewSeriesV(flushNow))
			writeChannel(s, 1, telem.NewSeriesV[float32](2), telem.NewSeriesV(flushNow))
			fr, highest, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(fr.Get(1).Series[0]).To(
				MatchSeries(telem.NewSeriesV[float32](1, 2)),
			)
			Expect(fr.Get(2).Series[0]).To(
				MatchSeries(telem.NewSeriesV(flushNow, flushNow+1)),
			)
			Expect(highest).To(Equal(flushNow + 1))
		})

		It("Should order supplied stamps from separate writes by time", func() {
			writeChannel(
				s,
				1,
				telem.NewSeriesV[float32](1),
				telem.NewSeriesSecondsTSV(20),
			)
			writeChannel(
				s,
				1,
				telem.NewSeriesV[float32](2),
				telem.NewSeriesSecondsTSV(10),
			)
			fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(fr.Get(1).Series[0]).To(
				MatchSeries(telem.NewSeriesV[float32](2, 1)),
			)
			Expect(fr.Get(2).Series[0]).To(
				MatchSeries(telem.NewSeriesSecondsTSV(10, 20)),
			)
		})

		It("Should stamp a body write after the previous frame's last stamp", func() {
			later := flushNow + 5*telem.SecondTS
			writeChannel(s, 1, telem.NewSeriesV[float32](1), telem.NewSeriesV(later))
			s.Flush(telem.Frame[uint32]{}, flushNow)
			writeValue(s, 1, telem.NewSeriesV[float32](2))
			fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(fr.Get(2).Series[0]).To(
				MatchSeries(telem.NewSeriesV(later + 1)),
			)
		})

		It("Should order a string channel by time, then write order", func() {
			str := newState(
				[]channels.Digest{{Key: 7, DataType: telem.StringT}},
				channels.Group{Channels: []uint32{7}, Clock: 8},
			)
			writeChannel(
				str,
				7,
				telem.NewSeriesV("late"),
				telem.NewSeriesSecondsTSV(20),
			)
			writeChannel(
				str,
				7,
				telem.NewSeriesV("early"),
				telem.NewSeriesSecondsTSV(10),
			)
			writeValue(str, 7, telem.NewSeriesV("body"))
			writeChannel(str, 7, telem.NewSeriesV("tie"), telem.NewSeriesV(flushNow))
			fr, _, _ := str.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(fr.Get(7).Series[0]).To(
				MatchSeries(telem.NewSeriesV("early", "late", "body", "tie")),
			)
			Expect(fr.Get(8).Series[0]).To(MatchSeries(telem.NewSeriesV(
				10*telem.SecondTS,
				20*telem.SecondTS,
				flushNow,
				flushNow+1,
			)))
		})
	})

	Describe("Supplied stamps that repeat or fall", func() {
		const stamp = 10 * telem.SecondTS

		flush := func(s *channels.ProgramState) (telem.Series, telem.TimeStamp) {
			GinkgoHelper()
			fr, highest, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(fr.Get(2).Series).To(HaveLen(1))
			return fr.Get(2).Series[0], highest
		}
		supply := func(s *channels.ProgramState, key uint32, stamp telem.TimeStamp) {
			GinkgoHelper()
			writeChannel(
				s,
				key,
				telem.NewSeriesV[float32](1),
				telem.NewSeriesV(stamp),
			)
		}
		// cycle writes one sample to channel 1 with a supplied stamp, then flushes.
		cycle := func(
			s *channels.ProgramState,
			supplied telem.TimeStamp,
		) (telem.Series, telem.TimeStamp) {
			GinkgoHelper()
			supply(s, 1, supplied)
			return flush(s)
		}

		It("Should move each repeat in a later cycle 1ns after the one before", func() {
			index, highest := cycle(s, stamp)
			Expect(index).To(MatchSeries(telem.NewSeriesV(stamp)))
			Expect(highest).To(BeZero())
			for i := range telem.TimeStamp(2) {
				index, highest = cycle(s, stamp)
				Expect(index).To(MatchSeries(telem.NewSeriesV(stamp + i + 1)))
				Expect(highest).To(BeZero())
			}
		})

		It("Should keep a stamp that falls below the last one", func() {
			cycle(s, stamp)
			cycle(s, stamp)
			index, highest := cycle(s, stamp-1)
			Expect(index).To(MatchSeries(telem.NewSeriesV(stamp - 1)))
			Expect(highest).To(BeZero())
		})

		It("Should move a new stamp that the moved ones reached", func() {
			cycle(s, stamp)
			cycle(s, stamp)
			index, highest := cycle(s, stamp+1)
			Expect(index).To(MatchSeries(telem.NewSeriesV(stamp + 2)))
			Expect(highest).To(BeZero())
		})

		It("Should keep a stamp that passes the last one", func() {
			cycle(s, stamp)
			index, highest := cycle(s, stamp+1)
			Expect(index).To(MatchSeries(telem.NewSeriesV(stamp + 1)))
			Expect(highest).To(BeZero())
		})

		It("Should move only the samples that repeat", func() {
			cycle(s, stamp)
			writeChannel(
				s,
				1,
				telem.NewSeriesV[float32](1, 2, 3),
				telem.NewSeriesV(stamp, stamp, stamp+10),
			)
			fr, highest, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(fr.Get(1).Series[0]).To(
				MatchSeries(telem.NewSeriesV[float32](1, 2, 3)),
			)
			Expect(fr.Get(2).Series[0]).To(
				MatchSeries(telem.NewSeriesV(stamp+1, stamp+2, stamp+10)),
			)
			Expect(highest).To(BeZero())
		})

		It("Should stamp a body write after a stamp it moved", func() {
			cycle(s, flushNow)
			cycle(s, flushNow)
			writeValue(s, 1, telem.NewSeriesV[float32](1))
			fr, highest, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(fr.Get(2).Series[0]).To(MatchSeries(telem.NewSeriesV(flushNow + 2)))
			Expect(highest).To(Equal(flushNow + 2))
		})

		It("Should move a stamp below the time of an earlier body write", func() {
			cycle(s, stamp)
			writeValue(s, 1, telem.NewSeriesV[float32](1))
			flush(s)
			index, highest := cycle(s, stamp)
			Expect(index).To(MatchSeries(telem.NewSeriesV(flushNow + 1)))
			Expect(highest).To(BeZero())
			index, _ = cycle(s, flushNow-5)
			Expect(index).To(MatchSeries(telem.NewSeriesV(flushNow + 2)))
			index, _ = cycle(s, flushNow+10)
			Expect(index).To(MatchSeries(telem.NewSeriesV(flushNow + 10)))
		})

		It("Should keep a stamp below one supplied before a body write", func() {
			cycle(s, stamp)
			writeValue(s, 1, telem.NewSeriesV[float32](1))
			flush(s)
			index, highest := cycle(s, stamp-1)
			Expect(index).To(MatchSeries(telem.NewSeriesV(stamp - 1)))
			Expect(highest).To(BeZero())
		})

		It("Should move a stamp below the body writes of a mixed cycle", func() {
			writeValue(s, 1, telem.NewSeriesV[float32](1, 2))
			supply(s, 1, stamp)
			index, highest := flush(s)
			Expect(index).To(MatchSeries(telem.NewSeriesV(stamp, flushNow, flushNow+1)))
			Expect(highest).To(Equal(flushNow + 1))
			index, _ = cycle(s, stamp)
			Expect(index).To(MatchSeries(telem.NewSeriesV(flushNow + 2)))
		})

		It("Should keep a first stamp of zero", func() {
			index, highest := cycle(s, 0)
			Expect(index).To(MatchSeries(telem.NewSeriesV[telem.TimeStamp](0)))
			Expect(highest).To(BeZero())
			index, _ = cycle(s, 0)
			Expect(index).To(MatchSeries(telem.NewSeriesV[telem.TimeStamp](1)))
		})

		It("Should keep a first stamp of zero beside a body write", func() {
			writeValue(s, 1, telem.NewSeriesV[float32](1))
			index, _ := cycle(s, 0)
			Expect(index).To(MatchSeries(telem.NewSeriesV(0, flushNow)))
		})

		It("Should keep a fall below a supplied stamp of zero", func() {
			cycle(s, -10)
			index, _ := cycle(s, 0)
			Expect(index).To(MatchSeries(telem.NewSeriesV[telem.TimeStamp](0)))
			index, highest := cycle(s, -5)
			Expect(index).To(MatchSeries(telem.NewSeriesV[telem.TimeStamp](-5)))
			Expect(highest).To(BeZero())
		})

		It(
			"Should move a first supplied stamp below a body write to 1ns after it",
			func() {
				writeValue(s, 1, telem.NewSeriesV[float32](1))
				index, _ := flush(s)
				Expect(index).To(MatchSeries(telem.NewSeriesV(flushNow)))
				index, highest := cycle(s, -5)
				Expect(index).To(MatchSeries(telem.NewSeriesV(flushNow + 1)))
				Expect(highest).To(BeZero())
			},
		)

		It("Should not count a stamp that Arc made at zero as supplied", func() {
			writeValue(s, 1, telem.NewSeriesV[float32](1))
			fr, _, _ := s.Flush(telem.Frame[uint32]{}, 0)
			Expect(fr.Get(2).Series[0]).
				To(MatchSeries(telem.NewSeriesV[telem.TimeStamp](0)))
			supply(s, 1, -5)
			fr, highest, _ := s.Flush(telem.Frame[uint32]{}, 0)
			Expect(fr.Get(2).Series[0]).
				To(MatchSeries(telem.NewSeriesV[telem.TimeStamp](1)))
			Expect(highest).To(BeZero())
		})

		It("Should not return a repeat of a device whose clock is ahead", func() {
			const ahead = flushNow + 5*telem.SecondTS
			cycle(s, ahead)
			index, highest := cycle(s, ahead)
			Expect(index).To(MatchSeries(telem.NewSeriesV(ahead + 1)))
			Expect(highest).To(BeZero())
		})

		It("Should not count a stamp at now as supplied", func() {
			cycle(s, flushNow)
			index, highest := cycle(s, flushNow-5)
			Expect(index).To(MatchSeries(telem.NewSeriesV(flushNow + 1)))
			Expect(highest).To(BeZero())
		})

		It("Should move a stamp at now past those of a clock that is ahead", func() {
			const ahead = flushNow + 5*telem.SecondTS
			cycle(s, ahead)
			index, highest := cycle(s, flushNow)
			Expect(index).To(MatchSeries(telem.NewSeriesV(ahead + 1)))
			Expect(highest).To(Equal(ahead + 1))
		})

		It("Should move a repeat past a body write that followed a clock that is ahead",
			func() {
				const ahead = flushNow + 5*telem.SecondTS
				cycle(s, ahead)
				writeValue(s, 1, telem.NewSeriesV[float32](1))
				index, highest := flush(s)
				Expect(index).To(MatchSeries(telem.NewSeriesV(ahead + 1)))
				Expect(highest).To(Equal(ahead + 1))
				index, highest = cycle(s, ahead)
				Expect(index).To(MatchSeries(telem.NewSeriesV(ahead + 2)))
				Expect(highest).To(BeZero())
			},
		)

		It("Should move a stamp below one that the clock of a cycle reserved", func() {
			s.SetReserved(flushNow + 2)
			index, highest := cycle(s, flushNow+2)
			Expect(index).To(MatchSeries(telem.NewSeriesV(flushNow + 2)))
			Expect(highest).To(BeZero())
			s.SetReserved(0)
			index, highest = cycle(s, stamp)
			Expect(index).To(MatchSeries(telem.NewSeriesV(flushNow + 3)))
			Expect(highest).To(BeZero())
		})

		It(
			"Should keep a stamp below one after the last that a cycle reserved",
			func() {
				s.SetReserved(flushNow + 2)
				cycle(s, flushNow+3)
				index, highest := cycle(s, stamp)
				Expect(index).To(MatchSeries(telem.NewSeriesV(stamp)))
				Expect(highest).To(BeZero())
			},
		)

		Context("In a group of two channels", func() {
			var grouped *channels.ProgramState
			BeforeEach(func() {
				grouped = newState([]channels.Digest{
					{Key: 1, DataType: telem.Float32T},
					{Key: 3, DataType: telem.Float32T},
				},
					channels.Group{Channels: []uint32{1, 3}, Clock: 2})
			})

			It("Should move a repeat from the other channel", func() {
				cycle(grouped, stamp)
				supply(grouped, 3, stamp)
				index, highest := flush(grouped)
				Expect(index).To(MatchSeries(telem.NewSeriesV(stamp + 1)))
				Expect(highest).To(BeZero())
			})

			It("Should move a stamp below an earlier body write", func() {
				writeValue(grouped, 1, telem.NewSeriesV[float32](1, 2))
				writeValue(grouped, 3, telem.NewSeriesV[float32](3, 4))
				index, highest := flush(grouped)
				Expect(index).To(MatchSeries(telem.NewSeriesV(flushNow, flushNow+1)))
				Expect(highest).To(Equal(flushNow + 1))
				index, _ = cycle(grouped, stamp)
				Expect(index).To(MatchSeries(telem.NewSeriesV(flushNow + 2)))
			})

			It("Should keep a fall below a supplied stamp of zero in a group", func() {
				cycle(grouped, -10)
				supply(grouped, 1, 0)
				writeValue(grouped, 3, telem.NewSeriesV[float32](9))
				index, _ := flush(grouped)
				Expect(index).To(MatchSeries(telem.NewSeriesV[telem.TimeStamp](0)))
				index, highest := cycle(grouped, -5)
				Expect(index).To(MatchSeries(telem.NewSeriesV[telem.TimeStamp](-5)))
				Expect(highest).To(BeZero())
			})

			It("Should move repeats in one cycle and across cycles", func() {
				for i := range telem.TimeStamp(2) {
					writeValue(grouped, 3, telem.NewSeriesV[float32](3, 4))
					writeChannel(
						grouped,
						1,
						telem.NewSeriesV[float32](1, 2),
						telem.NewSeriesV(stamp, stamp),
					)
					fr, _, _ := grouped.Flush(telem.Frame[uint32]{}, flushNow)
					Expect(fr.Get(1).Series[0]).
						To(MatchSeries(telem.NewSeriesV[float32](1, 2)))
					Expect(fr.Get(3).Series[0]).
						To(MatchSeries(telem.NewSeriesV[float32](3, 4)))
					Expect(fr.Get(2).Series[0]).
						To(MatchSeries(telem.NewSeriesV(stamp+2*i, stamp+2*i+1)))
				}
			})
		})
	})

	Describe("Stamp invariants", func() {
		// Each order mixes body writes (b) with supplied writes stamped behind now (l),
		// at now (n), and ahead of now (a). A second cycle, 1ns later, makes one body
		// write.
		DescribeTable(
			"Should order samples by time, then by write order",
			func(order string) {
				type sample struct {
					stamp telem.TimeStamp
					value float64
				}
				const now telem.TimeStamp = 1000
				var (
					written       = make([]sample, 0, len(order))
					synthesized   = make([]bool, 0, len(order))
					behind, ahead = now - 100, now + 100
				)
				for i, op := range order {
					value := float64(i + 1)
					stamp := now
					switch op {
					case 'b':
						writeValue(s, 5, telem.NewSeriesV(value))
					case 'l':
						stamp, behind = behind, behind+1
					case 'a':
						stamp, ahead = ahead, ahead+1
					}
					if op != 'b' {
						writeChannel(
							s,
							5,
							telem.NewSeriesV(value),
							telem.NewSeriesV(stamp),
						)
					}
					written = append(written, sample{stamp, value})
					synthesized = append(synthesized, op == 'b')
				}
				positions := make([]int, len(written))
				for i := range positions {
					positions[i] = i
				}
				slices.SortStableFunc(positions, func(a, b int) int {
					return cmp.Compare(written[a].stamp, written[b].stamp)
				})
				expected := make([]sample, 0, len(positions))
				var highest telem.TimeStamp
				for i, p := range positions {
					want := written[p]
					if i > 0 && want.stamp <= expected[i-1].stamp {
						want.stamp = expected[i-1].stamp + 1
						synthesized[p] = true
					}
					if synthesized[p] {
						highest = want.stamp
					}
					expected = append(expected, want)
				}
				fr, actualHighest, _ := s.Flush(telem.Frame[uint32]{}, now)
				values, index := fr.Get(5).Series[0], fr.Get(6).Series[0]
				Expect(index.Len()).To(BeEquivalentTo(len(order)))
				Expect(values.Len()).To(Equal(index.Len()))
				for i, want := range expected {
					Expect(sample{
						index.ValueAt[telem.TimeStamp](i),
						values.ValueAt[float64](i),
					}).To(Equal(want))
				}
				Expect(actualHighest).To(Equal(highest))
				last := expected[len(expected)-1].stamp
				writeValue(s, 5, telem.NewSeriesV(0.0))
				fr, _, _ = s.Flush(telem.Frame[uint32]{}, now+1)
				Expect(fr.Get(6).Series[0]).
					To(MatchSeries(telem.NewSeriesV(max(now+1, last+1))))
			},
			writeOrders(),
		)
	})

	Describe("Flush", func() {
		It("Should return false when no writes are buffered", func() {
			_, _, changed := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(changed).To(BeFalse())
		})

		It("Should extract buffered writes and clear the write buffer", func() {
			writeValue(s, 1, telem.NewSeriesV[float32](9.9))
			fr, _, changed := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(changed).To(BeTrue())
			Expect(fr.Get(1).Series).To(HaveLen(1))
			_, _, changed = s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(changed).To(BeFalse())
		})

		It("Should keep flushed frames apart from later writes", func() {
			writeValue(s, 1, telem.NewSeriesV[float32](1))
			fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
			writeValue(s, 1, telem.NewSeriesV[float32](2))
			s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(fr.Get(1).Series[0]).To(MatchSeriesDataV[float32](1))
		})

		It("Should append to an existing frame", func() {
			existing := telem.UnaryFrame[uint32](100, telem.NewSeriesV[int32](1))
			writeValue(s, 3, telem.NewSeriesV[int32](2))
			fr, _, changed := s.Flush(existing, flushNow)
			Expect(changed).To(BeTrue())
			Expect(fr.Get(100).Series).To(HaveLen(1))
			Expect(fr.Get(3).Series).To(HaveLen(1))
		})

		It("Should flush writes for multiple channels", func() {
			writeValue(s, 1, telem.NewSeriesV[float32](1.0))
			writeValue(s, 3, telem.NewSeriesV[int32](2))
			fr, _, changed := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(changed).To(BeTrue())
			Expect(fr.Get(1).Series).To(HaveLen(1))
			Expect(fr.Get(3).Series).To(HaveLen(1))
		})
	})

	Describe("Reads through an on node", func() {
		It("Should read a channel with no clock", func() {
			s.Ingest(telem.UnaryFrame[uint32](3, telem.NewSeriesV[int32](1, 2)))
			data, _ := readSeries(s, 3, types.I32())
			Expect(data).To(HaveLen(1))
			Expect(data[0]).To(MatchSeries(telem.NewSeriesV[int32](1, 2)))
		})

		It("Should read the data and time of a channel on a clock", func() {
			fr := telem.Frame[uint32]{}
			fr = fr.Append(1, telem.NewSeriesV[float32](1.0, 2.0))
			fr = fr.Append(2, telem.NewSeriesSecondsTSV(10, 20))
			s.Ingest(clocked(clocks, fr))
			data, time := readSeries(s, 1, types.F32())
			Expect(data).To(HaveLen(1))
			Expect(time).To(HaveLen(1))
			Expect(
				time[0],
			).To(MatchSeries(onClock(telem.NewSeriesSecondsTSV(10, 20), 2)))
		})

		It("Should read nothing when the time is missing", func() {
			s.Ingest(clocked(
				clocks,
				telem.UnaryFrame[uint32](1, telem.NewSeriesV[float32](1.0)),
			))
			Expect(readSeries(s, 1, types.F32())).To(BeEmpty())
		})

		It("Should read nothing for an unknown channel", func() {
			Expect(readSeries(s, 999, types.F32())).To(BeEmpty())
		})

		It("Should read data accumulated across multiple ingestions", func() {
			fr1 := telem.Frame[uint32]{}
			fr1 = fr1.Append(1, telem.NewSeriesV[float32](1.0))
			fr1 = fr1.Append(2, telem.NewSeriesSecondsTSV(10))
			s.Ingest(fr1)
			fr2 := telem.Frame[uint32]{}
			fr2 = fr2.Append(1, aligned(telem.NewSeriesV[float32](2.0), 1))
			fr2 = fr2.Append(2, aligned(telem.NewSeriesSecondsTSV(20), 1))
			s.Ingest(fr2)
			data, time := readSeries(s, 1, types.F32())
			Expect(data).To(HaveLen(2))
			Expect(time).To(HaveLen(2))
		})
	})

	Describe("Writes through a write node", func() {
		It("Should buffer both data and time series", func() {
			data := telem.NewSeriesV[float32](1.0, 2.0)
			time := telem.NewSeriesSecondsTSV(100, 200)
			writeChannel(s, 1, data, time)
			fr, _, changed := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(changed).To(BeTrue())
			Expect(fr.Get(1).Series[0]).To(MatchSeries(data))
			Expect(fr.Get(2).Series[0]).To(MatchSeries(time))
		})

		It("Should write time to index channel", func() {
			data := telem.NewSeriesV(9.9)
			time := telem.NewSeriesSecondsTSV(500)
			writeChannel(s, 5, data, time)
			fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(fr.Get(6).Series).To(HaveLen(1))
		})

		It("Should not write time to index for non-indexed channels", func() {
			data := telem.NewSeriesV[int32](42)
			time := telem.NewSeriesSecondsTSV(100)
			writeChannel(s, 3, data, time)
			fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(fr.Get(3).Series).To(HaveLen(1))
			Expect(fr.Get(0).Series).To(BeEmpty())
		})
	})

	Describe("ClearReads", func() {
		It("Should preserve the latest series for each channel", func() {
			for i := range 3 {
				s.Ingest(telem.UnaryFrame[uint32](3, aligned(
					telem.NewSeriesV(int32(i+1)),
					telem.Alignment(i),
				)))
			}
			s.ClearReads()
			data, _ := readSeries(s, 3, types.I32())
			Expect(data).To(HaveLen(1))
			Expect(data[0]).To(MatchSeriesDataV[int32](3))
		})

		It("Should be a no-op for channels with a single series", func() {
			s.Ingest(telem.UnaryFrame[uint32](3, telem.NewSeriesV[int32](1)))
			s.ClearReads()
			data, _ := readSeries(s, 3, types.I32())
			Expect(data).To(HaveLen(1))
		})

		It("Should be a no-op for empty state", func() {
			Expect(func() { s.ClearReads() }).ToNot(Panic())
		})

		It("Should handle multiple channels independently", func() {
			s.Ingest(telem.UnaryFrame[uint32](3, telem.NewSeriesV[int32](1)))
			s.Ingest(
				telem.UnaryFrame[uint32](3, aligned(telem.NewSeriesV[int32](2), 1)),
			)
			fr := telem.Frame[uint32]{}
			fr = fr.Append(1, telem.NewSeriesV[float32](10.0))
			fr = fr.Append(2, telem.NewSeriesSecondsTSV(100))
			s.Ingest(fr)
			s.ClearReads()
			d3, _ := readSeries(s, 3, types.I32())
			Expect(d3).To(HaveLen(1))
			Expect(d3[0]).To(MatchSeriesDataV[int32](2))
			d1, _ := readSeries(s, 1, types.F32())
			Expect(d1).To(HaveLen(1))
		})

		It("Should allow new ingestions after clear", func() {
			s.Ingest(telem.UnaryFrame[uint32](3, telem.NewSeriesV[int32](1)))
			s.Ingest(
				telem.UnaryFrame[uint32](3, aligned(telem.NewSeriesV[int32](2), 1)),
			)
			s.ClearReads()
			s.Ingest(
				telem.UnaryFrame[uint32](3, aligned(telem.NewSeriesV[int32](3), 2)),
			)
			data, _ := readSeries(s, 3, types.I32())
			Expect(data).To(HaveLen(2))
		})

		It("Should use fresh allocation when capacity exceeds threshold", func() {
			for i := range 100 {
				s.Ingest(telem.UnaryFrame[uint32](
					3,
					aligned(telem.NewSeriesV[int32](1), telem.Alignment(i)),
				))
			}
			s.ClearReads()
			data, _ := readSeries(s, 3, types.I32())
			Expect(data).To(HaveLen(1))
		})
	})

	Describe("Fixed host writes", func() {
		DescribeTable(
			"Should convert each fixed type to the channel's type and stamp the index",
			func(fn string, arg uint64, expected telem.Series) {
				rt, _ := openHost(s)
				rt.CallVoid(
					context.Background(),
					channels.Name,
					fn,
					stltest.U32(1),
					arg,
				)
				fr, _, changed := s.Flush(telem.Frame[uint32]{}, flushNow)
				Expect(changed).To(BeTrue())
				Expect(fr.Get(1).Series).To(HaveLen(1))
				Expect(fr.Get(1).Series[0]).To(MatchSeriesData(expected))
				Expect(fr.Get(2).Series).To(HaveLen(1))
				Expect(fr.Get(2).Series[0].DataType).To(Equal(telem.TimestampT))
			},
			Entry("u8", "write_u8", stltest.U32(42), telem.NewSeriesV[float32](42)),
			Entry("u16", "write_u16", stltest.U32(42), telem.NewSeriesV[float32](42)),
			Entry("u32", "write_u32", stltest.U32(42), telem.NewSeriesV[float32](42)),
			Entry("u64", "write_u64", stltest.U64(42), telem.NewSeriesV[float32](42)),
			Entry("i8", "write_i8", stltest.I32(-4), telem.NewSeriesV[float32](-4)),
			Entry("i16", "write_i16", stltest.I32(-4), telem.NewSeriesV[float32](-4)),
			Entry("i32", "write_i32", stltest.I32(-4), telem.NewSeriesV[float32](-4)),
			Entry("i64", "write_i64", stltest.I64(-4), telem.NewSeriesV[float32](-4)),
			Entry("f32", "write_f32", stltest.F32(1.5), telem.NewSeriesV[float32](1.5)),
			Entry("f64", "write_f64", stltest.F64(1.5), telem.NewSeriesV[float32](1.5)),
		)

		It("Should not write index for channels without one", func() {
			writeValue(s, 3, telem.NewSeriesV[int32](10))
			fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(fr.Get(3).Series).To(HaveLen(1))
			Expect(fr.Get(0).Series).To(BeEmpty())
		})
	})

	Describe("Write accumulation metadata", func() {
		It("Should merge time ranges across multiple writes", func() {
			ser1 := telem.NewSeriesV[int32](1)
			ser1.TimeRange = telem.TimeRange{Start: 100, End: 200}
			ser2 := telem.NewSeriesV[int32](2)
			ser2.TimeRange = telem.TimeRange{Start: 50, End: 300}
			writeChannel(s, 3, ser1, telem.NewSeriesSecondsTSV(1))
			writeChannel(s, 3, ser2, telem.NewSeriesSecondsTSV(2))
			fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(fr.Get(3).Series[0].TimeRange.Start).To(Equal(telem.TimeStamp(50)))
			Expect(fr.Get(3).Series[0].TimeRange.End).To(Equal(telem.TimeStamp(300)))
		})
	})

	Describe("Ingest then Flush roundtrip", func() {
		It("Should not cross-contaminate reads and writes", func() {
			s.Ingest(telem.UnaryFrame[uint32](3, telem.NewSeriesV[int32](10)))
			writeValue(s, 3, telem.NewSeriesV[int32](20))
			readSer := MustBeOK(s.ReadValue(3))
			Expect(readSer.ValueAt[int32](0)).To(Equal(int32(10)))
			fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(fr.Get(3).Series[0].ValueAt[int32](0)).To(Equal(int32(20)))
		})
	})
})

// writeOrders returns an entry for every order of one to four writes. Each write is a
// body write (b) or a supplied write stamped behind now (l), at now (n), or ahead (a).
func writeOrders() []TableEntry {
	var (
		entries = make([]TableEntry, 0, 4+16+64+256)
		orders  = []string{""}
	)
	for range 4 {
		next := make([]string, 0, 4*len(orders))
		for _, order := range orders {
			for _, op := range "blna" {
				next = append(next, order+string(op))
			}
		}
		orders = next
		for _, order := range orders {
			entries = append(entries, Entry(order, order))
		}
	}
	return entries
}

var _ = Describe("A function that writes a channel", func() {
	const (
		data  uint32 = 1
		clock uint32 = 2
	)
	bodyState := func(dt telem.DataType) *channels.ProgramState {
		return newState(
			[]channels.Digest{{Key: data, DataType: dt}},
			channels.Group{Channels: []uint32{data}, Clock: clock},
		)
	}
	call := func(s *channels.ProgramState, fn string, arg uint64) {
		GinkgoHelper()
		rt, _ := openHost(s)
		rt.CallVoid(context.Background(), channels.Name, fn, stltest.U32(data), arg)
	}

	DescribeTable(
		"Should stamp a sample of every data type",
		func(dt telem.DataType, fn string, arg uint64, want telem.Series) {
			s := bodyState(dt)
			if dt == telem.StringT {
				writeValue(s, data, want)
			} else {
				call(s, fn, arg)
			}
			fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(fr.Get(data).Series[0]).To(MatchSeries(want))
			Expect(fr.Get(clock).Series[0]).To(MatchSeries(telem.NewSeriesV(flushNow)))
		},
		Entry("uint8", telem.Uint8T, "write_u8", uint64(7), telem.NewSeriesV[uint8](7)),
		Entry(
			"int8",
			telem.Int8T,
			"write_i8",
			stltest.I32(-7),
			telem.NewSeriesV[int8](-7),
		),
		Entry("uint16", telem.Uint16T, "write_u16", uint64(700),
			telem.NewSeriesV[uint16](700)),
		Entry("int16", telem.Int16T, "write_i16", stltest.I32(-700),
			telem.NewSeriesV[int16](-700)),
		Entry("uint32", telem.Uint32T, "write_u32", uint64(70000),
			telem.NewSeriesV[uint32](70000)),
		Entry("int32", telem.Int32T, "write_i32", stltest.I32(-70000),
			telem.NewSeriesV[int32](-70000)),
		Entry("uint64", telem.Uint64T, "write_u64", uint64(1<<40),
			telem.NewSeriesV[uint64](1<<40)),
		Entry("int64", telem.Int64T, "write_i64", stltest.I64(-1<<40),
			telem.NewSeriesV[int64](-1<<40)),
		Entry("float32", telem.Float32T, "write_f32", stltest.F32(1.5),
			telem.NewSeriesV[float32](1.5)),
		Entry("float64", telem.Float64T, "write_f64", stltest.F64(2.5),
			telem.NewSeriesV(2.5)),
		Entry("bool", telem.BooleanT, "write_bool", uint64(1),
			telem.NewSeriesV(true)),
		Entry("string", telem.StringT, "", uint64(0), telem.NewSeriesV("a")),
	)

	It("Should put its sample before a flow's later sample", func() {
		later := flushNow + 5*telem.SecondTS
		s := bodyState(telem.Float64T)
		writeChannel(s, data, telem.NewSeriesV(1.0), telem.NewSeriesV(later))
		writeValue(s, data, telem.NewSeriesV(2.0))
		fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
		Expect(fr.Get(data).Series[0]).To(MatchSeries(telem.NewSeriesV(2.0, 1.0)))
		Expect(fr.Get(clock).Series[0]).To(
			MatchSeries(telem.NewSeriesV(flushNow, later)),
		)
	})
})

var _ = Describe("Flows into the channels of one group", func() {
	const (
		a     uint32 = 1
		clock uint32 = 2
		b     uint32 = 3
	)
	var (
		s     *channels.ProgramState
		early = flushNow - 5*telem.SecondTS
		late  = flushNow + 5*telem.SecondTS
	)
	BeforeEach(func() {
		s = newState([]channels.Digest{
			{Key: a, DataType: telem.Float64T},
			{Key: b, DataType: telem.Float64T},
		},
			channels.Group{Channels: []uint32{a, b}, Clock: clock})
	})
	DescribeTable("Should store one timestamp for each sample, the newest of the flows",
		func(aTime, bTime, want telem.TimeStamp) {
			writeChannel(s, a, telem.NewSeriesV(1.0), telem.NewSeriesV(aTime))
			writeChannel(s, b, telem.NewSeriesV(2.0), telem.NewSeriesV(bTime))
			fr, highest, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(fr.Get(a).Series[0]).To(MatchSeries(telem.NewSeriesV(1.0)))
			Expect(fr.Get(b).Series[0]).To(MatchSeries(telem.NewSeriesV(2.0)))
			Expect(fr.Get(clock).Series).To(HaveLen(1))
			Expect(fr.Get(clock).Series[0]).To(MatchSeries(telem.NewSeriesV(want)))
			Expect(highest).To(Equal(telem.TimeStamp(0)))
		},
		Entry("the same time", early, early, early),
		Entry("the first flow newer", late, early, late),
		Entry("the second flow newer", early, late, late),
		Entry("times ahead of the clock", late, late+1, late+1),
	)

	It("Should pair the samples of flows with several samples in order", func() {
		writeChannel(
			s,
			a,
			telem.NewSeriesV(1.0, 2.0),
			telem.NewSeriesV(early, late),
		)
		writeChannel(
			s,
			b,
			telem.NewSeriesV(3.0, 4.0),
			telem.NewSeriesV(early+1, late-1),
		)
		fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
		Expect(fr.Get(a).Series[0]).To(MatchSeries(telem.NewSeriesV(1.0, 2.0)))
		Expect(fr.Get(b).Series[0]).To(MatchSeries(telem.NewSeriesV(3.0, 4.0)))
		Expect(fr.Get(clock).Series[0]).To(
			MatchSeries(telem.NewSeriesV(early+1, late)),
		)
	})

	It("Should append the times of a flow with more samples than the others", func() {
		writeChannel(s, a, telem.NewSeriesV(1.0), telem.NewSeriesV(early))
		writeChannel(s, b, telem.NewSeriesV(2.0, 3.0), telem.NewSeriesV(early+1, late))
		fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
		Expect(fr.Get(clock).Series[0]).To(
			MatchSeries(telem.NewSeriesV(early+1, late)),
		)
	})

	It("Should keep the counts apart when the flows differ in samples", func() {
		writeChannel(s, a, telem.NewSeriesV(1.0, 2.0), telem.NewSeriesV(early, late))
		writeChannel(s, b, telem.NewSeriesV(3.0), telem.NewSeriesV(early))
		fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
		Expect(fr.Get(clock).Series[0].Len()).To(BeEquivalentTo(2))
		Expect(fr.Get(b).Series[0].Len()).To(BeEquivalentTo(1))
	})

	It("Should write one flow alone when only it has a value", func() {
		writeChannel(s, a, telem.NewSeriesV(1.0), telem.NewSeriesV(early))
		fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
		Expect(fr.Get(a).Series[0]).To(MatchSeries(telem.NewSeriesV(1.0)))
		Expect(fr.Get(b).Series).To(BeEmpty())
		Expect(fr.Get(clock).Series[0]).To(MatchSeries(telem.NewSeriesV(early)))
	})
},
)
