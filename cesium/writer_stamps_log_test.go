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
	"math"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/index"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Data against stored stamps on the pointer log", func() {
	var (
		fs        xfs.FS
		db        *cesium.DB
		stop      func()
		idx, data cesium.ChannelKey
		chs       []testutil.Channel
		faults    syncFaults
		// reports receives the errors that db hands to its error handler.
		reports chan error
	)
	BeforeEach(func() {
		DeferCleanup(func() { fs, db, stop, reports = nil, nil, nil, nil })
	})
	BeforeEach(func() { DeferCleanup(func() { fs, db, stop = nil, nil, nil }) })
	open := func(ctx context.Context, opts ...cesium.Option) {
		GinkgoHelper()
		db = MustOpenContext(cesium.Open(
			ctx,
			"",
			append(
				opts,
				cesium.WithFS(syncFaultFS{FS: fs, faults: &faults}),
				heldIdentity(fs),
				cesium.WithLogFileSize(minLogFileSize),
				cesium.WithErrorHandler(func(err error) { reports <- err }),
			)...,
		))
		stop = StartRun(db.Run)
	}
	BeforeEach(func(ctx SpecContext) {
		faults = syncFaults{}
		fs = xfs.NewMem()
		reports = make(chan error, 64)
		open(ctx)
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		chs = withIndex(idx, data, telem.Int64T)
	})
	// writeClock writes one stretch of the clock with stamps at seconds.
	writeClock := func(ctx context.Context, seconds ...telem.TimeStamp) {
		GinkgoHelper()
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx},
			Start:    seconds[0] * telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.UnaryFrame(
			idx,
			telem.NewSeriesSecondsTSV(seconds...),
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	}
	openData := func(ctx context.Context, start telem.TimeStamp) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Clock:    idx,
			Channels: []cesium.ChannelKey{data},
			Start:    start,
		}))
	}
	values := func(v ...int64) cesium.Frame {
		return telem.UnaryFrame(data, telem.NewSeriesV(v...))
	}
	read := func(ctx context.Context, key cesium.ChannelKey) []telem.Series {
		GinkgoHelper()
		return MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key).Series
	}
	// dropped matches the error of a Close that dropped n samples of data that a
	// commit asked to store.
	dropped := func(n int) types.GomegaMatcher {
		return SatisfyAll(
			MatchError(cesium.ErrSamplesDropped),
			MatchError(ContainSubstring("channel <%d>: count %d:", data, n)),
		)
	}
	// droppedOrNone matches the result of a Close that dropped n samples, or none.
	droppedOrNone := func(n int) types.GomegaMatcher {
		if n == 0 {
			return Succeed()
		}
		return dropped(n)
	}
	// segmentBytes returns the size of the segment files of key.
	segmentBytes := func(key cesium.ChannelKey) int64 {
		GinkgoHelper()
		var n int64
		for _, info := range MustSucceed(fs.List(strconv.FormatUint(uint64(key), 10))) {
			if strings.HasSuffix(info.Name(), ".seg") {
				n += info.Size()
			}
		}
		return n
	}

	It("Should stream and store each sample with the alignment of its stamp", func(
		ctx SpecContext,
	) {
		writeClock(ctx, 10, 11, 12, 13)
		stamps := read(ctx, idx)[0]
		w := openData(ctx, 11*telem.SecondTS)
		written, skipped := MustSucceed2(w.Write(ctx, values(1, 2), nil))
		Expect(skipped).To(BeFalse())
		Expect(written.Get(data).Series).To(HaveLen(1))
		streamed := written.Get(data).Series[0]
		Expect(streamed.Alignment).To(Equal(stamps.Alignment.AddSamples(1)))
		Expect(streamed.TimeRange).To(Equal(telem.TimeRangeZero))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(12*telem.SecondTS + 1))
		Expect(w.Close(ctx)).To(Succeed())
		stored := read(ctx, data)
		Expect(stored).To(HaveLen(1))
		Expect(stored[0]).To(MatchSeriesDataV[int64](1, 2))
		Expect(stored[0].Alignment).To(Equal(streamed.Alignment))
		Expect(stored[0].TimeRange).
			To(Equal((11 * telem.SecondTS).Range(12*telem.SecondTS + 1)))
	})

	Describe("With Streamed", func() {
		openStreamed := func(ctx context.Context, start telem.TimeStamp) *cesium.Writer {
			GinkgoHelper()
			return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
				Clock:    idx,
				Channels: []cesium.ChannelKey{data},
				Start:    start,
				Streamed: true,
			}))
		}

		It("Should follow each run of samples with its stamps at its alignment", func(
			ctx SpecContext,
		) {
			writeClock(ctx, 10)
			writeClock(ctx, 20, 21)
			runs := read(ctx, idx)
			w := openStreamed(ctx, 10*telem.SecondTS)
			written, skipped := MustSucceed2(w.Write(ctx, values(1, 2, 3), nil))
			Expect(skipped).To(BeFalse())
			Expect(
				written.RawKeys(),
			).To(Equal([]cesium.ChannelKey{data, idx, data, idx}))
			series := written.Get(data).Series
			Expect(series).To(HaveLen(2))
			Expect(series[0]).To(MatchSeriesDataV[int64](1))
			Expect(series[1]).To(MatchSeriesDataV[int64](2, 3))
			stamps := written.Get(idx).Series
			Expect(stamps).To(HaveLen(2))
			Expect(stamps[0]).To(MatchSeriesDataV[telem.TimeStamp](10 * telem.SecondTS))
			Expect(stamps[1]).To(MatchSeriesDataV[telem.TimeStamp](
				20*telem.SecondTS,
				21*telem.SecondTS,
			))
			for i, run := range runs {
				Expect(stamps[i].Alignment).To(Equal(run.Alignment))
				Expect(series[i].Alignment).To(Equal(run.Alignment))
				Expect(stamps[i].Clock).To(Equal(idx))
				Expect(series[i].Clock).To(Equal(idx))
			}
			Expect(stamps[1].TimeRange).
				To(Equal((20 * telem.SecondTS).Range(21*telem.SecondTS + 1)))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
		})

		It("Should return the stamps of the stamped prefix of a run only", func(
			ctx SpecContext,
		) {
			writeClock(ctx, 10, 11)
			at := read(ctx, idx)[0].Alignment
			w := openStreamed(ctx, 10*telem.SecondTS)
			written, _ := MustSucceed2(w.Write(ctx, values(1, 2, 3), nil))
			Expect(written.Get(data).Series).
				To(ConsistOf(MatchSeriesDataV[int64](1, 2, 3)))
			stamps := written.Get(idx).Series
			Expect(stamps).To(HaveLen(1))
			Expect(stamps[0]).To(MatchSeriesDataV[telem.TimeStamp](
				10*telem.SecondTS,
				11*telem.SecondTS,
			))
			Expect(stamps[0].Alignment).To(Equal(at))
			Expect(w.Close(ctx)).To(Succeed())
		})

		It("Should return no stamps for samples with no place", func(ctx SpecContext) {
			writeClock(ctx, 10, 11)
			w := openStreamed(ctx, 10*telem.SecondTS+telem.SecondTS/2)
			written, _ := MustSucceed2(w.Write(ctx, values(1), nil))
			Expect(written.Get(data).Series).To(HaveLen(1))
			Expect(written.Get(idx).Series).To(BeEmpty())
			Expect(w.Close(ctx)).To(Succeed())
		})

		It("Should return the stored stamps of samples that went ahead at the first "+
			"write that finds them stored, and not again", func(ctx SpecContext) {
			clock := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
				Clock:    idx,
				Channels: []cesium.ChannelKey{idx},
				Start:    10 * telem.SecondTS,
			}))
			stamp := func(seconds ...telem.TimeStamp) {
				GinkgoHelper()
				MustSucceed2(clock.Write(ctx, telem.UnaryFrame(
					idx,
					telem.NewSeriesSecondsTSV(seconds...),
				), nil))
			}
			stamp(10)
			stamp(11)
			stamp(12)
			w := openStreamed(ctx, 10*telem.SecondTS)
			ahead, _ := MustSucceed2(w.Write(ctx, values(1, 2), nil))
			Expect(ahead.RawKeys()).To(Equal([]cesium.ChannelKey{data}))
			at := ahead.Get(data).Series[0].Alignment
			MustSucceed2(clock.Commit(ctx, nil))
			Expect(read(ctx, idx)[0].Alignment).To(Equal(at))
			written, _ := MustSucceed2(w.Write(ctx, values(3), nil))
			Expect(written.RawKeys()).To(Equal([]cesium.ChannelKey{data, idx, idx}))
			Expect(written.Get(data).Series).
				To(ConsistOf(MatchSeriesDataV[int64](3)))
			stamps := written.Get(idx).Series
			Expect(stamps[0]).To(MatchSeriesDataV[telem.TimeStamp](
				10*telem.SecondTS,
				11*telem.SecondTS,
			))
			Expect(stamps[0].Alignment).To(Equal(at))
			Expect(stamps[0].Clock).To(Equal(idx))
			Expect(stamps[0].TimeRange).
				To(Equal((10 * telem.SecondTS).Range(11*telem.SecondTS + 1)))
			Expect(stamps[1]).To(MatchSeriesDataV[telem.TimeStamp](12 * telem.SecondTS))
			Expect(stamps[1].Alignment).To(Equal(at.AddSamples(2)))
			stamp(13)
			MustSucceed2(clock.Commit(ctx, nil))
			later, _ := MustSucceed2(w.Write(ctx, values(4), nil))
			Expect(later.Get(idx).Series).
				To(ConsistOf(MatchSeriesDataV[telem.TimeStamp](13 * telem.SecondTS)))
			Expect(clock.Sync(ctx)).To(Succeed())
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(clock.Close(ctx)).To(Succeed())
			Expect(reports).ToNot(Receive())
		})

		It("Should return the stored stamps of samples that went ahead once the clock "+
			"stores part of them, and the rest once it stores them", func(
			ctx SpecContext,
		) {
			clock := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
				Clock:    idx,
				Channels: []cesium.ChannelKey{idx},
				Start:    10 * telem.SecondTS,
			}))
			MustSucceed2(clock.Write(ctx, telem.UnaryFrame(
				idx,
				telem.NewSeriesSecondsTSV(10),
			), nil))
			w := openStreamed(ctx, 10*telem.SecondTS)
			ahead, _ := MustSucceed2(w.Write(ctx, values(1, 2, 3), nil))
			at := ahead.Get(data).Series[0].Alignment
			MustSucceed2(clock.Commit(ctx, nil))
			part, _ := MustSucceed2(w.Write(ctx, values(4), nil))
			stamps := part.Get(idx).Series
			Expect(stamps).
				To(ConsistOf(MatchSeriesDataV[telem.TimeStamp](10 * telem.SecondTS)))
			Expect(stamps[0].Alignment).To(Equal(at))
			MustSucceed2(clock.Write(ctx, telem.UnaryFrame(
				idx,
				telem.NewSeriesSecondsTSV(11, 12, 13),
			), nil))
			MustSucceed2(clock.Commit(ctx, nil))
			rest, _ := MustSucceed2(w.Write(ctx, values(5), nil))
			stamps = rest.Get(idx).Series
			Expect(stamps[0]).To(MatchSeriesDataV[telem.TimeStamp](
				11*telem.SecondTS,
				12*telem.SecondTS,
				13*telem.SecondTS,
			))
			Expect(stamps[0].Alignment).To(Equal(at.AddSamples(1)))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(clock.Close(ctx)).To(Succeed())
			Expect(reports).ToNot(Receive())
		})

		It("Should return the stored stamps of samples that went ahead over two "+
			"writes once, at the alignments that the writer of the clock streamed",
			func(ctx SpecContext) {
				clock := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Types:    testutil.Types(chs...),
					Clock:    idx,
					Channels: []cesium.ChannelKey{idx},
					Start:    10 * telem.SecondTS,
				}))
				first, _ := MustSucceed2(clock.Write(ctx, telem.UnaryFrame(
					idx,
					telem.NewSeriesSecondsTSV(10, 11, 12),
				), nil))
				Expect(first.Get(idx).Series).To(HaveLen(1))
				firstBounds := first.Get(idx).Series[0].AlignmentBounds()
				w := openStreamed(ctx, 10*telem.SecondTS)
				ahead, _ := MustSucceed2(w.Write(ctx, values(1, 2), nil))
				Expect(ahead.RawKeys()).To(Equal([]cesium.ChannelKey{data}))
				at := ahead.Get(data).Series[0].Alignment
				Expect(firstBounds.Lower).To(Equal(at))
				grown, _ := MustSucceed2(w.Write(ctx, values(3), nil))
				Expect(grown.RawKeys()).To(Equal([]cesium.ChannelKey{data}))
				Expect(grown.Get(data).Series[0].Alignment).To(Equal(at.AddSamples(2)))
				MustSucceed2(clock.Commit(ctx, nil))
				written, _ := MustSucceed2(w.Write(ctx, values(4), nil))
				stamps := written.Get(idx).Series
				Expect(stamps).To(HaveLen(1))
				Expect(stamps[0]).To(MatchSeriesDataV[telem.TimeStamp](
					10*telem.SecondTS,
					11*telem.SecondTS,
					12*telem.SecondTS,
				))
				Expect(stamps[0].AlignmentBounds()).To(Equal(firstBounds))
				Expect(stamps[0].Clock).To(Equal(idx))
				second, _ := MustSucceed2(clock.Write(ctx, telem.UnaryFrame(
					idx,
					telem.NewSeriesSecondsTSV(13, 14),
				), nil))
				Expect(second.Get(idx).Series).To(HaveLen(1))
				secondBounds := second.Get(idx).Series[0].AlignmentBounds()
				MustSucceed2(clock.Commit(ctx, nil))
				later, _ := MustSucceed2(w.Write(ctx, values(5), nil))
				stamps = later.Get(idx).Series
				Expect(stamps).To(HaveLen(2))
				Expect(stamps[0]).
					To(MatchSeriesDataV[telem.TimeStamp](13 * telem.SecondTS))
				Expect(stamps[0].Alignment).To(Equal(at.AddSamples(3)))
				Expect(stamps[1]).
					To(MatchSeriesDataV[telem.TimeStamp](14 * telem.SecondTS))
				Expect(stamps[1].Alignment).To(Equal(at.AddSamples(4)))
				Expect(secondBounds).To(Equal(telem.AlignmentBounds{
					Lower: at.AddSamples(3),
					Upper: at.AddSamples(5),
				}))
				Expect(clock.Sync(ctx)).To(Succeed())
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
				Expect(clock.Close(ctx)).To(Succeed())
				Expect(reports).ToNot(Receive())
			})

		It("Should place each sample and its unsent stamps in a filtered frame that "+
			"the stamps grow past the capacity of its filter", func(ctx SpecContext) {
			clock := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
				Clock:    idx,
				Channels: []cesium.ChannelKey{idx},
				Start:    10 * telem.SecondTS,
			}))
			MustSucceed2(clock.Write(ctx, telem.UnaryFrame(
				idx,
				telem.NewSeriesSecondsTSV(10, 11, 12),
			), nil))
			w := openStreamed(ctx, 10*telem.SecondTS)
			ahead, _ := MustSucceed2(w.Write(ctx, values(1, 2), nil))
			at := ahead.Get(data).Series[0].Alignment
			MustSucceed2(clock.Commit(ctx, nil))
			// 127 keys are the most that a filter masks in place. One more append
			// fills the mask, and the append of the unsent stamps then copies the
			// frame without the excluded key, which moves each raw index down by one.
			excluded, appended := GenerateChannelKey(), GenerateChannelKey()
			others := make([]cesium.ChannelKey, 125)
			keys := make([]cesium.ChannelKey, 0, 2+len(others))
			keys = append(keys, excluded, data)
			series := make([]telem.Series, 0, 2+len(others))
			series = append(
				series,
				telem.NewSeriesV[int64](-1),
				telem.NewSeriesV[int64](3),
			)
			for i := range others {
				others[i] = GenerateChannelKey()
				keys = append(keys, others[i])
				series = append(series, telem.NewSeriesV(int64(100+i)))
			}
			fr := telem.MultiFrame(keys, series).
				ExcludeKeys([]cesium.ChannelKey{excluded}).
				Append(appended, telem.NewSeriesV[int64](-2))
			Expect(fr.RawKeys()).To(HaveLen(128))
			written, _ := MustSucceed2(w.Write(ctx, fr, nil))
			Expect(written.KeysSlice()).To(Equal(slices.Concat(
				[]cesium.ChannelKey{data},
				others,
				[]cesium.ChannelKey{appended, idx, idx},
			)))
			Expect(written.Get(excluded).Series).To(BeEmpty())
			placed := written.Get(data).Series
			Expect(placed).To(ConsistOf(MatchSeriesDataV[int64](3)))
			Expect(placed[0].Alignment).To(Equal(at.AddSamples(2)))
			Expect(placed[0].Clock).To(Equal(idx))
			for i, key := range others {
				Expect(written.Get(key).Series).
					To(ConsistOf(MatchSeriesDataV(int64(100 + i))))
			}
			Expect(written.Get(appended).Series).
				To(ConsistOf(MatchSeriesDataV[int64](-2)))
			stamps := written.Get(idx).Series
			Expect(stamps).To(HaveLen(2))
			Expect(stamps[0]).To(MatchSeriesDataV[telem.TimeStamp](
				10*telem.SecondTS,
				11*telem.SecondTS,
			))
			Expect(stamps[0].Alignment).To(Equal(at))
			Expect(stamps[1]).To(MatchSeriesDataV[telem.TimeStamp](12 * telem.SecondTS))
			Expect(stamps[1].Alignment).To(Equal(at.AddSamples(2)))
			Expect(clock.Sync(ctx)).To(Succeed())
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(clock.Close(ctx)).To(Succeed())
			Expect(reports).ToNot(Receive())
		})

		It("Should send no unsent stamps once the writer of the clock stamps another "+
			"time at the anchor of the samples", func(ctx SpecContext) {
			clock := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
				Clock:    idx,
				Channels: []cesium.ChannelKey{idx},
				Start:    10 * telem.SecondTS,
			}))
			stamp := func(seconds ...telem.TimeStamp) {
				GinkgoHelper()
				MustSucceed2(clock.Write(ctx, telem.UnaryFrame(
					idx,
					telem.NewSeriesSecondsTSV(seconds...),
				), nil))
				MustSucceed2(clock.Commit(ctx, nil))
			}
			stamp(10)
			w := openStreamed(ctx, 12*telem.SecondTS)
			ahead, _ := MustSucceed2(w.Write(ctx, values(1), nil))
			Expect(ahead.RawKeys()).To(Equal([]cesium.ChannelKey{data}))
			at := ahead.Get(data).Series[0].Alignment
			stamp(11, 12)
			written, _ := MustSucceed2(w.Write(ctx, values(2), nil))
			// The write sends the stamp of its own sample, and not the stamp 11 at the
			// anchor of the sample that went ahead.
			Expect(written.Get(data).Series[0].Alignment).To(Equal(at.AddSamples(1)))
			stamps := written.Get(idx).Series
			Expect(stamps).
				To(ConsistOf(MatchSeriesDataV[telem.TimeStamp](12 * telem.SecondTS)))
			Expect(stamps[0].Alignment).To(Equal(at.AddSamples(1)))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(clock.Close(ctx)).To(Succeed())
		})

		It("Should return no stamps without Streamed", func(ctx SpecContext) {
			writeClock(ctx, 10, 11)
			w := openData(ctx, 10*telem.SecondTS)
			written, _ := MustSucceed2(w.Write(ctx, values(1, 2), nil))
			Expect(written.RawKeys()).To(Equal([]cesium.ChannelKey{data}))
			Expect(written.Get(data).Series[0].Clock).To(BeZero())
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
		})
	})

	It("Should leave the stretch that the clock kept to the next session of the "+
		"clock after a writer of data ends its stretch", func(ctx SpecContext) {
		writeClock(ctx, 10, 11, 12)
		kept := read(ctx, idx)[0].Alignment
		w := openData(ctx, 10*telem.SecondTS)
		MustSucceed2(w.Write(ctx, values(1, 2, 3), nil))
		Expect(w.EndDomain(ctx, nil)).To(BeFalse())
		Expect(w.Close(ctx)).To(Succeed())
		clock := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx},
			Start:    13 * telem.SecondTS,
		}))
		written, _ := MustSucceed2(clock.Write(
			ctx,
			telem.UnaryFrame(idx, telem.NewSeriesSecondsTSV(13)),
			nil,
		))
		Expect(written.Get(idx).Series[0].Alignment).To(Equal(kept.AddSamples(3)))
		MustSucceed2(clock.Commit(ctx, nil))
		Expect(clock.Close(ctx)).To(Succeed())
	})

	It("Should log one Commit for each run of stamps that a write reaches", func(
		ctx SpecContext,
	) {
		writeClock(ctx, 10)
		writeClock(ctx, 20, 21)
		runs := read(ctx, idx)
		Expect(runs).To(HaveLen(2))
		w := openData(ctx, 10*telem.SecondTS)
		written, _ := MustSucceed2(w.Write(ctx, values(1, 2, 3), nil))
		streamed := written.Get(data).Series
		Expect(streamed).To(HaveLen(2))
		Expect(streamed[0].Alignment).To(Equal(runs[0].Alignment))
		Expect(streamed[1].Alignment).To(Equal(runs[1].Alignment))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(21*telem.SecondTS + 1))
		Expect(w.Close(ctx)).To(Succeed())
		stored := read(ctx, data)
		Expect(stored).To(HaveLen(2))
		Expect(stored[0]).To(MatchSeriesDataV[int64](1))
		Expect(stored[1]).To(MatchSeriesDataV[int64](2, 3))
		Expect(stored[0].Alignment).To(Equal(runs[0].Alignment))
		Expect(stored[1].Alignment).To(Equal(runs[1].Alignment))
	})

	It("Should go on in the run of stamps that the clock's writer extends", func(
		ctx SpecContext,
	) {
		clock := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx},
			Start:    10 * telem.SecondTS,
		}))
		stamps := func(seconds ...telem.TimeStamp) {
			GinkgoHelper()
			MustSucceed2(clock.Write(ctx, telem.UnaryFrame(
				idx,
				telem.NewSeriesSecondsTSV(seconds...),
			), nil))
			MustSucceed2(clock.Commit(ctx, nil))
		}
		stamps(10, 11)
		w := openData(ctx, 10*telem.SecondTS)
		written, _ := MustSucceed2(w.Write(ctx, values(1, 2), nil))
		first := written.Get(data).Series[0]
		stamps(12, 13)
		written, _ = MustSucceed2(w.Write(ctx, values(3, 4), nil))
		next := written.Get(data).Series[0]
		Expect(next.Alignment).To(Equal(first.Alignment.AddSamples(2)))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(13*telem.SecondTS + 1))
		Expect(clock.Close(ctx)).To(Succeed())
		Expect(w.Close(ctx)).To(Succeed())
		stored := read(ctx, data)
		Expect(stored).To(HaveLen(1))
		Expect(stored[0]).To(MatchSeriesDataV[int64](1, 2, 3, 4))
	})

	It("Should fail the first Commit, every later Commit, and Close when the start is "+
		"not a stamp", func(ctx SpecContext) {
		writeClock(ctx, 10, 11)
		w := openData(ctx, 10*telem.SecondTS+telem.SecondTS/2)
		written, _ := MustSucceed2(w.Write(ctx, values(1), nil))
		unstored := written.Get(data).Series[0].Alignment
		Expect(unstored.DomainIndex()).To(BeNumerically(">=", telem.LeadingDomain))
		Expect(unstored.SampleIndex()).To(BeZero())
		written, _ = MustSucceed2(w.Write(ctx, values(2, 3), nil))
		Expect(written.Get(data).Series[0].Alignment).To(Equal(unstored.AddSamples(1)),
			"one writer streams its samples with no stamp in one unstored number")
		missing := SatisfyAll(
			MatchError(index.ErrDiscontinuous),
			MatchError(ContainSubstring("does not exist in the index")),
		)
		Expect(w.Commit(ctx, nil)).Error().To(missing)
		Expect(w.Commit(ctx, nil)).Error().To(missing)
		Expect(w.Close(ctx)).To(missing)
		Expect(read(ctx, data)).To(BeEmpty())
	})

	It("Should hold the samples past the last stamp, and store them once the clock "+
		"stamps them in the same stretch", func(ctx SpecContext) {
		writeClock(ctx, 10, 11)
		stamps := read(ctx, idx)[0].Alignment
		w := openData(ctx, 10*telem.SecondTS)
		written, _ := MustSucceed2(w.Write(ctx, values(1, 2, 3), nil))
		Expect(written.Get(data).Series).To(ConsistOf(MatchSeriesDataV[int64](1, 2, 3)))
		Expect(written.Get(data).Series[0].Alignment).To(Equal(stamps))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(11*telem.SecondTS + 1))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(11*telem.SecondTS + 1))
		writeClock(ctx, 12)
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(12*telem.SecondTS + 1))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(reports).ToNot(Receive())
		stored := read(ctx, data)
		Expect(stored).To(HaveLen(1))
		Expect(stored[0]).To(MatchSeriesDataV[int64](1, 2, 3))
		Expect(stored[0].Alignment).To(Equal(stamps))
		Expect(stored[0].TimeRange).
			To(Equal((10 * telem.SecondTS).Range(12*telem.SecondTS + 1)))
	})

	It("Should store the stamped samples of a commit, and drop the rest that it asked "+
		"for at Close with one report", func(ctx SpecContext) {
		writeClock(ctx, 10, 11)
		w := openData(ctx, 10*telem.SecondTS)
		MustSucceed2(w.Write(ctx, values(1, 2, 3, 4), nil))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(11*telem.SecondTS + 1))
		MustSucceed2(w.Write(ctx, values(5), nil))
		Expect(w.Close(ctx)).To(dropped(2))
		Expect(reports).ToNot(Receive())
		Expect(read(ctx, data)).To(ConsistOf(MatchSeriesDataV[int64](1, 2)))
	})

	It("Should drop the held samples at Close when the clock starts another stretch "+
		"past 1.5 steps", func(ctx SpecContext) {
		writeClock(ctx, 10, 11)
		w := openData(ctx, 10*telem.SecondTS)
		MustSucceed2(w.Write(ctx, values(1, 2, 3, 4), nil))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(11*telem.SecondTS + 1))
		writeClock(ctx, 20, 21)
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(11*telem.SecondTS + 1))
		Expect(w.Close(ctx)).To(dropped(2))
		Expect(reports).ToNot(Receive())
		Expect(read(ctx, data)).To(ConsistOf(MatchSeriesDataV[int64](1, 2)))
	})

	It("Should keep no bytes of the held samples past a commit once the clock starts "+
		"another stretch past 1.5 steps, and drop them at Close with one report",
		func(ctx SpecContext) {
			writeClock(ctx, 10, 11)
			w := openData(ctx, 10*telem.SecondTS)
			MustSucceed2(w.Write(ctx, values(1, 2, 3, 4), nil))
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(11*telem.SecondTS + 1))
			writeClock(ctx, 20, 21)
			for range 20 {
				MustSucceed2(w.Write(ctx, values(5, 6, 7, 8, 9, 10, 11, 12), nil))
				Expect(MustSucceed2(w.Commit(ctx, nil))).
					To(Equal(11*telem.SecondTS + 1))
			}
			Expect(segmentBytes(data)).To(BeNumerically("<=", (2+10)*8))
			Expect(w.Close(ctx)).To(dropped(2 + 20*8))
			Expect(reports).ToNot(Receive())
			Expect(read(ctx, data)).To(ConsistOf(MatchSeriesDataV[int64](1, 2)))
		},
	)

	It("Should hold the samples past the stamps while a writer of the clock that went "+
		"on with their stretch has not committed, and store them once it does",
		func(ctx SpecContext) {
			writeClock(ctx, 10, 11)
			w := openData(ctx, 10*telem.SecondTS)
			MustSucceed2(w.Write(ctx, values(1, 2, 3, 4), nil))
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(11*telem.SecondTS + 1))
			clock := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
				Clock:    idx,
				Channels: []cesium.ChannelKey{idx},
				Start:    12 * telem.SecondTS,
			}))
			stamp := func(second telem.TimeStamp) {
				GinkgoHelper()
				MustSucceed2(clock.Write(ctx, telem.UnaryFrame(
					idx,
					telem.NewSeriesSecondsTSV(second),
				), nil))
			}
			stamp(12)
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(11*telem.SecondTS + 1))
			stamp(13)
			MustSucceed2(clock.Commit(ctx, nil))
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(13*telem.SecondTS + 1))
			Expect(clock.Close(ctx)).To(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
			Expect(reports).ToNot(Receive())
			series := read(ctx, data)
			stored := make([]int64, 0, len(series))
			for _, s := range series {
				stored = append(stored, s.Unmarshal[int64]()...)
			}
			Expect(stored).To(Equal([]int64{1, 2, 3, 4}))
		},
	)

	It("Should keep the samples of a key that skip holds out of a commit that drops "+
		"the final samples of the other keys, and store them at the next commit of "+
		"the key", func(ctx SpecContext) {
		held := GenerateChannelKey()
		chs = append(
			chs,
			testutil.Channel{Key: held, Index: idx, DataType: telem.Int64T},
		)
		writeClock(ctx, 10, 11)
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Clock:    idx,
			Channels: []cesium.ChannelKey{data, held},
			Start:    10 * telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{data, held},
			[]telem.Series{
				telem.NewSeriesV[int64](1, 2, 3, 4),
				telem.NewSeriesV[int64](5, 6, 7, 8),
			},
		), nil))
		end := 11*telem.SecondTS + 1
		commitHeld := func() {
			GinkgoHelper()
			last, skipped := MustSucceed2(w.Commit(
				ctx,
				func(key cesium.ChannelKey) bool { return key == held },
			))
			Expect(last).To(Equal(end))
			Expect(skipped).To(BeTrue())
		}
		commitHeld()
		writeClock(ctx, 20, 21)
		commitHeld()
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(end))
		Expect(w.Close(ctx)).To(dropped(2))
		Expect(reports).ToNot(Receive())
		Expect(read(ctx, data)).To(ConsistOf(MatchSeriesDataV[int64](1, 2)))
		Expect(read(ctx, held)).To(ConsistOf(MatchSeriesDataV[int64](5, 6)))
	})

	DescribeTable("Should return the end of the stamps that the commit of a key that "+
		"skip held stores, past the end of the commit that held the key", func(
		ctx SpecContext,
		ended bool,
		drops int,
	) {
		held := GenerateChannelKey()
		chs = append(
			chs,
			testutil.Channel{Key: held, Index: idx, DataType: telem.Int64T},
		)
		writeClock(ctx, 10, 11)
		keys := []cesium.ChannelKey{data, held}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Clock:    idx,
			Channels: keys,
			Start:    10 * telem.SecondTS,
		}))
		write := func(skip func(cesium.ChannelKey) bool, d, h int64) {
			GinkgoHelper()
			MustSucceed2(w.Write(ctx, telem.MultiFrame(
				keys,
				[]telem.Series{telem.NewSeriesV(d), telem.NewSeriesV(h)},
			), skip))
		}
		write(nil, 1, 2)
		write(func(key cesium.ChannelKey) bool { return key == data }, 3, 4)
		if ended {
			write(nil, 5, 6)
			writeClock(ctx, 20, 21)
		}
		end, skipped := MustSucceed2(w.Commit(
			ctx,
			func(key cesium.ChannelKey) bool { return key == held },
		))
		Expect(end).To(Equal(10*telem.SecondTS + 1))
		Expect(skipped).To(BeTrue())
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(11*telem.SecondTS + 1))
		Expect(w.Close(ctx)).To(droppedOrNone(drops))
		Expect(reports).ToNot(Receive())
		Expect(read(ctx, data)).To(ConsistOf(MatchSeriesDataV[int64](1)))
		series := read(ctx, held)
		stored := make([]int64, 0, len(series))
		for _, s := range series {
			stored = append(stored, s.Unmarshal[int64]()...)
		}
		Expect(stored).To(Equal([]int64{2, 4}))
	},
		Entry("with each sample on a stamp", false, 0),
		Entry(
			"after a drop of the samples of the other key that can not store",
			true,
			1,
		),
	)

	DescribeTable(
		"Should store a write across two stretches of the clock after a commit "+
			"that held a key",
		func(ctx SpecContext, heldFirst bool) {
			held := GenerateChannelKey()
			chs = append(
				chs,
				testutil.Channel{Key: held, Index: idx, DataType: telem.Int64T},
			)
			writeClock(ctx, 10, 11)
			writeClock(ctx, 20, 21)
			keys := []cesium.ChannelKey{data, held}
			if heldFirst {
				slices.Reverse(keys)
			}
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
				Clock:    idx,
				Channels: keys,
				Start:    10 * telem.SecondTS,
			}))
			write := func(values ...int64) {
				GinkgoHelper()
				MustSucceed2(w.Write(ctx, telem.MultiFrame(
					keys,
					[]telem.Series{
						telem.NewSeriesV(values...),
						telem.NewSeriesV(values...),
					},
				), nil))
			}
			write(1)
			_, skipped := MustSucceed2(w.Commit(
				ctx,
				func(key cesium.ChannelKey) bool { return key == held },
			))
			Expect(skipped).To(BeTrue())
			write(2, 3)
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(20*telem.SecondTS + 1))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(reports).ToNot(Receive())
			for _, key := range keys {
				Expect(read(ctx, key)).To(ConsistOf(
					MatchSeriesDataV[int64](1, 2),
					MatchSeriesDataV[int64](3),
				))
			}
		},
		Entry("with the held key first in the writer", true),
		Entry("with the held key last in the writer", false),
	)

	Describe("With a held key across stretches of the clock", func() {
		var (
			held cesium.ChannelKey
			w    *cesium.Writer
		)
		BeforeEach(func() {
			DeferCleanup(func() { w = nil })
		})
		hold := func(key cesium.ChannelKey) bool { return key == held }
		// write writes v for both keys, without the ones that skip holds.
		write := func(
			ctx context.Context,
			skip func(cesium.ChannelKey) bool,
			v ...int64,
		) {
			GinkgoHelper()
			MustSucceed2(w.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{data, held},
				[]telem.Series{telem.NewSeriesV(v...), telem.NewSeriesV(v...)},
			), skip))
		}
		backfill := func(
			key cesium.ChannelKey,
			start telem.TimeStamp,
		) cesium.WriterConfig {
			return cesium.WriterConfig{
				Types:    testutil.Types(chs...),
				Clock:    idx,
				Channels: []cesium.ChannelKey{key},
				Start:    start,
				Bounded:  true,
			}
		}
		BeforeEach(func(ctx SpecContext) {
			held = GenerateChannelKey()
			chs = append(
				chs,
				testutil.Channel{Key: held, Index: idx, DataType: telem.Int64T},
			)
			writeClock(ctx, 10, 11)
			writeClock(ctx, 15)
			writeClock(ctx, 20, 21)
			w = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
				Clock:    idx,
				Channels: []cesium.ChannelKey{data, held},
				Start:    10 * telem.SecondTS,
			}))
			write(ctx, nil, 10)
			MustSucceed2(w.Commit(ctx, hold))
		})

		It(
			"Should keep the time of the samples of the key from another "+
				"writer after a commit in a later stretch",
			func(ctx SpecContext) {
				write(ctx, nil, 11, 15, 20)
				end, skipped := MustSucceed2(w.Commit(ctx, hold))
				Expect(end).To(Equal(20*telem.SecondTS + 1))
				Expect(skipped).To(BeTrue())
				Expect(db.OpenWriter(ctx, backfill(held, 10*telem.SecondTS))).Error().
					To(MatchError(ContainSubstring("reaches the claim")))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
				Expect(reports).ToNot(Receive())
				Expect(read(ctx, held)).To(ConsistOf(
					MatchSeriesDataV[int64](10, 11),
					MatchSeriesDataV[int64](15),
					MatchSeriesDataV[int64](20),
				))
			},
		)

		It(
			"Should leave the time before the later stretch free for another "+
				"writer after a commit of the samples of the key in an earlier one",
			func(ctx SpecContext) {
				write(ctx, hold, 11, 15, 20)
				MustSucceed2(w.Commit(ctx, hold))
				MustSucceed2(w.Commit(ctx, nil))
				for _, key := range []cesium.ChannelKey{data, held} {
					b := MustSucceed(
						db.OpenWriter(ctx, backfill(key, 12*telem.SecondTS)),
					)
					Expect(b.Close(ctx)).To(Succeed())
				}
				Expect(w.Close(ctx)).To(Succeed())
				Expect(read(ctx, held)).To(ConsistOf(MatchSeriesDataV[int64](10)))
			},
		)
	})

	DescribeTable("Should store a write past the stamps in parts as the clock stamps "+
		"it, and read it back after a reopen", func(
		ctx SpecContext,
		dataType telem.DataType,
		parts ...telem.Series,
	) {
		key := GenerateChannelKey()
		chs = append(chs, testutil.Channel{Key: key, Index: idx, DataType: dataType})
		clock := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx},
			Start:    10 * telem.SecondTS,
		}))
		stamp := func(seconds ...telem.TimeStamp) {
			GinkgoHelper()
			MustSucceed2(clock.Write(ctx, telem.UnaryFrame(
				idx,
				telem.NewSeriesSecondsTSV(seconds...),
			), nil))
			MustSucceed2(clock.Commit(ctx, nil))
		}
		stamp(10)
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Clock:    idx,
			Channels: []cesium.ChannelKey{key},
			Start:    10 * telem.SecondTS,
		}))
		all := telem.Series{DataType: dataType}
		for _, p := range parts {
			all.Data = append(all.Data, p.Data...)
		}
		written, _ := MustSucceed2(w.Write(ctx, telem.UnaryFrame(key, all), nil))
		streamed := written.Get(key).Series[0].Alignment
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(10*telem.SecondTS + 1))
		stamp(11)
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(11*telem.SecondTS + 1))
		stamp(12, 13)
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(13*telem.SecondTS + 1))
		Expect(clock.Close(ctx)).To(Succeed())
		Expect(w.Close(ctx)).To(Succeed())
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		open(ctx)
		stored := read(ctx, key)
		Expect(stored).To(HaveLen(1))
		Expect(stored[0].Data).To(Equal(all.Data))
		Expect(stored[0].Alignment).To(Equal(streamed))
		Expect(stored[0].TimeRange).
			To(Equal((10 * telem.SecondTS).Range(13*telem.SecondTS + 1)))
		Expect(reports).ToNot(Receive())
	},
		Entry(
			"of a fixed type",
			telem.Int64T,
			telem.NewSeriesV[int64](1),
			telem.NewSeriesV[int64](2),
			telem.NewSeriesV[int64](3, 4),
		),
		Entry(
			"of a variable type",
			telem.StringT,
			telem.NewSeriesV("a"),
			telem.NewSeriesV("bb"),
			telem.NewSeriesV("ccc", "dddd"),
		),
		Entry(
			"of a variable type whose samples span blocks",
			telem.StringT,
			telem.NewSeriesV(strings.Repeat("a", 5000)),
			telem.NewSeriesV(strings.Repeat("b", 9000)),
			telem.NewSeriesV("c", strings.Repeat("d", 5000)),
		),
	)

	// liveClock opens a writer of the clock from 10 seconds, and returns it with a
	// function that writes and commits its stamps at seconds.
	stampWith := func(
		ctx context.Context,
		clock *cesium.Writer,
	) func(...telem.TimeStamp) {
		return func(seconds ...telem.TimeStamp) {
			GinkgoHelper()
			MustSucceed2(clock.Write(ctx, telem.UnaryFrame(
				idx,
				telem.NewSeriesSecondsTSV(seconds...),
			), nil))
			MustSucceed2(clock.Commit(ctx, nil))
		}
	}
	liveClock := func(ctx context.Context) (*cesium.Writer, func(...telem.TimeStamp)) {
		GinkgoHelper()
		clock := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx},
			Start:    10 * telem.SecondTS,
		}))
		return clock, stampWith(ctx, clock)
	}

	DescribeTable("Should check a data start between two clock segments", func(
		ctx SpecContext,
		linked, switched bool,
	) {
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		dir := strconv.FormatUint(uint64(idx), 10)
		var reads atomic.Int64
		fs = countFS{FS: fs, counted: dir, reads: &reads}
		now := timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
		watch, taken := watchHeads()
		open(ctx, watch, cesium.WithClock(now), cesium.WithPartSize(1),
			cesium.WithFileSizeCap(16))
		clock, stamp := liveClock(ctx)
		stamp(10, 11)
		if switched {
			Expect(clock.Sync(ctx)).To(Succeed())
			Eventually(func() bool {
				now.Advance(25 * time.Hour)
				return taken.has(2)
			}).Should(BeTrue())
			Expect(fs.Exists(partFile)).To(BeTrue())
		}
		if !linked {
			Expect(clock.EndDomain(ctx, nil)).To(BeFalse())
		}
		stamp(14, 15)
		Expect(clock.Close(ctx)).To(Succeed())
		segments := slices.DeleteFunc(entryNames(fs, dir), func(name string) bool {
			return !strings.HasSuffix(name, ".seg")
		})
		Expect(segments).To(HaveLen(2))

		reads.Store(0)
		w := openData(ctx, 12*telem.SecondTS)
		MustSucceed2(w.Write(ctx, values(1, 2), nil))
		if linked {
			Expect(w.Commit(ctx, nil)).Error().To(MatchError(index.ErrDiscontinuous))
			Expect(w.Close(ctx)).To(MatchError(index.ErrDiscontinuous))
		} else {
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(12 * telem.SecondTS))
			Expect(w.Close(ctx)).To(dropped(2))
		}
		Expect(reports).ToNot(Receive())
		Expect(reads.Load()).To(BeZero())
		Expect(read(ctx, data)).To(BeEmpty())

		reads.Store(0)
		w = openData(ctx, 14*telem.SecondTS)
		MustSucceed2(w.Write(ctx, values(3, 4), nil))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(15*telem.SecondTS + 1))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(reads.Load()).To(BeNumerically(">", 0))
		Expect(read(ctx, data)).To(ConsistOf(MatchSeriesDataV[int64](3, 4)))
	},
		Entry("in one stretch", true, false),
		Entry("in separate stretches", false, false),
		Entry("in one stretch across a switch", true, true),
		Entry("in separate stretches across a switch", false, true),
	)

	Describe("With an unreadable part after the retained clock segments", func() {
		var bad *unreadFS
		BeforeEach(func() {
			DeferCleanup(func() { bad = nil })
		})
		BeforeEach(func(ctx SpecContext) {
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			bad = &unreadFS{FS: fs}
			fs = bad
			now := timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
			watch, taken := watchHeads()
			open(ctx, cesium.WithClock(now), watch, cesium.WithPartSize(1))
			writeClock(ctx, 30, 31)
			switchTwice(now, taken)
			Expect(fs.Exists(partFile)).To(BeTrue())
			writeClock(ctx, 14, 15)
			writeClock(ctx, 10, 11)
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			bad.fail(partFile)
			open(ctx)
			// The orphan scan reports the unreadable part once at startup.
			Eventually(reports).Should(Receive(MatchError(cesium.ErrPartReadFailed)))
		})

		It("Should place data on retained stamps", func(ctx SpecContext) {
			Expect(write(ctx, db, 14*telem.SecondTS, values(3, 4), chs...)).
				To(Succeed())
			bad.fail("")
			Expect(read(ctx, data)).To(ConsistOf(MatchSeriesDataV[int64](3, 4)))
		})

		It("Should follow the next retained stretch", func(ctx SpecContext) {
			w := openData(ctx, 10*telem.SecondTS)
			MustSucceed2(w.Write(ctx, values(1, 2, 3, 4), nil))
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(15*telem.SecondTS + 1))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(reports).ToNot(Receive())
		})

		It("Should leave samples before a new stretch unplaced", func(ctx SpecContext) {
			Expect(write(ctx, db, 12*telem.SecondTS, values(1, 2), chs...)).
				To(dropped(2))
			bad.fail("")
			Expect(read(ctx, data)).To(BeEmpty())
		})

		It("Should admit a clock writer between the stretches", func(ctx SpecContext) {
			writeClock(ctx, 12)
		})

		It(
			"Should report a read failure for a stamp in the part",
			func(ctx SpecContext) {
				Expect(write(ctx, db, 30*telem.SecondTS, values(1), chs...)).
					To(MatchError(cesium.ErrPartReadFailed))
			},
		)

		It(
			"Should return the failed read of the part of the clock from a read of data "+
				"on its stamps",
			func(ctx SpecContext) {
				bad.fail("")
				Expect(write(ctx, db, 30*telem.SecondTS, values(1, 2), chs...)).
					To(Succeed())
				stop()
				Expect(db.Close(ctx)).To(Succeed())
				bad.fail(partFile)
				open(ctx)
				Eventually(
					reports,
				).Should(Receive(MatchError(cesium.ErrPartReadFailed)))
				// A read from a stamp inside the domain looks up its sample in the
				// clock.
				tr := (31 * telem.SecondTS).Range(32 * telem.SecondTS)
				Expect(db.Read(ctx, tr, data)).Error().
					To(MatchError(cesium.ErrPartReadFailed))
			},
		)
	})

	It("Should place the samples from a start that the clock does not stamp yet at "+
		"the next stamp of the writer of the clock, and store them there", func(
		ctx SpecContext,
	) {
		clock, stamp := liveClock(ctx)
		stamp(10, 11)
		w := openData(ctx, 12*telem.SecondTS)
		written, _ := MustSucceed2(w.Write(ctx, values(1, 2), nil))
		streamed := written.Get(data).Series[0].Alignment
		Expect(streamed).To(Equal(read(ctx, idx)[0].Alignment.AddSamples(2)))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(12 * telem.SecondTS))
		stamp(12, 13)
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(13*telem.SecondTS + 1))
		Expect(clock.Close(ctx)).To(Succeed())
		Expect(w.Close(ctx)).To(Succeed())
		Expect(reports).ToNot(Receive())
		stored := read(ctx, data)
		Expect(stored).To(HaveLen(1))
		Expect(stored[0]).To(MatchSeriesDataV[int64](1, 2))
		Expect(stored[0].Alignment).To(Equal(streamed))
		Expect(stored[0].TimeRange).
			To(Equal((12 * telem.SecondTS).Range(13*telem.SecondTS + 1)))
	})

	It("Should store no sample when the writer of the clock stamps another time at "+
		"the next stamp first, and drop the asked ones at Close with one report", func(
		ctx SpecContext,
	) {
		clock, stamp := liveClock(ctx)
		stamp(10)
		w := openData(ctx, 12*telem.SecondTS)
		MustSucceed2(w.Write(ctx, values(1), nil))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(12 * telem.SecondTS))
		stamp(11, 12)
		MustSucceed2(w.Write(ctx, values(2), nil))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(12 * telem.SecondTS))
		Expect(clock.Close(ctx)).To(Succeed())
		Expect(w.Close(ctx)).To(dropped(2))
		Expect(reports).ToNot(Receive())
		Expect(read(ctx, data)).To(BeEmpty())
	})

	It("Should keep no bytes of the held samples past a commit once the writer of the "+
		"clock stamps another time at the next stamp, and drop them at Close with one "+
		"report", func(ctx SpecContext) {
		clock, stamp := liveClock(ctx)
		stamp(10)
		w := openData(ctx, 12*telem.SecondTS)
		MustSucceed2(w.Write(ctx, values(1), nil))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(12 * telem.SecondTS))
		stamp(11, 12)
		for range 20 {
			MustSucceed2(w.Write(ctx, values(2, 3, 4, 5, 6, 7, 8, 9), nil))
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(12 * telem.SecondTS))
		}
		Expect(segmentBytes(data)).To(BeNumerically("<=", 9*8))
		Expect(clock.Close(ctx)).To(Succeed())
		Expect(w.Close(ctx)).To(dropped(1 + 20*8))
		Expect(reports).ToNot(Receive())
		Expect(read(ctx, data)).To(BeEmpty())
	})

	It("Should place no sample on the next stamp of a writer of the clock that ended "+
		"its stretch", func(ctx SpecContext) {
		clock, stamp := liveClock(ctx)
		stamp(10, 11)
		Expect(clock.EndDomain(ctx, nil)).To(BeFalse())
		w := openData(ctx, 12*telem.SecondTS)
		written, _ := MustSucceed2(w.Write(ctx, values(1, 2), nil))
		Expect(written.Get(data).Series[0].Alignment.DomainIndex()).
			To(BeNumerically(">=", telem.LeadingDomain))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(clock.Close(ctx)).To(Succeed())
		Expect(reports).ToNot(Receive())
	})

	// session is a writer of the clock and a writer of data. The value of each sample
	// is the second of its stamp.
	type session struct {
		// stamp writes and commits stamps at seconds.
		stamp func(seconds ...telem.TimeStamp)
		// end ends the stretch of the clock.
		end func()
		// close closes the writer of the clock.
		close func()
		// open opens the next writer of the clock at second.
		open func(second telem.TimeStamp)
		// write writes the samples at seconds, and commits nothing.
		write func(seconds ...telem.TimeStamp)
		// commit commits the samples, whose last stored one is then at second.
		commit func(second telem.TimeStamp)
	}
	const week telem.TimeStamp = 7 * 24 * 60 * 60
	DescribeTableSubtree("Before a later stretch that has stamps", func(live bool) {
		DescribeTable("Should store each sample at its own stamp, and drop the others "+
			"with one report", func(
			ctx SpecContext,
			steps func(session),
			drops int,
			stretches ...[]int64,
		) {
			openClock := func(second telem.TimeStamp) *cesium.Writer {
				GinkgoHelper()
				return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Types:    testutil.Types(chs...),
					Clock:    idx,
					Channels: []cesium.ChannelKey{idx},
					Start:    second * telem.SecondTS,
					// Only a bounded writer opens before another open one.
					Bounded: live,
				}))
			}
			stampTo := func(w *cesium.Writer, seconds ...telem.TimeStamp) {
				GinkgoHelper()
				MustSucceed2(w.Write(ctx, telem.UnaryFrame(
					idx,
					telem.NewSeriesSecondsTSV(seconds...),
				), nil))
				MustSucceed2(w.Commit(ctx, nil))
			}
			later := openClock(10 * week)
			stampTo(later, 10*week, 10*week+1)
			if live {
				Expect(later.Sync(ctx)).To(Succeed())
			} else {
				Expect(later.Close(ctx)).To(Succeed())
			}
			clock := openClock(10)
			stampTo(clock, 10)
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:     testutil.Types(chs...),
				Clock:     idx,
				Channels:  []cesium.ChannelKey{data},
				SyncClock: func(ctx context.Context) error { return clock.Sync(ctx) },
				Start:     10 * telem.SecondTS,
			}))
			steps(session{
				stamp: func(seconds ...telem.TimeStamp) {
					GinkgoHelper()
					stampTo(clock, seconds...)
				},
				end: func() {
					GinkgoHelper()
					Expect(clock.EndDomain(ctx, nil)).To(BeFalse())
				},
				close: func() {
					GinkgoHelper()
					Expect(clock.Close(ctx)).To(Succeed())
					clock = nil
				},
				open: func(second telem.TimeStamp) {
					GinkgoHelper()
					clock = openClock(second)
				},
				write: func(seconds ...telem.TimeStamp) {
					GinkgoHelper()
					v := make([]int64, len(seconds))
					for i, s := range seconds {
						v[i] = int64(s)
					}
					MustSucceed2(w.Write(ctx, values(v...), nil))
				},
				commit: func(second telem.TimeStamp) {
					GinkgoHelper()
					Expect(MustSucceed2(w.Commit(ctx, nil))).
						To(Equal(second*telem.SecondTS + 1))
				},
			})
			if clock != nil {
				Expect(clock.Close(ctx)).To(Succeed())
			}
			Expect(w.Close(ctx)).To(droppedOrNone(drops))
			if live {
				Expect(later.Close(ctx)).To(Succeed())
			}
			Expect(reports).ToNot(Receive())
			stored := read(ctx, data)
			Expect(stored).To(HaveLen(len(stretches)))
			for i, v := range stretches {
				Expect(stored[i]).To(MatchSeriesDataV(v...))
				last := telem.TimeStamp(v[len(v)-1]) * telem.SecondTS
				Expect(stored[i].TimeRange.End).To(Equal(last + 1))
			}
		},
			Entry("when no sample came before its stamp",
				func(s session) {
					s.stamp(11, 12)
					s.write(10, 11, 12)
					s.commit(12)
					s.end()
					s.stamp(20, 21)
					s.write(20, 21)
					s.commit(21)
				}, 0, []int64{10, 11, 12}, []int64{20, 21}),
			Entry("when a commit stored the early samples before the next stretch",
				func(s session) {
					s.write(10, 11, 12)
					s.commit(10)
					s.stamp(11, 12)
					s.commit(12)
					s.end()
					s.stamp(20, 21)
					s.write(20, 21)
					s.commit(21)
				}, 0, []int64{10, 11, 12}, []int64{20, 21}),
			Entry("when no commit came between the last stamp and the next stretch",
				func(s session) {
					s.write(10, 11, 12)
					s.commit(10)
					s.stamp(11, 12)
					s.end()
					s.stamp(20, 21)
					s.write(20, 21)
					s.commit(21)
				}, 0, []int64{10, 11, 12}, []int64{20, 21}),
			Entry("when Close stores the last samples",
				func(s session) {
					s.write(10, 11, 12)
					s.commit(10)
					s.stamp(11, 12)
					s.end()
					s.stamp(20)
					s.write(20, 21)
					s.commit(20)
					s.stamp(21)
				}, 0, []int64{10, 11, 12}, []int64{20, 21}),
			Entry("when samples came before their stamps in two stretches",
				func(s session) {
					s.write(10, 11)
					s.commit(10)
					s.stamp(11)
					s.end()
					s.stamp(20)
					s.write(20, 21)
					s.commit(20)
					s.stamp(21)
					s.end()
					s.stamp(30)
					s.write(30)
					s.commit(30)
				}, 0, []int64{10, 11}, []int64{20, 21}, []int64{30}),
			Entry("when the clock stamped the early samples in parts",
				func(s session) {
					s.write(10, 11, 12, 13)
					s.commit(10)
					s.stamp(11, 12)
					s.write(14)
					s.commit(12)
					s.stamp(13)
					s.write(15)
					s.stamp(14, 15)
					s.end()
					s.stamp(20)
					s.write(20)
					s.commit(20)
				}, 0, []int64{10, 11, 12, 13, 14, 15}, []int64{20}),
			Entry("when the early samples reach the next segment of the clock",
				func(s session) {
					s.write(10, 11, week+12, week+13)
					s.commit(10)
					s.stamp(11, week+12)
					s.stamp(week + 13)
					s.end()
					s.stamp(week + 20)
					s.write(week + 20)
					s.commit(week + 20)
				}, 0, []int64{10, 11, int64(week) + 12}, []int64{int64(week) + 13},
				[]int64{int64(week) + 20}),
			Entry("when the next writer of the clock stamps the early sample",
				func(s session) {
					s.stamp(11)
					s.write(10, 11, 12)
					s.commit(11)
					s.close()
					s.open(12)
					s.stamp(12)
					s.commit(12)
				}, 0, []int64{10, 11, 12}),
			Entry("when the open writer of the clock has no stamp at the write of the "+
				"early sample",
				func(s session) {
					s.stamp(11)
					s.close()
					s.open(12)
					s.write(10, 11, 12)
					s.stamp(12)
					s.commit(12)
				}, 0, []int64{10, 11, 12}),
			Entry("when the next writer of the clock starts another stretch",
				func(s session) {
					s.stamp(11)
					s.close()
					s.open(15)
					s.write(10, 11, 15)
					s.commit(11)
					s.stamp(15)
					s.commit(11)
				}, 1, []int64{10, 11}),
			Entry("when a writer of the clock that opens after the write stamps the "+
				"early sample",
				func(s session) {
					s.stamp(11)
					s.close()
					s.write(10, 11, 12)
					s.open(12)
					s.stamp(12)
					s.commit(12)
				}, 0, []int64{10, 11, 12}),
			Entry("when no writer of the clock is open at the write or after it",
				func(s session) {
					s.stamp(11)
					s.close()
					s.write(10, 11, 12)
					s.commit(11)
				}, 1, []int64{10, 11}),
			Entry("when no writer of the clock stamps the early sample",
				func(s session) {
					s.stamp(11)
					s.write(10, 11, 12)
					s.commit(11)
				}, 1, []int64{10, 11}),
			Entry("when the clock starts another stretch before it stamps the early "+
				"sample",
				func(s session) {
					s.stamp(11)
					s.write(10, 11, 12)
					s.commit(11)
					s.end()
					s.stamp(20)
					s.commit(11)
				}, 1, []int64{10, 11}),
			Entry("when the early sample comes after the clock ended its stretch",
				func(s session) {
					s.stamp(11)
					s.end()
					s.write(10, 11, 20)
					s.commit(11)
					s.stamp(20)
					s.commit(11)
				}, 1, []int64{10, 11}),
		)
	},
		Entry("whose writer is closed", false),
		Entry("whose writer is open", true),
	)

	It(
		"Should go on in the next stretch of the clock when the first sample came before "+
			"its stamp, with no commit between",
		func(ctx SpecContext) {
			clock, stamp := liveClock(ctx)
			stamp(10)
			w := openData(ctx, 11*telem.SecondTS)
			MustSucceed2(w.Write(ctx, values(11), nil))
			stamp(11)
			Expect(clock.EndDomain(ctx, nil)).To(BeFalse())
			stamp(20, 21)
			MustSucceed2(w.Write(ctx, values(20, 21), nil))
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(21*telem.SecondTS + 1))
			Expect(clock.Close(ctx)).To(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
			Expect(reports).ToNot(Receive())
			Expect(read(ctx, data)).To(ConsistOf(
				MatchSeriesDataV[int64](11),
				MatchSeriesDataV[int64](20, 21),
			))
		},
	)

	It(
		"Should stream no sample on the next stretch of the clock once the clock stamped "+
			"another time at the start, as no commit stores it there",
		func(ctx SpecContext) {
			clock, stamp := liveClock(ctx)
			stamp(10)
			w := openData(ctx, 12*telem.SecondTS)
			written, _ := MustSucceed2(w.Write(ctx, values(12, 13), nil))
			first := written.Get(data).Series[0].Alignment
			stamp(11, 13)
			Expect(clock.EndDomain(ctx, nil)).To(BeFalse())
			stamp(20)
			written, _ = MustSucceed2(w.Write(ctx, values(20), nil))
			Expect(written.Get(data).Series[0].Alignment).To(Equal(first.AddSamples(2)))
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(12 * telem.SecondTS))
			Expect(clock.Close(ctx)).To(Succeed())
			Expect(w.Close(ctx)).To(dropped(3))
			Expect(reports).ToNot(Receive())
			Expect(read(ctx, data)).To(BeEmpty())
		},
	)

	It("Should drop a sample past a stretch that ended, not store it in a later one, "+
		"while a writer of the clock can stamp between them", func(ctx SpecContext) {
		writeClock(ctx, 10, 11)
		writeClock(ctx, 20, 21)
		clock := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx},
			Start:    12 * telem.SecondTS,
		}))
		w := openData(ctx, 10*telem.SecondTS)
		MustSucceed2(w.Write(ctx, values(10, 11, 12), nil))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(11*telem.SecondTS + 1))
		Expect(clock.Close(ctx)).To(Succeed())
		Expect(w.Close(ctx)).To(dropped(1))
		Expect(reports).ToNot(Receive())
		Expect(read(ctx, data)).To(ConsistOf(MatchSeriesDataV[int64](10, 11)))
	})

	DescribeTable(
		"Should stream the samples that a writer wrote before the clock had a "+
			"stamp or a writer at its start unplaced, and store them with the later "+
			"ones once the clock stamps the start",
		func(ctx SpecContext, live bool) {
			var (
				clock *cesium.Writer
				stamp func(...telem.TimeStamp)
			)
			if live {
				clock, stamp = liveClock(ctx)
			} else {
				stamp = func(seconds ...telem.TimeStamp) { writeClock(ctx, seconds...) }
			}
			w := openData(ctx, 10*telem.SecondTS)
			written, _ := MustSucceed2(w.Write(ctx, values(1, 2), nil))
			unplaced := written.Get(data).Series[0].Alignment
			Expect(unplaced.DomainIndex()).To(BeNumerically(">=", telem.LeadingDomain))
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(10 * telem.SecondTS))
			stamp(10, 11, 12, 13)
			stamps := read(ctx, idx)[0].Alignment
			written, _ = MustSucceed2(w.Write(ctx, values(3, 4), nil))
			Expect(
				written.Get(data).Series[0].Alignment,
			).To(Equal(stamps.AddSamples(2)))
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(13*telem.SecondTS + 1))
			if clock != nil {
				Expect(clock.Close(ctx)).To(Succeed())
			}
			Expect(w.Close(ctx)).To(Succeed())
			Expect(reports).ToNot(Receive())
			stored := read(ctx, data)
			got := make([]int64, 0, 4)
			for _, s := range stored {
				got = append(got, s.Unmarshal[int64]()...)
			}
			Expect(got).To(Equal([]int64{1, 2, 3, 4}))
			Expect(stored[0].Alignment).To(Equal(stamps))
			Expect(stored[0].TimeRange.Start).To(Equal(10 * telem.SecondTS))
			Expect(stored[len(stored)-1].TimeRange.End).
				To(Equal(13*telem.SecondTS + 1))
		},
		Entry("with no writer of the clock", false),
		Entry("with a writer of the clock that has not written", true),
	)

	It("Should drop samples with no stamp at a Close with no Commit", func(
		ctx SpecContext,
	) {
		writeClock(ctx, 10)
		w := openData(ctx, 10*telem.SecondTS)
		MustSucceed2(w.Write(ctx, values(1, 2), nil))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(read(ctx, data)).To(BeEmpty())
	})

	It("Should refuse a writer of data with no start", func(ctx SpecContext) {
		Expect(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Clock:    idx,
			Channels: []cesium.ChannelKey{data},
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"channel <%d>: writer needs a start to write the channel without its "+
					"index: channel <%d>: index not written",
				data,
				idx,
			)),
		))
	})

	It("Should refuse a delete of the clock's range while a writer of data is open",
		func(ctx SpecContext) {
			writeClock(ctx, 10, 11, 12)
			w := openData(ctx, 10*telem.SecondTS)
			tr := (10 * telem.SecondTS).Range(12 * telem.SecondTS)
			Expect(
				db.DeleteTimeRange(ctx, []cesium.ChannelKey{idx}, nil, tr),
			).To(SatisfyAll(
				matchHeld(idx, tr),
				MatchError(ContainSubstring("reaches the claim of another writer")),
			))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(
				db.DeleteTimeRange(ctx, []cesium.ChannelKey{idx}, nil, tr),
			).To(Succeed())
		})

	It("Should keep the data and its alignment across a reopen", func(
		ctx SpecContext,
	) {
		writeClock(ctx, 10, 11)
		w := openData(ctx, 10*telem.SecondTS)
		written, _ := MustSucceed2(w.Write(ctx, values(1, 2), nil))
		streamed := written.Get(data).Series[0]
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		open(ctx)
		stored := read(ctx, data)
		Expect(stored).To(HaveLen(1))
		Expect(stored[0]).To(MatchSeriesDataV[int64](1, 2))
		Expect(stored[0].Alignment).To(Equal(streamed.Alignment))
	})

	// openClock opens a writer of the clock from 10 seconds, and commits its stamps at
	// 10 and 11 seconds with no sync.
	openClock := func(ctx context.Context) *cesium.Writer {
		GinkgoHelper()
		clock := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx},
			Start:    10 * telem.SecondTS,
		}))
		MustSucceed2(clock.Write(ctx, telem.UnaryFrame(
			idx,
			telem.NewSeriesSecondsTSV(10, 11),
		), nil))
		MustSucceed2(clock.Commit(ctx, nil))
		return clock
	}

	It("Should wait at a sync until the stamps are durable, and end at its context "+
		"with the data still visible", func(ctx SpecContext) {
		clock := openClock(ctx)
		w := openData(ctx, 10*telem.SecondTS)
		MustSucceed2(w.Write(ctx, values(1, 2), nil))
		MustSucceed2(w.Commit(ctx, nil))
		short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		Expect(w.Sync(short)).To(SatisfyAll(
			MatchError(context.DeadlineExceeded),
			MatchError(ContainSubstring(fmt.Sprintf(
				"clock %d has not made the stamps from %d to %d durable",
				idx,
				10*telem.SecondTS,
				11*telem.SecondTS,
			))),
		))
		Expect(read(ctx, data)).To(ConsistOf(MatchSeriesDataV[int64](1, 2)))
		Expect(clock.Sync(ctx)).To(Succeed())
		Expect(w.Sync(ctx)).To(Succeed())
		Expect(w.Close(ctx)).To(Succeed())
		Expect(clock.Close(ctx)).To(Succeed())
		Expect(read(ctx, data)).To(ConsistOf(MatchSeriesDataV[int64](1, 2)))
	})

	It("Should take back the data at a close whose stamps are not durable", func(
		ctx SpecContext,
	) {
		clock := openClock(ctx)
		w := openData(ctx, 10*telem.SecondTS)
		MustSucceed2(w.Write(ctx, values(1, 2), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(SatisfyAll(
			MatchError(index.ErrDiscontinuous),
			MatchError(ContainSubstring(fmt.Sprintf(
				"clock %d has not made the stamps from %d to %d durable",
				idx,
				10*telem.SecondTS,
				11*telem.SecondTS,
			))),
		))
		Expect(read(ctx, data)).To(BeEmpty())
		Expect(clock.Close(ctx)).To(Succeed())
	})

	It("Should drop the held samples with one report, and take back the stored ones, "+
		"at a Close whose stamps are not durable", func(ctx SpecContext) {
		clock := openClock(ctx)
		w := openData(ctx, 10*telem.SecondTS)
		MustSucceed2(w.Write(ctx, values(1, 2, 3), nil))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(11*telem.SecondTS + 1))
		Expect(w.Close(ctx)).To(SatisfyAll(
			MatchError(index.ErrDiscontinuous),
			MatchError(ContainSubstring(fmt.Sprintf(
				"clock %d has not made the stamps from %d to %d durable",
				idx,
				10*telem.SecondTS,
				11*telem.SecondTS,
			))),
			dropped(1),
		))
		Expect(reports).ToNot(Receive())
		Expect(read(ctx, data)).To(BeEmpty())
		Expect(clock.Close(ctx)).To(Succeed())
	})

	It("Should drop the held samples in the error of a Close whose sync fails, and "+
		"report the committed ones that it takes back",
		func(ctx SpecContext) {
			writeClock(ctx, 10, 11, 12)
			w := openData(ctx, 10*telem.SecondTS)
			MustSucceed2(w.Write(ctx, values(1, 2, 3, 4), nil))
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(12*telem.SecondTS + 1))
			faults.segmentSyncs.Store(true)
			Expect(w.Close(ctx)).To(SatisfyAll(MatchError(errSyncFault), dropped(1)))
			faults.segmentSyncs.Store(false)
			Expect(reports).To(Receive(SatisfyAll(
				Satisfy(func(err error) bool {
					return errors.Is(err, cesium.ErrSamplesTakenBack)
				}),
				MatchError(errSyncFault),
			)))
			Expect(reports).ToNot(Receive())
		})

	It("Should not wait for the stamps of the clock at a Close whose commit fills a "+
		"segment", func(ctx SpecContext) {
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		open(ctx, cesium.WithFileSizeCap(16))
		clock, stamp := liveClock(ctx)
		stamp(10)
		w := openData(ctx, 10*telem.SecondTS)
		MustSucceed2(w.Write(ctx, values(1, 2, 3), nil))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(10*telem.SecondTS + 1))
		stamp(11)
		stamp(12)
		closed := make(chan error, 1)
		go func() { closed <- w.Close(ctx) }()
		Eventually(closed).Should(Receive(SatisfyAll(
			MatchError(index.ErrDiscontinuous),
			MatchError(ContainSubstring(fmt.Sprintf(
				"clock %d has not made the stamps from %d to %d durable",
				idx,
				10*telem.SecondTS,
				12*telem.SecondTS,
			))),
		)))
		Expect(reports).ToNot(Receive())
		Expect(read(ctx, data)).To(BeEmpty())
		Expect(clock.Close(ctx)).To(Succeed())
	})

	fixedSeries := func(v ...int64) telem.Series { return telem.NewSeriesV(v...) }
	textSeries := func(v ...int64) telem.Series {
		s := make([]string, len(v))
		for i, x := range v {
			s[i] = fmt.Sprint("sample ", x)
		}
		return telem.NewSeriesV(s...)
	}

	DescribeTable("Should seal the segment at the file size cap while samples past "+
		"the stamps of the clock wait at each commit, and carry them to the next "+
		"segment", func(
		ctx SpecContext,
		dataType telem.DataType,
		series func(...int64) telem.Series,
		ahead int64,
	) {
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		open(ctx, cesium.WithFileSizeCap(16))
		key := GenerateChannelKey()
		chs = append(chs, testutil.Channel{Key: key, Index: idx, DataType: dataType})
		clock, stamp := liveClock(ctx)
		stamp(10)
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:     testutil.Types(chs...),
			Clock:     idx,
			Channels:  []cesium.ChannelKey{key},
			SyncClock: clock.Sync,
			Start:     10 * telem.SecondTS,
		}))
		write := func(v ...int64) {
			GinkgoHelper()
			MustSucceed2(w.Write(ctx, telem.UnaryFrame(key, series(v...)), nil))
		}
		span := func(first, last int64) []int64 {
			v := make([]int64, 0, last-first+1)
			for x := first; x <= last; x++ {
				v = append(v, x)
			}
			return v
		}
		write(span(10, 10+ahead)...)
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(10*telem.SecondTS + 1))
		for s := telem.TimeStamp(11); s < 20; s++ {
			stamp(s)
			write(int64(s) + ahead)
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(s*telem.SecondTS + 1))
		}
		last := 19 + telem.TimeStamp(ahead)
		for s := telem.TimeStamp(20); s <= last; s++ {
			stamp(s)
		}
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(last*telem.SecondTS + 1))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(clock.Close(ctx)).To(Succeed())
		Expect(reports).ToNot(Receive())
		var stored []byte
		for _, s := range read(ctx, key) {
			stored = append(stored, s.Data...)
		}
		Expect(stored).To(Equal(series(span(10, int64(last))...).Data))
		segments := 0
		for _, name := range entryNames(fs, strconv.FormatUint(uint64(key), 10)) {
			if strings.HasSuffix(name, ".seg") {
				segments++
			}
		}
		Expect(segments).To(BeNumerically(">", 1))
	},
		Entry("fixed density", telem.Int64T, fixedSeries, int64(1)),
		Entry("variable density", telem.StringT, textSeries, int64(1)),
		Entry(
			"fixed density, with the samples of two writes held at each commit",
			telem.Int64T,
			fixedSeries,
			int64(2),
		),
		Entry(
			"variable density, with the samples of two writes held at each commit",
			telem.StringT,
			textSeries,
			int64(2),
		),
	)

	It("Should keep the samples of a key that skip holds out of a commit that seals "+
		"a segment of a writer of the clock at the file size cap, and read them back "+
		"after the next commit of the key", func(ctx SpecContext) {
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		open(ctx, cesium.WithFileSizeCap(16))
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx, data},
			Start:    10 * telem.SecondTS,
		}))
		write := func(second telem.TimeStamp) {
			GinkgoHelper()
			MustSucceed2(w.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{idx, data},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(second),
					telem.NewSeriesV(int64(second)),
				},
			), nil))
		}
		write(10)
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(10*telem.SecondTS + 1))
		for s := telem.TimeStamp(11); s < 14; s++ {
			write(s)
			end, skipped := MustSucceed2(w.Commit(
				ctx,
				func(key cesium.ChannelKey) bool { return key == data },
			))
			Expect(end).To(Equal(s*telem.SecondTS + 1))
			Expect(skipped).To(BeTrue())
		}
		write(14)
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(14*telem.SecondTS + 1))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(reports).ToNot(Receive())
		series := read(ctx, data)
		stored := make([]int64, 0, len(series))
		for _, s := range series {
			stored = append(stored, s.Unmarshal[int64]()...)
		}
		Expect(stored).To(Equal([]int64{10, 11, 12, 13, 14}))
		segments := 0
		for _, name := range entryNames(fs, strconv.FormatUint(uint64(idx), 10)) {
			if strings.HasSuffix(name, ".seg") {
				segments++
			}
		}
		Expect(segments).To(BeNumerically(">", 1))
	})

	It("Should take the clock in a Write with no wait for the stamps of the commit "+
		"before the take, and wait for them in the next Sync", func(
		ctx SpecContext,
	) {
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		open(ctx, cesium.WithFileSizeCap(16))
		key := GenerateChannelKey()
		chs = append(
			chs,
			testutil.Channel{Key: key, Index: idx, DataType: telem.StringT},
		)
		// A bounded writer of the clock does not refuse the take, and the Sync after it
		// waits for its stamps.
		clock := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx},
			Start:    10 * telem.SecondTS,
			Bounded:  true,
		}))
		stampWith(ctx, clock)(10)
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Clock:    idx,
			Channels: []cesium.ChannelKey{key},
			Start:    10 * telem.SecondTS,
		}))
		first := telem.NewSeriesV("a sample past the file size cap")
		MustSucceed2(w.Write(ctx, telem.UnaryFrame(key, first), nil))
		taken := telem.NewSeriesV("a sample of the take")
		take := func() cesium.Frame {
			return telem.MultiFrame(
				[]cesium.ChannelKey{idx, key},
				[]telem.Series{telem.NewSeriesSecondsTSV(20), taken},
			)
		}
		short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		MustSucceed2(w.Write(short, take(), nil))
		Expect(MustSucceed2(w.Commit(short, nil))).To(Equal(20*telem.SecondTS + 1))
		Expect(w.Sync(short)).To(SatisfyAll(
			MatchError(context.DeadlineExceeded),
			MatchError(ContainSubstring("clock %d has not made the stamps", idx)),
		))
		Expect(clock.Close(ctx)).To(Succeed())
		Expect(w.Sync(ctx)).To(Succeed())
		Expect(w.Close(ctx)).To(Succeed())
		Expect(reports).ToNot(Receive())
		stored := func(key cesium.ChannelKey) []byte {
			var b []byte
			for _, s := range read(ctx, key) {
				b = append(b, s.Data...)
			}
			return b
		}
		Expect(stored(key)).To(Equal(append(first.Data, taken.Data...)))
		Expect(stored(idx)).To(Equal(telem.NewSeriesSecondsTSV(10, 20).Data))
	})

	It("Should store no held sample at the Close of a broken writer", func(
		ctx SpecContext,
	) {
		writeClock(ctx, 10, 11)
		w := openData(ctx, 10*telem.SecondTS)
		MustSucceed2(w.Write(ctx, values(1, 2, 3), nil))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(11*telem.SecondTS + 1))
		broken := MatchError(validate.ErrValidation)
		Expect(w.Write(
			ctx,
			telem.UnaryFrame(data, telem.NewSeriesV[float64](4)),
			nil,
		)).Error().To(broken)
		writeClock(ctx, 12)
		Expect(w.Close(ctx)).To(broken)
		Expect(reports).ToNot(Receive())
		Expect(read(ctx, data)).To(ConsistOf(MatchSeriesDataV[int64](1, 2)))
	})

	It(
		"Should end, when Run stops, a sync that waits for the stamps of its clock",
		func(
			ctx SpecContext,
		) {
			clock := openClock(ctx)
			w := openData(ctx, 10*telem.SecondTS)
			MustSucceed2(w.Write(ctx, values(1, 2), nil))
			MustSucceed2(w.Commit(ctx, nil))
			synced := make(chan error, 1)
			go func() { synced <- w.Sync(ctx) }()
			Consistently(synced).WithTimeout(50 * time.Millisecond).ShouldNot(Receive())
			stop()
			Eventually(synced).Should(Receive(SatisfyAll(
				MatchError(cesium.ErrDBClosed),
				MatchError(ContainSubstring(fmt.Sprintf(
					"clock %d has not made the stamps from %d to %d durable",
					idx,
					10*telem.SecondTS,
					11*telem.SecondTS,
				))),
			)))
			Expect(w.Close(ctx)).To(MatchError(cesium.ErrDBClosed))
			Expect(clock.Close(ctx)).To(MatchError(cesium.ErrDBClosed))
			Expect(db.Close(ctx)).To(Succeed())
			open(ctx)
			Expect(read(ctx, data)).To(BeEmpty())
		},
	)

	It("Should keep no stretch of its clock at the close of a writer of data", func(
		ctx SpecContext,
	) {
		writeClock(ctx, 10, 11, 12)
		number := read(ctx, idx)[0].Alignment.DomainIndex()
		w := openData(ctx, 10*telem.SecondTS)
		MustSucceed2(w.Write(ctx, values(1, 2, 3), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		writeClock(ctx, 13, 14)
		for _, s := range read(ctx, idx) {
			Expect(s.Alignment.DomainIndex()).To(Equal(number),
				"the clock goes on with the stretch that its own writer kept")
		}
	})

	It("Should keep the last commit end of an unstored writer whose stamps a delete "+
		"took", func(ctx SpecContext) {
		writeClock(ctx, 10, 11, 12, 13)
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Clock:    idx,
			Channels: []cesium.ChannelKey{data},
			Start:    11 * telem.SecondTS,
			Unstored: true,
		}))
		MustSucceed2(w.Write(ctx, values(1, 2), nil))
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{idx},
			nil, telem.TimeRangeMax,
		)).To(Succeed())
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(11 * telem.SecondTS))
		Expect(w.Close(ctx)).To(Succeed())
	})

	It("Should stream samples with no stored stamp at rising alignments past 2^32 "+
		"samples", func(ctx SpecContext) {
		bytes := GenerateChannelKey()
		chs = append(chs, testutil.Channel{
			Key: bytes, Index: idx, DataType: telem.Uint8T,
		})
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Clock:    idx,
			Channels: []cesium.ChannelKey{bytes},
			Start:    10 * telem.SecondTS,
			Unstored: true,
		}))
		const samples = 1 << 24
		fr := telem.UnaryFrame(bytes, telem.NewSeries(make([]uint8, samples)))
		var last telem.Alignment
		for i := range 1<<32/samples + 1 {
			written, _ := MustSucceed2(w.Write(ctx, fr, nil))
			a := written.Get(bytes).Series[0].Alignment
			Expect(a.SampleIndex()).To(BeNumerically("<=", math.MaxUint32-(samples-1)))
			if i > 0 {
				Expect(a).To(BeNumerically(">", last))
			}
			last = a.AddSamples(samples - 1)
		}
		Expect(w.Close(ctx)).To(Succeed())
	})

	Describe("The switch to the clock", func() {
		// stamped is a frame of the clock at seconds and of data with v.
		stamped := func(seconds []telem.TimeStamp, v ...int64) cesium.Frame {
			return telem.MultiFrame(
				[]cesium.ChannelKey{idx, data},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(seconds...),
					telem.NewSeriesV(v...),
				},
			)
		}
		openHeld := func(
			ctx context.Context,
			holder string,
			bounded bool,
			channels ...cesium.ChannelKey,
		) *cesium.Writer {
			GinkgoHelper()
			return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
				Clock:    idx,
				Channels: channels,
				Start:    10 * telem.SecondTS,
				Holder:   holder,
				Bounded:  bounded,
			}))
		}
		heldBy := func(holder string, tr telem.TimeRange) types.GomegaMatcher {
			return SatisfyAll(matchHeld(idx, tr), MatchError(func(err error) bool {
				h, _ := errors.AsType[cesium.HeldError](err)
				return slices.Contains(h.Holders, any(holder))
			}, "held by "+holder))
		}
		fromSecond := func(second telem.TimeStamp) telem.TimeRange {
			return telem.TimeRange{
				Start: second * telem.SecondTS,
				End:   telem.TimeStampMax,
			}
		}

		It("Should write the clock from the first write that holds its series, and "+
			"need it in each later write", func(ctx SpecContext) {
			writeClock(ctx, 10, 11)
			w := openData(ctx, 10*telem.SecondTS)
			MustSucceed2(w.Write(ctx, values(1, 2), nil))
			written, skipped := MustSucceed2(
				w.Write(ctx, stamped([]telem.TimeStamp{20, 21}, 3, 4), nil),
			)
			Expect(skipped).To(BeFalse())
			Expect(written.Get(data).Series[0].TimeRange).
				To(Equal((20 * telem.SecondTS).Range(21*telem.SecondTS + 1)))
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(21*telem.SecondTS + 1))
			Expect(w.Sync(ctx)).To(Succeed())
			missing := SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("received no timestamps")),
			)
			Expect(w.Write(ctx, values(5), nil)).Error().To(missing)
			Expect(w.Close(ctx)).To(missing)
			Expect(read(ctx, data)).To(ConsistOf(
				MatchSeriesDataV[int64](1, 2),
				MatchSeriesDataV[int64](3, 4),
			))
			Expect(read(ctx, idx)).To(ConsistOf(
				MatchSeriesDataV(10*telem.SecondTS, 11*telem.SecondTS),
				MatchSeriesDataV(20*telem.SecondTS, 21*telem.SecondTS),
			))
		})

		It("Should switch an unstored writer, which stores nothing", func(
			ctx SpecContext,
		) {
			writeClock(ctx, 10, 11)
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
				Clock:    idx,
				Channels: []cesium.ChannelKey{data},
				Start:    10 * telem.SecondTS,
				Unstored: true,
			}))
			MustSucceed2(w.Write(ctx, values(1, 2), nil))
			written, _ := MustSucceed2(
				w.Write(ctx, stamped([]telem.TimeStamp{20, 21}, 3, 4), nil),
			)
			Expect(written.Get(data).Series[0].TimeRange).
				To(Equal((20 * telem.SecondTS).Range(21*telem.SecondTS + 1)))
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(21*telem.SecondTS + 1))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(read(ctx, data)).To(BeEmpty())
			Expect(read(ctx, idx)).To(ConsistOf(
				MatchSeriesDataV(10*telem.SecondTS, 11*telem.SecondTS),
			))
		})

		It("Should refuse a first stamp inside the stored stamps, and keep the data "+
			"written before it", func(ctx SpecContext) {
			writeClock(ctx, 10, 11, 12)
			w := openData(ctx, 10*telem.SecondTS)
			MustSucceed2(w.Write(ctx, values(1), nil))
			conflict := SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(fmt.Sprintf(
					"writer of key %d starts at %d, inside its stored data from "+
						"%d to %d",
					idx,
					11*telem.SecondTS,
					10*telem.SecondTS,
					12*telem.SecondTS,
				))),
			)
			Expect(w.Write(ctx, stamped([]telem.TimeStamp{11, 12, 13}, 2, 3, 4), nil)).
				Error().To(conflict)
			Expect(w.Close(ctx)).To(conflict)
			Expect(read(ctx, data)).To(ConsistOf(MatchSeriesDataV[int64](1)))
		})

		It("Should commit the data written before a stamped write whose data skip "+
			"holds, take the clock, and leave the held data out", func(ctx SpecContext) {
			writeClock(ctx, 10, 11)
			w := openData(ctx, 10*telem.SecondTS)
			MustSucceed2(w.Write(ctx, values(1, 2), nil))
			skipData := func(k cesium.ChannelKey) bool { return k == data }
			written, skipped := MustSucceed2(
				w.Write(ctx, stamped([]telem.TimeStamp{20}, 3), skipData),
			)
			Expect(skipped).To(BeTrue())
			Expect(written.Get(idx).Series).To(HaveLen(1))
			Expect(written.Get(data).Series).To(BeEmpty())
			Expect(read(ctx, data)).To(ConsistOf(MatchSeriesDataV[int64](1, 2)))
			MustSucceed2(w.Write(ctx, stamped([]telem.TimeStamp{21}, 4), nil))
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(21*telem.SecondTS + 1))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(read(ctx, data)).To(ConsistOf(
				MatchSeriesDataV[int64](1, 2),
				MatchSeriesDataV[int64](4),
			))
			Expect(read(ctx, idx)).To(ConsistOf(
				MatchSeriesDataV(10*telem.SecondTS, 11*telem.SecondTS),
				MatchSeriesDataV(20*telem.SecondTS, 21*telem.SecondTS),
			))
		})

		It("Should skip every series of a write whose clock skip holds, and stay a "+
			"writer of data", func(ctx SpecContext) {
			writeClock(ctx, 10, 11, 12)
			w := openData(ctx, 10*telem.SecondTS)
			MustSucceed2(w.Write(ctx, values(1, 2), nil))
			skipClock := func(k cesium.ChannelKey) bool { return k == idx }
			written, skipped := MustSucceed2(
				w.Write(ctx, stamped([]telem.TimeStamp{20}, 3), skipClock),
			)
			Expect(skipped).To(BeTrue())
			Expect(written.Get(idx).Series).To(BeEmpty())
			Expect(written.Get(data).Series).To(BeEmpty())
			MustSucceed2(w.Write(ctx, values(3), nil))
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(12*telem.SecondTS + 1))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(read(ctx, data)).To(ConsistOf(MatchSeriesDataV[int64](1, 2, 3)))
			Expect(read(ctx, idx)).To(ConsistOf(
				MatchSeriesDataV(
					10*telem.SecondTS,
					11*telem.SecondTS,
					12*telem.SecondTS,
				),
			))
		})

		It("Should commit nothing and stay a writer of data at a write whose series "+
			"of the clock is empty", func(ctx SpecContext) {
			writeClock(ctx, 10, 11, 12)
			w := openData(ctx, 10*telem.SecondTS)
			MustSucceed2(w.Write(ctx, values(1, 2), nil))
			_, skipped := MustSucceed2(w.Write(ctx, stamped(nil), nil))
			Expect(skipped).To(BeFalse())
			Expect(read(ctx, data)).To(BeEmpty())
			MustSucceed2(w.Write(ctx, values(3), nil))
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(12*telem.SecondTS + 1))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(read(ctx, data)).To(ConsistOf(MatchSeriesDataV[int64](1, 2, 3)))
		})

		It("Should take the free claim of the clock, which refuses a writer of the "+
			"clock that opens after it", func(ctx SpecContext) {
			writeClock(ctx, 10, 11)
			w := openHeld(ctx, "switched writer", false, data)
			MustSucceed2(w.Write(ctx, stamped([]telem.TimeStamp{20, 21}, 1, 2), nil))
			Expect(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
				Clock:    idx,
				Channels: []cesium.ChannelKey{idx},
				Start:    30 * telem.SecondTS,
			})).Error().To(heldBy("switched writer", fromSecond(30)))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
		})

		It("Should refuse the stamped write with the HeldError of the clock's holder, "+
			"and take the clock once the holder closed", func(ctx SpecContext) {
			clock := openHeld(ctx, "clock writer", false, idx)
			MustSucceed2(clock.Write(ctx, telem.UnaryFrame(
				idx,
				telem.NewSeriesSecondsTSV(10, 11),
			), nil))
			MustSucceed2(clock.Commit(ctx, nil))
			Expect(clock.Sync(ctx)).To(Succeed())
			w := openData(ctx, 10*telem.SecondTS)
			MustSucceed2(w.Write(ctx, values(1, 2), nil))
			held := heldBy("clock writer", fromSecond(20))
			for range 2 {
				Expect(w.Write(ctx, stamped([]telem.TimeStamp{20}, 3), nil)).
					Error().To(held)
			}
			Expect(clock.Close(ctx)).To(Succeed())
			tr := (10 * telem.SecondTS).Range(11 * telem.SecondTS)
			Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{idx}, nil, tr)).
				To(matchHeld(idx, tr))
			MustSucceed2(w.Write(ctx, stamped([]telem.TimeStamp{20}, 3), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(read(ctx, data)).To(HaveExactElements(
				MatchSeriesDataV[int64](1, 2),
				MatchSeriesDataV[int64](3),
			))
			Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{data, idx}, nil, tr)).
				To(Succeed())
		})

		// pinOnly is the time between the stored stamps and the switch, which only the
		// pin of the clock reaches.
		pinOnly := (15 * telem.SecondTS).Range(16 * telem.SecondTS)
		pinned := func() types.GomegaMatcher {
			return SatisfyAll(
				matchHeld(idx, pinOnly),
				MatchError(ContainSubstring("reaches the claim of another writer")),
			)
		}

		It("Should keep the pin over the commits before the switch until a sync makes "+
			"them durable", func(ctx SpecContext) {
			writeClock(ctx, 10, 11, 12)
			w := openData(ctx, 10*telem.SecondTS)
			MustSucceed2(w.Write(ctx, values(1, 2, 3), nil))
			MustSucceed2(w.Write(ctx, stamped([]telem.TimeStamp{20}, 4), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{idx}, nil, pinOnly)).
				To(pinned())
			Expect(w.Sync(ctx)).To(Succeed())
			Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{idx}, nil, pinOnly)).
				To(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
		})

		It("Should release the pin at the switch when a sync made the commits before "+
			"it durable", func(ctx SpecContext) {
			writeClock(ctx, 10, 11, 12)
			w := openData(ctx, 10*telem.SecondTS)
			MustSucceed2(w.Write(ctx, values(1, 2, 3), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Sync(ctx)).To(Succeed())
			Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{idx}, nil, pinOnly)).
				To(pinned())
			MustSucceed2(w.Write(ctx, stamped([]telem.TimeStamp{20}, 4), nil))
			Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{idx}, nil, pinOnly)).
				To(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
		})

		It("Should free the data before the switch for a delete after a sync and a "+
			"handoff", func(ctx SpecContext) {
			writeClock(ctx, 10, 11, 12)
			w := openData(ctx, 10*telem.SecondTS)
			MustSucceed2(w.Write(ctx, values(1, 2, 3), nil))
			MustSucceed2(w.Write(ctx, stamped([]telem.TimeStamp{20}, 4), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Sync(ctx)).To(Succeed())
			next := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:      testutil.Types(chs...),
				Clock:      idx,
				Channels:   []cesium.ChannelKey{idx, data},
				Start:      30 * telem.SecondTS,
				Holder:     "next",
				Inheriting: true,
			}))
			Expect(db.Handoff(ctx, idx, w, next)).To(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
			tr := (10 * telem.SecondTS).Range(13 * telem.SecondTS)
			Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{data, idx}, nil, tr)).
				To(Succeed())
			Expect(read(ctx, data)).To(ConsistOf(MatchSeriesDataV[int64](4)))
			Expect(next.Close(ctx)).To(Succeed())
		})

		It("Should release at Close a pin that no sync released", func(
			ctx SpecContext,
		) {
			clock := openHeld(ctx, "clock writer", true, idx)
			MustSucceed2(clock.Write(ctx, telem.UnaryFrame(
				idx,
				telem.NewSeriesSecondsTSV(10, 11),
			), nil))
			MustSucceed2(clock.Commit(ctx, nil))
			w := openData(ctx, 10*telem.SecondTS)
			MustSucceed2(w.Write(ctx, values(1, 2), nil))
			MustSucceed2(w.Write(ctx, stamped([]telem.TimeStamp{20}, 3), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(MatchError(ContainSubstring(fmt.Sprintf(
				"clock %d has not made the stamps from %d to %d durable",
				idx,
				10*telem.SecondTS,
				11*telem.SecondTS,
			))))
			Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{idx}, nil, pinOnly)).
				To(Succeed())
			Expect(clock.Close(ctx)).To(Succeed())
		})

		It("Should keep the pin after a sync that fails, and release it at Close", func(
			ctx SpecContext,
		) {
			writeClock(ctx, 10, 11, 12)
			w := openData(ctx, 10*telem.SecondTS)
			MustSucceed2(w.Write(ctx, values(1, 2, 3), nil))
			MustSucceed2(w.Write(ctx, stamped([]telem.TimeStamp{20}, 4), nil))
			MustSucceed2(w.Commit(ctx, nil))
			faults.segmentSyncs.Store(true)
			Expect(w.Sync(ctx)).To(MatchError(errSyncFault))
			faults.segmentSyncs.Store(false)
			Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{idx}, nil, pinOnly)).
				To(pinned())
			Expect(w.Close(ctx)).To(MatchError(errSyncFault))
			Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{idx}, nil, pinOnly)).
				To(Succeed())
		})

		It("Should wait at a sync for the stamps of the commits before the switch",
			func(ctx SpecContext) {
				clock := openHeld(ctx, "clock writer", true, idx)
				MustSucceed2(clock.Write(ctx, telem.UnaryFrame(
					idx,
					telem.NewSeriesSecondsTSV(10, 11),
				), nil))
				MustSucceed2(clock.Commit(ctx, nil))
				w := openData(ctx, 10*telem.SecondTS)
				MustSucceed2(w.Write(ctx, values(1, 2), nil))
				MustSucceed2(w.Write(ctx, stamped([]telem.TimeStamp{20}, 3), nil))
				MustSucceed2(w.Commit(ctx, nil))
				short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
				defer cancel()
				Expect(w.Sync(short)).To(SatisfyAll(
					MatchError(context.DeadlineExceeded),
					MatchError(ContainSubstring(fmt.Sprintf(
						"clock %d has not made the stamps from %d to %d durable",
						idx,
						10*telem.SecondTS,
						11*telem.SecondTS,
					))),
				))
				Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{idx}, nil, pinOnly)).
					To(pinned())
				Expect(clock.Sync(ctx)).To(Succeed())
				Expect(w.Sync(ctx)).To(Succeed())
				Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{idx}, nil, pinOnly)).
					To(Succeed())
				Expect(w.Close(ctx)).To(Succeed())
				Expect(clock.Close(ctx)).To(Succeed())
				Expect(read(ctx, data)).To(ConsistOf(
					MatchSeriesDataV[int64](1, 2),
					MatchSeriesDataV[int64](3),
				))
			})

		It("Should go on with the stretch that the clock kept", func(ctx SpecContext) {
			writeClock(ctx, 10, 11, 12)
			kept := read(ctx, idx)[0].Alignment
			w := openData(ctx, 10*telem.SecondTS)
			MustSucceed2(w.Write(ctx, values(1, 2, 3), nil))
			written, _ := MustSucceed2(
				w.Write(ctx, stamped([]telem.TimeStamp{13}, 4), nil),
			)
			Expect(written.Get(idx).Series[0].Alignment).To(Equal(kept.AddSamples(3)))
			Expect(written.Get(data).Series[0].Alignment).To(Equal(kept.AddSamples(3)))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			for _, s := range read(ctx, idx) {
				Expect(s.Alignment.DomainIndex()).To(Equal(kept.DomainIndex()))
			}
		})
	})
})

