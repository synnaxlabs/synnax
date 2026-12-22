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
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Check: which writer moves its samples", func() {
	const s = telem.SecondTS
	var (
		db          *cesium.DB
		clock, data cesium.ChannelKey
		chTypes     map[cesium.ChannelKey]telem.DataType
	)
	BeforeEach(func(ctx SpecContext) {
		clock, data = GenerateChannelKey(), GenerateChannelKey()
		chTypes = map[cesium.ChannelKey]telem.DataType{
			clock: telem.TimestampT,
			data:  telem.Int64T,
		}
		db = openDBOnFS(ctx, fs.NewMem(), cesium.WithClockKeys((&clockLease{}).take))
		db.SetRecordedClocks([]cesium.ChannelKey{clock})
		stop := StartRun(db.Run)
		DeferCleanup(func(ctx SpecContext) {
			stop()
			Expect(db.Close(ctx)).To(Succeed())
		})
	})
	// open opens a writer of keys on the clock that waits for the holder of each key.
	open := func(
		ctx context.Context,
		start telem.TimeStamp,
		keys ...cesium.ChannelKey,
	) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels:   keys,
			Types:      chTypes,
			Clock:      clock,
			Start:      start,
			Inheriting: true,
		}))
	}
	// openPicked opens a waiting writer of the data on a clock that storage picks.
	openPicked := func(ctx context.Context) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:      chTypes,
			Groups:     []cesium.Group{{Keys: []cesium.ChannelKey{data}}},
			Start:      1 * s,
			Inheriting: true,
		}))
	}
	// frame holds one sample at each of stamps under the clock at, with the seconds of
	// the stamp as its value.
	frame := func(at cesium.ChannelKey, stamps ...telem.TimeStamp) cesium.Frame {
		values := make([]int64, len(stamps))
		for i, stamp := range stamps {
			values[i] = int64(stamp / s)
		}
		return telem.MultiFrame(
			[]cesium.ChannelKey{at, data},
			[]telem.Series{telem.NewSeries(stamps), telem.NewSeries(values)},
		)
	}
	put := func(ctx context.Context, w *cesium.Writer, fr cesium.Frame) {
		GinkgoHelper()
		mustWrite(ctx, w, fr)
		mustCommit(ctx, w)
	}
	// putStamps stores stamps on the clock with a writer that then closes.
	putStamps := func(ctx context.Context, stamps ...telem.TimeStamp) {
		GinkgoHelper()
		w := open(ctx, stamps[0], clock)
		put(ctx, w, telem.UnaryFrame(clock, telem.NewSeries(stamps)))
		Expect(w.Close(ctx)).To(Succeed())
	}
	stamps := func(ctx context.Context) (all []telem.TimeStamp) {
		GinkgoHelper()
		for _, series := range MustSucceed(db.Read(ctx, telem.TimeRangeMax, clock)).
			Get(clock).Series {
			all = append(all, series.Unmarshal[telem.TimeStamp]()...)
		}
		return all
	}
	values := func(ctx context.Context) (all []int64) {
		GinkgoHelper()
		for _, series := range MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).
			Get(data).Series {
			all = append(all, series.Unmarshal[int64]()...)
		}
		return all
	}
	moved := func(w *cesium.Writer) []cesium.MovedSamples {
		all, _ := w.TakeMoved()
		return all
	}

	DescribeTable(
		"Should keep the sample of a writer that opened after the last sample "+
			"of the holder, and before the holder gave the channel up",
		func(ctx SpecContext, giveUp func(ctx SpecContext, from, to *cesium.Writer)) {
			ahead := open(ctx, 0, clock, data)
			put(ctx, ahead, frame(clock, 10*s))
			behind := open(ctx, 0, clock, data)
			giveUp(ctx, ahead, behind)
			put(ctx, behind, frame(clock, 8*s))
			Expect(moved(behind)).To(HaveLen(1))
			Expect(stamps(ctx)).To(Equal([]telem.TimeStamp{10 * s, 10*s + 1}))
			Expect(values(ctx)).To(Equal([]int64{10, 8}))
			Expect(behind.Close(ctx)).To(Succeed())
		},
		Entry("by a close", func(ctx SpecContext, from, _ *cesium.Writer) {
			Expect(from.Close(ctx)).To(Succeed())
		}),
		Entry("by a handoff", func(ctx SpecContext, from, to *cesium.Writer) {
			Expect(db.Handoff(ctx, clock, from, to)).To(Succeed())
			Expect(from.Close(ctx)).To(Succeed())
		}),
	)

	It(
		"Should move no sample past a writer that closed before the open, when a writer "+
			"that waited for it closes with no commit",
		func(ctx SpecContext) {
			ahead, silent := open(ctx, 0, clock, data), open(ctx, 0, clock, data)
			put(ctx, ahead, frame(clock, 10*s))
			Expect(ahead.Close(ctx)).To(Succeed())
			mustWrite(ctx, silent, frame(clock, 9*s))
			late := open(ctx, 0, clock, data)
			Expect(silent.Close(ctx)).To(Succeed())
			put(ctx, late, frame(clock, 5*s, 6*s))
			Expect(moved(late)).To(BeEmpty())
			Expect(stamps(ctx)).To(Equal([]telem.TimeStamp{5 * s, 6 * s, 10 * s}))
			Expect(late.Close(ctx)).To(Succeed())
		},
	)

	It("Should move no sample past a writer that handed off before the open, when the "+
		"writer that took the channel hands it on with no commit",
		func(ctx SpecContext) {
			ahead, silent := open(ctx, 0, clock, data), open(ctx, 0, clock, data)
			put(ctx, ahead, frame(clock, 10*s))
			Expect(db.Handoff(ctx, clock, ahead, silent)).To(Succeed())
			Expect(ahead.Close(ctx)).To(Succeed())
			late := open(ctx, 0, clock, data)
			Expect(db.Handoff(ctx, clock, silent, late)).To(Succeed())
			put(ctx, late, frame(clock, 5*s, 6*s))
			Expect(moved(late)).To(BeEmpty())
			Expect(stamps(ctx)).To(Equal([]telem.TimeStamp{5 * s, 6 * s, 10 * s}))
			Expect(late.Close(ctx)).To(Succeed())
			Expect(silent.Close(ctx)).To(Succeed())
		})

	It(
		"Should store no sample among or after those that a writer put on stored stamps "+
			"while it held the channel",
		func(ctx SpecContext) {
			putStamps(ctx, 12*s, 13*s)
			ahead, behind := openPicked(ctx), openPicked(ctx)
			put(ctx, ahead, frame(ahead.Clocks()[0], 10*s))
			Expect(db.Takeover(ctx, ahead, behind, data)).To(Succeed())
			put(ctx, behind, frame(behind.Clocks()[0], 7*s))
			Expect(moved(behind)).To(HaveLen(1))
			placed := open(ctx, 12*s, data)
			Expect(db.Takeover(ctx, behind, placed, data)).To(Succeed())
			put(ctx, placed, telem.UnaryFrame(data, telem.NewSeriesV[int64](12, 13)))
			Expect(db.Takeover(ctx, placed, behind, data)).To(Succeed())
			_, _, err := behind.Write(ctx, frame(behind.Clocks()[0], 8*s), nil)
			if err == nil {
				_, _, err = behind.Commit(ctx, nil)
			}
			Expect(values(ctx)).To(Equal([]int64{10, 7, 12, 13}))
			Expect(err).To(MatchError(validate.ErrValidation))
			Expect(moved(behind)).To(BeEmpty())
			Expect(behind.Close(ctx)).To(MatchError(validate.ErrValidation))
			Expect(placed.Close(ctx)).To(Succeed())
			Expect(ahead.Close(ctx)).To(Succeed())
		},
	)

	It("Should move the samples past those that a writer stored on its own stamps "+
		"after it took the clock", func(ctx SpecContext) {
		putStamps(ctx, 10*s)
		placed := open(ctx, 10*s, data)
		put(ctx, placed, telem.UnaryFrame(data, telem.NewSeriesV[int64](10)))
		mustWrite(ctx, placed, frame(clock, 11*s))
		behind := open(ctx, 0, clock, data)
		mustCommit(ctx, placed)
		Expect(placed.Close(ctx)).To(Succeed())
		put(ctx, behind, frame(clock, 8*s))
		Expect(moved(behind)).To(HaveLen(1))
		Expect(stamps(ctx)).To(Equal([]telem.TimeStamp{10 * s, 11 * s, 11*s + 1}))
		Expect(values(ctx)).To(Equal([]int64{10, 11, 8}))
		Expect(behind.Close(ctx)).To(Succeed())
	})

	It("Should move no sample past those that a writer put on stored stamps when it "+
		"took the clock and stored nothing since", func(ctx SpecContext) {
		putStamps(ctx, 10*s)
		placed := open(ctx, 10*s, data)
		put(ctx, placed, telem.UnaryFrame(data, telem.NewSeriesV[int64](10)))
		mustWrite(ctx, placed, frame(clock, 11*s))
		behind := open(ctx, 0, clock, data)
		Expect(placed.Close(ctx)).To(Succeed())
		put(ctx, behind, frame(clock, 8*s))
		Expect(moved(behind)).To(BeEmpty())
		Expect(stamps(ctx)).To(Equal([]telem.TimeStamp{8 * s, 10 * s}))
		Expect(values(ctx)).To(Equal([]int64{8, 10}))
		Expect(behind.Close(ctx)).To(Succeed())
	})
})
