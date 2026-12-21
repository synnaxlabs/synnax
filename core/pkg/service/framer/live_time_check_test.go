// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the time of a calculation on a live channel", func() {
	// A log drops a sample with no time, and a plot draws it nowhere.
	DescribeTable("Should stream a time for each sample of the calculation",
		func(ctx SpecContext, indexed bool, chain int) {
			n := testutil.NewNode(ctx)
			cfg := newFramerConfig(ctx, n)
			svc := MustOpen(framer.OpenService(ctx, cfg))
			StartRun(svc.Run)
			creator := calctestutil.Creator{
				DB:          n.DB,
				Channel:     cfg.Channel,
				Calculation: cfg.Calculation,
			}
			create := func(ch *channel.Channel) {
				GinkgoHelper()
				Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return cfg.Channel.NewWriter(tx).Create(ctx, ch)
				})).To(Succeed())
			}
			live := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			var (
				keys   channel.Keys
				series []telem.Series
			)
			if indexed {
				idx := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.TimestampT,
					IsIndex:  true,
					Virtual:  true,
				}
				create(&idx)
				live.LocalIndex = idx.LocalKey
				keys = append(keys, idx.Key())
				series = append(series, telem.NewSeriesSecondsTSV(1, 2))
			}
			create(&live)
			keys = append(keys, live.Key())
			series = append(series, telem.NewSeriesV[float32](1, 2))
			calc := live
			for range chain {
				calc = MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Float32T,
					Expression: "return " + calc.Name + " + 1",
				}))
			}
			s := MustSucceed(svc.NewStreamer(ctx, framer.StreamerConfig{
				Keys:        channel.Keys{calc.Key()},
				SendOpenAck: true,
			}))
			sCtx, cancel := signal.Isolated()
			defer cancel()
			inlet, outlet := confluencetestutil.Attach(s)
			s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			Eventually(outlet.Outlet()).Should(Receive())
			w := MustSucceed(svc.OpenWriter(ctx, framer.WriterConfig{
				Start:          telem.SecondTS,
				Keys:           keys,
				ControlSubject: testSubject,
			}))
			Expect(w.Write(frame.NewMulti(keys, series))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
			var res framer.StreamerResponse
			Eventually(outlet.Outlet()).Should(Receive(&res))
			inlet.Close()
			Eventually(outlet.Outlet()).Should(BeClosed())
			out := res.Frame.Get(calc.Key()).Series
			Expect(out).To(HaveLen(1))
			Expect(out[0].Len()).To(Equal(int64(2)))
			// A series on no clock has only the time range of its write.
			if out[0].Clock == 0 {
				Expect(out[0].TimeRange.IsZero()).To(BeFalse())
				return
			}
			time := res.Frame.Get(channel.Key(out[0].Clock)).Series
			Expect(time).To(HaveLen(1))
			Expect(time[0].DataType).To(Equal(telem.TimestampT))
			Expect(time[0].AlignmentBounds()).To(Equal(out[0].AlignmentBounds()))
		},
		Entry("with no index", false, 1),
		Entry("with a virtual index", true, 1),
		Entry("with a virtual index, through another calculation", true, 2),
	)
})
