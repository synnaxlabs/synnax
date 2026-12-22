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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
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
	BeforeEach(func(ctx SpecContext) {
		gate = newReadGateFS(xfs.NewMem())
		db = mustOpenDBOnFS(
			ctx,
			gate,
			cesium.WithPointerLog(),
			cesium.WithChunkSize(2),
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
	})
	open := func(
		ctx context.Context,
		start telem.TimeStamp,
		g cesium.Group,
	) *cesium.Writer {
		GinkgoHelper()
		return DeferCloseContext(MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:      types,
			Groups:     []cesium.Group{g},
			Start:      start * telem.SecondTS,
			Inheriting: true,
		})))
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
	// the other
	// channel, the clock, and a commit of both channels at 32 and 33 seconds.
	DescribeTable(
		"Should give the channel and another on its new clock one state in a step",
		func(ctx SpecContext, arrange func(ctx context.Context) (
			iter *cesium.Iterator,
			other cesium.ChannelKey,
			clock cesium.ChannelKey,
			more func(),
		),
		) {
			iter, other, clock, more := arrange(ctx)
			Expect(iter.SeekGE(ctx, 30*telem.SecondTS)).To(BeTrue())
			gate.arm(strconv.FormatUint(uint64(clock), 10) + "/")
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
		) (*cesium.Iterator, cesium.ChannelKey, cesium.ChannelKey, func()) {
			first := open(ctx, 10, cesium.Group{Keys: []cesium.ChannelKey{data}})
			commit(ctx, first, first.Clocks()[0], at(10, 11), data)
			Expect(first.Close(ctx)).To(Succeed())
			iter := readOf(db, index, data)
			source := open(ctx, 30, cesium.Group{
				Index: index,
				Keys:  []cesium.ChannelKey{index, beside},
			})
			commit(ctx, source, index, at(30, 31), beside)
			w := open(ctx, 30, cesium.Group{
				Keys:   []cesium.ChannelKey{data},
				TimeOf: beside,
				SyncClock: func(ctx context.Context) error {
					return source.SyncClock(ctx, index)
				},
			})
			commit(ctx, w, 0, at(30, 31), data)
			return iter, index, index, func() {
				commit(ctx, source, index, at(32, 33), beside)
				commit(ctx, w, 0, at(32, 33), data)
			}
		}),
		Entry("when a writer on another picked clock takes it over", func(
			ctx context.Context,
		) (*cesium.Iterator, cesium.ChannelKey, cesium.ChannelKey, func()) {
			from := open(ctx, 10, cesium.Group{Keys: []cesium.ChannelKey{data}})
			commit(ctx, from, from.Clocks()[0], at(10, 11), data)
			iter := readOf(db, beside, data)
			keys := []cesium.ChannelKey{data, beside}
			to := open(ctx, 30, cesium.Group{Keys: keys})
			clock := to.Clocks()[0]
			Expect(clock).To(Equal(newClock))
			Expect(db.Takeover(ctx, from, to, data)).To(Succeed())
			commit(ctx, to, clock, at(30, 31), keys...)
			return iter, beside, clock, func() {
				commit(ctx, to, clock, at(32, 33), keys...)
			}
		}),
		Entry("when a pause of an adaptive group moves it", func(
			ctx context.Context,
		) (*cesium.Iterator, cesium.ChannelKey, cesium.ChannelKey, func()) {
			keys := []cesium.ChannelKey{data, beside}
			w := open(ctx, 1, cesium.Group{Keys: keys, Adaptive: true})
			clock := w.Clocks()[0]
			// Frames of both keys and of beside alone, a tenth of a second apart, so
			// the 64th pause ends before 30 seconds.
			next := telem.SecondTS
			step := func(keys ...cesium.ChannelKey) cesium.Frame {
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
				return mustWrite(ctx, w, telem.MultiFrame(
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
			return iter, newClock, newClock, func() {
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
				w := open(ctx, start, cesium.Group{
					Index: clock,
					Keys:  slices.Concat([]cesium.ChannelKey{clock}, keys),
				})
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
})

// readOf opens a read of all samples of keys.
func readOf(db *cesium.DB, keys ...cesium.ChannelKey) *cesium.Iterator {
	GinkgoHelper()
	return DeferClose(MustSucceed(db.OpenIterator(cesium.IteratorConfig{
		Channels: keys,
		Bounds:   telem.TimeRangeMax,
	})))
}
