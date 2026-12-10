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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/index"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Data against stored stamps on the pointer log", func() {
	var (
		fs        xfs.FS
		db        *cesium.DB
		stop      func()
		idx, data cesium.ChannelKey
	)
	open := func(ctx context.Context) {
		GinkgoHelper()
		db = MustOpen(cesium.Open(ctx, "", cesium.WithFS(fs), cesium.WithPointerLog()))
		stop = StartRun(db.Run)
	}
	BeforeEach(func(ctx SpecContext) {
		fs = xfs.NewMem()
		open(ctx)
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key: idx, IsIndex: true, DataType: telem.TimestampT,
			},
			cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
	})
	// writeClock writes one stretch of the clock with stamps at seconds.
	writeClock := func(ctx context.Context, seconds ...telem.TimeStamp) {
		GinkgoHelper()
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx},
			Start:    seconds[0] * telem.SecondTS,
		}))
		MustSucceed2(w.Write(ctx, telem.UnaryFrame(
			idx,
			telem.NewSeriesSecondsTSV(seconds...),
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close()).To(Succeed())
	}
	openData := func(ctx context.Context, start telem.TimeStamp) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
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
		Expect(w.Close()).To(Succeed())
		stored := read(ctx, data)
		Expect(stored).To(HaveLen(1))
		Expect(stored[0]).To(MatchSeriesDataV[int64](1, 2))
		Expect(stored[0].Alignment).To(Equal(streamed.Alignment))
		Expect(stored[0].TimeRange).
			To(Equal((11 * telem.SecondTS).Range(12*telem.SecondTS + 1)))
	})

	It("Should leave the stretch that the clock kept to the next session of the "+
		"clock after a writer of data ends its stretch", func(ctx SpecContext) {
		writeClock(ctx, 10, 11, 12)
		kept := read(ctx, idx)[0].Alignment
		w := openData(ctx, 10*telem.SecondTS)
		MustSucceed2(w.Write(ctx, values(1, 2, 3), nil))
		Expect(w.EndDomain(ctx, nil)).To(BeFalse())
		Expect(w.Close()).To(Succeed())
		clock := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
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
		Expect(clock.Close()).To(Succeed())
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
		Expect(w.Close()).To(Succeed())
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
		Expect(clock.Close()).To(Succeed())
		Expect(w.Close()).To(Succeed())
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
		Expect(w.Close()).To(missing)
		Expect(read(ctx, data)).To(BeEmpty())
	})

	It("Should fail the first Commit that reaches a sample past the last stamp, and "+
		"never store that sample once the clock holds its stamp", func(
		ctx SpecContext,
	) {
		writeClock(ctx, 10, 11)
		w := openData(ctx, 10*telem.SecondTS)
		written, _ := MustSucceed2(w.Write(ctx, values(1, 2, 3), nil))
		streamed := written.Get(data).Series
		Expect(streamed).To(HaveLen(2))
		Expect(streamed[0]).To(MatchSeriesDataV[int64](1, 2))
		Expect(streamed[1]).To(MatchSeriesDataV[int64](3))
		Expect(streamed[1].Alignment.DomainIndex()).
			To(BeNumerically(">=", telem.LeadingDomain))
		writeClock(ctx, 12)
		past := SatisfyAll(
			MatchError(index.ErrDiscontinuous),
			MatchError(ContainSubstring(
				"failed to resolve position 2 in continuous index of length 2",
			)),
		)
		Expect(w.Commit(ctx, nil)).Error().To(past)
		Expect(w.Commit(ctx, nil)).Error().To(past)
		Expect(w.Close()).To(past)
		Expect(read(ctx, data)).To(BeEmpty())
	})

	It("Should drop samples with no stamp at a Close with no Commit", func(
		ctx SpecContext,
	) {
		writeClock(ctx, 10)
		w := openData(ctx, 10*telem.SecondTS)
		MustSucceed2(w.Write(ctx, values(1, 2), nil))
		Expect(w.Close()).To(Succeed())
		Expect(read(ctx, data)).To(BeEmpty())
	})

	It("Should refuse a writer of data with no start", func(ctx SpecContext) {
		Expect(db.OpenWriter(ctx, cesium.WriterConfig{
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
			Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{idx}, tr)).To(SatisfyAll(
				matchHeld(idx, tr),
				MatchError(ContainSubstring("reaches the claim of another writer")),
			))
			Expect(w.Close()).To(Succeed())
			Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{idx}, tr)).To(Succeed())
		})

	It("Should keep the data and its alignment across a reopen", func(
		ctx SpecContext,
	) {
		writeClock(ctx, 10, 11)
		w := openData(ctx, 10*telem.SecondTS)
		written, _ := MustSucceed2(w.Write(ctx, values(1, 2), nil))
		streamed := written.Get(data).Series[0]
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close()).To(Succeed())
		stop()
		Expect(db.Close()).To(Succeed())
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
		Expect(w.Close()).To(Succeed())
		Expect(clock.Close()).To(Succeed())
		Expect(read(ctx, data)).To(ConsistOf(MatchSeriesDataV[int64](1, 2)))
	})

	It("Should take back the data at a close whose stamps are not durable", func(
		ctx SpecContext,
	) {
		clock := openClock(ctx)
		w := openData(ctx, 10*telem.SecondTS)
		MustSucceed2(w.Write(ctx, values(1, 2), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close()).To(SatisfyAll(
			MatchError(index.ErrDiscontinuous),
			MatchError(ContainSubstring(fmt.Sprintf(
				"clock %d has not made the stamps from %d to %d durable",
				idx,
				10*telem.SecondTS,
				11*telem.SecondTS,
			))),
		))
		Expect(read(ctx, data)).To(BeEmpty())
		Expect(clock.Close()).To(Succeed())
	})

	It("Should keep no stretch of its clock at the close of a writer of data", func(
		ctx SpecContext,
	) {
		writeClock(ctx, 10, 11, 12)
		number := read(ctx, idx)[0].Alignment.DomainIndex()
		w := openData(ctx, 10*telem.SecondTS)
		MustSucceed2(w.Write(ctx, values(1, 2, 3), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close()).To(Succeed())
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
			Clock:    idx,
			Channels: []cesium.ChannelKey{data},
			Start:    11 * telem.SecondTS,
			Unstored: true,
		}))
		MustSucceed2(w.Write(ctx, values(1, 2), nil))
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{idx},
			telem.TimeRangeMax,
		)).To(Succeed())
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(11 * telem.SecondTS))
		Expect(w.Close()).To(Succeed())
	})

	It("Should commit an unstored writer at its start when the clock holds no "+
		"stamps", func(ctx SpecContext) {
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Clock:    idx,
			Channels: []cesium.ChannelKey{data},
			Start:    10 * telem.SecondTS,
			Unstored: true,
		}))
		for range 2 {
			written, _ := MustSucceed2(w.Write(ctx, values(1, 2, 3), nil))
			Expect(written.Get(data).Series).To(HaveLen(1))
			Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(10 * telem.SecondTS))
		}
		Expect(w.Close()).To(Succeed())
		Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Count()).
			To(BeZero())
	})

	It("Should stream samples with no stored stamp at rising alignments past 2^32 "+
		"samples", func(ctx SpecContext) {
		bytes := GenerateChannelKey()
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key: bytes, Index: idx, DataType: telem.Uint8T,
		})).To(Succeed())
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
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
		Expect(w.Close()).To(Succeed())
	})
})

