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
	"slices"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

// Each way that a channel gets segments on a second clock while a read is open. A step
// of the read shows the channel and the other channels on that clock at one state.
var _ = Describe("A read of a channel that gets a second clock", func() {
	var (
		db              *cesium.DB
		gate            *readGateFS
		data, beside    cesium.ChannelKey
		types           map[cesium.ChannelKey]telem.DataType
		index, newClock cesium.ChannelKey
	)
	openDB := func(ctx context.Context, chunkSize int64) {
		GinkgoHelper()
		gate = newReadGateFS(xfs.NewMem())
		db = mustOpenDBOnFS(
			ctx,
			gate,
			cesium.WithChunkSize(chunkSize),
			cesium.WithClockKeys((&clockLease{}).take),
		)
		data, beside, index = GenerateChannelKey(), GenerateChannelKey(),
			GenerateChannelKey()
		db.SetRecordedClocks([]cesium.ChannelKey{index})
		// The second clock that storage leases in a spec.
		newClock = firstLeased + 1
		types = map[cesium.ChannelKey]telem.DataType{
			data:   telem.Int64T,
			beside: telem.Int64T,
			index:  telem.TimestampT,
		}
	}
	BeforeEach(func(ctx SpecContext) { openDB(ctx, 2) })
	openCfg := func(
		ctx context.Context,
		start telem.TimeStamp,
		cfg cesium.WriterConfig,
	) *cesium.Writer {
		GinkgoHelper()
		cfg.Types, cfg.Start, cfg.Inheriting = types, start*telem.SecondTS, true
		return DeferCloseContext(MustSucceed(db.OpenWriter(ctx, cfg)))
	}
	open := func(
		ctx context.Context,
		start telem.TimeStamp,
		g cesium.Group,
	) *cesium.Writer {
		GinkgoHelper()
		return openCfg(ctx, start, cesium.WriterConfig{Groups: []cesium.Group{g}})
	}
	// openOn opens a writer of clock and keys.
	openOn := func(
		ctx context.Context,
		start telem.TimeStamp,
		clock cesium.ChannelKey,
		keys ...cesium.ChannelKey,
	) *cesium.Writer {
		GinkgoHelper()
		return openCfg(ctx, start, cesium.WriterConfig{
			Clock:    clock,
			Channels: slices.Concat([]cesium.ChannelKey{clock}, keys),
		})
	}
	// commit commits a sample of each of keys at each of stamps under the clock of w,
	// or under no clock when w has TimeOf. Each value is its second.
	commit := func(
		ctx context.Context,
		w *cesium.Writer,
		clock cesium.ChannelKey,
		stamps []telem.TimeStamp,
		keys ...cesium.ChannelKey,
	) {
		GinkgoHelper()
		values := make([]int64, len(stamps))
		for i, at := range stamps {
			values[i] = int64(at)
		}
		series := slices.Repeat([]telem.Series{telem.NewSeries(values)}, len(keys))
		if clock != 0 {
			keys = slices.Concat([]cesium.ChannelKey{clock}, keys)
			series = slices.Insert(series, 0, telem.NewSeriesSecondsTSV(stamps...))
		}
		mustWrite(ctx, w, telem.MultiFrame(keys, series))
		mustCommit(ctx, w)
	}
	at := func(stamps ...telem.TimeStamp) []telem.TimeStamp { return stamps }

	// arrange opens a read of data and of another channel on its second clock, and
	// moves data to that clock with a commit at 30 and 31 seconds. It returns the read,
	// the other channel, and a commit of both channels at 32 and 33 seconds. The step
	// reads the other channel first, so the commit comes between its two channels.
	DescribeTable(
		"Should give the channel and another on its new clock one state in a step",
		func(ctx SpecContext, arrange func(ctx context.Context) (
			iter *cesium.Iterator,
			other cesium.ChannelKey,
			more func(),
		),
		) {
			// The step must hold every sample of its state in one chunk.
			openDB(ctx, 100)
			iter, other, more := arrange(ctx)
			Expect(iter.SeekGE(ctx, 30*telem.SecondTS)).To(BeTrue())
			gate.arm(strconv.FormatUint(uint64(other), 10) + "/")
			moved := make(chan bool, 1)
			go func() {
				defer GinkgoRecover()
				moved <- iter.Next(ctx, cesium.AutoSpan)
			}()
			Eventually(gate.g.entered).Should(BeClosed())
			more()
			close(gate.g.release)
			Eventually(moved).Should(Receive(BeTrue()))
			fr := iter.Value()
			Expect(fr.Get(data).Len()).To(BeEquivalentTo(2))
			Expect(fr.Get(other).Len()).To(Equal(fr.Get(data).Len()))
		},
		Entry("when a writer takes its times from a channel on another index", func(
			ctx context.Context,
		) (*cesium.Iterator, cesium.ChannelKey, func()) {
			first := open(ctx, 10, cesium.Group{Keys: []cesium.ChannelKey{data}})
			commit(ctx, first, first.Clocks()[0], at(10, 11), data)
			Expect(first.Close(ctx)).To(Succeed())
			iter := readOf(db, index, data)
			source := openOn(ctx, 30, index, beside)
			commit(ctx, source, index, at(30, 31), beside)
			w := open(ctx, 30, cesium.Group{
				Keys:   []cesium.ChannelKey{data},
				TimeOf: beside,
				SyncClock: func(ctx context.Context) error {
					return source.SyncClock(ctx, index)
				},
			})
			commit(ctx, w, 0, at(30, 31), data)
			return iter, index, func() {
				commit(ctx, source, index, at(32, 33), beside)
				commit(ctx, w, 0, at(32, 33), data)
			}
		}),
		Entry("when a writer on another picked clock takes it over", func(
			ctx context.Context,
		) (*cesium.Iterator, cesium.ChannelKey, func()) {
			from := open(ctx, 10, cesium.Group{Keys: []cesium.ChannelKey{data}})
			commit(ctx, from, from.Clocks()[0], at(10, 11), data)
			iter := readOf(db, beside, data)
			keys := []cesium.ChannelKey{data, beside}
			to := open(ctx, 30, cesium.Group{Keys: keys})
			clock := to.Clocks()[0]
			Expect(clock).To(Equal(newClock))
			Expect(db.Takeover(ctx, from, to, data)).To(Succeed())
			commit(ctx, to, clock, at(30, 31), keys...)
			return iter, beside, func() {
				commit(ctx, to, clock, at(32, 33), keys...)
			}
		}),
		Entry("when a pause of an adaptive group moves it", func(
			ctx context.Context,
		) (*cesium.Iterator, cesium.ChannelKey, func()) {
			keys := []cesium.ChannelKey{data, beside}
			w := open(ctx, 1, cesium.Group{Keys: keys, Adaptive: true})
			clock := w.Clocks()[0]
			// Frames of both keys and of beside alone, a tenth of a second apart, so
			// the 64th pause ends before 30 seconds.
			next := telem.SecondTS
			step := func(keys ...cesium.ChannelKey) {
				GinkgoHelper()
				series := slices.Insert(
					slices.Repeat(
						[]telem.Series{telem.NewSeriesV(int64(next))},
						len(keys),
					),
					0,
					telem.NewSeriesV(next),
				)
				next += 100 * telem.MillisecondTS
				mustWrite(ctx, w, telem.MultiFrame(
					slices.Concat([]cesium.ChannelKey{clock}, keys),
					series,
				))
			}
			step(keys...)
			mustCommit(ctx, w)
			iter := readOf(db, newClock, data)
			for range 64 {
				step(beside)
				mustCommit(ctx, w)
				step(keys...)
			}
			mustCommit(ctx, w)
			Expect(next).To(BeNumerically("<", 30*telem.SecondTS))
			commit(ctx, w, clock, at(30, 31), keys...)
			return iter, newClock, func() {
				commit(ctx, w, clock, at(32, 33), keys...)
			}
		}),
	)

	// The delete cuts only the clock that the channel had at the open of the read. The
	// other channel is not on that clock.
	It(
		"Should give the channel and another on its new clock one state for the rest of a "+
			"call in which a delete takes stamps of its old clock",
		func(ctx SpecContext) {
			old := GenerateChannelKey()
			types[old] = telem.TimestampT
			db.SetRecordedClocks([]cesium.ChannelKey{index, old})
			store := func(start telem.TimeStamp, clock cesium.ChannelKey,
				stamps []telem.TimeStamp, keys ...cesium.ChannelKey,
			) {
				GinkgoHelper()
				w := openOn(ctx, start, clock, keys...)
				commit(ctx, w, clock, stamps, keys...)
				Expect(w.Close(ctx)).To(Succeed())
			}
			store(8, index, at(8, 9), beside)
			store(10, old, at(10, 11), data)
			iter := readOf(db, beside, data)
			store(20, index, at(20, 21, 22, 23), data, beside)
			Expect(iter.SeekGE(ctx, 10*telem.SecondTS)).To(BeTrue())
			got := make(map[cesium.ChannelKey][]int64)
			chunks := 0
			Expect(iter.NextChunks(ctx, 30*telem.Second, func(fr cesium.Frame) error {
				defer GinkgoRecover()
				for _, key := range []cesium.ChannelKey{data, beside} {
					for _, s := range fr.Get(key).Series {
						got[key] = append(got[key], s.Unmarshal[int64]()...)
					}
				}
				if chunks++; chunks > 1 {
					return nil
				}
				Expect(got[beside]).To(BeEmpty())
				Expect(db.DeleteTimeRange(
					ctx,
					[]cesium.ChannelKey{old, data},
					nil,
					(10 * telem.SecondTS).Range(12*telem.SecondTS),
				)).To(Succeed())
				store(24, index, at(24, 25), data, beside)
				return nil
			})).To(BeTrue())
			Expect(chunks).To(BeNumerically(">", 1))
			Expect(got[data]).To(Equal([]int64{10, 11, 20, 21, 22, 23}))
			Expect(got[beside]).To(Equal([]int64{20, 21, 22, 23}))
		},
	)

	It(
		"Should end a chunk on a clock that a channel got since the last chunk",
		func(ctx SpecContext) {
			other := GenerateChannelKey()
			types[other] = telem.TimestampT
			db.SetRecordedClocks([]cesium.ChannelKey{index, other})
			store := func(start telem.TimeStamp, clock cesium.ChannelKey,
				stamps ...telem.TimeStamp,
			) {
				GinkgoHelper()
				w := openOn(ctx, start, clock, data)
				commit(ctx, w, clock, stamps, data)
				Expect(w.Close(ctx)).To(Succeed())
			}
			store(10, index, 10, 11, 12)
			iter := readOf(db, data)
			Expect(iter.SeekGE(ctx, 10*telem.SecondTS)).To(BeTrue())
			var chunks [][]int64
			Expect(iter.NextChunks(ctx, 30*telem.Second, func(fr cesium.Frame) error {
				defer GinkgoRecover()
				chunk := lo.FlatMap(
					fr.Get(data).Series,
					func(s telem.Series, _ int) []int64 { return s.Unmarshal[int64]() },
				)
				if chunks = append(chunks, chunk); len(chunks) == 1 {
					store(20, other, 20, 21, 22, 23, 24, 25)
				}
				return nil
			})).To(BeTrue())
			Expect(slices.Concat(chunks...)).
				To(Equal([]int64{10, 11, 12, 20, 21, 22, 23, 24, 25}))
			for _, chunk := range chunks {
				Expect(len(chunk)).To(BeNumerically("<=", 2), "chunks %v", chunks)
			}
		},
	)
})

