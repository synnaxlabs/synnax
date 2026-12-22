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
	"time"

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

var _ = Describe("Check: a stream of an index beside a live calculation", func() {
	It("Should give each stamp of the index once to a streamer that does not ask for "+
		"the calculation", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		cfg := newFramerConfig(ctx, n)
		svc := MustOpen(framer.OpenService(ctx, cfg))
		StartRun(svc.Run)
		create := func(ch *channel.Channel) {
			GinkgoHelper()
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return cfg.Channel.NewWriter(tx).Create(ctx, ch)
			})).To(Succeed())
		}
		idx := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		create(&idx)
		data := channel.Channel{
			Name:       UniqueChannelName(),
			DataType:   telem.Float32T,
			LocalIndex: idx.LocalKey,
		}
		create(&data)
		calc := MustSucceed(calctestutil.Creator{
			DB:          n.DB,
			Channel:     cfg.Channel,
			Calculation: cfg.Calculation,
		}.Create(ctx, calctestutil.Calculation{
			Name:       UniqueChannelName(),
			DataType:   telem.Float32T,
			Expression: "return " + data.Name + " * 2",
		}))
		sCtx, cancel := signal.Isolated()
		DeferCleanup(cancel)
		type streamer = confluence.Outlet[framer.StreamerResponse]
		open := func(keys ...channel.Key) streamer {
			GinkgoHelper()
			s := MustSucceed(svc.NewStreamer(ctx, framer.StreamerConfig{
				Keys:        keys,
				SendOpenAck: true,
			}))
			inlet, outlet := confluencetestutil.Attach(s, 100)
			s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			Eventually(outlet.Outlet()).Should(Receive())
			DeferCleanup(func() {
				inlet.Close()
				confluence.Drain(outlet)
			})
			return outlet
		}
		// Another user views the calculation, so it runs.
		viewer := open(calc.Key())
		script := open(idx.Key(), data.Key())
		keys := channel.Keys{idx.Key(), data.Key()}
		w := MustSucceed(svc.OpenWriter(ctx, framer.WriterConfig{
			Start:          telem.SecondTS,
			Keys:           keys,
			ControlSubject: testSubject,
		}))
		for i := range 3 {
			first := telem.TimeStamp(2*i + 1)
			Expect(w.Write(frame.NewMulti(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(first, first+1),
				telem.NewSeriesV[float32](1, 2),
			}))).To(BeTrue())
			Eventually(viewer.Outlet()).Should(Receive())
		}
		Expect(w.Close()).To(Succeed())
		var stamps, values int64
		for values < 6 {
			var res framer.StreamerResponse
			Eventually(script.Outlet()).Should(Receive(&res))
			stamps += res.Frame.Get(idx.Key()).Len()
			values += res.Frame.Get(data.Key()).Len()
		}
		Expect(stamps).To(Equal(values))
		Consistently(script.Outlet(), 50*time.Millisecond).ShouldNot(Receive())
	})
})
