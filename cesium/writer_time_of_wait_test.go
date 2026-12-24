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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Samples that wait for a source", func() {
	var (
		db              *cesium.DB
		x, y, d         cesium.ChannelKey
		types           map[cesium.ChannelKey]telem.DataType
		source, derived *cesium.Writer
	)
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenDBOnFS(
			ctx, fs.NewMem(), cesium.WithClockKeys((&clockLease{}).take),
		)
		db.SetRecordedClocks(nil)
		x, y, d = GenerateChannelKey(), GenerateChannelKey(), GenerateChannelKey()
		types = testutil.Types(
			testutil.Channel{Key: x, DataType: telem.Int64T},
			testutil.Channel{Key: y, DataType: telem.Int64T},
			testutil.Channel{Key: d, DataType: telem.Int64T},
		)
	})
	openSource := func(ctx context.Context, start int64) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:  types,
			Groups: []cesium.Group{{Keys: []cesium.ChannelKey{x, y}, Adaptive: true}},
			Start:  telem.TimeStamp(start) * telem.SecondTS,
		}))
	}
	openDerived := func(ctx context.Context, unstored bool) {
		GinkgoHelper()
		derived = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    types,
			Groups:   []cesium.Group{{Keys: []cesium.ChannelKey{d}, TimeOf: x}},
			Start:    10 * telem.SecondTS,
			Unstored: unstored,
			Streamed: true,
		}))
	}
	// write writes the value second to each of keys at that second, with no commit.
	write := func(ctx context.Context, second int64, keys ...cesium.ChannelKey) {
		GinkgoHelper()
		clock := source.Clocks()[0]
		fr := telem.UnaryFrame(
			clock, telem.NewSeriesSecondsTSV(telem.TimeStamp(second)),
		)
		for _, key := range keys {
			fr = fr.Append(key, telem.NewSeriesV(second))
		}
		MustSucceed2(source.Write(ctx, fr, nil))
	}
	writeSource := func(ctx context.Context, second int64, keys ...cesium.ChannelKey) {
		GinkgoHelper()
		write(ctx, second, keys...)
		mustCommit(ctx, source)
	}
	// writeDerived writes and commits v, and returns the stamps that streamed with it.
	writeDerived := func(ctx context.Context, v ...int64) []telem.TimeStamp {
		GinkgoHelper()
		fr, _ := MustSucceed2(
			derived.Write(ctx, telem.UnaryFrame(d, telem.NewSeriesV(v...)), nil),
		)
		mustCommit(ctx, derived)
		stamps := make([]telem.TimeStamp, 0, len(v))
		for _, s := range fr.Get(source.Clocks()[0]).Series {
			stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
		}
		return stamps
	}
	refuseWrite := func(ctx context.Context) {
		GinkgoHelper()
		Expect(derived.Write(
			ctx, telem.UnaryFrame(d, telem.NewSeriesV[int64](99)), nil,
		)).Error().To(MatchError(cesium.ErrSamplesDropped))
	}
	// expectStored expects the samples of d to equal their own seconds, and to be want.
	expectStored := func(ctx context.Context, want ...int64) {
		GinkgoHelper()
		var got []int64
		for _, s := range MustSucceed(
			db.Read(ctx, telem.TimeRangeMax, d),
		).Get(d).Series {
			v := s.Unmarshal[int64]()
			Expect(s.TimeRange).To(Equal((telem.TimeStamp(v[0]) * telem.SecondTS).Range(
				telem.TimeStamp(v[len(v)-1])*telem.SecondTS + 1,
			)))
			got = append(got, v...)
		}
		Expect(got).To(Equal(want))
	}

	DescribeTable(
		"Should drop the samples once the source goes on without one there",
		func(ctx SpecContext, before bool) {
			source = openSource(ctx, 10)
			writeSource(ctx, 10, x, y)
			if before {
				writeSource(ctx, 11, y)
			}
			openDerived(ctx, false)
			Expect(writeDerived(ctx, 10, 13, 14)).To(Equal(
				[]telem.TimeStamp{10 * telem.SecondTS},
			))
			if !before {
				writeSource(ctx, 11, y)
			}
			writeSource(ctx, 13, x, y)
			writeSource(ctx, 14, x, y)
			refuseWrite(ctx)
			mustCommit(ctx, derived)
			Expect(source.Close(ctx)).To(Succeed())
			Expect(derived.Close(ctx)).To(MatchError(cesium.ErrSamplesDropped))
			expectStored(ctx, 10)
		},
		Entry("after the open", false),
		Entry("before the open", true),
	)

	It("Should store the first samples of a write that the source covers in part", func(
		ctx SpecContext,
	) {
		source = openSource(ctx, 10)
		writeSource(ctx, 10, x, y)
		openDerived(ctx, false)
		writeDerived(ctx, 10)
		writeDerived(ctx, 11, 12, 14)
		writeSource(ctx, 11, x, y)
		writeSource(ctx, 12, x, y)
		writeSource(ctx, 13, y)
		writeSource(ctx, 14, x, y)
		mustCommit(ctx, derived)
		refuseWrite(ctx)
		Expect(source.Close(ctx)).To(Succeed())
		Expect(derived.Close(ctx)).To(MatchError(cesium.ErrSamplesDropped))
		expectStored(ctx, 10, 11, 12)
	})

	It("Should keep the samples while a commit of the source skips the channel", func(
		ctx SpecContext,
	) {
		source = openSource(ctx, 10)
		writeSource(ctx, 10, x, y)
		openDerived(ctx, false)
		writeDerived(ctx, 10, 11, 12)
		write(ctx, 11, x, y)
		_, skipped := MustSucceed2(source.Commit(ctx, skipping(x)))
		Expect(skipped).To(BeTrue())
		mustCommit(ctx, derived)
		expectStored(ctx, 10)
		writeSource(ctx, 12, x, y)
		Expect(writeDerived(ctx, 13)).To(Equal(
			[]telem.TimeStamp{11 * telem.SecondTS, 12 * telem.SecondTS},
		))
		expectStored(ctx, 10, 11, 12)
		writeSource(ctx, 13, x, y)
		Expect(source.Close(ctx)).To(Succeed())
		mustCommit(ctx, derived)
		Expect(derived.Close(ctx)).To(Succeed())
		expectStored(ctx, 10, 11, 12, 13)
	})

	It("Should keep the samples of a source that writes in front of its old data", func(
		ctx SpecContext,
	) {
		source = openSource(ctx, 100)
		writeSource(ctx, 100, x, y)
		writeSource(ctx, 101, x, y)
		Expect(source.Close(ctx)).To(Succeed())
		source = openSource(ctx, 10)
		writeSource(ctx, 10, x, y)
		openDerived(ctx, false)
		writeDerived(ctx, 10, 11, 12)
		expectStored(ctx, 10)
		writeSource(ctx, 11, x, y)
		writeSource(ctx, 12, x, y)
		mustCommit(ctx, derived)
		Expect(source.Close(ctx)).To(Succeed())
		Expect(derived.Close(ctx)).To(Succeed())
		expectStored(ctx, 10, 11, 12)
	})

	It("Should refuse a start where only another channel has a sample", func(
		ctx SpecContext,
	) {
		source = openSource(ctx, 10)
		writeSource(ctx, 10, y)
		openDerived(ctx, false)
		MustSucceed2(derived.Write(
			ctx, telem.UnaryFrame(d, telem.NewSeriesV[int64](10)), nil,
		))
		writeSource(ctx, 11, x, y)
		Expect(source.Close(ctx)).To(Succeed())
		Expect(derived.Commit(ctx, nil)).Error().
			To(MatchError(cesium.ErrNoSampleAtStart))
		Expect(derived.Close(ctx)).To(MatchError(cesium.ErrNoSampleAtStart))
		expectStored(ctx)
	})

	It("Should write at a retry after a wait for the stamps of a source that moved, "+
		"also once another group of the writer dropped its samples", func(ctx SpecContext) {
		z, e := GenerateChannelKey(), GenerateChannelKey()
		for _, key := range []cesium.ChannelKey{z, e} {
			types[key] = telem.Int64T
		}
		openMoved := func(start telem.TimeStamp) *cesium.Writer {
			GinkgoHelper()
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:   types,
				Groups:  []cesium.Group{{Keys: []cesium.ChannelKey{z}}},
				Start:   start * telem.SecondTS,
				Bounded: true,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{w.Clocks()[0], z},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(start),
					telem.NewSeriesV(int64(start)),
				},
			), nil))
			mustCommit(ctx, w)
			return w
		}
		later := openMoved(50)
		Expect(later.Close(ctx)).To(Succeed())
		// The stamp of the open writer is not durable until it syncs.
		moved := openMoved(10)
		source = openSource(ctx, 10)
		writeSource(ctx, 10, x, y)
		derived = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types: types,
			Groups: []cesium.Group{
				{Keys: []cesium.ChannelKey{d}, TimeOf: x},
				{Keys: []cesium.ChannelKey{e}, TimeOf: z},
			},
			Start: 10 * telem.SecondTS,
		}))
		writeDerived(ctx, 10, 13)
		writeSource(ctx, 11, y)
		writeSource(ctx, 13, x, y)
		mustCommit(ctx, derived)
		refuseWrite(ctx)
		write := func(ctx context.Context) error {
			_, _, err := derived.Write(
				ctx, telem.UnaryFrame(e, telem.NewSeriesV[int64](10, 50)), nil,
			)
			return err
		}
		short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		Expect(write(short)).To(MatchError(context.DeadlineExceeded))
		Expect(moved.Sync(ctx)).To(Succeed())
		Expect(write(ctx)).To(Succeed())
		mustCommit(ctx, derived)
		Expect(source.Close(ctx)).To(Succeed())
		Expect(moved.Close(ctx)).To(Succeed())
		Expect(derived.Close(ctx)).To(MatchError(cesium.ErrSamplesDropped))
		expectStored(ctx, 10)
		stored := MustSucceed(db.Read(ctx, telem.TimeRangeMax, e)).Get(e).Series
		Expect(stored).To(HaveLen(2))
		Expect(stored[1].TimeRange.Start).To(Equal(50 * telem.SecondTS))
	})

	It("Should go on at once in the old data that the source filled in up to", func(
		ctx SpecContext,
	) {
		writeAt := func(at telem.TimeStamp, v int64) {
			GinkgoHelper()
			MustSucceed2(source.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{source.Clocks()[0], x},
				[]telem.Series{telem.NewSeriesV(at), telem.NewSeriesV(v)},
			), nil))
			mustCommit(ctx, source)
		}
		source = openSource(ctx, 10)
		writeAt(10*telem.SecondTS+1, 11)
		Expect(source.Close(ctx)).To(Succeed())
		source = openSource(ctx, 10)
		writeAt(10*telem.SecondTS, 10)
		Expect(source.Sync(ctx)).To(Succeed())
		openDerived(ctx, false)
		writeDerived(ctx, 10, 11)
		Expect(source.Close(ctx)).To(Succeed())
		Expect(derived.Close(ctx)).To(Succeed())
		stored := MustSucceed(db.Read(ctx, telem.TimeRangeMax, d)).Get(d).Series
		Expect(stored).To(HaveLen(2))
		for i, s := range stored {
			start := 10*telem.SecondTS + telem.TimeStamp(i)
			Expect(s).To(MatchSeriesDataV(int64(10 + i)))
			Expect(s.TimeRange).To(Equal(start.Range(start + 1)))
		}
	})

	It("Should refuse a write after a source that moved to another clock", func(
		ctx SpecContext,
	) {
		source = openSource(ctx, 10)
		writeSource(ctx, 10, x, y)
		openDerived(ctx, false)
		writeDerived(ctx, 10, 11)
		Expect(source.Close(ctx)).To(Succeed())
		source = openSource(ctx, 50)
		writeSource(ctx, 50, x, y)
		writeSource(ctx, 51, x, y)
		// The clock keeps its stretch until the next session takes another one, so the
		// write is the first call that finds the end.
		for range 2 {
			if _, _, err := derived.Write(
				ctx, telem.UnaryFrame(d, telem.NewSeriesV[int64](50)), nil,
			); err != nil {
				Expect(err).To(MatchError(cesium.ErrSamplesDropped))
			}
			mustCommit(ctx, derived)
		}
		refuseWrite(ctx)
		Expect(derived.Close(ctx)).To(MatchError(cesium.ErrSamplesDropped))
		Expect(source.Close(ctx)).To(Succeed())
		expectStored(ctx, 10)
	})

	Describe("A source that moves to its own clock after many pauses", func() {
		// start is the last sample of the source before its 64th pause, which moves it.
		const start int64 = 136
		BeforeEach(func(ctx SpecContext) {
			source = openSource(ctx, 10)
			for s := int64(10); s < start; s += 2 {
				writeSource(ctx, s, x, y)
				writeSource(ctx, s+1, y)
			}
			writeSource(ctx, start, x, y)
			// The write of a sample that moves waits until the stamps are durable.
			Expect(source.Sync(ctx)).To(Succeed())
			derived = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:  types,
				Groups: []cesium.Group{{Keys: []cesium.ChannelKey{d}, TimeOf: x}},
				Start:  telem.TimeStamp(start) * telem.SecondTS,
			}))
			writeDerived(ctx, start)
		})

		DescribeTable(
			"Should refuse a write once a sample waits on the old clock",
			func(
				ctx SpecContext,
				keys func() []cesium.ChannelKey,
			) {
				writeDerived(ctx, start+2)
				writeSource(ctx, start+1, y)
				writeSource(ctx, start+2, keys()...)
				writeSource(ctx, start+4, keys()...)
				mustCommit(ctx, derived)
				refuseWrite(ctx)
				Expect(source.Close(ctx)).To(Succeed())
				Expect(derived.Close(ctx)).To(MatchError(cesium.ErrSamplesDropped))
				expectStored(ctx, start)
			},
			Entry("that another channel still stamps", func() []cesium.ChannelKey {
				return []cesium.ChannelKey{x, y}
			}),
			Entry("that no channel stamps again", func() []cesium.ChannelKey {
				return []cesium.ChannelKey{x}
			}),
		)

		It("Should store each sample that comes after that of the source", func(
			ctx SpecContext,
		) {
			want := []int64{start}
			for s := start + 2; s <= start+20; s += 2 {
				writeSource(ctx, s-1, y)
				writeSource(ctx, s, x, y)
				Expect(source.Sync(ctx)).To(Succeed())
				writeDerived(ctx, s)
				want = append(want, s)
			}
			Expect(source.Close(ctx)).To(Succeed())
			Expect(derived.Close(ctx)).To(Succeed())
			got := make([]int64, 0, len(want))
			for _, s := range MustSucceed(
				db.Read(ctx, telem.TimeRangeMax, d),
			).Get(d).Series {
				got = append(got, s.Unmarshal[int64]()...)
			}
			Expect(got).To(Equal(want))
		})
	})

	It("Should stream no stamp of another channel from a writer that stores nothing",
		func(ctx SpecContext) {
			source = openSource(ctx, 10)
			writeSource(ctx, 10, x, y)
			writeSource(ctx, 11, y)
			openDerived(ctx, true)
			Expect(writeDerived(ctx, 10, 13)).To(Equal(
				[]telem.TimeStamp{10 * telem.SecondTS},
			))
			writeSource(ctx, 13, x, y)
			Expect(writeDerived(ctx, 14)).To(BeEmpty())
			Expect(source.Close(ctx)).To(Succeed())
			Expect(derived.Close(ctx)).To(Succeed())
		},
	)
})
