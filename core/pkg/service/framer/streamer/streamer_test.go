// Copyright 2027 Synnax Labs, Inc.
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
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	alamostestutil "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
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
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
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
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("Streamer", Ordered, func() {
	var (
		node         testutil.Node
		channelSvc   *channel.Service
		creator      calctestutil.Creator
		streamerSvc  *streamer.Service
		calcSvc      *calcsvc.Service
		calc         *calculation.Service
		writerSvc    *writer.Service
		iteratorSvc  *iterator.Service
		channelGraph *calcgraph.Graph
		// logs holds the warnings of the distribution layer.
		logs *observer.ObservedLogs
	)
	// dropWarnings counts the warnings of the relay. It warns about the first frame
	// that it drops for a streamer.
	dropWarnings := func() int {
		return logs.FilterMessageSnippet("dropping frames").Len()
	}
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		var ins alamos.Instrumentation
		ins, logs = alamostestutil.ObservedInstrumentation(zapcore.WarnLevel)
		node = testutil.NewNode(ctx, distribution.LayerConfig{Instrumentation: ins})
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
		channelSvc = OpenService(ctx, node, statusSvc, groups)
		calcSvc = MustOpen(calcsvc.OpenService(ctx, calcsvc.ServiceConfig{
			DB:      node.DB,
			Channel: channelSvc,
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
		iteratorSvc = MustSucceed(iterator.NewService(iterator.ServiceConfig{
			DB:          node.DB,
			Framer:      node.Framer,
			Channel:     channelSvc,
			Calculation: calcSvc,
		}))
		channelGraph = MustOpen(calcgraph.Open(ctx, calcgraph.Config{
			DB:          node.DB,
			Calculation: calcSvc,
			Channel:     channelSvc,
			Status:      statusSvc,
			Group:       groups,
		}))
		StartRun(channelGraph.Run)
		calc = MustOpen(calculation.OpenService(calculation.ServiceConfig{
			DB:           node.DB,
			Framer:       node.Framer,
			Writer:       writerSvc,
			Iterator:     iteratorSvc,
			Channel:      channelSvc,
			Calculation:  calcSvc,
			ChannelGraph: channelGraph,
		}))
		StartRun(calc.Run)
		streamerSvc = MustSucceed(streamer.NewService(streamer.ServiceConfig{
			DB:          node.DB,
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

		DescribeTable("Should accept untimed keys that the streamer requests",
			func(keys, untimed channel.Keys) {
				Expect(streamer.Config{Keys: keys, UntimedKeys: untimed}.Validate()).
					To(Succeed())
			},
			Entry("no untimed keys", channel.Keys{1, 2}, nil),
			Entry("no keys and no untimed keys", nil, nil),
			Entry("a requested key", channel.Keys{1, 2}, channel.Keys{2}),
			Entry("a requested key twice", channel.Keys{1, 2}, channel.Keys{2, 2}),
			Entry(
				"every key of a request that repeats a key",
				channel.Keys{1, 1, 2},
				channel.Keys{1, 2},
			),
		)

		It("Should refuse an untimed key of a streamer that requests no keys", func() {
			Expect(streamer.Config{UntimedKeys: channel.Keys{1}}.Validate()).
				To(MatchError("untimed_keys: channel 1 is not requested"))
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
				Create(ctx, node.DB, channelSvc, ch)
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
			Create(ctx, node.DB, channelSvc, ch)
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

	Describe("Run", func() {
		var key channel.Key
		BeforeEach(func(ctx SpecContext) {
			ch := &channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Create(ctx, node.DB, channelSvc, ch)
			key = ch.Key()
		})
		// run runs a streamer of key until its open ack. It returns the channel with
		// the error of the run.
		run := func(ctx context.Context, cfg streamer.Config) (
			confluence.Inlet[streamer.Request],
			confluence.Outlet[streamer.Response],
			<-chan error,
		) {
			GinkgoHelper()
			cfg.Keys = channel.Keys{key}
			cfg.SendOpenAck = true
			s := MustSucceed(streamerSvc.New(ctx, cfg))
			runner, ok := s.(confluence.Runner)
			Expect(ok).To(BeTrue())
			inlet, outlet := confluencetestutil.Attach(s)
			ended := make(chan error, 1)
			go func() { ended <- runner.Run(ctx) }()
			Eventually(outlet.Outlet()).Should(Receive())
			return inlet, outlet, ended
		}
		entries := []TableEntry{
			Entry("no throttle", streamer.Config{}),
			Entry("a throttle", streamer.Config{ThrottleRate: 100}),
		}
		DescribeTable("Should stream frames until its input closes",
			func(ctx SpecContext, cfg streamer.Config) {
				inlet, outlet, ended := run(ctx, cfg)
				w := MustOpen(node.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:          telem.Now(),
					Keys:           channel.Keys{key},
					ControlSubject: testSubject,
				}))
				written := frame.NewUnary(key, telem.NewSeriesV[float32](1, 2, 3))
				Expect(w.Write(written)).To(BeTrue())
				var res streamer.Response
				Eventually(outlet.Outlet()).Should(Receive(&res))
				Expect(res.Frame.Frame).To(MatchWrittenFrame(written.Frame))
				inlet.Close()
				Eventually(outlet.Outlet()).Should(BeClosed())
				Eventually(ended).Should(Receive(BeNil()))
			},
			entries,
		)
		DescribeTable("Should close its output when its context ends",
			func(ctx SpecContext, cfg streamer.Config) {
				canceled, cancel := context.WithCancel(ctx)
				defer cancel()
				_, outlet, ended := run(canceled, cfg)
				cancel()
				Eventually(ended).Should(Receive(MatchError(context.Canceled)))
				Expect(outlet.Outlet()).To(BeClosed())
			},
			entries,
		)
	})

	Describe("Key update acks", func() {
		DescribeTable("Should deliver a write issued after a key update ack",
			func(ctx SpecContext, cfg streamer.Config) {
				ch := &channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
					Virtual:  true,
				}
				Create(ctx, node.DB, channelSvc, ch)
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
			Create(ctx, node.DB, channelSvc, ch)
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
				Expect(res.KeyUpdate.Named).To(Equal(1))
				Expect(res.KeyUpdate.Keys).To(Equal(channel.Keys{key}))
				res = receive(w, key, outlet)
				Expect(res.Applied).To(Equal(1))
				Expect(res.KeyUpdate.Named).To(Equal(1))
				Expect(res.KeyUpdate.Keys).To(Equal(channel.Keys{key}))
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
				Expect(
					w.Write(frame.NewUnary(key, telem.NewSeriesV[float32](1))),
				).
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
			Expect(
				t.w.Write(frame.NewUnary(t.a, telem.NewSeriesV[float32](1))),
			).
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
			Expect(
				t.w.Write(frame.NewUnary(t.a, telem.NewSeriesV[float32](2))),
			).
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
			dataCh1 *channel.Channel
			dataCh2 *channel.Channel
		)
		BeforeEach(func(ctx SpecContext) {
			dataCh1 = &channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
			}
			Create(ctx, node.DB, channelSvc, dataCh1)
			dataCh2 = &channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
			}
			Create(ctx, node.DB, channelSvc, dataCh2)
		})

		It("Should receive calculated values", func(ctx SpecContext) {
			calculation := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Float32T,
				Expression: fmt.Sprintf("return %s + %s", dataCh1.Name, dataCh2.Name),
			}))
			keys := channel.Keys{dataCh1.Key(), dataCh2.Key()}
			w := MustOpen(node.Framer.OpenWriter(ctx, framer.WriterConfig{
				Start:          telem.SecondTS,
				Keys:           keys,
				ControlSubject: testSubject,
			}))
			keys = append(channel.Keys{w.Clocks()[keys[0]]}, keys...)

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
				keys := channel.Keys{dataCh1.Key(), dataCh2.Key()}
				w := MustOpen(node.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:          telem.SecondTS,
					Keys:           keys,
					ControlSubject: testSubject,
				}))
				keys = append(channel.Keys{w.Clocks()[keys[0]]}, keys...)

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
			"Should compute when inputs on different clocks arrive in separate frames",
			func(ctx SpecContext) {
				dataA := &channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
				}
				Create(ctx, node.DB, channelSvc, dataA)
				dataB := &channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
				}
				Create(ctx, node.DB, channelSvc, dataB)

				calculation := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Float32T,
					Expression: fmt.Sprintf("return %s + %s", dataA.Name, dataB.Name),
				}))

				keysA := channel.Keys{dataA.Key()}
				wA := MustOpen(node.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:          telem.SecondTS,
					Keys:           keysA,
					ControlSubject: testSubject,
				}))
				keysB := channel.Keys{dataB.Key()}
				keysA = append(channel.Keys{wA.Clocks()[dataA.Key()]}, keysA...)
				wB := MustOpen(node.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:          telem.SecondTS,
					Keys:           keysB,
					ControlSubject: testSubject,
					Sync:           new(true),
				}))
				keysB = append(channel.Keys{wB.Clocks()[dataB.Key()]}, keysB...)

				s := MustSucceed(streamerSvc.New(ctx, streamer.Config{
					Keys:        []channel.Key{calculation.Key()},
					SendOpenAck: true,
				}))
				sCtx, cancel := signal.WithCancel(ctx)
				inlet, outlet := confluencetestutil.Attach(s)
				defer cancel()
				s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				Eventually(outlet.Outlet()).Should(Receive())

				write := func(
					w *framer.Writer,
					keys channel.Keys,
					stamps telem.Series,
					data telem.Series,
				) {
					GinkgoHelper()
					Expect(w.Write(frame.NewMulti(
						keys,
						[]telem.Series{stamps, data},
					))).To(BeTrue())
				}
				var (
					values  []float32
					stamps  []telem.TimeStamp
					numbers []telem.Alignment
				)
				// receive reads the outputs up to the one with the value last.
				receive := func(last float32) {
					GinkgoHelper()
					values, stamps, numbers = nil, nil, nil
					for !slices.Contains(values, last) {
						var res streamer.Response
						Eventually(outlet.Outlet()).Should(Receive(&res))
						times := res.Frame.TimeOf(calculation.Key()).Series
						series := res.Frame.Get(calculation.Key()).Series
						Expect(times).To(HaveLen(len(series)))
						for i, s := range series {
							Expect(times[i].AlignmentBounds()).
								To(Equal(s.AlignmentBounds()))
							values = append(values, s.Unmarshal[float32]()...)
							stamps = append(
								stamps, times[i].Unmarshal[telem.TimeStamp]()...,
							)
							for k := range uint32(s.Len()) {
								numbers = append(numbers, s.Alignment.AddSamples(k))
							}
						}
					}
				}

				// What the first frames give depends on what is stored when the join
				// opens. Their last output is the same.
				write(
					wB, keysB,
					telem.NewSeriesSecondsTSV(1, 2, 3),
					telem.NewSeriesV[float32](1, 2, 3),
				)
				write(
					wA, keysA,
					telem.NewSeriesSecondsTSV(1, 2, 3),
					telem.NewSeriesV[float32](10, 20, 30),
				)
				receive(33)
				before := numbers[len(numbers)-1]

				// Slow inputs do not wait for each other. The first to send pairs with
				// the old value of the other, and the last output is right again.
				write(
					wB, keysB,
					telem.NewSeriesSecondsTSV(4, 5),
					telem.NewSeriesV[float32](4, 5),
				)
				receive(35)
				Expect(values).To(Equal([]float32{34, 35}))
				Expect(stamps).To(Equal([]telem.TimeStamp{
					4 * telem.SecondTS, 5 * telem.SecondTS,
				}))
				Expect(numbers[0]).To(BeNumerically(">", before))
				Expect(numbers[1]).To(BeNumerically(">", numbers[0]))
				before = numbers[1]
				write(
					wA, keysA,
					telem.NewSeriesSecondsTSV(4, 5),
					telem.NewSeriesV[float32](40, 50),
				)
				receive(55)
				Expect(values).To(Equal([]float32{55}))
				Expect(stamps).To(Equal([]telem.TimeStamp{5*telem.SecondTS + 1}))
				Expect(numbers[0]).To(BeNumerically(">", before))
				before = numbers[0]

				write(
					wA, keysA,
					telem.NewSeriesSecondsTSV(6, 7),
					telem.NewSeriesV[float32](60, 70),
				)
				receive(75)
				Expect(values).To(Equal([]float32{65, 75}))
				Expect(stamps).To(Equal([]telem.TimeStamp{
					6 * telem.SecondTS, 7 * telem.SecondTS,
				}))
				Expect(numbers[0]).To(BeNumerically(">", before))
				Expect(numbers[1]).To(BeNumerically(">", numbers[0]))
				before = numbers[1]
				write(
					wB, keysB,
					telem.NewSeriesSecondsTSV(6, 7),
					telem.NewSeriesV[float32](6, 7),
				)
				receive(77)
				Expect(values).To(Equal([]float32{77}))
				Expect(stamps).To(Equal([]telem.TimeStamp{7*telem.SecondTS + 1}))
				Expect(numbers[0]).To(BeNumerically(">", before))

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
			keys := channel.Keys{dataCh1.Key(), dataCh2.Key()}
			w := MustOpen(node.Framer.OpenWriter(ctx, framer.WriterConfig{
				Start:          telem.SecondTS,
				Keys:           keys,
				ControlSubject: testSubject,
			}))
			keys = append(channel.Keys{w.Clocks()[keys[0]]}, keys...)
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
			clock := compiler.OwnClock(calculation.Key())
			stamps := res.Frame.Get(clock).Series
			Expect(values).To(HaveLen(1))
			Expect(stamps).To(HaveLen(1))
			Expect(values[0].Clock).To(Equal(uint32(clock)))
			Expect(stamps[0].Clock).To(Equal(uint32(clock)))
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
				Create(ctx, node.DB, channelSvc, &base)
				return MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: fmt.Sprintf("return %s * 2", base.Name),
				}))
			}
			broken, healthy := createDouble(), createDouble()
			calc := MustSucceed(calculation.OpenService(calculation.ServiceConfig{
				DB:           node.DB,
				Framer:       node.Framer,
				Writer:       writerSvc,
				Iterator:     iteratorSvc,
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
				DB:          node.DB,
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

	Describe("Video", func() {
		// session is a streamer of a video, a float32, and a timestamp channel, with a
		// writer of all three.
		type session struct {
			video, number, stamp channel.Key
			w                    *framer.Writer
			inlet                confluence.Inlet[streamer.Config]
			outlet               confluence.Outlet[streamer.Response]
			// now is the time of the streamer, and reads counts its reads of the time.
			now, reads *atomic.Int64
		}

		// openWith opens a session. Its video channel is virtual unless stored is true.
		openWith := func(
			ctx SpecContext,
			cfg streamer.Config,
			stored bool,
		) session {
			GinkgoHelper()
			chs := []channel.Channel{
				{Name: UniqueChannelName(), DataType: telem.VideoT, Virtual: !stored},
				{Name: UniqueChannelName(), DataType: telem.Float32T, Virtual: true},
				{Name: UniqueChannelName(), DataType: telem.TimestampT, Virtual: true},
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &chs)
			})).To(Succeed())
			s := session{
				video:  chs[0].Key(),
				number: chs[1].Key(),
				stamp:  chs[2].Key(),
				now:    new(atomic.Int64),
				reads:  new(atomic.Int64),
			}
			svc := MustSucceed(streamer.NewService(streamer.ServiceConfig{
				DB:          node.DB,
				Framer:      node.Framer,
				Channel:     channelSvc,
				Calculation: calc,
				Now: func() telem.TimeStamp {
					// A count before the load would let a spec move the time in
					// between.
					now := telem.TimeStamp(s.now.Load())
					s.reads.Add(1)
					return now
				},
			}))
			cfg.Keys = channel.Keys{s.video, s.number, s.stamp}
			cfg.SendOpenAck = true
			seg := MustSucceed(svc.New(ctx, cfg))
			sCtx, cancel := signal.WithCancel(GinkgoT().Context())
			DeferCleanup(cancel)
			s.inlet, s.outlet = confluencetestutil.Attach(seg)
			seg.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			Eventually(s.outlet.Outlet()).Should(Receive())
			s.w = MustOpen(node.Framer.OpenWriter(ctx, framer.WriterConfig{
				Start:          telem.Now(),
				Keys:           cfg.Keys,
				ControlSubject: testSubject,
			}))
			return s
		}
		open := func(ctx SpecContext, cfg streamer.Config) session {
			GinkgoHelper()
			return openWith(ctx, cfg, false)
		}

		key := func(data ...byte) []byte { return append([]byte{1, 1}, data...) }
		delta := func(data ...byte) []byte { return append([]byte{0, 1}, data...) }
		video := func(samples ...[]byte) telem.Series {
			s := telem.Series{DataType: telem.VideoT}
			for _, sample := range samples {
				s.Data = append(s.Data, telem.MarshalVariableSample(sample)...)
			}
			return s
		}

		// write writes a copy, since some specs write one frame several times.
		write := func(s session, fr frame.Frame) {
			GinkgoHelper()
			Expect(s.w.Write(frame.Alloc(fr.Count()).Extend(fr))).To(BeTrue())
		}
		// Some specs wait for hundreds of responses, one at a time.
		const polling = 100 * time.Microsecond
		// queueFrame writes fr, and waits until the streamer, which nobody reads, takes
		// it.
		queueFrame := func(s session, fr frame.Frame) {
			GinkgoHelper()
			before := s.reads.Load()
			write(s, fr)
			Eventually(s.reads.Load).
				WithPolling(polling).
				Should(BeNumerically(">", before))
		}
		// queue does the same for samples of the video channel.
		queue := func(s session, samples ...[]byte) {
			GinkgoHelper()
			queueFrame(s, frame.NewUnary(s.video, video(samples...)))
		}
		next := func(s session) (res streamer.Response) {
			GinkgoHelper()
			Eventually(s.outlet.Outlet()).
				WithPolling(polling).
				Should(Receive(&res))
			return res
		}
		// samples returns the video samples of the next response.
		samples := func(s session) [][]byte {
			GinkgoHelper()
			res := next(s)
			Expect(res.Missed).To(BeFalse())
			held := res.Frame.Get(s.video).Series
			out := make([][]byte, 0, len(held))
			for _, series := range held {
				out = append(out, series.Unmarshal[[]byte]()...)
			}
			return out
		}
		update := func(s session, keys ...channel.Key) {
			GinkgoHelper()
			s.inlet.Inlet() <- streamer.Config{Keys: keys, AckRequested: true}
			Expect(next(s).Ack).To(BeTrue())
		}
		// watch opens a streamer of the relay that gets each later frame of key.
		watch := func(
			ctx SpecContext,
			key channel.Key,
		) confluence.Outlet[framer.StreamerResponse] {
			GinkgoHelper()
			seg := MustSucceed(node.Framer.NewStreamer(framer.StreamerConfig{
				Keys:        channel.Keys{key},
				SendOpenAck: new(true),
			}))
			sCtx, cancel := signal.WithCancel(ctx)
			DeferCleanup(cancel)
			_, outlet := confluencetestutil.Attach(seg)
			seg.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			Eventually(outlet.Outlet()).Should(Receive())
			return outlet
		}
		closeStream := func(s session) {
			GinkgoHelper()
			s.inlet.Close()
			Eventually(s.outlet.Outlet()).Should(BeClosed())
		}

		It("Should start a new reader at a keyframe with no missed marker", func(
			ctx SpecContext,
		) {
			s := open(ctx, streamer.Config{MissedRequested: true})
			write(s, frame.NewUnary(s.video, video(delta(1))))
			write(s, frame.NewUnary(s.video, video(delta(2), key(3), delta(4))))
			write(s, frame.NewUnary(s.video, video(delta(5))))
			res := next(s)
			Expect(res.Missed).To(BeFalse())
			series := res.Frame.Get(s.video).Series[0]
			Expect(series.Unmarshal[[]byte]()).To(Equal([][]byte{key(3), delta(4)}))
			Expect(series.Alignment.SampleIndex()).To(Equal(uint32(2)))
			Expect(samples(s)).To(Equal([][]byte{delta(5)}))
			closeStream(s)
		})

		It("Should keep the samples of the other channels of a frame that waits for "+
			"a keyframe", func(ctx SpecContext) {
			s := open(ctx, streamer.Config{})
			write(s, frame.NewMulti(
				[]channel.Key{s.video, s.number},
				[]telem.Series{video(delta(1)), telem.NewSeriesV[float32](7)},
			))
			res := next(s)
			Expect(res.Frame.KeysSlice()).To(Equal([]channel.Key{s.number}))
			Expect(res.Frame.Get(s.number).Series[0]).To(MatchSeriesDataV[float32](7))
			closeStream(s)
		})

		DescribeTable("Should queue its backlog for a slow reader", func(
			ctx SpecContext,
			cfg streamer.Config,
			backlog int,
		) {
			s := open(ctx, cfg)
			for range 1000 {
				write(s, frame.NewUnary(s.number, telem.NewSeriesV[float32](1)))
			}
			// The streamer reads the time once for each response that it takes.
			Eventually(s.reads.Load).Should(BeEquivalentTo(backlog + 1))
			Consistently(s.reads.Load, 50*time.Millisecond).
				Should(BeEquivalentTo(backlog + 1))
			closeStream(s)
		},
			Entry("one response by default", streamer.Config{}, 1),
			Entry("the backlog that it opens with", streamer.Config{Backlog: 20}, 20),
		)

		It("Should hold more video than the response limit for a slow reader", func(
			ctx SpecContext,
		) {
			s := open(ctx, streamer.Config{MissedRequested: true})
			queue(s, key(0))
			for i := range streamer.ResponseBufferSize + 50 {
				queue(s, delta(byte(i)))
			}
			Expect(samples(s)).To(Equal([][]byte{key(0)}))
			for i := range streamer.ResponseBufferSize + 50 {
				Expect(samples(s)).To(Equal([][]byte{delta(byte(i))}))
			}
			closeStream(s)
		})

		It("Should drop video older than 2 s up to the next keyframe", func(
			ctx SpecContext,
		) {
			s := open(ctx, streamer.Config{MissedRequested: true})
			queue(s, key(1))
			s.now.Add(int64(2*telem.Second + 1))
			queue(s, delta(2))
			queue(s, key(3))
			res := next(s)
			Expect(res.Missed).To(BeTrue())
			Expect(res.MissedRanges).To(HaveLen(1))
			Expect(res.MissedRanges).To(HaveKey(s.video))
			Expect(samples(s)).To(Equal([][]byte{key(3)}))
			closeStream(s)
		})

		It("Should keep video that is exactly 2 s old", func(ctx SpecContext) {
			s := open(ctx, streamer.Config{})
			queue(s, key(1))
			s.now.Add(int64(2 * telem.Second))
			queue(s, delta(2))
			Expect(samples(s)).To(Equal([][]byte{key(1)}))
			Expect(samples(s)).To(Equal([][]byte{delta(2)}))
			closeStream(s)
		})

		It("Should drop video up to the newest keyframe that it holds", func(
			ctx SpecContext,
		) {
			s := open(ctx, streamer.Config{MissedRequested: true})
			queue(s, key(1))
			s.now.Add(int64(telem.Second))
			queue(s, key(2))
			queue(s, delta(3), key(4), delta(5))
			queue(s, delta(6))
			s.now.Add(int64(3 * telem.Second / 2))
			queue(s, delta(7))
			res := next(s)
			Expect(res.Missed).To(BeTrue())
			Expect(res.MissedRanges).To(HaveKey(s.video))
			Expect(samples(s)).To(Equal([][]byte{key(4), delta(5)}))
			Expect(samples(s)).To(Equal([][]byte{delta(6)}))
			Expect(samples(s)).To(Equal([][]byte{delta(7)}))
			closeStream(s)
		})

		It("Should drop old video while a full backlog stops new frames", func(
			ctx SpecContext,
		) {
			s := open(ctx, streamer.Config{MissedRequested: true})
			queue(s, key(1))
			queue(s, delta(2))
			queueFrame(s, frame.NewUnary(s.number, telem.NewSeriesV[float32](7)))
			s.now.Add(int64(3 * telem.Second))
			// The streamer already offers this response.
			Expect(samples(s)).To(Equal([][]byte{key(1)}))
			Expect(next(s).Frame.KeysSlice()).To(Equal([]channel.Key{s.number}))
			write(s, frame.NewUnary(s.video, video(key(3))))
			Expect(next(s).MissedRanges).To(HaveKey(s.video))
			Expect(samples(s)).To(Equal([][]byte{key(3)}))
			closeStream(s)
		})

		It("Should drop old video that a full backlog held once there is room", func(
			ctx SpecContext,
		) {
			s := open(ctx, streamer.Config{MissedRequested: true, Backlog: 2})
			number := frame.NewUnary(s.number, telem.NewSeriesV[float32](7))
			queueFrame(s, number)
			queue(s, key(1))
			queueFrame(s, number)
			s.now.Add(int64(3 * telem.Second))
			Expect(next(s).Frame.KeysSlice()).To(Equal([]channel.Key{s.number}))
			Expect(next(s).Frame.KeysSlice()).To(Equal([]channel.Key{s.number}))
			queue(s, key(3))
			Expect(next(s).MissedRanges).To(HaveKey(s.video))
			Expect(samples(s)).To(Equal([][]byte{key(3)}))
			closeStream(s)
		})

		It("Should not count a series with no samples as old video", func(
			ctx SpecContext,
		) {
			s := open(ctx, streamer.Config{MissedRequested: true})
			write(s, frame.NewUnary(s.video, video(key(1))))
			Expect(samples(s)).To(Equal([][]byte{key(1)}))
			queue(s)
			s.now.Add(int64(3 * telem.Second))
			queue(s, delta(2))
			Expect(samples(s)).To(BeEmpty())
			Expect(samples(s)).To(Equal([][]byte{delta(2)}))
			closeStream(s)
		})

		It("Should drop video over 16 MB and send no marker that the reader did not "+
			"ask for", func(ctx SpecContext) {
			s := open(ctx, streamer.Config{})
			large := make([]byte, 6*telem.Megabyte)
			queue(s, key(large...))
			queue(s, delta(large...))
			queue(s, delta(large...))
			queue(s, key(3))
			Expect(samples(s)).To(Equal([][]byte{key(3)}))
			closeStream(s)
		})

		It("Should count each series of a frame toward 16 MB", func(ctx SpecContext) {
			s := open(ctx, streamer.Config{})
			large := make([]byte, 6*telem.Megabyte)
			queue(s, key(large...))
			queueFrame(s, frame.NewMulti(
				[]channel.Key{s.video, s.video},
				[]telem.Series{video(delta(large...)), video(delta(large...))},
			))
			queueFrame(s, frame.NewUnary(s.number, telem.NewSeriesV[float32](7)))
			Expect(next(s).Frame.KeysSlice()).To(Equal([]channel.Key{s.number}))
			closeStream(s)
		})

		It("Should send a keyframe larger than 16 MB", func(ctx SpecContext) {
			s := open(ctx, streamer.Config{})
			large := key(make([]byte, 17*telem.Megabyte)...)
			queue(s, large)
			got := samples(s)
			Expect(got).To(HaveLen(1))
			Expect(got[0]).To(HaveLen(len(large)))
			closeStream(s)
		})

		It("Should keep the other channels of a frame whose video it drops", func(
			ctx SpecContext,
		) {
			s := open(ctx, streamer.Config{Backlog: 2})
			queueFrame(s, frame.NewMulti(
				[]channel.Key{s.video, s.number},
				[]telem.Series{video(key(1)), telem.NewSeriesV[float32](7)},
			))
			s.now.Add(int64(3 * telem.Second))
			queue(s, delta(2))
			queue(s, key(3))
			res := next(s)
			Expect(res.Frame.KeysSlice()).To(Equal([]channel.Key{s.number}))
			Expect(samples(s)).To(Equal([][]byte{key(3)}))
			closeStream(s)
		})

		Describe("Times", func() {
			// timed returns a frame of video at second, as a camera that saves writes.
			timed := func(
				s session,
				second telem.TimeStamp,
				samples ...[]byte,
			) frame.Frame {
				return frame.NewMulti(
					[]channel.Key{s.w.Clocks()[s.video], s.video},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(second),
						video(samples...),
					},
				)
			}
			number := func(s session) frame.Frame {
				return frame.NewUnary(s.number, telem.NewSeriesV[float32](7))
			}

			It("Should send each frame of stored video with its time", func(
				ctx SpecContext,
			) {
				s := openWith(ctx, streamer.Config{}, true)
				write(s, timed(s, 10, key(1)))
				res := next(s)
				Expect(res.Frame.Get(s.video).Len()).To(Equal(int64(1)))
				times := res.Frame.TimeOf(s.video).Series
				Expect(times).To(HaveLen(1))
				Expect(times[0]).To(MatchSeriesData(telem.NewSeriesSecondsTSV(10)))
				closeStream(s)
			})

			It("Should drop the times of the video it drops", func(ctx SpecContext) {
				s := openWith(ctx, streamer.Config{Backlog: 2}, true)
				queueFrame(s, timed(s, 10, key(1)))
				queueFrame(s, timed(s, 11, delta(2)))
				s.now.Add(int64(3 * telem.Second))
				queueFrame(s, timed(s, 12, delta(3)))
				// The times of the three frames would fill the backlog, which stops
				// the numbers.
				queueFrame(s, number(s))
				Expect(next(s).Frame.KeysSlice()).To(Equal([]channel.Key{s.number}))
				closeStream(s)
			})

			// A reader finds the time of a sample by its alignment.
			It("Should keep the alignment of video that it cuts to its times", func(
				ctx SpecContext,
			) {
				s := openWith(ctx, streamer.Config{}, true)
				write(s, frame.NewMulti(
					[]channel.Key{s.w.Clocks()[s.video], s.video},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(10, 11, 12, 13),
						video(delta(1), delta(2), key(3), delta(4)),
					},
				))
				fr := next(s).Frame
				kept, times := fr.Get(s.video).Series, fr.TimeOf(s.video).Series
				Expect(kept).To(HaveLen(1))
				Expect(kept[0].Len()).To(Equal(int64(2)))
				Expect(times).To(HaveLen(1))
				Expect(times[0]).To(MatchSeriesData(
					telem.NewSeriesSecondsTSV(10, 11, 12, 13),
				))
				Expect(kept[0].Alignment).To(Equal(times[0].Alignment.AddSamples(2)))
				closeStream(s)
			})

			It("Should send no times before the first keyframe", func(ctx SpecContext) {
				s := openWith(ctx, streamer.Config{}, true)
				write(s, timed(s, 10, delta(1)))
				write(s, timed(s, 11, key(2)))
				Expect(samples(s)).To(Equal([][]byte{key(2)}))
				closeStream(s)
			})

			It("Should keep a timestamp channel beside the video it drops", func(
				ctx SpecContext,
			) {
				s := open(ctx, streamer.Config{})
				write(s, frame.NewMulti(
					[]channel.Key{s.video, s.stamp},
					[]telem.Series{video(delta(1)), telem.NewSeriesSecondsTSV(5)},
				))
				res := next(s)
				Expect(res.Frame.KeysSlice()).To(Equal([]channel.Key{s.stamp}))
				Expect(res.Frame.Get(s.stamp).Series[0]).
					To(MatchSeriesData(telem.NewSeriesSecondsTSV(5)))
				closeStream(s)
			})

			It("Should keep the times that the reader asks for", func(ctx SpecContext) {
				s := openWith(ctx, streamer.Config{Backlog: 3}, true)
				clock := s.w.Clocks()[s.video]
				update(s, s.video, clock)
				queueFrame(s, timed(s, 10, key(1)))
				s.now.Add(int64(3 * telem.Second))
				queueFrame(s, timed(s, 11, delta(2)))
				for _, second := range []telem.TimeStamp{10, 11} {
					fr := next(s).Frame
					Expect(fr.KeysSlice()).To(Equal([]channel.Key{clock}))
					Expect(fr.Get(clock).Series[0]).
						To(MatchSeriesData(telem.NewSeriesSecondsTSV(second)))
				}
				closeStream(s)
			})
		})

		DescribeTable("Should wait for a keyframe after the relay drops video", func(
			ctx SpecContext,
			after ...telem.Series,
		) {
			s := open(ctx, streamer.Config{
				MissedRequested: true,
				Backlog:         streamer.ResponseBufferSize,
			})
			queue(s, key(1))
			number := frame.NewUnary(s.number, telem.NewSeriesV[float32](1))
			for range streamer.ResponseBufferSize {
				queueFrame(s, number)
			}
			// The streamer takes no more, so video fills the relay's buffer for it. The
			// relay serves the streamers in the order that they opened: it has warned
			// of a drop once the watcher has the frame.
			watcher := watch(ctx, s.video)
			before := dropWarnings()
			for written := 0; dropWarnings() == before; written++ {
				Expect(written).To(BeNumerically("<", 1000), "the relay drops no video")
				write(s, frame.NewUnary(s.video, video(delta(2))))
				Eventually(watcher.Outlet()).Should(Receive())
			}
			Expect(samples(s)).To(Equal([][]byte{key(1)}))
			// The marker comes after the frames that the relay held before the drop.
			var res streamer.Response
			for lost := false; !lost; _, lost = res.MissedRanges[s.video] {
				res = next(s)
			}
			for _, series := range after {
				write(s, frame.NewUnary(s.video, series))
			}
			res = next(s)
			Expect(res.Missed).To(BeTrue())
			Expect(res.MissedRanges).To(HaveKey(s.video))
			Expect(samples(s)).To(Equal([][]byte{key(4)}))
			closeStream(s)
		},
			Entry("in a later frame", video(delta(3)), video(key(4))),
			Entry("in the same frame", video(delta(3), key(4))),
		)

		It("Should start at a keyframe when a request adds a channel back", func(
			ctx SpecContext,
		) {
			s := open(ctx, streamer.Config{MissedRequested: true})
			write(s, frame.NewUnary(s.video, video(key(1))))
			Expect(samples(s)).To(Equal([][]byte{key(1)}))
			update(s, s.number)
			write(s, frame.NewUnary(s.video, video(delta(2))))
			update(s, s.video, s.number)
			write(s, frame.NewUnary(s.video, video(delta(3))))
			write(s, frame.NewUnary(s.video, video(key(4))))
			Expect(samples(s)).To(Equal([][]byte{key(4)}))
			closeStream(s)
		})

		It("Should start at a keyframe when a channel leaves and returns with no "+
			"response between", func(ctx SpecContext) {
			s := open(ctx, streamer.Config{MissedRequested: true})
			write(s, frame.NewUnary(s.video, video(key(1))))
			Expect(samples(s)).To(Equal([][]byte{key(1)}))
			s.inlet.Inlet() <- streamer.Config{Keys: channel.Keys{s.number}}
			update(s, s.video, s.number)
			write(s, frame.NewUnary(s.video, video(delta(2))))
			write(s, frame.NewUnary(s.video, video(key(3))))
			Expect(samples(s)).To(Equal([][]byte{key(3)}))
			closeStream(s)
		})

		It("Should send the queued video of a channel that a request removes", func(
			ctx SpecContext,
		) {
			s := open(ctx, streamer.Config{})
			queue(s, key(1))
			s.inlet.Inlet() <- streamer.Config{
				Keys:         channel.Keys{s.number},
				AckRequested: true,
			}
			Expect(samples(s)).To(Equal([][]byte{key(1)}))
			Expect(next(s).Ack).To(BeTrue())
			closeStream(s)
		})

		It("Should send each frame of video through a throttle", func(ctx SpecContext) {
			s := open(ctx, streamer.Config{ThrottleRate: 100})
			want := [][]byte{key(1), delta(2), delta(3), key(4), delta(5)}
			for _, sample := range want {
				write(s, frame.NewUnary(s.video, video(sample)))
			}
			var got [][]byte
			for len(got) < len(want) {
				got = append(got, samples(s)...)
			}
			Expect(got).To(Equal(want))
			closeStream(s)
		})

		It("Should not stop a channel that each request keeps", func(ctx SpecContext) {
			s := open(ctx, streamer.Config{})
			write(s, frame.NewUnary(s.video, video(key(1))))
			Expect(samples(s)).To(Equal([][]byte{key(1)}))
			update(s, s.video)
			write(s, frame.NewUnary(s.video, video(delta(2))))
			Expect(samples(s)).To(Equal([][]byte{delta(2)}))
			closeStream(s)
		})

		It("Should send the queued video after its input closes", func(
			ctx SpecContext,
		) {
			s := open(ctx, streamer.Config{})
			queue(s, key(1))
			queue(s, delta(2))
			s.inlet.Close()
			Expect(samples(s)).To(Equal([][]byte{key(1)}))
			Expect(samples(s)).To(Equal([][]byte{delta(2)}))
			Eventually(s.outlet.Outlet()).Should(BeClosed())
		})

		It("Should refuse to downsample a video channel", func(ctx SpecContext) {
			ch := &channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.VideoT,
				Virtual:  true,
			}
			Create(ctx, node.DB, channelSvc, ch)
			refused := MatchError(fmt.Sprintf(
				"downsample_factor: cannot downsample video channel %d", ch.Key(),
			))
			Expect(streamerSvc.New(ctx, streamer.Config{
				Keys:             channel.Keys{ch.Key()},
				DownsampleFactor: 2,
			})).Error().To(refused)

			s := MustSucceed(streamerSvc.New(ctx, streamer.Config{DownsampleFactor: 2}))
			sCtx, cancel := signal.Isolated()
			defer cancel()
			inlet, outlet := confluencetestutil.Attach(s)
			s.Flow(
				sCtx,
				confluence.CloseOutputInletsOnExit(),
				confluence.CancelOnFail(),
			)
			inlet.Inlet() <- streamer.Config{Keys: channel.Keys{ch.Key()}}
			Eventually(outlet.Outlet()).Should(BeClosed())
			Expect(sCtx.Wait()).To(refused)
		})
	})

	Describe("Downsampling", func() {
		It("Should correctly downsample a factor of 2", func(ctx SpecContext) {
			ch := &channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Create(ctx, node.DB, channelSvc, ch)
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
				Create(ctx, node.DB, channelSvc, ch)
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
				dataCh1 := &channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
				}
				Create(ctx, node.DB, channelSvc, dataCh1)

				dataCh2 := &channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
				}
				Create(ctx, node.DB, channelSvc, dataCh2)

				calculation := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
					Expression: fmt.Sprintf(
						"return %s + %s",
						dataCh1.Name,
						dataCh2.Name,
					),
				}))

				keys := channel.Keys{dataCh1.Key(), dataCh2.Key()}
				w := MustOpen(node.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:          telem.SecondTS,
					Keys:           keys,
					ControlSubject: testSubject,
				}))
				keys = append(channel.Keys{w.Clocks()[keys[0]]}, keys...)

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
		// openStateful creates a data channel and a calculated channel holding a
		// running sum of it, then opens a writer over the data channel and a streamer
		// over the calculation. The keys are those of a frame: the clock of the writer
		// and the data channel.
		type statefulStream struct {
			writer *framer.Writer
			inlet  confluence.Inlet[streamer.Request]
			outlet confluence.Outlet[streamer.Response]
			keys   []channel.Key
			total  channel.Key
		}

		openStateful := func(ctx SpecContext, factor uint32) statefulStream {
			GinkgoHelper()
			dataCh := &channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
			}
			Create(ctx, node.DB, channelSvc, dataCh)
			total := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Expression: fmt.Sprintf(
					"total f32 $= 0\ntotal = total + %s\nreturn total",
					dataCh.Name,
				),
			}))
			keys := channel.Keys{dataCh.Key()}
			w := MustOpen(node.Framer.OpenWriter(ctx, framer.WriterConfig{
				Start:          telem.SecondTS,
				Keys:           keys,
				ControlSubject: testSubject,
			}))
			keys = append(channel.Keys{w.Clocks()[keys[0]]}, keys...)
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
			Create(ctx, node.DB, channelSvc, ch)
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
			_, outlet := confluencetestutil.Attach(s)
			s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			Eventually(outlet.Outlet()).Should(Receive())
			write := func(value float32) {
				GinkgoHelper()
				Expect(w.Write(frame.NewUnary(
					ch.Key(),
					telem.NewSeriesV(value),
				))).To(BeTrue())
			}
			// Nobody reads the streamer, so its buffers fill.
			before := dropWarnings()
			Eventually(func() int {
				for range 100 {
					write(1)
				}
				return dropWarnings()
			}).
				WithContext(ctx).
				WithTimeout(10*time.Second).
				Should(BeNumerically(">", before), "the relay reported no drop")
			// A frame from after the drop arrives after the marker. The relay can drop
			// that frame too, so each turn writes another one.
			var data, markers, firstMarker int
			for later := false; !later; {
				write(2)
				var res streamer.Response
				Eventually(outlet.Outlet()).
					WithPolling(100 * time.Microsecond).
					Should(Receive(&res))
				if res.Missed {
					if markers == 0 {
						firstMarker = data
					}
					markers++
					continue
				}
				data++
				for _, series := range res.Frame.Get(ch.Key()).Series {
					later = later || slices.Contains(series.Unmarshal[float32](), 2)
				}
			}
			if cfg.MissedRequested {
				Expect(markers).To(BeNumerically(">", 0))
				// The frames buffered before the drop arrive first.
				Expect(firstMarker).To(BeNumerically(">", 0))
			} else {
				Expect(markers).To(BeZero())
			}
			Expect(w.Close()).To(Succeed())
			// After a close of the inlet, each stage first sends the responses it
			// holds.
			cancel()
			Eventually(outlet.Outlet()).Should(BeClosed())
		},
		Entry("requested", streamer.Config{MissedRequested: true}),
		Entry("requested through a throttle", streamer.Config{
			MissedRequested: true,
			ThrottleRate:    100_000,
		}),
		Entry("not requested", streamer.Config{}),
	)

	Describe("Throttled calculations", func() {
		type source struct {
			clock, input, sum, double, chain channel.Key
			w                                *framer.Writer
		}

		// openSource creates a data channel, two calculations of it, and a calculation
		// of the first one. It opens a writer of the data channel, whose clock times
		// them all.
		openSource := func(ctx SpecContext) source {
			GinkgoHelper()
			input := &channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
			}
			Create(ctx, node.DB, channelSvc, input)
			calculate := func(format, of string) channel.Channel {
				GinkgoHelper()
				return MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Float32T,
					Expression: fmt.Sprintf(format, of),
				}))
			}
			sum := calculate("return %s + 1", input.Name)
			w := MustOpen(node.Framer.OpenWriter(ctx, framer.WriterConfig{
				Start:          telem.SecondTS,
				Keys:           channel.Keys{input.Key()},
				ControlSubject: testSubject,
			}))
			return source{
				clock:  w.Clocks()[input.Key()],
				input:  input.Key(),
				sum:    sum.Key(),
				double: calculate("return %s * 2", input.Name).Key(),
				chain:  calculate("return %s + 1", sum.Name).Key(),
				w:      w,
			}
		}

		// write writes count frames of 4 samples, one second apart, after the first
		// skip samples of src, and returns the stamps of the samples that a stream
		// with factor keeps.
		write := func(src source, skip, count int, factor uint32) []telem.TimeStamp {
			GinkgoHelper()
			const size = 4
			var kept []telem.TimeStamp
			for i := range count {
				stamps := make([]telem.TimeStamp, size)
				values := make([]float32, size)
				for j := range size {
					sample := skip + i*size + j
					stamps[j] = telem.TimeStamp(sample+1) * telem.SecondTS
					values[j] = float32(sample)
					if factor <= 1 || sample%int(factor) == 0 {
						kept = append(kept, stamps[j])
					}
				}
				Expect(src.w.Write(frame.NewMulti(
					[]channel.Key{src.clock, src.input},
					[]telem.Series{telem.NewSeries(stamps), telem.NewSeries(values)},
				))).To(BeTrue())
				// The pause spreads the frames over the periods of the throttle.
				time.Sleep(2 * time.Millisecond)
			}
			return kept
		}

		// open opens a streamer of cfg, with the backlog of the API, and takes its open
		// response.
		open := func(ctx SpecContext, cfg streamer.Config) (
			confluence.Inlet[streamer.Config],
			confluence.Outlet[streamer.Response],
		) {
			GinkgoHelper()
			cfg.SendOpenAck = true
			cfg.Backlog = streamer.ResponseBufferSize
			sCtx, cancel := signal.WithCancel(GinkgoT().Context())
			DeferCleanup(cancel)
			s := MustSucceed(streamerSvc.New(ctx, cfg))
			inlet, outlet := confluencetestutil.Attach(s)
			s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			Eventually(outlet.Outlet()).Should(Receive())
			DeferCleanup(func() {
				inlet.Close()
				Eventually(func(g Gomega) {
					for {
						select {
						case _, ok := <-outlet.Outlet():
							if !ok {
								return
							}
						default:
							g.Expect(outlet.Outlet()).To(BeClosed())
						}
					}
				}).Should(Succeed())
			})
			return inlet, outlet
		}

		// at returns the alignment of the sample of s at position i.
		at := func(s telem.Series, i int) telem.Alignment {
			return s.Alignment + telem.Alignment(i*int(s.Multiple()))
		}

		// stampsIn returns the stamps of src in res by alignment. A response holds each
		// of them once.
		stampsIn := func(
			g Gomega,
			src source,
			res streamer.Response,
		) map[telem.Alignment]telem.TimeStamp {
			GinkgoHelper()
			stamps := make(map[telem.Alignment]telem.TimeStamp)
			for _, s := range res.Frame.Get(src.clock).Series {
				for i, stamp := range s.Unmarshal[telem.TimeStamp]() {
					g.Expect(stamps).ToNot(HaveKey(at(s, i)))
					stamps[at(s, i)] = stamp
				}
			}
			return stamps
		}

		// timesOf returns the stamp of each sample of key, a channel of src, in res.
		timesOf := func(
			src source,
			res streamer.Response,
			key channel.Key,
		) []telem.TimeStamp {
			GinkgoHelper()
			var times []telem.TimeStamp
			stamps := stampsIn(Default, src, res)
			for _, s := range res.Frame.Get(key).Series {
				Expect(s.Clock).To(Equal(uint32(src.clock)))
				for i := range int(s.Len()) {
					Expect(stamps).To(HaveKey(at(s, i)))
					times = append(times, stamps[at(s, i)])
				}
			}
			return times
		}

		// expectTimed checks that res holds the stamp of each sample of the
		// calculations of src in it. Each value tells which sample of the input it
		// comes from.
		expectTimed := func(g Gomega, src source, res streamer.Response) {
			GinkgoHelper()
			stamps := stampsIn(g, src, res)
			for calc, sampleOf := range map[channel.Key]func(float32) float32{
				src.sum:    func(v float32) float32 { return v - 1 },
				src.double: func(v float32) float32 { return v / 2 },
				src.chain:  func(v float32) float32 { return v - 2 },
			} {
				for _, s := range res.Frame.Get(calc).Series {
					for i, v := range s.Unmarshal[float32]() {
						g.Expect(stamps).To(HaveKeyWithValue(
							at(s, i),
							telem.TimeStamp(sampleOf(v)+1)*telem.SecondTS,
						))
					}
				}
			}
		}

		// receive takes responses until each of calcs has count samples and the stream
		// is then quiet.
		receive := func(
			outlet confluence.Outlet[streamer.Response],
			count int,
			calcs ...channel.Key,
		) []streamer.Response {
			GinkgoHelper()
			var got []streamer.Response
			samples := make(map[channel.Key]int, len(calcs))
			take := func(g Gomega) {
				var res streamer.Response
				g.Expect(outlet.Outlet()).To(Receive(&res))
				got = append(got, res)
				for _, calc := range calcs {
					samples[calc] += int(res.Frame.Get(calc).Len())
				}
			}
			Eventually(func(g Gomega) {
				take(g)
				for _, calc := range calcs {
					g.Expect(samples[calc]).To(Equal(count))
				}
			}).WithTimeout(5 * time.Second).
				WithPolling(time.Millisecond).
				Should(Succeed())
			for {
				select {
				case res, ok := <-outlet.Outlet():
					Expect(ok).To(BeTrue(), "the streamer closed its outlet")
					got = append(got, res)
				case <-time.After(200 * time.Millisecond):
					return got
				}
			}
		}

		isCalc := func(src source, key channel.Key) bool {
			return key == src.sum || key == src.double || key == src.chain
		}
		calcsOf := func(src source, keys channel.Keys) channel.Keys {
			return lo.Filter(keys, func(key channel.Key, _ int) bool {
				return isCalc(src, key)
			})
		}

		const slow, fast = telem.Rate(20), telem.Rate(1000)
		withOne := func(src source) channel.Keys {
			return channel.Keys{src.sum}
		}
		withInput := func(src source) channel.Keys {
			return channel.Keys{src.input, src.sum}
		}
		withTwo := func(src source) channel.Keys {
			return channel.Keys{src.sum, src.double}
		}

		withChain := func(src source) channel.Keys {
			return channel.Keys{src.sum, src.chain}
		}

		DescribeTable(
			"Should time each sample of a calculation once",
			func(
				ctx SpecContext,
				keys func(source) channel.Keys,
				rate telem.Rate,
				factor uint32,
			) {
				src := openSource(ctx)
				cfg := streamer.Config{
					Keys:             keys(src),
					ThrottleRate:     rate,
					DownsampleFactor: factor,
				}
				_, outlet := open(ctx, cfg)
				written := write(src, 0, 50, factor)
				times := make(map[channel.Key][]telem.TimeStamp, len(cfg.Keys))
				for _, res := range receive(
					outlet, len(written), calcsOf(src, cfg.Keys)...,
				) {
					expectTimed(Default, src, res)
					for _, key := range cfg.Keys {
						times[key] = append(times[key], timesOf(src, res, key)...)
					}
				}
				for _, key := range cfg.Keys {
					Expect(times).To(HaveKeyWithValue(key, written))
				}
			},
			Entry("a calculation, no throttle", withOne, telem.Rate(0), uint32(1)),
			Entry("a calculation, slow throttle", withOne, slow, uint32(1)),
			Entry("a calculation, fast throttle", withOne, fast, uint32(1)),
			Entry("a calculation, downsampled", withOne, slow, uint32(2)),
			Entry("its input too, no throttle", withInput, telem.Rate(0), uint32(1)),
			Entry("its input too, slow throttle", withInput, slow, uint32(1)),
			Entry("its input too, fast throttle", withInput, fast, uint32(1)),
			Entry("its input too, downsampled", withInput, slow, uint32(2)),
			Entry("two calculations, no throttle", withTwo, telem.Rate(0), uint32(1)),
			Entry("two calculations, slow throttle", withTwo, slow, uint32(1)),
			Entry("two calculations, fast throttle", withTwo, fast, uint32(1)),
			Entry(
				"a calculation of one, no throttle",
				withChain,
				telem.Rate(0),
				uint32(1),
			),
			Entry("a calculation of one, slow throttle", withChain, slow, uint32(1)),
			Entry("a calculation of one, fast throttle", withChain, fast, uint32(1)),
		)

		It("Should send a calculation after the samples of its input", func(
			ctx SpecContext,
		) {
			src := openSource(ctx)
			_, outlet := open(ctx, streamer.Config{
				Keys:         withInput(src),
				ThrottleRate: slow,
			})
			written := write(src, 0, 50, 1)
			var input, calculated int
			for _, res := range receive(outlet, len(written), src.sum) {
				input += int(res.Frame.Get(src.input).Len())
				calculated += int(res.Frame.Get(src.sum).Len())
				Expect(calculated).To(BeNumerically("<=", input))
			}
			Expect(input).To(Equal(len(written)))
		})

		It("Should time each sample once after a key update to the calculation", func(
			ctx SpecContext,
		) {
			src := openSource(ctx)
			inlet, outlet := open(ctx, streamer.Config{
				Keys:         channel.Keys{src.input},
				ThrottleRate: slow,
			})
			written := write(src, 0, 50, 1)
			inlet.Inlet() <- streamer.Config{
				Keys:         channel.Keys{src.sum},
				AckRequested: true,
			}
			var stamps []telem.TimeStamp
			Eventually(func(g Gomega) {
				var res streamer.Response
				g.Expect(outlet.Outlet()).To(Receive(&res))
				stamps = append(stamps, timesOf(src, res, src.input)...)
				g.Expect(res.Ack).To(BeTrue())
			}).WithTimeout(5 * time.Second).
				WithPolling(time.Millisecond).
				Should(Succeed())
			added := write(src, 200, 50, 1)
			for _, res := range receive(outlet, len(added), src.sum) {
				expectTimed(Default, src, res)
				stamps = append(stamps, timesOf(src, res, src.sum)...)
			}
			Expect(stamps).To(Equal(append(written, added...)))
		})

		It("Should send a calculation before the ack of its removal", func(
			ctx SpecContext,
		) {
			src := openSource(ctx)
			inlet, outlet := open(ctx, streamer.Config{
				Keys: channel.Keys{src.sum},
				// Slow enough that the ack, and not the period, sends the samples.
				ThrottleRate: telem.Rate(1),
			})
			// The relay hands each frame to its streamers in the order that they
			// opened, so the probe gets each one last.
			_, probe := open(ctx, streamer.Config{Keys: channel.Keys{src.sum}})
			written := write(src, 0, 5, 1)
			receive(probe, len(written), src.sum)
			inlet.Inlet() <- streamer.Config{
				Keys:         channel.Keys{src.input},
				AckRequested: true,
			}
			var stamps []telem.TimeStamp
			var responses, samples int
			for acked := false; !acked; {
				var res streamer.Response
				Eventually(outlet.Outlet(), 5*time.Second).Should(Receive(&res))
				if acked = res.Ack; acked {
					Expect(res.Applied).To(Equal(1))
					continue
				}
				Expect(res.Applied).To(Equal(0))
				expectTimed(Default, src, res)
				if n := int(res.Frame.Get(src.sum).Len()); n > 0 {
					responses++
					samples += n
				}
				stamps = append(stamps, timesOf(src, res, src.sum)...)
			}
			Expect(samples).To(Equal(len(written)))
			// The throttle joins the five frames of the calculation.
			Expect(responses).To(BeNumerically("<", 5))
			Expect(stamps).To(Equal(written))
			added := write(src, len(written), 5, 1)
			after := make([]telem.TimeStamp, 0, len(added))
			for _, res := range receive(outlet, len(added), src.input) {
				Expect(res.Frame.Get(src.sum).Series).To(BeEmpty())
				after = append(after, timesOf(src, res, src.input)...)
			}
			Expect(after).To(Equal(added))
		})
	})

	Describe("Throttling", func() {
		It("Should accumulate and throttle frames", func(ctx SpecContext) {
			ch := &channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Create(ctx, node.DB, channelSvc, ch)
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
			Create(ctx, node.DB, channelSvc, ch)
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
			Create(ctx, node.DB, channelSvc, ch)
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
			Create(ctx, node.DB, channelSvc, ch)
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
