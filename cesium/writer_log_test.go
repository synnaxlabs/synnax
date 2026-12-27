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
	"maps"
	"math/rand/v2"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xerrors "github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

var _ = Describe("Writer on the pointer log", func() {
	var (
		fs        xfs.FS
		db        *cesium.DB
		stop      func()
		idx, data cesium.ChannelKey
		keys      []cesium.ChannelKey
		chs       []testutil.Channel
	)
	BeforeEach(func() {
		DeferCleanup(func() { fs, db, stop = nil, nil, nil })
	})
	BeforeEach(func() { DeferCleanup(func() { fs, db, stop = nil, nil, nil }) })
	open := func(ctx context.Context, opts ...cesium.Option) {
		GinkgoHelper()
		db = MustOpenContext(cesium.Open(ctx, "", append([]cesium.Option{
			cesium.WithFS(fs), heldIdentity(fs),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithRandom(rand.NewPCG(1, 2)),
		}, opts...)...))
		stop = StartRun(db.Run)
	}
	reopen := func(ctx context.Context, opts ...cesium.Option) {
		GinkgoHelper()
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		open(ctx, opts...)
	}
	BeforeEach(func(ctx SpecContext) {
		fs = xfs.NewMem()
		open(ctx)
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		keys = []cesium.ChannelKey{idx, data}
		chs = withIndex(idx, data, telem.Int64T)
	})
	frame := func(seconds ...telem.TimeStamp) cesium.Frame {
		values := make([]int64, len(seconds))
		for i, s := range seconds {
			values[i] = int64(s)
		}
		return telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(seconds...),
			telem.NewSeries(values),
		})
	}
	openWriter := func(ctx context.Context, start telem.TimeStamp) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Clock:    idx,
			Channels: keys,
			Start:    start,
		}))
	}

	It("Should stamp written series with one alignment and time range", func(
		ctx SpecContext,
	) {
		w := openWriter(ctx, 10*telem.SecondTS)
		written, skipped := MustSucceed2(w.Write(ctx, frame(10, 11, 12), nil))
		Expect(skipped).To(BeFalse())
		stamps, values := written.Get(idx).Series[0], written.Get(data).Series[0]
		Expect(stamps.Alignment).To(Equal(values.Alignment))
		Expect(stamps.Alignment.SampleIndex()).To(BeZero())
		want := (10 * telem.SecondTS).Range(12*telem.SecondTS + 1)
		Expect(stamps.TimeRange).To(Equal(want))
		Expect(values.TimeRange).To(Equal(want))
		next, _ := MustSucceed2(w.Write(ctx, frame(13), nil))
		Expect(
			next.Get(idx).Series[0].Alignment,
		).To(Equal(stamps.Alignment.AddSamples(3)))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(13*telem.SecondTS + 1))
		Expect(w.Close(ctx)).To(Succeed())
	})

	It("Should give an unstored writer no domain again after a restart", func(
		ctx SpecContext,
	) {
		domainAt := func(now time.Time) uint32 {
			GinkgoHelper()
			reopen(ctx, cesium.WithClock(timetestutil.NewClock(now)))
			stream := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
				Clock:    idx,
				Channels: keys,
				Start:    10 * telem.SecondTS,
				Unstored: true,
			}))
			written, _ := MustSucceed2(stream.Write(ctx, frame(10, 11), nil))
			Expect(stream.Close(ctx)).To(Succeed())
			return written.Get(idx).Series[0].Alignment.DomainIndex()
		}
		start := time.Date(2026, time.March, 1, 12, 0, 0, 0, time.UTC)
		before := domainAt(start)
		Expect(before).To(BeNumerically(">", telem.LeadingDomain))
		Expect(domainAt(start.Add(time.Second))).To(Equal(before + 1))
		By("Starting at the first leading domain when the clock is before 2026")
		Expect(domainAt(time.Unix(0, 0))).To(Equal(telem.LeadingDomain + 1))
	})

	It("Should open an unstored writer beside a live writer of the same channels, at "+
		"a start in their stored data", func(ctx SpecContext) {
		w := openWriter(ctx, 10*telem.SecondTS)
		MustSucceed2(w.Write(ctx, frame(10, 11), nil))
		MustSucceed2(w.Commit(ctx, nil))
		stream := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Clock:    idx,
			Channels: keys,
			Start:    10 * telem.SecondTS,
			Unstored: true,
		}))
		written, _ := MustSucceed2(stream.Write(ctx, frame(10, 11), nil))
		Expect(written.Get(idx).Series[0].Alignment.DomainIndex()).
			To(BeNumerically(">", telem.LeadingDomain))
		Expect(MustSucceed2(stream.Commit(ctx, nil))).To(Equal(11*telem.SecondTS + 1))
		Expect(stream.Close(ctx)).To(Succeed())
		MustSucceed2(w.Write(ctx, frame(12), nil))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(12*telem.SecondTS + 1))
		Expect(w.Close(ctx)).To(Succeed())
		stored := MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx)).Get(idx)
		Expect(stored.Series[0]).To(
			MatchSeriesData(telem.NewSeriesSecondsTSV(10, 11, 12)),
		)
	})

	It("Should stamp and commit the frames of an unstored writer whose clock stamps "+
		"do not rise", func(ctx SpecContext) {
		stream := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Clock:    idx,
			Channels: keys,
			Start:    10 * telem.SecondTS,
			Unstored: true,
		}))
		MustSucceed2(stream.Write(ctx, frame(12, 11), nil))
		MustSucceed2(stream.Write(ctx, frame(10), nil))
		Expect(MustSucceed2(stream.Commit(ctx, nil))).To(Equal(10*telem.SecondTS + 1))
		Expect(stream.Close(ctx)).To(Succeed())
	})

	It("Should let a persist-only writer fill the time between the stretches of a "+
		"live writer", func(ctx SpecContext) {
		w := openWriter(ctx, 10*telem.SecondTS)
		MustSucceed2(w.Write(ctx, frame(10, 11), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.EndDomain(ctx, nil)).To(BeFalse())
		MustSucceed2(w.Write(ctx, frame(20, 21), nil))
		MustSucceed2(w.Commit(ctx, nil))
		fill := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Clock:    idx,
			Channels: keys,
			Start:    12 * telem.SecondTS,
			Bounded:  true,
		}))
		MustSucceed2(fill.Write(ctx, frame(12, 13), nil))
		MustSucceed2(fill.Commit(ctx, nil))
		Expect(fill.Close(ctx)).To(Succeed())
		Expect(w.Close(ctx)).To(Succeed())
		stored := MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx)).Get(idx)
		got := make([]telem.TimeStamp, 0, 6)
		for _, s := range stored.Series {
			got = append(got, s.Unmarshal[telem.TimeStamp]()...)
		}
		Expect(got).To(Equal([]telem.TimeStamp{
			10 * telem.SecondTS, 11 * telem.SecondTS, 12 * telem.SecondTS,
			13 * telem.SecondTS, 20 * telem.SecondTS, 21 * telem.SecondTS,
		}))
	})

	It("Should keep the commits of a synced writer across a reopen", func(
		ctx SpecContext,
	) {
		w := openWriter(ctx, 10*telem.SecondTS)
		MustSucceed2(w.Write(ctx, frame(10, 11), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Sync(ctx)).To(Succeed())
		Expect(w.Close(ctx)).To(Succeed())
		reopen(ctx)
		Expect(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Clock:    idx,
			Channels: keys,
			Start:    10 * telem.SecondTS,
		})).Error().To(MatchError(validate.ErrValidation))
		w = openWriter(ctx, 12*telem.SecondTS)
		MustSucceed2(w.Write(ctx, frame(12), nil))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(12*telem.SecondTS + 1))
		Expect(w.Close(ctx)).To(Succeed())
	})

	Describe("Reads", func() {
		read := func(ctx context.Context, key cesium.ChannelKey) telem.MultiSeries {
			GinkgoHelper()
			return MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key)
		}
		It("Should read the committed samples of each key with their alignment", func(
			ctx SpecContext,
		) {
			w := openWriter(ctx, 10*telem.SecondTS)
			written, _ := MustSucceed2(w.Write(ctx, frame(10, 11, 12), nil))
			MustSucceed2(w.Commit(ctx, nil))
			values := read(ctx, data)
			Expect(values.Series).To(HaveLen(1))
			Expect(values.Series[0]).To(MatchSeriesDataV[int64](10, 11, 12))
			Expect(values.Series[0].Alignment).To(
				Equal(written.Get(data).Series[0].Alignment),
			)
			Expect(read(ctx, idx).Series[0]).To(
				MatchSeriesData(telem.NewSeriesSecondsTSV(10, 11, 12)),
			)
			Expect(w.Close(ctx)).To(Succeed())
		})
		It("Should read the stamps that a commit adds between two seeks of one "+
			"iterator", func(ctx SpecContext) {
			w := openWriter(ctx, 10*telem.SecondTS)
			MustSucceed2(w.Write(ctx, frame(10, 11, 12), nil))
			MustSucceed2(w.Commit(ctx, nil))
			iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Bounds:   telem.TimeRangeMax,
				Channels: []cesium.ChannelKey{data},
			}))
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
			Expect(iter.Value().Get(data).Series).To(HaveLen(1))
			Expect(iter.Value().Get(data).Series[0]).To(
				MatchSeriesDataV[int64](10, 11, 12),
			)
			MustSucceed2(w.Write(ctx, frame(13, 14), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(iter.SeekGE(ctx, 13*telem.SecondTS)).To(BeTrue())
			Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
			Expect(iter.Value().Get(data).Series).To(HaveLen(1))
			Expect(iter.Value().Get(data).Series[0]).To(MatchSeriesDataV[int64](13, 14))
			Expect(iter.Close()).To(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
		})
		It("Should read a commit to the same open segment that comes after its seek",
			func(ctx SpecContext) {
				w := openWriter(ctx, 10*telem.SecondTS)
				MustSucceed2(w.Write(ctx, frame(10, 11, 12), nil))
				MustSucceed2(w.Commit(ctx, nil))
				iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
					Bounds:   telem.TimeRangeMax,
					Channels: []cesium.ChannelKey{data},
				}))
				Expect(iter.SeekFirst(ctx)).To(BeTrue())
				MustSucceed2(w.Write(ctx, frame(13, 14), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
				Expect(iter.Value().Get(data).Series).To(HaveLen(1))
				Expect(iter.Value().Get(data).Series[0]).To(
					MatchSeriesDataV[int64](10, 11, 12, 13, 14),
				)
				Expect(iter.Close()).To(Succeed())
				Expect(w.Close(ctx)).To(Succeed())
			})
		It("Should read an index with samples together with a data key that holds none",
			func(ctx SpecContext) {
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Types:    testutil.Types(chs...),
					Channels: []cesium.ChannelKey{idx},
					Clock:    idx,
					Start:    10 * telem.SecondTS,
				}))
				MustSucceed2(w.Write(ctx, telem.MultiFrame(
					[]cesium.ChannelKey{idx},
					[]telem.Series{telem.NewSeriesSecondsTSV(10, 11, 12)},
				), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
				fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx, data))
				Expect(fr.Get(idx).Series).To(HaveLen(1))
				Expect(fr.Get(data).Series).To(BeEmpty())
			})
		It("Should take int64 stamps for the index, as the old layout does", func(
			ctx SpecContext,
		) {
			w := openWriter(ctx, 10*telem.SecondTS)
			stamps := []int64{int64(10 * telem.SecondTS), int64(11 * telem.SecondTS)}
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeries(stamps),
				telem.NewSeries([]int64{1, 2}),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(read(ctx, idx).Series[0]).To(
				MatchSeriesData(telem.NewSeriesSecondsTSV(10, 11)),
			)
			Expect(read(ctx, data).Series[0]).To(MatchSeriesDataV[int64](1, 2))
		})
		It("Should report a commit before the newest data of a key to history", func(
			ctx SpecContext,
		) {
			var changes []cesium.HistoryChange
			disconnect := db.OnHistoryChange(
				func(_ context.Context, c cesium.HistoryChange) {
					changes = append(changes, c)
				},
			)
			DeferCleanup(disconnect)
			w := openWriter(ctx, 20*telem.SecondTS)
			MustSucceed2(w.Write(ctx, frame(20, 21), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(changes).To(BeEmpty())
			w = openWriter(ctx, 10*telem.SecondTS)
			MustSucceed2(w.Write(ctx, frame(10, 11), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			tr := (10 * telem.SecondTS).Range(11*telem.SecondTS + 1)
			Expect(changes).To(ConsistOf(
				cesium.HistoryChange{Key: idx, TimeRange: tr},
				cesium.HistoryChange{Key: data, TimeRange: tr},
			))
		})
		It("Should report each later commit of a stretch from the end of the commit "+
			"before it", func(ctx SpecContext) {
			w := openWriter(ctx, 20*telem.SecondTS)
			MustSucceed2(w.Write(ctx, frame(20, 21), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			var changes []cesium.HistoryChange
			disconnect := db.OnHistoryChange(
				func(_ context.Context, c cesium.HistoryChange) {
					changes = append(changes, c)
				},
			)
			DeferCleanup(disconnect)
			w = openWriter(ctx, 10*telem.SecondTS)
			MustSucceed2(w.Write(ctx, frame(10, 11), nil))
			MustSucceed2(w.Commit(ctx, nil))
			MustSucceed2(w.Write(ctx, frame(12, 13), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			first := (10 * telem.SecondTS).Range(11*telem.SecondTS + 1)
			second := (11*telem.SecondTS + 1).Range(13*telem.SecondTS + 1)
			Expect(changes).To(ConsistOf(
				cesium.HistoryChange{Key: idx, TimeRange: first},
				cesium.HistoryChange{Key: data, TimeRange: first},
				cesium.HistoryChange{Key: idx, TimeRange: second},
				cesium.HistoryChange{Key: data, TimeRange: second},
			))
		})

		It("Should report each record of one commit from its own start", func(
			ctx SpecContext,
		) {
			w := openWriter(ctx, 20*telem.SecondTS)
			MustSucceed2(w.Write(ctx, frame(20, 21), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			w = openWriter(ctx, 10*telem.SecondTS)
			MustSucceed2(w.Write(ctx, frame(10, 11), nil))
			MustSucceed2(w.Commit(ctx, func(k cesium.ChannelKey) bool {
				return k == data
			}))
			var changes []cesium.HistoryChange
			DeferCleanup(db.OnHistoryChange(
				func(_ context.Context, c cesium.HistoryChange) {
					changes = append(changes, c)
				},
			))
			MustSucceed2(w.Write(ctx, frame(12), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			end := 12*telem.SecondTS + 1
			Expect(changes).To(ConsistOf(
				historyChange(data, 10*telem.SecondTS, end),
				historyChange(idx, 11*telem.SecondTS+1, end),
			))
		})

		It("Should report the first commit of a new stretch from its first stamp",
			func(ctx SpecContext) {
				w := openWriter(ctx, 20*telem.SecondTS)
				MustSucceed2(w.Write(ctx, frame(20, 21), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
				var changes []cesium.HistoryChange
				DeferCleanup(db.OnHistoryChange(
					func(_ context.Context, c cesium.HistoryChange) {
						changes = append(changes, c)
					},
				))
				w = openWriter(ctx, 10*telem.SecondTS)
				MustSucceed2(w.Write(ctx, frame(10, 11), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.EndDomain(ctx, nil)).To(BeFalse())
				changes = nil
				MustSucceed2(w.Write(ctx, frame(12, 13), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
				tr := (12 * telem.SecondTS).Range(13*telem.SecondTS + 1)
				Expect(changes).To(ConsistOf(
					cesium.HistoryChange{Key: idx, TimeRange: tr},
					cesium.HistoryChange{Key: data, TimeRange: tr},
				))
			})
		It("Should commit the index and end nothing when skip holds a data channel",
			func(ctx SpecContext) {
				w := openWriter(ctx, 10*telem.SecondTS)
				MustSucceed2(w.Write(ctx, frame(10, 11), nil))
				skipData := func(k cesium.ChannelKey) bool { return k == data }
				Expect(w.EndDomain(ctx, skipData)).To(BeTrue())
				Expect(read(ctx, idx).Len()).To(Equal(int64(2)))
				Expect(read(ctx, data).Len()).To(BeZero())
				MustSucceed2(w.Write(ctx, frame(12), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
				for _, key := range keys {
					series := read(ctx, key).Series
					Expect(series).To(HaveLen(1))
					Expect(series[0].Len()).To(Equal(int64(3)))
				}
			})
		It("Should commit every data channel that skip does not name, then the held "+
			"channel on a commit that does not hold it", func(ctx SpecContext) {
			second := GenerateChannelKey()
			all := []cesium.ChannelKey{idx, data, second}
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Clock:    idx,
				Channels: all,
				Types: testutil.Types(append(chs, testutil.Channel{
					Key: second, Index: idx, DataType: telem.Int64T,
				})...),
				Start: 10 * telem.SecondTS,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(all, []telem.Series{
				telem.NewSeriesSecondsTSV(10, 11),
				telem.NewSeriesV[int64](1, 2),
				telem.NewSeriesV[int64](3, 4),
			}), nil))
			skipData := func(k cesium.ChannelKey) bool { return k == data }
			end, held := MustSucceed2(w.Commit(ctx, skipData))
			Expect(held).To(BeTrue())
			Expect(end).To(Equal(11*telem.SecondTS + 1))
			Expect(read(ctx, idx).Len()).To(Equal(int64(2)))
			Expect(read(ctx, data).Len()).To(BeZero())
			Expect(read(ctx, second).Series[0]).To(MatchSeriesDataV[int64](3, 4))
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(11*telem.SecondTS + 1))
			Expect(w.Close(ctx)).To(Succeed())
			reopen(ctx)
			Expect(read(ctx, data).Series[0]).To(MatchSeriesDataV[int64](1, 2))
		})
		It("Should commit nothing and return the end of the last commit when skip "+
			"holds the clock", func(ctx SpecContext) {
			w := openWriter(ctx, 10*telem.SecondTS)
			MustSucceed2(w.Write(ctx, frame(10), nil))
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(10*telem.SecondTS + 1))
			MustSucceed2(w.Write(ctx, frame(11), nil))
			skipClock := func(k cesium.ChannelKey) bool { return k == idx }
			end, held := MustSucceed2(w.Commit(ctx, skipClock))
			Expect(held).To(BeTrue())
			Expect(end).To(Equal(10*telem.SecondTS + 1))
			Expect(read(ctx, idx).Len()).To(Equal(int64(1)))
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(11*telem.SecondTS + 1))
			Expect(w.Close(ctx)).To(Succeed())
		})
		It("Should make no sample of a commit visible when a later record of it "+
			"reaches the claim of another writer", func(ctx SpecContext) {
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
				Clock:    idx,
				Channels: keys,
				Start:    10 * telem.SecondTS,
				Bounded:  true,
			}))
			MustSucceed2(w.Write(ctx, frame(10), nil))
			skipData := func(k cesium.ChannelKey) bool { return k == data }
			_, held := MustSucceed2(w.Commit(ctx, skipData))
			Expect(held).To(BeTrue())
			other := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
				Clock:    idx,
				Channels: []cesium.ChannelKey{idx},
				Start:    12 * telem.SecondTS,
				Bounded:  true,
			}))
			MustSucceed2(w.Write(ctx, frame(12), nil))
			conflict := SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("reaches the claim of another writer")),
				matchHeld(idx, (12*telem.SecondTS).SpanRange(1)),
			)
			Expect(w.Commit(ctx, nil)).Error().To(conflict)
			Expect(read(ctx, data).Len()).To(BeZero())
			Expect(read(ctx, idx).Series[0]).To(
				MatchSeriesData(telem.NewSeriesSecondsTSV(10)),
			)
			Expect(w.Write(ctx, frame(13), nil)).Error().To(conflict)
			Expect(w.Close(ctx)).To(conflict)
			Expect(other.Close(ctx)).To(Succeed())
			reopen(ctx)
			Expect(read(ctx, data).Len()).To(BeZero())
			Expect(read(ctx, idx).Len()).To(Equal(int64(1)))
		})
		It("Should read the catch-up of a held channel alone after a crash before the "+
			"commit after it", func(ctx SpecContext) {
			w := openWriter(ctx, 10*telem.SecondTS)
			MustSucceed2(w.Write(ctx, frame(10, 11), nil))
			skipData := func(k cesium.ChannelKey) bool { return k == data }
			_, held := MustSucceed2(w.Commit(ctx, skipData))
			Expect(held).To(BeTrue())
			Expect(w.Sync(ctx)).To(Succeed())
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(11*telem.SecondTS + 1))
			Expect(w.Sync(ctx)).To(Succeed())
			MustSucceed2(w.Write(ctx, frame(12), nil))
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(12*telem.SecondTS + 1))
			image := xfs.NewMem()
			Expect(xfs.CopyDir(fs, image, "")).To(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			fs = image
			open(ctx)
			Expect(read(ctx, idx).Len()).To(Equal(int64(2)))
			values := read(ctx, data)
			Expect(values.Series).To(HaveLen(1))
			Expect(values.Series[0]).To(MatchSeriesDataV[int64](10, 11))
		})
		It("Should commit a data channel that a write skips with its own samples, and "+
			"take its next write", func(ctx SpecContext) {
			w := openWriter(ctx, 10*telem.SecondTS)
			MustSucceed2(w.Write(ctx, frame(10, 11), nil))
			skipData := func(k cesium.ChannelKey) bool { return k == data }
			_, skipped := MustSucceed2(w.Write(ctx, frame(12), skipData))
			Expect(skipped).To(BeTrue())
			MustSucceed2(w.Write(ctx, frame(13), nil))
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(13*telem.SecondTS + 1))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(read(ctx, idx).Len()).To(Equal(int64(4)))
			values := read(ctx, data)
			Expect(values.Series).To(HaveLen(2))
			Expect(values.Series[0]).To(MatchSeriesDataV[int64](10, 11))
			Expect(values.Series[0].TimeRange).To(
				Equal((10 * telem.SecondTS).Range(11*telem.SecondTS + 1)),
			)
			Expect(values.Series[1]).To(MatchSeriesDataV[int64](13))
		})

		It("Should not read samples that are not committed", func(ctx SpecContext) {
			w := openWriter(ctx, 10*telem.SecondTS)
			MustSucceed2(w.Write(ctx, frame(10, 11), nil))
			Expect(read(ctx, data).Series).To(BeEmpty())
			Expect(w.Close(ctx)).To(Succeed())
		})
		It("Should read the commits of a synced writer after a reopen", func(
			ctx SpecContext,
		) {
			w := openWriter(ctx, 10*telem.SecondTS)
			MustSucceed2(w.Write(ctx, frame(10, 11), nil))
			MustSucceed2(w.Commit(ctx, nil))
			MustSucceed2(w.Write(ctx, frame(12), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			reopen(ctx)
			values := read(ctx, data)
			Expect(values.Series).To(HaveLen(1))
			Expect(values.Series[0]).To(MatchSeriesDataV[int64](10, 11, 12))
		})
		It("Should commit each Write of a writer with auto-commit", func(
			ctx SpecContext,
		) {
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:            testutil.Types(chs...),
				Channels:         keys,
				Clock:            idx,
				Start:            10 * telem.SecondTS,
				EnableAutoCommit: new(true),
			}))
			MustSucceed2(w.Write(ctx, frame(10, 11), nil))
			Expect(read(ctx, data).Series[0]).To(MatchSeriesDataV[int64](10, 11))
			MustSucceed2(w.Write(ctx, frame(12), nil))
			Expect(w.Close(ctx)).To(Succeed())
			reopen(ctx)
			Expect(read(ctx, data).Series[0]).To(MatchSeriesDataV[int64](10, 11, 12))
		})
		It("Should read the stretches of two writers in time order", func(
			ctx SpecContext,
		) {
			for _, start := range []telem.TimeStamp{20, 10} {
				w := openWriter(ctx, start*telem.SecondTS)
				MustSucceed2(w.Write(ctx, frame(start, start+1), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
			}
			values := read(ctx, data)
			Expect(values.Series).To(HaveLen(2))
			Expect(values.Series[0]).To(MatchSeriesDataV[int64](10, 11))
			Expect(values.Series[1]).To(MatchSeriesDataV[int64](20, 21))
			Expect(values.Series[0].Alignment.DomainIndex()).ToNot(
				Equal(values.Series[1].Alignment.DomainIndex()),
			)
		})
		It("Should read a channel of variable density", func(ctx SpecContext) {
			text := GenerateChannelKey()
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Clock:    idx,
				Channels: []cesium.ChannelKey{idx, text},
				Types: testutil.Types(append(chs, testutil.Channel{
					Key: text, Index: idx, DataType: telem.StringT,
				})...),
				Start: 10 * telem.SecondTS,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{idx, text},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(10, 11),
					telem.NewSeriesV("hello", "world"),
				},
			), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(read(ctx, text).Series[0]).To(
				MatchSeriesDataV("hello", "world"),
			)
		})
	})

	Describe("Deletes", func() {
		commit := func(ctx context.Context) {
			GinkgoHelper()
			w := openWriter(ctx, 10*telem.SecondTS)
			MustSucceed2(w.Write(ctx, frame(10, 11), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
		}
		segments := func(key cesium.ChannelKey) []string {
			GinkgoHelper()
			ok := MustSucceed(fs.Exists(strconv.Itoa(int(key))))
			if !ok {
				return nil
			}
			var names []string
			for _, info := range MustSucceed(fs.List(strconv.Itoa(int(key)))) {
				if strings.HasSuffix(info.Name(), ".seg") {
					names = append(names, info.Name())
				}
			}
			return names
		}
		dirOf := func(key cesium.ChannelKey) string { return strconv.Itoa(int(key)) }
		It("Should delete a key, its samples, and its files, across a reopen", func(
			ctx SpecContext,
		) {
			commit(ctx)
			Expect(segments(data)).To(HaveLen(1))
			Expect(db.Delete([]cesium.ChannelKey{data})).To(Succeed())
			Expect(db.Keys()).ToNot(ContainElement(SatisfyAll(
				HaveField("Key", data),
				HaveField("Deleted", false),
			)))
			Eventually(
				fs.Exists,
			).WithArguments(dirOf(data)).
				WithTimeout(10 * time.Second).
				Should(BeFalse())
			reopen(ctx)
			Expect(db.Keys()).To(ConsistOf(HaveField("Key", idx)))
		})
		It("Should keep the files of a deleted index until the channels it indexes go",
			func(ctx SpecContext) {
				commit(ctx)
				Expect(db.Delete([]cesium.ChannelKey{idx})).To(Succeed())
				Expect(db.Keys()).ToNot(ContainElement(SatisfyAll(
					HaveField("Key", idx),
					HaveField("Deleted", false),
				)))
				reopen(ctx)
				Consistently(segments).WithArguments(idx).Should(HaveLen(1))
				Expect(db.Keys()).To(ContainElement(SatisfyAll(
					HaveField("Key", idx),
					HaveField("Deleted", true),
				)))
				Expect(db.Delete([]cesium.ChannelKey{data})).To(Succeed())
				Eventually(db.Keys).Should(BeEmpty())
				// A key leaves Keys before the unlinks of its segments end, and the
				// last unlink removes the directory.
				Eventually(fs.Exists).WithArguments(dirOf(idx)).Should(BeFalse())
				Eventually(fs.Exists).WithArguments(dirOf(data)).Should(BeFalse())
			},
		)
		It("Should finish a delete at the next Open after a stop at once", func(
			ctx SpecContext,
		) {
			commit(ctx)
			Expect(db.Delete([]cesium.ChannelKey{data})).To(Succeed())
			reopen(ctx)
			Expect(db.Keys()).ToNot(ContainElement(SatisfyAll(
				HaveField("Key", data),
				HaveField("Deleted", false),
			)))
			Eventually(fs.Exists).
				WithArguments(dirOf(data)).
				WithTimeout(10 * time.Second).
				Should(BeFalse())
			Eventually(db.Keys).Should(ConsistOf(HaveField("Key", idx)))
		})
		It("Should keep the files of a deleted key until its open writer closes", func(
			ctx SpecContext,
		) {
			w := openWriter(ctx, 10*telem.SecondTS)
			MustSucceed2(w.Write(ctx, frame(10, 11), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(db.Delete([]cesium.ChannelKey{data})).To(Succeed())
			Consistently(segments).WithArguments(data).Should(HaveLen(1))
			MustSucceed2(w.Write(ctx, frame(12, 13), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			Eventually(
				fs.Exists,
			).WithArguments(dirOf(data)).
				WithTimeout(10 * time.Second).
				Should(BeFalse())
			reopen(ctx)
			Expect(db.Keys()).To(ConsistOf(HaveField("Key", idx)))
		})
	})

	It("Should refuse a stamp that does not rise", func(ctx SpecContext) {
		w := openWriter(ctx, 10*telem.SecondTS)
		MustSucceed2(w.Write(ctx, frame(10, 11), nil))
		Expect(w.Write(ctx, frame(11), nil)).Error().To(And(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"time out of order: timestamp 1970-01-01T00:00:11Z at sample 0 "+
					"must be after 1970-01-01T00:00:11Z",
			)),
		))
		Expect(w.Close(ctx)).To(MatchError(validate.ErrValidation))
	})

	DescribeTable(
		"Should name a data channel in an error of the time of a write",
		func(ctx SpecContext, at []cesium.ChannelKey, series []telem.Series, msg string) {
			w := openWriter(ctx, 10*telem.SecondTS)
			order := make([]cesium.ChannelKey, len(at))
			for i, k := range at {
				order[i] = keys[k]
			}
			Expect(w.Write(ctx, telem.MultiFrame(order, series), nil)).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("channel <%d>: %s", data, msg)),
			))
			Expect(w.Close(ctx)).To(MatchError(validate.ErrValidation))
		},
		Entry("out of order", []cesium.ChannelKey{0, 1}, []telem.Series{
			telem.NewSeriesSecondsTSV(11, 11), telem.NewSeriesV[int64](1, 2),
		}, "time out of order: timestamp 1970-01-01T00:00:11Z at sample 1"),
		Entry("the largest stamp", []cesium.ChannelKey{0, 1}, []telem.Series{
			telem.NewSeriesV(telem.TimeStampMax), telem.NewSeriesV[int64](1),
		}, "stamp end of time must be before end of time"),
		Entry("another data type", []cesium.ChannelKey{0, 1}, []telem.Series{
			telem.NewSeriesV[float32](11), telem.NewSeriesV[int64](1),
		}, "time: invalid data type, expected timestamp, got float32"),
		Entry("another length", []cesium.ChannelKey{1, 0}, []telem.Series{
			telem.NewSeriesV[int64](1, 2), telem.NewSeriesSecondsTSV(11),
		}, "frame must have the same length for all series. The rest of the series in "+
			"the frame have length 2, while the series for the time has length 1"),
		Entry("two series of time", []cesium.ChannelKey{0, 0, 1}, []telem.Series{
			telem.NewSeriesSecondsTSV(11), telem.NewSeriesSecondsTSV(12),
			telem.NewSeriesV[int64](1),
		}, "frame must have exactly one series per channel, found more than one for "+
			"the time"),
	)

	It("Should refuse a series of another data type", func(ctx SpecContext) {
		w := openWriter(ctx, 10*telem.SecondTS)
		Expect(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeriesSecondsTSV(10),
			telem.NewSeriesV[float32](1),
		}), nil)).Error().To(MatchError(ContainSubstring(
			"invalid data type, expected int64, got float32",
		)))
		Expect(w.Close(ctx)).To(MatchError(validate.ErrValidation))
	})

	It("Should skip every key of a frame when the clock is skipped", func(
		ctx SpecContext,
	) {
		w := openWriter(ctx, 10*telem.SecondTS)
		written, skipped := MustSucceed2(w.Write(
			ctx,
			frame(10),
			func(k cesium.ChannelKey) bool { return k == idx },
		))
		Expect(skipped).To(BeTrue())
		Expect(written.Count()).To(BeZero())
		Expect(w.Close(ctx)).To(Succeed())
	})

	DescribeTable(
		"Should close a writer at once after Run ends, and only close its files",
		func(ctx SpecContext, closeDB, unstored bool) {
			var faults syncFaults
			files := newOpenFS(syncFaultFS{FS: fs, faults: &faults})
			fs = files
			reopen(ctx)
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
				Clock:    idx,
				Channels: keys,
				Start:    10 * telem.SecondTS,
				Unstored: unstored,
			}))
			MustSucceed2(w.Write(ctx, frame(10, 11), nil))
			MustSucceed2(w.Commit(ctx, nil))
			stop()
			if closeDB {
				Expect(db.Close(ctx)).To(Succeed())
			}
			for _, b := range []*atomic.Bool{
				&faults.dirs,
				&faults.logSyncs,
				&faults.segmentSyncs,
				&faults.segmentsFull,
				&faults.logFull,
			} {
				b.Store(true)
			}
			done := make(chan error, 1)
			go func() { done <- w.Close(ctx) }()
			Eventually(done).Should(Receive(MatchError(cesium.ErrDBClosed.Error())))
			for _, k := range keys {
				Expect(files.openUnder(strconv.Itoa(int(k)))).To(BeEmpty())
			}
			Expect(db.Close(ctx)).To(Succeed())
		},
		Entry("before the DB closes", false, false),
		Entry("after the DB closes", true, false),
		Entry("of an unstored writer after the DB closes", true, true),
	)

	It("Should refuse a writer of two clocks", func(
		ctx SpecContext,
	) {
		other := testutil.Channel{
			Key: GenerateChannelKey(), IsIndex: true, DataType: telem.TimestampT,
		}
		Expect(write(
			ctx,
			db,
			10*telem.SecondTS,
			telem.UnaryFrame(other.Key, telem.NewSeriesSecondsTSV(10)),
			other,
		)).To(Succeed())
		Expect(db.OpenWriter(ctx, cesium.WriterConfig{
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx, data, other.Key},
			Types:    testutil.Types(append(chs, other)...),
			Start:    10 * telem.SecondTS,
		})).Error().To(And(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("channel is not timed by the writer clock")),
		))
	})

	It("Should refuse a writer whose clock is not an index, or has no data type",
		func(ctx SpecContext) {
			w := openWriter(ctx, 10*telem.SecondTS)
			MustSucceed2(w.Write(ctx, frame(10, 11), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			// A timestamp type for data passes the type check of the clock, so the
			// open reaches the check of the segments of data.
			types := testutil.Types(chs...)
			types[data] = telem.TimestampT
			Expect(db.OpenWriter(ctx, cesium.WriterConfig{
				Clock:    data,
				Channels: keys,
				Types:    types,
				Start:    20 * telem.SecondTS,
			})).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(
					ContainSubstring(
						"writer clock has samples that another clock times",
					),
				),
			))
			Expect(db.OpenWriter(ctx, cesium.WriterConfig{
				Clock:    GenerateChannelKey(),
				Channels: keys,
				Types:    testutil.Types(chs...),
				Start:    20 * telem.SecondTS,
			})).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"the writer gives no data type for the channel",
				)),
			))
		},
	)

	It("Should return the series of another clock unwritten", func(ctx SpecContext) {
		otherIdx, otherData := GenerateChannelKey(), GenerateChannelKey()
		w := openWriter(ctx, 10*telem.SecondTS)
		written, _ := MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{idx, data, otherIdx, otherData},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(10, 11),
				telem.NewSeriesV[int64](1, 2),
				telem.NewSeriesSecondsTSV(10),
				telem.NewSeriesV[int64](3),
			},
		), nil))
		Expect(written.Get(otherData).Series[0]).To(MatchSeriesDataV[int64](3))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(11*telem.SecondTS + 1))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, otherData)).Count()).
			To(BeZero())
	})
})

