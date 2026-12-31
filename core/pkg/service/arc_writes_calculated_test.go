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
	"fmt"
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
	"github.com/synnaxlabs/synnax/pkg/service/task"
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
		core := MustSucceed(l.Rack.RetrieveOrCreateEmbedded(
			ctx,
			fmt.Sprintf("Node %d", n.Identity.HostKey),
		))
		sent := channel.Channel{Handle: "sent", DataType: telem.TimestampT}
		trigger := channel.Channel{
			Handle:     "trigger",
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
		var tsk *task.Task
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
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
			tsk, err = l.Arc.NewWriter(tx).UpdateTask(
				ctx,
				a.Base().Key,
				arc.TaskUpdate{Rack: new(core.Key)},
			)
			return err
		})).To(Succeed())

		responses := svctestutil.OpenStreamer(ctx, l.Framer, output.Key())

		open := func(arrivalTimed bool, keys ...channel.Key) *framer.Writer {
			GinkgoHelper()
			return MustSucceed(l.Framer.OpenWriter(ctx, framer.WriterConfig{
				Keys:           keys,
				Start:          telem.Now(),
				ArrivalTimed:   new(arrivalTimed),
				ControlSubject: control.Subject{Name: "person"},
			}))
		}
		// The command channel is virtual, so it has no stored time.
		command := open(false, l.Task.CommandChannelKey())
		send := func(kind string) {
			GinkgoHelper()
			Expect(command.Write(frame.NewUnary(
				l.Task.CommandChannelKey(),
				MustSucceed(telem.NewJSONSeriesV(
					task.Command{Task: tsk.Key, Type: kind, Key: kind},
				)),
			))).To(BeTrue())
		}
		send("start")
		expectStarted(ctx, n, l, tsk)
		inputs := DeferClose(open(true, sent.Key(), trigger.Key()))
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
		send("stop")
		Expect(command.Close()).To(Succeed())
	})
})
