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
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

// partNames returns the names of the parts in fs, which holds one or more.
func partNames(fs xfs.FS) (names []string) {
	GinkgoHelper()
	for _, info := range MustSucceed(fs.List("")) {
		if strings.HasSuffix(info.Name(), ".part") {
			names = append(names, info.Name())
		}
	}
	Expect(names).ToNot(BeEmpty())
	return names
}

var _ = Describe("ClockGroups", func() {
	var (
		db         *cesium.DB
		disk       *FaultyFS
		clock      *timetestutil.Clock
		taken      *heads
		lease      *clockLease
		faults     chan error
		stop       func()
		d1, d2, d3 cesium.ChannelKey
	)
	start := func(ctx SpecContext) {
		GinkgoHelper()
		var watch cesium.Option
		watch, taken = watchHeads()
		db = DeferCloseContext(openDBOnFS(
			ctx,
			disk,
			cesium.WithClockKeys(lease.take),
			cesium.WithClock(clock),
			cesium.WithPartSize(telem.Byte),
			cesium.WithErrorHandler(func(err error) {
				select {
				case faults <- err:
				default:
				}
			}),
			watch,
		))
		db.SetRecordedClocks(nil)
		stop = StartRun(db.Run)
	}
	BeforeEach(func(ctx SpecContext) {
		disk, faults = WrapFaultyFS(xfs.NewMem()), make(chan error, 64)
		clock = timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
		d1, d2, d3 = GenerateChannelKey(), GenerateChannelKey(), GenerateChannelKey()
		lease = &clockLease{}
		start(ctx)
	})
	keys := func(k ...cesium.ChannelKey) []cesium.ChannelKey { return k }
	// wrote opens a writer of keys on one clock at the second at, and commits one
	// sample at that second to each of them.
	wrote := func(
		ctx SpecContext,
		at telem.TimeStamp,
		keys ...cesium.ChannelKey,
	) *cesium.Writer {
		GinkgoHelper()
		chs := make([]testutil.Channel, 0, len(keys))
		for _, key := range keys {
			chs = append(chs, testutil.Channel{Key: key, DataType: telem.Int64T})
		}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Groups: []cesium.Group{{Keys: keys}},
			Types:  testutil.Types(chs...),
			Start:  at * telem.SecondTS,
		}))
		series := make([]telem.Series, 0, 1+len(keys))
		series = append(series, telem.NewSeriesSecondsTSV(at))
		for range keys {
			series = append(series, telem.NewSeriesV(int64(at)))
		}
		mustWrite(ctx, w, telem.MultiFrame(
			append([]cesium.ChannelKey{w.Clocks()[0]}, keys...), series,
		))
		mustCommit(ctx, w)
		return w
	}
	shut := func(ctx SpecContext, writers ...*cesium.Writer) {
		GinkgoHelper()
		for _, w := range writers {
			Expect(w.Close(ctx)).To(Succeed())
		}
	}

	It("Should group the keys of each clock, in the order of keys", func(
		ctx SpecContext,
	) {
		a, b := wrote(ctx, 10, d1, d3), wrote(ctx, 10, d2)
		Expect(a.Clocks()).ToNot(Equal(b.Clocks()))
		shut(ctx, a, b)
		for _, tr := range []telem.TimeRange{{}, telem.NewRangeSeconds(10, 11)} {
			Expect(db.ClockGroups(ctx, keys(d2, d3, d1), tr)).
				To(Equal([][]cesium.ChannelKey{{d2}, {d3, d1}}))
			Expect(db.ClockGroups(ctx, keys(d1, d2, d1, d3, d2), tr)).
				To(Equal([][]cesium.ChannelKey{{d1, d3}, {d2}}))
			Expect(db.ClockGroups(ctx, nil, tr)).To(BeEmpty())
		}
	})

	It("Should put an index in the group of its data", func(ctx SpecContext) {
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
			keys(idx, data),
			[]telem.Series{telem.NewSeriesSecondsTSV(10), telem.NewSeriesV[int64](1)},
		), withIndex(idx, data, telem.Int64T)...)).To(Succeed())
		shut(ctx, wrote(ctx, 10, d1))
		Expect(db.ClockGroups(ctx, keys(d1, data, idx), telem.TimeRange{})).
			To(Equal([][]cesium.ChannelKey{{d1}, {data, idx}}))
	})

	It("Should group a key with no data in the time range with one that has no "+
		"channel", func(ctx SpecContext) {
		shut(ctx, wrote(ctx, 10, d1), wrote(ctx, 20, d2))
		Expect(db.ClockGroups(ctx, keys(d2, d1, d3), telem.NewRangeSeconds(10, 11))).
			To(Equal([][]cesium.ChannelKey{{d2, d3}, {d1}}))
		point := telem.TimeRange{Start: 10 * telem.SecondTS, End: 10 * telem.SecondTS}
		Expect(db.ClockGroups(ctx, keys(d2, d1, d3), point)).
			To(Equal([][]cesium.ChannelKey{{d2, d1, d3}}))
	})

	Describe("With a key that changed its clock", func() {
		var (
			w1, w2        *cesium.Writer
			before, after telem.TimeRange
		)
		BeforeEach(func(ctx SpecContext) {
			before, after = telem.NewRangeSeconds(10, 11), telem.NewRangeSeconds(20, 21)
			shut(ctx, wrote(ctx, 10, d1, d2))
			// One of them holds the first clock, so the other one gets a new clock.
			w1, w2 = wrote(ctx, 20, d2), wrote(ctx, 20, d1)
			Expect(w1.Clocks()).ToNot(Equal(w2.Clocks()))
		})

		It("Should group by the clocks in the time range alone", func(ctx SpecContext) {
			shut(ctx, w1, w2)
			together := [][]cesium.ChannelKey{{d1, d2}}
			apart := [][]cesium.ChannelKey{{d1}, {d2}}
			Expect(db.ClockGroups(ctx, keys(d1, d2), before)).To(Equal(together))
			Expect(db.ClockGroups(ctx, keys(d1, d2), after)).To(Equal(apart))
			Expect(db.ClockGroups(ctx, keys(d1, d2), telem.TimeRange{})).
				To(Equal(apart))
		})

		It("Should report a part that it cannot read, and read the clocks in it once "+
			"it can", func(ctx SpecContext) {
			switchTwice(clock, taken)
			shut(ctx, w1, w2)
			// The DB keeps the parts that it wrote in memory, and a new one reads them.
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			start(ctx)
			disk.SetOptions(WithFailReadAt(partNames(disk)...))
			Expect(db.ClockGroups(ctx, keys(d1, d3), before)).
				To(Equal([][]cesium.ChannelKey{{d1, d3}}))
			Eventually(faults).Should(Receive(SatisfyAll(
				MatchError(ErrFault),
				MatchError(ContainSubstring("clocks of channel")),
			)))
			disk.SetOptions()
			Expect(db.ClockGroups(ctx, keys(d1, d3, d2), before)).
				To(Equal([][]cesium.ChannelKey{{d1, d2}, {d3}}))
		})
	})

	Describe("LatestClockGroups", func() {
		It("Should group keys by the clock of their newest sample", func(
			ctx SpecContext,
		) {
			w1, w2 := wrote(ctx, 10, d1, d3), wrote(ctx, 10, d2)
			shut(ctx, w1)
			// The writer of d1 goes on with the clock of both, so d3 gets another one.
			w1 = wrote(ctx, 20, d1)
			w3 := wrote(ctx, 20, d3)
			Expect(w3.Clocks()).ToNot(Equal(w1.Clocks()))
			shut(ctx, w1, w2, w3)
			unknown := GenerateChannelKey()
			Expect(db.LatestClockGroups(ctx, keys(unknown, d3, d2, d1, d3))).
				To(Equal([][]cesium.ChannelKey{{d3}, {d2}, {d1}, {unknown}}))
			Expect(db.LatestClockGroups(ctx, nil)).To(BeEmpty())
		})

		It(
			"Should put a key that moved to the source of another key in its group",
			func(
				ctx SpecContext,
			) {
				shut(ctx, wrote(ctx, 10, d1, d3), wrote(ctx, 10, d2))
				w1 := wrote(ctx, 20, d1)
				shut(ctx, wrote(ctx, 20, d2, d3), w1)
				Expect(db.LatestClockGroups(ctx, keys(d1, d2, d3))).
					To(Equal([][]cesium.ChannelKey{{d1}, {d2, d3}}))
			},
		)

		It("Should put a key with a clock and no sample in the last group", func(
			ctx SpecContext,
		) {
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Groups: []cesium.Group{{Keys: keys(d1)}},
				Types: map[cesium.ChannelKey]telem.DataType{
					d1: telem.Int64T,
				},
				Start: 10 * telem.SecondTS,
			}))
			mustWrite(ctx, w, telem.MultiFrame(
				keys(w.Clocks()[0], d1),
				[]telem.Series{
					telem.NewSeriesSecondsTSV(10),
					telem.NewSeriesV[int64](1),
				},
			))
			unknown, w2 := GenerateChannelKey(), wrote(ctx, 10, d2)
			Expect(db.LatestClockGroups(ctx, keys(d1, unknown, d2))).
				To(Equal([][]cesium.ChannelKey{{d2}, {d1, unknown}}))
			mustCommit(ctx, w)
			Expect(db.LatestClockGroups(ctx, keys(d1, unknown, d2))).
				To(Equal([][]cesium.ChannelKey{{d1}, {d2}, {unknown}}))
			shut(ctx, w, w2)
		})

		It("Should find the newest sample in a part, and report a part that it "+
			"cannot read", func(ctx SpecContext) {
			shut(ctx, wrote(ctx, 10, d1, d3), wrote(ctx, 10, d2))
			switchTwice(clock, taken)
			// The DB keeps the parts that it wrote in memory, and a new one reads them.
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			start(ctx)
			disk.SetOptions(WithFailReadAt(partNames(disk)...))
			Expect(db.LatestClockGroups(ctx, keys(d1, d2))).
				To(Equal([][]cesium.ChannelKey{{d1, d2}}))
			Eventually(faults).Should(Receive(SatisfyAll(
				MatchError(ErrFault),
				MatchError(ContainSubstring("newest sample of channel")),
			)))
			disk.SetOptions()
			Expect(db.LatestClockGroups(ctx, keys(d1, d2, d3))).
				To(Equal([][]cesium.ChannelKey{{d1, d3}, {d2}}))
		})
	})

	Describe("End", func() {
		// The samples left end at the second 10, and the deleted ones began at 30.
		BeforeEach(func(ctx SpecContext) {
			shut(ctx, wrote(ctx, 10, d1))
			shut(ctx, wrote(ctx, 50, d1))
			switchTwice(clock, taken)
		})

		remove := func(ctx SpecContext) {
			GinkgoHelper()
			Expect(db.DeleteTimeRange(
				ctx, keys(d1), nil, (30 * telem.SecondTS).Range(60*telem.SecondTS),
			)).To(Succeed())
		}

		It("Should tell which samples the DB reports as late after a delete in a part",
			func(ctx SpecContext) {
				remove(ctx)
				Expect(db.End(d1)).To(Equal(10*telem.SecondTS + 1))
				var late []telem.TimeRange
				DeferCleanup(db.OnHistoryChange(func(
					_ context.Context, c cesium.HistoryChange,
				) {
					if c.Key == d1 && c.Kind == cesium.HistoryAdded {
						late = append(late, c.TimeRange)
					}
				}))
				shut(ctx, wrote(ctx, 20, d1))
				Expect(late).To(BeEmpty())
				Expect(db.End(d1)).To(Equal(20*telem.SecondTS + 1))
				shut(ctx, wrote(ctx, 15, d1))
				Expect(late).To(Equal([]telem.TimeRange{
					(15 * telem.SecondTS).Range(15*telem.SecondTS + 1),
				}))
			})

		It("Should give a later time and report a part that it cannot read", func(
			ctx SpecContext,
		) {
			// The DB keeps the parts that it wrote in memory, and a new one reads them.
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			start(ctx)
			remove(ctx)
			disk.SetOptions(WithFailReadAt(partNames(disk)...))
			Expect(db.End(d1)).To(Equal(30 * telem.SecondTS))
			Eventually(faults).Should(Receive(SatisfyAll(
				MatchError(ErrFault),
				MatchError(ContainSubstring("newest sample of channel")),
			)))
			disk.SetOptions()
			Expect(db.End(d1)).To(Equal(10*telem.SecondTS + 1))
		})
	})

	It("Should refuse a time range whose start is after its end", func(
		ctx SpecContext,
	) {
		tr := telem.TimeRange{Start: 2 * telem.SecondTS, End: telem.SecondTS}
		Expect(db.ClockGroups(ctx, nil, tr)).Error().
			To(MatchError(validate.ErrValidation))
	})

	It("Should return the error of an ended context", func(ctx SpecContext) {
		ended, cancel := context.WithCancel(ctx)
		cancel()
		Expect(db.ClockGroups(ended, nil, telem.TimeRange{})).Error().
			To(MatchError(context.Canceled))
	})

	It("Should refuse a call after Close", func(ctx SpecContext) {
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		Expect(db.ClockGroups(ctx, nil, telem.TimeRange{})).Error().
			To(MatchError(cesium.ErrDBClosed))
	})
})
