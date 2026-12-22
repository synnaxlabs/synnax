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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	rnode "github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/stl/channels"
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

var _ = Describe("NewGroups", func() {
	DescribeTable(
		"Should group the outputs",
		func(
			digests []channels.Digest,
			outputs []uint32,
			compiled []ir.TimeGroup,
			expected []channels.Group,
		) {
			Expect(channels.NewGroups(digests, set.New(outputs...), compiled)).
				To(Equal(expected))
		},
		Entry(
			"an index in no group",
			[]channels.Digest{{Key: 2, Index: 2}},
			[]uint32{2},
			nil,
			[]channels.Group(nil),
		),
		Entry(
			"the outputs on one index in one group",
			[]channels.Digest{{Key: 3, Index: 9}, {Key: 1, Index: 9}},
			[]uint32{1, 3},
			nil,
			[]channels.Group{{Channels: []uint32{1, 3}, Clock: 9}},
		),
		Entry(
			"a virtual output with an index in the group of its index",
			[]channels.Digest{{Key: 1, Index: 9}, {Key: 3, Index: 9, Virtual: true}},
			[]uint32{1, 3},
			nil,
			[]channels.Group{{Channels: []uint32{1, 3}, Clock: 9}},
		),
		Entry(
			"the outputs on two indexes in two groups",
			[]channels.Digest{{Key: 3, Index: 8}, {Key: 1, Index: 9}},
			[]uint32{1, 3},
			nil,
			[]channels.Group{
				{Channels: []uint32{1}, Clock: 9},
				{Channels: []uint32{3}, Clock: 8},
			},
		),
		Entry(
			"a virtual output with no index in no group",
			[]channels.Digest{{Key: 3, Virtual: true}},
			[]uint32{3},
			nil,
			[]channels.Group(nil),
		),
		Entry(
			"each stored output with no index in a group of its own",
			[]channels.Digest{{Key: 4}, {Key: 3}},
			[]uint32{3, 4},
			nil,
			[]channels.Group{{Channels: []uint32{3}}, {Channels: []uint32{4}}},
		),
		Entry(
			"a channel that is not an output in no group",
			[]channels.Digest{{Key: 1, Index: 9}, {Key: 3}},
			[]uint32{},
			nil,
			[]channels.Group(nil),
		),
		Entry(
			"a channel that two digests name once",
			[]channels.Digest{{Key: 1, Index: 9}, {Key: 1, Index: 9}},
			[]uint32{1},
			nil,
			[]channels.Group{{Channels: []uint32{1}, Clock: 9}},
		),
		Entry(
			"the stored outputs with no index in one compiled group in one group",
			[]channels.Digest{{Key: 4}, {Key: 3}, {Key: 5}},
			[]uint32{3, 4, 5},
			[]ir.TimeGroup{{Channels: []uint32{3, 4}}},
			[]channels.Group{{Channels: []uint32{3, 4}}, {Channels: []uint32{5}}},
		),
		Entry(
			"two compiled groups in two groups",
			[]channels.Digest{{Key: 1}, {Key: 2}, {Key: 3}, {Key: 4}},
			[]uint32{1, 2, 3, 4},
			[]ir.TimeGroup{{Channels: []uint32{2, 4}}, {Channels: []uint32{1, 3}}},
			[]channels.Group{{Channels: []uint32{1, 3}}, {Channels: []uint32{2, 4}}},
		),
		Entry(
			"an output of a compiled group with an index in the group of its index",
			[]channels.Digest{{Key: 3, Index: 9}, {Key: 4}, {Key: 5}},
			[]uint32{3, 4, 5},
			[]ir.TimeGroup{{Channels: []uint32{3, 4, 5}}},
			[]channels.Group{
				{Channels: []uint32{3}, Clock: 9},
				{Channels: []uint32{4, 5}},
			},
		),
		Entry(
			"a virtual output of a compiled group in no group",
			[]channels.Digest{{Key: 3, Virtual: true}, {Key: 4}},
			[]uint32{3, 4},
			[]ir.TimeGroup{{Channels: []uint32{3, 4}}},
			[]channels.Group{{Channels: []uint32{4}}},
		),
		Entry(
			"a channel of a compiled group that is not an output in no group",
			[]channels.Digest{{Key: 3}, {Key: 4}},
			[]uint32{4},
			[]ir.TimeGroup{{Channels: []uint32{3, 4}}},
			[]channels.Group{{Channels: []uint32{4}}},
		),
	)
})

