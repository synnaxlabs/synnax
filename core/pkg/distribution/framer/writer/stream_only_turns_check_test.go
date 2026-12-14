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
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Stream-only turns", func() {
	It(
		"Should give each streamed turn its own alignments as control moves back "+
			"and forth",
		func(ctx SpecContext) {
			host := testutil.NewNode(ctx)
			idx := MustSucceed(host.CreateChannels(ctx, []channel.Channel{
				{Name: "turns_time", IsIndex: true, DataType: telem.TimestampT},
			}))[0]
			data := MustSucceed(host.CreateChannels(ctx, []channel.Channel{
				{Name: "turns_a", DataType: telem.Int64T, LocalIndex: idx.LocalKey},
				{Name: "turns_b", DataType: telem.Int64T, LocalIndex: idx.LocalKey},
			}))
			keys := channel.Keys{idx.Key(), data[0].Key(), data[1].Key()}
			streamer := MustSucceed(host.Framer.NewStreamer(framer.StreamerConfig{
				Keys:        keys,
				SendOpenAck: new(true),
			}))
			_, out := confluencetestutil.Attach(streamer, 20)
			sCtx, cancel := signal.WithCancel(ctx)
			DeferCleanup(func() {
				cancel()
				Expect(sCtx.Wait()).To(Or(Succeed(), MatchError(context.Canceled)))
			})
			streamer.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			Eventually(ctx, out.Outlet()).Should(Receive())
			open := func(name string, mode writer.Mode) *writer.Writer {
				GinkgoHelper()
				authority := control.Authority(100)
				if mode == writer.ModePersistStream {
					authority = 200
				}
				return MustOpen(host.Framer.OpenWriter(ctx, writer.Config{
					Keys:           keys,
					Start:          10 * telem.SecondTS,
					Sync:           new(true),
					Mode:           mode,
					Authorities:    []control.Authority{authority},
					ControlSubject: control.Subject{Key: name, Name: name},
				}))
			}
			persist := open("turns_persist", writer.ModePersistStream)
			streamOnly := open("turns_stream_only", writer.ModeStreamOnly)
			// sign marks the values of each writer, so a frame shows who wrote it.
			sign := map[*writer.Writer]int64{persist: 1, streamOnly: -1}
			next := telem.TimeStamp(10)
			// turn has both writers write the next three stamps, the one without
			// control first. Only the write of the one in control is authorized.
			turn := func(control, other *writer.Writer) {
				GinkgoHelper()
				for _, w := range []*writer.Writer{other, control} {
					values := make([]int64, 3)
					for i := range values {
						values[i] = sign[w] * int64(next+telem.TimeStamp(i))
					}
					Expect(w.Write(frame.NewMulti(keys, []telem.Series{
						telem.NewSeriesSecondsTSV(next, next+1, next+2),
						telem.NewSeriesV(values...),
						telem.NewSeriesV(values...),
					}))).To(Equal(w == control))
				}
				next += 3
			}
			setPersist := func(a control.Authority) {
				GinkgoHelper()
				Expect(persist.SetAuthority(writer.Config{
					Authorities: []control.Authority{a},
				})).To(Succeed())
			}
			turn(persist, streamOnly)
			setPersist(50)
			turn(streamOnly, persist)
			setPersist(200)
			turn(persist, streamOnly)
			setPersist(50)
			turn(streamOnly, persist)
			setPersist(200)
			turn(persist, streamOnly)
			var (
				streamed = make([]telem.AlignmentBounds, 0, 5)
				values   = make([]int64, 0, 15)
			)
			for i := range 5 {
				var res framer.StreamerResponse
				Eventually(ctx, out.Outlet()).Should(Receive(&res))
				b := res.Frame.Get(idx.Key()).Series[0].AlignmentBounds()
				a := res.Frame.Get(data[0].Key()).Series[0]
				Expect(a.Alignment).To(Equal(b.Lower))
				Expect(res.Frame.Get(data[1].Key()).Series[0].Alignment).
					To(Equal(b.Lower))
				for j, p := range streamed {
					Expect(b.Lower < p.Upper && p.Lower < b.Upper).To(
						BeFalse(),
						"frame %d at %v repeats the alignments of frame %d at %v",
						i, b, j, p,
					)
				}
				streamed = append(streamed, b)
				values = append(values, a.Unmarshal[int64]()...)
			}
			Expect(values).To(Equal([]int64{
				10, 11, 12, -13, -14, -15, 16, 17, 18, -19, -20, -21, 22, 23, 24,
			}))
		},
	)
})
