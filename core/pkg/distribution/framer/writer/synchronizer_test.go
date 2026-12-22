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
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Synchronizer", func() {
	It("Should answer each request that a writer of stored and free channels gets "+
		"before it answers the last", func(ctx SpecContext) {
		host := testutil.NewNode(ctx)
		idx := MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
			Name:        "sync_time",
			IsIndex:     true,
			DataType:    telem.TimestampT,
			Leaseholder: 1,
		}}))[0]
		data := MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
			Name:        "sync_data",
			DataType:    telem.Int64T,
			LocalIndex:  idx.LocalKey,
			Leaseholder: 1,
		}}))[0]
		free := MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
			Name:        "sync_free",
			Virtual:     true,
			Leaseholder: node.KeyFree,
			DataType:    telem.Int64T,
		}}))[0]
		keys := channel.Keys{idx.Key(), data.Key(), free.Key()}
		stream := MustSucceed(host.Framer.NewStreamWriter(ctx, writer.Config{
			Keys:             keys,
			Start:            10 * telem.SecondTS,
			EnableAutoCommit: new(false),
			Sync:             new(true),
			ControlSubject:   testSubject,
		}))
		const n = 50
		requests, responses := confluencetestutil.Attach(stream, 2*n)
		sCtx, cancel := signal.Isolated()
		DeferCleanup(cancel)
		stream.Flow(sCtx, confluence.CloseOutputInletsOnExit())
		for i := range n {
			requests.Inlet() <- writer.Request{
				Command: writer.CommandWrite,
				Frame: frame.NewMulti(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(telem.TimeStamp(10 + i)),
					telem.NewSeriesV[int64](int64(i)),
					telem.NewSeriesV[int64](int64(i)),
				}),
			}
			requests.Inlet() <- writer.Request{Command: writer.CommandCommit}
		}
		for i := range 2 * n {
			var res writer.Response
			Eventually(ctx, responses.Outlet()).Should(Receive(&res))
			Expect(res.Err).ToNot(HaveOccurred())
			Expect(res.SeqNum).To(Equal(i + 1))
			Expect(res.Authorized).To(BeTrue())
		}
		requests.Close()
		confluence.Drain(responses)
		Expect(sCtx.Wait()).To(Succeed())
	})

	It("Should name the late samples of a write in the one response of both branches",
		func(ctx SpecContext) {
			host := testutil.NewNode(ctx)
			idx := MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
				Name:        "late_time",
				IsIndex:     true,
				DataType:    telem.TimestampT,
				Leaseholder: 1,
			}}))[0]
			data := MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
				Name:        "late_data",
				DataType:    telem.Int64T,
				LocalIndex:  idx.LocalKey,
				Leaseholder: 1,
			}}))[0]
			free := MustSucceed(host.CreateChannels(ctx, []channel.Channel{{
				Name:        "late_free",
				Virtual:     true,
				Leaseholder: node.KeyFree,
				DataType:    telem.Int64T,
			}}))[0]
			keys := channel.Keys{idx.Key(), data.Key(), free.Key()}
			stream := MustSucceed(host.Framer.NewStreamWriter(ctx, writer.Config{
				Keys:           keys,
				Start:          10 * telem.SecondTS,
				Sync:           new(true),
				SkipsLate:      new(true),
				ControlSubject: testSubject,
			}))
			// Either branch can answer a write first, so one write does not try both
			// orders.
			const n = 50
			requests, responses := confluencetestutil.Attach(stream, n+1)
			sCtx, cancel := signal.Isolated()
			DeferCleanup(cancel)
			stream.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			for range n + 1 {
				requests.Inlet() <- writer.Request{
					Command: writer.CommandWrite,
					Frame: frame.NewMulti(keys, []telem.Series{
						telem.NewSeriesSecondsTSV(10),
						telem.NewSeriesV[int64](1),
						telem.NewSeriesV[int64](1),
					}),
				}
			}
			for i := range n + 1 {
				var res writer.Response
				Eventually(ctx, responses.Outlet()).Should(Receive(&res))
				Expect(res.Err).ToNot(HaveOccurred())
				Expect(res.SeqNum).To(Equal(i + 1))
				if i == 0 {
					Expect(res.Late).To(BeEmpty())
					continue
				}
				Expect(res.Late).To(Equal([]writer.Late{{
					Clock:   idx.Key(),
					Keys:    channel.Keys{data.Key()},
					Samples: 1,
					Stamp:   10 * telem.SecondTS,
					Last:    10 * telem.SecondTS,
					Outcome: writer.LateOutcomeNotCommand,
				}}))
			}
			requests.Close()
			confluence.Drain(responses)
			Expect(sCtx.Wait()).To(Succeed())
		})
})
