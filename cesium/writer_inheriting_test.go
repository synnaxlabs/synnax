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
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/index"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/invariants"
	"github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("An inheriting writer", func() {
	var (
		db          *cesium.DB
		clock, data cesium.ChannelKey
		dataTypes   map[cesium.ChannelKey]telem.DataType
		// files is the file system of db.
		files *fstestutil.Interceptor
	)
	BeforeEach(func() {
		DeferCleanup(func() { db, dataTypes, files = nil, nil, nil })
	})
	BeforeEach(func(ctx SpecContext) {
		files = fstestutil.Intercept(fs.NewMem())
		db = mustOpenDBOnFS(ctx, files, cesium.WithRandom(rand.NewPCG(1, 2)))
		clock, data = GenerateChannelKey(), GenerateChannelKey()
		dataTypes = testutil.Types(withIndex(clock, data, telem.Int64T)...)
	})
	config := func(keys ...cesium.ChannelKey) cesium.WriterConfig {
		return cesium.WriterConfig{
			Channels: keys,
			Types:    dataTypes,
			Clock:    clock,
			Start:    10 * telem.SecondTS,
		}
	}
	stored := func(ctx SpecContext, key cesium.ChannelKey) int64 {
		GinkgoHelper()
		return MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key).Len()
	}
	// committedFirst opens a writer of keys, which holds the clock, and commits
	// four samples at seconds 10 to 13.
	committedFirst := func(ctx SpecContext, keys ...cesium.ChannelKey) *cesium.Writer {
		GinkgoHelper()
		w := MustSucceed(db.OpenWriter(ctx, config(keys...)))
		series := []telem.Series{telem.NewSeriesSecondsTSV(10, 11, 12, 13)}
		if len(keys) > 1 {
			series = append(series, telem.NewSeriesV[int64](1, 2, 3, 4))
		}
		mustWrite(ctx, w, telem.MultiFrame(keys, series))
		MustSucceed2(w.Commit(ctx, nil))
		return w
	}
	// next is the config of an inheriting writer of keys that starts after the samples
	// of committedFirst.
	next := func(keys ...cesium.ChannelKey) cesium.WriterConfig {
		cfg := config(keys...)
		cfg.Start = 13*telem.SecondTS + 1
		cfg.Inheriting = true
		return cfg
	}
	// after opens an inheriting writer of cfg, closes from, and returns the writer.
	after := func(
		ctx SpecContext,
		from *cesium.Writer,
		cfg cesium.WriterConfig,
	) *cesium.Writer {
		GinkgoHelper()
		cfg.Inheriting = true
		w := MustSucceed(db.OpenWriter(ctx, cfg))
		Expect(from.Close(ctx)).To(Succeed())
		return w
	}
	// segmentsOf returns the names of the segment files of key.
	segmentsOf := func(key cesium.ChannelKey) []string {
		GinkgoHelper()
		return slices.DeleteFunc(
			entryNames(files, strconv.Itoa(int(key))),
			func(name string) bool { return !strings.HasSuffix(name, ".seg") },
		)
	}

	DescribeTable(
		"Should start a new segment only for a write before the last stamp of the open one",
		func(ctx SpecContext, start, first telem.TimeStamp, segments int) {
			keys := []cesium.ChannelKey{clock, data}
			write := func(w *cesium.Writer, at telem.TimeStamp) {
				GinkgoHelper()
				mustWrite(ctx, w, telem.MultiFrame(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(at, at+1), telem.NewSeriesV[int64](1, 2),
				}))
				MustSucceed2(w.Commit(ctx, nil))
			}
			w := after(ctx, committedFirst(ctx, keys...), next(keys...))
			write(w, 20)
			write(w, 22)
			Expect(w.Close(ctx)).To(Succeed())
			cfg := config(keys...)
			cfg.Start = start * telem.SecondTS
			w = MustSucceed(db.OpenWriter(ctx, cfg))
			write(w, first)
			Expect(w.SyncDue()).To(HaveLen(segments - 1))
			write(w, first+2)
			Expect(w.Close(ctx)).To(Succeed())
			for _, key := range keys {
				Expect(segmentsOf(key)).To(HaveLen(segments))
				Expect(stored(ctx, key)).To(BeEquivalentTo(12))
			}
		},
		Entry("when the stamps only rise", telem.TimeStamp(30), telem.TimeStamp(30), 1),
		Entry("when the first write comes before the start of its writer",
			telem.TimeStamp(30), telem.TimeStamp(2), 2),
	)

	DescribeTable(
		"Should let a waiting writer go on after a writer that got the channels back and "+
			"committed nothing",
		func(ctx SpecContext, last telem.TimeStamp, dataType telem.DataType) {
			keys := []cesium.ChannelKey{clock, data}
			first := MustSucceed(db.OpenWriter(ctx, config(keys...)))
			cfg := config(keys...)
			cfg.Inheriting = true
			cfg.Types = maps.Clone(dataTypes)
			cfg.Types[data] = dataType
			silent := MustSucceed(db.OpenWriter(ctx, cfg))
			cfg.Start, cfg.Types = 11*telem.SecondTS, dataTypes
			waiting := MustSucceed(db.OpenWriter(ctx, cfg))
			write := func(
				w *cesium.Writer,
				dataType telem.DataType,
				stamps ...telem.TimeStamp,
			) {
				GinkgoHelper()
				mustWrite(ctx, w, telem.MultiFrame(keys, []telem.Series{
					telem.NewSeries(stamps),
					telem.MakeSeries(dataType, len(stamps)),
				}))
			}
			write(first, telem.Int64T, 10*telem.SecondTS, last)
			mustCommit(ctx, first)
			Expect(first.Close(ctx)).To(Succeed())
			write(silent, dataType, last+telem.SecondTS)
			Expect(silent.Close(ctx)).To(Succeed())
			write(waiting, telem.Int64T, last+2*telem.SecondTS)
			mustCommit(ctx, waiting)
			Expect(waiting.Close(ctx)).To(Succeed())
			Expect(stored(ctx, clock)).To(Equal(int64(3)))
			Expect(stored(ctx, data)).To(Equal(int64(3)))
		},
		Entry(
			"in the open segments of the last commit",
			13*telem.SecondTS,
			telem.Int64T,
		),
		Entry(
			"after the last commit sealed its segments",
			10*telem.SecondTS+7*telem.DayTS,
			telem.Int64T,
		),
		Entry("in another data type", 13*telem.SecondTS, telem.Int32T),
	)

	It(
		"Should let a waiting writer go on after a writer that wrote only earlier samples",
		func(ctx SpecContext) {
			cfg := config(clock)
			first := MustSucceed(db.OpenWriter(ctx, cfg))
			cfg.Start, cfg.Inheriting = 11*telem.SecondTS, true
			early := MustSucceed(db.OpenWriter(ctx, cfg))
			waiting := MustSucceed(db.OpenWriter(ctx, cfg))
			for _, step := range []struct {
				w      *cesium.Writer
				stamps telem.Series
			}{
				{first, telem.NewSeriesSecondsTSV(10, 13)},
				{early, telem.NewSeriesSecondsTSV(5, 6)},
				{waiting, telem.NewSeriesSecondsTSV(14)},
			} {
				mustWrite(ctx, step.w, telem.UnaryFrame(clock, step.stamps))
				mustCommit(ctx, step.w)
				Expect(step.w.Close(ctx)).To(Succeed())
			}
			Expect(stored(ctx, clock)).To(Equal(int64(5)))
		},
	)

	Describe("With stored data past the start of a waiting writer", func() {
		// answer opens a database that stores the stamps of before. A holder that
		// starts at 10 s commits samples and closes, and a waiting writer that starts
		// at 20 s then writes stamps. answer returns the stored stamps in seconds, and
		// the error of the waiting writer. With restart, the database opens again
		// before the holder.
		answer := func(
			ctx SpecContext,
			restart bool,
			before, samples, stamps []telem.TimeStamp,
		) ([]int64, error) {
			GinkgoHelper()
			disk := fs.NewMem()
			var (
				db   *cesium.DB
				stop func()
			)
			open := func() {
				GinkgoHelper()
				db = openDBOnFS(ctx, disk)
				stop = StartRun(db.Run)
			}
			shut := func() {
				GinkgoHelper()
				stop()
				Expect(db.Close(ctx)).To(Succeed())
			}
			write := func(w *cesium.Writer, seconds []telem.TimeStamp) error {
				_, _, err := w.Write(ctx, telem.UnaryFrame(
					clock,
					telem.NewSeriesSecondsTSV(slices.Clone(seconds)...),
				), nil)
				if err != nil {
					return err
				}
				_, _, err = w.Commit(ctx, nil)
				return err
			}
			open()
			cfg := config(clock)
			cfg.Start = before[0] * telem.SecondTS
			backfill := MustSucceed(db.OpenWriter(ctx, cfg))
			Expect(write(backfill, before)).To(Succeed())
			Expect(backfill.Close(ctx)).To(Succeed())
			if restart {
				shut()
				open()
			}
			defer shut()
			cfg.Start = 10 * telem.SecondTS
			holder := MustSucceed(db.OpenWriter(ctx, cfg))
			cfg.Start, cfg.Inheriting = 20*telem.SecondTS, true
			waiting := MustSucceed(db.OpenWriter(ctx, cfg))
			if len(samples) > 0 {
				Expect(write(holder, samples)).To(Succeed())
			}
			Expect(holder.Close(ctx)).To(Succeed())
			err := write(waiting, stamps)
			if err == nil {
				Expect(waiting.Close(ctx)).To(Succeed())
			} else {
				Expect(waiting.Close(ctx)).To(MatchError(err))
			}
			var got []int64
			for _, s := range MustSucceed(
				db.Read(ctx, telem.TimeRangeMax, clock),
			).Get(clock).Series {
				for _, t := range s.Unmarshal[telem.TimeStamp]() {
					got = append(got, int64(t/telem.SecondTS))
				}
			}
			return got, err
		}
		for _, restart := range []bool{false, true} {
			name := "with no restart"
			if restart {
				name = "after a restart"
			}
			DescribeTable(
				"Should store the free samples of a waiting writer "+name,
				func(ctx SpecContext, before, held, stamps []telem.TimeStamp, want []int64) {
					got := MustSucceed(answer(ctx, restart, before, held, stamps))
					Expect(got).To(Equal(want))
				},
				Entry("after the stored data, and a commit of 10 s",
					[]telem.TimeStamp{19, 20, 21},
					[]telem.TimeStamp{10}, []telem.TimeStamp{22},
					[]int64{10, 19, 20, 21, 22}),
				Entry(
					"after the stored data, and no commit",
					[]telem.TimeStamp{
						19,
						20,
						21,
					},
					nil,
					[]telem.TimeStamp{22},
					[]int64{19, 20, 21, 22},
				),
				Entry("before the stored data, and a commit of 10 s",
					[]telem.TimeStamp{19, 20, 21},
					[]telem.TimeStamp{10}, []telem.TimeStamp{5, 6},
					[]int64{5, 6, 10, 19, 20, 21}),
				Entry("before the stored data, and no commit",
					[]telem.TimeStamp{19, 20, 21}, nil,
					[]telem.TimeStamp{5, 6}, []int64{5, 6, 19, 20, 21}),
				Entry("from its start to later stored data, after a commit of 10 s",
					[]telem.TimeStamp{30, 31}, []telem.TimeStamp{10},
					[]telem.TimeStamp{20, 21}, []int64{10, 20, 21, 30, 31}),
				Entry("from its start to later stored data, after no commit",
					[]telem.TimeStamp{30, 31}, nil,
					[]telem.TimeStamp{20, 21}, []int64{20, 21, 30, 31}),
			)
			DescribeTable("Should refuse a sample over stored data "+name,
				func(ctx SpecContext, held []telem.TimeStamp, stamp telem.TimeStamp,
					want []int64,
				) {
					got, err := answer(
						ctx,
						restart,
						[]telem.TimeStamp{19, 20, 21},
						held,
						[]telem.TimeStamp{stamp, 23},
					)
					Expect(err).To(MatchError(validate.ErrValidation))
					Expect(err).To(MatchError(ContainSubstring("its stored data from")))
					Expect(got).To(Equal(want))
				},
				Entry("20 s, after a commit of 10 s", []telem.TimeStamp{10},
					telem.TimeStamp(20), []int64{10, 19, 20, 21}),
				Entry("21 s, after a commit of 10 s", []telem.TimeStamp{10},
					telem.TimeStamp(21), []int64{10, 19, 20, 21}),
				Entry("20 s, after no commit", nil,
					telem.TimeStamp(20), []int64{19, 20, 21}),
				Entry("21 s, after no commit", nil,
					telem.TimeStamp(21), []int64{19, 20, 21}),
			)
		}

		It("Should leave the time before later stored data to a backfill until the "+
			"waiting writer commits", func(
			ctx SpecContext,
		) {
			db := openDBOnFS(ctx, fs.NewMem())
			stop := StartRun(db.Run)
			defer func() {
				stop()
				Expect(db.Close(ctx)).To(Succeed())
			}()
			backfill := func(start telem.TimeStamp) (*cesium.Writer, error) {
				cfg := config(clock)
				cfg.Start, cfg.Bounded = start*telem.SecondTS, true
				return db.OpenWriter(ctx, cfg)
			}
			store := func(w *cesium.Writer, seconds ...telem.TimeStamp) error {
				if _, _, err := w.Write(ctx, telem.UnaryFrame(
					clock, telem.NewSeriesSecondsTSV(seconds...),
				), nil); err != nil {
					return err
				}
				_, _, err := w.Commit(ctx, nil)
				return err
			}
			stored := MustSucceed(backfill(30))
			Expect(store(stored, 30, 31)).To(Succeed())
			Expect(stored.Close(ctx)).To(Succeed())
			cfg := config(clock)
			cfg.Start = 10 * telem.SecondTS
			holder := MustSucceed(db.OpenWriter(ctx, cfg))
			cfg.Start, cfg.Inheriting = 20*telem.SecondTS, true
			waiting := MustSucceed(db.OpenWriter(ctx, cfg))
			Expect(holder.Close(ctx)).To(Succeed())
			// The first write claims the clock.
			mustWrite(ctx, waiting, telem.UnaryFrame(
				clock, telem.NewSeriesSecondsTSV(20),
			))
			Expect(backfill(40)).Error().
				To(MatchError(ContainSubstring("held by another writer")))
			gap := MustSucceed(backfill(25))
			Expect(store(gap, 25)).To(Succeed())
			Expect(gap.Close(ctx)).To(Succeed())
			Expect(store(waiting, 21)).To(Succeed())
			Expect(backfill(22)).Error().
				To(MatchError(ContainSubstring("held by another writer")))
			overlap := MatchError(ContainSubstring("overlaps its stored data"))
			Expect(store(waiting, 25)).To(overlap)
			Expect(waiting.Close(ctx)).To(overlap)
			got := MustSucceed(db.Read(ctx, telem.TimeRangeMax, clock)).Get(clock)
			var seconds []int64
			for _, s := range got.Series {
				for _, stamp := range s.Unmarshal[telem.TimeStamp]() {
					seconds = append(seconds, int64(stamp/telem.SecondTS))
				}
			}
			Expect(seconds).To(Equal([]int64{20, 21, 25, 30, 31}))
		})
	})

	// newOther returns the key of a new int64 channel of the clock, other than data,
	// and adds its type to dataTypes.
	newOther := func() cesium.ChannelKey {
		other := GenerateChannelKey()
		dataTypes[other] = telem.Int64T
		return other
	}
	// openOther opens a writer of other against the stored stamps of the clock, from
	// the last stamp of committedFirst.
	openOther := func(ctx SpecContext, other cesium.ChannelKey) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{other},
			Types:    dataTypes,
			Clock:    clock,
			Start:    13 * telem.SecondTS,
		}))
	}
	heldBy := func(holder any) types.GomegaMatcher {
		return SatisfyAll(
			MatchError(ContainSubstring("held by another writer")),
			WithTransform(func(err error) []any {
				h, _ := errors.AsType[cesium.HeldError](err)
				return h.Holders
			}, ConsistOf(holder)),
		)
	}
	It("Should refuse a write of a frame with a channel that another writer "+
		"claims, append nothing, and keep the writer", func(ctx SpecContext) {
		other := newOther()
		first := committedFirst(ctx, clock, data)
		cfg := next(clock, data, other)
		cfg.Holder = "next"
		w := MustSucceed(db.OpenWriter(ctx, cfg))
		frame := func(stamp, value int64) cesium.Frame {
			return telem.MultiFrame(
				[]cesium.ChannelKey{clock, data, other},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(telem.TimeStamp(stamp)),
					telem.NewSeriesV(value),
					telem.NewSeriesV(value),
				},
			)
		}
		Expect(w.Write(ctx, frame(14, 9), nil)).Error().To(SatisfyAll(
			heldBy(BeNil()),
			MatchError(ContainSubstring("reaches the claim of another writer")),
			MatchError(ContainSubstring(fmt.Sprintf("channel <%d>", clock))),
		))
		Expect(first.Close(ctx)).To(Succeed())
		mustWrite(ctx, w, frame(15, 7))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, other)).Get(other).
			Series[0]).To(MatchSeriesDataV[int64](7))
	})

	It("Should refuse to open a writer that does not inherit beside a writer that "+
		"holds its channels", func(ctx SpecContext) {
		first := committedFirst(ctx, clock, data)
		cfg := next(clock, data)
		cfg.Inheriting = false
		Expect(db.OpenWriter(ctx, cfg)).Error().To(SatisfyAll(
			heldBy(BeNil()),
			MatchError(ContainSubstring("reaches the claim of another writer")),
		))
		Expect(first.Close(ctx)).To(Succeed())
	})

	It("Should claim a channel whose holder closed at its next write, "+
		"and go on with its open segment", func(ctx SpecContext) {
		first := committedFirst(ctx, clock)
		w := MustSucceed(db.OpenWriter(ctx, next(clock)))
		frame := telem.UnaryFrame(clock, telem.NewSeriesSecondsTSV(14))
		Expect(w.Write(ctx, frame, nil)).Error().To(heldBy(BeNil()))
		Expect(first.Close(ctx)).To(Succeed())
		mustWrite(ctx, w, frame)
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		series := MustSucceed(db.Read(ctx, telem.TimeRangeMax, clock)).Get(clock).Series
		Expect(series).To(HaveLen(1))
		Expect(series[0].Len()).To(Equal(int64(5)))
	})

	It("Should skip, and not refuse, a channel that another writer claims when skip "+
		"skips it", func(ctx SpecContext) {
		other := newOther()
		Expect(committedFirst(ctx, clock, data).Close(ctx)).To(Succeed())
		holder := openOther(ctx, other)
		w := MustSucceed(db.OpenWriter(ctx, next(clock, data, other)))
		fr := telem.MultiFrame(
			[]cesium.ChannelKey{clock, data, other},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(14),
				telem.NewSeriesV[int64](5),
				telem.NewSeriesV[int64](5),
			},
		)
		Expect(w.Write(ctx, fr, nil)).Error().To(heldBy(BeNil()))
		_, skipped := MustSucceed2(w.Write(ctx, fr, func(k cesium.ChannelKey) bool {
			return k == other
		}))
		Expect(skipped).To(BeTrue())
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(holder.Close(ctx)).To(Succeed())
		Expect(stored(ctx, data)).To(Equal(int64(5)))
		Expect(stored(ctx, other)).To(BeZero())
	})

	It("Should end a domain beside a channel that another writer claims", func(
		ctx SpecContext,
	) {
		other := newOther()
		Expect(committedFirst(ctx, clock, data).Close(ctx)).To(Succeed())
		holder := openOther(ctx, other)
		w := MustSucceed(db.OpenWriter(ctx, next(clock, data, other)))
		// domain writes a sample at second at, and returns its alignment domain.
		domain := func(at telem.TimeStamp) uint32 {
			GinkgoHelper()
			fr, skipped := MustSucceed2(w.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{clock, data, other},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(at),
					telem.NewSeriesV[int64](5),
					telem.NewSeriesV[int64](5),
				},
			), func(k cesium.ChannelKey) bool { return k == other }))
			Expect(skipped).To(BeTrue())
			return fr.Get(data).Series[0].Alignment.DomainIndex()
		}
		first := domain(14)
		Expect(domain(15)).To(Equal(first))
		Expect(w.EndDomain(ctx, nil)).To(BeFalse())
		Expect(domain(16)).To(BeNumerically(">", first))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(holder.Close(ctx)).To(Succeed())
	})

	It("Should allocate nothing for a write that skips a channel that another writer "+
		"claims", func(ctx SpecContext) {
		other := newOther()
		Expect(committedFirst(ctx, clock, data).Close(ctx)).To(Succeed())
		holder := openOther(ctx, other)
		w := MustSucceed(db.OpenWriter(ctx, next(clock, data, other)))
		fr := telem.MultiFrame(
			[]cesium.ChannelKey{clock, data, other},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(14),
				telem.NewSeriesV[int64](5),
				telem.NewSeriesV[int64](5),
			},
		)
		skipAll := func(cesium.ChannelKey) bool { return true }
		var (
			skipped bool
			err     error
		)
		allocs := testing.AllocsPerRun(100, func() {
			_, skipped, err = w.Write(ctx, fr, skipAll)
		})
		Expect(err).ToNot(HaveOccurred())
		Expect(skipped).To(BeTrue())
		// A test build reads the ID of the goroutine that runs skip from a stack trace
		// on the heap, once for the held channel and once for the clock.
		want := 0.0
		if invariants.Enabled {
			want = 2
		}
		Expect(allocs).To(Equal(want))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(holder.Close(ctx)).To(Succeed())
	})

	It("Should go on after the close of the holder as a writer that opened at its "+
		"start", func(ctx SpecContext) {
		cfg := config(clock)
		cfg.Start = 20 * telem.SecondTS
		w := after(ctx, committedFirst(ctx, clock), cfg)
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(20 * telem.SecondTS))
		mustWrite(ctx, w, telem.UnaryFrame(clock, telem.NewSeriesSecondsTSV(30)))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(stored(ctx, clock)).To(Equal(int64(5)))
	})

	It("Should refuse to open the next writer at a start inside the stored data of a "+
		"channel that another writer holds", func(ctx SpecContext) {
		first := committedFirst(ctx, clock)
		Expect(db.OpenWriter(ctx, config(clock))).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("inside its stored data")),
		))
		Expect(first.Close(ctx)).To(Succeed())
	})

	DescribeTable("Should claim a channel from the end of its last commit",
		func(ctx SpecContext, start telem.TimeStamp) {
			first := committedFirst(ctx, clock)
			cfg := next(clock)
			cfg.Start = start
			w := MustSucceed(db.OpenWriter(ctx, cfg))
			mustWrite(ctx, first, telem.UnaryFrame(
				clock,
				telem.NewSeriesSecondsTSV(14, 25),
			))
			MustSucceed2(first.Commit(ctx, nil))
			Expect(first.Close(ctx)).To(Succeed())
			mustWrite(ctx, w, telem.UnaryFrame(clock, telem.NewSeriesSecondsTSV(26)))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(stored(ctx, clock)).To(Equal(int64(7)))
		},
		Entry("with a start right after the data stored before the open",
			13*telem.SecondTS+1),
		Entry("with a start inside data stored after the open", 20*telem.SecondTS),
		Entry("with a start before the segment of the writer", 5*telem.SecondTS),
	)

	Describe("Of data without the clock", func() {
		// openData opens an inheriting writer of keys against the stored stamps of the
		// clock from start.
		openData := func(
			ctx SpecContext,
			start telem.TimeStamp,
			keys ...cesium.ChannelKey,
		) *cesium.Writer {
			GinkgoHelper()
			cfg := config(keys...)
			cfg.Start, cfg.Inheriting = start, true
			return MustSucceed(db.OpenWriter(ctx, cfg))
		}

		// openTaker opens an inheriting writer of data on a clock of its own from
		// start.
		openTaker := func(ctx SpecContext, start telem.TimeStamp) *cesium.Writer {
			GinkgoHelper()
			own := GenerateChannelKey()
			cfg := config(own, data)
			cfg.Types = maps.Clone(dataTypes)
			cfg.Types[own] = telem.TimestampT
			cfg.Clock, cfg.Start, cfg.Inheriting = own, start, true
			return MustSucceed(db.OpenWriter(ctx, cfg))
		}

		It("Should refuse a write past the stamps, and store each sample that a "+
			"writer accepted when a takeover moves its channel", func(ctx SpecContext) {
			holder := committedFirst(ctx, clock)
			Expect(holder.Sync(ctx)).To(Succeed())
			first := openData(ctx, 11*telem.SecondTS, data)
			Expect(first.Write(
				ctx,
				telem.UnaryFrame(data, telem.NewSeriesV[int64](1, 2, 3, 4, 5)),
				nil,
			)).Error().To(SatisfyAll(
				MatchError(index.ErrDiscontinuous),
				MatchError(ContainSubstring(
					"channel <%d>: clock <%d> has no stamp after %v for the last 2 "+
						"samples",
					data,
					clock,
					13*telem.SecondTS,
				)),
			))
			mustWrite(ctx, first, telem.UnaryFrame(
				data,
				telem.NewSeriesV[int64](1, 2),
			))
			Expect(MustSucceed2(first.Commit(ctx, nil))).
				To(Equal(12*telem.SecondTS + 1))
			mustWrite(ctx, first, telem.UnaryFrame(data, telem.NewSeriesV[int64](3)))
			w := openTaker(ctx, 14*telem.SecondTS)
			Expect(db.Takeover(ctx, first, w, data)).To(Succeed())
			Expect(first.Close(ctx)).To(Succeed())
			mustWrite(ctx, w, telem.MultiFrame(
				[]cesium.ChannelKey{w.Clocks()[0], data},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(14),
					telem.NewSeriesV[int64](4),
				},
			))
			MustSucceed2(w.Commit(ctx, nil))
			for _, open := range []*cesium.Writer{w, holder} {
				Expect(open.Close(ctx)).To(Succeed())
			}
			Expect(DataOf(
				MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Get(data),
			)).To(Equal(telem.NewSeriesV[int64](1, 2, 3, 4).Data))
		})

		It("Should store nothing of a channel that a takeover moves before the stamp "+
			"at the start, and store the channel that the writer keeps",
			func(ctx SpecContext) {
				other := newOther()
				first := openData(ctx, 20*telem.SecondTS, data, other)
				frame := telem.MultiFrame(
					[]cesium.ChannelKey{data, other},
					[]telem.Series{
						telem.NewSeriesV[int64](1, 2, 3),
						telem.NewSeriesV[int64](4, 5, 6),
					},
				)
				Expect(first.Write(ctx, frame, nil)).Error().To(SatisfyAll(
					MatchError(index.ErrDiscontinuous),
					MatchError(ContainSubstring(
						"channel <%d>: clock <%d>: the timestamp",
						data,
						clock,
					)),
				))
				MustSucceed2(first.Commit(ctx, nil))
				w := openTaker(ctx, 20*telem.SecondTS)
				Expect(db.Takeover(ctx, first, w, data)).To(Succeed())
				cfg := config(clock)
				cfg.Start = 20 * telem.SecondTS
				later := MustSucceed(db.OpenWriter(ctx, cfg))
				mustWrite(ctx, later, telem.UnaryFrame(
					clock,
					telem.NewSeriesSecondsTSV(20, 21, 22),
				))
				MustSucceed2(later.Commit(ctx, nil))
				Expect(later.Close(ctx)).To(Succeed())
				_, skipped := MustSucceed2(first.Write(
					ctx,
					frame,
					func(key cesium.ChannelKey) bool { return key == data },
				))
				Expect(skipped).To(BeTrue())
				MustSucceed2(first.Commit(ctx, nil))
				Expect(first.Close(ctx)).To(Succeed())
				Expect(w.Close(ctx)).To(Succeed())
				Expect(stored(ctx, data)).To(BeZero())
				Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, other)).Get(other).
					Series).To(ConsistOf(MatchSeriesDataV[int64](4, 5, 6)))
			})

		DescribeTable("Should place the samples of the next writer after the last "+
			"sample of the writer that closed, or at its start when that is later",
			func(ctx SpecContext, start, at telem.TimeStamp) {
				holder := MustSucceed(db.OpenWriter(ctx, config(clock)))
				mustWrite(ctx, holder, telem.UnaryFrame(
					clock,
					telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15, 16),
				))
				MustSucceed2(holder.Commit(ctx, nil))
				Expect(holder.Sync(ctx)).To(Succeed())
				first := openData(ctx, 10*telem.SecondTS, data)
				mustWrite(ctx, first, telem.UnaryFrame(
					data,
					telem.NewSeriesV[int64](1, 2, 3),
				))
				w := openData(ctx, start, data)
				MustSucceed2(first.Commit(ctx, nil))
				Expect(first.Close(ctx)).To(Succeed())
				mustWrite(ctx, w, telem.UnaryFrame(data, telem.NewSeriesV[int64](7)))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
				Expect(holder.Close(ctx)).To(Succeed())
				read := func(tr telem.TimeRange) []telem.Series {
					GinkgoHelper()
					return MustSucceed(db.Read(ctx, tr, data)).Get(data).Series
				}
				Expect(read((10 * telem.SecondTS).Range(at))).
					To(HaveExactElements(MatchSeriesDataV[int64](1, 2, 3)))
				Expect(read(at.SpanRange(1))).
					To(HaveExactElements(MatchSeriesDataV[int64](7)))
				Expect(stored(ctx, data)).To(Equal(int64(4)))
			},
			Entry(
				"at the start of the first",
				10*telem.SecondTS,
				13*telem.SecondTS,
			),
			Entry(
				"inside the samples of the first",
				11*telem.SecondTS,
				13*telem.SecondTS,
			),
			Entry(
				"after the samples of the first",
				15*telem.SecondTS,
				15*telem.SecondTS,
			),
		)

		It("Should place a channel that no other writer holds at the stamps of the "+
			"channel of the writer that closed, after its last sample", func(ctx SpecContext) {
			other := newOther()
			holder := MustSucceed(db.OpenWriter(ctx, config(clock)))
			mustWrite(ctx, holder, telem.UnaryFrame(
				clock,
				telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14),
			))
			MustSucceed2(holder.Commit(ctx, nil))
			Expect(holder.Sync(ctx)).To(Succeed())
			first := openData(ctx, 10*telem.SecondTS, data)
			mustWrite(ctx, first, telem.UnaryFrame(
				data,
				telem.NewSeriesV[int64](1, 2, 3),
			))
			w := openData(ctx, 11*telem.SecondTS, data, other)
			MustSucceed2(first.Commit(ctx, nil))
			Expect(first.Close(ctx)).To(Succeed())
			mustWrite(ctx, w, telem.MultiFrame(
				[]cesium.ChannelKey{data, other},
				[]telem.Series{
					telem.NewSeriesV[int64](7, 8),
					telem.NewSeriesV[int64](-7, -8),
				},
			))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(holder.Close(ctx)).To(Succeed())
			tr := (13 * telem.SecondTS).Range(15 * telem.SecondTS)
			fr := MustSucceed(db.Read(ctx, tr, data, other))
			Expect(fr.Get(data).Series).
				To(HaveExactElements(MatchSeriesDataV[int64](7, 8)))
			Expect(fr.Get(other).Series).
				To(HaveExactElements(MatchSeriesDataV[int64](-7, -8)))
			Expect(stored(ctx, other)).To(Equal(int64(2)))
		})
	})

	DescribeTable("Should sync only the clock that SyncClock names",
		func(ctx SpecContext, other bool, want types.GomegaMatcher) {
			var syncs atomic.Int64
			files.After(segmentSync, func() { syncs.Add(1) })
			w := committedFirst(ctx, clock)
			key := clock
			if other {
				key = GenerateChannelKey()
			}
			Expect(w.SyncClock(ctx, key)).To(Succeed())
			Expect(syncs.Load()).To(want)
			Expect(w.Close(ctx)).To(Succeed())
			Expect(w.SyncClock(ctx, key)).To(MatchError(cesium.ErrWriterClosed))
		},
		Entry("a clock of the writer", false, BeNumerically(">", 0)),
		Entry("a clock that the writer does not write", true, BeZero()),
	)
})