var _ = Describe("Segment seals on the pointer log", func() {
	It("Should seal each segment that reaches the file size cap at a commit", func(
		ctx SpecContext,
	) {
		fs := xfs.NewMem()
		db := mustOpenDBOnFS(
			ctx,
			fs,
			cesium.WithFileSizeCap(64*telem.Byte),
		)
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{idx, data}
		segments := func(key cesium.ChannelKey) int {
			GinkgoHelper()
			n := 0
			dir := strconv.FormatUint(uint64(key), 10)
			for _, e := range MustSucceed(fs.List(dir)) {
				if strings.HasSuffix(e.Name(), ".seg") {
					n++
				}
			}
			return n
		}
		frame := func(seconds ...telem.TimeStamp) cesium.Frame {
			values := make([]int64, len(seconds))
			for i, s := range seconds {
				values[i] = int64(s)
			}
			return telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(seconds...),
				telem.NewSeries(values),
			})
		}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Types:    testutil.Types(withIndex(idx, data, telem.Int64T)...),
			Start:    10 * telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, frame(10, 11, 12, 13, 14, 15, 16), nil))
		MustSucceed2(w.Commit(ctx, nil))
		MustSucceed2(w.Write(ctx, frame(17), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(segments(idx)).To(Equal(1))
		Expect(segments(data)).To(Equal(1))
		MustSucceed2(w.Write(ctx, frame(18, 19), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(segments(idx)).To(Equal(2))
		Expect(segments(data)).To(Equal(2))
		series := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Get(data).Series
		Expect(series).To(HaveLen(2))
		Expect(series[0]).To(MatchSeriesDataV[int64](10, 11, 12, 13, 14, 15, 16, 17))
		Expect(series[1]).To(MatchSeriesDataV[int64](18, 19))
	})
})