var _ = Describe("A switch to the clock while skip holds a channel of data", func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, func() {
			var (
				db        *cesium.DB
				idx, a, b cesium.ChannelKey
				chs       []testutil.Channel
				// reports receives the errors that db hands to its error handler.
				reports chan error
			)
			BeforeEach(func() {
				DeferCleanup(func() { db, reports = nil, nil })
			})
			BeforeEach(func() { DeferCleanup(func() { db = nil }) })
			BeforeEach(func(ctx SpecContext) {
				reports = make(chan error, 64)
				db = mustOpenDBOnFS(
					ctx,
					openFS(),
					cesium.WithErrorHandler(func(err error) { reports <- err }),
				)
				idx = GenerateChannelKey()
				a, b = GenerateChannelKey(), GenerateChannelKey()
				chs = []testutil.Channel{
					{Key: idx, IsIndex: true, DataType: telem.TimestampT},
					{Key: a, Index: idx, DataType: telem.Int64T},
					{Key: b, Index: idx, DataType: telem.Int64T},
				}
				clock := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Types:    testutil.Types(chs...),
					Clock:    idx,
					Channels: []cesium.ChannelKey{idx},
					Start:    10 * telem.SecondTS,
				}))
				MustSucceed2(clock.Write(ctx, telem.UnaryFrame(
					idx,
					telem.NewSeriesSecondsTSV(10, 11),
				), nil))
				MustSucceed2(clock.Commit(ctx, nil))
				Expect(clock.Close(ctx)).To(Succeed())
			})
			openData := func(ctx context.Context, unstored bool) *cesium.Writer {
				GinkgoHelper()
				return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Types:    testutil.Types(chs...),
					Clock:    idx,
					Channels: []cesium.ChannelKey{a, b},
					Start:    10 * telem.SecondTS,
					Unstored: unstored,
				}))
			}
			// frame is a frame of a with av, of b with bv, and of the clock at seconds
			// when seconds is not nil.
			frame := func(seconds []telem.TimeStamp, av, bv []int64) cesium.Frame {
				fr := telem.MultiFrame(
					[]cesium.ChannelKey{a, b},
					[]telem.Series{telem.NewSeriesV(av...), telem.NewSeriesV(bv...)},
				)
				if seconds != nil {
					fr = fr.Append(idx, telem.NewSeriesSecondsTSV(seconds...))
				}
				return fr
			}
			skipB := func(k cesium.ChannelKey) bool { return k == b }
			read := func(ctx context.Context, key cesium.ChannelKey) []telem.Series {
				GinkgoHelper()
				fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key))
				return fr.Get(key).Series
			}

			It("Should commit the samples that every channel wrote before, and take "+
				"the clock at each stamped write", func(ctx SpecContext) {
				w := openData(ctx, false)
				MustSucceed2(
					w.Write(ctx, frame(nil, []int64{1, 2}, []int64{5, 6}), nil),
				)
				MustSucceed2(w.Write(
					ctx,
					frame([]telem.TimeStamp{20, 21}, []int64{3, 4}, []int64{7, 8}),
					skipB,
				))
				MustSucceed2(w.Write(
					ctx,
					frame([]telem.TimeStamp{22}, []int64{9}, []int64{10}),
					skipB,
				))
				Expect(MustSucceed2(w.Commit(ctx, skipB))).
					To(Equal(22*telem.SecondTS + 1))
				Expect(w.Close(ctx)).To(Succeed())
				Expect(read(ctx, idx)).To(ConsistOf(
					MatchSeriesDataV(10*telem.SecondTS, 11*telem.SecondTS),
					MatchSeriesDataV(
						20*telem.SecondTS,
						21*telem.SecondTS,
						22*telem.SecondTS,
					),
				))
				Expect(read(ctx, a)).To(ConsistOf(
					MatchSeriesDataV[int64](1, 2),
					MatchSeriesDataV[int64](3, 4, 9),
				))
				Expect(read(ctx, b)).To(ConsistOf(MatchSeriesDataV[int64](5, 6)))
			})

			It("Should commit the samples of a held channel once when its control "+
				"returns before Close", func(ctx SpecContext) {
				w := openData(ctx, false)
				MustSucceed2(
					w.Write(ctx, frame(nil, []int64{1, 2}, []int64{5, 6}), nil),
				)
				MustSucceed2(w.Write(
					ctx,
					frame([]telem.TimeStamp{20, 21}, []int64{3, 4}, []int64{7, 8}),
					skipB,
				))
				Expect(MustSucceed2(w.Commit(ctx, nil))).
					To(Equal(21*telem.SecondTS + 1))
				MustSucceed2(w.Write(
					ctx,
					frame([]telem.TimeStamp{22}, []int64{9}, []int64{10}),
					nil,
				))
				Expect(MustSucceed2(w.Commit(ctx, nil))).
					To(Equal(22*telem.SecondTS + 1))
				Expect(w.Close(ctx)).To(Succeed())
				Expect(read(ctx, idx)).To(ConsistOf(
					MatchSeriesDataV(10*telem.SecondTS, 11*telem.SecondTS),
					MatchSeriesDataV(
						20*telem.SecondTS,
						21*telem.SecondTS,
						22*telem.SecondTS,
					),
				))
				Expect(read(ctx, a)).To(ConsistOf(
					MatchSeriesDataV[int64](1, 2),
					MatchSeriesDataV[int64](3, 4, 9),
				))
				Expect(read(ctx, b)).To(ConsistOf(
					MatchSeriesDataV[int64](5, 6),
					MatchSeriesDataV[int64](10),
				))
			})

			DescribeTable("Should store the stamped samples at the take, and drop the "+
				"rest with one report", func(ctx SpecContext, held bool) {
				var skip func(cesium.ChannelKey) bool
				bSeries := []types.GomegaMatcher{
					MatchSeriesDataV[int64](5, 6),
					MatchSeriesDataV[int64](8),
				}
				if held {
					skip, bSeries = skipB, bSeries[:1]
				}
				w := openData(ctx, false)
				MustSucceed2(w.Write(
					ctx,
					frame(nil, []int64{1, 2, 3}, []int64{5, 6, 7}),
					nil,
				))
				written, skipped := MustSucceed2(w.Write(
					ctx,
					frame([]telem.TimeStamp{20}, []int64{4}, []int64{8}),
					skip,
				))
				Expect(skipped).To(Equal(held))
				Expect(written.Get(idx).Series).To(HaveLen(1))
				Expect(reports).ToNot(Receive())
				Expect(MustSucceed2(w.Commit(ctx, nil))).
					To(Equal(20*telem.SecondTS + 1))
				Expect(w.Close(ctx)).To(SatisfyAll(
					MatchError(cesium.ErrSamplesDropped),
					MatchError(ContainSubstring(
						"channel <%d>: count 1: dropped samples with no timestamps "+
							"from channel <%d>: write and commit its samples before "+
							"this writer writes it",
						a,
						idx,
					)),
					MatchError(ContainSubstring("channel <%d>: count 1:", b)),
				))
				Expect(read(ctx, a)).To(ConsistOf(
					MatchSeriesDataV[int64](1, 2),
					MatchSeriesDataV[int64](4),
				))
				Expect(read(ctx, b)).To(ConsistOf(bSeries))
				Expect(read(ctx, idx)).To(ConsistOf(
					MatchSeriesDataV(10*telem.SecondTS, 11*telem.SecondTS),
					MatchSeriesDataV(20*telem.SecondTS),
				))
			},
				Entry("with no channel held", false),
				Entry("with skip holding a channel of data", true),
			)

			DescribeTable("Should take the clock after samples past the stored stamps "+
				"in an unstored writer, which drops them", func(
				ctx SpecContext,
				held bool,
			) {
				var skip func(cesium.ChannelKey) bool
				bSeries := 1
				if held {
					skip, bSeries = skipB, 0
				}
				w := openData(ctx, true)
				MustSucceed2(w.Write(
					ctx,
					frame(nil, []int64{1, 2, 3}, []int64{5, 6, 7}),
					nil,
				))
				written, skipped := MustSucceed2(w.Write(
					ctx,
					frame([]telem.TimeStamp{20}, []int64{4}, []int64{8}),
					skip,
				))
				Expect(skipped).To(Equal(held))
				Expect(written.Get(idx).Series).To(HaveLen(1))
				Expect(written.Get(a).Series).To(HaveLen(1))
				Expect(written.Get(b).Series).To(HaveLen(bSeries))
				Expect(MustSucceed2(w.Commit(ctx, nil))).
					To(Equal(20*telem.SecondTS + 1))
				Expect(w.Close(ctx)).To(Succeed())
				Expect(read(ctx, a)).To(BeEmpty())
				Expect(read(ctx, b)).To(BeEmpty())
			},
				Entry("with no channel held", false),
				Entry("with skip holding a channel of data", true),
			)

			It("Should return no error and a frame that holds the clock when the "+
				"writer takes its clock", func(ctx SpecContext) {
				w := openData(ctx, false)
				MustSucceed2(
					w.Write(ctx, frame(nil, []int64{1, 2}, []int64{5, 6}), nil),
				)
				written, skipped := MustSucceed2(w.Write(
					ctx,
					frame([]telem.TimeStamp{20, 21}, []int64{3, 4}, []int64{7, 8}),
					skipB,
				))
				Expect(skipped).To(BeTrue())
				Expect(written.Get(idx).Series).To(ConsistOf(
					MatchSeriesDataV(20*telem.SecondTS, 21*telem.SecondTS),
				))
				Expect(
					written.Get(a).Series,
				).To(ConsistOf(MatchSeriesDataV[int64](3, 4)))
				Expect(written.Get(b).Series).To(BeEmpty())
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
			})

			It("Should return true and a frame with no series of the writer when skip "+
				"holds the clock, and take the clock once skip holds only data", func(
				ctx SpecContext,
			) {
				w := openData(ctx, false)
				MustSucceed2(
					w.Write(ctx, frame(nil, []int64{1, 2}, []int64{5, 6}), nil),
				)
				skipClock := func(k cesium.ChannelKey) bool { return k == idx || k == b }
				written, skipped := MustSucceed2(w.Write(
					ctx,
					frame([]telem.TimeStamp{20}, []int64{3}, []int64{7}),
					skipClock,
				))
				Expect(skipped).To(BeTrue())
				Expect(written.Get(idx).Series).To(BeEmpty())
				Expect(written.Get(a).Series).To(BeEmpty())
				Expect(written.Get(b).Series).To(BeEmpty())
				Expect(read(ctx, a)).To(BeEmpty())
				MustSucceed2(w.Write(
					ctx,
					frame([]telem.TimeStamp{20}, []int64{3}, []int64{7}),
					skipB,
				))
				MustSucceed2(w.Commit(ctx, skipB))
				Expect(w.Close(ctx)).To(Succeed())
				Expect(read(ctx, idx)).To(ConsistOf(
					MatchSeriesDataV(10*telem.SecondTS, 11*telem.SecondTS),
					MatchSeriesDataV(20*telem.SecondTS),
				))
				Expect(read(ctx, a)).To(ConsistOf(
					MatchSeriesDataV[int64](1, 2),
					MatchSeriesDataV[int64](3),
				))
				Expect(read(ctx, b)).To(ConsistOf(MatchSeriesDataV[int64](5, 6)))
			})
		})
	}
})

