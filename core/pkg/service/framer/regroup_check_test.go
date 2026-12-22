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
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/node"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// average is a running average with no reset.
var average = channel.Operation{Type: channel.OperationTypeAvg}

var _ = Describe("Live calculations while another stream changes", func() {
	DescribeTable("Should give a stream each value of its calculation",
		func(ctx SpecContext, openBefore, openDuring, closeDuring bool, operations ...channel.Operation) {
			const samples = 600
			var (
				n       = testutil.NewNode(ctx)
				cfg     = newFramerConfig(ctx, n)
				svc     = MustOpen(framer.OpenService(ctx, cfg))
				create = func(ch channel.Channel) channel.Channel {
					GinkgoHelper()
					Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
						return cfg.Channel.NewWriter(tx).Create(ctx, &ch)
					})).To(Succeed())
					return ch
				}
			)
			StartRun(svc.Run)
			index := create(channel.Channel{
				Name: "regroup_time", DataType: telem.TimestampT, IsIndex: true,
			})
			in := create(channel.Channel{
				Name: "regroup_in", DataType: telem.Float32T,
				LocalIndex: index.LocalKey,
			})
			doubled := create(channel.Channel{
				Name: "regroup_doubled", DataType: telem.Float32T, Virtual: true,
				Leaseholder: node.KeyFree, Expression: "return regroup_in * 2",
				Operations: operations,
			})
			sibling := create(channel.Channel{
				Name: "regroup_sibling", DataType: telem.Float32T, Virtual: true,
				Leaseholder: node.KeyFree, Expression: "return regroup_in + 7",
			})
			open := func(key channel.Key) (
				confluence.Outlet[framer.StreamerResponse], func(),
			) {
				s := MustSucceed(svc.NewStreamer(ctx, framer.StreamerConfig{
					Keys: channel.Keys{key}, SendOpenAck: true,
				}))
				sCtx, cancel := signal.Isolated()
				inlet, outlet := confluence.Attach(s, 100, 100)
				s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				Eventually(outlet.Outlet()).Should(Receive())
				return outlet, func() {
					inlet.Close()
					for range outlet.Outlet() {
					}
					cancel()
				}
			}
			var closeOther func()
			if openBefore {
				_, closeOther = open(sibling.Key())
			}
			outlet, closeStream := open(doubled.Key())
			w := MustSucceed(svc.OpenWriter(ctx, framer.WriterConfig{
				Start:          telem.SecondTS,
				Keys:           channel.Keys{index.Key(), in.Key()},
				ControlSubject: control.Subject{Name: "test_writer"},
			}))
			changed := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(changed)
				time.Sleep(200 * time.Millisecond)
				if openDuring {
					_, closeOther = open(sibling.Key())
				}
				if closeDuring {
					closeOther()
				}
			}()
			got := make(map[float32]int)
			var order []float32
			take := func(res framer.StreamerResponse) {
				for _, s := range res.Frame.Get(doubled.Key()).Series {
					for _, v := range s.Unmarshal[float32]() {
						got[v]++
						order = append(order, v)
					}
				}
			}
			for i := range samples {
				Expect(w.Write(frame.NewMulti(
					channel.Keys{index.Key(), in.Key()},
					[]telem.Series{
						telem.NewSeriesV(telem.TimeStamp(i+1) * telem.SecondTS),
						telem.NewSeriesV(float32(i + 1)),
					},
				))).To(BeTrue())
				until := time.After(time.Millisecond)
				for waiting := true; waiting; {
					select {
					case res := <-outlet.Outlet():
						take(res)
					case <-until:
						waiting = false
					}
				}
			}
			Eventually(changed, 20*time.Second).Should(BeClosed())
			for idle := false; !idle && len(got) < samples; {
				select {
				case res := <-outlet.Outlet():
					take(res)
				case <-time.After(5 * time.Second):
					idle = true
				}
			}
			Expect(w.Close()).To(Succeed())
			closeStream()
			if closeOther != nil && !closeDuring {
				closeOther()
			}
			if len(operations) > 0 {
				falls := 0
				for i := 1; i < len(order); i++ {
					if order[i] < order[i-1] {
						falls++
						println("DUMP the average falls from", fmt.Sprint(order[i-1]), "to", fmt.Sprint(order[i]))
					}
				}
				println("DUMP average:", len(order), "values, last", fmt.Sprint(order[len(order)-1]), "for 601, falls", falls)
				Expect(falls).To(BeZero())
				Expect(order[len(order)-1]).To(Equal(float32(samples + 1)))
				return
			}
			var lost []int
			for i := range samples {
				if got[float32(2*(i+1))] == 0 {
					lost = append(lost, i+1)
				}
			}
			println("DUMP lost", len(lost), "of", samples, fmt.Sprint(lost))
			Expect(lost).To(BeEmpty(), "%d of %d values never came", len(lost), samples)
		},
		Entry("with no other stream", SpecTimeout(time.Minute), false, false, false),
		Entry("with another stream open", SpecTimeout(time.Minute), true, false, false),
		Entry("when another stream opens", SpecTimeout(time.Minute), false, true, false),
		Entry("when another stream closes", SpecTimeout(time.Minute), true, false, true),
		Entry("average, no other stream", SpecTimeout(time.Minute), false, false, false, average),
		Entry("average, another opens", SpecTimeout(time.Minute), false, true, false, average),
		Entry("average, another closes", SpecTimeout(time.Minute), true, false, true, average),
	)
})
