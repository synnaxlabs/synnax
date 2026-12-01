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
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Session sync and errors", func() {
	var (
		fs    *xfs.MemFS
		db    *cesium.DB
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
		svc = MustSucceed(writer.NewService(writer.ServiceConfig{
			TS:           db,
			Writes:       confluence.NewStream[relay.Response](100),
			RelayStopped: make(chan struct{}),
			Clock:        timetestutil.NewClock(time.Unix(0, 0)),
		}))
	})
	// durable returns the number of samples of key that a DB opened on the same files
	// sees, as a restart after a crash would.
	durable := func(ctx SpecContext, key channel.Key) int64 {
		GinkgoHelper()
		probe := MustSucceed(cesium.Open(ctx, "db", cesium.WithFS(fs)))
		defer func() { Expect(probe.Close()).To(Succeed()) }()
		return MustSucceed(probe.Read(ctx, telem.TimeRangeMax, uint32(key))).
			Get(uint32(key)).Len()
	}
	// frameA returns two samples of the channels of index A.
	frameA := func() frame.Frame {
		return frame.NewMulti(keysA, []telem.Series{
			telem.NewSeriesSecondsTSV(10, 11),
			telem.NewSeriesV[int64](1, 2),
		})
	}

	It("Should make the controlled groups of a partly refused write durable when "+
		"every auto commit syncs", func(ctx SpecContext) {
		holder := MustSucceed(svc.Open(ctx, writer.Config{
			ControlSubject: control.Subject{Key: "holder", Name: "holder"},
			Keys:           channel.Keys{idxB, dataB},
			Start:          10 * telem.SecondTS,
			Authorities:    []control.Authority{200},
		}))
		all := channel.Keys{idxA, dataA, idxB, dataB}
		w := MustSucceed(svc.Open(ctx, writer.Config{
			ControlSubject:           control.Subject{Key: "writer", Name: "writer"},
			Keys:                     all,
			Start:                    10 * telem.SecondTS,
			Authorities:              []control.Authority{100},
			EnableAutoCommit:         new(true),
			AutoIndexPersistInterval: writer.AlwaysIndexPersistOnAutoCommit,
			Sync:                     new(true),
		}))
		Expect(w.Write(frame.NewMulti(all, []telem.Series{
			telem.NewSeriesSecondsTSV(10, 11),
			telem.NewSeriesV[int64](1, 2),
			telem.NewSeriesSecondsTSV(10, 11),
			telem.NewSeriesV[int64](3, 4),
		}))).To(BeFalse())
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
		Expect(w.Write(frameA())).To(BeTrue())
		Expect(w.EndDomain(channel.Keys{idxA})).To(BeTrue())
		Expect(durable(ctx, dataA)).To(Equal(int64(2)))
		Expect(w.Close()).To(Succeed())
	})

	It("Should send the error of the failed writes of an async writer once",
		func(ctx SpecContext) {
			stream := MustSucceed(svc.NewStream(ctx, writer.Config{
				ControlSubject: testSubject,
				Keys:           keysA,
				Start:          10 * telem.SecondTS,
			}))
			sCtx, cancel := signal.Isolated()
			DeferCleanup(cancel)
			requests, responses := confluencetestutil.Attach(stream, 10)
			stream.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			requests.Inlet() <- writer.Request{
				Command: writer.CommandWrite,
				Frame: frame.NewMulti(keysA, []telem.Series{
					telem.NewSeriesSecondsTSV(10, 11),
					telem.NewSeriesV[int64](1),
				}),
			}
			for range 3 {
				requests.Inlet() <- writer.Request{
					Command: writer.CommandWrite,
					Frame:   frameA(),
				}
			}
			requests.Inlet() <- writer.Request{Command: writer.CommandCommit}
			var res writer.Response
			Eventually(responses.Outlet()).Should(Receive(&res))
			Expect(res.Command).To(Equal(writer.CommandWrite))
			Expect(res.Err).To(MatchError(validate.ErrValidation))
			// The commit answers next, so no later write sent the error again.
			Eventually(responses.Outlet()).Should(Receive(&res))
			Expect(res.Command).To(Equal(writer.CommandCommit))
			Expect(res.Err).To(MatchError(validate.ErrValidation))
			requests.Close()
			confluence.Drain(responses)
			Expect(sCtx.Wait()).To(MatchError(validate.ErrValidation))
		})
})
