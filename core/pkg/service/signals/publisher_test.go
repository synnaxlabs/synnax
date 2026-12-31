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
	"io"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/query"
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
		sigs      *signals.Provider
		obs       observe.Observer[[]signals.Change]
		cfg       signals.ObservablePublisherConfig
		streamer  framer.Streamer
		requests  confluence.Inlet[framer.StreamerRequest]
		responses confluence.Outlet[framer.StreamerResponse]
	)
	BeforeEach(func(ctx SpecContext) {
		sigs = MustSucceed(signals.New(signals.Config{
			DB:      db,
			Channel: channelSvc,
			Framer:  nodeFramer,
		}))
		obs = observe.New[[]signals.Change]()
		cfg = signals.ObservablePublisherConfig{
			SetChannel: channel.Channel{
				Handle:     publisherSetChannelName,
				DataType: telem.UUIDT,
			},
			DeleteChannel: channel.Channel{
				Handle:     publisherDeleteChannelName,
				DataType: telem.UUIDT,
			},
			Observable: obs,
		}
		MustOpen(sigs.PublishFromObservable(ctx, cfg))
		Expect(channelSvc.NewRetrieve().
			Where(channel.MatchHandles(publisherSetChannelName)).
			Entry(&cfg.SetChannel).
			Exec(ctx, db),
		).To(Succeed())
		Expect(channelSvc.NewRetrieve().
			Where(channel.MatchHandles(publisherDeleteChannelName)).
			Entry(&cfg.DeleteChannel).
			Exec(ctx, db),
		).To(Succeed())
		streamer = MustSucceed(framerSvc.NewStreamer(ctx, framer.StreamerConfig{
			Keys:        channel.Keys{cfg.SetChannel.Key(), cfg.DeleteChannel.Key()},
			SendOpenAck: true,
		}))
		requests, responses = confluencetestutil.Attach(streamer, 2)
		sCtx, cancel := signal.Isolated()
		DeferClose(signal.NewHardShutdown(sCtx, cancel))
		streamer.Flow(sCtx, confluence.CloseOutputInletsOnExit())
		Eventually(responses.Outlet(), time.Second*5).Should(Receive())
		StartRun(sigs.Run)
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

// deleteOnSubscribe is an observable that calls delete in OnChange, which
// PublishFromObservable calls after it declares its channels and before it adds the
// pipeline to Run.
type deleteOnSubscribe struct {
	observe.Observable[[]signals.Change]
	delete func()
}

func (d deleteOnSubscribe) OnChange(
	handler func(context.Context, []signals.Change),
) observe.Disconnect {
	d.delete()
	return d.Observable.OnChange(handler)
}

func deleteChannel(ctx context.Context, key channel.Key) {
	GinkgoHelper()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return channelSvc.NewWriter(tx).Delete(ctx, key, true)
	})).To(Succeed())
}