var _ = Describe("An unstored writer of data against stored stamps", func() {
	var (
		db        *cesium.DB
		idx, data cesium.ChannelKey
		chs       []testutil.Channel
	)
	BeforeEach(func() { DeferCleanup(func() { db = nil }) })
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenDBOnFS(ctx, xfs.NewMem())
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		chs = withIndex(idx, data, telem.Int64T)
	})
	openData := func(ctx context.Context, start telem.TimeStamp) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Clock:    idx,
			Channels: []cesium.ChannelKey{data},
			Start:    start,
			Unstored: true,
		}))
	}
	values := func(v ...int64) cesium.Frame {
		return telem.UnaryFrame(data, telem.NewSeriesV(v...))
	}

	It("Should commit at the stamp of its last sample when the clock holds it", func(
		ctx SpecContext,
	) {
		clock := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx},
			Start:    10 * telem.SecondTS,
		}))
		MustSucceed2(clock.Write(ctx, telem.UnaryFrame(
			idx,
			telem.NewSeriesSecondsTSV(10, 11, 12, 13),
		), nil))
		MustSucceed2(clock.Commit(ctx, nil))
		Expect(clock.Close(ctx)).To(Succeed())
		w := openData(ctx, 11*telem.SecondTS)
		MustSucceed2(w.Write(ctx, values(1, 2), nil))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(12*telem.SecondTS + 1))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Count()).
			To(BeZero())
	})

	It("Should commit at its start when the clock holds no stamps", func(
		ctx SpecContext,
	) {
		w := openData(ctx, 10*telem.SecondTS)
		for range 2 {
			written, _ := MustSucceed2(w.Write(ctx, values(1, 2, 3), nil))
			Expect(written.Get(data).Series).To(HaveLen(1))
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(10 * telem.SecondTS))
		}
		Expect(w.Close(ctx)).To(Succeed())
		Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Count()).
			To(BeZero())
	})
})