var _ = DescribeTableSubtree("An unstored writer of data against stored stamps", func(
	pointerLog bool,
) {
	var (
		db        *cesium.DB
		idx, data cesium.ChannelKey
	)
	BeforeEach(func(ctx SpecContext) {
		var opts []cesium.Option
		if pointerLog {
			opts = append(opts, cesium.WithPointerLog())
		}
		db = mustOpenDBOnFS(ctx, xfs.NewMem(), opts...)
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		createWithIndex(ctx, db, idx, data, telem.Int64T)
	})
	openData := func(ctx context.Context, start telem.TimeStamp) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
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
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx},
			Start:    10 * telem.SecondTS,
		}))
		MustSucceed2(clock.Write(ctx, telem.UnaryFrame(
			idx,
			telem.NewSeriesSecondsTSV(10, 11, 12, 13),
		), nil))
		MustSucceed2(clock.Commit(ctx, nil))
		Expect(clock.Close()).To(Succeed())
		w := openData(ctx, 11*telem.SecondTS)
		MustSucceed2(w.Write(ctx, values(1, 2), nil))
		Expect(MustSucceed2(w.Commit(ctx, nil))).To(Equal(12*telem.SecondTS + 1))
		Expect(w.Close()).To(Succeed())
		Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Count()).
			To(BeZero())
	})
}, Entry("old layout", false), Entry("pointer log", true))

