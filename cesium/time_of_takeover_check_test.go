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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a writer timed by a source whose first takeover goes to a "+
	"start in stored data, or is refused", func() {
	var (
		db         *cesium.DB
		src, timed cesium.ChannelKey
		chTypes    map[cesium.ChannelKey]telem.DataType
	)
	BeforeEach(func(ctx SpecContext) {
		src, timed = GenerateChannelKey(), GenerateChannelKey()
		chTypes = map[cesium.ChannelKey]telem.DataType{
			src: telem.Int64T, timed: telem.Int64T,
		}
		lease := &clockLease{}
		db = mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithClockKeys(lease.take))
		db.SetRecordedClocks(nil)
	})
	// stored returns the samples of key. Each sample is its second, so it also expects
	// each series to start and end at the seconds of its first and last sample.
	stored := func(ctx SpecContext, key cesium.ChannelKey) (values []int64) {
		GinkgoHelper()
		for _, s := range MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).
			Get(key).Series {
			v := s.Unmarshal[int64]()
			first, last := telem.TimeStamp(v[0]), telem.TimeStamp(v[len(v)-1])
			Expect(s.TimeRange).To(Equal(
				(first * telem.SecondTS).Range(last*telem.SecondTS + 1),
			))
			values = append(values, v...)
		}
		return values
	}
	open := func(ctx SpecContext, start telem.TimeStamp, bounded bool) *cesium.Writer {
		GinkgoHelper()
		return MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:      chTypes,
			Groups:     []cesium.Group{{Keys: []cesium.ChannelKey{src}}},
			Start:      start * telem.SecondTS,
			Bounded:    bounded,
			Inheriting: !bounded,
		}))
	}
	write := func(ctx SpecContext, w *cesium.Writer, seconds ...int64) {
		GinkgoHelper()
		stamps := make([]telem.TimeStamp, len(seconds))
		for i, s := range seconds {
			stamps[i] = telem.TimeStamp(s) * telem.SecondTS
		}
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{w.Clocks()[0], src},
			[]telem.Series{telem.NewSeries(stamps), telem.NewSeriesV(seconds...)},
		), nil))
	}

	const (
		beforeFirst = "before the first takeover"
		afterFirst  = "after the first takeover"
		afterLast   = "after the last writer starts"
	)
	DescribeTable("Should keep every sample at its stamp",
		func(ctx SpecContext, bounded bool, opens string) {
			last := open(ctx, 30, false)
			write(ctx, last, 30, 31)
			mustCommit(ctx, last)
			Expect(last.Close(ctx)).To(Succeed())
			from := open(ctx, 10, bounded)
			live := from

			// The timed writer writes one sample for each of the first count seconds
			// that it has not written yet, and stores those of the first visible.
			var d *cesium.Writer
			written := 0
			seconds := []int64{10, 11, 12, 20, 21}
			follow := func(at string, count, visible int) {
				GinkgoHelper()
				if d == nil && at != opens {
					return
				}
				if d == nil {
					d = MustOpenContext(db.OpenWriter(ctx, cesium.WriterConfig{
						Types: chTypes,
						Groups: []cesium.Group{{
							Keys:   []cesium.ChannelKey{timed},
							TimeOf: src,
							SyncClock: func(ctx context.Context) error {
								return live.Sync(ctx)
							},
						}},
						Start: 10 * telem.SecondTS,
					}))
				}
				if count > written {
					times := make([]telem.TimeStamp, 0, count-written)
					for _, s := range seconds[written:count] {
						times = append(times, telem.TimeStamp(s))
					}
					MustSucceed2(d.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{d.Clocks()[0], timed},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(times...),
							telem.NewSeriesV(seconds[written:count]...),
						},
					), nil))
					written = count
				}
				mustCommit(ctx, d)
				Expect(stored(ctx, timed)).To(Equal(seconds[:visible]), at)
			}

			write(ctx, from, 10)
			mustCommit(ctx, from)
			write(ctx, from, 11)
			MustSucceed2(from.Commit(ctx, skipping(src)))
			Expect(stored(ctx, src)).To(Equal([]int64{10, 30, 31}))
			follow(beforeFirst, 1, 1)

			if bounded {
				// A later writer holds src, so refused does not claim it at its open.
				later := open(ctx, 100, false)
				refused := open(ctx, 20, false)
				Expect(db.Takeover(ctx, from, refused, src)).To(SatisfyAll(
					MatchError(errors.ErrUnsupported),
					MatchError(ContainSubstring("is bounded")),
					beMarked(cesium.ErrTakeoverRefused),
				))
				Expect(refused.Close(ctx)).To(Succeed())
				Expect(later.Close(ctx)).To(Succeed())
			} else {
				next := open(ctx, 30, false)
				Expect(db.Takeover(ctx, from, next, src)).To(Succeed())
				Expect(from.Close(ctx)).To(Succeed())
				from, live = next, next
			}
			// The takeover first commits the sample that the last commit held back.
			Expect(stored(ctx, src)).To(Equal([]int64{10, 11, 30, 31}))

			write(ctx, from, 12)
			mustCommit(ctx, from)
			Expect(stored(ctx, src)).To(Equal([]int64{10, 11, 12, 30, 31}))
			follow(afterFirst, 3, 3)

			to := open(ctx, 20, false)
			if bounded {
				Expect(from.Close(ctx)).To(Succeed())
			} else {
				Expect(db.Takeover(ctx, from, to, src)).To(Succeed())
			}
			live = to
			write(ctx, to, 20, 21)
			mustCommit(ctx, to)
			follow(afterLast, 5, 5)

			Expect(stored(ctx, src)).To(Equal([]int64{10, 11, 12, 20, 21, 30, 31}))
			Expect(stored(ctx, timed)).To(Equal(seconds))
		},
		Entry("when it opens before a takeover to a start in stored data", false,
			beforeFirst),
		Entry("when it opens after a takeover to a start in stored data", false,
			afterFirst),
		Entry("when it opens after the last writer starts", false, afterLast),
		Entry("when it opens before a takeover that is refused", true, beforeFirst),
		Entry("when it opens after a takeover that is refused", true, afterFirst),
		Entry("when it opens after the last writer starts, behind a takeover that is "+
			"refused", true, afterLast),
	)
})
