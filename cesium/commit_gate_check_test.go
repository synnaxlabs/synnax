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
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	gateIdx   cesium.ChannelKey = 1
	gateData  cesium.ChannelKey = 2
	gateOther cesium.ChannelKey = 3
	// gateOld is the first second of the samples that the deletes reach, and gateLive
	// that of the samples that the writers store meanwhile.
	gateOld     = 10
	gateLive    = 10000
	gateOlds    = 400
	gateBatches = 150
	gateBatch   = 4
)

// gateSeconds returns the n seconds from first on, as stamps and as samples.
func gateSeconds(first, n int) (telem.Series, telem.Series) {
	stamps, values := make([]telem.TimeStamp, n), make([]int64, n)
	for i := range n {
		values[i] = int64(first + i)
		stamps[i] = telem.TimeStamp(first+i) * telem.SecondTS
	}
	return telem.NewSeries(stamps), telem.NewSeries(values)
}

// gateWriter counts the samples that the syncs of a writer made durable.
type gateWriter struct{ synced atomic.Int64 }

// write writes each batch of keys with w, commits it, and syncs each fifth one. It
// sends to stamps after each commit of a batch with the clock. For each batch without
// it, it first receives from stamps, and stops when stamps closes early. It closes w,
// a writer without the clock once stamps closes, and returns the first error.
func (g *gateWriter) write(
	ctx context.Context,
	w *cesium.Writer,
	keys []cesium.ChannelKey,
	stamps chan struct{},
) (err error) {
	defer func() { err = errors.Join(err, w.Close(ctx)) }()
	stampsItself := keys[0] == gateIdx
	for b := 1; b < gateBatches; b++ {
		times, values := gateSeconds(gateLive+b*gateBatch, gateBatch)
		series := []telem.Series{values}
		if stampsItself {
			series = []telem.Series{times, values}
		} else if _, ok := <-stamps; !ok {
			return nil
		}
		if _, _, err = w.Write(ctx, telem.MultiFrame(keys, series), nil); err != nil {
			return err
		}
		end, _, err := w.Commit(ctx, nil)
		if err != nil {
			return err
		}
		if stampsItself {
			stamps <- struct{}{}
		}
		if b%5 == 4 {
			if err = w.Sync(ctx); err != nil {
				return err
			}
			// The end is one nanosecond after the last stamp of the stored samples.
			g.synced.Store(int64((end-1)/telem.SecondTS) - gateLive + 1)
		}
	}
	if !stampsItself {
		for range stamps {
		}
	}
	return nil
}