var _ = Describe("Publisher lifetime", Serial, func() {
	var sigs *signals.Provider
	BeforeEach(func() {
		sigs = MustSucceed(signals.New(signals.Config{
			DB:      db,
			Channel: channelSvc,
			Framer:  nodeFramer,
		}))
	})

	// publish adds a pipeline that writes the changes of the returned observer to the
	// returned set channel.
	publish := func(
		ctx context.Context,
	) (observe.Observer[[]signals.Change], channel.Channel, io.Closer) {
		GinkgoHelper()
		obs := observe.New[[]signals.Change]()
		name := nextName()
		closer := MustSucceed(sigs.PublishFromObservable(
			ctx,
			signals.ObservablePublisherConfig{
				Observable: obs,
				SetChannel: channel.Channel{Handle: name, DataType: telem.Uint64T},
			},
		))
		return obs, retrieveChannel(ctx, name), closer
	}

	notify := func(ctx context.Context, obs observe.Observer[[]signals.Change], v uint64) {
		GinkgoHelper()
		obs.Notify(ctx, []signals.Change{{Sample: telem.NewSeriesV(v).Data}})
	}

	// receive returns the values of the frames that responses gives until it holds n.
	receive := func(
		responses confluence.Outlet[framer.StreamerResponse],
		n int,
	) []uint64 {
		GinkgoHelper()
		var values []uint64
		Eventually(func(g Gomega) {
			var res framer.StreamerResponse
			g.Eventually(responses.Outlet()).Should(Receive(&res))
			for _, s := range res.Frame.SeriesSlice() {
				for i := range int(s.Len()) {
					values = append(values, s.ValueAt[uint64](i))
				}
			}
			g.Expect(len(values)).To(BeNumerically(">=", n))
		}, 5*time.Second).Should(Succeed())
		return values
	}

	It("Should write each change notified before Run once Run starts", func(
		ctx SpecContext,
	) {
		obs, set, closer := publish(ctx)
		DeferClose(closer)
		responses := openStreamer(ctx, set.Key())
		const count = 50
		expected := make([]uint64, count)
		for i := range expected {
			expected[i] = uint64(i)
			notify(ctx, obs, expected[i])
		}
		Consistently(responses.Outlet(), 50*time.Millisecond).ShouldNot(Receive())
		StartRun(sigs.Run)
		Expect(receive(responses, count)).To(Equal(expected))
	})

	It("Should not block a notifier before Run starts", func(ctx SpecContext) {
		obs, _, closer := publish(ctx)
		DeferClose(closer)
		for i := range 1000 {
			notify(ctx, obs, uint64(i))
		}
		StartRun(sigs.Run)
	})

	It("Should run a pipeline published while Run runs", func(ctx SpecContext) {
		StartRun(sigs.Run)
		obs, set, closer := publish(ctx)
		DeferClose(closer)
		responses := openStreamer(ctx, set.Key())
		notify(ctx, obs, 7)
		Expect(receive(responses, 1)).To(Equal([]uint64{7}))
	})

	It("Should stop a pipeline closed before Run", func(ctx SpecContext) {
		obs, set, closer := publish(ctx)
		notify(ctx, obs, 1)
		Expect(closer.Close()).To(Succeed())
		Expect(closer.Close()).To(Succeed())
		notify(ctx, obs, 2)
		live, liveSet, liveCloser := publish(ctx)
		DeferClose(liveCloser)
		responses := openStreamer(ctx, set.Key(), liveSet.Key())
		StartRun(sigs.Run)
		notify(ctx, live, 3)
		Expect(receive(responses, 1)).To(Equal([]uint64{3}))
	})

	It("Should stop a pipeline closed while Run runs", func(ctx SpecContext) {
		StartRun(sigs.Run)
		obs, set, closer := publish(ctx)
		responses := openStreamer(ctx, set.Key())
		notify(ctx, obs, 1)
		Expect(receive(responses, 1)).To(Equal([]uint64{1}))
		Expect(closer.Close()).To(Succeed())
		Expect(closer.Close()).To(Succeed())
		notify(ctx, obs, 2)
		Consistently(responses.Outlet(), 50*time.Millisecond).ShouldNot(Receive())
	})

	It("Should return the error of a pipeline that fails to open from Run", func(
		ctx SpecContext,
	) {
		_, healthySet, healthyCloser := publish(ctx)
		obs, set, closer := publish(ctx)
		notify(ctx, obs, 1)
		deleteChannel(ctx, set.Key())
		Expect(sigs.Run(ctx)).To(SatisfyAll(
			MatchError(query.ErrNotFound),
			MatchError(ContainSubstring(set.Handle)),
			Not(MatchError(ContainSubstring(healthySet.Handle))),
		))
		notify(ctx, obs, 2)
		Expect(closer.Close()).To(Succeed())
		Expect(healthyCloser.Close()).To(Succeed())
	})

	It("Should stop Run when a pipeline added while it runs fails to open", func(
		ctx SpecContext,
	) {
		errs := make(chan error, 1)
		go func() { errs <- sigs.Run(ctx) }()
		Eventually(sigs.Ready()).Should(BeClosed())
		healthy, _, healthyCloser := publish(ctx)
		name := nextName()
		closer := MustSucceed(sigs.PublishFromObservable(
			ctx,
			signals.ObservablePublisherConfig{
				Observable: deleteOnSubscribe{
					Observable: observe.New[[]signals.Change](),
					delete: func() {
						deleteChannel(ctx, retrieveChannel(ctx, name).Key())
					},
				},
				SetChannel: channel.Channel{Handle: name, DataType: telem.Uint64T},
			},
		))
		Eventually(errs).Should(Receive(SatisfyAll(
			MatchError(query.ErrNotFound),
			MatchError(ContainSubstring(name)),
		)))
		for i := range 1000 {
			notify(ctx, healthy, uint64(i))
		}
		Expect(closer.Close()).To(Succeed())
		Expect(healthyCloser.Close()).To(Succeed())
	})

	It("Should close a pipeline after Run returns", func(ctx SpecContext) {
		stop := StartRun(sigs.Run)
		obs, _, closer := publish(ctx)
		stop()
		notify(ctx, obs, 1)
		Expect(closer.Close()).To(Succeed())
		Expect(closer.Close()).To(Succeed())
	})

	It("Should drop the held changes of a pipeline when the Provider closes", func(
		ctx SpecContext,
	) {
		obs, set, closer := publish(ctx)
		DeferClose(closer)
		responses := openStreamer(ctx, set.Key())
		notify(ctx, obs, 1)
		Expect(sigs.Close()).To(Succeed())
		notify(ctx, obs, 2)
		Expect(sigs.PublishFromObservable(ctx, signals.ObservablePublisherConfig{
			Observable: observe.New[[]signals.Change](),
			SetChannel: channel.Channel{Handle: nextName(), DataType: telem.Uint64T},
		})).Error().To(MatchError(ContainSubstring("after Run or Close")))
		Expect(sigs.Run(ctx)).To(MatchError(ContainSubstring("run called after close")))
		Consistently(responses.Outlet(), 50*time.Millisecond).ShouldNot(Receive())
	})

	It("Should stop every pipeline when the Provider closes while Run runs", func(
		ctx SpecContext,
	) {
		StartRun(sigs.Run)
		obs, set, closer := publish(ctx)
		DeferClose(closer)
		responses := openStreamer(ctx, set.Key())
		notify(ctx, obs, 1)
		Expect(receive(responses, 1)).To(Equal([]uint64{1}))
		Expect(sigs.Close()).To(Succeed())
		notify(ctx, obs, 2)
		Consistently(responses.Outlet(), 50*time.Millisecond).ShouldNot(Receive())
		Expect(sigs.PublishFromObservable(ctx, signals.ObservablePublisherConfig{
			Observable: observe.New[[]signals.Change](),
			SetChannel: channel.Channel{Handle: nextName(), DataType: telem.Uint64T},
		})).Error().To(MatchError(ContainSubstring("after Run or Close")))
	})

	It("Should stop every pipeline when the ctx of Run ends", func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		before, _, beforeCloser := publish(ctx)
		stop := StartRun(sigs.Run)
		during, _, duringCloser := publish(ctx)
		stop()
		for i := range 2 * 1000 {
			notify(ctx, before, uint64(i))
			notify(ctx, during, uint64(i))
		}
		Expect(sigs.PublishFromObservable(ctx, signals.ObservablePublisherConfig{
			Observable: observe.New[[]signals.Change](),
			SetChannel: channel.Channel{Handle: nextName(), DataType: telem.Uint64T},
		})).Error().To(MatchError(ContainSubstring("after Run or Close")))
		Expect(beforeCloser.Close()).To(Succeed())
		Expect(duringCloser.Close()).To(Succeed())
	})
})
