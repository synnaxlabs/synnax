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
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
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
				IsIndex:  true,
				DataType: telem.TimestampT,
			},
			cesium.Channel{
				Key:      uint32(dataA),
				Index:    uint32(idxA),
				DataType: telem.Int64T,
			},
			cesium.Channel{
				Key:      uint32(idxB),
				IsIndex:  true,
				DataType: telem.TimestampT,
			},
			cesium.Channel{
				Key:      uint32(dataB),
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

		// openSyncGated opens a writer on a pointer log whose file syncs the spec can
		// hold or fail.
		openSyncGated := func(
			ctx SpecContext,
			failing bool,
		) (syncGatedFS, *confluence.Stream[relay.Response], *writer.Writer) {
			GinkgoHelper()
			gated := syncGatedFS{
				FS:      xfs.NewMem(),
				held:    &atomic.Bool{},
				failed:  &atomic.Bool{},
				release: make(chan struct{}),
			}
			// A failed log sync fails the log until a restart, so the DB's run and
			// close return it.
			stopped := Succeed()
			if failing {
				stopped = MatchError(errSyncFailed)
			}
			logDB := MustSucceed(cesium.Open(
				ctx,
				"db",
				cesium.WithFS(gated),
				cesium.WithPointerLog(),
			))
			DeferCleanup(func() { Expect(logDB.Close()).To(stopped) })
			StartRun(logDB.Run, stopped)
			Expect(logDB.CreateChannel(
				ctx,
				cesium.Channel{
					Key:      uint32(idxA),
					IsIndex:  true,
					DataType: telem.TimestampT,
				},
				cesium.Channel{
					Key:      uint32(dataA),
					Index:    uint32(idxA),
					DataType: telem.Int64T,
				},
			)).To(Succeed())
			writes := confluence.NewStream[relay.Response](1)
			logSvc := MustSucceed(writer.NewService(writer.ServiceConfig{
				TS:                logDB,
				Writes:            writes,
				RelayStopped:      make(chan struct{}),
				Clock:             clock,
				PointerLogEnabled: new(true),
			}))
			w := MustSucceed(logSvc.Open(ctx, writer.Config{
				Keys:                     keysA,
				Start:                    10 * telem.SecondTS,
				AutoIndexPersistInterval: writer.AlwaysIndexPersistOnAutoCommit,
				Sync:                     new(true),
				ControlSubject:           testSubject,
			}))
			return gated, writes, w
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
			"Should send an auto commit write to streamers before its sync",
			func(ctx SpecContext) {
				gated, writes, w := openSyncGated(ctx, false)
				release := sync.OnceFunc(func() { close(gated.release) })
				DeferCleanup(release)
				// The first write of a stretch waits for the log. A writer that syncs
				// returns once the sync of its write has returned.
				write(w, 10)
				Eventually(writes.Outlet()).Should(Receive())
				gated.held.Store(true)
				written := make(chan struct{})
				go func() {
					defer GinkgoRecover()
					defer close(written)
					write(w, 11)
				}()
				Eventually(writes.Outlet()).Should(Receive())
				release()
				Eventually(written).Should(BeClosed())
				Expect(w.Close()).To(Succeed())
			},
		)

		It(
			"Should send an auto commit write to streamers when its sync fails",
			func(ctx SpecContext) {
				gated, writes, w := openSyncGated(ctx, true)
				write(w, 10)
				Eventually(writes.Outlet()).Should(Receive())
				gated.failed.Store(true)
				Expect(w.Write(frame.NewMulti(keysA, []telem.Series{
					telem.NewSeriesSecondsTSV(11),
					telem.NewSeries([]int64{0}),
				}))).Error().To(MatchError(errSyncFailed))
				Eventually(writes.Outlet()).Should(Receive())
				Expect(w.Close()).To(MatchError(errSyncFailed))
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
				Eventually(out.Outlet()).Should(Receive(&res))
				Expect(res.Err).To(MatchError(validate.ErrValidation))
				in.Inlet() <- writer.Request{
					Command: writer.CommandSetAuthority,
					Config: writer.Config{
						Authorities: []control.Authority{200},
					},
				}
				Eventually(out.Outlet()).Should(Receive(&res))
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

var errSyncFailed = errors.New("sync failed")

// syncGatedFS holds each file sync until release closes, once held is set. Each sync
// fails with errSyncFailed once failed is set.
type syncGatedFS struct {
	xfs.FS
	held    *atomic.Bool
	failed  *atomic.Bool
	release chan struct{}
}

func (g syncGatedFS) Open(name string, flag int) (xfs.File, error) {
	f, err := g.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	return syncGatedFile{File: f, fs: g}, nil
}

func (g syncGatedFS) Sub(name string) (xfs.FS, error) {
	sub, err := g.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return syncGatedFS{FS: sub, held: g.held, failed: g.failed, release: g.release}, nil
}

type syncGatedFile struct {
	xfs.File
	fs syncGatedFS
}

func (f syncGatedFile) Sync() error {
	if f.fs.held.Load() {
		<-f.fs.release
	}
	if f.fs.failed.Load() {
		return errSyncFailed
	}
	return f.File.Sync()
}