var _ = Describe("Check: writers that fill a segment at each commit", func() {
	DescribeTable("Should keep every synced sample while deletes reach the same "+
		"channels and the log switches files", func(ctx SpecContext, stops bool) {
		fs := xfs.NewMem()
		open := func() *cesium.DB {
			GinkgoHelper()
			return MustSucceed(cesium.Open(
				ctx,
				"",
				cesium.WithFS(fs), heldIdentity(fs),
				cesium.WithLogFileSize(512<<10),
				cesium.WithLogDeleteReserve(64<<10),
				cesium.WithFileSizeCap(32*telem.Byte),
			))
		}
		db := open()
		stop := StartRun(db.Run)
		types := testutil.Types(
			testutil.Channel{Key: gateIdx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: gateData, Index: gateIdx, DataType: telem.Int64T},
			testutil.Channel{Key: gateOther, Index: gateIdx, DataType: telem.Int64T},
		)
		all := []cesium.ChannelKey{gateIdx, gateData, gateOther}
		openWriter := func(second telem.TimeStamp, keys ...cesium.ChannelKey) *cesium.Writer {
			GinkgoHelper()
			return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Clock:    gateIdx,
				Channels: keys,
				Start:    second * telem.SecondTS,
				Types:    types,
			}))
		}
		old := openWriter(gateOld, all...)
		stamps, values := gateSeconds(gateOld, gateOlds)
		MustSucceed2(old.Write(
			ctx,
			telem.MultiFrame(all, []telem.Series{stamps, values, values}),
			nil,
		))
		MustSucceed2(old.Commit(ctx, nil))
		Expect(old.Close(ctx)).To(Succeed())

		var (
			clock, other gateWriter
			deleted      atomic.Int64
			committed    = make(chan struct{}, gateBatches)
			ends         = make(chan error, 3)
			clockW       = openWriter(gateLive, gateIdx, gateData)
			otherW       = openWriter(gateLive, gateOther)
		)
		// The first batches come one after the other, so the data starts on a stored
		// stamp.
		stamps, values = gateSeconds(gateLive, gateBatch)
		MustSucceed2(clockW.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{gateIdx, gateData},
			[]telem.Series{stamps, values},
		), nil))
		MustSucceed2(clockW.Commit(ctx, nil))
		MustSucceed2(otherW.Write(ctx, telem.UnaryFrame(gateOther, values), nil))
		MustSucceed2(otherW.Commit(ctx, nil))
		go func() {
			defer close(committed)
			ends <- clock.write(
				ctx,
				clockW,
				[]cesium.ChannelKey{gateIdx, gateData},
				committed,
			)
		}()
		go func() {
			ends <- other.write(ctx, otherW, []cesium.ChannelKey{gateOther}, committed)
		}()
		// Each delete takes one even second out of the old samples.
		go func() {
			for i := range int64(gateOlds / 2) {
				start := telem.TimeStamp(gateOld+2*i) * telem.SecondTS
				if err := db.DeleteTimeRange(
					ctx,
					all,
					nil,
					start.SpanRange(telem.Second),
				); err != nil {
					ends <- err
					return
				}
				deleted.Store(i + 1)
			}
			ends <- nil
		}()
		// The first log goes once the log switches files and a checkpoint covers it.
		// Run removes it, so the stop waits for that.
		firstLog := func() bool {
			GinkgoHelper()
			return MustSucceed(fs.Exists(log.Name(1)))
		}
		end := BeNil()
		if stops {
			Eventually(clock.synced.Load).WithTimeout(30 * time.Second).
				Should(BeNumerically(">=", gateBatches))
			Eventually(firstLog).WithTimeout(30 * time.Second).
				WithPolling(time.Millisecond).Should(BeFalse())
			stop()
			end = SatisfyAny(
				BeNil(),
				MatchError(cesium.ErrDBClosed),
				MatchError(ContainSubstring("closed")),
			)
		}
		for range 3 {
			Eventually(ends).WithTimeout(60 * time.Second).Should(Receive(end))
		}
		if !stops {
			Expect(clock.synced.Load()).To(BeEquivalentTo(gateBatches * gateBatch))
			Expect(deleted.Load()).To(BeEquivalentTo(gateOlds / 2))
			Eventually(firstLog).WithTimeout(30 * time.Second).Should(BeFalse())
			stop()
		}
		Expect(db.Close(ctx)).To(Succeed())

		db = open()
		stop = StartRun(db.Run)
		read := func(key cesium.ChannelKey) (olds, lives []int64) {
			GinkgoHelper()
			for _, s := range MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).
				Get(key).Series {
				for i := range int(s.Len()) {
					var v int64
					if key == gateIdx {
						v = int64(s.ValueAt[telem.TimeStamp](i) / telem.SecondTS)
					} else {
						v = s.ValueAt[int64](i)
					}
					if v < gateLive {
						olds = append(olds, v)
					} else {
						lives = append(lives, v)
					}
				}
			}
			return olds, lives
		}
		// wantOld returns the old samples after the first n deletes.
		wantOld := func(n int64) []int64 {
			var out []int64
			for i := range int64(gateOlds) {
				if i%2 == 1 || i/2 >= n {
					out = append(out, gateOld+i)
				}
			}
			return out
		}
		counts := make(map[cesium.ChannelKey]int, len(all))
		for _, key := range all {
			olds, lives := read(key)
			// A delete that the stop met can be durable with no answer.
			Expect(olds).To(SatisfyAny(
				Equal(wantOld(deleted.Load())),
				Equal(wantOld(deleted.Load()+1)),
			), "old samples of channel %d", key)
			for i, v := range lives {
				Expect(
					v,
				).To(BeEquivalentTo(gateLive+i), "sample %d of channel %d", i, key)
			}
			counts[key] = len(lives)
		}
		Expect(counts[gateIdx]).To(BeNumerically(">=", clock.synced.Load()))
		Expect(counts[gateData]).To(Equal(counts[gateIdx]))
		Expect(counts[gateOther]).To(BeNumerically(">=", other.synced.Load()))
		Expect(counts[gateOther]).To(BeNumerically("<=", counts[gateIdx]))
		if !stops {
			Expect(counts[gateOther]).To(Equal(gateBatches * gateBatch))
		}
		stop()
		Expect(db.Close(ctx)).To(Succeed())
	},
		Entry("to the close of the writers", false),
		Entry("until Run stops between two syncs", true),
	)

	It("Should store no sample of a write that the close of the DB met at its stamp "+
		"read, and break the writer", func(ctx SpecContext) {
		disk := fstestutil.Intercept(xfs.NewMem())
		db, closeDB := waitCheckOpen(ctx, disk)
		types := testutil.Types(
			testutil.Channel{Key: gateIdx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: gateOther, Index: gateIdx, DataType: telem.Int64T},
		)
		open := func(key cesium.ChannelKey) *cesium.Writer {
			GinkgoHelper()
			return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Clock:    gateIdx,
				Channels: []cesium.ChannelKey{key},
				Start:    10 * telem.SecondTS,
				Types:    types,
			}))
		}
		clock := open(gateIdx)
		writeStamps(ctx, clock, gateIdx, 10, 11, 12)
		Expect(clock.Close(ctx)).To(Succeed())
		w := open(gateOther)
		held := disk.Hold(nth(1, segmentRead))
		written := make(chan error, 1)
		go func() {
			_, _, err := w.Write(
				ctx,
				telem.UnaryFrame(gateOther, telem.NewSeriesV[int64](1, 2, 3)),
				nil,
			)
			written <- err
		}()
		Eventually(held.Held).Should(BeClosed())
		closeDB()
		held.Release()
		Eventually(written).Should(Receive(MatchError(ContainSubstring("closed"))))
		Expect(w.Close(ctx)).To(MatchError(ContainSubstring("closed")))

		db, closeDB = waitCheckOpen(ctx, disk)
		Expect(waitCheckValues(ctx, db, gateOther)).To(BeEmpty())
		Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, gateIdx)).
			Get(gateIdx).Len()).To(BeEquivalentTo(3))
		closeDB()
	})
})