var _ = Describe("A stretch over two files of its clock on the pointer log", func() {
	var (
		fs        xfs.FS
		db        *cesium.DB
		stop      func()
		idx, data cesium.ChannelKey
		chs       []testutil.Channel
	)
	BeforeEach(func() {
		DeferCleanup(func() { fs, db, stop = nil, nil, nil })
	})
	BeforeEach(func() { DeferCleanup(func() { fs, db, stop = nil, nil, nil }) })
	// open opens fs with files that are full at 24 bytes, so three stamps fill a file
	// of the clock, and the few samples of a spec fill none of the data.
	open := func(ctx context.Context) {
		GinkgoHelper()
		db = MustOpenContext(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs), heldIdentity(fs),
			cesium.WithFileSizeCap(24*telem.Byte),
		))
		stop = StartRun(db.Run)
	}
	BeforeEach(func(ctx SpecContext) {
		fs = xfs.NewMem()
		open(ctx)
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		chs = withIndex(idx, data, telem.Uint8T)
	})
	openWriter := func(
		ctx context.Context,
		bounded bool,
		start telem.TimeStamp,
		keys ...cesium.ChannelKey,
	) (*cesium.Writer, error) {
		return db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Clock:    idx,
			Channels: keys,
			Start:    start * telem.SecondTS,
			Bounded:  bounded,
		})
	}
	// write writes the samples of w at seconds. Each sample of data is equal to its
	// stamp.
	write := func(
		ctx context.Context,
		w *cesium.Writer,
		withData bool,
		seconds ...telem.TimeStamp,
	) {
		GinkgoHelper()
		values := make([]uint8, len(seconds))
		for i, s := range seconds {
			values[i] = uint8(s)
		}
		fr := telem.UnaryFrame(idx, telem.NewSeriesSecondsTSV(seconds...))
		if withData {
			fr = fr.Append(data, telem.NewSeries(values))
		}
		MustSucceed2(w.Write(ctx, fr, nil))
	}
	commit := func(ctx context.Context, w *cesium.Writer) error {
		_, _, err := w.Commit(ctx, nil)
		return err
	}
	store := func(
		ctx context.Context,
		w *cesium.Writer,
		withData bool,
		seconds ...telem.TimeStamp,
	) error {
		GinkgoHelper()
		write(ctx, w, withData, seconds...)
		return commit(ctx, w)
	}
	// stored returns the samples of data after a reopen.
	stored := func(ctx context.Context) []uint8 {
		GinkgoHelper()
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		open(ctx)
		return DataOf(MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Get(data))
	}

	DescribeTable("Should refuse a commit that goes on past the time of another "+
		"writer of the clock, and read the samples before it",
		func(ctx SpecContext, written, committed bool, refusal string) {
			w := MustSucceed(openWriter(ctx, true, 30, idx, data))
			Expect(store(ctx, w, true, 30, 31, 32)).To(Succeed())
			if written {
				write(ctx, w, true, 80, 81)
			}
			other := MustSucceed(openWriter(ctx, true, 70, idx))
			if committed {
				Expect(store(ctx, other, false, 70, 71)).To(Succeed())
				Expect(other.Close(ctx)).To(Succeed())
			}
			if !written {
				write(ctx, w, true, 80, 81)
			}
			Expect(commit(ctx, w)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(refusal)),
			))
			Expect(w.Close(ctx)).To(MatchError(ContainSubstring(refusal)))
			if !committed {
				Expect(store(ctx, other, false, 70, 71)).To(Succeed())
				Expect(other.Close(ctx)).To(Succeed())
			}
			Expect(stored(ctx)).To(Equal([]uint8{30, 31, 32}))
		},
		Entry("that stored samples before the write", false, true,
			"overlaps its stored data"),
		Entry("that opened before the write", false, false,
			"reaches the claim of another writer"),
		Entry("that stored samples after the write", true, true,
			"overlaps its stored data"),
		Entry("that opened after the write", true, false,
			"reaches the claim of another writer"),
	)

	DescribeTable("Should refuse a writer that starts between two samples of a closed "+
		"writer, and read all samples of that writer",
		func(ctx SpecContext, bounded bool) {
			w := MustSucceed(openWriter(ctx, bounded, 30, idx, data))
			Expect(store(ctx, w, true, 30, 31, 32)).To(Succeed())
			Expect(store(ctx, w, true, 80, 81)).To(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
			Expect(openWriter(ctx, true, 50, idx)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("inside its stored data")),
			))
			Expect(stored(ctx)).To(Equal([]uint8{30, 31, 32, 80, 81}))
		},
		Entry("that only persisted", true),
		Entry("that was live", false),
	)

	DescribeTable("Should store the samples of another writer",
		func(
			ctx SpecContext,
			between func(context.Context, *cesium.Writer),
			after func(context.Context),
			expected []uint8,
		) {
			w := MustSucceed(openWriter(ctx, false, 30, idx, data))
			Expect(store(ctx, w, true, 30, 31, 32)).To(Succeed())
			between(ctx, w)
			Expect(store(ctx, w, true, 80, 81)).To(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
			after(ctx)
			other := MustSucceed(openWriter(ctx, true, 50, idx, data))
			Expect(store(ctx, other, true, 50, 51)).To(Succeed())
			Expect(other.Close(ctx)).To(Succeed())
			Expect(stored(ctx)).To(Equal(expected))
		},
		Entry("between two stretches",
			func(ctx context.Context, w *cesium.Writer) {
				GinkgoHelper()
				Expect(w.EndDomain(ctx, nil)).To(BeFalse())
			},
			func(context.Context) {},
			[]uint8{30, 31, 32, 50, 51, 80, 81},
		),
		Entry("in the time of samples that a delete took at the end of the first file",
			func(context.Context, *cesium.Writer) {},
			func(ctx context.Context) {
				GinkgoHelper()
				Expect(db.DeleteTimeRange(
					ctx,
					[]cesium.ChannelKey{idx, data},
					nil,
					telem.NewRangeSeconds(32, 60),
				)).To(Succeed())
			},
			[]uint8{30, 31, 50, 51, 80, 81},
		),
		Entry("in the time before samples that a delete took at the start of the "+
			"second file",
			func(context.Context, *cesium.Writer) {},
			func(ctx context.Context) {
				GinkgoHelper()
				Expect(db.DeleteTimeRange(
					ctx,
					[]cesium.ChannelKey{idx, data},
					nil,
					telem.NewRangeSeconds(80, 82),
				)).To(Succeed())
			},
			[]uint8{30, 31, 32, 50, 51},
		),
	)

	It("Should store a sample that a short break between two sessions missed", func(
		ctx SpecContext,
	) {
		w := MustSucceed(openWriter(ctx, false, 30, idx, data))
		Expect(store(ctx, w, true, 30, 31, 32)).To(Succeed())
		Expect(w.Close(ctx)).To(Succeed())
		next := MustSucceed(openWriter(ctx, false, 34, idx, data))
		Expect(store(ctx, next, true, 34)).To(Succeed())
		Expect(next.Close(ctx)).To(Succeed())
		other := MustSucceed(openWriter(ctx, true, 33, idx, data))
		Expect(store(ctx, other, true, 33)).To(Succeed())
		Expect(other.Close(ctx)).To(Succeed())
		Expect(stored(ctx)).To(Equal([]uint8{30, 31, 32, 33, 34}))
	})

	It("Should take a commit of the next session after a delete took the end of the "+
		"stretch and another writer stored in its place", func(ctx SpecContext) {
		w := MustSucceed(openWriter(ctx, false, 30, idx, data))
		Expect(store(ctx, w, true, 30, 31, 32)).To(Succeed())
		Expect(store(ctx, w, true, 33)).To(Succeed())
		Expect(w.Close(ctx)).To(Succeed())
		next := MustSucceed(openWriter(ctx, false, 34, idx, data))
		write(ctx, next, true, 34)
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{idx, data},
			nil,
			(33 * telem.SecondTS).SpanRange(telem.Nanosecond),
		)).To(Succeed())
		other := MustSucceed(openWriter(ctx, true, 33, idx, data))
		Expect(store(ctx, other, true, 33)).To(Succeed())
		Expect(other.Close(ctx)).To(Succeed())
		Expect(commit(ctx, next)).To(Succeed())
		Expect(next.Close(ctx)).To(Succeed())
		Expect(stored(ctx)).To(Equal([]uint8{30, 31, 32, 33, 34}))
	})
})

