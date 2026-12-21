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
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Session", func() {
	var (
		fs    *xfs.MemFS
		db    *testDB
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
		db = &testDB{DB: MustOpenContext(
			cesium.Open(
				ctx,
				"db",
				cesium.WithFS(fs),
				cesium.WithLogFileSize(logFileSize),
			),
		)}
		StartRun(db.Run)
		Expect(db.CreateChannel(
			ctx,
			cesiumtestutil.Channel{
				Key:      uint32(idxA),
				IsIndex:  true,
				DataType: telem.TimestampT,
			},
			cesiumtestutil.Channel{
				Key:      uint32(dataA),
				Index:    uint32(idxA),
				DataType: telem.Int64T,
			},
			cesiumtestutil.Channel{
				Key:      uint32(idxB),
				IsIndex:  true,
				DataType: telem.TimestampT,
			},
			cesiumtestutil.Channel{
				Key:      uint32(dataB),
				Index:    uint32(idxB),
				DataType: telem.Int64T,
			},
		)).To(Succeed())
		clock = timetestutil.NewClock(time.Unix(0, 0))
		svc = MustSucceed(writer.NewService(writer.ServiceConfig{
			TS:           db.DB,
			Writes:       confluence.NewStream[relay.Response](100),
			RelayStopped: make(chan struct{}),
			Clock:        clock,
		}))
		svc.SetChannelResolver(db)
	})
	// visible returns the number of samples of key that reads see.
	visible := func(ctx SpecContext, key channel.Key) int64 {
		GinkgoHelper()
		return MustSucceed(db.Read(ctx, telem.TimeRangeMax, uint32(key))).
			Get(uint32(key)).Len()
	}
	// durable returns the number of samples of key that a DB opened on a copy of the
	// files sees, as a restart after a crash would.
	durable := func(ctx SpecContext, key channel.Key) int64 {
		GinkgoHelper()
		image := xfs.NewMem()
		Expect(xfs.CopyDir(fs, image, "")).To(Succeed())
		probe := MustSucceed(cesium.Open(
			ctx,
			"db",
			cesium.WithFS(image),
			cesium.WithIdentity(db.Identity().DB),
			cesium.WithLogFileSize(logFileSize),
		))
		defer func() { Expect(probe.Close(ctx)).To(Succeed()) }()
		stop := StartRun(probe.Run)
		defer stop()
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
				// The idle sync wakes at the interval, with no write to race it.
				clock.Advance(time.Millisecond)
				Eventually(ctx, func() int64 { return durable(ctx, dataA) }).
					Should(Equal(int64(2)))
				write(w, 12)
				Expect(durable(ctx, dataA)).To(Equal(int64(2)))
				clock.Advance(200 * time.Millisecond)
				Eventually(ctx, func() int64 { return durable(ctx, dataA) }).
					Should(Equal(int64(3)))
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
				// The idle sync wakes at one second, with no write to race it.
				clock.Advance(time.Millisecond)
				Eventually(ctx, func() int64 { return durable(ctx, dataA) }).
					Should(Equal(int64(2)))
				write(w, 12)
				Expect(durable(ctx, dataA)).To(Equal(int64(2)))
				clock.Advance(time.Second)
				Eventually(ctx, func() int64 { return durable(ctx, dataA) }).
					Should(Equal(int64(3)))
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
			"Should commit no index group of a frame when an auto commit meets a "+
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
				Expect(visible(ctx, dataA)).To(BeZero())
				Expect(visible(ctx, dataB)).To(BeZero())
				Expect(w.Close()).To(MatchError(validate.ErrValidation))
			},
		)
	})

	Describe("Persist on a shared clock", func() {
		var tsFS *xfs.MemFS
		BeforeEach(func(ctx SpecContext) {
			tsFS = xfs.NewMem()
			db = &testDB{DB: MustOpenContext(cesium.Open(
				ctx,
				"db",
				cesium.WithFS(tsFS),
				cesium.WithPointerLog(),
			))}
			StartRun(db.Run)
			Expect(db.CreateChannel(
				ctx,
				cesiumtestutil.Channel{
					Key:      uint32(idxA),
					IsIndex:  true,
					DataType: telem.TimestampT,
				},
				cesiumtestutil.Channel{
					Key:      uint32(dataA),
					Index:    uint32(idxA),
					DataType: telem.Int64T,
				},
			)).To(Succeed())
			svc = MustSucceed(writer.NewService(writer.ServiceConfig{
				TS:                db.DB,
				Writes:            confluence.NewStream[relay.Response](100),
				RelayStopped:      make(chan struct{}),
				Clock:             clock,
				PointerLogEnabled: new(true),
			}))
			svc.SetChannelResolver(db)
		})
		// stored returns the number of samples of dataA that Cesium reads after a crash
		// at this step.
		stored := func(ctx SpecContext) int64 {
			GinkgoHelper()
			image := xfs.NewMem()
			Expect(xfs.CopyDir(tsFS, image, "")).To(Succeed())
			probe := MustSucceed(cesium.Open(
				ctx,
				"db",
				cesium.WithFS(image),
				cesium.WithPointerLog(),
				cesium.WithIdentity(db.Identity().DB),
			))
			stop := StartRun(probe.Run)
			fr := MustSucceed(probe.Read(ctx, telem.TimeRangeMax, uint32(dataA)))
			stop()
			Expect(probe.Close(ctx)).To(Succeed())
			return fr.Get(uint32(dataA)).Len()
		}
		open := func(
			ctx SpecContext,
			key string,
			authority control.Authority,
		) *writer.Writer {
			GinkgoHelper()
			return MustSucceed(svc.Open(ctx, writer.Config{
				Keys:                     keysA,
				Start:                    10 * telem.SecondTS,
				Authorities:              []control.Authority{authority},
				EnableAutoCommit:         new(true),
				AutoIndexPersistInterval: 200 * telem.Millisecond,
				Sync:                     new(true),
				ControlSubject:           control.Subject{Key: key, Name: key},
			}))
		}
		write := func(w *writer.Writer, seconds ...telem.TimeStamp) bool {
			GinkgoHelper()
			return MustSucceed(w.Write(frame.NewMulti(keysA, []telem.Series{
				telem.NewSeriesSecondsTSV(seconds...),
				telem.NewSeries(make([]int64, len(seconds))),
			})))
		}

		It(
			"Should make the auto commits of a session that lost its clock durable "+
				"once its persist interval passes, before the next holder writes",
			func(ctx SpecContext) {
				holder := open(ctx, "holder", 100)
				Expect(write(holder, 10, 11, 12, 13)).To(BeTrue())
				taker := open(ctx, "taker", 200)
				Expect(stored(ctx)).To(BeZero())
				clock.Advance(200 * time.Millisecond)
				Expect(write(holder, 14)).To(BeFalse())
				Eventually(ctx, func() int64 { return stored(ctx) }).
					Should(Equal(int64(4)))
				Expect(taker.Close()).To(Succeed())
				Expect(holder.Close()).To(Succeed())
			},
		)
	})

	Describe("First error", func() {
		It(
			"Should answer a set authority after a failed write as authorized, with "+
				"the error of the write",
			func(ctx SpecContext) {
				w := MustSucceed(svc.NewStream(ctx, writer.Config{
					Keys:           keysA,
					Start:          10 * telem.SecondTS,
					Authorities:    []control.Authority{100},
					Sync:           new(true),
					ControlSubject: testSubject,
				}))
				sCtx, cancel := signal.Isolated()
				defer cancel()
				in, out := confluencetestutil.Attach(w, 1)
				w.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				in.Inlet() <- writer.Request{
					Command: writer.CommandWrite,
					Frame: frame.NewMulti(keysA, []telem.Series{
						telem.NewSeriesSecondsTSV(10, 11),
						telem.NewSeriesV[int64](1),
					}),
				}
				var res writer.Response
				Eventually(ctx, out.Outlet()).Should(Receive(&res))
				Expect(res.Err).To(MatchError(validate.ErrValidation))
				in.Inlet() <- writer.Request{
					Command: writer.CommandSetAuthority,
					Config: writer.Config{
						Authorities: []control.Authority{200},
					},
				}
				Eventually(ctx, out.Outlet()).Should(Receive(&res))
				Expect(res.Command).To(Equal(writer.CommandSetAuthority))
				Expect(res.Authorized).To(BeTrue())
				Expect(res.Err).To(MatchError(validate.ErrValidation))
				Expect(svc.ControlStates()).To(ConsistOf(
					HaveField("Authority", control.Authority(100)),
					HaveField("Authority", control.Authority(100)),
				))
				in.Close()
				Expect(sCtx.Wait()).To(MatchError(validate.ErrValidation))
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
