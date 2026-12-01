// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/control"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Session", func() {
	var (
		fs    *xfs.MemFS
		db    *cesium.DB
		clock *timetestutil.Clock
		svc   *writer.Service
		idxA  = channel.NewKey(1, 1)
		dataA = channel.NewKey(1, 2)
		idxB  = channel.NewKey(1, 3)
		dataB = channel.NewKey(1, 4)
		keysA = channel.Keys{idxA, dataA}
	)
	BeforeEach(func(ctx SpecContext) {
		fs = xfs.NewMem()
		db = MustOpen(cesium.Open(ctx, "db", cesium.WithFS(fs)))
		StartRun(db.Run)
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key:      uint32(idxA),
				Name:     "a_time",
				IsIndex:  true,
				DataType: telem.TimestampT,
			},
			cesium.Channel{
				Key:      uint32(dataA),
				Name:     "a",
				Index:    uint32(idxA),
				DataType: telem.Int64T,
			},
			cesium.Channel{
				Key:      uint32(idxB),
				Name:     "b_time",
				IsIndex:  true,
				DataType: telem.TimestampT,
			},
			cesium.Channel{
				Key:      uint32(dataB),
				Name:     "b",
				Index:    uint32(idxB),
				DataType: telem.Int64T,
			},
		)).To(Succeed())
		clock = timetestutil.NewClock(time.Unix(0, 0))
		svc = MustSucceed(writer.NewService(writer.ServiceConfig{
			TS:           db,
			Writes:       confluence.NewStream[relay.Response](100),
			RelayStopped: make(chan struct{}),
			Clock:        clock,
		}))
	})
	// visible returns the number of samples of key that reads see.
	visible := func(ctx SpecContext, key channel.Key) int64 {
		GinkgoHelper()
		return MustSucceed(db.Read(ctx, telem.TimeRangeMax, uint32(key))).
			Get(uint32(key)).Len()
	}
	// durable returns the number of samples of key that a DB opened on the same files
	// sees, as a restart after a crash would.
	durable := func(ctx SpecContext, key channel.Key) int64 {
		GinkgoHelper()
		probe := MustSucceed(cesium.Open(ctx, "db", cesium.WithFS(fs)))
		defer func() { Expect(probe.Close()).To(Succeed()) }()
		return MustSucceed(probe.Read(ctx, telem.TimeRangeMax, uint32(key))).
			Get(uint32(key)).Len()
	}

	Describe("Persist", func() {
		open := func(
			ctx SpecContext,
			autoCommit bool,
			interval telem.TimeSpan,
		) *writer.Writer {
			GinkgoHelper()
			return MustSucceed(svc.Open(ctx, writer.Config{
				Keys:                     keysA,
				Start:                    10 * telem.SecondTS,
				EnableAutoCommit:         new(autoCommit),
				AutoIndexPersistInterval: interval,
				Sync:                     new(true),
				ControlSubject:           testSubject,
			}))
		}
		write := func(w *writer.Writer, seconds ...telem.TimeStamp) {
			GinkgoHelper()
			Expect(w.Write(frame.NewMulti(keysA, []telem.Series{
				telem.NewSeriesSecondsTSV(seconds...),
				telem.NewSeries(make([]int64, len(seconds))),
			}))).To(BeTrue())
		}

		It(
			"Should make every commit durable when the writer does not auto commit",
			func(ctx SpecContext) {
				w := open(ctx, false, 0)
				write(w, 10, 11)
				Expect(visible(ctx, dataA)).To(BeZero())
				MustCommit(w)
				Expect(durable(ctx, dataA)).To(Equal(int64(2)))
				Expect(w.Close()).To(Succeed())
			},
		)

		It(
			"Should make an auto commit durable once the persist interval passes",
			func(ctx SpecContext) {
				w := open(ctx, true, 200*telem.Millisecond)
				write(w, 10)
				Expect(visible(ctx, dataA)).To(Equal(int64(1)))
				Expect(durable(ctx, dataA)).To(BeZero())
				clock.Advance(199 * time.Millisecond)
				write(w, 11)
				Expect(durable(ctx, dataA)).To(BeZero())
				clock.Advance(time.Millisecond)
				write(w, 12)
				Expect(durable(ctx, dataA)).To(Equal(int64(3)))
				write(w, 13)
				Expect(visible(ctx, dataA)).To(Equal(int64(4)))
				Expect(durable(ctx, dataA)).To(Equal(int64(3)))
				Expect(w.Close()).To(Succeed())
			},
		)

		It(
			"Should make every auto commit durable when the interval is "+
				"AlwaysIndexPersistOnAutoCommit",
			func(ctx SpecContext) {
				w := open(ctx, true, writer.AlwaysIndexPersistOnAutoCommit)
				write(w, 10)
				Expect(durable(ctx, dataA)).To(Equal(int64(1)))
				write(w, 11)
				Expect(durable(ctx, dataA)).To(Equal(int64(2)))
				Expect(w.Close()).To(Succeed())
			},
		)

		It(
			"Should default the persist interval of an auto commit to one second",
			func(ctx SpecContext) {
				w := MustSucceed(svc.Open(ctx, writer.Config{
					Keys:           keysA,
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
					ControlSubject: testSubject,
				}))
				write(w, 10)
				clock.Advance(999 * time.Millisecond)
				write(w, 11)
				Expect(durable(ctx, dataA)).To(BeZero())
				clock.Advance(time.Millisecond)
				write(w, 12)
				Expect(durable(ctx, dataA)).To(Equal(int64(3)))
				Expect(w.Close()).To(Succeed())
			},
		)

		It(
			"Should make every commit durable when the writer closes",
			func(ctx SpecContext) {
				w := open(ctx, true, telem.Hour)
				write(w, 10, 11)
				Expect(durable(ctx, dataA)).To(BeZero())
				Expect(w.Close()).To(Succeed())
				Expect(durable(ctx, dataA)).To(Equal(int64(2)))
			},
		)

		It(
			"Should commit the earlier index groups when an auto commit meets a "+
				"failure in a later group",
			func(ctx SpecContext) {
				all := channel.Keys{idxA, dataA, idxB, dataB}
				w := MustSucceed(svc.Open(ctx, writer.Config{
					Keys:             all,
					Start:            10 * telem.SecondTS,
					EnableAutoCommit: new(true),
					Sync:             new(true),
					ControlSubject:   testSubject,
				}))
				Expect(w.Write(frame.NewMulti(all, []telem.Series{
					telem.NewSeriesSecondsTSV(10, 11),
					telem.NewSeriesV[int64](1, 2),
					telem.NewSeriesSecondsTSV(10),
					telem.NewSeriesV[int64](3, 4),
				}))).Error().To(MatchError(validate.ErrValidation))
				Expect(visible(ctx, dataA)).To(Equal(int64(2)))
				Expect(visible(ctx, dataB)).To(BeZero())
				Expect(w.Close()).To(MatchError(validate.ErrValidation))
			},
		)
	})

	Describe("Partial control", func() {
		It(
			"Should make the commit of a controlled index durable when another index "+
				"lacks control",
			func(ctx SpecContext) {
				keys := channel.Keys{idxA, dataA, idxB, dataB}
				low := MustSucceed(svc.Open(ctx, writer.Config{
					ControlSubject:   control.Subject{Key: "low", Name: "low"},
					Keys:             keys,
					Start:            10 * telem.SecondTS,
					Authorities:      []control.Authority{100},
					EnableAutoCommit: new(false),
					Sync:             new(true),
				}))
				Expect(low.Write(frame.NewMulti(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(10, 11),
					telem.NewSeriesV[int64](1, 2),
					telem.NewSeriesSecondsTSV(10, 11),
					telem.NewSeriesV[int64](3, 4),
				}))).To(BeTrue())
				high := MustSucceed(svc.Open(ctx, writer.Config{
					ControlSubject:   control.Subject{Key: "high", Name: "high"},
					Keys:             channel.Keys{idxB, dataB},
					Start:            10 * telem.SecondTS,
					Authorities:      []control.Authority{200},
					EnableAutoCommit: new(false),
					Sync:             new(true),
				}))
				_, authorized := MustSucceed2(low.Commit())
				Expect(authorized).To(BeFalse())
				Expect(visible(ctx, dataA)).To(Equal(int64(2)))
				Expect(durable(ctx, dataA)).To(Equal(int64(2)))
				Expect(high.Close()).To(Succeed())
				Expect(low.Close()).To(Succeed())
			},
		)
	})
})