var _ = Describe("Writer handles on the pointer log", func() {
	It("Should keep each written segment open past the handle limit, with no sync "+
		"before a commit", func(ctx SpecContext) {
		var syncs atomic.Int64
		db := mustOpenDBOnFS(
			ctx,
			segmentSyncFS{FS: xfs.NewMem(), syncs: &syncs},
		)
		const count = 1100
		clock := GenerateChannelKey()
		channels := append(make([]testutil.Channel, 0, count+1), testutil.Channel{
			Key: clock, IsIndex: true, DataType: telem.TimestampT,
		})
		keys := append(make([]cesium.ChannelKey, 0, count+1), clock)
		series := append(
			make([]telem.Series, 0, count+1),
			telem.NewSeriesSecondsTSV(10),
		)
		for range count {
			key := GenerateChannelKey()
			channels = append(channels, testutil.Channel{
				Key:      key,
				Index:    clock,
				DataType: telem.Int64T,
			})
			keys = append(keys, key)
			series = append(series, telem.NewSeriesV[int64](1))
		}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    clock,
			Types:    testutil.Types(channels...),
			Start:    10 * telem.SecondTS,
		}))
		mustWrite(ctx, w, telem.MultiFrame(keys, series))
		Expect(syncs.Load()).To(BeZero())
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(syncs.Load()).To(BeNumerically(">=", len(keys)))
	})
})

