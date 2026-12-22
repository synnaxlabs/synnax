// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation_test

import (
	"fmt"
	"slices"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	calcgraph "github.com/synnaxlabs/synnax/pkg/service/channel/calculation/graph"
	"github.com/synnaxlabs/synnax/pkg/service/framer/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/node"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: live calculations on wide source frames", func() {
	DescribeTable(
		"Should give the values of a small frame",
		func(
			ctx SpecContext,
			place func(fillers int) int,
		) {
			dist := testutil.NewNode(ctx)
			MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: dist.DB}))
			statusSvc := MustOpen(
				status.OpenService(ctx, status.ServiceConfig{DB: dist.DB}),
			)
			channelSvc := MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
				Channel: dist.Channel,
				DB:      dist.DB,
				HostKey: dist.Identity.HostKey,
				Status:  statusSvc,
			}))
			writerSvc := MustSucceed(writer.NewService(writer.ServiceConfig{
				DB: dist.DB, Framer: dist.Framer, Channel: channelSvc,
			}))
			graph := MustOpen(calcgraph.Open(ctx, calcgraph.Config{
				DB: dist.DB, Channel: channelSvc, Status: statusSvc,
			}))
			c := MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
				DB:           dist.DB,
				Framer:       dist.Framer,
				Writer:       writerSvc,
				Channel:      channelSvc,
				ChannelGraph: graph,
			}))
			create := func(chs ...channel.Channel) []channel.Channel {
				GinkgoHelper()
				Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).CreateMany(ctx, &chs)
				})).To(Succeed())
				return chs
			}
			indexes := create(
				channel.Channel{
					Name:     "wide_time",
					DataType: telem.TimestampT,
					IsIndex:  true,
				},
				channel.Channel{
					Name: "wide_held_time", DataType: telem.TimestampT, IsIndex: true,
				},
			)
			chs := []channel.Channel{
				{
					Name:       "wide_in",
					DataType:   telem.Float32T,
					LocalIndex: indexes[0].LocalKey,
				},
				{
					Name:       "wide_same",
					DataType:   telem.Float32T,
					LocalIndex: indexes[0].LocalKey,
				},
				{
					Name:       "wide_held",
					DataType:   telem.Float32T,
					LocalIndex: indexes[1].LocalKey,
				},
			}
			for i := range 400 {
				chs = append(chs, channel.Channel{
					Name:       fmt.Sprintf("wide_filler_%d", i),
					DataType:   telem.Float32T,
					LocalIndex: indexes[0].LocalKey,
				})
			}
			chs = create(chs...)
			in, same, held, fillers := chs[0], chs[1], chs[2], chs[3:]
			names := make(map[channel.Key]string)
			factors := make(map[channel.Key]float32)
			calc := func(name, expression string, factor float32) channel.Key {
				GinkgoHelper()
				ch := create(channel.Channel{
					Name:        name,
					DataType:    telem.Float32T,
					Virtual:     true,
					Leaseholder: node.KeyFree,
					Expression:  "return " + expression,
				})[0]
				names[ch.Key()], factors[ch.Key()] = name, factor
				return ch.Key()
			}
			var (
				double     = calc("double", "wide_in * 2", 2)
				nested     = calc("nested", "double * 3", 6)
				sameIndex  = calc("same_index", "wide_in + wide_same", 11)
				joined     = calc("joined", "wide_in + wide_held", 101)
				joinedCalc = calc("joined_calc", "double + wide_held", 102)
				sameCalc   = calc("same_calc", "double + wide_same", 12)
				wrong      []string
				cases      int
				from       = 10.0
				small      = make(map[string][]float32)
			)
			for _, set := range []channel.Keys{
				{double},
				{nested},
				{joined},
				{joinedCalc},
				{joinedCalc, nested},
				{sameCalc},
				{double, nested, sameIndex, joined, joinedCalc, sameCalc},
			} {
				label := make([]string, len(set))
				for i, key := range set {
					label[i] = names[key]
				}
				for _, entries := range []int{
					5, 100, 115, 116, 117, 118, 119, 120, 121, 122, 123, 124, 125, 126, 127,
					128, 129, 130, 300,
				} {
					cases++
					from += 10
					inputs := channel.Keys{
						indexes[0].Key(),
						in.Key(),
						same.Key(),
						indexes[1].Key(),
						held.Key(),
					}
					count := entries - len(inputs)
					at := place(count)
					keys := make(channel.Keys, 0, entries)
					for _, ch := range fillers[:at] {
						keys = append(keys, ch.Key())
					}
					keys = append(keys, inputs...)
					for _, ch := range fillers[at:count] {
						keys = append(keys, ch.Key())
					}
					rm := c.OpenRequestManager()
					Expect(rm.Set(ctx, set)).To(Succeed())
					sCtx, cancel := signal.Isolated()
					DeferCleanup(cancel)
					w := MustSucceed(dist.Framer.OpenWriter(ctx, framer.WriterConfig{
						Start: telem.TimeStamp(
							from * float64(telem.SecondTS),
						),
						Keys: keys,
					}))
					s := MustSucceed(dist.Framer.NewStreamer(framer.StreamerConfig{
						Keys: set, SendOpenAck: new(true),
					}))
					_, outlet := confluence.Attach(s, 1, 100)
					s.Flow(sCtx)
					Eventually(outlet.Outlet()).Should(Receive())
					var stored []float32
					got := make(map[channel.Key][]float32)
					for step := range 3 {
						times := make([]telem.TimeStamp, 2)
						values := make([]float32, 2)
						for i := range times {
							n := float64(2*step + i)
							times[i] = telem.TimeStamp(
								(from + n) * float64(telem.SecondTS),
							)
							values[i] = float32(n + 1)
						}
						stored = append(stored, values...)
						series := make([]telem.Series, len(keys))
						for i, key := range keys {
							switch key {
							case indexes[0].Key(), indexes[1].Key():
								series[i] = telem.NewSeries(times)
							case held.Key():
								series[i] = telem.NewSeriesV(
									100*values[0],
									100*values[1],
								)
							case same.Key():
								series[i] = telem.NewSeriesV(10*values[0], 10*values[1])
							default:
								series[i] = telem.NewSeries(values)
							}
						}
						Expect(w.Write(frame.NewMulti(keys, series))).To(BeTrue())
					}
					limit := time.After(time.Second)
					for done := false; !done; {
						select {
						case res := <-outlet.Outlet():
							for _, key := range set {
								for _, d := range res.Frame.Get(key).Series {
									got[key] = append(
										got[key],
										d.Unmarshal[float32]()...)
								}
							}
							if !slices.ContainsFunc(set, func(key channel.Key) bool {
								return len(got[key]) < len(stored)
							}) {
								limit = time.After(20 * time.Millisecond)
							}
						case <-limit:
							done = true
						}
					}
					Expect(rm.Close(ctx)).To(Succeed())
					Expect(w.Close()).To(Succeed())
					cancel()
					for _, key := range set {
						name := strings.Join(label, " ") + "] " + names[key]
						if entries == 5 {
							small[name] = got[key]
							println("SMALL [" + name + " " + fmt.Sprint(got[key]))
						}
						want := make([]float32, len(stored))
						for i, v := range stored {
							want[i] = factors[key] * v
						}
						if !slices.Equal(got[key], want) ||
							!slices.Equal(got[key], small[name]) {
							wrong = append(wrong, fmt.Sprintf(
								"[%s, %d entries: %v, by hand %v, in a small frame %v",
								name, entries, got[key], want, small[name],
							))
						}
					}
				}
			}
			println("CASES", cases, "WRONG", len(wrong))
			Expect(wrong).To(BeEmpty(), "%d faults in %d cases, the first:\n%s",
				len(wrong), cases, strings.Join(wrong[:min(len(wrong), 24)], "\n"))
		},
		Entry("with the inputs first", func(int) int { return 0 }),
		Entry("with the inputs last", func(fillers int) int { return fillers }),
		Entry(
			"with the inputs in the middle",
			func(fillers int) int { return fillers / 2 },
		),
	)
})