var _ = Describe("A Commit that syncs a writer of data against an idle clock", func() {
	const channels = 200
	var (
		db    *cesium.DB
		idx   cesium.ChannelKey
		data  []cesium.ChannelKey
		clock *cesium.Writer
	)
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenDBOnFS(
			ctx,
			xfs.NewMem(),
			cesium.WithPointerLog(),
			cesium.WithLogDeleteReserve(64<<10),
		)
		idx = GenerateChannelKey()
		chs := make([]cesium.Channel, 1, channels+1)
		chs[0] = cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT}
		data = make([]cesium.ChannelKey, channels)
		for i := range data {
			data[i] = GenerateChannelKey()
			chs = append(chs, cesium.Channel{
				Key:      data[i],
				Index:    idx,
				DataType: telem.Int64T,
			})
		}
		Expect(db.CreateChannel(ctx, chs...)).To(Succeed())
		clock = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx},
			Start:    telem.SecondTS,
		}))
		stamps := make([]telem.TimeStamp, 2000)
		for i := range stamps {
			stamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
		}
		MustSucceed2(clock.Write(
			ctx,
			telem.UnaryFrame(idx, telem.NewSeries(stamps)),
			nil,
		))
		MustSucceed2(clock.Commit(ctx, nil))
	})
	openData := func(
		ctx context.Context,
		syncClock func(context.Context) error,
	) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Clock:     idx,
			Channels:  data,
			Start:     telem.SecondTS,
			SyncClock: syncClock,
		}))
	}
	// commitOne writes one sample to each channel of data through w and commits it,
	// with a context that ends after timeout.
	commitOne := func(
		ctx context.Context,
		w *cesium.Writer,
		v int64,
		timeout time.Duration,
	) error {
		GinkgoHelper()
		series := make([]telem.Series, channels)
		for i := range series {
			series[i] = telem.NewSeriesV(v)
		}
		MustSucceed2(w.Write(ctx, telem.MultiFrame(data, series), nil))
		cCtx, cancel := context.WithTimeout(ctx, timeout)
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

	DescribeTable("Should keep its commits visible and its writer open when the "+
		"context ends in the wait for stamps", func(
		ctx SpecContext,
		autoCommit bool,
		commit func(ctx, short context.Context, w *cesium.Writer, fr cesium.Frame) (
			cesium.Frame,
			error,
		),
	) {
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Clock:            idx,
			Channels:         data,
			Start:            telem.SecondTS,
			EnableAutoCommit: new(autoCommit),
		}))
		var (
			written cesium.Frame
			err     error
			commits int64
		)
		for err == nil && commits < 1000 {
			series := make([]telem.Series, channels)
			for i := range series {
				series[i] = telem.NewSeriesV(commits)
			}
			short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
			written, err = commit(ctx, short, w, telem.MultiFrame(data, series))
			cancel()
			commits++
		}
		Expect(err).To(SatisfyAll(
			MatchError(context.DeadlineExceeded),
			MatchError(ContainSubstring("clock %d has not made the stamps", idx)),
		))
		Expect(written.Get(data[0]).Series).
			To(ConsistOf(MatchSeriesDataV[int64](commits - 1)))
		Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, data[0])).Get(data[0]).
			Len()).To(Equal(commits))
		Expect(clock.Sync(ctx)).To(Succeed())
		Expect(w.Sync(ctx)).To(Succeed())
		Expect(w.Close()).To(Succeed())
		Expect(clock.Close()).To(Succeed())
	},
		Entry("in a Commit", false, func(
			ctx, short context.Context,
			w *cesium.Writer,
			fr cesium.Frame,
		) (cesium.Frame, error) {
			GinkgoHelper()
			written, _ := MustSucceed2(w.Write(ctx, fr, nil))
			_, _, err := w.Commit(short, nil)
			return written, err
		}),
		Entry("in the commit of an auto commit Write", true, func(
			_, short context.Context,
			w *cesium.Writer,
			fr cesium.Frame,
		) (cesium.Frame, error) {
			written, _, err := w.Write(short, fr, nil)
			return written, err
		}),
		Entry("in the commit of an EndDomain", false, func(
			ctx, short context.Context,
			w *cesium.Writer,
			fr cesium.Frame,
		) (cesium.Frame, error) {
			GinkgoHelper()
			written, _ := MustSucceed2(w.Write(ctx, fr, nil))
			_, err := w.EndDomain(short, nil)
			return written, err
		}),
	)

	It("Should sync the clock through SyncClock and return", func(ctx SpecContext) {
		calls := 0
		w := openData(ctx, func(ctx context.Context) error {
			calls++
			return clock.Sync(ctx)
		})
		for v := range int64(1000) {
			Expect(commitOne(ctx, w, v, 5*time.Second)).To(Succeed())
			if calls > 0 {
				break
			}
		}
		Expect(calls).To(Equal(1))
		Expect(w.Close()).To(Succeed())
		Expect(clock.Close()).To(Succeed())
	})

	It("Should call SyncClock in Sync only while the stamps are not durable", func(
		ctx SpecContext,
	) {
		calls := 0
		w := openData(ctx, func(ctx context.Context) error {
			calls++
			return clock.Sync(ctx)
		})
		Expect(commitOne(ctx, w, 1, 5*time.Second)).To(Succeed())
		Expect(syncWithin(ctx, w)).To(Succeed())
		Expect(calls).To(Equal(1))
		Expect(commitOne(ctx, w, 2, 5*time.Second)).To(Succeed())
		Expect(clock.Sync(ctx)).To(Succeed())
		Expect(syncWithin(ctx, w)).To(Succeed())
		Expect(calls).To(Equal(1))
		Expect(w.Close()).To(Succeed())
		Expect(clock.Close()).To(Succeed())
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
		Expect(commitOne(ctx, w, 1, 5*time.Second)).To(Succeed())
		if durable {
			Expect(clock.Sync(ctx)).To(Succeed())
		}
		Expect(w.Close()).To(Succeed())
		Expect(n).To(Equal(calls))
		Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, data[0])).Get(data[0]).
			Len()).To(Equal(int64(1)))
		Expect(clock.Close()).To(Succeed())
	},
		Entry("not durable", false, 1),
		Entry("durable", true, 0),
	)

	It("Should take back its commits at Close with an error that keeps the error of a "+
		"failed SyncClock", func(ctx SpecContext) {
		errSync := errors.New("clock sync failed")
		w := openData(ctx, func(context.Context) error { return errSync })
		Expect(commitOne(ctx, w, 1, 5*time.Second)).To(Succeed())
		Expect(w.Close()).To(SatisfyAll(
			MatchError(index.ErrDiscontinuous),
			MatchError(errSync),
			MatchError(ContainSubstring("clock %d has not made the stamps", idx)),
		))
		Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, data[0])).Get(data[0]).
			Len()).To(BeZero())
		Expect(clock.Close()).To(Succeed())
	})
})
