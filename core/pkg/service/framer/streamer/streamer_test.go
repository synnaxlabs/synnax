// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package streamer_test

import (
	"context"
	"fmt"
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	calcsvc "github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	calcgraph "github.com/synnaxlabs/synnax/pkg/service/calculation/graph"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/framer/streamer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Streamer", Ordered, func() {
	var (
		node         testutil.Node
		channelSvc   *channel.Service
		creator      calctestutil.Creator
		streamerSvc  *streamer.Service
		calcSvc      *calcsvc.Service
		writerSvc    *writer.Service
		channelGraph *calcgraph.Graph
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node = testutil.NewNode(ctx)
		MustOpen(label.OpenService(ctx, label.ServiceConfig{
			DB: node.DB,
		}))
		statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{
			DB: node.DB,
		}))
		groups := MustOpen(group.OpenService(ctx, group.ServiceConfig{
			DB:        node.DB,
			NameRules: NameRules(),
		}))
		channelSvc = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
			Channel: node.Channel,
			TS:      node.Storage.TS,
			Framer:  node.Framer,
			DB:      node.DB,
			HostKey: node.Identity.HostKey,
			Status:  statusSvc,
			Group:   groups,
		}))
		calcSvc = MustOpen(calcsvc.OpenService(ctx, calcsvc.ServiceConfig{
			DB:      node.DB,
			Channel: channelSvc,
			Framer:  node.Framer,
		}))
		creator = calctestutil.Creator{
			DB:          node.DB,
			Channel:     channelSvc,
			Calculation: calcSvc,
		}
		writerSvc = MustSucceed(writer.NewService(writer.ServiceConfig{
			DB:      node.DB,
			Framer:  node.Framer,
			Channel: channelSvc,
		}))
		channelGraph = MustOpen(calcgraph.Open(ctx, calcgraph.Config{
			DB:          node.DB,
			Calculation: calcSvc,
			Channel:     channelSvc,
			Status:      statusSvc,
			Group:       groups,
		}))
		calc := MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
			DB:           node.DB,
			Framer:       node.Framer,
			Writer:       writerSvc,
			Channel:      channelSvc,
			Calculation:  calcSvc,
			ChannelGraph: channelGraph,
		}))
		StartRun(calc.Run)
		streamerSvc = MustSucceed(streamer.NewService(streamer.ServiceConfig{
			Framer:      node.Framer,
			Channel:     channelSvc,
			Calculation: calc,
		}))
	})

	Describe("Config Validation", func() {
		DescribeTable("KeepAlive",
			func(ctx SpecContext, keepAlive telem.TimeSpan, valid bool) {
				cfg := streamer.Config{KeepAlive: keepAlive}
				if valid {
					MustSucceed(streamerSvc.New(ctx, cfg))
					return
				}
				Expect(streamerSvc.New(ctx, cfg)).Error().To(
					MatchError("keep_alive: must be greater than or equal to 2s"),
				)
			},
			Entry("zero disables keep-alives", telem.TimeSpan(0), true),
			Entry("the minimum interval is accepted", streamer.MinKeepAlive, true),
			Entry(
				"a nonzero interval below the minimum is rejected",
				streamer.MinKeepAlive-1,
				false,
			),
		)

		DescribeTable("ThrottleRate",
			func(ctx SpecContext, rate telem.Rate, msg string) {
				cfg := streamer.Config{ThrottleRate: rate}
				if msg == "" {
					MustSucceed(streamerSvc.New(ctx, cfg))
					return
				}
				Expect(streamerSvc.New(ctx, cfg)).Error().To(MatchError(msg))
			},
			Entry("zero disables throttling", telem.Rate(0), ""),
			Entry(
				"a negative rate is rejected",
				telem.Rate(-1),
				"throttle_rate: must be greater than or equal to 0",
			),
			Entry("a rate with a 1ns period is accepted", telem.Rate(1e9), ""),
			Entry(
				"a rate above 1 GHz is rejected",
				telem.Rate(2e9),
				"throttle_rate: must be less than or equal to 1e+09",
			),
			Entry(
				"a rate with a zero period is rejected",
				telem.Rate(1e10),
				"throttle_rate: must be less than or equal to 1e+09",
			),
			Entry(
				"a rate with a period above the largest time span is rejected",
				telem.Rate(1e-11),
				"throttle_rate: must have a period of at most "+
					telem.TimeSpanMax.String(),
			),
			Entry("a rate with a long period is accepted", telem.Rate(1e-9), ""),
		)

		It("Should refuse an untimed key that the streamer does not request", func(
			ctx SpecContext,
		) {
			Expect(streamerSvc.New(ctx, streamer.Config{
				Keys:        channel.Keys{1},
				UntimedKeys: channel.Keys{1, 2},
			})).Error().To(MatchError("untimed_keys: channel 2 is not requested"))
		})

		It(
			"Should fail on a request that marks a key untimed but does not request it",
			func(
				ctx SpecContext,
			) {
				ch := &channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
					Virtual:  true,
				}
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, ch)
				})).To(Succeed())
				s := MustSucceed(streamerSvc.New(ctx, streamer.Config{
					Keys:        channel.Keys{ch.Key()},
					SendOpenAck: true,
				}))
				sCtx, cancel := signal.WithCancel(ctx)
				defer cancel()
				inlet, outlet := confluencetestutil.Attach(s)
				s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				Eventually(outlet.Outlet()).Should(Receive())
				inlet.Inlet() <- streamer.Request{
					Keys:        channel.Keys{ch.Key()},
					UntimedKeys: channel.Keys{ch.Key() + 1},
				}
				Expect(sCtx.Wait()).To(MatchError(fmt.Sprintf(
					"untimed_keys: channel %d is not requested",
					ch.Key()+1,
				)))
			},
		)
	})

	Describe("Happy Path", func() {
		It("Should stream data", func(ctx SpecContext) {
			ch := &channel.Channel{
				Name:     "test",
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, ch)
			})).To(Succeed())
			keys := []channel.Key{ch.Key()}
			w := MustOpen(node.Framer.OpenWriter(ctx, framer.WriterConfig{
				Start:          telem.Now(),
				Keys:           keys,
				ControlSubject: testSubject,
			}))
			s := MustSucceed(
				streamerSvc.New(ctx, streamer.Config{Keys: keys, SendOpenAck: true}),
			)
			sCtx, cancel := signal.WithCancel(ctx)
			inlet, outlet := confluencetestutil.Attach(s)
			defer cancel()
			s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			Eventually(outlet.Outlet()).Should(Receive())
			writtenFr := frame.NewUnary(ch.Key(), telem.NewSeriesV[float32](1, 2, 3))
			Expect(w.Write(writtenFr)).To(BeTrue())
			var res streamer.Response
			Eventually(outlet.Outlet()).Should(Receive(&res))
			Expect(res.Frame.Frame).To(MatchWrittenFrame(writtenFr.Frame))
			inlet.Close()
			Eventually(outlet.Outlet()).Should(BeClosed())
		})
	})

	Describe("Key update acks", func() {
		DescribeTable("Should deliver a write issued after a key update ack",
			func(ctx SpecContext, cfg streamer.Config) {
				ch := &channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
					Virtual:  true,
				}
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, ch)
				})).To(Succeed())
				keys := []channel.Key{ch.Key()}
				cfg.SendOpenAck = true
				s := MustSucceed(streamerSvc.New(ctx, cfg))
				sCtx, cancel := signal.WithCancel(ctx)
				inlet, outlet := confluencetestutil.Attach(s)
				defer cancel()
				s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				var res streamer.Response
				Eventually(outlet.Outlet()).Should(Receive(&res))
				Expect(res.Ack).To(BeFalse())

				inlet.Inlet() <- streamer.Config{Keys: keys, AckRequested: true}
				Eventually(outlet.Outlet()).Should(Receive(&res))
				Expect(res.Ack).To(BeTrue())
				Expect(res.Frame.Empty()).To(BeTrue())

				w := MustOpen(node.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:          telem.Now(),
					Keys:           keys,
					ControlSubject: testSubject,
				}))
				writtenFr := frame.NewUnary(
					ch.Key(),
					telem.NewSeriesV[float32](1, 2, 3),
				)
				Expect(w.Write(writtenFr)).To(BeTrue())
				Eventually(outlet.Outlet()).Should(Receive(&res))
				Expect(res.Ack).To(BeFalse())
				Expect(res.Frame.KeysSlice()).To(Equal(keys))
				inlet.Close()
				Eventually(outlet.Outlet()).Should(BeClosed())
			},
			Entry("no throttle", streamer.Config{}),
			Entry("a throttle", streamer.Config{ThrottleRate: telem.Rate(5)}),
			Entry("a downsampler", streamer.Config{DownsampleFactor: 2}),
		)
	})

	Describe("Applied", func() {
		// open opens a streamer of cfg with no keys, takes its open response, and
		// returns a writer of a new virtual channel with the streamer's inlet and
		// outlet. With no keys, no frame of the channel passes before a key update.
		open := func(ctx SpecContext, cfg streamer.Config) (
			channel.Key,
			*framer.Writer,
			confluence.Inlet[streamer.Config],
			confluence.Outlet[streamer.Response],
		) {
			GinkgoHelper()
			ch := &channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, ch)
			})).To(Succeed())
			w := MustOpen(node.Framer.OpenWriter(ctx, framer.WriterConfig{
				Start:          telem.Now(),
				Keys:           []channel.Key{ch.Key()},
				ControlSubject: testSubject,
			}))
			cfg.SendOpenAck = true
			s := MustSucceed(streamerSvc.New(ctx, cfg))
			sCtx, cancel := signal.WithCancel(GinkgoT().Context())
			DeferCleanup(cancel)
			inlet, outlet := confluencetestutil.Attach(s)
			s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			Eventually(outlet.Outlet()).Should(Receive())
			DeferCleanup(func() {
				inlet.Close()
				Eventually(outlet.Outlet()).Should(BeClosed())
			})
			return ch.Key(), w, inlet, outlet
		}

		// receive writes one sample of key at a time until the streamer sends a
		// response, and returns it. A streamer opened with no keys takes no frame of
		// the key before the key update, so the response is the first after it.
		receive := func(
			w *framer.Writer,
			key channel.Key,
			outlet confluence.Outlet[streamer.Response],
		) streamer.Response {
			GinkgoHelper()
			var res streamer.Response
			Eventually(func(g Gomega) {
				g.Expect(w.Write(frame.NewUnary(key, telem.NewSeriesV[float32](1)))).
					To(BeTrue())
				g.Expect(outlet.Outlet()).To(Receive(&res))
			}).WithTimeout(10 * time.Second).WithPolling(5 * time.Millisecond).
				Should(Succeed())
			return res
		}

		DescribeTable(
			"Should count a key update in every response after it",
			func(ctx SpecContext, cfg streamer.Config) {
				key, w, inlet, outlet := open(ctx, cfg)
				inlet.Inlet() <- streamer.Config{Keys: []channel.Key{key}}
				res := receive(w, key, outlet)
				Expect(res.Applied).To(Equal(1))
				Expect(res.Frame.Get(key).Series).ToNot(BeEmpty())
				Expect(receive(w, key, outlet).Applied).To(Equal(1))
			},
			Entry("no throttle", streamer.Config{}),
			Entry("a throttle", streamer.Config{ThrottleRate: telem.Rate(5)}),
			// With a factor of 64, the downsampler drops the 63 frames of one sample
			// between two that it sends, each with the same total.
			Entry("a downsampler", streamer.Config{DownsampleFactor: 64}),
		)

		It("Should merge the frames that carry the same total into one response", func(
			ctx SpecContext,
		) {
			key, w, inlet, outlet := open(
				ctx,
				streamer.Config{ThrottleRate: telem.Rate(5)},
			)
			inlet.Inlet() <- streamer.Config{Keys: []channel.Key{key}}
			Expect(receive(w, key, outlet).Applied).To(Equal(1))
			for range 5 {
				Expect(w.Write(frame.NewUnary(key, telem.NewSeriesV[float32](1)))).
					To(BeTrue())
			}
			// The five frames reach the throttle well inside one period, so it sends
			// them in at most a few responses, not one per frame.
			var responses, samples int
			Eventually(func(g Gomega) {
				var res streamer.Response
				g.Expect(outlet.Outlet()).To(Receive(&res))
				responses++
				samples += int(res.Frame.Get(key).Len())
				g.Expect(res.Applied).To(Equal(1))
				g.Expect(samples).To(BeNumerically(">=", 5))
			}).WithTimeout(3 * time.Second).WithPolling(10 * time.Millisecond).
				Should(Succeed())
			Expect(responses).To(BeNumerically("<", 5))
		})
	})

	Describe("Applied order under a throttle", func() {
		type throttled struct {
			a, b   channel.Key
			w      *framer.Writer
			inlet  confluence.Inlet[streamer.Config]
			outlet confluence.Outlet[streamer.Response]
			probe  confluence.Outlet[streamer.Response]
		}

		// flow runs s on a context of the spec and takes its open response.
		flow := func(s streamer.Streamer) (
			confluence.Inlet[streamer.Config],
			confluence.Outlet[streamer.Response],
		) {
			GinkgoHelper()
			sCtx, cancel := signal.WithCancel(GinkgoT().Context())
			DeferCleanup(cancel)
			inlet, outlet := confluencetestutil.Attach(s)
			s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			Eventually(outlet.Outlet()).Should(Receive())
			DeferCleanup(func() {
				inlet.Close()
				Eventually(outlet.Outlet()).Should(BeClosed())
			})
			return inlet, outlet
		}

		// open opens a throttled streamer of a, a writer of a and b, and then a probe
		// that streams a with no throttle. It takes one flush of the throttled
		// streamer, so its next flush is one period away.
		open := func(ctx SpecContext) throttled {
			GinkgoHelper()
			chs := []channel.Channel{
				{Name: UniqueChannelName(), DataType: telem.Float32T, Virtual: true},
				{Name: UniqueChannelName(), DataType: telem.Float32T, Virtual: true},
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &chs)
			})).To(Succeed())
			t := throttled{a: chs[0].Key(), b: chs[1].Key()}
			t.w = MustOpen(node.Framer.OpenWriter(ctx, framer.WriterConfig{
				Start:          telem.Now(),
				Keys:           []channel.Key{t.a, t.b},
				ControlSubject: testSubject,
			}))
			t.inlet, t.outlet = flow(MustSucceed(streamerSvc.New(ctx, streamer.Config{
				Keys:         []channel.Key{t.a},
				SendOpenAck:  true,
				ThrottleRate: telem.Rate(1),
			})))
			Expect(t.w.Write(frame.NewUnary(t.a, telem.NewSeriesV[float32](1)))).
				To(BeTrue())
			Eventually(t.outlet.Outlet(), 3*time.Second).Should(Receive())
			_, t.probe = flow(MustSucceed(streamerSvc.New(ctx, streamer.Config{
				Keys:        []channel.Key{t.a},
				SendOpenAck: true,
			})))
			return t
		}

		// writeA writes a frame of a and waits until the relay has handed it to the
		// throttled streamer. The relay hands each frame to its streamers in the order
		// they opened, so the probe gets it last.
		writeA := func(t throttled) {
			GinkgoHelper()
			Expect(t.w.Write(frame.NewUnary(t.a, telem.NewSeriesV[float32](2)))).
				To(BeTrue())
			Eventually(t.probe.Outlet()).Should(Receive())
		}

		// collect runs poll and takes a response of the throttled streamer until one
		// applies a key update, and returns the responses up to that one.
		collect := func(t throttled, poll func(Gomega)) []streamer.Response {
			GinkgoHelper()
			var got []streamer.Response
			Eventually(func(g Gomega) {
				poll(g)
				var res streamer.Response
				g.Expect(t.outlet.Outlet()).To(Receive(&res))
				got = append(got, res)
				g.Expect(res.Applied).To(BeNumerically(">", 0))
			}).
				WithTimeout(3 * time.Second).
				WithPolling(50 * time.Millisecond).
				Should(Succeed())
			return got
		}

		// expectBefore checks that the frame of key comes before the response that
		// applies the key update. From that response on, frames pass only the keys
		// of the update.
		expectBefore := func(got []streamer.Response, key channel.Key) {
			GinkgoHelper()
			holds := slices.IndexFunc(got, func(res streamer.Response) bool {
				return slices.Contains(res.Frame.KeysSlice(), key)
			})
			Expect(holds).ToNot(Equal(-1))
			Expect(holds).To(BeNumerically("<", len(got)-1))
		}

		It(
			"Should send a frame from before a key update before the ack that applies "+
				"the update",
			func(ctx SpecContext) {
				t := open(ctx)
				writeA(t)
				t.inlet.Inlet() <- streamer.Config{
					Keys:         []channel.Key{t.b},
					AckRequested: true,
				}
				expectBefore(collect(t, func(Gomega) {}), t.a)
			},
		)

		It(
			"Should not merge a frame from before a key update into the response that "+
				"applies the update",
			func(ctx SpecContext) {
				t := open(ctx)
				writeA(t)
				t.inlet.Inlet() <- streamer.Config{Keys: []channel.Key{t.b}}
				// A frame of b counts the update once the streamer applies it.
				writeB := func(g Gomega) {
					fr := frame.NewUnary(t.b, telem.NewSeriesV[float32](3))
					g.Expect(t.w.Write(fr)).To(BeTrue())
				}
				expectBefore(collect(t, writeB), t.a)
			},
		)
	})

	Describe("Calculations", func() {
		var (
			indexCh *channel.Channel
			dataCh1 *channel.Channel
			dataCh2 *channel.Channel
		)
		BeforeEach(func(ctx SpecContext) {
			indexCh = &channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, indexCh)
			})).To(Succeed())
			dataCh1 = &channel.Channel{
				Name:       UniqueChannelName(),
				DataType:   telem.Float32T,
				LocalIndex: indexCh.LocalKey,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, dataCh1)
			})).To(Succeed())
			dataCh2 = &channel.Channel{
				Name:       UniqueChannelName(),
				DataType:   telem.Float32T,
				LocalIndex: indexCh.LocalKey,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, dataCh2)
			})).To(Succeed())
		})

		It("Should receive calculated values", func(ctx SpecContext) {
			calculation := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Float32T,
				Expression: fmt.Sprintf("return %s + %s", dataCh1.Name, dataCh2.Name),
			}))
			keys := []channel.Key{indexCh.Key(), dataCh1.Key(), dataCh2.Key()}
			w := MustOpen(node.Framer.OpenWriter(ctx, framer.WriterConfig{
				Start:          telem.SecondTS,
				Keys:           keys,
				ControlSubject: testSubject,
			}))

			s := MustSucceed(streamerSvc.New(ctx, streamer.Config{
				Keys:        []channel.Key{calculation.Key()},
				SendOpenAck: true,
			}))
			sCtx, cancel := signal.WithCancel(ctx)
			inlet, outlet := confluencetestutil.Attach(s)
			defer cancel()
			s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			Eventually(outlet.Outlet()).Should(Receive())
			writtenFr := frame.NewMulti(
				keys,
				[]telem.Series{
					telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5),
					telem.NewSeriesV[float32](1, 2, 3, 4, 5),
					telem.NewSeriesV[float32](-1, -2, -3, -4, -5),
				},
			)
			Expect(w.Write(writtenFr)).To(BeTrue())
			var res streamer.Response
			Eventually(outlet.Outlet()).Should(Receive(&res))
			inlet.Close()
			Eventually(outlet.Outlet()).Should(BeClosed())
			Expect(
				res.Frame.Get(calculation.Key()).Series[0],
			).To(MatchSeriesDataV[float32](0, 0, 0, 0, 0))
		})

		It(
			"Should allow the user to dynamically update the channels being calculated",
			func(ctx SpecContext) {
				calculation := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
					Expression: fmt.Sprintf(
						"return %s + %s",
						dataCh1.Name,
						dataCh2.Name,
					),
				}))
				keys := []channel.Key{indexCh.Key(), dataCh1.Key(), dataCh2.Key()}
				w := MustOpen(node.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:          telem.SecondTS,
					Keys:           keys,
					ControlSubject: testSubject,
				}))

				s := MustSucceed(streamerSvc.New(ctx, streamer.Config{
					Keys:        []channel.Key{},
					SendOpenAck: true,
				}))
				sCtx, cancel := signal.WithCancel(ctx)
				inlet, outlet := confluencetestutil.Attach(s)
				defer cancel()
				s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				Eventually(outlet.Outlet()).Should(Receive())
				inlet.Inlet() <- streamer.Request{
					Keys:         channel.Keys{calculation.Key()},
					AckRequested: true,
				}
				var ack streamer.Response
				Eventually(outlet.Outlet()).Should(Receive(&ack))
				Expect(ack.Ack).To(BeTrue())
				writtenFr := frame.NewMulti(
					keys,
					[]telem.Series{
						telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5),
						telem.NewSeriesV[float32](1, 2, 3, 4, 5),
						telem.NewSeriesV[float32](-1, -2, -3, -4, -5),
					},
				)
				Expect(w.Write(writtenFr)).To(BeTrue())
				var res streamer.Response
				Eventually(outlet.Outlet()).Should(Receive(&res))
				inlet.Close()
				Eventually(outlet.Outlet()).Should(BeClosed())
				Expect(
					res.Frame.Get(calculation.Key()).Series[0],
				).To(MatchSeriesDataV[float32](0, 0, 0, 0, 0))
			},
		)

		It(
			"Should compute when inputs with different indexes arrive in separate frames",
			func(ctx SpecContext) {
				idxA := &channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.TimestampT,
					IsIndex:  true,
				}
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, idxA)
				})).To(Succeed())
				idxB := &channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.TimestampT,
					IsIndex:  true,
				}
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, idxB)
				})).To(Succeed())
				dataA := &channel.Channel{
					Name:       UniqueChannelName(),
					DataType:   telem.Float32T,
					LocalIndex: idxA.LocalKey,
				}
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, dataA)
				})).To(Succeed())
				dataB := &channel.Channel{
					Name:       UniqueChannelName(),
					DataType:   telem.Float32T,
					LocalIndex: idxB.LocalKey,
				}
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, dataB)
				})).To(Succeed())

				calculation := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Float32T,
					Expression: fmt.Sprintf("return %s + %s", dataA.Name, dataB.Name),
				}))

				keysA := []channel.Key{idxA.Key(), dataA.Key()}
				wA := MustOpen(node.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:          telem.SecondTS,
					Keys:           keysA,
					ControlSubject: testSubject,
				}))
				keysB := []channel.Key{idxB.Key(), dataB.Key()}
				wB := MustOpen(node.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:          telem.SecondTS,
					Keys:           keysB,
					ControlSubject: testSubject,
					Sync:           new(true),
				}))

				s := MustSucceed(streamerSvc.New(ctx, streamer.Config{
					Keys:        []channel.Key{calculation.Key()},
					SendOpenAck: true,
				}))
				sCtx, cancel := signal.WithCancel(ctx)
				inlet, outlet := confluencetestutil.Attach(s)
				defer cancel()
				s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				Eventually(outlet.Outlet()).Should(Receive())

				// dataA is the primary input, and a live join drops a primary stamp
				// with no dataB sample. wB waits for its write, so dataB is stored
				// before the frame of dataA.
				Expect(wB.Write(frame.NewMulti(
					keysB,
					[]telem.Series{
						telem.NewSeriesSecondsTSV(1, 2, 3),
						telem.NewSeriesV[float32](1, 2, 3),
					},
				))).To(BeTrue())

				Expect(wA.Write(frame.NewMulti(
					keysA,
					[]telem.Series{
						telem.NewSeriesSecondsTSV(1, 2, 3),
						telem.NewSeriesV[float32](10, 20, 30),
					},
				))).To(BeTrue())

				var res streamer.Response
				Eventually(outlet.Outlet()).Should(Receive(&res))
				Expect(res.Frame.Get(calculation.Key()).Series[0]).To(
					MatchSeriesDataV[float32](11, 22, 33),
				)

				inlet.Close()
				Eventually(outlet.Outlet()).Should(BeClosed())
			},
		)

		It("Should send the time of a calculated channel with its values", func(
			ctx SpecContext,
		) {
			calculation := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				Expression: fmt.Sprintf("return %s + %s", dataCh1.Name, dataCh2.Name),
			}))
			keys := []channel.Key{indexCh.Key(), dataCh1.Key(), dataCh2.Key()}
			w := MustOpen(node.Framer.OpenWriter(ctx, framer.WriterConfig{
				Start:          telem.SecondTS,
				Keys:           keys,
				ControlSubject: testSubject,
			}))
			s := MustSucceed(streamerSvc.New(ctx, streamer.Config{
				Keys:        []channel.Key{calculation.Key()},
				SendOpenAck: true,
			}))
			sCtx, cancel := signal.WithCancel(ctx)
			inlet, outlet := confluencetestutil.Attach(s)
			defer cancel()
			s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			Eventually(outlet.Outlet()).Should(Receive())
			Expect(w.Write(frame.NewMulti(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(1, 2, 3),
				telem.NewSeriesV[float32](1, 2, 3),
				telem.NewSeriesV[float32](1, 2, 3),
			}))).To(BeTrue())
			var res streamer.Response
			Eventually(outlet.Outlet()).Should(Receive(&res))
			inlet.Close()
			Eventually(outlet.Outlet()).Should(BeClosed())
			values := res.Frame.Get(calculation.Key()).Series
			stamps := res.Frame.Get(calculation.Index()).Series
			Expect(values).To(HaveLen(1))
			Expect(stamps).To(HaveLen(1))
			Expect(values[0].Clock).To(Equal(uint32(calculation.Index())))
			Expect(stamps[0].Clock).To(Equal(uint32(calculation.Index())))
			Expect(stamps[0].AlignmentBounds()).To(Equal(values[0].AlignmentBounds()))
			Expect(stamps[0]).To(MatchSeriesDataV[telem.TimeStamp](
				telem.SecondTS, 2*telem.SecondTS, 3*telem.SecondTS,
			))
		})
	})

	Describe("Calculations that fail to start", func() {
		It("Should release the requests of a streamer that fails to open", func(
			ctx SpecContext,
		) {
			createDouble := func() channel.Channel {
				GinkgoHelper()
				base := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
					Virtual:  true,
				}
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &base)
				})).To(Succeed())
				return MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: fmt.Sprintf("return %s * 2", base.Name),
				}))
			}
			broken, healthy := createDouble(), createDouble()
			calc := MustSucceed(calculation.OpenService(ctx, calculation.ServiceConfig{
				DB:           node.DB,
				Framer:       node.Framer,
				Writer:       writerSvc,
				Channel:      channelSvc,
				Calculation:  calcSvc,
				ChannelGraph: channelGraph,
				Compile: func(
					compileCtx context.Context,
					db *gorp.DB,
					cfgs ...compiler.Config,
				) (compiler.Module, error) {
					mod, err := compiler.Compile(compileCtx, db, cfgs...)
					if err == nil && cfgs[0].Channel.Key() == broken.Key() {
						mod.WASM = []byte{1, 2, 3}
					}
					return mod, err
				},
			}))
			defer func() { Expect(calc.Close()).To(Succeed()) }()
			stop := StartRun(calc.Run)
			defer stop()
			svc := MustSucceed(streamer.NewService(streamer.ServiceConfig{
				Framer:      node.Framer,
				Channel:     channelSvc,
				Calculation: calc,
			}))
			Expect(svc.New(ctx, streamer.Config{Keys: channel.Keys{broken.Key()}})).
				Error().To(MatchError(ContainSubstring("failed to open calculator")))
			rm := calc.OpenRequestManager()
			Expect(rm.Set(ctx, channel.Keys{healthy.Key()})).To(Succeed())
			Expect(rm.Close()).To(Succeed())
		})
	})

	Describe("Downsampling", func() {
		It("Should correctly downsample a factor of 2", func(ctx SpecContext) {
			ch := &channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, ch)
			})).To(Succeed())
			keys := []channel.Key{ch.Key()}
			w := MustOpen(node.Framer.OpenWriter(ctx, framer.WriterConfig{
				Start:          telem.Now(),
				Keys:           keys,
				ControlSubject: testSubject,
			}))
			s := MustSucceed(streamerSvc.New(ctx, streamer.Config{
				Keys:             keys,
				SendOpenAck:      true,
				DownsampleFactor: 2,
			}))
			sCtx, cancel := signal.WithCancel(ctx)
			inlet, outlet := confluencetestutil.Attach(s)
			defer cancel()
			s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			Eventually(outlet.Outlet()).Should(Receive())
			writtenFr := frame.NewUnary(ch.Key(), telem.NewSeriesV[float32](1, 2, 3, 4))
			Expect(w.Write(writtenFr)).To(BeTrue())
			var res streamer.Response
			Eventually(outlet.Outlet()).Should(Receive(&res))
			Expect(
				res.Frame.Get(ch.Key()).Series[0],
			).To(MatchSeriesData(writtenFr.Get(ch.Key()).Series[0].Downsample(2)))
			Expect(res.Frame.Get(ch.Key()).Series[0].AlignmentMultiple).
				To(Equal(uint32(2)))
			inlet.Close()
			Eventually(outlet.Outlet()).Should(BeClosed())
		})

		It(
			"Should drop a frame whose samples all lie off the grid",
			func(ctx SpecContext) {
				ch := &channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
					Virtual:  true,
				}
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, ch)
				})).To(Succeed())
				keys := []channel.Key{ch.Key()}
				w := MustOpen(node.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:          telem.Now(),
					Keys:           keys,
					ControlSubject: testSubject,
				}))
				s := MustSucceed(streamerSvc.New(ctx, streamer.Config{
					Keys:             keys,
					SendOpenAck:      true,
					DownsampleFactor: 2,
				}))
				sCtx, cancel := signal.WithCancel(ctx)
				inlet, outlet := confluencetestutil.Attach(s)
				defer cancel()
				s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				Eventually(outlet.Outlet()).Should(Receive())
				for _, v := range []float32{1, 2, 3} {
					Expect(
						w.Write(frame.NewUnary(ch.Key(), telem.NewSeriesV(v))),
					).To(BeTrue())
				}
				var res streamer.Response
				Eventually(outlet.Outlet()).Should(Receive(&res))
				Expect(
					res.Frame.Get(ch.Key()).Series[0],
				).To(MatchSeriesDataV[float32](1))
				Eventually(outlet.Outlet()).Should(Receive(&res))
				Expect(
					res.Frame.Get(ch.Key()).Series[0],
				).To(MatchSeriesDataV[float32](3))
				inlet.Close()
				Eventually(outlet.Outlet()).Should(BeClosed())
			},
		)

		It(
			"Should correctly combine downsampling with calculations",
			func(ctx SpecContext) {
				indexCh := &channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.TimestampT,
					IsIndex:  true,
				}
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, indexCh)
				})).To(Succeed())

				dataCh1 := &channel.Channel{
					Name:       UniqueChannelName(),
					DataType:   telem.Float32T,
					LocalIndex: indexCh.LocalKey,
				}
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, dataCh1)
				})).To(Succeed())

				dataCh2 := &channel.Channel{
					Name:       UniqueChannelName(),
					DataType:   telem.Float32T,
					LocalIndex: indexCh.LocalKey,
				}
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, dataCh2)
				})).To(Succeed())

				calculation := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
					Expression: fmt.Sprintf(
						"return %s + %s",
						dataCh1.Name,
						dataCh2.Name,
					),
				}))

				keys := []channel.Key{indexCh.Key(), dataCh1.Key(), dataCh2.Key()}
				w := MustOpen(node.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:          telem.SecondTS,
					Keys:           keys,
					ControlSubject: testSubject,
				}))

				s := MustSucceed(streamerSvc.New(ctx, streamer.Config{
					Keys:             []channel.Key{calculation.Key()},
					SendOpenAck:      true,
					DownsampleFactor: 2,
				}))

				sCtx, cancel := signal.WithCancel(ctx)
				inlet, outlet := confluencetestutil.Attach(s)
				defer cancel()
				s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				Eventually(outlet.Outlet()).Should(Receive())

				writtenFr := frame.NewMulti(
					keys,
					[]telem.Series{
						telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6, 7, 8),
						telem.NewSeriesV[float32](1, 2, 3, 4, 5, 6, 7, 8),
						telem.NewSeriesV[float32](1, 2, 3, 4, 5, 6, 7, 8),
					},
				)
				Expect(w.Write(writtenFr)).To(BeTrue())

				var res streamer.Response
				Eventually(outlet.Outlet()).Should(Receive(&res))

				expectedValues := []float32{2, 6, 10, 14}
				Expect(
					res.Frame.Get(calculation.Key()).Series[0],
				).To(MatchSeriesDataV(expectedValues...))

				inlet.Close()
				Eventually(outlet.Outlet()).Should(BeClosed())
			},
		)
	})
	Describe("Stateful Calculations", func() {
		// openStateful creates an index, a data channel, and a calculated channel
		// holding a running sum of the data channel, then opens a writer over the
		// concrete channels and a streamer over the calculation.
		type statefulStream struct {
			writer *framer.Writer
			inlet  confluence.Inlet[streamer.Request]
			outlet confluence.Outlet[streamer.Response]
			keys   []channel.Key
			total  channel.Key
		}

		openStateful := func(ctx SpecContext, factor uint32) statefulStream {
			GinkgoHelper()
			indexCh := &channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, indexCh)
			})).To(Succeed())
			dataCh := &channel.Channel{
				Name:       UniqueChannelName(),
				DataType:   telem.Float32T,
				LocalIndex: indexCh.LocalKey,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, dataCh)
			})).To(Succeed())
			total := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Expression: fmt.Sprintf(
					"total f32 $= 0\ntotal = total + %s\nreturn total",
					dataCh.Name,
				),
			}))
			keys := []channel.Key{indexCh.Key(), dataCh.Key()}
			w := MustOpen(node.Framer.OpenWriter(ctx, framer.WriterConfig{
				Start:          telem.SecondTS,
				Keys:           keys,
				ControlSubject: testSubject,
			}))
			s := MustSucceed(streamerSvc.New(ctx, streamer.Config{
				Keys:             []channel.Key{total.Key()},
				SendOpenAck:      true,
				DownsampleFactor: factor,
			}))
			sCtx, cancel := signal.WithCancel(GinkgoT().Context())
			DeferCleanup(cancel)
			inlet, outlet := confluencetestutil.Attach(s)
			s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			Eventually(outlet.Outlet()).Should(Receive())
			return statefulStream{
				writer: w,
				inlet:  inlet,
				outlet: outlet,
				keys:   keys,
				total:  total.Key(),
			}
		}

		writeAt := func(
			st statefulStream,
			start telem.TimeStamp,
			values ...float32,
		) {
			GinkgoHelper()
			stamps := make([]telem.TimeStamp, len(values))
			for i := range values {
				stamps[i] = start + telem.TimeStamp(i)*telem.SecondTS
			}
			Expect(st.writer.Write(frame.NewMulti(
				st.keys,
				[]telem.Series{
					telem.NewSeries(stamps),
					telem.NewSeries(values),
				},
			))).To(BeTrue())
		}

		It("Should carry calculation state across frames", func(ctx SpecContext) {
			st := openStateful(ctx, 0)
			var res streamer.Response
			writeAt(st, telem.SecondTS, 1, 2, 3)
			Eventually(st.outlet.Outlet()).Should(Receive(&res))
			Expect(res.Frame.Get(st.total).Series[0]).
				To(MatchSeriesDataV[float32](1, 3, 6))
			writeAt(st, 4*telem.SecondTS, 4, 5)
			Eventually(st.outlet.Outlet()).Should(Receive(&res))
			Expect(res.Frame.Get(st.total).Series[0]).
				To(MatchSeriesDataV[float32](10, 15))
			Expect(st.writer.Close()).To(Succeed())
			st.inlet.Close()
			Eventually(st.outlet.Outlet()).Should(BeClosed())
		})

		It("Should downsample a calculation after it runs", func(ctx SpecContext) {
			st := openStateful(ctx, 2)
			writeAt(st, telem.SecondTS, 1, 2, 3, 4, 5, 6, 7, 8)
			var res streamer.Response
			Eventually(st.outlet.Outlet()).Should(Receive(&res))
			// The running sum over every sample is 1, 3, 6, 10, 15, 21, 28, 36. Summing
			// a strided input would instead give 1, 4, 9, 16.
			Expect(res.Frame.Get(st.total).Series[0]).
				To(MatchSeriesDataV[float32](1, 6, 15, 28))
			Expect(st.writer.Close()).To(Succeed())
			st.inlet.Close()
			Eventually(st.outlet.Outlet()).Should(BeClosed())
		})
	})

	DescribeTable(
		"Missed markers",
		func(ctx SpecContext, cfg streamer.Config) {
			ch := &channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, ch)
			})).To(Succeed())
			keys := []channel.Key{ch.Key()}
			w := MustOpen(node.Framer.OpenWriter(ctx, framer.WriterConfig{
				Start:          telem.Now(),
				Keys:           keys,
				ControlSubject: testSubject,
			}))
			cfg.Keys = keys
			cfg.SendOpenAck = true
			s := MustSucceed(streamerSvc.New(ctx, cfg))
			sCtx, cancel := signal.WithCancel(ctx)
			defer cancel()
			inlet, outlet := confluencetestutil.Attach(s)
			s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			Eventually(outlet.Outlet()).Should(Receive())
			// Nobody reads the streamer, so its buffers fill and the relay drops
			// frames. The pause lets a throttle block on its first send.
			for batch := range 2 {
				if batch > 0 {
					time.Sleep(300 * time.Millisecond)
				}
				for range 1000 {
					Expect(w.Write(frame.NewUnary(
						ch.Key(),
						telem.NewSeriesV[float32](1),
					))).To(BeTrue())
				}
			}
			var data, markers, firstMarker int
			for done := false; !done; {
				select {
				case res := <-outlet.Outlet():
					if !res.Missed {
						data++
						continue
					}
					if markers == 0 {
						firstMarker = data
					}
					markers++
				case <-time.After(500 * time.Millisecond):
					done = true
				}
			}
			Expect(data).To(BeNumerically(">", 0))
			if cfg.MissedRequested {
				Expect(markers).To(BeNumerically(">", 0))
				// The frames buffered before the drop arrive first.
				Expect(firstMarker).To(BeNumerically(">", 0))
			} else {
				Expect(markers).To(BeZero())
			}
			Expect(w.Close()).To(Succeed())
			inlet.Close()
			Eventually(outlet.Outlet()).Should(BeClosed())
		},
		Entry("requested", streamer.Config{MissedRequested: true}),
		Entry("requested through a throttle", streamer.Config{
			MissedRequested: true,
			ThrottleRate:    telem.Rate(5),
		}),
		Entry("not requested", streamer.Config{}),
	)

	Describe("Throttling", func() {
		It("Should accumulate and throttle frames", func(ctx SpecContext) {
			ch := &channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, ch)
			})).To(Succeed())
			keys := []channel.Key{ch.Key()}
			w := MustOpen(node.Framer.OpenWriter(ctx, framer.WriterConfig{
				Start:          telem.Now(),
				Keys:           keys,
				ControlSubject: testSubject,
			}))

			throttleRate := telem.Rate(5)
			s := MustSucceed(streamerSvc.New(ctx, streamer.Config{
				Keys:         keys,
				SendOpenAck:  true,
				ThrottleRate: throttleRate,
			}))

			sCtx, cancel := signal.WithCancel(ctx)
			inlet, outlet := confluencetestutil.Attach(s)
			defer cancel()
			s.Flow(sCtx, confluence.CloseOutputInletsOnExit())

			Eventually(outlet.Outlet()).Should(Receive())

			writtenFr := frame.NewUnary(ch.Key(), telem.NewSeriesV[float32](1, 2, 3))
			Expect(w.Write(writtenFr)).To(BeTrue())

			var res streamer.Response
			Eventually(outlet.Outlet(), 500*time.Millisecond).Should(Receive(&res))
			Expect(res.Frame.Len()).To(BeNumerically(">", 0))

			inlet.Close()
			Eventually(outlet.Outlet()).Should(BeClosed())
		})

		It("Should send nothing when its input closes first", func(ctx SpecContext) {
			ch := &channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, ch)
			})).To(Succeed())
			s := MustSucceed(streamerSvc.New(ctx, streamer.Config{
				Keys:         []channel.Key{ch.Key()},
				ThrottleRate: telem.Rate(5),
			}))
			sCtx, cancel := signal.Isolated()
			inlet, outlet := confluencetestutil.Attach(s)
			defer cancel()
			s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			inlet.Close()
			select {
			case res, ok := <-outlet.Outlet():
				Expect(ok).To(BeFalse(), "unexpected response: %v", res)
			case <-time.After(2 * time.Second):
				Fail("the streamer did not close its outlet")
			}
		},
		)

		It("Should not throttle when rate is 0", func(ctx SpecContext) {
			ch := &channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, ch)
			})).To(Succeed())
			keys := []channel.Key{ch.Key()}
			w := MustOpen(node.Framer.OpenWriter(ctx, framer.WriterConfig{
				Start:          telem.Now(),
				Keys:           keys,
				ControlSubject: testSubject,
			}))

			s := MustSucceed(streamerSvc.New(ctx, streamer.Config{
				Keys:         keys,
				SendOpenAck:  true,
				ThrottleRate: 0,
			}))

			sCtx, cancel := signal.WithCancel(ctx)
			inlet, outlet := confluencetestutil.Attach(s)
			defer cancel()
			s.Flow(sCtx, confluence.CloseOutputInletsOnExit())

			Eventually(outlet.Outlet()).Should(Receive())

			writtenFr := frame.NewUnary(ch.Key(), telem.NewSeriesV[float32](1, 2, 3))
			Expect(w.Write(writtenFr)).To(BeTrue())

			var res streamer.Response
			Eventually(outlet.Outlet()).Should(Receive(&res))
			Expect(res.Frame.Frame).To(MatchWrittenFrame(writtenFr.Frame))

			inlet.Close()
			Eventually(outlet.Outlet()).Should(BeClosed())
		})

		It("Should combine throttling and downsampling", func(ctx SpecContext) {
			ch := &channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, ch)
			})).To(Succeed())
			keys := []channel.Key{ch.Key()}
			w := MustOpen(node.Framer.OpenWriter(ctx, framer.WriterConfig{
				Start:          telem.Now(),
				Keys:           keys,
				ControlSubject: testSubject,
			}))

			s := MustSucceed(streamerSvc.New(ctx, streamer.Config{
				Keys:             keys,
				SendOpenAck:      true,
				DownsampleFactor: 2,
				ThrottleRate:     telem.Rate(5),
			}))

			sCtx, cancel := signal.WithCancel(ctx)
			inlet, outlet := confluencetestutil.Attach(s)
			defer cancel()
			s.Flow(sCtx, confluence.CloseOutputInletsOnExit())

			Eventually(outlet.Outlet()).Should(Receive())

			writtenFr := frame.NewUnary(
				ch.Key(),
				telem.NewSeriesV[float32](1, 2, 3, 4, 5, 6),
			)
			Expect(w.Write(writtenFr)).To(BeTrue())

			var res streamer.Response
			Eventually(outlet.Outlet(), 500*time.Millisecond).Should(Receive(&res))
			Expect(res.Frame.Len()).To(BeNumerically(">", 0))

			inlet.Close()
			Eventually(outlet.Outlet()).Should(BeClosed())
		})
	})
})