// segmentSyncFS counts the syncs of segment files.
type segmentSyncFS struct {
	xfs.FS
	syncs *atomic.Int64
}

func (f segmentSyncFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return segmentSyncFS{FS: sub, syncs: f.syncs}, nil
}

func (f segmentSyncFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || !strings.HasSuffix(name, ".seg") {
		return file, err
	}
	return segmentSyncFile{File: file, syncs: f.syncs}, nil
}

type segmentSyncFile struct {
	xfs.File
	syncs *atomic.Int64
}

func (f segmentSyncFile) Sync() error {
	f.syncs.Add(1)
	return f.File.Sync()
}

var _ = Describe("Delete on the pointer log", func() {
	It("Should remove each segment file of a deleted key once, and then its "+
		"directory", func(ctx SpecContext) {
		fs := newRemoveCountFS(xfs.NewMem())
		db := mustOpenDBOnFS(ctx, fs)
		clock := GenerateChannelKey()
		clockCh := testutil.Channel{
			Key: clock, IsIndex: true, DataType: telem.TimestampT,
		}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{clock},
			Clock:    clock,
			Types:    testutil.Types(clockCh),
			Start:    10 * telem.SecondTS,
		}))
		mustWrite(ctx, w, telem.UnaryFrame(clock, telem.NewSeriesSecondsTSV(10)))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(db.Delete([]cesium.ChannelKey{clock})).To(Succeed())
		Eventually(fs.Exists).
			WithArguments(strconv.Itoa(int(clock))).
			WithTimeout(10 * time.Second).
			Should(BeFalse())
		Expect(fs.counts()).To(HaveEach(1))
	})

	It("Should remove the directory of a deleted key once the unlinks of its Drop "+
		"end", func(ctx SpecContext) {
		fs := newRemoveCountFS(xfs.NewMem())
		DeferCleanup(fs.freeRemoves)
		db := mustOpenDBOnFS(ctx, fs)
		clock := GenerateChannelKey()
		clockCh := testutil.Channel{
			Key: clock, IsIndex: true, DataType: telem.TimestampT,
		}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{clock},
			Clock:    clock,
			Types:    testutil.Types(clockCh),
			Start:    10 * telem.SecondTS,
		}))
		mustWrite(ctx, w, telem.UnaryFrame(clock, telem.NewSeriesSecondsTSV(10)))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		fs.arm()
		Expect(db.Delete([]cesium.ChannelKey{clock})).To(Succeed())
		Eventually(fs.c.entered).Should(BeClosed())
		dir := strconv.Itoa(int(clock))
		Expect(fs.Exists(dir)).To(BeTrue())
		fs.freeRemoves()
		Eventually(fs.Exists).
			WithArguments(dir).
			WithTimeout(10 * time.Second).
			Should(BeFalse())
		Expect(fs.counts()).To(HaveEach(1))
	})

	It("Should remove the directory of a deleted key before Close returns when Run "+
		"stops while the unlinks of its Drop are in flight", func(
		ctx SpecContext,
	) {
		fs := newRemoveCountFS(xfs.NewMem())
		DeferCleanup(fs.freeRemoves)
		db := openDBOnFS(ctx, fs)
		runCtx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		ran := make(chan error, 1)
		go func() { ran <- db.Run(runCtx) }()
		clock := GenerateChannelKey()
		clockCh := testutil.Channel{
			Key: clock, IsIndex: true, DataType: telem.TimestampT,
		}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{clock},
			Clock:    clock,
			Types:    testutil.Types(clockCh),
			Start:    10 * telem.SecondTS,
		}))
		mustWrite(ctx, w, telem.UnaryFrame(clock, telem.NewSeriesSecondsTSV(10)))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		fs.arm()
		Expect(db.Delete([]cesium.ChannelKey{clock})).To(Succeed())
		Eventually(fs.c.entered).Should(BeClosed())
		cancel()
		fs.freeRemoves()
		Eventually(ran).Should(Receive(Succeed()))
		Expect(db.Close(ctx)).To(Succeed())
		Expect(fs.counts()).To(HaveEach(1))
		Expect(fs.Exists(strconv.Itoa(int(clock)))).To(BeFalse())
		db = DeferCloseContext(openDBOnFS(ctx, fs))
		Expect(db.Keys()).ToNot(ContainElement(HaveField("Key", clock)))
	})
})

