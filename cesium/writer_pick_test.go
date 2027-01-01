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
	"os"
	"path"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/place"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

// firstLeased is the first key that a clockLease hands out.
const firstLeased cesium.ChannelKey = 1 << 30

// clockLease hands out clock keys from firstLeased on, in rising order, or fails with
// err.
type clockLease struct {
	mu    sync.Mutex
	taken int
	err   error
	// during is called once, at the start of the next take.
	during func()
}

func (l *clockLease) take(_ context.Context, n int) ([]cesium.ChannelKey, error) {
	l.mu.Lock()
	during := l.during
	l.during = nil
	l.mu.Unlock()
	if during != nil {
		during()
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err != nil {
		return nil, l.err
	}
	keys := make([]cesium.ChannelKey, n)
	for i := range keys {
		keys[i] = firstLeased + cesium.ChannelKey(l.taken+i)
	}
	l.taken += n
	return keys, nil
}

func (l *clockLease) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.taken
}

var errRootRefused = errors.New("root sync refused")

// countFiles returns the number of files in dir of fs and in the directories below it.
func countFiles(fs xfs.FS, dir string) int {
	GinkgoHelper()
	n := 0
	for _, info := range MustSucceed(fs.List(dir)) {
		if info.IsDir() {
			n += countFiles(fs, path.Join(dir, info.Name()))
		} else {
			n++
		}
	}
	return n
}

// matchTimesAnother matches the refusal of an open at path, whose key holds the stored
// times of another key of the open.
func matchTimesAnother(path string) types.GomegaMatcher {
	return SatisfyAll(
		MatchError(validate.ErrValidation),
		MatchError(ContainSubstring(path)),
		MatchError(ContainSubstring(
			"holds the stored times of another channel of the open",
		)),
	)
}

