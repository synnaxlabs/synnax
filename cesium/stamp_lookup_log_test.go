// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"context"
	"strconv"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap/zapcore"
)

// ownStamps returns the second of the stamp at the alignment of each value of data in
// fr, a frame of index and data.
func ownStamps(fr cesium.Frame, index, data cesium.ChannelKey) map[int32]int64 {
	GinkgoHelper()
	stamps := make(map[telem.Alignment]telem.TimeStamp)
	for _, s := range fr.Get(index).Series {
		for i := range int(s.Len()) {
			stamps[s.Alignment.AddSamples(uint32(i))] = s.ValueAt[telem.TimeStamp](i)
		}
	}
	out := make(map[int32]int64)
	for _, s := range fr.Get(data).Series {
		for i := range int(s.Len()) {
			value, a := s.ValueAt[int32](i), s.Alignment.AddSamples(uint32(i))
			Expect(stamps).To(HaveKey(a))
			Expect(out).ToNot(HaveKey(value))
			out[value] = int64(stamps[a] / telem.SecondTS)
		}
	}
	return out
}

var _ = Describe("Stamps of a read on the pointer log", func() {
	const index, data cesium.ChannelKey = 1, 2

	// openKeys opens a converted DB of the old keys. It holds the check pass until a
	// call of check, which waits for its end.
	openKeys := func(
		ctx SpecContext,
		keys ...oldlayout.Key,
	) (db *cesium.DB, check func()) {
		GinkgoHelper()
		disk := xfs.NewMem()
		Expect(oldlayout.Write(disk, keys...)).To(Succeed())
		gate := newOpGateFS(disk)
		ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
		db, _ = startPass(
			ctx,
			gate,
			func() { gate.arm("read", ".domain") },
			cesium.WithInstrumentation(ins),
		)
		Eventually(gate.waiting).Should(Receive())
		return db, func() {
			GinkgoHelper()
			close(gate.release)
			Eventually(counted(logs, roundDone)).Should(Equal(1))
		}
	}
	// openFallen opens a converted DB whose index holds stamps in the pointers of
	// clock, and whose data channel holds the values from 1 in the pointers of values.
	openFallen := func(
		ctx SpecContext,
		stamps []int64,
		clock, values [][2]int,
	) (db *cesium.DB, check func()) {
		GinkgoHelper()
		return openKeys(
			ctx,
			fallenKey(index, index, stamps, clock...),
			fallenKey(data, index, stamps, values...),
		)
	}

	DescribeTable("Should give each value of a converted clock that fell back its own "+
		"stamp, before and after the check pass",
		func(
			ctx SpecContext,
			stamps []int64,
			clock, values [][2]int,
			kept map[int32]int64,
		) {
			db, check := openFallen(ctx, stamps, clock, values)
			read := func() map[int32]int64 {
				GinkgoHelper()
				fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, index, data))
				return ownStamps(fr, index, data)
			}
			stored := make(map[int32]int64, len(stamps))
			for i, s := range stamps {
				stored[int32(i+1)] = s
			}
			Expect(read()).To(Equal(stored))
			check()
			Expect(read()).To(Equal(kept))
		},
		Entry("in the sample before a pointer of the values",
			[]int64{1, 3, 2, 4},
			[][2]int{{0, 4}},
			[][2]int{{0, 3}, {3, 4}},
			map[int32]int64{1: 1, 2: 3, 4: 4},
		),
		Entry("in the sample after the start of a pointer of the values",
			[]int64{10, 20, 16, 25},
			[][2]int{{0, 4}},
			[][2]int{{0, 1}, {1, 4}},
			map[int32]int64{1: 10, 2: 20, 4: 25},
		),
		Entry("in the second of two pointers of the clock",
			[]int64{1, 2, 10, 13, 12, 14},
			[][2]int{{0, 2}, {2, 6}},
			[][2]int{{0, 2}, {2, 5}, {5, 6}},
			map[int32]int64{1: 1, 2: 2, 3: 10, 4: 13, 6: 14},
		),
	)

	It("Should take no value of a pointer whose first stamp is after the read", func(
		ctx SpecContext,
	) {
		// A search of this clock for 7 finds the last stamp, since 1 is below it.
		db, check := openFallen(
			ctx,
			[]int64{2, 4, 6, 8, 1, 12},
			[][2]int{{0, 6}},
			[][2]int{{0, 3}, {3, 6}},
		)
		fr := MustSucceed(
			db.Read(ctx, (3 * telem.SecondTS).Range(7*telem.SecondTS), data),
		)
		Expect(fr.Get(data).Series).To(HaveLen(1))
		Expect(SeriesAt(fr, 0)).To(MatchSeriesDataV[int32](2, 3))
		check()
	})

	DescribeTable("Should give a read that starts or ends inside a group of repeated "+
		"stamps the whole group, before and after the check pass",
		func(ctx SpecContext, tr telem.TimeRange, want map[int32]int64) {
			db, check := openFallen(
				ctx,
				[]int64{1, 2, 3, 3, 3, 6, 7},
				[][2]int{{0, 7}},
				[][2]int{{0, 7}},
			)
			read := func() map[int32]int64 {
				GinkgoHelper()
				fr := MustSucceed(db.Read(ctx, tr, index, data))
				return ownStamps(fr, index, data)
			}
			Expect(read()).To(Equal(want))
			check()
			Expect(read()).To(Equal(want))
		},
		Entry("in a read of the stamp of the group",
			(3*telem.SecondTS).Range(4*telem.SecondTS),
			map[int32]int64{3: 3, 4: 3, 5: 3},
		),
		Entry("in a read that ends 1 ns after the group",
			(2*telem.SecondTS).Range(3*telem.SecondTS+1),
			map[int32]int64{2: 2, 3: 3, 4: 3, 5: 3},
		),
		Entry("in a read that ends after the group",
			(3*telem.SecondTS).Range(7*telem.SecondTS),
			map[int32]int64{3: 3, 4: 3, 5: 3, 6: 6},
		),
		Entry("in a read that ends at the group",
			(2*telem.SecondTS).Range(3*telem.SecondTS),
			map[int32]int64{2: 2},
		),
	)

	DescribeTable("Should give no more strings of a converted pointer than it stores, "+
		"each at its own stamp",
		func(ctx SpecContext, tr telem.TimeRange, want ...string) {
			const text cesium.ChannelKey = 3
			// The pointer has two stamps and three strings.
			stored := telem.NewSeriesV("a", "b", "cc").Data
			db, check := openKeys(
				ctx,
				fallenKey(index, index, []int64{5, 6}, [2]int{0, 2}),
				oldlayout.Key{
					Channel: oldlayout.Channel{
						Name:     "text",
						DataType: telem.StringT,
						Key:      text,
						Index:    index,
						Version:  3,
					},
					Counter: 1,
					Files:   map[uint16][]byte{1: stored},
					Pointers: []oldlayout.Pointer{{
						TimeRange: (5 * telem.SecondTS).Range(6*telem.SecondTS + 1),
						File:      1,
						Size:      uint32(len(stored)),
					}},
				},
			)
			fr := MustSucceed(db.Read(ctx, tr, index, text))
			Expect(fr.Get(text).Series).To(HaveLen(1))
			Expect(fr.Get(index).Series).To(HaveLen(1))
			stamps, values := fr.Get(index).Series[0], fr.Get(text).Series[0]
			Expect(values).To(MatchSeriesDataV(want...))
			Expect(values.Alignment).To(Equal(stamps.Alignment))
			Expect(values.Len()).To(Equal(stamps.Len()))
			check()
		},
		Entry("in a whole read", telem.TimeRangeMax, "a", "b"),
		Entry("in a read of the first stamp",
			telem.TimeStamp(0).Range(6*telem.SecondTS),
			"a",
		),
		Entry("in a read of the last stamp",
			(6*telem.SecondTS).Range(20*telem.SecondTS),
			"b",
		),
	)

	It(
		"Should search the clock for the bounds of a read, and for no pointer "+
			"inside them",
		func(ctx SpecContext) {
			const (
				samples  = 1_024
				pointers = 4
				// The most stamps that a search of the clock reads.
				search = 11
			)
			reads := &atomic.Int64{}
			db := mustOpenDBOnFS(ctx, countFS{
				FS:      xfs.NewMem(),
				counted: strconv.Itoa(int(index)),
				reads:   reads,
			})
			write := func(key cesium.ChannelKey, start int, s telem.Series) {
				GinkgoHelper()
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{key},
					Clock:    index,
					Types:    testutil.Types(withIndex(index, data, telem.Int32T)...),
					Start:    telem.TimeStamp(start) * telem.SecondTS,
				}))
				MustSucceed2(w.Write(ctx, telem.UnaryFrame(key, s), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
			}
			stamps := make([]telem.TimeStamp, samples)
			for i := range stamps {
				stamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
			}
			write(index, 1, telem.NewSeries(stamps))
			// Each pointer of data starts inside the one pointer of the clock, with a
			// gap before the next.
			for p := range pointers {
				write(data, 101+200*p, telem.NewSeries(make([]int32, 100)))
			}
			count := func(ctx context.Context, tr telem.TimeRange, want int64) int64 {
				GinkgoHelper()
				reads.Store(0)
				fr := MustSucceed(db.Read(ctx, tr, data))
				Expect(fr.Get(data).Len()).To(Equal(want))
				Expect(fr.Get(data).Series).To(HaveLen(pointers))
				return reads.Load()
			}
			// A read searches for the end of each of its chunks, and here it has one.
			Expect(count(ctx, telem.TimeRangeMax, 400)).To(BeNumerically("<=", search))
			Expect(count(
				ctx,
				(151 * telem.SecondTS).Range(751*telem.SecondTS),
				300,
			)).To(BeNumerically("<=", 3*search))
		},
	)
})