var _ = Describe("Delete on the pointer log, with the syncs of the log held", func() {
	var (
		gate    *logGate
		mem     xfs.FS
		db      *cesium.DB
		stop    func() error
		release func()
		clock   cesium.ChannelKey
		dir     string
	)
	BeforeEach(func() {
		DeferCleanup(func() { gate, mem, db, stop, release = nil, nil, nil, nil, nil })
	})
	BeforeEach(func(ctx SpecContext) {
		gate = &logGate{release: make(chan struct{})}
		release = sync.OnceFunc(func() { close(gate.release) })
		mem = xfs.NewMem()
		db = MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(logGateFS{FS: mem, gate: gate}), heldIdentity(mem),
			cesium.WithLogFileSize(minLogFileSize),
		))
		DeferCleanup(func(ctx SpecContext) { Expect(db.Close(ctx)).To(Succeed()) })
		// The context of a setup node ends with the node, so Run takes the spec's.
		stop = GoRun(GinkgoT().Context(), db.Run)
		DeferCleanup(func() { Expect(stop()).To(Succeed()) })
		DeferCleanup(release)
		clock = GenerateChannelKey()
		dir = strconv.Itoa(int(clock))
		clockCh := testutil.Channel{
			Key: clock, IsIndex: true, DataType: telem.TimestampT,
		}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{clock},
			Clock:    clock,
			Types:    testutil.Types(clockCh),
			Start:    10 * telem.SecondTS,
		}))
		mustWrite(ctx, w, telem.UnaryFrame(clock, telem.NewSeriesSecondsTSV(10)))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Sync(ctx)).To(Succeed())
		// The open writer claims clock, so Run logs no Drop before the gate arms.
		Expect(db.Delete([]cesium.ChannelKey{clock})).To(Succeed())
		gate.after(0)
		Expect(w.Close(ctx)).To(Succeed())
		Eventually(gate.reached.Load).
			WithTimeout(10 * time.Second).
			Should(BeEquivalentTo(1))
	})

	It("Should remove the directory of a key only once the log takes its Drop", func() {
		Consistently(mem.Exists).WithArguments(dir).Should(BeTrue())
		release()
		Eventually(
			mem.Exists,
		).WithArguments(dir).
			WithTimeout(10 * time.Second).
			Should(BeFalse())
	})
})

