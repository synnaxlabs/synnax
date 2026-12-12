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
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	publisherSetChannelName    = "publisher_set"
	publisherDeleteChannelName = "publisher_delete"
)

var _ = Describe("Publisher", Serial, func() {
	var (
		obs       observe.Observer[[]signals.Change]
		cfg       signals.ObservablePublisherConfig
		streamer  framer.Streamer
		requests  confluence.Inlet[framer.StreamerRequest]
		responses confluence.Outlet[framer.StreamerResponse]
	)
	BeforeEach(func(ctx SpecContext) {
		sigs := MustSucceed(signals.New(signals.Config{
			DB:      db,
			Channel: channelSvc,
			Framer:  nodeFramer,
		}))
		obs = observe.New[[]signals.Change]()
		cfg = signals.ObservablePublisherConfig{
			SetChannel: channel.Channel{
				Name:     publisherSetChannelName,
				DataType: telem.UUIDT,
			},
			DeleteChannel: channel.Channel{
				Name:     publisherDeleteChannelName,
				DataType: telem.UUIDT,
			},
			Observable: obs,
		}
		MustOpen(sigs.PublishFromObservable(ctx, cfg))
		Expect(channelSvc.NewRetrieve().
			Where(channel.MatchNames(publisherSetChannelName)).
			Entry(&cfg.SetChannel).
			Exec(ctx, db),
		).To(Succeed())
		Expect(channelSvc.NewRetrieve().
			Where(channel.MatchNames(publisherDeleteChannelName)).
			Entry(&cfg.DeleteChannel).
			Exec(ctx, db),
		).To(Succeed())
		streamer = MustSucceed(framerSvc.NewStreamer(ctx, framer.StreamerConfig{
			Keys: channel.Keys{cfg.SetChannel.Key(), cfg.DeleteChannel.Key()},
		}))
		requests, responses = confluencetestutil.Attach(streamer, 2)
		sCtx, cancel := signal.Isolated()
		DeferClose(signal.NewHardShutdown(sCtx, cancel))
		streamer.Flow(sCtx, confluence.CloseOutputInletsOnExit())
		// Adding this slight delay guarantees that the streamer has started up
		// and is ready to receive requests.
		time.Sleep(10 * time.Millisecond)
	})
	AfterEach(func() {
		requests.Close()
		confluence.Drain(responses)
	})
	It("Should correctly propagate a change", func(ctx SpecContext) {
		uid := uuid.New()
		obs.Notify(ctx, []signals.Change{{Sample: uid[:]}})
		var streamRes framer.StreamerResponse
		Eventually(responses.Outlet(), time.Second*5).Should(Receive(&streamRes))
		Expect(streamRes.Frame.KeysSlice()).To(ConsistOf(cfg.SetChannel.Key()))
		Expect(SeriesAt(streamRes.Frame, 0).Data).To(HaveLen(int(telem.Bit128)))
		Expect(SeriesAt(streamRes.Frame, 0).Data).To(Equal(uid[:]))
	})
	It(
		"Should propagate a deleted change to the delete channel",
		func(ctx SpecContext) {
			uid := uuid.New()
			obs.Notify(ctx, []signals.Change{{Sample: uid[:], Deleted: true}})
			var streamRes framer.StreamerResponse
			Eventually(responses.Outlet(), time.Second*5).Should(Receive(&streamRes))
			Expect(streamRes.Frame.KeysSlice()).To(ConsistOf(cfg.DeleteChannel.Key()))
			Expect(SeriesAt(streamRes.Frame, 0).Data).To(Equal(uid[:]))
		},
	)
	It(
		"Should not send an empty frame if an empty list of changes is provided",
		func(ctx SpecContext) {
			obs.Notify(ctx, []signals.Change{})
			Expect(responses.Outlet()).ToNot(Receive())
		},
	)
})