var _ = Describe("Group time", func() {
	var (
		data = func(key uint32, fr telem.Frame[uint32]) telem.Series {
			GinkgoHelper()
			Expect(fr.Get(key).Series).To(HaveLen(1))
			return fr.Get(key).Series[0]
		}
		writeIndex = func(s *channels.ProgramState, key uint32, ts telem.TimeStamp) {
			GinkgoHelper()
			rt, _ := openHost(s)
			rt.CallVoid(
				context.Background(),
				channels.Name,
				"write_i64",
				stltest.U32(key),
				stltest.I64(int64(ts)),
			)
		}
		supplied = flushNow - 5*telem.SecondTS
	)

	It("Should flush the time of one output under its index", func() {
		s := newState([]channels.Digest{
			{Key: 1, DataType: telem.Float32T, Index: 2},
			{Key: 2, DataType: telem.TimestampT, Index: 2},
		})
		writeValue(s, 1, telem.NewSeriesV[float32](1))
		fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
		Expect(fr.KeysSlice()).To(Equal([]uint32{1, 2}))
		Expect(data(2, fr)).To(MatchSeriesDataV(flushNow))
	})

	It("Should flush one time for two outputs on one index", func() {
		s := newState([]channels.Digest{
			{Key: 1, DataType: telem.Float32T, Index: 2},
			{Key: 3, DataType: telem.Float32T, Index: 2},
			{Key: 2, DataType: telem.TimestampT, Index: 2},
		})
		writeValue(s, 1, telem.NewSeriesV[float32](1))
		writeValue(s, 3, telem.NewSeriesV[float32](2))
		fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
		Expect(fr.KeysSlice()).To(Equal([]uint32{1, 3, 2}))
		Expect(data(2, fr)).To(MatchSeriesDataV(flushNow))
	})

	It("Should flush a time for each of two indexes", func() {
		s := newState([]channels.Digest{
			{Key: 1, DataType: telem.Float32T, Index: 2},
			{Key: 3, DataType: telem.Float32T, Index: 4},
			{Key: 2, DataType: telem.TimestampT, Index: 2},
			{Key: 4, DataType: telem.TimestampT, Index: 4},
		})
		writeChannel(
			s,
			1,
			telem.NewSeriesV[float32](1),
			telem.NewSeriesV(supplied),
		)
		writeValue(s, 3, telem.NewSeriesV[float32](2))
		fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
		Expect(data(2, fr)).To(MatchSeriesDataV(supplied))
		Expect(data(4, fr)).To(MatchSeriesDataV(flushNow))
	})

	It("Should write an index by name as a channel when no output is on it", func() {
		s := newState([]channels.Digest{{Key: 2, DataType: telem.TimestampT, Index: 2}})
		writeIndex(s, 2, supplied)
		fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
		Expect(fr.KeysSlice()).To(Equal([]uint32{2}))
		Expect(data(2, fr)).To(MatchSeriesDataV(supplied))
	})

	It("Should give the time that names an index to the output on it", func() {
		s := newState([]channels.Digest{
			{Key: 1, DataType: telem.Float32T, Index: 2},
			{Key: 2, DataType: telem.TimestampT, Index: 2},
		})
		writeIndex(s, 2, supplied)
		writeValue(s, 1, telem.NewSeriesV[float32](1))
		fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
		Expect(fr.KeysSlice()).To(Equal([]uint32{1, 2}))
		Expect(data(2, fr)).To(MatchSeriesDataV(supplied))
	})

	It("Should flush only the time when a cycle writes only the index", func() {
		s := newState([]channels.Digest{
			{Key: 1, DataType: telem.Float32T, Index: 2},
			{Key: 2, DataType: telem.TimestampT, Index: 2},
		})
		writeIndex(s, 2, supplied)
		fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
		Expect(fr.KeysSlice()).To(Equal([]uint32{2}))
		Expect(data(2, fr)).To(MatchSeriesDataV(supplied))
	})

	It("Should flush the time of a virtual output with an index", func() {
		s := newState([]channels.Digest{
			{Key: 1, DataType: telem.Float32T, Index: 2},
			{Key: 3, DataType: telem.Float32T, Index: 2, Virtual: true},
			{Key: 2, DataType: telem.TimestampT, Index: 2},
		})
		writeValue(s, 3, telem.NewSeriesV[float32](2))
		fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
		Expect(fr.KeysSlice()).To(Equal([]uint32{3, 2}))
		Expect(data(2, fr)).To(MatchSeriesDataV(flushNow))
	})

	It("Should flush no time for a virtual output with no index", func() {
		s := newState([]channels.Digest{
			{Key: 1, DataType: telem.Float32T, Index: 2},
			{Key: 3, DataType: telem.Float32T, Virtual: true},
			{Key: 2, DataType: telem.TimestampT, Index: 2},
		})
		writeValue(s, 1, telem.NewSeriesV[float32](1))
		writeValue(s, 3, telem.NewSeriesV[float32](2))
		fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
		Expect(fr.KeysSlice()).To(Equal([]uint32{1, 3, 2}))
		Expect(data(2, fr)).To(MatchSeriesDataV(flushNow))
	})

	It(
		"Should flush the own time of each output with no index under its clock",
		func() {
			digests := []channels.Digest{
				{Key: 3, DataType: telem.Float32T},
				{Key: 4, DataType: telem.Float32T},
			}
			s := channels.NewProgramState(digests, []channels.Group{
				{Channels: []uint32{3}, Clock: 8},
				{Channels: []uint32{4}, Clock: 9},
			})
			writeChannel(
				s,
				3,
				telem.NewSeriesV[float32](1),
				telem.NewSeriesV(supplied),
			)
			writeValue(s, 4, telem.NewSeriesV[float32](2, 3))
			fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(fr.KeysSlice()).To(Equal([]uint32{3, 4, 8, 9}))
			Expect(data(8, fr)).To(MatchSeriesDataV(supplied))
			Expect(data(9, fr)).To(MatchSeriesDataV(flushNow, flushNow+1))
		},
	)

	It(
		"Should flush time only for the output with no index whose clock it sets",
		func() {
			s := newState([]channels.Digest{
				{Key: 3, DataType: telem.Float32T},
				{Key: 4, DataType: telem.Float32T},
			})
			s.SetClock(4, 9)
			writeValue(s, 3, telem.NewSeriesV[float32](1))
			writeValue(s, 4, telem.NewSeriesV[float32](2))
			fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(fr.KeysSlice()).To(Equal([]uint32{3, 4, 9}))
			Expect(data(9, fr).Len()).To(Equal(int64(1)))
		},
	)

	It("Should add the time of one port once for the outputs of a group", func() {
		digests := []channels.Digest{
			{Key: 3, DataType: telem.Float32T},
			{Key: 4, DataType: telem.Float32T},
		}
		s := channels.NewProgramState(digests, []channels.Group{
			{Channels: []uint32{3, 4}, Clock: 8},
		})
		time := telem.NewSeriesV(supplied, supplied+1)
		writeChannel(s, 3, telem.NewSeriesV[float32](1, 2), time)
		writeChannel(s, 4, telem.NewSeriesV[float32](1, 2), time)
		fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
		Expect(fr.KeysSlice()).To(Equal([]uint32{3, 4, 8}))
		Expect(data(8, fr)).To(MatchSeriesDataV(supplied, supplied+1))
	})

	It("Should flush no time for a group with no clock", func() {
		s := newState([]channels.Digest{{Key: 3, DataType: telem.Float32T}})
		writeValue(s, 3, telem.NewSeriesV[float32](1))
		fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
		Expect(fr.KeysSlice()).To(Equal([]uint32{3}))
	})

	Describe("SetClock", func() {
		It(
			"Should flush the time of a group with no clock under the clock set",
			func() {
				s := newState([]channels.Digest{{Key: 3, DataType: telem.Float32T}})
				s.SetClock(3, 8)
				writeValue(s, 3, telem.NewSeriesV[float32](1))
				fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
				Expect(fr.KeysSlice()).To(Equal([]uint32{3, 8}))
				Expect(data(8, fr)).To(MatchSeriesDataV(flushNow))
			},
		)

		It("Should flush the time under each clock set, in turn", func() {
			s := newState([]channels.Digest{
				{Key: 1, DataType: telem.Float32T, Index: 2},
				{Key: 2, DataType: telem.TimestampT, Index: 2},
			})
			s.SetClock(1, 8)
			writeValue(s, 1, telem.NewSeriesV[float32](1))
			fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(fr.KeysSlice()).To(Equal([]uint32{1, 8}))
			s.SetClock(1, 9)
			writeValue(s, 1, telem.NewSeriesV[float32](2))
			fr, _, _ = s.Flush(telem.Frame[uint32]{}, flushNow+telem.SecondTS)
			Expect(fr.KeysSlice()).To(Equal([]uint32{1, 9}))
			Expect(data(9, fr)).To(MatchSeriesDataV(flushNow + telem.SecondTS))
		})

		It("Should flush no time after the clock is set to zero", func() {
			s := newState([]channels.Digest{
				{Key: 1, DataType: telem.Float32T, Index: 2},
				{Key: 2, DataType: telem.TimestampT, Index: 2},
			})
			s.SetClock(1, 0)
			writeValue(s, 1, telem.NewSeriesV[float32](1))
			fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(fr.KeysSlice()).To(Equal([]uint32{1}))
		})

		It("Should change nothing for an output in no group", func() {
			s := newState(
				[]channels.Digest{{Key: 3, DataType: telem.Float32T, Virtual: true}},
			)
			s.SetClock(3, 8)
			writeValue(s, 3, telem.NewSeriesV[float32](1))
			fr, _, _ := s.Flush(telem.Frame[uint32]{}, flushNow)
			Expect(fr.KeysSlice()).To(Equal([]uint32{3}))
		})
	})
})