var _ = Describe("Delete on the pointer log that the next Open finishes, with the "+
	"syncs of the log held", func() {
	It("Should stop while it waits for the log to cover its Drop, and leave the "+
		"directory for the next Open to remove", func(ctx SpecContext) {
		var (
			mem   = xfs.NewMem()
			clock = GenerateChannelKey()
			dir   = strconv.Itoa(int(clock))
			db    = MustSucceed(
				cesium.Open(
					ctx,
					"",
					cesium.WithFS(mem), heldIdentity(mem),
					cesium.WithLogFileSize(minLogFileSize),
				),
			)
			stop = GoRun(ctx, db.Run)
		)
		DeferCleanup(func(ctx SpecContext) { Expect(db.Close(ctx)).To(Succeed()) })
		DeferCleanup(func() { Expect(stop()).To(Succeed()) })
		clockCh := testutil.Channel{
			Key: clock, IsIndex: true, DataType: telem.TimestampT,
		}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{clock},
			Clock:    clock,
			Types:    testutil.Types(clockCh),
			Start:    10 * telem.SecondTS,
		}))
		mustWrite(ctx, w, telem.UnaryFrame(clock, telem.NewSeriesSecondsTSV(10)))
		MustSucceed2(w.Commit(ctx, nil))
		// The open writer claims clock, so Run keeps its files.
		Expect(db.Delete([]cesium.ChannelKey{clock})).To(Succeed())
		Expect(stop()).To(Succeed())
		Expect(w.Close(ctx)).To(MatchError(cesium.ErrDBClosed))
		Expect(db.Close(ctx)).To(Succeed())
		Expect(mem.Exists(dir)).To(BeTrue())

		gate := &logGate{pass: make(chan struct{}), release: make(chan struct{})}
		release := sync.OnceFunc(func() { close(gate.release) })
		ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
		db = MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(logGateFS{FS: mem, gate: gate}), heldIdentity(mem),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithInstrumentation(ins),
		))
		gate.after(0)
		stop = GoRun(ctx, db.Run)
		DeferCleanup(release)
		// The Drop is the first sync, and the mark that covers it is the second.
		Eventually(gate.reached.Load).Should(BeEquivalentTo(1))
		Eventually(gate.pass).Should(BeSent(struct{}{}))
		Eventually(func() [2]int64 {
			return [2]int64{gate.reached.Load(), gate.passed.Load()}
		}).Should(Equal([2]int64{2, 1}))
		stopped := make(chan error, 1)
		go func() { stopped <- stop() }()
		Eventually(func() int {
			return logs.FilterMessage(
				"removal of a deleted channel stopped with Run; the next Open " +
					"removes its directory",
			).FilterField(zap.Uint32("key", clock)).Len()
		}).Should(Equal(1))
		Expect(gate.passed.Load()).To(BeEquivalentTo(1))
		release()
		Eventually(stopped).Should(Receive(Succeed()))
		Expect(mem.Exists(dir)).To(BeTrue())

		Expect(db.Close(ctx)).To(Succeed())
		db = MustSucceed(
			cesium.Open(
				ctx,
				"",
				cesium.WithFS(mem), heldIdentity(mem),
				cesium.WithLogFileSize(minLogFileSize),
			),
		)
		Expect(mem.Exists(dir)).To(BeFalse())
		stop = GoRun(ctx, db.Run)
		Expect(db.Keys()).To(BeEmpty())
	})
})

var _ = Describe("Close on the pointer log", func() {
	It("Should end Run and Close only once the unlinks in flight end", func(
		ctx SpecContext,
	) {
		fs := newRemoveCountFS(xfs.NewMem())
		DeferCleanup(fs.freeRemoves)
		// A cap of two samples gives each session its own segment.
		db := openDBOnFS(
			ctx,
			fs,
			cesium.WithFileSizeCap(16*telem.Byte),
		)
		runCtx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		ran := make(chan error, 1)
		go func() { ran <- db.Run(runCtx) }()
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{idx, data}
		for _, start := range []telem.TimeStamp{10, 20} {
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Types:    testutil.Types(withIndex(idx, data, telem.Int64T)...),
				Start:    start * telem.SecondTS,
			}))
			mustWrite(ctx, w, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(start, start+1),
				telem.NewSeriesV[int64](1, 2),
			}))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
		}
		fs.arm()
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{data},
			nil,
			telem.TimeStamp(0).Range(15*telem.SecondTS),
		)).To(Succeed())
		Eventually(fs.c.entered).Should(BeClosed())
		cancel()
		closed := make(chan error, 1)
		go func() {
			runErr := <-ran
			closed <- xerrors.Join(runErr, db.Close(ctx))
		}()
		Consistently(closed).ShouldNot(Receive(), "an unlink is in flight")
		fs.freeRemoves()
		Eventually(closed).Should(Receive(BeNil()))
	})
})

// removeCountFS counts the removes of each segment file of its tree. Once armed, it
// holds each remove of a segment file until freeRemoves.
type removeCountFS struct {
	xfs.FS
	dir string
	c   *removeCount
}

type removeCount struct {
	mu      sync.Mutex
	removes map[string]int
	armed   bool
	// entered closes at the first remove that the hold keeps, and release frees them.
	entered, release chan struct{}
	enter, free      sync.Once
}

func newRemoveCountFS(fs xfs.FS) *removeCountFS {
	return &removeCountFS{FS: fs, c: &removeCount{
		removes: map[string]int{},
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}}
}

func (f *removeCountFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return &removeCountFS{FS: sub, dir: path.Join(f.dir, name), c: f.c}, nil
}

func (f *removeCountFS) Remove(name string) error {
	full := path.Join(f.dir, name)
	if !strings.HasSuffix(full, ".seg") {
		return f.FS.Remove(name)
	}
	f.c.mu.Lock()
	f.c.removes[full]++
	armed := f.c.armed
	f.c.mu.Unlock()
	if armed {
		f.c.enter.Do(func() { close(f.c.entered) })
		<-f.c.release
	}
	return f.FS.Remove(name)
}

// arm makes each later remove of a segment file wait for freeRemoves.
func (f *removeCountFS) arm() {
	f.c.mu.Lock()
	defer f.c.mu.Unlock()
	f.c.armed = true
}

// freeRemoves lets each held remove go on, and every later one pass.
func (f *removeCountFS) freeRemoves() {
	f.c.free.Do(func() { close(f.c.release) })
}

// counts returns the removes of each segment file.
func (f *removeCountFS) counts() map[string]int {
	f.c.mu.Lock()
	defer f.c.mu.Unlock()
	return maps.Clone(f.c.removes)
}

var _ = Describe("Delete on the pointer log, with a removal that fails as Run "+
	"stops", func() {
	It("Should send the failure to the error handler, and leave the key for the next "+
		"Open", func(ctx SpecContext) {
		var (
			mem     = xfs.NewMem()
			clock   = GenerateChannelKey()
			dir     = strconv.Itoa(int(clock))
			errHeld = xerrors.New("the held removal failed")
			hold    = removeHoldFS{
				FS:      mem,
				name:    dir + "/channel",
				err:     errHeld,
				held:    new(atomic.Bool),
				entered: make(chan struct{}, 1),
				fail:    make(chan struct{}),
			}
			fail   = sync.OnceFunc(func() { close(hold.fail) })
			failed = make(chan error, 8)
			db     = MustSucceed(cesium.Open(
				ctx,
				"",
				cesium.WithFS(hold), heldIdentity(hold),
				cesium.WithLogFileSize(minLogFileSize),
				cesium.WithErrorHandler(func(err error) { failed <- err }),
			))
			runCtx, cancel = context.WithCancel(ctx)
			stop           = GoRun(runCtx, db.Run)
		)
		DeferCleanup(func(ctx SpecContext) { Expect(db.Close(ctx)).To(Succeed()) })
		DeferCleanup(func() { Expect(stop()).To(Succeed()) })
		DeferCleanup(cancel)
		DeferCleanup(fail)
		clockCh := testutil.Channel{
			Key: clock, IsIndex: true, DataType: telem.TimestampT,
		}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{clock},
			Clock:    clock,
			Types:    testutil.Types(clockCh),
			Start:    10 * telem.SecondTS,
		}))
		mustWrite(ctx, w, telem.UnaryFrame(clock, telem.NewSeriesSecondsTSV(10)))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(db.Delete([]cesium.ChannelKey{clock})).To(Succeed())
		Eventually(hold.entered).Should(Receive())
		cancel()
		fail()
		Expect(stop()).To(Succeed())
		Expect(failed).To(Receive(SatisfyAll(
			MatchError(errHeld),
			beMarked(cesium.ErrRemoveFailed),
			MatchError(ContainSubstring(
				"failed to remove the files of a deleted channel",
			)),
		)))

		Expect(db.Close(ctx)).To(Succeed())
		db = MustSucceed(
			cesium.Open(
				ctx,
				"",
				cesium.WithFS(mem), heldIdentity(mem),
				cesium.WithLogFileSize(minLogFileSize),
			),
		)
		stop = GoRun(ctx, db.Run)
		Eventually(db.Keys).Should(BeEmpty())
		Eventually(
			mem.Exists,
		).WithArguments(dir).
			WithTimeout(10 * time.Second).
			Should(BeFalse())
	})
})

