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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/writer"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the end of the domain of a clock that storage picked", func() {
	It("Should store the late samples of another session before the samples that the "+
		"writer wrote after the end", func(ctx SpecContext) {
		n, channels, writers := openServices(ctx)
		free := channel.Channel{Name: UniqueChannelName(), DataType: telem.Int64T}
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Create(ctx, &free)
		})).To(Succeed())
		clock := channel.Key(freeClock)
		timed := func(clock channel.Key, at telem.TimeStamp, value int64) frame.Frame {
			return frame.NewMulti(
				[]channel.Key{clock, free.Key()},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(at, at+1),
					telem.NewSeriesV(value, value+1),
				},
			)
		}
		w := MustSucceed(writers.Open(ctx, writer.Config{
			ControlSubject:   testSubject,
			Keys:             channel.Keys{free.Key()},
			Start:            10 * telem.SecondTS,
			EnableAutoCommit: new(false),
			Sync:             new(true),
		}))
		Expect(w.Write(timed(clock, 10, 1))).To(BeTrue())
		MustCommit(w)
		Expect(w.EndDomain(channel.Keys{clock})).To(BeTrue())
		Expect(w.Write(timed(clock, 20, 5))).To(BeTrue())
		MustCommit(w)
		late := control.Subject{Key: "late", Name: "late"}
		s, picked := MustSucceed2(writers.NewTimedStream(ctx, writer.Config{
			ControlSubject: late,
			Keys:           channel.Keys{free.Key()},
			Start:          12 * telem.SecondTS,
			Mode:           writer.ModePersistOnly,
		}))
		sCtx, cancel := signal.Isolated()
		defer cancel()
		in, out := confluencetestutil.Attach(s, 10)
		s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
		in.Inlet() <- writer.Request{
			Command: writer.CommandWrite,
			Frame:   timed(picked[free.Key()], 12, 3),
		}
		in.Close()
		Eventually(out.Outlet()).Should(BeClosed())
		Expect(sCtx.Wait()).To(Succeed())
		Expect(w.Close()).To(Succeed())
		stored := MustSucceed(n.Storage.TS.Read(
			ctx, telem.TimeRangeMax, cesium.ChannelKey(free.Key()),
		)).Get(cesium.ChannelKey(free.Key()))
		Expect(DataOf(stored)).To(
			Equal(telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6).Data),
		)
	})
})
