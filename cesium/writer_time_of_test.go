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
	"fmt"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Writers timed by a source", func() {
	var (
		db       *cesium.DB
		lease    *clockLease
		idx, src cesium.ChannelKey
		a, b, c  cesium.ChannelKey
		reports  chan error
		missing  cesium.ChannelKey
		chs      []testutil.Channel
	)
	// openDB opens db on root and records idx as an index.
	openDB := func(ctx context.Context, root xfs.FS, opts ...cesium.Option) {
		GinkgoHelper()
		db = mustOpenDBOnFS(ctx, root, append([]cesium.Option{
			cesium.WithClockKeys(lease.take),
			cesium.WithErrorHandler(func(err error) { reports <- err }),
		}, opts...)...)
		db.SetRecordedClocks([]cesium.ChannelKey{idx})
	}
	BeforeEach(func(ctx SpecContext) {
		lease, reports = &clockLease{}, make(chan error, 64)
		idx, src = GenerateChannelKey(), GenerateChannelKey()
		a, b, c = GenerateChannelKey(), GenerateChannelKey(), GenerateChannelKey()
		missing = GenerateChannelKey()
		chs = []testutil.Channel{
			{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			{Key: src, Index: idx, DataType: telem.Int64T},
			{Key: a, Index: idx, DataType: telem.Int64T},
			{Key: b, Index: idx, DataType: telem.Int64T},
			{Key: c, Index: idx, DataType: telem.Int64T},
		}
		openDB(ctx, xfs.NewMem())
	})
	seconds := func(s ...telem.TimeStamp) []int64 {
		v := make([]int64, len(s))
		for i, x := range s {
			v[i] = int64(x)
		}
		return v
	}
	// sourceFrame holds the stamps of s under clock, and s as the samples of src.
	sourceFrame := func(clock cesium.ChannelKey, s ...telem.TimeStamp) cesium.Frame {
		return telem.MultiFrame(
			[]cesium.ChannelKey{clock, src},
			[]telem.Series{
				// NewSeriesSecondsTSV scales the slice that it gets.
				telem.NewSeriesSecondsTSV(slices.Clone(s)...),
				telem.NewSeriesV(seconds(s...)...),
			},
		)
	}
	// openSource opens a writer of idx and src from the second at.
	openSource := func(ctx context.Context, at telem.TimeStamp) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx, src},
			Start:    at * telem.SecondTS,
		}))
	}
	// stamp writes the seconds s to w, a writer of src on clock, and commits them.
	stamp := func(
		ctx context.Context,
		w *cesium.Writer,
		clock cesium.ChannelKey,
		s ...telem.TimeStamp,
	) {
		GinkgoHelper()
		MustSucceed2(w.Write(ctx, sourceFrame(clock, s...), nil))
		MustSucceed2(w.Commit(ctx, nil))
	}
	// writeSource writes src on idx at the seconds s in one session.
	writeSource := func(ctx context.Context, s ...telem.TimeStamp) {
		GinkgoHelper()
		w := openSource(ctx, s[0])
		stamp(ctx, w, idx, s...)
		Expect(w.Close(ctx)).To(Succeed())
	}
	// writePicked writes src at the seconds s in one session on the clock that the
	// open picks, and returns that clock.
	writePicked := func(ctx context.Context, s ...telem.TimeStamp) cesium.ChannelKey {
		GinkgoHelper()
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:  testutil.Types(chs...),
			Groups: []cesium.Group{{Keys: []cesium.ChannelKey{src}}},
			Start:  s[0] * telem.SecondTS,
		}))
		clock := w.Clocks()[0]
		stamp(ctx, w, clock, s...)
		Expect(w.Close(ctx)).To(Succeed())
		return clock
	}
	timeOf := func(at telem.TimeStamp, keys ...cesium.ChannelKey) cesium.WriterConfig {
		return cesium.WriterConfig{
			Types:  testutil.Types(chs...),
			Groups: []cesium.Group{{TimeOf: src, Keys: keys}},
			Start:  at * telem.SecondTS,
		}
	}
	openTimeOf := func(
		ctx context.Context,
		at telem.TimeStamp,
		keys ...cesium.ChannelKey,
	) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, timeOf(at, keys...)))
	}
	// values holds v as the samples of each of keys.
	values := func(keys []cesium.ChannelKey, v ...int64) cesium.Frame {
		series := make([]telem.Series, len(keys))
		for i := range keys {
			series[i] = telem.NewSeriesV(v...)
		}
		return telem.MultiFrame(keys, series)
	}
	read := func(ctx context.Context, key cesium.ChannelKey) []telem.Series {
		GinkgoHelper()
		return MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key).Series
	}
	// matchPlaced matches series that hold v at the alignment and time range of the
	// stamps of source, with no other series.
	matchPlaced := func(source telem.Series, v ...int64) OmegaMatcher {
		return SatisfyAll(
			MatchSeriesDataV(v...),
			HaveField("Alignment", source.Alignment),
			HaveField("TimeRange", source.TimeRange),
		)
	}
	sec := func(s telem.TimeStamp) telem.TimeStamp { return s * telem.SecondTS }
	noSample := func() OmegaMatcher {
		return SatisfyAll(
			MatchError(cesium.ErrNoSampleAtStart),
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("channel <%d>", src)),
		)
	}

	It("Should store the samples of each key at the stamps of the source, from the "+
		"sample at start", func(ctx SpecContext) {
		writeSource(ctx, 10, 11, 12, 13)
		source := read(ctx, src)[0]
		keys := []cesium.ChannelKey{a, b, c}
		w := openTimeOf(ctx, 11, keys...)
		Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{idx}))
		written, _ := MustSucceed2(w.Write(ctx, values(keys, 1, 2), nil))
		for _, key := range keys {
			s := written.Get(key).Series
			Expect(s).To(HaveLen(1))
			Expect(s[0].Alignment).To(Equal(source.Alignment.AddSamples(1)))
			Expect(s[0].Clock).To(Equal(idx))
		}
		written, _ = MustSucceed2(w.Write(ctx, values(keys, 3), nil))
		Expect(written.Get(a).Series[0].Alignment).
			To(Equal(source.Alignment.AddSamples(3)))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(sec(13) + 1))
		Expect(w.Close(ctx)).To(Succeed())
		for _, key := range keys {
			stored := read(ctx, key)
			Expect(stored).To(HaveLen(1))
			Expect(stored[0]).To(MatchSeriesDataV[int64](1, 2, 3))
			Expect(stored[0].Alignment).To(Equal(source.Alignment.AddSamples(1)))
			Expect(stored[0].TimeRange).To(Equal(sec(11).Range(sec(13) + 1)))
		}
		Expect(reports).ToNot(Receive())
	})

	It("Should name the source in the report of the samples that it drops", func(
		ctx SpecContext,
	) {
		writeSource(ctx, 10)
		w := openTimeOf(ctx, 10, a)
		MustSucceed2(w.Write(ctx, values([]cesium.ChannelKey{a}, 1, 2, 3), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(SatisfyAll(
			MatchError(cesium.ErrSamplesDropped),
			MatchError(fmt.Sprintf(
				"channel <%d>: count 2: dropped samples with no timestamps from "+
					"channel <%d>: write and commit its samples before you close "+
					"this writer",
				a,
				src,
			)),
		))
	})

	It("Should name the source in the refusal of a write past the samples that it "+
		"keeps", func(ctx SpecContext) {
		openDB(ctx, xfs.NewMem(), cesium.WithLogDeleteReserve(log.MinDeleteReserve))
		source := openSource(ctx, 10)
		w := openTimeOf(ctx, 10, a)
		const samples = 4096
		var err error
		for range 64 {
			if _, _, err = w.Write(
				ctx, values([]cesium.ChannelKey{a}, make([]int64, samples)...), nil,
			); err != nil {
				break
			}
		}
		Expect(err).To(SatisfyAll(
			MatchError(cesium.ErrSamplesDropped),
			MatchError(fmt.Sprintf(
				"channel <%d>: count %d: refused samples with no timestamps from "+
					"channel <%d>: the writer keeps no more such samples; write and "+
					"commit its samples before you write more",
				a,
				samples,
				src,
			)),
		))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(source.Close(ctx)).To(Succeed())
	})

	It("Should name the channel that a frame leaves out, and no clock", func(
		ctx SpecContext,
	) {
		writeSource(ctx, 10, 11)
		w := openTimeOf(ctx, 10, a, b)
		refused := MatchError(ContainSubstring(
			"channel <%d>: frame has no series for the channel, but has one for a "+
				"channel that shares its timestamps",
			b,
		))
		Expect(w.Write(ctx, values([]cesium.ChannelKey{a}, 1), nil)).
			Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			refused,
			Not(MatchError(ContainSubstring("channel <%d>", idx))),
		))
		Expect(w.Close(ctx)).To(refused)
	})

	It("Should find the sample at start in a part", func(ctx SpecContext) {
		root := xfs.NewMem()
		now := timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
		watch, taken := watchHeads()
		openDB(ctx, root, cesium.WithClock(now), watch, cesium.WithPartSize(1))
		writeSource(ctx, 10, 11, 12)
		source := read(ctx, src)[0]
		switchTwice(now, taken)
		Expect(root.Exists(partFile)).To(BeTrue())
		w := openTimeOf(ctx, 11, a)
		MustSucceed2(w.Write(ctx, values([]cesium.ChannelKey{a}, 1, 2), nil))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(sec(12) + 1))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(read(ctx, a)).To(ConsistOf(SatisfyAll(
			MatchSeriesDataV[int64](1, 2),
			HaveField("Alignment", source.Alignment.AddSamples(1)),
		)))
		Expect(reports).ToNot(Receive())
	})

	It("Should return the error of a part of the source that it cannot read",
		func(ctx SpecContext) {
			bad := &unreadFS{FS: xfs.NewMem()}
			now := timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
			watch, taken := watchHeads()
			openDB(ctx, bad, cesium.WithClock(now), watch, cesium.WithPartSize(1))
			writeSource(ctx, 10, 11, 12)
			switchTwice(now, taken)
			Expect(bad.Exists(partFile)).To(BeTrue())
			bad.fail(partFile)
			// The state forgets the segments on a step after the head, so wait until a
			// read needs the part. The failed read leaves nothing in the part cache.
			Eventually(func() error {
				_, err := db.Read(ctx, telem.TimeRangeMax, src)
				return err
			}).Should(MatchError(errPartRead))
			Expect(db.OpenWriter(ctx, timeOf(11, a))).Error().To(SatisfyAll(
				MatchError(cesium.ErrPartReadFailed),
				Not(MatchError(validate.ErrValidation)),
			))
			bad.fail("")
			Expect(
				MustSucceed(db.OpenWriter(ctx, timeOf(11, a))).Close(ctx),
			).To(Succeed())
		})

	DescribeTable("Should follow the source to each clock that it moves to, split "+
		"the commit there, and keep the clock of start in Clocks", func(
		ctx SpecContext,
		back, unstored bool,
	) {
		writeSource(ctx, 10, 11)
		moved := writePicked(ctx, 12, 13)
		Expect(moved).ToNot(Equal(idx))
		clocks := []cesium.ChannelKey{idx, moved}
		v := []int64{1, 2, 3, 4}
		if back {
			writeSource(ctx, 14, 15)
			clocks = append(clocks, idx)
			v = append(v, 5, 6)
		}
		sources := read(ctx, src)
		Expect(sources).To(HaveLen(len(clocks)))
		cfg := timeOf(10, a)
		cfg.Unstored = unstored
		w := MustSucceed(db.OpenWriter(ctx, cfg))
		written, _ := MustSucceed2(
			w.Write(ctx, values([]cesium.ChannelKey{a}, v...), nil),
		)
		streamed := written.Get(a).Series
		Expect(streamed).To(HaveLen(len(clocks)))
		for i, s := range streamed {
			Expect(s.Alignment).To(Equal(sources[i].Alignment))
			Expect(s.Clock).To(Equal(clocks[i]))
		}
		Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{idx}))
		last := sources[len(sources)-1].TimeRange.End
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(last))
		Expect(w.Close(ctx)).To(Succeed())
		stored := read(ctx, a)
		if unstored {
			Expect(stored).To(BeEmpty())
		} else {
			Expect(stored).To(HaveLen(len(clocks)))
			for i := range clocks {
				Expect(stored[i]).To(matchPlaced(sources[i], v[2*i], v[2*i+1]))
			}
		}
		Expect(reports).ToNot(Receive())
	},
		Entry("to a clock that the open of the source picks", false, false),
		Entry("to a picked clock, and back at the next open on the index", true, false),
		Entry("to a picked clock, with no samples stored", false, true),
		Entry("to a picked clock and back, with no samples stored", true, true),
	)

	It("Should write a frame that moves to another clock once a Sync of the writer "+
		"lands", func(ctx SpecContext) {
		hold := &syncHold{held: make(chan struct{}), release: make(chan struct{})}
		release := sync.OnceFunc(func() { close(hold.release) })
		DeferCleanup(release)
		openDB(ctx, holdSyncFS{FS: xfs.NewMem(), h: hold})
		writeSource(ctx, 10, 11)
		moved := writePicked(ctx, 12, 13)
		Expect(moved).ToNot(Equal(idx))
		sources := read(ctx, src)
		Expect(sources).To(HaveLen(2))
		w := openTimeOf(ctx, 10, a)
		MustSucceed2(w.Write(ctx, values([]cesium.ChannelKey{a}, 1, 2), nil))
		MustSucceed2(w.Commit(ctx, nil))
		hold.armed.Store(true)
		synced := make(chan error, 1)
		go func() { synced <- w.Sync(ctx) }()
		Eventually(hold.held).Should(BeClosed())
		written := make(chan error, 1)
		go func() {
			_, _, err := w.Write(ctx, values([]cesium.ChannelKey{a}, 3, 4), nil)
			written <- err
		}()
		Consistently(written).WithTimeout(100 * time.Millisecond).ShouldNot(Receive())
		release()
		Eventually(synced).Should(Receive(Succeed()))
		Eventually(written).Should(Receive(Succeed()))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(sources[1].TimeRange.End))
		Expect(w.Close(ctx)).To(Succeed())
		stored := read(ctx, a)
		Expect(stored).To(HaveLen(2))
		Expect(stored[0]).To(matchPlaced(sources[0], 1, 2))
		Expect(stored[1]).To(matchPlaced(sources[1], 3, 4))
		Expect(reports).ToNot(Receive())
	})

	It("Should refuse a frame that moves to another clock when the Sync of the group "+
		"that it waits for fails, while the Sync goes on to the next group",
		func(ctx SpecContext) {
			var faults syncFaults
			openDB(ctx, syncFaultFS{FS: xfs.NewMem(), faults: &faults})
			// hold holds each segment sync from now until its release.
			hold := func() (*syncHold, func()) {
				h := &syncHold{held: make(chan struct{}), release: make(chan struct{})}
				release := sync.OnceFunc(func() { close(h.release) })
				DeferCleanup(func() {
					release()
					faults.segmentHold.Store(nil)
				})
				h.armed.Store(true)
				faults.segmentHold.Store(h)
				return h, release
			}
			d := GenerateChannelKey()
			chs = append(chs, testutil.Channel{Key: d, DataType: telem.Int64T})
			writeSource(ctx, 10, 11)
			Expect(writePicked(ctx, 12, 13)).ToNot(Equal(idx))
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types: testutil.Types(chs...),
				Groups: []cesium.Group{
					{TimeOf: src, Keys: []cesium.ChannelKey{a}},
					{Keys: []cesium.ChannelKey{d}},
				},
				Start: sec(10),
			}))
			clock := w.Clocks()[1]
			frame := func(v []int64, stamps ...telem.TimeStamp) cesium.Frame {
				return telem.MultiFrame(
					[]cesium.ChannelKey{a, clock, d},
					[]telem.Series{
						telem.NewSeriesV(v...),
						telem.NewSeriesSecondsTSV(stamps...),
						telem.NewSeriesV(v...),
					},
				)
			}
			MustSucceed2(w.Write(ctx, frame([]int64{1, 2}, 10, 11), nil))
			MustSucceed2(w.Commit(ctx, nil))
			first, releaseFirst := hold()
			synced := make(chan error, 1)
			go func() { synced <- w.Sync(ctx) }()
			Eventually(first.held).Should(BeClosed())
			written := make(chan error, 1)
			go func() {
				_, _, err := w.Write(ctx, frame([]int64{3, 4}, 12, 13), nil)
				written <- err
			}()
			Consistently(written).WithTimeout(100 * time.Millisecond).
				ShouldNot(Receive())
			// The Sync of the second group holds with the writer free, so the frame
			// goes on before the Sync can break the writer.
			second, releaseSecond := hold()
			faults.segmentSyncs.Store(true)
			releaseFirst()
			Eventually(second.held).Should(BeClosed())
			faults.segmentSyncs.Store(false)
			Eventually(written).Should(Receive(MatchError(errSyncFault)))
			releaseSecond()
			Eventually(synced).Should(Receive(MatchError(errSyncFault)))
			Expect(w.Close(ctx)).To(MatchError(errSyncFault))
			Expect(read(ctx, a)).To(BeEmpty())
			Eventually(reports).Should(Receive(MatchError(errSyncFault)))
		})

	It(
		"Should keep the commits of a writer that closes while the writer of its stamps "+
			"closes another group",
		func(ctx SpecContext) {
			first := GenerateChannelKey()
			chs = append(chs, testutil.Channel{Key: first, DataType: telem.Int64T})
			open := func(groups ...cesium.Group) *cesium.Writer {
				GinkgoHelper()
				return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Types:  testutil.Types(chs...),
					Groups: groups,
					Start:  sec(10),
				}))
			}
			// The first group of source needs the stamps of first, which their own
			// writer has not synced, so the Close of source holds in SyncClock before
			// it closes the group of src.
			stamps := open(cesium.Group{Keys: []cesium.ChannelKey{first}})
			other := stamps.Clocks()[0]
			mustWrite(ctx, stamps, telem.MultiFrame(
				[]cesium.ChannelKey{other, first},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(10, 11),
					telem.NewSeriesV[int64](10, 11),
				},
			))
			MustSucceed2(stamps.Commit(ctx, nil))
			entered, resume := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(resume) })
			DeferCleanup(release)
			source := open(
				cesium.Group{
					TimeOf: first,
					Keys:   []cesium.ChannelKey{c},
					SyncClock: func(ctx context.Context) error {
						close(entered)
						<-resume
						return stamps.SyncClock(ctx, other)
					},
				},
				cesium.Group{Keys: []cesium.ChannelKey{src}},
			)
			clock := source.Clocks()[1]
			MustSucceed2(source.Write(
				ctx,
				sourceFrame(clock, 10, 11).Append(c, telem.NewSeriesV[int64](1, 2)),
				nil,
			))
			MustSucceed2(source.Commit(ctx, nil))
			w := open(cesium.Group{
				TimeOf: src,
				Keys:   []cesium.ChannelKey{a},
				SyncClock: func(ctx context.Context) error {
					return errors.Skip(
						source.SyncClock(ctx, clock),
						cesium.ErrWriterClosed,
					)
				},
			})
			MustSucceed2(w.Write(ctx, values([]cesium.ChannelKey{a}, 5, 6), nil))
			MustSucceed2(w.Commit(ctx, nil))
			closed := make(chan error, 1)
			go func() { closed <- source.Close(ctx) }()
			Eventually(entered).Should(BeClosed())
			Expect(w.Close(ctx)).To(Succeed())
			release()
			Eventually(closed).Should(Receive(Succeed()))
			Expect(source.SyncClock(ctx, clock)).To(MatchError(cesium.ErrWriterClosed))
			Expect(stamps.Close(ctx)).To(Succeed())
			for key, want := range map[cesium.ChannelKey][]int64{
				a: {5, 6}, c: {1, 2}, src: seconds(10, 11),
			} {
				Expect(
					DataOf(MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key)),
				).
					To(Equal(telem.NewSeries(want).Data))
			}
		},
	)

	It("Should close two writers at once that each write against stamps of the other",
		func(ctx SpecContext) {
			first := GenerateChannelKey()
			chs = append(chs, testutil.Channel{Key: first, DataType: telem.Int64T})
			at := func(
				clock, key cesium.ChannelKey,
				s ...telem.TimeStamp,
			) cesium.Frame {
				return telem.MultiFrame([]cesium.ChannelKey{clock, key}, []telem.Series{
					telem.NewSeriesSecondsTSV(slices.Clone(s)...),
					telem.NewSeriesV(seconds(s...)...),
				})
			}
			// before claims first while one opens against its stamps. It closes then,
			// so that two continues its clock.
			before := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:  testutil.Types(chs...),
				Groups: []cesium.Group{{Keys: []cesium.ChannelKey{first}}},
				Start:  sec(5),
			}))
			mustWrite(ctx, before, at(before.Clocks()[0], first, 5))
			MustSucceed2(before.Commit(ctx, nil))
			// open opens a writer of own on a clock of its own, and of key at the
			// stamps of source, which *peer writes on the first of its clocks.
			open := func(
				own cesium.ChannelKey,
				peer **cesium.Writer,
				source, key cesium.ChannelKey,
			) *cesium.Writer {
				GinkgoHelper()
				return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Types: testutil.Types(chs...),
					Groups: []cesium.Group{
						{Keys: []cesium.ChannelKey{own}},
						{
							TimeOf: source,
							Keys:   []cesium.ChannelKey{key},
							SyncClock: func(ctx context.Context) error {
								return errors.Skip(
									(*peer).SyncClock(ctx, (*peer).Clocks()[0]),
									cesium.ErrWriterClosed,
								)
							},
						},
					},
					Start: sec(10),
				}))
			}
			var one, two *cesium.Writer
			one = open(src, &two, first, c)
			Expect(before.Close(ctx)).To(Succeed())
			two = open(first, &one, src, a)
			Expect(two.Clocks()[0]).To(Equal(before.Clocks()[0]))
			mustWrite(ctx, one, at(one.Clocks()[0], src, 10, 11))
			MustSucceed2(one.Commit(ctx, nil))
			mustWrite(ctx, two, at(two.Clocks()[0], first, 10, 11).
				Append(a, telem.NewSeriesV[int64](5, 6)))
			MustSucceed2(two.Commit(ctx, nil))
			mustWrite(ctx, one, values([]cesium.ChannelKey{c}, 1, 2))
			MustSucceed2(one.Commit(ctx, nil))
			closed := make(chan error, 2)
			for _, w := range []*cesium.Writer{one, two} {
				go func() { closed <- w.Close(ctx) }()
			}
			for range 2 {
				Eventually(closed, 10*time.Second).Should(Receive(Succeed()))
			}
			for key, want := range map[cesium.ChannelKey][]int64{
				a: {5, 6}, c: {1, 2}, src: {10, 11},
			} {
				Expect(
					DataOf(MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key)),
				).To(Equal(telem.NewSeries(want).Data))
			}
		})

	It("Should fail a Sync that waits for stamps when a frame beside it moves to "+
		"another clock and takes back the commits that the Sync was to make durable",
		func(ctx SpecContext) {
			var faults syncFaults
			openDB(ctx, syncFaultFS{FS: xfs.NewMem(), faults: &faults})
			writeSource(ctx, 6, 7)
			Expect(writePicked(ctx, 12, 13)).ToNot(Equal(idx))
			source := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
				Clock:    idx,
				Channels: []cesium.ChannelKey{idx, src},
				Start:    sec(10),
				Bounded:  true,
			}))
			// The stamps of the first frame stay not durable until source syncs.
			stamp(ctx, source, idx, 10, 11)
			entered, resume := make(chan struct{}), make(chan struct{})
			var calls atomic.Int32
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types: testutil.Types(chs...),
				Groups: []cesium.Group{{
					TimeOf: src,
					Keys:   []cesium.ChannelKey{a},
					// The first call holds the Sync with the writer free, until the
					// frame that moves has failed.
					SyncClock: func(ctx context.Context) error {
						if calls.Add(1) == 1 {
							close(entered)
							select {
							case <-resume:
							case <-ctx.Done():
							}
						}
						return nil
					},
				}},
				Start: sec(10),
			}))
			MustSucceed2(w.Write(ctx, values([]cesium.ChannelKey{a}, 1, 2), nil))
			MustSucceed2(w.Commit(ctx, nil))
			synced := make(chan error, 1)
			go func() { synced <- w.Sync(ctx) }()
			Eventually(entered).Should(BeClosed())
			written := make(chan error, 1)
			go func() {
				_, _, err := w.Write(ctx, values([]cesium.ChannelKey{a}, 3, 4), nil)
				written <- err
			}()
			Eventually(calls.Load).Should(BeEquivalentTo(2))
			// The log sync of source holds after its segment syncs, so only the sync of
			// the move meets the fault.
			hold := &syncHold{held: make(chan struct{}), release: make(chan struct{})}
			release := sync.OnceFunc(func() { close(hold.release) })
			DeferCleanup(func() {
				release()
				faults.logHold.Store(nil)
			})
			hold.armed.Store(true)
			faults.logHold.Store(hold)
			sourced := make(chan error, 1)
			go func() { sourced <- source.Sync(ctx) }()
			Eventually(hold.held).Should(BeClosed())
			faults.segmentSyncs.Store(true)
			release()
			Eventually(sourced).Should(Receive(Succeed()))
			Eventually(written).Should(Receive(MatchError(errSyncFault)))
			faults.segmentSyncs.Store(false)
			close(resume)
			Eventually(synced).Should(Receive(MatchError(errSyncFault)))
			Expect(w.Close(ctx)).To(MatchError(errSyncFault))
			Expect(source.Close(ctx)).To(Succeed())
			Expect(read(ctx, a)).To(BeEmpty())
			Eventually(reports).Should(Receive(MatchError(errSyncFault)))
		})

	It(
		"Should refuse a frame, and store none of it, when a Takeover takes the keys of "+
			"another group while the frame waits for a Sync to move to another clock",
		func(ctx SpecContext) {
			hold := &syncHold{
				dirs:    []string{strconv.FormatUint(uint64(a), 10)},
				held:    make(chan struct{}),
				release: make(chan struct{}),
			}
			release := sync.OnceFunc(func() { close(hold.release) })
			DeferCleanup(release)
			openDB(ctx, holdSyncFS{FS: xfs.NewMem(), h: hold})
			d := GenerateChannelKey()
			chs = append(chs, testutil.Channel{Key: d, DataType: telem.Int64T})
			writeSource(ctx, 10, 11)
			moved := writePicked(ctx, 12, 13)
			Expect(moved).ToNot(Equal(idx))
			sources := read(ctx, src)
			Expect(sources).To(HaveLen(2))
			plain := cesium.Group{Keys: []cesium.ChannelKey{d}}
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types: testutil.Types(chs...),
				Groups: []cesium.Group{
					{TimeOf: src, Keys: []cesium.ChannelKey{a}},
					plain,
				},
				Start: sec(10),
			}))
			clock := w.Clocks()[1]
			next := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:      testutil.Types(chs...),
				Groups:     []cesium.Group{plain},
				Start:      sec(20),
				Inheriting: true,
				Holder:     "next",
			}))
			frame := func(v []int64, stamps ...telem.TimeStamp) cesium.Frame {
				return telem.MultiFrame(
					[]cesium.ChannelKey{a, clock, d},
					[]telem.Series{
						telem.NewSeriesV(v...),
						telem.NewSeriesSecondsTSV(stamps...),
						telem.NewSeriesV(v...),
					},
				)
			}
			MustSucceed2(w.Write(ctx, frame([]int64{1, 2}, 10, 11), nil))
			hold.armed.Store(true)
			synced := make(chan error, 1)
			go func() { synced <- w.Sync(ctx) }()
			Eventually(hold.held).Should(BeClosed())
			written := make(chan error, 1)
			go func() {
				_, _, err := w.Write(ctx, frame([]int64{3, 4}, 12, 13), nil)
				written <- err
			}()
			// The plan of the move commits the samples of a before it waits.
			Eventually(func() int { return len(read(ctx, a)) }).Should(Equal(1))
			handed := make(chan error, 1)
			go func() { handed <- db.Takeover(ctx, w, next, d) }()
			Eventually(handed).Should(Receive(Succeed()))
			Expect(written).ToNot(Receive())
			release()
			Eventually(synced).Should(Receive(Succeed()))
			Eventually(written).Should(Receive(SatisfyAll(
				MatchError(ContainSubstring("held by another writer")),
				WithTransform(func(err error) []any {
					h, _ := errors.AsType[cesium.HeldError](err)
					return h.Holders
				}, ConsistOf("next")),
			)))
			MustSucceed2(w.Write(ctx, values([]cesium.ChannelKey{a}, 3, 4), nil))
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(sources[1].TimeRange.End))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(next.Close(ctx)).To(Succeed())
			stored := read(ctx, a)
			Expect(stored).To(HaveLen(2))
			Expect(stored[0]).To(matchPlaced(sources[0], 1, 2))
			Expect(stored[1]).To(matchPlaced(sources[1], 3, 4))
			plainData := read(ctx, d)
			Expect(plainData).To(HaveLen(1))
			Expect(plainData[0]).To(MatchSeriesDataV[int64](1, 2))
			Expect(plainData[0].TimeRange).To(Equal(sec(10).Range(sec(11) + 1)))
			Expect(reports).ToNot(Receive())
		},
	)

	// pending opens a bounded writer of src from the second s[0], on idx or else on the
	// clock that the open picks, and commits the stamps s with no sync.
	pending := func(ctx context.Context, onIdx bool, s ...telem.TimeStamp) *cesium.Writer {
		GinkgoHelper()
		cfg := cesium.WriterConfig{
			Types:   testutil.Types(chs...),
			Start:   s[0] * telem.SecondTS,
			Bounded: true,
		}
		if onIdx {
			cfg.Clock, cfg.Channels = idx, []cesium.ChannelKey{idx, src}
		} else {
			cfg.Groups = []cesium.Group{{Keys: []cesium.ChannelKey{src}}}
		}
		w := MustSucceed(db.OpenWriter(ctx, cfg))
		stamp(ctx, w, w.Clocks()[0], s...)
		return w
	}

	DescribeTable(
		"Should wait for the stamps of each clock that a write leaves before "+
			"it writes, keep the writer open with nothing written when the wait ends at "+
			"its context, and write at a retry once the stamps are durable",
		func(
			ctx SpecContext,
			setup func(ctx context.Context) *cesium.Writer,
			v []int64,
		) {
			unsynced := setup(ctx)
			sources := read(ctx, src)
			w := openTimeOf(ctx, 10, a)
			short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
			defer cancel()
			Expect(w.Write(short, values([]cesium.ChannelKey{a}, v...), nil)).
				Error().To(SatisfyAll(
				MatchError(context.DeadlineExceeded),
				MatchError(ContainSubstring("has not made the stamps")),
			))
			Expect(read(ctx, a)).To(BeEmpty())
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(sec(10)))
			Expect(unsynced.Sync(ctx)).To(Succeed())
			written, _ := MustSucceed2(
				w.Write(ctx, values([]cesium.ChannelKey{a}, v...), nil),
			)
			Expect(written.Get(a).Series).To(HaveLen(len(sources)))
			last := sources[len(sources)-1].TimeRange.End
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(last))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(unsynced.Close(ctx)).To(Succeed())
			stored := read(ctx, a)
			Expect(stored).To(HaveLen(len(sources)))
			for i := range sources {
				Expect(stored[i]).To(matchPlaced(sources[i], v[2*i], v[2*i+1]))
			}
		},
		Entry("on the clock of start", SpecTimeout(10*time.Second), func(
			ctx context.Context,
		) *cesium.Writer {
			w := pending(ctx, true, 10, 11)
			writePicked(ctx, 12, 13)
			return w
		}, []int64{1, 2, 3, 4}),
		Entry("on a clock that the frame moves to and leaves again",
			SpecTimeout(10*time.Second), func(ctx context.Context) *cesium.Writer {
				writeSource(ctx, 10, 11)
				w := pending(ctx, false, 12, 13)
				writeSource(ctx, 14, 15)
				return w
			}, []int64{1, 2, 3, 4, 5, 6}),
	)

	It("Should move to the new clock at once, even when an open writer of the old "+
		"clock can still stamp the gap", func(ctx SpecContext) {
		s := pending(ctx, true, 10, 11)
		Expect(s.Sync(ctx)).To(Succeed())
		writePicked(ctx, 13, 14)
		w := openTimeOf(ctx, 10, a)
		MustSucceed2(w.Write(ctx, values([]cesium.ChannelKey{a}, 1, 2, 3), nil))
		stamp(ctx, s, idx, 12)
		Expect(s.Close(ctx)).To(Succeed())
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(sec(13) + 1))
		Expect(w.Close(ctx)).To(Succeed())
		stored := read(ctx, a)
		Expect(stored).To(HaveLen(2))
		Expect(stored[0]).To(MatchSeriesDataV[int64](1, 2))
		Expect(stored[0].TimeRange).To(Equal(sec(10).Range(sec(11) + 1)))
		Expect(stored[1]).To(MatchSeriesDataV[int64](3))
		Expect(stored[1].TimeRange).To(Equal(sec(13).Range(sec(13) + 1)))
		Expect(reports).ToNot(Receive())
	})

	It("Should hold the samples on a clock that the frame moved to while an open "+
		"writer of the source there can still stamp the time before its next stretch",
		func(ctx SpecContext) {
			writePicked(ctx, 10, 11)
			s := pending(ctx, true, 12, 13)
			Expect(s.Sync(ctx)).To(Succeed())
			writeSource(ctx, 15, 16)
			w := openTimeOf(ctx, 10, a)
			MustSucceed2(
				w.Write(ctx, values([]cesium.ChannelKey{a}, 1, 2, 3, 4, 5), nil),
			)
			stamp(ctx, s, idx, 14)
			Expect(s.Close(ctx)).To(Succeed())
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(sec(14) + 1))
			Expect(w.Close(ctx)).To(Succeed())
			stored := telem.NewMultiSeries(read(ctx, a))
			Expect(
				DataOf(stored),
			).To(Equal(telem.NewSeriesV[int64](1, 2, 3, 4, 5).Data))
			Expect(TimeRangeOf(stored)).To(Equal(sec(10).Range(sec(14) + 1)))
			Expect(reports).ToNot(Receive())
		})

	DescribeTable("Should commit the samples on the clock that the source leaves in a "+
		"write that skips each key", func(ctx SpecContext, unstored bool) {
		writeSource(ctx, 10, 11)
		writePicked(ctx, 12, 13)
		cfg := timeOf(10, a)
		cfg.Unstored = unstored
		w := MustSucceed(db.OpenWriter(ctx, cfg))
		MustSucceed2(w.Write(ctx, values([]cesium.ChannelKey{a}, 1, 2), nil))
		skipped, partial := MustSucceed2(w.Write(
			ctx,
			values([]cesium.ChannelKey{a}, 3, 4),
			func(cesium.ChannelKey) bool { return true },
		))
		Expect(partial).To(BeTrue())
		Expect(skipped.Get(a).Series).To(BeEmpty())
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(sec(11) + 1))
		Expect(w.Close(ctx)).To(Succeed())
	},
		Entry("for a writer that stores its samples", false),
		Entry("for a writer that stores no samples", true),
	)

	It("Should split the commit at a gap in the alignment of the source", func(
		ctx SpecContext,
	) {
		writeSource(ctx, 10, 11)
		writeSource(ctx, 20, 21)
		sources := read(ctx, src)
		Expect(sources).To(HaveLen(2))
		Expect(sources[1].Alignment.DomainIndex()).
			ToNot(Equal(sources[0].Alignment.DomainIndex()))
		w := openTimeOf(ctx, 10, a)
		written, _ := MustSucceed2(
			w.Write(ctx, values([]cesium.ChannelKey{a}, 1, 2, 3, 4), nil),
		)
		Expect(written.Get(a).Series).To(HaveLen(2))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(sec(21) + 1))
		Expect(w.Close(ctx)).To(Succeed())
		stored := read(ctx, a)
		Expect(stored).To(HaveLen(2))
		Expect(stored[0]).To(matchPlaced(sources[0], 1, 2))
		Expect(stored[1]).To(matchPlaced(sources[1], 3, 4))
	})

	It("Should store samples written ahead of the source once the source commits "+
		"them, and return from Sync only once their stamps are durable", func(
		ctx SpecContext,
	) {
		s := openSource(ctx, 5)
		stamp(ctx, s, idx, 5, 6)
		w := openTimeOf(ctx, 7, a)
		MustSucceed2(w.Write(ctx, values([]cesium.ChannelKey{a}, 1, 2, 3), nil))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(sec(7)))
		Expect(read(ctx, a)).To(BeEmpty())
		stamp(ctx, s, idx, 7, 8, 9)
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(sec(9) + 1))
		short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		Expect(w.Sync(short)).To(MatchError(context.DeadlineExceeded))
		Expect(s.Sync(ctx)).To(Succeed())
		Expect(w.Sync(ctx)).To(Succeed())
		Expect(s.Close(ctx)).To(Succeed())
		Expect(w.Close(ctx)).To(Succeed())
		stored := read(ctx, a)
		Expect(stored).To(HaveLen(1))
		Expect(stored[0]).To(MatchSeriesDataV[int64](1, 2, 3))
		Expect(stored[0].TimeRange).To(Equal(sec(7).Range(sec(9) + 1)))
		Expect(reports).ToNot(Receive())
	})

	DescribeTable("Should fail the wait for the source, every later Commit, and Close "+
		"when no writer of the source can write the sample at start", func(
		ctx SpecContext,
		after func(ctx context.Context, s *cesium.Writer) *cesium.Writer,
	) {
		s := openSource(ctx, 5)
		stamp(ctx, s, idx, 5, 6)
		w := openTimeOf(ctx, 7, a)
		MustSucceed2(w.Write(ctx, values([]cesium.ChannelKey{a}, 1, 2), nil))
		s = after(ctx, s)
		Expect(w.Commit(ctx, nil)).Error().To(noSample())
		Expect(w.Commit(ctx, nil)).Error().To(noSample())
		Expect(w.Close(ctx)).To(noSample())
		Expect(s.Close(ctx)).To(Succeed())
		Expect(read(ctx, a)).To(BeEmpty())
	},
		Entry("when the writer of the source stamps past start", func(
			ctx context.Context,
			s *cesium.Writer,
		) *cesium.Writer {
			stamp(ctx, s, idx, 8, 9)
			return s
		}),
		Entry("when the writer of the source closes, and the clock starts another "+
			"stretch", func(ctx context.Context, s *cesium.Writer) *cesium.Writer {
			Expect(s.Close(ctx)).To(Succeed())
			next := openSource(ctx, 20)
			stamp(ctx, next, idx, 20)
			return next
		}),
	)

	DescribeTable(
		"Should fail Commit, Sync, and Close with an error that names the "+
			"source when its writer closes with no stamp at start and no open writer of it "+
			"claims start, and keep the samples of the source",
		func(
			ctx SpecContext,
			reopen func(ctx context.Context) *cesium.Writer,
		) {
			s := openSource(ctx, 5)
			stamp(ctx, s, idx, 5, 6)
			w := openTimeOf(ctx, 7, a)
			MustSucceed2(w.Write(ctx, values([]cesium.ChannelKey{a}, 1, 2), nil))
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(sec(7)))
			Expect(s.Close(ctx)).To(Succeed())
			next := reopen(ctx)
			Expect(w.Commit(ctx, nil)).Error().To(noSample())
			Expect(w.Sync(ctx)).To(noSample())
			Expect(w.Close(ctx)).To(noSample())
			if next != nil {
				Expect(next.Close(ctx)).To(Succeed())
			}
			Expect(read(ctx, a)).To(BeEmpty())
			Expect(read(ctx, src)[0]).To(MatchSeriesDataV[int64](5, 6))
		},
		Entry(
			"with no writer of it open",
			SpecTimeout(10*time.Second),
			func(context.Context) *cesium.Writer {
				return nil
			},
		),
		Entry(
			"with a writer of it open from a later time on another clock",
			SpecTimeout(10*time.Second),
			func(
				ctx context.Context,
			) *cesium.Writer {
				next := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Types:  testutil.Types(chs...),
					Groups: []cesium.Group{{Keys: []cesium.ChannelKey{src}}},
					Start:  sec(20),
				}))
				Expect(next.Clocks()[0]).ToNot(Equal(idx))
				stamp(ctx, next, next.Clocks()[0], 20, 21)
				return next
			},
		),
	)

	It("Should keep the samples ahead of the source when its writer closes after the "+
		"stamp at start and the next writer goes on with the stretch", func(
		ctx SpecContext,
	) {
		s := openSource(ctx, 5)
		stamp(ctx, s, idx, 5, 6, 7)
		w := openTimeOf(ctx, 7, a)
		MustSucceed2(w.Write(ctx, values([]cesium.ChannelKey{a}, 1, 2, 3, 4), nil))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(sec(7) + 1))
		Expect(s.Close(ctx)).To(Succeed())
		s = openSource(ctx, 8)
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(sec(7) + 1))
		stamp(ctx, s, idx, 8, 9, 10)
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(sec(10) + 1))
		Expect(s.Close(ctx)).To(Succeed())
		Expect(w.Close(ctx)).To(Succeed())
		source := read(ctx, src)
		Expect(source).To(HaveLen(1))
		stored := telem.NewMultiSeries(read(ctx, a))
		Expect(DataOf(stored)).To(Equal(telem.NewSeriesV[int64](1, 2, 3, 4).Data))
		Expect(TimeRangeOf(stored)).To(Equal(sec(7).Range(sec(10) + 1)))
		Expect(
			stored.AlignmentBounds().Lower,
		).To(Equal(source[0].Alignment.AddSamples(2)))
		Expect(reports).ToNot(Receive())
	})

	It("Should store the samples at start when the source closes, then opens again "+
		"and writes the stamp before the first Sync", func(ctx SpecContext) {
		s := openSource(ctx, 5)
		stamp(ctx, s, idx, 5, 6)
		w := openTimeOf(ctx, 7, a)
		MustSucceed2(w.Write(ctx, values([]cesium.ChannelKey{a}, 1, 2), nil))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(sec(7)))
		Expect(s.Close(ctx)).To(Succeed())
		s = openSource(ctx, 7)
		stamp(ctx, s, idx, 7, 8)
		Expect(s.Sync(ctx)).To(Succeed())
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(sec(8) + 1))
		Expect(w.Sync(ctx)).To(Succeed())
		Expect(s.Close(ctx)).To(Succeed())
		Expect(w.Close(ctx)).To(Succeed())
		stored := read(ctx, a)
		Expect(stored).To(HaveLen(1))
		Expect(stored[0]).To(MatchSeriesDataV[int64](1, 2))
		Expect(stored[0].TimeRange).To(Equal(sec(7).Range(sec(8) + 1)))
		Expect(reports).ToNot(Receive())
	})

	It("Should fail Commit, Sync, and Close with an error that names the source when "+
		"the source writes the sample at start on another clock, and keep the samples of "+
		"the source", func(ctx SpecContext) {
		s := openSource(ctx, 5)
		stamp(ctx, s, idx, 5, 6)
		w := openTimeOf(ctx, 7, a)
		MustSucceed2(w.Write(ctx, values([]cesium.ChannelKey{a}, 1, 2), nil))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(sec(7)))
		Expect(s.Close(ctx)).To(Succeed())
		holder := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx},
			Start:    sec(20),
		}))
		picked := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:  testutil.Types(chs...),
			Groups: []cesium.Group{{Keys: []cesium.ChannelKey{src}}},
			Start:  sec(7),
		}))
		clock := picked.Clocks()[0]
		Expect(clock).ToNot(Equal(idx))
		stamp(ctx, picked, clock, 7, 8)
		Expect(picked.Sync(ctx)).To(Succeed())
		Expect(w.Commit(ctx, nil)).Error().To(noSample())
		Expect(w.Sync(ctx)).To(noSample())
		Expect(w.Close(ctx)).To(noSample())
		Expect(picked.Close(ctx)).To(Succeed())
		Expect(holder.Close(ctx)).To(Succeed())
		Expect(read(ctx, a)).To(BeEmpty())
		stored := read(ctx, src)
		Expect(stored).To(HaveLen(2))
		Expect(stored[0]).To(MatchSeriesDataV[int64](5, 6))
		Expect(stored[1]).To(MatchSeriesDataV[int64](7, 8))
	})

	DescribeTable("Should refuse an open whose start is not a sample of the source",
		func(ctx SpecContext, at telem.TimeStamp) {
			writeSource(ctx, 10, 11, 12)
			Expect(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:  testutil.Types(chs...),
				Groups: []cesium.Group{{TimeOf: src, Keys: []cesium.ChannelKey{a}}},
				Start:  at,
			})).Error().To(SatisfyAll(
				noSample(),
				MatchError(ContainSubstring("groups.0.time_of")),
			))
		},
		Entry("inside a pointer of the source", sec(10)+telem.SecondTS/2),
		Entry("before the first sample, with no writer of the source", sec(5)),
		Entry("after the last sample, with no writer of the source", sec(20)),
	)

	// openData opens a writer of idx, a recorded channel, from the second at on the
	// clock that the open picks.
	openData := func(ctx context.Context, at telem.TimeStamp) *cesium.Writer {
		GinkgoHelper()
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:  testutil.Types(chs...),
			Groups: []cesium.Group{{Keys: []cesium.ChannelKey{idx}}},
			Start:  sec(at),
		}))
		Expect(w.Clocks()[0]).ToNot(Equal(idx))
		return w
	}
	// writeData writes to w, a writer of openData, a sample of idx at each second of s,
	// 100 seconds after its stamp, and commits them.
	writeData := func(ctx context.Context, w *cesium.Writer, s ...telem.TimeStamp) {
		GinkgoHelper()
		samples := make([]telem.TimeStamp, len(s))
		for i, x := range s {
			samples[i] = x + 100
		}
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{w.Clocks()[0], idx},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(slices.Clone(s)...),
				telem.NewSeriesSecondsTSV(samples...),
			},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
	}

	DescribeTable("Should time a group by a recorded channel that another clock times "+
		"now", func(ctx SpecContext, timedItself, committed bool) {
		if timedItself {
			writeSource(ctx, 10, 11)
		}
		source := openData(ctx, 20)
		clock := source.Clocks()[0]
		if committed {
			writeData(ctx, source, 20, 21)
		}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:  testutil.Types(chs...),
			Groups: []cesium.Group{{TimeOf: idx, Keys: []cesium.ChannelKey{a}}},
			Start:  sec(20),
		}))
		Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{clock}))
		if !committed {
			writeData(ctx, source, 20, 21)
		}
		// The samples of a group are durable only once the stamps of its source are.
		Expect(source.Sync(ctx)).To(Succeed())
		MustSucceed2(w.Write(ctx, values([]cesium.ChannelKey{a}, 1, 2), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(source.Close(ctx)).To(Succeed())
		times := read(ctx, idx)
		if timedItself {
			Expect(times).To(HaveLen(2))
			Expect(times[0]).To(MatchSeriesDataV(sec(10), sec(11)))
			times = times[1:]
		}
		Expect(times).To(HaveExactElements(MatchSeriesDataV(sec(120), sec(121))))
		Expect(read(ctx, a)).To(HaveExactElements(matchPlaced(times[0], 1, 2)))
	},
		Entry("after its own stamps, once its new samples are committed", true, true),
		Entry("after its own stamps, before a commit of its writer", true, false),
		Entry("when it never held stamps", false, true),
		Entry("when it holds no sample yet", false, false),
	)

	It("Should time a group by the older samples of a recorded channel that another "+
		"clock times now", func(ctx SpecContext) {
		writeSource(ctx, 10, 11)
		source := openData(ctx, 20)
		writeData(ctx, source, 20, 21)
		Expect(source.Close(ctx)).To(Succeed())
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:  testutil.Types(chs...),
			Groups: []cesium.Group{{TimeOf: idx, Keys: []cesium.ChannelKey{a}}},
			Start:  sec(10),
		}))
		MustSucceed2(w.Write(ctx, values([]cesium.ChannelKey{a}, 1, 2, 3, 4), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		times, stored := read(ctx, idx), read(ctx, a)
		Expect(stored).To(HaveLen(2))
		Expect(stored[0]).To(matchPlaced(times[0], 1, 2))
		Expect(stored[1]).To(matchPlaced(times[1], 3, 4))
	})

	It("Should refuse a recorded channel that a writer writes as its own clock", func(
		ctx SpecContext,
	) {
		writeSource(ctx, 10, 11)
		w := openSource(ctx, 20)
		Expect(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:  testutil.Types(chs...),
			Groups: []cesium.Group{{TimeOf: idx, Keys: []cesium.ChannelKey{a}}},
			Start:  sec(20),
		})).Error().To(MatchError(ContainSubstring("the source of a group times itself")))
		Expect(w.Close(ctx)).To(Succeed())
	})

	It("Should refuse a recorded channel in a group whose source it timed, once its "+
		"own newer samples are data", func(ctx SpecContext) {
		writeSource(ctx, 10, 11)
		w := openData(ctx, 20)
		writeData(ctx, w, 20, 21)
		Expect(w.Close(ctx)).To(Succeed())
		Expect(db.OpenWriter(ctx, timeOf(10, idx))).Error().
			To(matchTimesAnother("groups.0.keys"))
	})

	It("Should not continue a recorded channel as the clock of a channel that it "+
		"times", func(ctx SpecContext) {
		writeSource(ctx, 10, 11)
		Expect(writePicked(ctx, 20, 21)).ToNot(Equal(idx))
		Expect(read(ctx, idx)).To(HaveExactElements(
			MatchSeriesDataV(sec(10), sec(11)),
		))
	})

	DescribeTable(
		"Should refuse an open with a source that cannot time the group",
		func(ctx SpecContext, group func() cesium.Group, matcher OmegaMatcher) {
			writeSource(ctx, 10, 11)
			Expect(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:  testutil.Types(chs...),
				Groups: []cesium.Group{group()},
				Start:  sec(10),
			})).Error().To(matcher)
		},
		Entry(
			"that is a recorded channel and stores its own stamps",
			func() cesium.Group {
				return cesium.Group{TimeOf: idx, Keys: []cesium.ChannelKey{a}}
			},
			SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("groups.0.time_of")),
				MatchError(ContainSubstring("the source of a group times itself")),
			),
		),
		Entry("that is a recorded channel with no sample", func() cesium.Group {
			clock := GenerateChannelKey()
			db.SetRecordedClocks([]cesium.ChannelKey{idx, clock})
			return cesium.Group{TimeOf: clock, Keys: []cesium.ChannelKey{a}}
		}, SatisfyAll(
			MatchError(cesium.ErrNoSampleAtStart),
			MatchError(ContainSubstring("groups.0.time_of")),
		)),
		Entry("that stores its own stamps", func() cesium.Group {
			db.SetRecordedClocks(nil)
			return cesium.Group{TimeOf: idx, Keys: []cesium.ChannelKey{a}}
		}, SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("groups.0.time_of")),
			MatchError(ContainSubstring("the source of a group times itself")),
		)),
		Entry("that holds no sample", func() cesium.Group {
			return cesium.Group{TimeOf: missing, Keys: []cesium.ChannelKey{a}}
		}, SatisfyAll(
			MatchError(cesium.ErrNoSampleAtStart),
			MatchError(ContainSubstring("groups.0.time_of")),
		)),
		Entry("in its keys", func() cesium.Group {
			return cesium.Group{TimeOf: src, Keys: []cesium.ChannelKey{a, src}}
		}, SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("is the source of the group")),
		)),
		Entry("with an index channel in its keys", func() cesium.Group {
			return cesium.Group{TimeOf: src, Keys: []cesium.ChannelKey{idx}}
		}, matchTimesAnother("groups.0.keys")),
	)

	It("Should refuse an open with two groups that have the same source", func(
		ctx SpecContext,
	) {
		writeSource(ctx, 10, 11)
		Expect(db.OpenWriter(ctx, cesium.WriterConfig{
			Types: testutil.Types(chs...),
			Groups: []cesium.Group{
				{TimeOf: src, Keys: []cesium.ChannelKey{a}},
				{TimeOf: src, Keys: []cesium.ChannelKey{b}},
			},
			Start: sec(10),
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("groups.0.time_of")),
			MatchError(ContainSubstring("channel <%d>", src)),
			MatchError(ContainSubstring("is the clock of group")),
		))
	})

	It("Should refuse a writer with a source and no start", func(ctx SpecContext) {
		Expect(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:  testutil.Types(chs...),
			Groups: []cesium.Group{{TimeOf: src, Keys: []cesium.ChannelKey{a}}},
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("needs a start")),
		))
	})

	It("Should hold no claim on the clock of the source, so the next open of the "+
		"source goes on with its stretch", func(ctx SpecContext) {
		writeSource(ctx, 10, 11)
		first := read(ctx, src)[0].Alignment
		w := openTimeOf(ctx, 10, a)
		s := openSource(ctx, 12)
		written, _ := MustSucceed2(s.Write(ctx, sourceFrame(idx, 12), nil))
		Expect(written.Get(src).Series[0].Alignment).To(Equal(first.AddSamples(2)))
		MustSucceed2(s.Commit(ctx, nil))
		Expect(s.Close(ctx)).To(Succeed())
		MustSucceed2(w.Write(ctx, values([]cesium.ChannelKey{a}, 1, 2, 3), nil))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(sec(12) + 1))
		Expect(w.Close(ctx)).To(Succeed())
		stored := read(ctx, a)
		Expect(stored).To(HaveLen(1))
		Expect(stored[0]).To(MatchSeriesDataV[int64](1, 2, 3))
		Expect(stored[0].Alignment).To(Equal(first))
	})

	It("Should refuse a delete of the range of the clock of the source while the "+
		"writer is open", func(ctx SpecContext) {
		writeSource(ctx, 10, 11, 12)
		w := openTimeOf(ctx, 10, a)
		MustSucceed2(w.Write(ctx, values([]cesium.ChannelKey{a}, 1, 2), nil))
		MustSucceed2(w.Commit(ctx, nil))
		tr := sec(10).Range(sec(12))
		Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{idx}, nil, tr)).
			To(matchHeld(idx, tr))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{idx, src, a}, nil, tr)).
			To(Succeed())
	})

	It("Should fail each Commit and Close after a delete of the source with an error "+
		"that names it, and keep the committed samples", func(ctx SpecContext) {
		writeSource(ctx, 10, 11, 12, 13)
		source := read(ctx, src)[0]
		w := openTimeOf(ctx, 10, a)
		MustSucceed2(w.Write(ctx, values([]cesium.ChannelKey{a}, 1, 2), nil))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(sec(11) + 1))
		Expect(w.Sync(ctx)).To(Succeed())
		Expect(db.Delete([]cesium.ChannelKey{src})).To(Succeed())
		MustSucceed2(w.Write(ctx, values([]cesium.ChannelKey{a}, 3), nil))
		deleted := SatisfyAll(
			MatchError(ContainSubstring("the source of the group was deleted")),
			MatchError(cesium.ErrChannelNotFound),
			MatchError(ContainSubstring("channel <%d>", src)),
		)
		Expect(w.Commit(ctx, nil)).Error().To(deleted)
		Expect(w.Commit(ctx, nil)).Error().To(deleted)
		Expect(w.Close(ctx)).To(deleted)
		stored := read(ctx, a)
		Expect(stored).To(HaveLen(1))
		Expect(stored[0]).To(MatchSeriesDataV[int64](1, 2))
		Expect(stored[0].Alignment).To(Equal(source.Alignment))
	})

	// refused matches the refusal of a takeover of a, with source src.
	refused := func() OmegaMatcher {
		return SatisfyAll(
			MatchError(errors.ErrUnsupported),
			MatchError(ContainSubstring(
				"a takeover moves no key into or out of a group with a source",
			)),
			Not(MatchError(cesium.ErrTakeoverRefused)),
			MatchError(ContainSubstring("channel <%d>", a)),
			MatchError(ContainSubstring("source <%d>", src)),
		)
	}

	DescribeTable(
		"Should name the group by the clock that Clocks returns after the "+
			"source moves to another clock",
		func(
			ctx SpecContext,
			check func(ctx SpecContext, w, picked *cesium.Writer),
		) {
			writeSource(ctx, 10, 11)
			picked := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:  testutil.Types(chs...),
				Groups: []cesium.Group{{Keys: []cesium.ChannelKey{src}}},
				Start:  sec(12),
			}))
			stamp(ctx, picked, picked.Clocks()[0], 12, 13)
			w := openTimeOf(ctx, 10, a)
			written, _ := MustSucceed2(
				w.Write(ctx, values([]cesium.ChannelKey{a}, 1, 2, 3, 4), nil),
			)
			Expect(written.Get(a).Series).To(HaveLen(2))
			Expect(written.Get(a).Series[1].Clock).To(Equal(picked.Clocks()[0]))
			Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{idx}))
			check(ctx, w, picked)
			Expect(picked.Sync(ctx)).To(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
			Expect(picked.Close(ctx)).To(Succeed())
		},
		Entry(
			"in EndDomain",
			SpecTimeout(10*time.Second),
			func(ctx SpecContext, w, _ *cesium.Writer) {
				Expect(MustSucceed(w.EndDomain(ctx, nil, w.Clocks()[0]))).To(BeFalse())
				stored := read(ctx, a)
				Expect(stored).To(HaveLen(2))
				Expect(stored[1]).To(MatchSeriesDataV[int64](3, 4))
			},
		),
		Entry(
			"in SyncClock",
			SpecTimeout(10*time.Second),
			func(ctx SpecContext, w, picked *cesium.Writer) {
				Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(sec(13) + 1))
				short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
				defer cancel()
				Expect(w.SyncClock(short, w.Clocks()[0])).
					To(MatchError(context.DeadlineExceeded))
				Expect(picked.Sync(ctx)).To(Succeed())
				Expect(w.SyncClock(ctx, w.Clocks()[0])).To(Succeed())
			},
		),
		Entry(
			"in Takeover",
			SpecTimeout(10*time.Second),
			func(ctx SpecContext, w, _ *cesium.Writer) {
				to := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Types:      testutil.Types(chs...),
					Clock:      idx,
					Channels:   []cesium.ChannelKey{idx, a},
					Start:      sec(14),
					Inheriting: true,
				}))
				Expect(db.Takeover(ctx, w, to, a)).To(refused())
				MustSucceed2(w.Commit(ctx, nil))
				Expect(to.Close(ctx)).To(Succeed())
			},
		),
	)

	Describe("Takeover", func() {
		// sourceOf holds the stamps of s under idx, s as the samples of src, and v as
		// the samples of a.
		sourceOf := func(s []telem.TimeStamp, v ...int64) cesium.Frame {
			return telem.MultiFrame(
				[]cesium.ChannelKey{idx, src, a},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(s...),
					telem.NewSeriesV(seconds(s...)...),
					telem.NewSeriesV(v...),
				},
			)
		}

		It("Should refuse to move a key into a group with a source, and move nothing",
			func(ctx SpecContext) {
				from := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Types:    testutil.Types(chs...),
					Clock:    idx,
					Channels: []cesium.ChannelKey{idx, src, a},
					Start:    sec(10),
				}))
				MustSucceed2(
					from.Write(ctx, sourceOf([]telem.TimeStamp{10, 11}, 1, 2), nil),
				)
				MustSucceed2(from.Commit(ctx, nil))
				cfg := timeOf(10, a)
				cfg.Inheriting = true
				to := MustSucceed(db.OpenWriter(ctx, cfg))
				Expect(db.Takeover(ctx, from, to, a)).To(refused())
				MustSucceed2(from.Write(ctx, sourceOf([]telem.TimeStamp{12}, 3), nil))
				MustSucceed2(from.Commit(ctx, nil))
				Expect(from.Close(ctx)).To(Succeed())
				Expect(to.Close(ctx)).To(Succeed())
				stored := read(ctx, a)
				Expect(stored).To(HaveLen(1))
				Expect(stored[0]).To(MatchSeriesDataV[int64](1, 2, 3))
			})

		It("Should refuse to move a key out of a group with a source, and move nothing",
			func(ctx SpecContext) {
				writeSource(ctx, 10, 11, 12)
				from := openTimeOf(ctx, 10, a)
				MustSucceed2(from.Write(ctx, values([]cesium.ChannelKey{a}, 1, 2), nil))
				MustSucceed2(from.Commit(ctx, nil))
				to := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Types:      testutil.Types(chs...),
					Clock:      idx,
					Channels:   []cesium.ChannelKey{idx, a},
					Start:      sec(13),
					Inheriting: true,
				}))
				Expect(db.Takeover(ctx, from, to, a)).To(refused())
				MustSucceed2(from.Write(ctx, values([]cesium.ChannelKey{a}, 3), nil))
				MustSucceed2(from.Commit(ctx, nil))
				Expect(from.Close(ctx)).To(Succeed())
				Expect(to.Close(ctx)).To(Succeed())
				stored := read(ctx, a)
				Expect(stored).To(HaveLen(1))
				Expect(stored[0]).To(MatchSeriesDataV[int64](1, 2, 3))
			})
	})
})