var _ = Describe("Delete on the pointer log, with a failed removal", func() {
	DescribeTable(
		"Should remove the files at a repeat Delete of the key",
		func(ctx SpecContext, file string) {
			var (
				mem       = xfs.NewMem()
				key       = GenerateChannelKey()
				dir       = strconv.Itoa(int(key))
				errRemove = xerrors.New("the removal failed")
				fail      = make(chan struct{})
				failed    = make(chan error, 8)
			)
			close(fail)
			db := MustSucceed(cesium.Open(
				ctx,
				"",
				cesium.WithFS(removeHoldFS{
					FS:      mem,
					name:    dir + file,
					err:     errRemove,
					held:    new(atomic.Bool),
					entered: make(chan struct{}, 1),
					fail:    fail,
				}),
				cesium.WithLogFileSize(minLogFileSize),
				cesium.WithErrorHandler(func(err error) { failed <- err }),
			))
			stop := GoRun(ctx, db.Run)
			DeferCleanup(func(ctx SpecContext) { Expect(db.Close(ctx)).To(Succeed()) })
			DeferCleanup(func() { Expect(stop()).To(Succeed()) })
			keyCh := testutil.Channel{
				Key: key, IsIndex: true, DataType: telem.TimestampT,
			}
			stamp := telem.UnaryFrame(key, telem.NewSeriesSecondsTSV(10))
			Expect(write(ctx, db, 10*telem.SecondTS, stamp, keyCh)).To(Succeed())
			Expect(db.Delete([]cesium.ChannelKey{key})).To(Succeed())
			Eventually(failed).Should(Receive(SatisfyAll(
				MatchError(errRemove),
				beMarked(cesium.ErrRemoveFailed),
				MatchError(ContainSubstring(
					"failed to remove the files of a deleted channel",
				)),
			)))
			Expect(mem.Exists(dir)).To(BeTrue())
			Expect(db.Delete([]cesium.ChannelKey{key})).To(Succeed())
			Eventually(db.Keys).Should(BeEmpty())
			Expect(mem.Exists(dir)).To(BeFalse())
			Expect(write(ctx, db, 10*telem.SecondTS, stamp, keyCh)).To(Succeed())
			Expect(failed).ToNot(Receive())
		},
		Entry("after its Drop, which leaves the key torn", ""),
		Entry("before its Drop, which keeps its intent", "/channel"),
	)
})

var _ = Describe("Delete on the pointer log, with a removal that fails after its "+
	"Drop", func() {
	It("Should leave the key out of torn and free to create when the root sync "+
		"after the removal of its directory fails", func(ctx SpecContext) {
		var (
			mem    = xfs.NewMem()
			key    = GenerateChannelKey()
			dir    = strconv.Itoa(int(key))
			failed = make(chan error, 8)
		)
		db := MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(
				syncRefuseFS{FS: mem, target: dir, removed: &atomic.Bool{}},
			),
			heldIdentity(mem),
			cesium.WithErrorHandler(func(err error) { failed <- err }),
			cesium.WithLogFileSize(minLogFileSize),
		))
		stop := GoRun(ctx, db.Run)
		DeferCleanup(func(ctx SpecContext) { Expect(db.Close(ctx)).To(Succeed()) })
		DeferCleanup(func() { Expect(stop()).To(Succeed()) })
		keyCh := testutil.Channel{
			Key: key, IsIndex: true, DataType: telem.TimestampT,
		}
		stamp := telem.UnaryFrame(key, telem.NewSeriesSecondsTSV(10))
		Expect(write(ctx, db, 10*telem.SecondTS, stamp, keyCh)).To(Succeed())
		Expect(db.Delete([]cesium.ChannelKey{key})).To(Succeed())
		Eventually(failed).Should(Receive(SatisfyAll(
			MatchError(errSyncRefused),
			beMarked(cesium.ErrRemoveFailed),
		)))
		Expect(mem.Exists(dir)).To(BeFalse())
		// The error can come before Run ends the removal, and Keys lists the key as
		// deleted until then.
		Eventually(db.Keys).Should(BeEmpty())
		Expect(write(ctx, db, 10*telem.SecondTS, stamp, keyCh)).To(Succeed())
		Expect(db.Keys()).To(ConsistOf(HaveField("Key", key)))
	})
})

// removeHoldFS holds the first Remove of name until fail closes, then fails it with
// err. Each later Remove of name goes through.
type removeHoldFS struct {
	xfs.FS
	name    string
	err     error
	held    *atomic.Bool
	entered chan struct{}
	fail    chan struct{}
}

func (f removeHoldFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	f.FS = sub
	return f, nil
}

func (f removeHoldFS) Remove(name string) error {
	if name != f.name || !f.held.CompareAndSwap(false, true) {
		return f.FS.Remove(name)
	}
	select {
	case f.entered <- struct{}{}:
	default:
	}
	<-f.fail
	return f.err
}

// logGate holds each sync after the next n until pass lets one go or release closes.
// reached counts the syncs that it held, and passed the ones that it let go.
type logGate struct {
	armed   atomic.Bool
	left    atomic.Int64
	reached atomic.Int64
	passed  atomic.Int64
	pass    chan struct{}
	release chan struct{}
}

func (g *logGate) after(n int64) {
	g.left.Store(n)
	g.armed.Store(true)
}

func (g *logGate) wait() {
	if !g.armed.Load() || g.left.Add(-1) >= 0 {
		return
	}
	g.reached.Add(1)
	select {
	case <-g.pass:
	case <-g.release:
	}
	g.passed.Add(1)
}

// logGateFS holds at its gate the syncs of the log files it opens before the gate arms.
type logGateFS struct {
	xfs.FS
	gate *logGate
}

func (f logGateFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return logGateFS{FS: sub, gate: f.gate}, nil
}

func (f logGateFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || !strings.HasSuffix(name, ".log") || f.gate.armed.Load() {
		return file, err
	}
	return logGateFile{File: file, gate: f.gate}, nil
}

type logGateFile struct {
	xfs.File
	gate *logGate
}

func (f logGateFile) Sync() error {
	f.gate.wait()
	return f.File.Sync()
}

// heldClock holds its first read of the time after it is armed, until it is released.
type heldClock struct {
	xtime.Clock
	armed   atomic.Bool
	entered chan struct{}
	release chan struct{}
	open    func()
}

func newHeldClock() *heldClock {
	c := &heldClock{
		Clock:   xtime.Real,
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	c.open = sync.OnceFunc(func() { close(c.release) })
	return c
}

func (c *heldClock) Now() time.Time {
	if c.armed.CompareAndSwap(true, false) {
		close(c.entered)
		<-c.release
	}
	return c.Clock.Now()
}

var _ = Describe("Writer open on the pointer log, held after the read of its channels",
	func() {
		const stallTimeout = 5 * time.Second
		var (
			db     *cesium.DB
			clock  *heldClock
			idxKey cesium.ChannelKey
			opened chan error
		)
		BeforeEach(func() {
			DeferCleanup(func() { db, clock, opened = nil, nil, nil })
		})
		BeforeEach(func() { DeferCleanup(func() { db = nil }) })

		BeforeEach(func(ctx SpecContext) {
			clock = newHeldClock()
			db = mustOpenDBOnFS(
				ctx,
				xfs.NewMem(),
				cesium.WithClock(clock),
			)
			idxKey = GenerateChannelKey()
			idxCh := testutil.Channel{
				Key:      idxKey,
				IsIndex:  true,
				DataType: telem.TimestampT,
			}
			clock.armed.Store(true)
			opened = make(chan error, 1)
			finished := make(chan struct{})
			// The writer opens and closes after this node ends, and with it ctx.
			specCtx := GinkgoT().Context()
			go func() {
				defer close(finished)
				w, err := db.OpenWriter(specCtx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{idxKey},
					Clock:    idxKey,
					Types:    testutil.Types(idxCh),
				})
				if err == nil {
					err = w.Close(specCtx)
				}
				opened <- err
			}()
			Eventually(clock.entered).Should(BeClosed())
			DeferCleanup(func() {
				clock.open()
				Eventually(finished).Should(BeClosed())
			})
		})

		It("Should let an iterator open", func() {
			iterated := make(chan error, 1)
			go func() {
				it, err := db.OpenIterator(cesium.IteratorConfig{
					Bounds:   telem.TimeRangeMax,
					Channels: []cesium.ChannelKey{idxKey},
				})
				if err == nil {
					err = it.Close()
				}
				iterated <- err
			}()
			Eventually(iterated, stallTimeout).Should(Receive(Succeed()))
			clock.open()
			Eventually(opened).Should(Receive(Succeed()))
		})
	})

var _ = Describe("WithExecutor", func() {
	It("Should run the steps of the owners and the segment syncs on the executor", func(
		ctx SpecContext,
	) {
		var ran atomic.Int64
		db := MustOpenContext(cesium.Open(
			ctx,
			"",
			cesium.WithFS(xfs.NewMem()),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithExecutor(func(f func()) {
				ran.Add(1)
				go f()
			}),
		))
		StartRun(db.Run)
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{idx, data},
			Clock:    idx,
			Types:    testutil.Types(withIndex(idx, data, telem.Int64T)...),
			Start:    10 * telem.SecondTS,
		}))
		opened := ran.Load()
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{idx, data},
			[]telem.Series{telem.NewSeriesSecondsTSV(10), telem.NewSeriesV[int64](1)},
		), nil))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(10*telem.SecondTS + 1))
		committed := ran.Load()
		Expect(committed).To(BeNumerically(">", opened))
		Expect(w.Sync(ctx)).To(Succeed())
		Expect(ran.Load()).To(BeNumerically(">", committed))
		Expect(w.Close(ctx)).To(Succeed())
	})
})
