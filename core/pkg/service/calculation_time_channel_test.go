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
	"context"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// expectStarted waits until tsk answers its start command, and fails with the reason
// that a failed start gives.
func expectStarted(
	ctx context.Context,
	n testutil.Node,
	l *service.Layer,
	tsk *task.Task,
) {
	GinkgoHelper()
	Eventually(func(g Gomega) {
		var stat task.Status
		g.Expect(l.Status.NewRetrieve[task.StatusDetails]().
			Where(status.MatchOwners[task.StatusDetails](tsk.ResourceID())).
			Entry(&stat).
			Exec(ctx, n.DB)).To(Succeed())
		if stat.Variant == status.VariantError {
			StopTrying(stat.Message + ": " + stat.Description).Now()
		}
		g.Expect(stat.Message).To(Equal("Started task"))
	}, 10*time.Second).Should(Succeed())
}

var _ = Describe("Arc on the time channel of a calculation upgrade", func() {
	It("Should read the value of the sample whose time starts it", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		names := []string{"input_time", "doubled_time", "doubled", "input", "seen"}
		chs := storeV062(ctx, n, names, func(cs []channelv1.Channel) {
			for i := range cs[:2] {
				cs[i].DataType = telem.TimestampT
				cs[i].IsIndex = true
				cs[i].LocalIndex = cs[i].LocalKey
			}
			cs[2].LocalIndex = cs[1].LocalKey
			cs[2].Expression = "return input * 2"
			cs[3].LocalIndex = cs[0].LocalKey
		})
		key := storeArcV062(
			ctx,
			n,
			"func take() {t i64 ns} {\n\tseen = doubled\n}\ndoubled_time -> take()",
		)
		l := layer.Start(ctx, n)
		core := MustSucceed(l.Rack.RetrieveOrCreateEmbedded(
			ctx,
			fmt.Sprintf("Node %d", n.Identity.HostKey),
		))
		Expect(expressionOf(ctx, n, chs[1].Key())).To(Equal("return time.of(doubled)"))
		var tsk *task.Task
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
			tsk, err = l.Arc.NewWriter(tx).UpdateTask(
				ctx,
				key,
				arc.TaskUpdate{Rack: new(core.Key)},
			)
			return err
		})).To(Succeed())

		seen := chs[4].Key()
		streamer := MustSucceed(l.Framer.NewStreamer(ctx, framer.StreamerConfig{
			Keys:        channel.Keys{seen},
			SendOpenAck: true,
		}))
		requests, responses := confluencetestutil.Attach(streamer, 2)
		sCtx, cancel := signal.WithCancel(ctx)
		shutdown := signal.NewHardShutdown(sCtx, cancel)
		streamer.Flow(sCtx, confluence.CloseOutputInletsOnExit())
		DeferCleanup(func() {
			requests.Close()
			confluence.Drain(responses)
			Expect(shutdown.Close()).To(Succeed())
		})
		Eventually(responses.Outlet(), 5*time.Second).Should(Receive())

		open := func(keys ...channel.Key) *framer.Writer {
			GinkgoHelper()
			return MustSucceed(l.Framer.OpenWriter(ctx, framer.WriterConfig{
				Keys:           keys,
				Start:          telem.Now(),
				ControlSubject: control.Subject{Name: "person"},
			}))
		}
		command := DeferClose(open(l.Task.CommandChannelKey()))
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
		inputs := []channel.Key{chs[0].Key(), chs[3].Key()}
		w := DeferClose(open(inputs...))
		var value float32
		for range 5 {
			value++
			Expect(w.Write(frame.NewMulti(
				inputs,
				[]telem.Series{telem.NewSeriesV(telem.Now()), telem.NewSeriesV(value)},
			))).To(BeTrue())
			Eventually(responses.Outlet(), 5*time.Second).Should(Receive(WithTransform(
				func(res framer.StreamerResponse) (out []float32) {
					for _, series := range res.Frame.Get(seen).Series {
						out = append(out, series.Unmarshal[float32]()...)
					}
					return out
				},
				Equal([]float32{value * 2}),
			)))
			Consistently(responses.Outlet(), 100*time.Millisecond).ShouldNot(Receive())
		}
		send("stop")
	})
})