var _ = Describe("A Sync of a writer of data against an idle clock", func() {
	const channels = 200
	var (
		db *cesium.DB
		// src is a channel beside idx, whose stamps time the writers of openData.
		idx, src cesium.ChannelKey
		data     []cesium.ChannelKey
		chs      []testutil.Channel
		clock    *cesium.Writer
	)
	BeforeEach(func() { DeferCleanup(func() { db, clock = nil, nil }) })
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenDBOnFS(
			ctx,
			xfs.NewMem(),
			cesium.WithLogDeleteReserve(64<<10),
			cesium.WithClockKeys((&clockLease{}).take),
		)
		idx, src = GenerateChannelKey(), GenerateChannelKey()
		db.SetRecordedClocks([]cesium.ChannelKey{idx})
		chs = make([]testutil.Channel, 0, channels+2)
		chs = append(chs, withIndex(idx, src, telem.Int64T)...)
		data = make([]cesium.ChannelKey, channels)
		for i := range data {
			data[i] = GenerateChannelKey()
			chs = append(chs, testutil.Channel{
				Key:      data[i],
				Index:    idx,
				DataType: telem.Int64T,
			})
		}
		// A bounded writer, so that a writer of data can take the clock beside it.
		clock = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx, src},
			Start:    telem.SecondTS,
			Bounded:  true,
		}))
		stamps := make([]telem.TimeStamp, 2000)
		for i := range stamps {
			stamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
		}
		MustSucceed2(clock.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{idx, src},
			[]telem.Series{
				telem.NewSeries(stamps),
				telem.NewSeries(make([]int64, 2000)),
			},
		), nil))
		MustSucceed2(clock.Commit(ctx, nil))
	})
	openData := func(
		ctx context.Context,
		syncClock func(context.Context) error,
	) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:  testutil.Types(chs...),
			Groups: []cesium.Group{{TimeOf: src, Keys: data, SyncClock: syncClock}},
			Start:  telem.SecondTS,
		}))
	}
	// commitOne writes one sample to each channel of data through w and commits it,
	// with a context that ends after five seconds.
	commitOne := func(ctx context.Context, w *cesium.Writer, v int64) error {
		GinkgoHelper()
		series := make([]telem.Series, channels)
		for i := range series {
			series[i] = telem.NewSeriesV(v)
		}
		MustSucceed2(w.Write(ctx, telem.MultiFrame(data, series), nil))
		cCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		_, _, err := w.Commit(cCtx, nil)
		return err
	}
	// syncWithin syncs w with a context that ends after five seconds.
	syncWithin := func(ctx context.Context, w *cesium.Writer) error {
		sCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		return w.Sync(sCtx)
	}

	Describe("beside another group", func() {
		var data2 cesium.ChannelKey
		BeforeEach(func(ctx SpecContext) {
			data2 = GenerateChannelKey()
			chs = append(chs, testutil.Channel{Key: data2, DataType: telem.Int64T})
		})
		// frame holds the sample v of each channel of data and of data2, and more.
		frame := func(v int64, more ...telem.Frame[cesium.ChannelKey]) cesium.Frame {
			keys := append(slices.Clone(data), data2)
			series := make([]telem.Series, len(keys))
			for i := range series {
				series[i] = telem.NewSeriesV(v)
			}
			fr := telem.MultiFrame(keys, series)
			for _, m := range more {
				fr = fr.Extend(m)
			}
			return fr
		}
		// commitUntilWait writes and commits frames of write, and syncs once SyncDue
		// fires, until a Sync ends in the wait for stamps. It returns the number of
		// commits.
		commitUntilWait := func(
			ctx context.Context,
			w *cesium.Writer,
			write func(i int64) cesium.Frame,
		) int64 {
			GinkgoHelper()
			for i := range int64(1000) {
				MustSucceed2(w.Write(ctx, write(i), nil))
				MustSucceed2(w.Commit(ctx, nil))
				select {
				case <-w.SyncDue():
				default:
					continue
				}
				short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
				err := w.Sync(short)
				cancel()
				if err != nil {
					Expect(err).To(MatchError(context.DeadlineExceeded))
					return i + 1
				}
			}
			Fail("no Sync waited for stamps")
			return 0
		}

		It("Should keep the commits of the groups after one whose wait for stamps "+
			"ended", func(
			ctx SpecContext,
		) {
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types: testutil.Types(chs...),
				Groups: []cesium.Group{
					{TimeOf: src, Keys: data},
					{Keys: []cesium.ChannelKey{data2}},
				},
				Start: telem.SecondTS,
			}))
			picked := w.Clocks()[1]
			commits := commitUntilWait(ctx, w, func(i int64) cesium.Frame {
				return frame(i, telem.UnaryFrame(
					picked,
					telem.NewSeriesSecondsTSV(telem.TimeStamp(i+1)),
				))
			})
			Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, data2)).Get(data2).
				Len()).To(Equal(commits))
			Expect(clock.Sync(ctx)).To(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
			Expect(clock.Close(ctx)).To(Succeed())
		})

		It("Should wait for the stamps of the source of a group after one on a picked "+
			"clock", func(
			ctx SpecContext,
		) {
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types: testutil.Types(chs...),
				Groups: []cesium.Group{
					{Keys: []cesium.ChannelKey{data2}},
					{TimeOf: src, Keys: data},
				},
				Start: telem.SecondTS,
			}))
			picked := w.Clocks()[0]
			commits := commitUntilWait(ctx, w, func(i int64) cesium.Frame {
				return frame(i, telem.UnaryFrame(
					picked,
					telem.NewSeriesSecondsTSV(telem.TimeStamp(i+1)),
				))
			})
			Expect(clock.Sync(ctx)).To(Succeed())
			Expect(w.Sync(ctx)).To(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
			Expect(clock.Close(ctx)).To(Succeed())
			for _, key := range []cesium.ChannelKey{data[0], data2} {
				Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key).
					Len()).To(Equal(commits))
			}
		})
	})

	It(
		"Should take the clock in a Write with no wait for stamps, and wait for them in "+
			"the next Sync",
		func(ctx SpecContext) {
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    testutil.Types(chs...),
				Clock:    idx,
				Channels: data,
				Start:    telem.SecondTS,
			}))
			Expect(commitOne(ctx, w, 1)).To(Succeed())
			series := slices.Repeat(
				[]telem.Series{telem.NewSeriesV[int64](2)},
				channels,
			)
			short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
			defer cancel()
			MustSucceed2(w.Write(short, telem.MultiFrame(data, series).
				Append(idx, telem.NewSeriesSecondsTSV(3000)), nil))
			MustSucceed2(w.Commit(short, nil))
			Expect(w.Sync(short)).To(MatchError(context.DeadlineExceeded))
			Expect(clock.Sync(ctx)).To(Succeed())
			Expect(clock.Close(ctx)).To(Succeed())
			Expect(w.Sync(ctx)).To(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
			Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, data[0])).Get(data[0]).
				Len()).To(Equal(int64(2)))
		},
	)

	DescribeTable(
		"Should commit with no wait for stamps, and keep its commits visible "+
			"and its writer open when the context of a Sync ends in the wait",
		func(
			ctx SpecContext,
			autoCommit bool,
			commit func(ctx context.Context, w *cesium.Writer, fr cesium.Frame),
		) {
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:            testutil.Types(chs...),
				Clock:            idx,
				Channels:         data,
				Start:            telem.SecondTS,
				EnableAutoCommit: new(autoCommit),
			}))
			var commits int64
			for due := false; !due && commits < 1000; commits++ {
				series := make([]telem.Series, channels)
				for i := range series {
					series[i] = telem.NewSeriesV(commits)
				}
				commit(ctx, w, telem.MultiFrame(data, series))
				select {
				case <-w.SyncDue():
					due = true
				default:
				}
			}
			short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
			defer cancel()
			Expect(w.Sync(short)).To(SatisfyAll(
				MatchError(context.DeadlineExceeded),
				MatchError(ContainSubstring("clock %d has not made the stamps", idx)),
			))
			Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, data[0])).Get(data[0]).
				Len()).To(Equal(commits))
			Expect(clock.Sync(ctx)).To(Succeed())
			Expect(w.Sync(ctx)).To(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
			Expect(clock.Close(ctx)).To(Succeed())
		},
		Entry("of Commits", false, func(
			ctx context.Context,
			w *cesium.Writer,
			fr cesium.Frame,
		) {
			GinkgoHelper()
			MustSucceed2(w.Write(ctx, fr, nil))
			MustSucceed2(w.Commit(ctx, nil))
		}),
		Entry("of auto commit Writes", true, func(
			ctx context.Context,
			w *cesium.Writer,
			fr cesium.Frame,
		) {
			GinkgoHelper()
			MustSucceed2(w.Write(ctx, fr, nil))
		}),
		Entry("of EndDomains", false, func(
			ctx context.Context,
			w *cesium.Writer,
			fr cesium.Frame,
		) {
			GinkgoHelper()
			MustSucceed2(w.Write(ctx, fr, nil))
			MustSucceed(w.EndDomain(ctx, nil))
		}),
	)

	It("Should let a Write and a Commit of the writer return while its Sync waits for "+
		"stamps", func(ctx SpecContext) {
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    testutil.Types(chs...),
			Clock:    idx,
			Channels: data,
			Start:    telem.SecondTS,
		}))
		Expect(commitOne(ctx, w, 1)).To(Succeed())
		synced := make(chan error, 1)
		go func() { synced <- w.Sync(ctx) }()
		Consistently(synced).WithTimeout(50 * time.Millisecond).ShouldNot(Receive())
		committed := make(chan error, 1)
		go func() { committed <- commitOne(ctx, w, 2) }()
		Eventually(committed).Should(Receive(Succeed()))
		Expect(synced).ToNot(Receive())
		Expect(clock.Sync(ctx)).To(Succeed())
		Eventually(synced).Should(Receive(Succeed()))
		Expect(w.Sync(ctx)).To(Succeed())
		Expect(w.Close(ctx)).To(Succeed())
		Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, data[0])).Get(data[0]).
			Len()).To(Equal(int64(2)))
		Expect(clock.Close(ctx)).To(Succeed())
	})

	It("Should sync the clock through SyncClock in a Sync after SyncDue", func(
		ctx SpecContext,
	) {
		calls := 0
		w := openData(ctx, func(ctx context.Context) error {
			calls++
			return clock.Sync(ctx)
		})
		for v := range int64(1000) {
			Expect(commitOne(ctx, w, v)).To(Succeed())
			select {
			case <-w.SyncDue():
				Expect(syncWithin(ctx, w)).To(Succeed())
			default:
			}
			if calls > 0 {
				break
			}
		}
		Expect(calls).To(Equal(1))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(clock.Close(ctx)).To(Succeed())
	})

	It("Should call SyncClock in Sync only while the stamps are not durable", func(
		ctx SpecContext,
	) {
		calls := 0
		w := openData(ctx, func(ctx context.Context) error {
			calls++
			return clock.Sync(ctx)
		})
		Expect(commitOne(ctx, w, 1)).To(Succeed())
		Expect(syncWithin(ctx, w)).To(Succeed())
		Expect(calls).To(Equal(1))
		Expect(commitOne(ctx, w, 2)).To(Succeed())
		Expect(clock.Sync(ctx)).To(Succeed())
		Expect(syncWithin(ctx, w)).To(Succeed())
		Expect(calls).To(Equal(1))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(clock.Close(ctx)).To(Succeed())
	})

	DescribeTable("Should keep its commits at Close, and call SyncClock only while "+
		"their stamps are not durable", func(
		ctx SpecContext,
		durable bool,
		calls int,
	) {
		n := 0
		w := openData(ctx, func(ctx context.Context) error {
			n++
			return clock.Sync(ctx)
		})
		Expect(commitOne(ctx, w, 1)).To(Succeed())
		if durable {
			Expect(clock.Sync(ctx)).To(Succeed())
		}
		Expect(w.Close(ctx)).To(Succeed())
		Expect(n).To(Equal(calls))
		Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, data[0])).Get(data[0]).
			Len()).To(Equal(int64(1)))
		Expect(clock.Close(ctx)).To(Succeed())
	},
		Entry("not durable", false, 1),
		Entry("durable", true, 0),
	)

	It("Should take back its commits at Close with an error that keeps the error of a "+
		"failed SyncClock", func(ctx SpecContext) {
		errSync := errors.New("clock sync failed")
		w := openData(ctx, func(context.Context) error {
			return errSync
		})
		Expect(commitOne(ctx, w, 1)).To(Succeed())
		Expect(w.Close(ctx)).To(SatisfyAll(
			MatchError(index.ErrDiscontinuous),
			MatchError(errSync),
			MatchError(ContainSubstring("clock %d has not made the stamps", idx)),
		))
		Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, data[0])).Get(data[0]).
			Len()).To(BeZero())
		Expect(clock.Close(ctx)).To(Succeed())
	})
})
