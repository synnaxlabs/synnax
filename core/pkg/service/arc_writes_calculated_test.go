// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Arc that writes a calculated channel", func() {
	It("Should give a stream its stamps and those of the calculation", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		l := layer.Start(ctx, n)
		sent := channel.Channel{Handle: "sent", DataType: telem.TimestampT}
		trigger := channel.Channel{
			Handle:   "trigger",
			DataType: telem.Uint8T,
			Virtual:  true,
		}
		calc := calculation.Calculation{Expression: "return sent"}
		a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Name: "writer",
			Source: arc.Source{Variant: arc.TextSource{Text: text.Text{
				Raw: "func stamp() {v u8} {\n\tderived = 5ns\n}\ntrigger -> stamp()",
			}}},
		}}}
		var output channel.Channel
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			w := l.Channel.NewWriter(tx)
			if err := w.Create(ctx, &sent); err != nil {
				return err
			}
			if err := w.Create(ctx, &trigger); err != nil {
				return err
			}
			outputs, err := l.Calculation.NewWriter(tx).CreateOutput(
				ctx,
				&calc,
				channel.Channel{Handle: "derived", Virtual: true},
			)
			if err != nil {
				return err
			}
			output = outputs[0]
			return l.Arc.NewWriter(tx).Create(ctx, &a)
		})).To(Succeed())
		Expect(output.DataType).To(Equal(telem.TimestampT))
		responses := svctestutil.OpenStreamer(ctx, l.Framer, output.Key())

		stop := startArc(ctx, n, l, a.Base().Key)
		inputs := DeferClose(MustSucceed(l.Framer.OpenWriter(ctx, framer.WriterConfig{
			Keys:           channel.Keys{sent.Key(), trigger.Key()},
			Start:          telem.Now(),
			ArrivalTimed:   new(true),
			ControlSubject: control.Subject{Name: "person"},
		})))
		// got holds the stamps that the stream gave.
		var got []telem.TimeStamp
		collect := func(res framer.StreamerResponse) []telem.TimeStamp {
			for _, series := range res.Frame.Get(output.Key()).Series {
				got = append(got, series.Unmarshal[telem.TimeStamp]()...)
			}
			return got
		}
		for range 10 {
			now := telem.Now()
			Expect(inputs.Write(frame.NewMulti(
				channel.Keys{sent.Key(), trigger.Key()},
				[]telem.Series{telem.NewSeriesV(now), telem.NewSeriesV[uint8](1)},
			))).To(BeTrue())
			Eventually(responses.Outlet(), 5*time.Second).Should(Receive(
				WithTransform(collect, ContainElements(telem.TimeStamp(5), now)),
			))
		}
		stop()
	})
})
