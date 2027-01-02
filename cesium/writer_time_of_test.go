// Copyright 2027 Synnax Labs, Inc.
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
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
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
	// at holds the seconds s as times, for values.
	at := func(s ...telem.TimeStamp) []telem.TimeStamp { return s }
	// values holds v as the samples of each of keys at the seconds s, for the first
	// group of w.
	values := func(
		w *cesium.Writer,
		keys []cesium.ChannelKey,
		s []telem.TimeStamp,
		v ...int64,
	) cesium.Frame {
		fr := telem.UnaryFrame(
			w.Clocks()[0],
			telem.NewSeriesSecondsTSV(slices.Clone(s)...),
		)
		for _, key := range keys {
			fr = fr.Append(key, telem.NewSeriesV(v...))
		}
		return fr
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
		written, _ := MustSucceed2(w.Write(ctx, values(w, keys, at(11, 12), 1, 2), nil))
		for _, key := range keys {
			s := written.Get(key).Series
			Expect(s).To(HaveLen(1))
			Expect(s[0].Alignment).To(Equal(source.Alignment.AddSamples(1)))
			Expect(s[0].Clock).To(Equal(idx))
		}
		written, _ = MustSucceed2(w.Write(ctx, values(w, keys, at(13), 3), nil))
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
		Expect(w.Write(ctx, values(w, []cesium.ChannelKey{a}, at(10), 1), nil)).
			Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			refused,
			Not(MatchError(ContainSubstring("channel <%d>", idx))),
		))
		Expect(w.Close(ctx)).To(refused)
	})

	It("Should find the sample at start in a part", func(ctx SpecContext) {
		root := xfs.NewMem()
		now := timetestutil.NewClock(
			time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC),
		)
		watch, taken := watchHeads()
		openDB(ctx, root, cesium.WithClock(now), watch, cesium.WithPartSize(1))
		writeSource(ctx, 10, 11, 12)
		source := read(ctx, src)[0]
		switchTwice(now, taken)
		Expect(root.Exists(partFile)).To(BeTrue())
		w := openTimeOf(ctx, 11, a)
		MustSucceed2(
			w.Write(ctx, values(w, []cesium.ChannelKey{a}, at(11, 12), 1, 2), nil),
		)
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
			now := timetestutil.NewClock(
				time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC),
			)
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
		v, times := []int64{1, 2, 3, 4}, at(10, 11, 12, 13)
		if back {
			writeSource(ctx, 14, 15)
			clocks = append(clocks, idx)
			v, times = append(v, 5, 6), append(times, 14, 15)
		}
		sources := read(ctx, src)
		Expect(sources).To(HaveLen(len(clocks)))
		cfg := timeOf(10, a)
		cfg.Unstored = unstored
		w := MustSucceed(db.OpenWriter(ctx, cfg))
		written, _ := MustSucceed2(
			w.Write(ctx, values(w, []cesium.ChannelKey{a}, times, v...), nil),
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
		fs := fstestutil.Intercept(xfs.NewMem())
		openDB(ctx, fs)
		writeSource(ctx, 10, 11)
		moved := writePicked(ctx, 12, 13)
		Expect(moved).ToNot(Equal(idx))
		sources := read(ctx, src)
		Expect(sources).To(HaveLen(2))
		w := openTimeOf(ctx, 10, a)
		MustSucceed2(
			w.Write(ctx, values(w, []cesium.ChannelKey{a}, at(10, 11), 1, 2), nil),
		)
		MustSucceed2(w.Commit(ctx, nil))
		hold := fs.Hold(fstestutil.On(fstestutil.OpSync))
		synced := make(chan error, 1)
		go func() { synced <- w.Sync(ctx) }()
		Eventually(hold.Held).Should(BeClosed())
		written := make(chan error, 1)
		go func() {
			_, _, err := w.Write(
				ctx,
				values(w, []cesium.ChannelKey{a}, at(12, 13), 3, 4),
				nil,
			)
			written <- err
		}()
		Consistently(written).WithTimeout(100 * time.Millisecond).ShouldNot(Receive())
		hold.Release()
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
		"that it waits for fails, while the Sync of the next group still runs",
		func(ctx SpecContext) {
			fs := fstestutil.Intercept(xfs.NewMem())
			openDB(ctx, fs)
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
					[]cesium.ChannelKey{w.Clocks()[0], a, clock, d},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(slices.Clone(stamps)...),
						telem.NewSeriesV(v...),
						telem.NewSeriesSecondsTSV(slices.Clone(stamps)...),
						telem.NewSeriesV(v...),
					},
				)
			}
			MustSucceed2(w.Write(ctx, frame([]int64{1, 2}, 10, 11), nil))
			MustSucceed2(w.Commit(ctx, nil))
			fault := fs.Add(syncsIn(a), func(*fstestutil.Call, func() error) error {
				return errSyncFault
			})
			// The Sync of the second group holds with the writer free, so the frame
			// goes on before the Sync can break the writer.
			first, second := fs.Hold(syncsIn(a)), fs.Hold(syncsIn(d))
			synced := make(chan error, 1)
			go func() { synced <- w.Sync(ctx) }()
			Eventually(first.Held).Should(BeClosed())
			written := make(chan error, 1)
			go func() {
				_, _, err := w.Write(ctx, frame([]int64{3, 4}, 12, 13), nil)
				written <- err
			}()
			Consistently(written).WithTimeout(100 * time.Millisecond).
				ShouldNot(Receive())
			first.Release()
			Eventually(second.Held).Should(BeClosed())
			Eventually(written).Should(Receive(MatchError(errSyncFault)))
			fault.Stop()
			second.Release()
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
				sourceFrame(clock, 10, 11).
					Append(other, telem.NewSeriesSecondsTSV(10, 11)).
					Append(c, telem.NewSeriesV[int64](1, 2)),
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
			MustSucceed2(
				w.Write(ctx, values(w, []cesium.ChannelKey{a}, at(10, 11), 5, 6), nil),
			)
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
			timed := func(
				clock, key cesium.ChannelKey,
				s ...telem.TimeStamp,
			) cesium.Frame {
				return telem.MultiFrame([]cesium.ChannelKey{clock, key}, []telem.Series{
					telem.NewSeriesSecondsTSV(slices.Clone(s)...),
					telem.NewSeriesV(seconds(s...)...),
				})
			}
			// before stores the sample of first that one opens at. It closes then, so
			// that two continues its clock.
			before := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:  testutil.Types(chs...),
				Groups: []cesium.Group{{Keys: []cesium.ChannelKey{first}}},
				Start:  sec(10),
			}))
			mustWrite(ctx, before, timed(before.Clocks()[0], first, 10))
			MustSucceed2(before.Commit(ctx, nil))
			// open opens a writer from the second at of own on a clock of its own, and
			// of key at the stamps of source, which *peer writes on the first of its
			// clocks.
			open := func(
				at telem.TimeStamp,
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
					Start: sec(at),
				}))
			}
			var one, two *cesium.Writer
			one = open(10, src, &two, first, c)
			Expect(before.Close(ctx)).To(Succeed())
			mustWrite(ctx, one, timed(one.Clocks()[0], src, 10, 11))
			MustSucceed2(one.Commit(ctx, nil))
			two = open(11, first, &one, src, a)
			Expect(two.Clocks()[0]).To(Equal(before.Clocks()[0]))
			mustWrite(ctx, two, timed(two.Clocks()[0], first, 11).
				Append(two.Clocks()[1], telem.NewSeriesSecondsTSV(11)).
				Append(a, telem.NewSeriesV[int64](6)))
			MustSucceed2(two.Commit(ctx, nil))
			mustWrite(ctx, one, telem.MultiFrame(
				[]cesium.ChannelKey{one.Clocks()[1], c},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(10, 11),
					telem.NewSeriesV[int64](1, 2),
				},
			))
			MustSucceed2(one.Commit(ctx, nil))
			closed := make(chan error, 2)
			for _, w := range []*cesium.Writer{one, two} {
				go func() { closed <- w.Close(ctx) }()
			}
			for range 2 {
				Eventually(closed, 10*time.Second).Should(Receive(Succeed()))
			}
			for key, want := range map[cesium.ChannelKey][]int64{
				a: {6}, c: {1, 2}, src: {10, 11},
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
			MustSucceed2(
				w.Write(ctx, values(w, []cesium.ChannelKey{a}, at(10, 11), 1, 2), nil),
			)
			MustSucceed2(w.Commit(ctx, nil))
			synced := make(chan error, 1)
			go func() { synced <- w.Sync(ctx) }()
			Eventually(entered).Should(BeClosed())
			written := make(chan error, 1)
			go func() {
				_, _, err := w.Write(
					ctx,
					values(w, []cesium.ChannelKey{a}, at(12, 13), 3, 4),
					nil,
				)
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
		"Should leave out a group whose clock skip starts to skip while the frame waits "+
			"for a Sync to move another group to another clock",
		func(ctx SpecContext) {
			fs := fstestutil.Intercept(xfs.NewMem())
			openDB(ctx, fs)
			d := GenerateChannelKey()
			chs = append(chs, testutil.Channel{Key: d, DataType: telem.Int64T})
			writeSource(ctx, 10, 11)
			Expect(writePicked(ctx, 12, 13)).ToNot(Equal(idx))
			cfg := timeOf(10, a)
			cfg.Groups = append(cfg.Groups, cesium.Group{Keys: []cesium.ChannelKey{d}})
			w := MustSucceed(db.OpenWriter(ctx, cfg))
			clock := w.Clocks()[1]
			frame := func(s []telem.TimeStamp, v ...int64) cesium.Frame {
				return values(w, []cesium.ChannelKey{a}, s, v...).
					Append(clock, telem.NewSeriesSecondsTSV(slices.Clone(s)...)).
					Append(d, telem.NewSeriesV(v...))
			}
			MustSucceed2(w.Write(ctx, frame(at(10, 11), 1, 2), nil))
			hold := fs.Hold(syncsIn(a))
			synced := make(chan error, 1)
			go func() { synced <- w.Sync(ctx) }()
			Eventually(hold.Held).Should(BeClosed())
			var asked, lost atomic.Bool
			cut, failed := make(chan bool, 1), make(chan error, 1)
			go func() {
				_, skipped, err := w.Write(
					ctx,
					frame(at(12, 13), 3, 4),
					func(key cesium.ChannelKey) bool {
						if key != clock {
							return false
						}
						asked.Store(true)
						return lost.Load()
					},
				)
				cut <- skipped
				failed <- err
			}()
			Eventually(asked.Load).Should(BeTrue())
			// The plan of the move commits the samples of a before it waits.
			Eventually(func() int { return len(read(ctx, a)) }).Should(Equal(1))
			lost.Store(true)
			hold.Release()
			Eventually(synced).Should(Receive(Succeed()))
			Eventually(cut).Should(Receive(BeTrue()))
			Eventually(failed).Should(Receive(Succeed()))
			// The first commit after a write that skips a group commits none of it.
			MustSucceed2(w.Commit(ctx, nil))
			Expect(read(ctx, d)).To(BeEmpty())
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(read(ctx, a)).To(HaveLen(2))
			stored := read(ctx, d)
			Expect(stored).To(HaveLen(1))
			Expect(stored[0]).To(MatchSeriesDataV[int64](1, 2))
		},
	)

	It(
		"Should refuse a frame, and store none of it, when a Takeover takes the keys of "+
			"another group while the frame waits for a Sync to move to another clock",
		func(ctx SpecContext) {
			fs := fstestutil.Intercept(xfs.NewMem())
			openDB(ctx, fs)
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
					[]cesium.ChannelKey{w.Clocks()[0], a, clock, d},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(slices.Clone(stamps)...),
						telem.NewSeriesV(v...),
						telem.NewSeriesSecondsTSV(slices.Clone(stamps)...),
						telem.NewSeriesV(v...),
					},
				)
			}
			MustSucceed2(w.Write(ctx, frame([]int64{1, 2}, 10, 11), nil))
			hold := fs.Hold(syncsIn(a))
			synced := make(chan error, 1)
			go func() { synced <- w.Sync(ctx) }()
			Eventually(hold.Held).Should(BeClosed())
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
			hold.Release()
			Eventually(synced).Should(Receive(Succeed()))
			Eventually(written).Should(Receive(SatisfyAll(
				MatchError(ContainSubstring("held by another writer")),
				WithTransform(func(err error) []any {
					h, _ := errors.AsType[cesium.HeldError](err)
					return h.Holders
				}, ConsistOf("next")),
			)))
			MustSucceed2(
				w.Write(ctx, values(w, []cesium.ChannelKey{a}, at(12, 13), 3, 4), nil),
			)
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
			times []telem.TimeStamp,
		) {
			v := make([]int64, len(times))
			for i := range v {
				v[i] = int64(i) + 1
			}
			unsynced := setup(ctx)
			sources := read(ctx, src)
			w := openTimeOf(ctx, 10, a)
			short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
			defer cancel()
			Expect(w.Write(short, values(w, []cesium.ChannelKey{a}, times, v...), nil)).
				Error().To(SatisfyAll(
				MatchError(context.DeadlineExceeded),
				MatchError(ContainSubstring("has not made the stamps")),
			))
			Expect(read(ctx, a)).To(BeEmpty())
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(sec(10)))
			Expect(unsynced.Sync(ctx)).To(Succeed())
			written, _ := MustSucceed2(
				w.Write(ctx, values(w, []cesium.ChannelKey{a}, times, v...), nil),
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
		}, at(10, 11, 12, 13)),
		Entry("on a clock that the frame moves to and leaves again",
			SpecTimeout(10*time.Second), func(ctx context.Context) *cesium.Writer {
				writeSource(ctx, 10, 11)
				w := pending(ctx, false, 12, 13)
				writeSource(ctx, 14, 15)
				return w
			}, at(10, 11, 12, 13, 14, 15)),
	)

	It("Should move to the new clock at once, even when an open writer of the old "+
		"clock can still stamp the gap", func(ctx SpecContext) {
		s := pending(ctx, true, 10, 11)
		Expect(s.Sync(ctx)).To(Succeed())
		writePicked(ctx, 13, 14)
		w := openTimeOf(ctx, 10, a)
		MustSucceed2(
			w.Write(
				ctx,
				values(w, []cesium.ChannelKey{a}, at(10, 11, 13), 1, 2, 3),
				nil,
			),
		)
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

	It("Should store a sample that an open writer of the source adds before the next "+
		"stretch of the clock",
		func(ctx SpecContext) {
			writePicked(ctx, 10, 11)
			s := pending(ctx, true, 12, 13)
			Expect(s.Sync(ctx)).To(Succeed())
			writeSource(ctx, 15, 16)
			w := openTimeOf(ctx, 10, a)
			MustSucceed2(
				w.Write(ctx, values(w, []cesium.ChannelKey{a}, at(10, 11, 12, 13),
					1, 2, 3, 4), nil),
			)
			stamp(ctx, s, idx, 14)
			MustSucceed2(
				w.Write(ctx, values(w, []cesium.ChannelKey{a}, at(14), 5), nil),
			)
			Expect(s.Close(ctx)).To(Succeed())
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(sec(14) + 1))
			Expect(w.Close(ctx)).To(Succeed())
			stored := NewMultiSeries(read(ctx, a))
			Expect(
				DataOf(stored),
			).To(Equal(telem.NewSeriesV[int64](1, 2, 3, 4, 5).Data))
			Expect(TimeRangeOf(stored)).To(Equal(sec(10).Range(sec(14) + 1)))
			Expect(reports).ToNot(Receive())
		})

	It("Should end a video file that a delete left mostly dead when it moves to the "+
		"next clock", func(ctx SpecContext) {
		mem, video := xfs.NewMem(), GenerateChannelKey()
		openDB(ctx, mem)
		chs = append(chs, testutil.Channel{
			Key: video, Index: idx, DataType: telem.VideoT,
		})
		writeSource(ctx, 10, 11, 12, 13, 14, 15, 16, 17)
		writePicked(ctx, 20, 21)
		w := openTimeOf(ctx, 10, video)
		// add writes a frame of 40 kB at each second of s, with keyframes at 10, 14,
		// and 20.
		add := func(s ...telem.TimeStamp) {
			GinkgoHelper()
			frames := make([]videoFrame, len(s))
			for i, x := range s {
				frames[i] = videoFrame{n: int(x), key: x == 10 || x == 14 || x == 20}
			}
			fr := values(w, nil, s).Append(video, telem.Series{
				DataType: telem.VideoT, Data: encodeVideo(40_000, frames...),
			})
			MustSucceed2(w.Write(ctx, fr, nil))
			MustSucceed2(w.Commit(ctx, nil))
		}
		add(10, 11, 12, 13, 14, 15, 16, 17)
		Expect(w.Sync(ctx)).To(Succeed())
		old := segments(mem, video)
		Expect(old).To(HaveLen(1))
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{video},
			nil,
			sec(10).Range(sec(14)),
		)).To(Succeed())
		add(20)
		// The old file goes once its copy is complete.
		Eventually(func() []string { return segments(mem, video) }).
			ShouldNot(ContainElement(old[0]))
		files := videoFiles(mem, video)
		starts := make([]int, 0, len(files))
		for _, f := range files {
			starts = append(starts, f[0].n)
		}
		Expect(starts).To(ConsistOf(14, 20))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(reports).ToNot(Receive())
	})

	// The commit after a write that skips each key commits nothing. A writer that
	// stores its samples commits them in that write, before it leaves their clock.
	DescribeTable("Should commit the samples on the clock that the source leaves in a "+
		"write that skips each key", func(
		ctx SpecContext,
		unstored bool,
		end telem.TimeStamp,
	) {
		writeSource(ctx, 10, 11)
		writePicked(ctx, 12, 13)
		cfg := timeOf(10, a)
		cfg.Unstored = unstored
		w := MustSucceed(db.OpenWriter(ctx, cfg))
		MustSucceed2(
			w.Write(ctx, values(w, []cesium.ChannelKey{a}, at(10, 11), 1, 2), nil),
		)
		skipped, partial := MustSucceed2(w.Write(
			ctx,
			values(w, []cesium.ChannelKey{a}, at(12, 13), 3, 4),
			func(cesium.ChannelKey) bool { return true },
		))
		Expect(partial).To(BeTrue())
		Expect(skipped.Get(a).Series).To(BeEmpty())
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(end))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(sec(11) + 1))
		Expect(w.Close(ctx)).To(Succeed())
	},
		Entry("for a writer that stores its samples", false, 11*telem.SecondTS+1),
		Entry("for a writer that stores no samples", true, 10*telem.SecondTS),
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
			w.Write(
				ctx,
				values(w, []cesium.ChannelKey{a}, at(10, 11, 20, 21), 1, 2, 3, 4),
				nil,
			),
		)
		Expect(written.Get(a).Series).To(HaveLen(2))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(sec(21) + 1))
		Expect(w.Close(ctx)).To(Succeed())
		stored := read(ctx, a)
		Expect(stored).To(HaveLen(2))
		Expect(stored[0]).To(matchPlaced(sources[0], 1, 2))
		Expect(stored[1]).To(matchPlaced(sources[1], 3, 4))
	})

	It("Should return from Sync only once the stamps of its samples are durable", func(
		ctx SpecContext,
	) {
		s := openSource(ctx, 5)
		stamp(ctx, s, idx, 5, 6, 7, 8, 9)
		w := openTimeOf(ctx, 7, a)
		MustSucceed2(
			w.Write(ctx, values(w, []cesium.ChannelKey{a}, at(7, 8, 9), 1, 2, 3), nil),
		)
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

	It("Should go on in the stretch of the source when its next writer goes on with "+
		"it", func(
		ctx SpecContext,
	) {
		s := openSource(ctx, 5)
		stamp(ctx, s, idx, 5, 6, 7)
		w := openTimeOf(ctx, 7, a)
		MustSucceed2(w.Write(ctx, values(w, []cesium.ChannelKey{a}, at(7), 1), nil))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(sec(7) + 1))
		Expect(s.Close(ctx)).To(Succeed())
		s = openSource(ctx, 8)
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(sec(7) + 1))
		stamp(ctx, s, idx, 8, 9, 10)
		MustSucceed2(
			w.Write(ctx, values(w, []cesium.ChannelKey{a}, at(8, 9, 10), 2, 3, 4), nil),
		)
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(sec(10) + 1))
		Expect(s.Close(ctx)).To(Succeed())
		Expect(w.Close(ctx)).To(Succeed())
		source := read(ctx, src)
		Expect(source).To(HaveLen(1))
		stored := NewMultiSeries(read(ctx, a))
		Expect(DataOf(stored)).To(Equal(telem.NewSeriesV[int64](1, 2, 3, 4).Data))
		Expect(TimeRangeOf(stored)).To(Equal(sec(7).Range(sec(10) + 1)))
		Expect(
			stored.AlignmentBounds().Lower,
		).To(Equal(source[0].Alignment.AddSamples(2)))
		Expect(reports).ToNot(Receive())
	})

	DescribeTable("Should refuse an open whose start is not a sample of the source",
		func(ctx SpecContext, start telem.TimeStamp) {
			writeSource(ctx, 10, 11, 12)
			Expect(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:  testutil.Types(chs...),
				Groups: []cesium.Group{{TimeOf: src, Keys: []cesium.ChannelKey{a}}},
				Start:  start,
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
		"now", func(ctx SpecContext, timedItself bool) {
		if timedItself {
			writeSource(ctx, 10, 11)
		}
		source := openData(ctx, 20)
		clock := source.Clocks()[0]
		writeData(ctx, source, 20, 21)
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:  testutil.Types(chs...),
			Groups: []cesium.Group{{TimeOf: idx, Keys: []cesium.ChannelKey{a}}},
			Start:  sec(20),
		}))
		Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{clock}))
		// The samples of a group are durable only once the stamps of its source are.
		Expect(source.Sync(ctx)).To(Succeed())
		MustSucceed2(
			w.Write(ctx, values(w, []cesium.ChannelKey{a}, at(20, 21), 1, 2), nil),
		)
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
		Entry("after its own stamps", true),
		Entry("when it never held stamps", false),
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
		MustSucceed2(
			w.Write(
				ctx,
				values(w, []cesium.ChannelKey{a}, at(10, 11, 20, 21), 1, 2, 3, 4),
				nil,
			),
		)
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

	It("Should refuse a frame with only the times of one of two groups", func(
		ctx SpecContext,
	) {
		writeSource(ctx, 10, 11)
		cfg := timeOf(10, a)
		cfg.Groups = append(cfg.Groups, cesium.Group{Keys: []cesium.ChannelKey{b}})
		w := MustSucceed(db.OpenWriter(ctx, cfg))
		Expect(w.Write(ctx, telem.UnaryFrame(
			w.Clocks()[0],
			telem.NewSeriesSecondsTSV(10),
		), nil)).Error().To(And(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("%d", a)),
		))
		Expect(w.Close(ctx)).To(MatchError(validate.ErrValidation))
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
		MustSucceed2(
			w.Write(
				ctx,
				values(w, []cesium.ChannelKey{a}, at(10, 11, 12), 1, 2, 3),
				nil,
			),
		)
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(sec(12) + 1))
		Expect(w.Close(ctx)).To(Succeed())
		stored := read(ctx, a)
		Expect(stored).To(HaveLen(1))
		Expect(stored[0]).To(MatchSeriesDataV[int64](1, 2, 3))
		Expect(stored[0].Alignment).To(Equal(first))
	})

	It("Should keep the stamps of the clock of the source from its start on in a "+
		"delete", func(ctx SpecContext) {
		writeSource(ctx, 10, 11, 12)
		w := openTimeOf(ctx, 10, a)
		MustSucceed2(
			w.Write(ctx, values(w, []cesium.ChannelKey{a}, at(10, 11), 1, 2), nil),
		)
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Sync(ctx)).To(Succeed())
		tr, all := sec(10).Range(sec(13)), []cesium.ChannelKey{idx, src, a}
		Expect(db.DeleteTimeRange(ctx, all, nil, tr)).To(Succeed())
		Expect(read(ctx, idx)).To(HaveExactElements(
			MatchSeriesDataV(sec(10), sec(11), sec(12)),
		))
		Expect(read(ctx, src)).To(BeEmpty())
		Expect(read(ctx, a)).To(HaveExactElements(MatchSeriesDataV[int64](2)))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(db.DeleteTimeRange(ctx, all, nil, tr)).To(Succeed())
		Expect(read(ctx, idx)).To(BeEmpty())
		Expect(read(ctx, a)).To(BeEmpty())
	})

	It("Should refuse a write after a delete of the source, and store the samples "+
		"written before it", func(ctx SpecContext) {
		writeSource(ctx, 10, 11, 12, 13)
		source := read(ctx, src)[0]
		w := openTimeOf(ctx, 10, a)
		MustSucceed2(
			w.Write(ctx, values(w, []cesium.ChannelKey{a}, at(10, 11), 1, 2), nil),
		)
		Expect(db.Delete([]cesium.ChannelKey{src})).To(Succeed())
		Expect(w.Write(ctx, values(w, []cesium.ChannelKey{a}, at(12), 3), nil)).
			Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("channel <%d>: has no stored sample at", src)),
		))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(sec(11) + 1))
		Expect(w.Close(ctx)).To(Succeed())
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
				w.Write(
					ctx,
					values(w, []cesium.ChannelKey{a}, at(10, 11, 12, 13), 1, 2, 3, 4),
					nil,
				),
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
				MustSucceed2(
					from.Write(
						ctx,
						values(from, []cesium.ChannelKey{a}, at(10, 11), 1, 2),
						nil,
					),
				)
				MustSucceed2(from.Commit(ctx, nil))
				to := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Types:      testutil.Types(chs...),
					Clock:      idx,
					Channels:   []cesium.ChannelKey{idx, a},
					Start:      sec(13),
					Inheriting: true,
				}))
				Expect(db.Takeover(ctx, from, to, a)).To(refused())
				MustSucceed2(
					from.Write(
						ctx,
						values(from, []cesium.ChannelKey{a}, at(12), 3),
						nil,
					),
				)
				MustSucceed2(from.Commit(ctx, nil))
				Expect(from.Close(ctx)).To(Succeed())
				Expect(to.Close(ctx)).To(Succeed())
				stored := read(ctx, a)
				Expect(stored).To(HaveLen(1))
				Expect(stored[0]).To(MatchSeriesDataV[int64](1, 2, 3))
			})

		It("Should store each committed sample of a writer with a source whose close "+
			"gives the channel to another writer", func(ctx SpecContext) {
			writeSource(ctx, 10, 11, 12)
			from := openTimeOf(ctx, 10, a)
			keys := []cesium.ChannelKey{a}
			MustSucceed2(from.Write(ctx, values(from, keys, at(10, 11), 1, 2), nil))
			Expect(MustSucceed2(from.Commit(ctx, nil))).To(Equal(sec(11) + 1))
			to := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:      testutil.Types(chs...),
				Groups:     []cesium.Group{{Keys: keys}},
				Start:      sec(13),
				Inheriting: true,
			}))
			Expect(db.Takeover(ctx, from, to, a)).To(refused())
			MustSucceed2(from.Write(ctx, values(from, keys, at(12), 3), nil))
			Expect(MustSucceed2(from.Commit(ctx, nil))).To(Equal(sec(12) + 1))
			Expect(from.Close(ctx)).To(Succeed())
			MustSucceed2(to.Write(ctx, values(to, keys, at(13), 4), nil))
			Expect(MustSucceed2(to.Commit(ctx, nil))).To(Equal(sec(13) + 1))
			Expect(to.Close(ctx)).To(Succeed())
			Expect(read(ctx, a)).To(HaveExactElements(
				matchPlaced(read(ctx, src)[0], 1, 2, 3),
				MatchSeriesDataV[int64](4),
			))
		})
	})
})