var _ = Describe("A chunk read of a channel whose new part does not read", func() {
	It("Should fail the channel alone when it also got a new clock", func(
		ctx SpecContext,
	) {
		disk := &unreadFS{FS: xfs.NewMem()}
		clock := timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
		watch, taken := watchHeads()
		db := mustOpenDBOnFS(
			ctx,
			disk,
			cesium.WithChunkSize(2),
			cesium.WithClock(clock),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithPartSize(telem.Byte),
			watch,
		)
		index, parted := GenerateChannelKey(), GenerateChannelKey()
		open := GenerateChannelKey()
		data, beside := GenerateChannelKey(), GenerateChannelKey()
		db.SetRecordedClocks([]cesium.ChannelKey{index, parted, open})
		store := func(start telem.TimeStamp, clock cesium.ChannelKey,
			seconds []int64, keys ...cesium.ChannelKey,
		) *cesium.Writer {
			GinkgoHelper()
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types: map[cesium.ChannelKey]telem.DataType{
					index: telem.TimestampT, parted: telem.TimestampT,
					open: telem.TimestampT,
					data: telem.Int64T, beside: telem.Int64T,
				},
				Clock:    clock,
				Channels: slices.Concat([]cesium.ChannelKey{clock}, keys),
				Start:    start * telem.SecondTS,
			}))
			stamps := make([]telem.TimeStamp, len(seconds))
			for i, second := range seconds {
				stamps[i] = telem.TimeStamp(second)
			}
			series := slices.Repeat([]telem.Series{telem.NewSeries(seconds)}, len(keys))
			mustWrite(ctx, w, telem.MultiFrame(
				slices.Concat([]cesium.ChannelKey{clock}, keys),
				slices.Insert(series, 0, telem.NewSeriesSecondsTSV(stamps...)),
			))
			mustCommit(ctx, w)
			return w
		}
		parts := func() []string {
			GinkgoHelper()
			var names []string
			for _, info := range MustSucceed(disk.List("")) {
				if strings.HasSuffix(info.Name(), ".part") {
					names = append(names, info.Name())
				}
			}
			return names
		}
		Expect(store(10, index, []int64{10, 11, 12, 13}, beside).Close(ctx)).
			To(Succeed())
		// The first chunks end before data starts, so they load its part and pass over
		// it.
		Expect(store(20, index, []int64{20, 21}, data).Close(ctx)).To(Succeed())
		switchTwice(clock, taken)
		iter := readOf(db, beside, data)
		Expect(iter.SeekGE(ctx, 10*telem.SecondTS)).To(BeTrue())
		got := make(map[cesium.ChannelKey][]int64)
		chunks := 0
		var held *cesium.Writer
		Expect(iter.NextChunks(ctx, 30*telem.Second, func(fr cesium.Frame) error {
			defer GinkgoRecover()
			for _, key := range []cesium.ChannelKey{beside, data} {
				for _, s := range fr.Get(key).Series {
					got[key] = append(got[key], s.Unmarshal[int64]()...)
				}
			}
			if chunks++; chunks > 1 {
				return nil
			}
			before := parts()
			Expect(store(30, parted, []int64{30, 31}, data).Close(ctx)).To(Succeed())
			// The state keeps the clock open in memory while held holds its segment.
			held = store(35, open, []int64{35, 36}, data)
			switchTwice(clock, taken)
			made := slices.DeleteFunc(parts(), func(name string) bool {
				return slices.Contains(before, name)
			})
			Expect(made).ToNot(BeEmpty())
			disk.fail(made[0])
			return nil
		})).To(BeTrue())
		Expect(chunks).To(BeNumerically(">", 1))
		Expect(got[beside]).To(Equal([]int64{10, 11, 12, 13}))
		Expect(got[data]).To(BeEmpty())
		Expect(iter.Error()).To(MatchError(errPartRead))
		Expect(iter.Close()).To(MatchError(errPartRead))
		disk.fail("")
		Expect(held.Close(ctx)).To(Succeed())
	})
})

// readOf opens a read of all samples of keys.
func readOf(db *cesium.DB, keys ...cesium.ChannelKey) *cesium.Iterator {
	GinkgoHelper()
	return DeferClose(MustSucceed(db.OpenIterator(cesium.IteratorConfig{
		Channels: keys,
		Bounds:   telem.TimeRangeMax,
	})))
}