var _ = Describe("Reads by clock", func() {
	var (
		progState    *rnode.ProgramState
		channelState *channels.ProgramState
		host         rnode.Factory
		st           = telem.NewAlignment
	)
	BeforeEach(func(ctx SpecContext) {
		g := graph.Graph{
			Nodes: []graph.Node{{Key: "s0"}, {Key: "s1"}},
			Inputs: map[string]msgpack.EncodedJSON{
				"s0": {"type": "on"},
				"s1": {"type": "on"},
			},
			Functions: []ir.Function{{
				Key: "on",
				Outputs: types.Params{
					{Name: ir.DefaultOutputParam, Type: types.F32()},
				},
			}},
		}
		inter, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
		Expect(diagnostics).To(HaveNoDiagnostics())
		channelState = newState([]channels.Digest{
			{Key: 10, DataType: telem.Float32T, Index: 99},
			{Key: 12, DataType: telem.Float32T, Index: 99},
			{Key: 30, DataType: telem.Float32T, Index: 31},
			{Key: 99, DataType: telem.TimestampT, Index: 99},
			{Key: 31, DataType: telem.TimestampT, Index: 31},
		})
		progState = MustSucceed(rnode.New(inter))
		host = MustSucceed(channels.NewHost(ctx, nil, channelState, nil))
	})
	source := func(nodeKey string, key uint32, t types.Type) rnode.Node {
		GinkgoHelper()
		return MustSucceed(host.Create(rnode.Config{
			Node: ir.Node{
				Type:    "on",
				Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: t}},
				Inputs: types.Params{
					{Name: "channel", Type: types.U32(), Value: key},
				},
			},
			State: progState.Node(nodeKey),
		}))
	}
	// series returns s at alignment a on clock.
	series := func(s telem.Series, a telem.Alignment, clock uint32) telem.Series {
		s.Alignment, s.Clock = a, clock
		return s
	}
	values := func(a telem.Alignment, clock uint32, v ...float32) telem.Series {
		return series(telem.NewSeriesV(v...), a, clock)
	}
	stamps := func(a telem.Alignment, clock uint32, ts ...telem.TimeStamp) telem.Series {
		return series(telem.NewSeriesV(ts...), a, clock)
	}
	ingest := func(keys []uint32, s ...telem.Series) {
		channelState.Ingest(telem.MultiFrame(keys, s))
	}
	fires := func(ctx SpecContext, src rnode.Node) bool {
		f := false
		src.Next(rnode.Context{
			Context:       ctx,
			ReserveStamps: stltest.ReserveStamps(0),
			MarkChanged:   func(int) { f = true },
		})
		return f
	}
	expectFire := func(
		ctx SpecContext,
		src rnode.Node,
		nodeKey string,
		v []float32,
		ts ...telem.TimeStamp,
	) {
		GinkgoHelper()
		Expect(fires(ctx, src)).To(BeTrue(), "%v must fire", v)
		Expect(*progState.Node(nodeKey).Output(0)).To(MatchSeriesDataV(v...))
		Expect(*progState.Node(nodeKey).OutputTime(0)).To(MatchSeriesDataV(ts...))
	}

	It(
		"Should pair a series with the time of the same bounds before a time that "+
			"holds it",
		func(ctx SpecContext) {
			s0 := source("s0", 10, types.F32())
			ingest([]uint32{99}, stamps(st(5, 0), 99, 100, 200, 300))
			ingest(
				[]uint32{99, 10},
				stamps(st(5, 0), 99, 300),
				values(st(5, 0), 99, 2),
			)
			expectFire(ctx, s0, "s0", []float32{2}, 300)
		},
	)

	It(
		"Should pair two channels with the time of their one clock",
		func(ctx SpecContext) {
			s0, s1 := source("s0", 10, types.F32()), source("s1", 12, types.F32())
			ingest(
				[]uint32{99, 10, 12},
				stamps(st(5, 0), 99, 100, 200),
				values(st(5, 0), 99, 1, 2),
				values(st(5, 0), 99, 3, 4),
			)
			expectFire(ctx, s0, "s0", []float32{1, 2}, 100, 200)
			expectFire(ctx, s1, "s1", []float32{3, 4}, 100, 200)
		},
	)

	It(
		"Should not pair across two clocks of one frame with the same alignment",
		func(ctx SpecContext) {
			s0, s1 := source("s0", 10, types.F32()), source("s1", 30, types.F32())
			ingest(
				[]uint32{31, 99, 10, 30},
				stamps(st(5, 0), 31, 500),
				stamps(st(5, 0), 99, 100),
				values(st(5, 0), 99, 1),
				values(st(5, 0), 31, 3),
			)
			expectFire(ctx, s0, "s0", []float32{1}, 100)
			expectFire(ctx, s1, "s1", []float32{3}, 500)
		},
	)

	It(
		"Should pair data with the time series that holds it when the two split at "+
			"other places",
		func(ctx SpecContext) {
			s0 := source("s0", 10, types.F32())
			ingest(
				[]uint32{99, 10},
				stamps(st(5, 0), 99, 100, 200, 300),
				values(st(5, 0), 99, 1),
			)
			expectFire(ctx, s0, "s0", []float32{1}, 100)
			channelState.ClearReads()
			ingest(
				[]uint32{10, 99, 10},
				values(st(5, 1), 99, 2, 3),
				stamps(st(5, 3), 99, 400, 500),
				values(st(5, 3), 99, 4, 5),
			)
			expectFire(ctx, s0, "s0", []float32{2, 3}, 200, 300)
			expectFire(ctx, s0, "s0", []float32{4, 5}, 400, 500)
		},
	)

	It(
		"Should start the mark again on each change of clock, from A to B and back to A",
		func(ctx SpecContext) {
			s0 := source("s0", 10, types.F32())
			ingest(
				[]uint32{99, 10},
				stamps(st(5, 10), 99, 100),
				values(st(5, 10), 99, 1),
			)
			expectFire(ctx, s0, "s0", []float32{1}, 100)
			channelState.ClearReads()
			ingest(
				[]uint32{31, 10},
				stamps(st(5, 0), 31, 200),
				values(st(5, 0), 31, 2),
			)
			expectFire(ctx, s0, "s0", []float32{2}, 200)
			channelState.ClearReads()
			ingest(
				[]uint32{99, 10},
				stamps(st(5, 0), 99, 300),
				values(st(5, 0), 99, 3),
			)
			expectFire(ctx, s0, "s0", []float32{3}, 300)
			channelState.ClearReads()
			ingest(
				[]uint32{99, 10},
				stamps(st(5, 0), 99, 300),
				values(st(5, 0), 99, 3),
			)
			Expect(fires(ctx, s0)).To(BeFalse(), "the mark holds inside one clock")
		},
	)

	It(
		"Should go on to the next series when a series has no time",
		func(ctx SpecContext) {
			s0 := source("s0", 10, types.F32())
			ingest([]uint32{10}, values(st(5, 0), 99, 1))
			ingest(
				[]uint32{99, 10},
				stamps(st(5, 1), 99, 200),
				values(st(5, 1), 99, 2),
			)
			expectFire(ctx, s0, "s0", []float32{2}, 200)
			Expect(fires(ctx, s0)).To(BeFalse())
		},
	)

	It(
		"Should keep the mark through a series of another clock that has no time",
		func(ctx SpecContext) {
			s0 := source("s0", 10, types.F32())
			ingest(
				[]uint32{99, 10},
				stamps(st(5, 0), 99, 100, 200),
				values(st(5, 0), 99, 1, 2),
			)
			expectFire(ctx, s0, "s0", []float32{1, 2}, 100, 200)
			channelState.ClearReads()
			ingest([]uint32{10}, values(st(5, 0), 31, 3))
			ingest(
				[]uint32{99, 10},
				stamps(st(5, 0), 99, 100),
				values(st(5, 0), 99, 1),
			)
			Expect(fires(ctx, s0)).To(BeFalse(), "the series is behind the mark")
		},
	)

	It("Should keep the time of a kept series after a clear", func(ctx SpecContext) {
		s0 := source("s0", 10, types.F32())
		ingest(
			[]uint32{99, 10},
			stamps(st(5, 0), 99, 100, 200),
			values(st(5, 0), 99, 1, 2),
		)
		ingest(
			[]uint32{99, 12},
			stamps(st(5, 2), 99, 300),
			values(st(5, 2), 99, 3),
		)
		channelState.ClearReads()
		expectFire(ctx, s0, "s0", []float32{1, 2}, 100, 200)
	})

	It(
		"Should drop each older time series that holds no kept series while a "+
			"channel on the clock is quiet",
		func(ctx SpecContext) {
			s0 := source("s0", 10, types.F32())
			ingest(
				[]uint32{99, 10},
				stamps(st(5, 0), 99, 100),
				values(st(5, 0), 99, 1),
			)
			expectFire(ctx, s0, "s0", []float32{1}, 100)
			channelState.ClearReads()
			ingest([]uint32{99}, stamps(st(5, 1), 99, 200))
			channelState.ClearReads()
			ingest([]uint32{99}, stamps(st(5, 2), 99, 300))
			channelState.ClearReads()
			ingest([]uint32{10}, values(st(5, 1), 99, 2))
			ingest([]uint32{10}, values(st(5, 2), 99, 3))
			expectFire(ctx, s0, "s0", []float32{3}, 300)
		},
	)

	It("Should read an index by name with its own samples", func(ctx SpecContext) {
		s0 := source("s0", 99, types.TimeStamp())
		ingest(
			[]uint32{99, 10},
			stamps(st(5, 0), 99, 100, 200),
			values(st(5, 0), 99, 1, 2),
		)
		Expect(fires(ctx, s0)).To(BeTrue())
		Expect(*progState.Node("s0").Output(0)).
			To(MatchSeriesDataV[telem.TimeStamp](100, 200))
		Expect(*progState.Node("s0").OutputTime(0)).
			To(MatchSeriesDataV[telem.TimeStamp](100, 200))
	})
})
