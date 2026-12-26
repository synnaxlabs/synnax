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
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Session sync and errors", func() {
	var (
		fs    *fault.FS
		db    *cesium.DB
		svc   *writer.Service
		dataA = channel.NewKey(1, 1)
		dataB = channel.NewKey(1, 2)
		keysA = channel.Keys{dataA}
	)
	BeforeEach(func(ctx SpecContext) {
		fs = MustSucceed(fault.New(fault.Config{}))
		db = MustOpenContext(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs),
			cesium.WithClockKeys(newClockKeys),
		))
		StartRun(db.Run)
		db.SetRecordedClocks(nil)
		svc = MustSucceed(writer.NewService(writer.ServiceConfig{
			TS:           db,
			Writes:       confluence.NewStream[relay.Response](100),
			RelayStopped: make(chan struct{}),
			Clock:        timetestutil.NewClock(time.Unix(0, 0)),
		}))
		tdb := &testDB{DB: db}
		Expect(tdb.CreateChannel(
			ctx,
			storedChannel(dataA),
			storedChannel(dataB),
		)).To(Succeed())
		svc.SetChannelResolver(tdb)
	})
	// durable returns the number of samples of key that a DB opened on a crash image of
	// the files sees, as a restart after a crash would.
	durable := func(ctx SpecContext, key channel.Key) int64 {
		GinkgoHelper()
		probe := MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(MustSucceed(fs.Crash(fault.CrashConfig{}))),
			cesium.WithIdentity(db.Identity().DB),
		))
		defer func() { Expect(probe.Close(ctx)).To(Succeed()) }()
		return MustSucceed(probe.Read(ctx, telem.TimeRangeMax, uint32(key))).
			Get(uint32(key)).Len()
	}
	It("Should make the controlled groups of a partly refused write durable when "+
		"every auto commit syncs", func(ctx SpecContext) {
		holder := MustSucceed(svc.Open(ctx, writer.Config{
			ControlSubject: control.Subject{Key: "holder", Name: "holder"},
			Keys:           channel.Keys{dataB},
			Start:          10 * telem.SecondTS,
			Authorities:    []control.Authority{200},
		}))
		all := channel.Keys{dataA, dataB}
		w := MustSucceed(svc.Open(ctx, writer.Config{
			ControlSubject:           control.Subject{Key: "writer", Name: "writer"},
			Keys:                     all,
			TimeGroups:               []channel.Keys{{dataA}, {dataB}},
			Start:                    10 * telem.SecondTS,
			Authorities:              []control.Authority{100},
			EnableAutoCommit:         new(true),
			AutoIndexPersistInterval: writer.AlwaysIndexPersistOnAutoCommit,
			Sync:                     new(true),
		}))
		Expect(w.Write(clockedFrame(w, all, 10, 11))).To(BeFalse())
		Expect(durable(ctx, dataA)).To(Equal(int64(2)))
		Expect(durable(ctx, dataB)).To(BeZero())
		Expect(w.Close()).To(Succeed())
		Expect(holder.Close()).To(Succeed())
	})

	It("Should make the commit of an end of domain durable when the writer does not "+
		"auto commit", func(ctx SpecContext) {
		w := MustSucceed(svc.Open(ctx, writer.Config{
			ControlSubject:   testSubject,
			Keys:             keysA,
			Start:            10 * telem.SecondTS,
			EnableAutoCommit: new(false),
			Sync:             new(true),
		}))
		Expect(w.Write(clockedFrame(w, keysA, 10, 11))).To(BeTrue())
		Expect(w.EndDomain(clocksOf(w, keysA))).To(BeTrue())
		Expect(durable(ctx, dataA)).To(Equal(int64(2)))
		Expect(w.Close()).To(Succeed())
	})

	It("Should send the error of the failed writes of an async writer once",
		func(ctx SpecContext) {
			stream, clocks := MustSucceed2(svc.NewTimedStream(ctx, writer.Config{
				ControlSubject: testSubject,
				Keys:           keysA,
				Start:          10 * telem.SecondTS,
			}))
			// frameOf returns a frame of two times and the given samples.
			frameOf := func(values ...int64) frame.Frame {
				return frame.NewMulti(
					channel.Keys{clocks[dataA], dataA},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(10, 11),
						telem.NewSeriesV(values...),
					},
				)
			}
			sCtx, cancel := signal.Isolated()
			DeferCleanup(cancel)
			requests, responses := confluencetestutil.Attach(stream, 10)
			stream.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			requests.Inlet() <- writer.Request{
				Command: writer.CommandWrite,
				Frame:   frameOf(1),
			}
			for range 3 {
				requests.Inlet() <- writer.Request{
					Command: writer.CommandWrite,
					Frame:   frameOf(1, 2),
				}
			}
			requests.Inlet() <- writer.Request{Command: writer.CommandCommit}
			var res writer.Response
			Eventually(ctx, responses.Outlet()).Should(Receive(&res))
			Expect(res.Command).To(Equal(writer.CommandWrite))
			Expect(res.Err).To(MatchError(validate.ErrValidation))
			// The commit answers next, so no later write sent the error again.
			Eventually(ctx, responses.Outlet()).Should(Receive(&res))
			Expect(res.Command).To(Equal(writer.CommandCommit))
			Expect(res.Err).To(MatchError(validate.ErrValidation))
			requests.Close()
			confluence.Drain(responses)
			Expect(sCtx.Wait()).To(MatchError(validate.ErrValidation))
		})
})