var _ = Describe("Picked clocks", func() {
	var (
		fs                  xfs.FS
		db                  *cesium.DB
		lease               *clockLease
		stop                func()
		idx, other          cesium.ChannelKey
		d1, d2, d3, onOther cesium.ChannelKey
		// chTypes holds the data type of each channel that create makes keys for.
		chTypes map[cesium.ChannelKey]telem.DataType
	)
	BeforeEach(func() {
		DeferCleanup(func() { fs, db, lease, stop = nil, nil, nil, nil })
	})
	// start opens db on fs and starts its Run.
	start := func(ctx SpecContext, opts ...cesium.Option) {
		GinkgoHelper()
		db = DeferCloseContext(openDBOnFS(ctx, fs, append([]cesium.Option{
			cesium.WithClockKeys(lease.take),
		}, opts...)...))
		db.SetRecordedClocks([]cesium.ChannelKey{idx, other})
		stop = StartRun(db.Run)
	}
	create := func() {
		GinkgoHelper()
		idx, other = GenerateChannelKey(), GenerateChannelKey()
		d1, d2, d3 = GenerateChannelKey(), GenerateChannelKey(), GenerateChannelKey()
		onOther = GenerateChannelKey()
		chTypes = testutil.Types(
			testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: other, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: d1, Index: idx, DataType: telem.Int64T},
			testutil.Channel{Key: d2, Index: idx, DataType: telem.Int64T},
			testutil.Channel{Key: d3, Index: idx, DataType: telem.Int64T},
			testutil.Channel{Key: onOther, Index: other, DataType: telem.Int64T},
		)
		db.SetRecordedClocks([]cesium.ChannelKey{idx, other})
	}
	BeforeEach(func(ctx SpecContext) {
		fs, lease = xfs.NewMem(), &clockLease{}
		start(ctx)
		create()
	})
	group := func(keys ...cesium.ChannelKey) cesium.Group {
		return cesium.Group{Keys: keys}
	}
	// open opens a writer of one group of keys, from the second at.
	open := func(
		ctx SpecContext,
		at telem.TimeStamp,
		keys ...cesium.ChannelKey,
	) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:  chTypes,
			Groups: []cesium.Group{group(keys...)},
			Start:  at * telem.SecondTS,
		}))
	}
	// openOn opens a writer of the index and keys, from the second at.
	openOn := func(
		ctx SpecContext,
		at telem.TimeStamp,
		index cesium.ChannelKey,
		keys ...cesium.ChannelKey,
	) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    chTypes,
			Clock:    index,
			Channels: append([]cesium.ChannelKey{index}, keys...),
			Start:    at * telem.SecondTS,
		}))
	}
	// frame holds the stamps of seconds under clock, and the seconds as the samples of
	// each of keys.
	frame := func(
		clock cesium.ChannelKey,
		seconds []telem.TimeStamp,
		keys ...cesium.ChannelKey,
	) cesium.Frame {
		samples := make([]int64, len(seconds))
		for i, s := range seconds {
			samples[i] = int64(s)
		}
		series := make([]telem.Series, 0, 1+len(keys))
		series = append(series, telem.NewSeriesSecondsTSV(seconds...))
		for range keys {
			series = append(series, telem.NewSeriesV(samples...))
		}
		return telem.MultiFrame(append([]cesium.ChannelKey{clock}, keys...), series)
	}
	// commit writes the frame of seconds and keys under the first clock of w, and
	// commits it.
	commit := func(
		ctx SpecContext,
		w *cesium.Writer,
		seconds []telem.TimeStamp,
		keys ...cesium.ChannelKey,
	) {
		GinkgoHelper()
		mustWrite(ctx, w, frame(w.Clocks()[0], seconds, keys...))
		mustCommit(ctx, w)
	}
	seconds := func(s ...telem.TimeStamp) []telem.TimeStamp { return s }
	// wrote commits the frame of seconds and keys on the clock that the open picks, and
	// returns that clock.
	wrote := func(
		ctx SpecContext,
		seconds []telem.TimeStamp,
		keys ...cesium.ChannelKey,
	) cesium.ChannelKey {
		GinkgoHelper()
		w := open(ctx, seconds[0], keys...)
		commit(ctx, w, seconds, keys...)
		Expect(w.Close(ctx)).To(Succeed())
		return w.Clocks()[0]
	}
	// wroteOn commits the frame of seconds and keys on index.
	wroteOn := func(
		ctx SpecContext,
		index cesium.ChannelKey,
		seconds []telem.TimeStamp,
		keys ...cesium.ChannelKey,
	) {
		GinkgoHelper()
		w := openOn(ctx, seconds[0], index, keys...)
		commit(ctx, w, seconds, keys...)
		Expect(w.Close(ctx)).To(Succeed())
	}
	// values reads the samples of key in tr.
	values := func(
		ctx SpecContext,
		tr telem.TimeRange,
		key cesium.ChannelKey,
	) []int64 {
		GinkgoHelper()
		return int64s(MustSucceed(db.Read(ctx, tr, key)), key)
	}

	It("Should keep one clock for 200 short writers of the same keys", func(
		ctx SpecContext,
	) {
		clock := wrote(ctx, seconds(10), d1, d2)
		for i := range telem.TimeStamp(199) {
			Expect(wrote(ctx, seconds(11+i), d1, d2)).To(Equal(clock))
		}
		Expect(lease.count()).To(Equal(1))
		Expect(values(ctx, telem.TimeRangeMax, d1)).To(HaveLen(200))
		Expect(values(ctx, telem.TimeRangeMax, d2)).To(HaveLen(200))
	})

	It("Should keep one clock for short writers with no start of the same keys", func(
		ctx SpecContext,
	) {
		var clock cesium.ChannelKey
		for i := range telem.TimeStamp(20) {
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:  chTypes,
				Groups: []cesium.Group{group(d1, d2)},
			}))
			commit(ctx, w, seconds(10+i), d1, d2)
			Expect(w.Close(ctx)).To(Succeed())
			if i == 0 {
				clock = w.Clocks()[0]
			}
			Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{clock}))
		}
		Expect(lease.count()).To(Equal(1))
	}, SpecTimeout(time.Minute))

	It("Should write a group with no start before the last stamp of the clock that "+
		"its keys last used", func(ctx SpecContext) {
		wrote(ctx, seconds(10), d1, d2)
		wrote(ctx, seconds(30), d2)
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:  chTypes,
			Groups: []cesium.Group{group(d1)},
		}))
		commit(ctx, w, seconds(20, 40), d1)
		Expect(w.Close(ctx)).To(Succeed())
		Expect(values(ctx, telem.TimeRangeMax, d1)).To(Equal([]int64{10, 20, 40}))
	}, SpecTimeout(time.Minute))

	It("Should continue the clock of the one key that holds samples, beside keys "+
		"that hold none", func(ctx SpecContext) {
		clock := wrote(ctx, seconds(10), d1)
		leased := lease.count()
		w := open(ctx, 100, d1, d2, d3)
		Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{clock}))
		Expect(lease.count()).To(Equal(leased))
		Expect(w.Close(ctx)).To(Succeed())
	}, SpecTimeout(time.Minute))

	DescribeTable("Should lease a new clock for a group",
		func(
			ctx SpecContext,
			setup func(ctx SpecContext) (cfg cesium.WriterConfig, group int),
		) {
			cfg, group := setup(ctx)
			cfg.Types = chTypes
			leased := lease.count()
			w := MustSucceed(db.OpenWriter(ctx, cfg))
			Expect(lease.count()).To(Equal(leased + 1))
			Expect(w.Clocks()[group]).
				To(Equal(firstLeased + cesium.ChannelKey(leased)))
			Expect(w.Close(ctx)).To(Succeed())
		},
		Entry("whose keys have no samples",
			func(SpecContext) (cesium.WriterConfig, int) {
				return cesium.WriterConfig{Groups: []cesium.Group{group(d1)}}, 0
			},
		),
		Entry("whose keys stored their newest samples on an index channel",
			func(ctx SpecContext) (cesium.WriterConfig, int) {
				wrote(ctx, seconds(10), d1)
				wroteOn(ctx, idx, seconds(20), d1)
				return cesium.WriterConfig{
					Groups: []cesium.Group{group(d1)},
					Start:  100 * telem.SecondTS,
				}, 0
			},
		),
		Entry("over a clock that an open writer writes",
			func(ctx SpecContext) (cesium.WriterConfig, int) {
				w := open(ctx, 10, d1, d2)
				commit(ctx, w, seconds(10), d1, d2)
				DeferCleanup(func(ctx SpecContext) {
					Expect(w.Close(ctx)).To(Succeed())
				})
				return cesium.WriterConfig{
					Groups:     []cesium.Group{group(d1, d2)},
					Start:      100 * telem.SecondTS,
					Inheriting: true,
				}, 0
			},
		),
		Entry("over a clock that another group of the open continues",
			func(ctx SpecContext) (cesium.WriterConfig, int) {
				wrote(ctx, seconds(10), d1, d2)
				return cesium.WriterConfig{
					Groups: []cesium.Group{group(d1), group(d2)},
					Start:  100 * telem.SecondTS,
				}, 1
			},
		),
		Entry("over a clock that a later group with more keys on it continues",
			func(ctx SpecContext) (cesium.WriterConfig, int) {
				wrote(ctx, seconds(10), d1, d2, d3)
				return cesium.WriterConfig{
					Groups: []cesium.Group{group(d1), group(d2, d3)},
					Start:  100 * telem.SecondTS,
				}, 0
			},
		),
		Entry("over a clock with a stamp at the start",
			func(ctx SpecContext) (cesium.WriterConfig, int) {
				wrote(ctx, seconds(10), d1, d2)
				wrote(ctx, seconds(20), d2)
				return cesium.WriterConfig{
					Groups: []cesium.Group{group(d1)},
					Start:  20 * telem.SecondTS,
				}, 0
			},
		),
		Entry("of a writer that stores nothing, over the clock of its keys",
			func(ctx SpecContext) (cesium.WriterConfig, int) {
				wrote(ctx, seconds(10), d1)
				return cesium.WriterConfig{
					Groups:   []cesium.Group{group(d1)},
					Start:    100 * telem.SecondTS,
					Unstored: true,
				}, 0
			},
		),
	)

	It("Should continue an older clock when an open writer writes the clock of the "+
		"newest segment, with no lease and no file", func(ctx SpecContext) {
		older := wrote(ctx, seconds(10, 11), d2)
		newer := wrote(ctx, seconds(20), onOther)
		mover := open(ctx, 30, d2, onOther)
		Expect(mover.Clocks()).To(Equal([]cesium.ChannelKey{newer}))
		commit(ctx, mover, seconds(30), d2, onOther)
		files, leased := countFiles(fs, ""), lease.count()
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:      chTypes,
			Groups:     []cesium.Group{group(d2)},
			Start:      40 * telem.SecondTS,
			Inheriting: true,
		}))
		Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{older}))
		Expect(lease.count()).To(Equal(leased))
		Expect(countFiles(fs, "")).To(Equal(files))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(mover.Close(ctx)).To(Succeed())
	})

	It("Should give a group another clock when another writer takes the one that it "+
		"picked before it opens", func(ctx SpecContext) {
		clock := wrote(ctx, seconds(10, 11), d1, d2)
		// The second group needs a new clock, so the lease comes between the pick of
		// the first group and its open.
		var taker *cesium.Writer
		lease.during = func() { taker = open(ctx, 20, d2) }
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:  chTypes,
			Groups: []cesium.Group{group(d1), group(onOther)},
			Start:  20 * telem.SecondTS,
		}))
		Expect(taker.Clocks()).To(Equal([]cesium.ChannelKey{clock}))
		Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{
			firstLeased + 2, firstLeased + 1,
		}))
		commit(ctx, w, seconds(20), d1)
		commit(ctx, taker, seconds(21), d2)
		Expect(w.Close(ctx)).To(Succeed())
		Expect(taker.Close(ctx)).To(Succeed())
		Expect(values(ctx, telem.TimeRangeMax, d1)).To(Equal([]int64{10, 11, 20}))
		Expect(values(ctx, telem.TimeRangeMax, d2)).To(Equal([]int64{10, 11, 21}))
	})

	It("Should return the clock of each group in the order of the groups", func(
		ctx SpecContext,
	) {
		continued := wrote(ctx, seconds(5), d2)
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:  chTypes,
			Groups: []cesium.Group{group(d1), group(d2), group(d3)},
			Start:  10 * telem.SecondTS,
		}))
		Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{
			firstLeased + 1, continued, firstLeased + 2,
		}))
		Expect(w.Close(ctx)).To(Succeed())
		one := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    chTypes,
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx, d1},
			Start:    10 * telem.SecondTS,
		}))
		Expect(one.Clocks()).To(Equal([]cesium.ChannelKey{idx}))
		Expect(one.Close(ctx)).To(Succeed())
	})

	DescribeTable("Should read a key that moved between clocks in the order of its "+
		"stamps",
		func(ctx SpecContext, move func(ctx SpecContext)) {
			wrote(ctx, seconds(10, 11), d1, d2)
			move(ctx)
			Expect(values(ctx, telem.TimeRangeMax, d1)).
				To(Equal([]int64{10, 11, 20, 21, 30}))
			Expect(values(ctx, telem.NewRangeSeconds(11, 21), d1)).
				To(Equal([]int64{11, 20}))
			Expect(values(ctx, telem.NewRangeSeconds(21, 31), d1)).
				To(Equal([]int64{21, 30}))
		},
		Entry("from a picked clock to its index and on", func(ctx SpecContext) {
			wroteOn(ctx, idx, seconds(20, 21), d1)
			wrote(ctx, seconds(30), d1)
		}),
		Entry("between picked clocks", func(ctx SpecContext) {
			wrote(ctx, seconds(15), onOther)
			w := open(ctx, 20, onOther)
			wrote(ctx, seconds(20, 21), d1, d3)
			Expect(w.Close(ctx)).To(Succeed())
			wrote(ctx, seconds(30), onOther, d1)
		}),
	)

	DescribeTable(
		"Should hold at most the chunk size in each chunk of a read of a key "+
			"on several clocks",
		func(ctx SpecContext, prev bool) {
			wrote(ctx, seconds(10, 11), d1, d2)
			wroteOn(ctx, idx, seconds(20, 21), d1)
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			start(ctx, cesium.WithChunkSize(3))
			iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Bounds:   telem.TimeRangeMax,
				Channels: []cesium.ChannelKey{d1},
			}))
			DeferCleanup(func() { Expect(iter.Close()).To(Succeed()) })
			seek, read := iter.SeekFirst, iter.NextChunks
			if prev {
				seek, read = iter.SeekLast, iter.PrevChunks
			}
			Expect(seek(ctx)).To(BeTrue())
			var (
				sizes []int64
				got   []int64
			)
			Expect(read(ctx, 100*telem.Second, func(fr cesium.Frame) error {
				sizes = append(sizes, fr.Get(d1).Len())
				for _, s := range fr.Get(d1).Series {
					got = append(got, s.Unmarshal[int64]()...)
				}
				return nil
			})).To(BeTrue())
			Expect(sizes).To(HaveEach(BeNumerically("<=", 3)))
			Expect(got).To(Equal([]int64{10, 11, 20, 21}))
		},
		Entry("forward", false),
		Entry("backward", true),
	)

	It("Should delete a time range of a key at the stamps of its picked clock", func(
		ctx SpecContext,
	) {
		wrote(ctx, seconds(10, 11, 12, 13), d1, d2)
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{d1},
			nil,
			telem.NewRangeSeconds(11, 13),
		)).To(Succeed())
		Expect(values(ctx, telem.TimeRangeMax, d1)).To(Equal([]int64{10, 13}))
		Expect(values(ctx, telem.TimeRangeMax, d2)).To(Equal([]int64{10, 11, 12, 13}))
	})

	Describe("A channel that stored its own stamps", func() {
		// stampsOf reads the samples of idx in tr, and the time of each, in seconds.
		stampsOf := func(ctx SpecContext, tr telem.TimeRange) (samples, times []int64) {
			GinkgoHelper()
			iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Bounds:   tr,
				Channels: []cesium.ChannelKey{idx},
				Timed:    []cesium.ChannelKey{idx},
			}))
			defer func() { Expect(iter.Close()).To(Succeed()) }()
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(iter.Next(ctx, telem.TimeSpanMax)).To(BeTrue())
			fr := iter.Value()
			for _, s := range fr.Get(idx).Series {
				for _, ts := range s.Unmarshal[telem.TimeStamp]() {
					samples = append(samples, int64(ts/telem.SecondTS))
				}
				for _, time := range fr.Get(s.Clock).Series {
					if s.Clock == idx || time.Alignment != s.Alignment {
						continue
					}
					for _, ts := range time.Unmarshal[telem.TimeStamp]() {
						times = append(times, int64(ts/telem.SecondTS))
					}
				}
			}
			return samples, times
		}
		// writeData writes samples as the data of idx at the seconds at.
		writeData := func(ctx SpecContext, at, samples []telem.TimeStamp) cesium.ChannelKey {
			GinkgoHelper()
			w := open(ctx, at[0], idx)
			clock := w.Clocks()[0]
			mustWrite(ctx, w, telem.MultiFrame(
				[]cesium.ChannelKey{clock, idx},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(at...),
					telem.NewSeriesSecondsTSV(samples...),
				},
			))
			mustCommit(ctx, w)
			Expect(w.Close(ctx)).To(Succeed())
			return clock
		}
		// writeTimeOf writes samples as the data of key on the stored times of source,
		// at the seconds at.
		writeTimeOf := func(
			ctx SpecContext,
			source, key cesium.ChannelKey,
			at, samples []telem.TimeStamp,
		) {
			GinkgoHelper()
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types: chTypes,
				Groups: []cesium.Group{
					{TimeOf: source, Keys: []cesium.ChannelKey{key}},
				},
				Start: at[0] * telem.SecondTS,
			}))
			mustWrite(ctx, w, telem.MultiFrame(
				[]cesium.ChannelKey{w.Clocks()[0], key},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(at...),
					telem.NewSeriesSecondsTSV(samples...),
				},
			))
			mustCommit(ctx, w)
			Expect(w.Close(ctx)).To(Succeed())
		}
		restart := func(ctx SpecContext) {
			GinkgoHelper()
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			start(ctx)
		}

		DescribeTable("Should store new samples as data on a picked clock, and keep "+
			"its older ones",
			func(ctx SpecContext, recorded bool) {
				wroteOn(ctx, idx, seconds(10, 11))
				if !recorded {
					db.SetRecordedClocks([]cesium.ChannelKey{other})
				}
				// A read before the change makes the engine hold idx as an index.
				samples, times := stampsOf(ctx, telem.TimeRangeMax)
				Expect(samples).To(Equal([]int64{10, 11}))
				Expect(times).To(BeEmpty())
				clock := writeData(ctx, seconds(20, 21), seconds(120, 121))
				Expect(clock).To(Equal(firstLeased))
				check := func() {
					GinkgoHelper()
					samples, times = stampsOf(ctx, telem.TimeRangeMax)
					Expect(samples).To(Equal([]int64{10, 11, 120, 121}))
					Expect(times).To(Equal([]int64{20, 21}))
					samples, times = stampsOf(ctx, telem.NewRangeSeconds(11, 21))
					Expect(samples).To(Equal([]int64{11, 120}))
					Expect(times).To(Equal([]int64{20}))
				}
				check()
				restart(ctx)
				check()
				Expect(writeData(ctx, seconds(30), seconds(130))).To(Equal(clock))
				samples, times = stampsOf(ctx, telem.TimeRangeMax)
				Expect(samples).To(Equal([]int64{10, 11, 120, 121, 130}))
				Expect(times).To(Equal([]int64{20, 21, 30}))
			},
			Entry("while SetRecordedClocks names it", true),
			Entry("once SetRecordedClocks does not name it", false),
		)

		It("Should share a picked clock with a key that has no samples", func(
			ctx SpecContext,
		) {
			wroteOn(ctx, idx, seconds(10, 11))
			db.SetRecordedClocks([]cesium.ChannelKey{other})
			w := open(ctx, 20, idx, d1)
			clock := w.Clocks()[0]
			mustWrite(ctx, w, telem.MultiFrame(
				[]cesium.ChannelKey{clock, idx, d1},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(20, 21),
					telem.NewSeriesSecondsTSV(120, 121),
					telem.NewSeriesV[int64](20, 21),
				},
			))
			mustCommit(ctx, w)
			Expect(w.Close(ctx)).To(Succeed())
			Expect(clock).To(Equal(firstLeased))
			Expect(wrote(ctx, seconds(30, 31), d1)).To(Equal(clock))
			samples, times := stampsOf(ctx, telem.TimeRangeMax)
			Expect(samples).To(Equal([]int64{10, 11, 120, 121}))
			Expect(times).To(Equal([]int64{20, 21}))
			Expect(values(ctx, telem.TimeRangeMax, d1)).
				To(Equal([]int64{20, 21, 30, 31}))
		})

		It(
			"Should share a picked clock with a key whose records lie beside its own in "+
				"a large part, and not with a key that it times there",
			func(ctx SpecContext) {
				stop()
				Expect(db.Close(ctx)).To(Succeed())
				now := timetestutil.NewClock(
					time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC),
				)
				watch, taken := watchHeads()
				start(ctx, cesium.WithClock(now), watch, cesium.WithPartSize(1))
				wroteOn(ctx, idx, seconds(10, 11), d1)
				// A part of more than one chunk names its clocks for all its keys.
				many := make([]cesium.ChannelKey, 0, 2001)
				for range 2000 {
					key := GenerateChannelKey()
					chTypes[key] = telem.Int64T
					many = append(many, key)
				}
				wroteOn(ctx, other, seconds(10, 11), append(many, onOther)...)
				switchTwice(now, taken)
				Expect(MustSucceed(fs.Stat(partFile)).Size()).
					To(BeNumerically(">", 128*telem.Kilobyte))
				Expect(db.OpenWriter(ctx, cesium.WriterConfig{
					Types:  chTypes,
					Groups: []cesium.Group{group(idx, d1)},
					Start:  20 * telem.SecondTS,
				})).Error().To(matchTimesAnother("groups.0.keys"))
				w := open(ctx, 20, idx, onOther)
				Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{firstLeased}))
				Expect(w.Close(ctx)).To(Succeed())
			},
		)

		DescribeTable("Should share a picked clock with a key that it timed, once its "+
			"own newer samples are data", func(ctx SpecContext, parts bool) {
			now := timetestutil.NewClock(
				time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC),
			)
			watch, taken := watchHeads()
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			start(ctx, cesium.WithClock(now), watch, cesium.WithPartSize(1))
			wroteOn(ctx, idx, seconds(10, 11), d1)
			clock := writeData(ctx, seconds(20, 21), seconds(120, 121))
			if parts {
				// The records then lie in parts, and none in memory.
				switchTwice(now, taken)
				restart(ctx)
			}
			w := open(ctx, 30, idx, d1)
			Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{clock}))
			mustWrite(ctx, w, telem.MultiFrame(
				[]cesium.ChannelKey{clock, idx, d1},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(30, 31),
					telem.NewSeriesSecondsTSV(130, 131),
					telem.NewSeriesV[int64](30, 31),
				},
			))
			mustCommit(ctx, w)
			Expect(w.Close(ctx)).To(Succeed())
			check := func() {
				GinkgoHelper()
				samples, times := stampsOf(ctx, telem.TimeRangeMax)
				Expect(samples).To(Equal([]int64{10, 11, 120, 121, 130, 131}))
				Expect(times).To(Equal([]int64{20, 21, 30, 31}))
				Expect(values(ctx, telem.TimeRangeMax, d1)).
					To(Equal([]int64{10, 11, 30, 31}))
				Expect(values(ctx, telem.NewRangeSeconds(11, 31), d1)).
					To(Equal([]int64{11, 30}))
			}
			check()
			restart(ctx)
			check()
		},
			Entry("in memory", false),
			Entry("in parts", true),
		)

		It(
			"Should refuse an open with a key that it times while its part cannot be read",
			func(ctx SpecContext) {
				now := timetestutil.NewClock(
					time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC),
				)
				watch, taken := watchHeads()
				stop()
				Expect(db.Close(ctx)).To(Succeed())
				start(ctx, cesium.WithClock(now), watch, cesium.WithPartSize(1))
				wroteOn(ctx, idx, seconds(10, 11))
				switchTwice(now, taken)
				// The records of d1 stay in memory, so only those of idx are lost.
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Types:    chTypes,
					Clock:    idx,
					Channels: []cesium.ChannelKey{d1},
					Start:    10 * telem.SecondTS,
				}))
				mustWrite(ctx, w, telem.UnaryFrame(d1, telem.NewSeriesV[int64](10, 11)))
				mustCommit(ctx, w)
				Expect(w.Close(ctx)).To(Succeed())
				stop()
				Expect(db.Close(ctx)).To(Succeed())
				faults := &errorLog{}
				start(ctx, cesium.WithClock(now), faults.handler())
				Expect(fs.Rename(partFile, "held")).To(Succeed())
				Expect(db.OpenWriter(ctx, cesium.WriterConfig{
					Types:  chTypes,
					Groups: []cesium.Group{group(idx, d1)},
					Start:  20 * telem.SecondTS,
				})).Error().To(matchTimesAnother("groups.0.keys"))
				Expect(faults.sent()).To(ContainElement(MatchError(place.ErrCorrupt)))
				Expect(fs.Rename("held", partFile)).To(Succeed())
			},
		)

		It("Should delete a range across the change", func(ctx SpecContext) {
			wroteOn(ctx, idx, seconds(10, 11, 12))
			writeData(ctx, seconds(20, 21, 22), seconds(120, 121, 122))
			Expect(db.DeleteTimeRange(
				ctx, []cesium.ChannelKey{idx}, nil, telem.NewRangeSeconds(11, 21),
			)).To(Succeed())
			samples, times := stampsOf(ctx, telem.TimeRangeMax)
			Expect(samples).To(Equal([]int64{10, 121, 122}))
			Expect(times).To(Equal([]int64{21, 22}))
		})

		DescribeTable("Should delete a range with the keys that it times or that time "+
			"it, in any order",
			func(ctx SpecContext, reopened bool, keys func() []cesium.ChannelKey) {
				now := timetestutil.NewClock(
					time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC),
				)
				watch, taken := watchHeads()
				stop()
				Expect(db.Close(ctx)).To(Succeed())
				start(ctx, cesium.WithClock(now), watch, cesium.WithPartSize(1))
				wroteOn(ctx, idx, seconds(10, 11, 12), d1)
				// The samples of idx from here on are data on the clock other.
				wroteOn(ctx, other, seconds(20, 21, 22), onOther)
				writeTimeOf(
					ctx,
					onOther,
					idx,
					seconds(20, 21, 22),
					seconds(120, 121, 122),
				)
				if reopened {
					// The records then lie in parts, and none in memory.
					switchTwice(now, taken)
					restart(ctx)
				}
				Expect(db.DeleteTimeRange(
					ctx, keys(), nil, telem.NewRangeSeconds(11, 22),
				)).To(Succeed())
				samples, times := stampsOf(ctx, telem.TimeRangeMax)
				Expect(samples).To(Equal([]int64{10, 122}))
				Expect(times).To(Equal([]int64{22}))
				Expect(values(ctx, telem.TimeRangeMax, d1)).To(Equal([]int64{10}))
				Expect(values(ctx, telem.TimeRangeMax, onOther)).To(Equal([]int64{22}))
			},
			Entry("the clocks last", false, func() []cesium.ChannelKey {
				return []cesium.ChannelKey{d1, onOther, idx, other}
			}),
			Entry("the clocks first", false, func() []cesium.ChannelKey {
				return []cesium.ChannelKey{other, idx, onOther, d1}
			}),
			Entry("its own clock last", false, func() []cesium.ChannelKey {
				return []cesium.ChannelKey{idx, other, d1, onOther}
			}),
			Entry("the clocks first, in parts", true, func() []cesium.ChannelKey {
				return []cesium.ChannelKey{other, idx, onOther, d1}
			}),
		)

		DescribeTable("Should delete old samples of two keys that time each other at "+
			"other times",
			func(ctx SpecContext, reopened bool, deleted ...telem.TimeRange) {
				now := timetestutil.NewClock(
					time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC),
				)
				watch, taken := watchHeads()
				stop()
				Expect(db.Close(ctx)).To(Succeed())
				start(ctx, cesium.WithClock(now), watch, cesium.WithPartSize(1))
				wroteOn(ctx, idx, seconds(10, 11, 12), d1)
				wroteOn(ctx, other, seconds(20, 21, 22), onOther)
				// The samples of idx from here on are data on the clock other.
				writeTimeOf(
					ctx,
					onOther,
					idx,
					seconds(20, 21, 22),
					seconds(120, 121, 122),
				)
				// The samples of other from here on are data on the clock idx.
				writeTimeOf(ctx, d1, other, seconds(10, 11, 12), seconds(110, 111, 112))
				if reopened {
					// The records then lie in parts, and none in memory.
					switchTwice(now, taken)
					restart(ctx)
				}
				Expect(db.DeleteTimeRange(
					ctx, []cesium.ChannelKey{idx, d1, other, onOther}, nil, deleted...,
				)).To(Succeed())
				samples, times := stampsOf(ctx, telem.TimeRangeMax)
				Expect(samples).To(Equal([]int64{120, 121, 122}))
				Expect(times).To(Equal([]int64{20, 21, 22}))
				Expect(values(ctx, telem.TimeRangeMax, d1)).To(BeEmpty())
				Expect(values(ctx, telem.TimeRangeMax, onOther)).
					To(Equal([]int64{20, 21, 22}))
			},
			Entry("in memory", false, telem.NewRangeSeconds(10, 13)),
			Entry("in memory, around the range that it keeps", false,
				telem.NewRangeSeconds(10, 13), telem.NewRangeSeconds(30, 31)),
			Entry("in parts", true, telem.NewRangeSeconds(10, 13)),
			Entry("in parts, around the range that it keeps", true,
				telem.NewRangeSeconds(10, 13), telem.NewRangeSeconds(30, 31)),
		)

		// writeValues writes values on a picked clock as the data of idx, whose data
		// type is now int64, at the seconds at.
		writeValues := func(ctx SpecContext, at []telem.TimeStamp, values ...int64) {
			GinkgoHelper()
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:  map[cesium.ChannelKey]telem.DataType{idx: telem.Int64T},
				Groups: []cesium.Group{group(idx)},
				Start:  at[0] * telem.SecondTS,
			}))
			mustWrite(ctx, w, telem.MultiFrame(
				[]cesium.ChannelKey{w.Clocks()[0], idx},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(at...), telem.NewSeries(values),
				},
			))
			mustCommit(ctx, w)
			Expect(w.Close(ctx)).To(Succeed())
		}

		DescribeTable("Should refuse a delete of the stamps of old samples in parts",
			func(ctx SpecContext, newer func(SpecContext)) {
				now := timetestutil.NewClock(
					time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC),
				)
				watch, taken := watchHeads()
				stop()
				Expect(db.Close(ctx)).To(Succeed())
				start(ctx, cesium.WithClock(now), watch, cesium.WithPartSize(1))
				wroteOn(ctx, idx, seconds(10, 11, 12), d1)
				switchTwice(now, taken)
				newer(ctx)
				Expect(db.DeleteTimeRange(
					ctx, []cesium.ChannelKey{idx}, nil, telem.NewRangeSeconds(10, 13),
				)).To(MatchError(ContainSubstring("needs these timestamps")))
				Expect(
					values(ctx, telem.TimeRangeMax, d1),
				).To(Equal([]int64{10, 11, 12}))
			},
			Entry("with no newer samples", func(SpecContext) {}),
			Entry("with newer samples in memory", func(ctx SpecContext) {
				writeData(ctx, seconds(20, 21), seconds(120, 121))
			}),
			Entry("with newer samples of another data type in memory", func(
				ctx SpecContext,
			) {
				writeValues(ctx, seconds(20, 21), 1, 2)
			}),
		)

		It("Should lose all of its samples in a delete", func(ctx SpecContext) {
			wroteOn(ctx, idx, seconds(10, 11))
			writeData(ctx, seconds(20, 21), seconds(120, 121))
			db.SetRecordedClocks([]cesium.ChannelKey{other})
			Expect(db.Delete([]cesium.ChannelKey{idx})).To(Succeed())
			Eventually(func(g Gomega) {
				for _, stored := range MustSucceed(db.Keys()) {
					g.Expect(stored.Key).ToNot(Equal(idx))
				}
			}).Should(Succeed())
		})

		It("Should take the times of a part of a commit", func(ctx SpecContext) {
			wroteOn(ctx, idx, seconds(10, 11))
			// A read before the change makes the engine hold idx as an index.
			stampsOf(ctx, telem.TimeRangeMax)
			wrote(ctx, seconds(20, 21, 22, 23), onOther)
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types: chTypes,
				Groups: []cesium.Group{{
					TimeOf: onOther, Keys: []cesium.ChannelKey{idx},
				}},
				Start: 22 * telem.SecondTS,
			}))
			mustWrite(ctx, w, telem.MultiFrame(
				[]cesium.ChannelKey{w.Clocks()[0], idx},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(22, 23),
					telem.NewSeriesSecondsTSV(122, 123),
				},
			))
			mustCommit(ctx, w)
			Expect(w.Close(ctx)).To(Succeed())
			samples, times := stampsOf(ctx, telem.TimeRangeMax)
			Expect(samples).To(Equal([]int64{10, 11, 122, 123}))
			Expect(times).To(Equal([]int64{22, 23}))
		})
	})

	Describe("A clock with no channel", func() {
		var clock cesium.ChannelKey
		shut := func(ctx SpecContext) {
			GinkgoHelper()
			stop()
			Expect(db.Close(ctx)).To(Succeed())
		}
		// reopen closes db and opens it again on fs, and returns its reports.
		reopen := func(ctx SpecContext) <-chan error {
			GinkgoHelper()
			shut(ctx)
			errs := make(chan error, 4)
			start(ctx, cesium.WithErrorHandler(func(err error) { errs <- err }))
			return errs
		}
		channelFile := func(key cesium.ChannelKey) string {
			return path.Join(channelKeyToPath(key), "channel")
		}
		BeforeEach(func(ctx SpecContext) {
			clock = wrote(ctx, seconds(10, 11, 12), d1, d2)
			Expect(clock).To(Equal(firstLeased))
		})

		It("Should hold the stamps of its keys in a directory with no channel file",
			func(ctx SpecContext) {
				Expect(values(ctx, telem.NewRangeSeconds(11, 12), d2)).
					To(Equal([]int64{11}))
				Expect(fs.Exists(channelKeyToPath(clock))).To(BeTrue())
				Expect(fs.Exists(channelFile(clock))).To(BeFalse())
			})

		It("Should load at the next open with no report", func(ctx SpecContext) {
			errs := reopen(ctx)
			Expect(values(ctx, telem.NewRangeSeconds(11, 13), d1)).
				To(Equal([]int64{11, 12}))
			Expect(wrote(ctx, seconds(20), d1, d2)).To(Equal(clock))
			Expect(errs).ToNot(Receive())
		})

		It("Should load at the next open with no report once parts hold its records",
			func(ctx SpecContext) {
				shut(ctx)
				now := timetestutil.NewClock(
					time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC),
				)
				watch, taken := watchHeads()
				start(ctx, cesium.WithClock(now), watch, cesium.WithPartSize(1))
				Expect(wrote(ctx, seconds(20, 21), d1, d2)).To(Equal(clock))
				switchTwice(now, taken)
				Expect(fs.Exists(partFile)).To(BeTrue())
				shut(ctx)
				errs := make(chan error, 4)
				start(
					ctx,
					cesium.WithClock(now),
					cesium.WithPartSize(1),
					cesium.WithErrorHandler(func(err error) { errs <- err }),
				)
				Expect(values(ctx, telem.NewRangeSeconds(11, 22), d1)).
					To(Equal([]int64{11, 12, 20, 21}))
				Expect(db.Keys()).To(ContainElement(SatisfyAll(
					HaveField("Key", clock),
					HaveField("Users", ConsistOf(d1, d2)),
				)))
				Expect(errs).ToNot(Receive())
			})

		DescribeTable("Should keep its clock for a writer of its keys once parts hold "+
			"its records",
			func(ctx SpecContext, reopened, noStart bool) {
				shut(ctx)
				now := timetestutil.NewClock(
					time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC),
				)
				watch, taken := watchHeads()
				opts := []cesium.Option{
					cesium.WithClock(now),
					watch,
					cesium.WithPartSize(1),
				}
				start(ctx, opts...)
				Expect(wrote(ctx, seconds(20, 21), d1, d2)).To(Equal(clock))
				switchTwice(now, taken)
				Expect(fs.Exists(partFile)).To(BeTrue())
				if reopened {
					shut(ctx)
					start(ctx, opts...)
				}
				cfg := cesium.WriterConfig{
					Groups: []cesium.Group{group(d1, d2)},
					Types:  chTypes,
				}
				if !noStart {
					cfg.Start = 30 * telem.SecondTS
				}
				w := MustSucceed(db.OpenWriter(ctx, cfg))
				Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{clock}))
				commit(ctx, w, seconds(30), d1, d2)
				Expect(w.Close(ctx)).To(Succeed())
				Expect(lease.count()).To(Equal(1))
				Expect(values(ctx, telem.NewRangeSeconds(11, 31), d1)).
					To(Equal([]int64{11, 12, 20, 21, 30}))
			},
			Entry("with a start", false, false),
			Entry("with no start", false, true),
			Entry("after the DB opens again", true, false),
		)

		It("Should not offer an index channel that parts hold as the clock of a key",
			func(ctx SpecContext) {
				shut(ctx)
				now := timetestutil.NewClock(
					time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC),
				)
				watch, taken := watchHeads()
				start(ctx, cesium.WithClock(now), watch, cesium.WithPartSize(1))
				wroteOn(ctx, idx, seconds(20, 21), d1)
				switchTwice(now, taken)
				Expect(fs.Exists(partFile)).To(BeTrue())
				opening, cancel := context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
				w := MustSucceed(db.OpenWriter(opening, cesium.WriterConfig{
					Types:  chTypes,
					Groups: []cesium.Group{group(d1, d2)},
					Start:  30 * telem.SecondTS,
				}))
				Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{clock}))
				Expect(w.Close(ctx)).To(Succeed())
			})

		It("Should appear as a clock in the stored keys", func(ctx SpecContext) {
			beClock := SatisfyAll(
				HaveField("Key", clock),
				HaveField("Users", ConsistOf(d1, d2)),
				HaveField("Size", BeNumerically(">", 0)),
			)
			keys := MustSucceed(db.Keys())
			Expect(keys).To(ContainElement(beClock))
			Expect(slices.DeleteFunc(keys, func(k cesium.StoredKey) bool {
				return len(k.Users) == 0
			})).To(HaveLen(1))
			reopen(ctx)
			Expect(db.Keys()).To(ContainElement(beClock))
		})

		It("Should lose its directory once a delete drops it", func(ctx SpecContext) {
			Expect(db.Delete([]cesium.ChannelKey{d1, d2, clock})).To(Succeed())
			Eventually(func() (bool, error) {
				return fs.Exists(channelKeyToPath(clock))
			}).WithTimeout(EventuallyTimeout).Should(BeFalse())
			errs := reopen(ctx)
			Expect(fs.Exists(channelKeyToPath(clock))).To(BeFalse())
			Expect(db.Keys()).ToNot(ContainElement(HaveField("Key", clock)))
			Expect(errs).ToNot(Receive())
		})

		DescribeTable("Should lose at open the directory that a crash left before the "+
			"log named a segment in it, with no report",
			func(ctx SpecContext, segment bool) {
				shut(ctx)
				left := channelKeyToPath(clock + 1)
				dir := MustSucceed(fs.Sub(left))
				if segment {
					f := MustSucceed(dir.Open(
						"0000000000000009.seg",
						os.O_CREATE|os.O_RDWR,
					))
					Expect(f.Close()).To(Succeed())
				}
				errs := reopen(ctx)
				Expect(fs.Exists(left)).To(BeFalse())
				Expect(errs).ToNot(Receive())
			},
			Entry("with no file in it", false),
			Entry("with a segment file in it", true),
		)
	})

	Describe("The directory of a new clock", func() {
		It("Should survive a crash after a sync of the writer", func(ctx SpecContext) {
			disk := MustSucceed(fault.New(fault.Config{}))
			fs = disk
			start(ctx)
			create()
			w := open(ctx, 10, d1)
			commit(ctx, w, seconds(10, 11), d1)
			Expect(w.Sync(ctx)).To(Succeed())
			image := MustSucceed(disk.Crash(fault.CrashConfig{}))
			Expect(w.Close(ctx)).To(Succeed())
			clock := w.Clocks()[0]
			fs = image
			errs := make(chan error, 4)
			start(ctx, cesium.WithErrorHandler(func(err error) { errs <- err }))
			Expect(values(ctx, telem.TimeRangeMax, d1)).To(Equal([]int64{10, 11}))
			Expect(wrote(ctx, seconds(20), d1)).To(Equal(clock))
			Expect(errs).ToNot(Receive())
		})

		It("Should stop the first segment of the clock when its sync fails", func(
			ctx SpecContext,
		) {
			refuse := &atomic.Bool{}
			fs = failWhile(xfs.NewMem(), rootSync, refuse, errRootRefused)
			start(ctx)
			create()
			w := open(ctx, 10, d1)
			clock := w.Clocks()[0]
			refuse.Store(true)
			Expect(w.Write(ctx, frame(clock, seconds(10), d1), nil)).Error().
				To(MatchError(errRootRefused))
			refuse.Store(false)
			Expect(w.Close(ctx)).To(MatchError(errRootRefused))
			Expect(countFiles(fs, channelKeyToPath(clock))).To(BeZero())
			Expect(values(ctx, telem.TimeRangeMax, d1)).To(BeEmpty())
		})
	})

	It("Should fail the open with the error of the lease, and make no file", func(
		ctx SpecContext,
	) {
		errLease := errors.New("lease refused")
		lease.err = errLease
		files := countFiles(fs, "")
		Expect(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:  chTypes,
			Groups: []cesium.Group{group(d1)},
		})).Error().To(MatchError(errLease))
		Expect(countFiles(fs, "")).To(Equal(files))
	})

	It("Should fail an open that needs a new clock on a DB with no clock keys", func(
		ctx SpecContext,
	) {
		bare := mustOpenDBOnFS(ctx, xfs.NewMem())
		index, data := GenerateChannelKey(), GenerateChannelKey()
		bare.SetRecordedClocks([]cesium.ChannelKey{index})
		Expect(bare.OpenWriter(ctx, cesium.WriterConfig{
			Types:  testutil.Types(withIndex(index, data, telem.Int64T)...),
			Groups: []cesium.Group{group(data)},
		})).Error().To(MatchError(ContainSubstring("no clock keys")))
	})

	It("Should fail an open that must pick a clock before SetRecordedClocks", func(
		ctx SpecContext,
	) {
		fresh := &clockLease{}
		bare := mustOpenDBOnFS(
			ctx,
			xfs.NewMem(),
			cesium.WithClockKeys(fresh.take),
		)
		index, data := GenerateChannelKey(), GenerateChannelKey()
		Expect(bare.OpenWriter(ctx, cesium.WriterConfig{
			Types:  testutil.Types(withIndex(index, data, telem.Int64T)...),
			Groups: []cesium.Group{group(data)},
		})).Error().To(MatchError(ContainSubstring("SetRecordedClocks was not called")))
		Expect(fresh.count()).To(BeZero())
	})

	DescribeTable("Should refuse an open before it leases a clock or makes a file",
		func(
			ctx SpecContext,
			setup func(ctx SpecContext) (groups []cesium.Group, at telem.TimeStamp),
			refusal func() types.GomegaMatcher,
		) {
			groups, at := setup(ctx)
			files, leased := countFiles(fs, ""), lease.count()
			Expect(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:  chTypes,
				Groups: groups,
				Start:  at * telem.SecondTS,
			})).Error().To(refusal())
			Expect(lease.count()).To(Equal(leased))
			Expect(countFiles(fs, "")).To(Equal(files))
		},
		Entry("of a group that holds the clock of another of its keys",
			func(ctx SpecContext) ([]cesium.Group, telem.TimeStamp) {
				wroteOn(ctx, idx, seconds(1), d1)
				return []cesium.Group{group(d2), group(idx, d1)}, 10
			},
			func() types.GomegaMatcher { return matchTimesAnother("groups.1.keys") },
		),
		Entry("of a group that holds the clock of a key of another group",
			func(ctx SpecContext) ([]cesium.Group, telem.TimeStamp) {
				wroteOn(ctx, idx, seconds(1), d1)
				return []cesium.Group{group(d1), group(idx)}, 10
			},
			func() types.GomegaMatcher { return matchTimesAnother("groups.1.keys") },
		),
		Entry("of a group that holds the older clock of a key",
			func(ctx SpecContext) ([]cesium.Group, telem.TimeStamp) {
				wroteOn(ctx, idx, seconds(1), d1)
				wrote(ctx, seconds(2), d1)
				return []cesium.Group{group(idx, d1)}, 10
			},
			func() types.GomegaMatcher { return matchTimesAnother("groups.0.keys") },
		),
		Entry("of a key that the writer gives no data type for",
			func(SpecContext) ([]cesium.Group, telem.TimeStamp) {
				return []cesium.Group{group(d1, GenerateChannelKey())}, 10
			},
			func() types.GomegaMatcher {
				return SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("types")),
					MatchError(ContainSubstring(
						"the writer gives no data type for the channel",
					)),
				)
			},
		),
		Entry("from a start inside stored data",
			func(ctx SpecContext) ([]cesium.Group, telem.TimeStamp) {
				wroteOn(ctx, idx, seconds(10, 11, 12), d1)
				return []cesium.Group{group(d1)}, 11
			},
			func() types.GomegaMatcher {
				return SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("inside its stored data")),
				)
			},
		),
		Entry("of a channel that another writer holds",
			func(ctx SpecContext) ([]cesium.Group, telem.TimeStamp) {
				w := openOn(ctx, 10, idx, d1)
				DeferCleanup(func(ctx SpecContext) {
					Expect(w.Close(ctx)).To(Succeed())
				})
				return []cesium.Group{group(d1)}, 20
			},
			func() types.GomegaMatcher {
				return matchHeld(d1, (20 * telem.SecondTS).Range(telem.TimeStampMax))
			},
		),
		Entry("whose later group starts inside stored data",
			func(ctx SpecContext) ([]cesium.Group, telem.TimeStamp) {
				wroteOn(ctx, other, seconds(10, 11, 12), onOther)
				return []cesium.Group{group(d1), group(onOther)}, 11
			},
			func() types.GomegaMatcher {
				return SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("inside its stored data")),
				)
			},
		),
	)
})
