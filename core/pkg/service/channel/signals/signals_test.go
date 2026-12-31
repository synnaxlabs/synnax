// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package signals_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

type channelPayload struct {
	Handle      string   `json:"handle"`
	Leaseholder node.Key `json:"leaseholder"`
}

// openStreamer opens a streamer on the signal channel with the given name and returns
// once the streamer is subscribed. The streamer closes when the spec ends.
func openStreamer(
	ctx context.Context,
	name string,
) confluence.Outlet[framer.StreamerResponse] {
	GinkgoHelper()
	var sigCh channel.Channel
	Expect(channelSvc.NewRetrieve().
		Where(channel.MatchHandles(name)).
		Entry(&sigCh).
		Exec(ctx, db),
	).To(Succeed())
	streamer := MustSucceed(framerSvc.NewStreamer(ctx, framer.StreamerConfig{
		Keys:        channel.Keys{sigCh.Key()},
		SendOpenAck: true,
	}))
	requests, responses := confluencetestutil.Attach(streamer, 2)
	sCtx, cancel := signal.Isolated()
	streamer.Flow(sCtx, confluence.CloseOutputInletsOnExit())
	DeferClose(signal.NewHardShutdown(sCtx, cancel))
	DeferCleanup(func() {
		requests.Close()
		Eventually(responses.Outlet()).Should(BeClosed())
	})
	Eventually(responses.Outlet()).Should(Receive())
	return responses
}

// receiveSeries receives frames until the first series of one passes check. Earlier
// frames can carry changes that other specs made.
func receiveSeries(
	responses confluence.Outlet[framer.StreamerResponse],
	check func(g Gomega, series telem.Series),
) {
	GinkgoHelper()
	Eventually(func(g Gomega) {
		var res framer.StreamerResponse
		g.Expect(responses.Outlet()).To(Receive(&res))
		check(g, SeriesAt(res.Frame, 0))
	}).Should(Succeed())
}

// createChannel creates ch.
func createChannel(ctx context.Context, ch *channel.Channel) {
	GinkgoHelper()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return channelSvc.NewWriter(tx).Create(ctx, ch)
	})).To(Succeed())
}

// receivePayloads receives set payloads until one has handle, and returns each payload
// of that frame that has it.
func receivePayloads(
	responses confluence.Outlet[framer.StreamerResponse],
	handle string,
) []map[string]any {
	GinkgoHelper()
	var payloads []map[string]any
	receiveSeries(responses, func(g Gomega, s telem.Series) {
		g.Expect(s.DecodeJSON[map[string]any]()).To(ContainElement(
			HaveKeyWithValue("handle", handle),
			&payloads,
		))
	})
	return payloads
}

var _ = Describe("Signals", func() {
	It("Should propagate a channel creation to the set channel", func(ctx SpecContext) {
		responses := openStreamer(ctx, "sy_channel_set")
		ch := channel.Channel{
			Handle: UniqueChannelName(), DataType: telem.Float64T,
		}
		createChannel(ctx, &ch)
		receiveSeries(responses, func(g Gomega, s telem.Series) {
			g.Expect(s.DecodeJSON[channelPayload]()).To(ContainElement(
				channelPayload{Handle: ch.Handle, Leaseholder: node.KeyBootstrapper},
			))
		})
	})

	It(
		"Should not marshal zero-length operations to the set channel",
		func(ctx SpecContext) {
			responses := openStreamer(ctx, "sy_channel_set")
			ch := channel.Channel{
				Handle: UniqueChannelName(), DataType: telem.Float64T,
			}
			createChannel(ctx, &ch)
			Expect(receivePayloads(responses, ch.Handle)).
				To(ConsistOf(Not(HaveKey("operations"))))
		},
	)

	DescribeTable(
		"Should mark a set channel as built-in only when a Core service declared it",
		func(
			ctx SpecContext,
			write func(context.Context, channel.Writer, *channel.Channel) error,
			builtin bool,
		) {
			responses := openStreamer(ctx, "sy_channel_set")
			ch := channel.Channel{
				Handle: UniqueChannelName(), DataType: telem.Float64T,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return write(ctx, channelSvc.NewWriter(tx), &ch)
			})).To(Succeed())
			receiveSeries(responses, func(g Gomega, s telem.Series) {
				g.Expect(s.DecodeJSON[map[string]any]()).To(ContainElement(SatisfyAll(
					HaveKeyWithValue("handle", ch.Handle),
					HaveKeyWithValue("builtin", builtin),
				)))
			})
		},
		Entry(
			"a created channel",
			func(ctx context.Context, w channel.Writer, ch *channel.Channel) error {
				return w.Create(ctx, ch)
			},
			false,
		),
		Entry(
			"a declared channel",
			func(ctx context.Context, w channel.Writer, ch *channel.Channel) error {
				return w.Declare(ctx, ch)
			},
			true,
		),
	)

	It(
		"Should propagate a channel deletion to the delete channel",
		func(ctx SpecContext) {
			ch := channel.Channel{
				Handle: UniqueChannelName(), DataType: telem.Float64T,
			}
			createChannel(ctx, &ch)
			responses := openStreamer(ctx, "sy_channel_delete")
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Delete(ctx, ch.Key(), false)
			})).To(Succeed())
			receiveSeries(responses, func(g Gomega, s telem.Series) {
				g.Expect(s.Unmarshal[uint32]()).To(ContainElement(uint32(ch.Key())))
			})
		},
	)
})
