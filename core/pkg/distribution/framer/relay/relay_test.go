// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package relay_test

import (
	"context"
	"fmt"
	"io"
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	alamostestutil "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap/zapcore"
)

type scenario struct {
	dist     testutil.Node
	close    io.Closer
	name     string
	channels []channel.Channel
}

func (s scenario) Close() error { return s.close.Close() }

var _ = Describe("Relay", func() {
	Describe("Happy Path", Ordered, func() {
		scenarios := []func(context.Context) scenario{
			storageScenario,
			freeScenario,
		}
		for i, sF := range scenarios {
			var s scenario
			BeforeAll(func(ctx SpecContext) {
				ShouldNotLeakGoroutines()
				s = DeferClose(sF(ctx))
			})
			Specify(fmt.Sprintf("Scenario: %v - Happy Path", i), func(ctx SpecContext) {
				keys := testutil.ChannelKeys(s.channels)
				reader := MustSucceed(s.dist.Framer.NewStreamer(relay.StreamerConfig{
					Keys:        keys,
					SendOpenAck: new(true),
				}))
				sCtx, cancel := signal.Isolated()
				streamerReq, readerRes := confluencetestutil.Attach(reader, 10)
				reader.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				DeferCleanup(func() {
					streamerReq.Close()
					// A streamer parked on the open ack never reads its request inlet,
					// so the drain below only returns once the context is cancelled.
					cancel()
					confluence.Drain(readerRes)
				})
				var ack relay.Response
				Eventually(readerRes.Outlet()).Should(Receive(&ack))
				Expect(ack.Frame.Empty()).To(BeTrue())
				w := MustOpen(s.dist.Framer.OpenWriter(ctx, writer.Config{
					Keys:           keys,
					Start:          10 * telem.SecondTS,
					ControlSubject: testSubject,
				}))
				// The writer takes ownership of the frame it is handed and mutates it
				// asynchronously, so the expected values live in a frame the writer
				// never sees.
				newWriteFrame := func() frame.Frame {
					return frame.NewMulti(
						keys,
						[]telem.Series{
							telem.NewSeriesV[int64](1, 2, 3),
							telem.NewSeriesV[int64](3, 4, 5),
							telem.NewSeriesV[int64](5, 6, 7),
						},
					)
				}
				writeF := newWriteFrame()
				Expect(w.Write(newWriteFrame())).To(BeTrue())
				var res relay.Response
				Eventually(readerRes.Outlet()).Should(Receive(&res))
				resKeys := res.Frame.KeysSlice()
				Expect(set.New(resKeys...)).To(HaveLen(len(keys)))
				got := make(map[channel.Key]telem.Series, len(keys))
				for i, k := range resKeys {
					got[k] = SeriesAt(res.Frame, i)
				}
				for i, k := range keys {
					series, ws := got[k], SeriesAt(writeF, i)
					Expect(series.Data).To(Equal(ws.Data))
					Expect(series.DataType).To(Equal(ws.DataType))
					if !s.channels[i].Key().Free() {
						Expect(series.Alignment).
							To(BeNumerically(">", telem.Alignment(0)))
					}
				}
			})
		}
	})
	Describe("Run", func() {
		flow := func(
			ctx context.Context,
			newStreamer func(relay.StreamerConfig) (relay.Streamer, error),
			keys channel.Keys,
		) (signal.Context, confluence.Outlet[relay.Response]) {
			GinkgoHelper()
			reader := MustSucceed(newStreamer(relay.StreamerConfig{
				Keys:        keys,
				SendOpenAck: new(true),
			}))
			sCtx, cancel := signal.WithCancel(ctx)
			req, res := confluencetestutil.Attach(reader, 10)
			reader.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			DeferCleanup(func() {
				req.Close()
				cancel()
				confluence.Drain(res)
			})
			return sCtx, res
		}

		It("Should fail the streamers when Run returns", func(ctx SpecContext) {
			n := testutil.OpenNode(GinkgoT().Context())
			stored := MustSucceed(n.CreateChannels(ctx, []channel.Channel{{
				Name:     "run_stored",
				Virtual:  true,
				DataType: telem.Float32T,
			}}))[0]
			Expect(stored.Key().Free()).To(BeFalse())
			sCtx, res := flow(ctx, n.Framer.NewStreamer, channel.Keys{stored.Key()})
			Eventually(res.Outlet()).Should(Receive())
			Expect(n.Close()).To(Succeed())
			Expect(sCtx.Wait()).
				To(MatchError(ContainSubstring("relay dropped the streamer")))
		})

		freeKey := channel.NewKey(node.KeyFree, 1)
		relayFlow := func(
			ctx context.Context,
			r *relay.Relay,
		) (signal.Context, confluence.Outlet[relay.Response]) {
			GinkgoHelper()
			return flow(
				ctx,
				func(cfg relay.StreamerConfig) (relay.Streamer, error) {
					return r.NewStreamer(cfg)
				},
				channel.Keys{freeKey},
			)
		}
		freeWrite := func(v int64) relay.Response {
			return relay.Response{Frame: frame.NewUnary(freeKey, telem.NewSeriesV(v))}
		}

		// runStreamer runs a streamer of the free channel until its open ack. It
		// returns the channel with the error of the run.
		runStreamer := func(ctx context.Context, r *relay.Relay) (
			confluence.Inlet[relay.Request],
			confluence.Outlet[relay.Response],
			<-chan error,
		) {
			GinkgoHelper()
			s := MustSucceed(r.NewStreamer(relay.StreamerConfig{
				Keys:        channel.Keys{freeKey},
				SendOpenAck: new(true),
			}))
			runner, ok := s.(confluence.Runner)
			Expect(ok).To(BeTrue())
			requests, responses := confluencetestutil.Attach(s, 10)
			ended := make(chan error, 1)
			go func() { ended <- runner.Run(ctx) }()
			Eventually(responses.Outlet()).Should(Receive())
			return requests, responses, ended
		}

		It("Should run a streamer until its input closes", func(ctx SpecContext) {
			writes := confluence.NewStream[relay.Response](1)
			r := openRelay(relay.Config{Writes: writes})
			StartRun(r.Run)
			requests, responses, ended := runStreamer(ctx, r)
			writes.Inlet() <- freeWrite(7)
			var res relay.Response
			Eventually(responses.Outlet()).Should(Receive(&res))
			Expect(SeriesAt(res.Frame, 0)).To(MatchSeriesDataV[int64](7))
			requests.Close()
			Eventually(ended).Should(Receive(BeNil()))
			Expect(responses.Outlet()).To(BeClosed())
		})

		It("Should run a streamer until its context ends", func(ctx SpecContext) {
			r := openRelay(relay.Config{
				Writes: confluence.NewStream[relay.Response](1),
			})
			StartRun(r.Run)
			canceled, cancel := context.WithCancel(ctx)
			defer cancel()
			_, responses, ended := runStreamer(canceled, r)
			cancel()
			Eventually(ended).Should(Receive(MatchError(context.Canceled)))
			Expect(responses.Outlet()).To(BeClosed())
		})

		It("Should fail a second Run", func(ctx SpecContext) {
			r := openRelay(relay.Config{
				Writes: confluence.NewStream[relay.Response](1),
			})
			StartRun(r.Run)
			Expect(r.Run(ctx)).To(MatchError(ContainSubstring("run called twice")))
		})

		It("Should fail a Run after Close", func(ctx SpecContext) {
			r := openRelay(relay.Config{
				Writes: confluence.NewStream[relay.Response](1),
			})
			Expect(r.Close()).To(Succeed())
			Expect(
				r.Run(ctx),
			).To(MatchError(ContainSubstring("run called after close")))
		})

		It("Should close Stopped when Run returns", func() {
			r := openRelay(relay.Config{
				Writes: confluence.NewStream[relay.Response](1),
			})
			stop := StartRun(r.Run)
			Expect(r.Stopped()).ToNot(BeClosed())
			stop()
			Expect(r.Stopped()).To(BeClosed())
			Expect(r.Close()).To(Succeed())
		})

		It("Should close Stopped at a Close with no Run", func() {
			r := openRelay(relay.Config{
				Writes: confluence.NewStream[relay.Response](1),
			})
			Expect(r.Stopped()).ToNot(BeClosed())
			Expect(r.Close()).To(Succeed())
			Expect(r.Stopped()).To(BeClosed())
		})

		It("Should close after Run returns", func() {
			r := openRelay(relay.Config{
				Writes: confluence.NewStream[relay.Response](1),
			})
			StartRun(r.Run)()
			Expect(r.Close()).To(Succeed())
		})

		It("Should fail a Close while Run runs", func() {
			r := openRelay(relay.Config{
				Writes: confluence.NewStream[relay.Response](1),
			})
			StartRun(r.Run)
			Expect(r.Close()).
				To(MatchError(ContainSubstring("close called while Run runs")))
		})

		It("Should fail a streamer waiting for Run when the relay closes", func(
			ctx SpecContext,
		) {
			r := openRelay(relay.Config{
				Writes: confluence.NewStream[relay.Response](1),
			})
			sCtx, _ := relayFlow(ctx, r)
			Expect(r.Close()).To(Succeed())
			Expect(sCtx.Wait()).To(MatchError(ContainSubstring("relay stopped")))
		})

		It("Should fail a streamer that starts after Run returns", func(
			ctx SpecContext,
		) {
			r := openRelay(relay.Config{
				Writes: confluence.NewStream[relay.Response](1),
			})
			StartRun(r.Run)()
			sCtx, _ := relayFlow(ctx, r)
			Expect(sCtx.Wait()).To(MatchError(ContainSubstring("relay stopped")))
		})

		It("Should end each streamer that connects as Run returns", func(
			ctx SpecContext,
		) {
			for round := range 150 {
				r := openRelay(relay.Config{
					Writes: confluence.NewStream[relay.Response](1),
				})
				runCtx, end := context.WithCancel(ctx)
				defer end()
				stop := StartRun(func(context.Context) error { return r.Run(runCtx) })
				streamers := make([]signal.Context, 96)
				for i := range streamers {
					reader := MustSucceed(r.NewStreamer(relay.StreamerConfig{}))
					confluencetestutil.Attach(reader, 1)
					sCtx, cancel := signal.WithCancel(ctx)
					defer cancel()
					streamers[i] = sCtx
					if i == round%len(streamers) {
						end()
					}
					reader.Flow(sCtx)
				}
				stop()
				for _, sCtx := range streamers {
					Expect(sCtx.Wait()).To(MatchError(ContainSubstring("relay")))
				}
			}
		}, SpecTimeout(20*time.Second))

		It("Should stop a streamer whose context ends before Run starts", func(
			ctx SpecContext,
		) {
			r := openRelay(relay.Config{
				Writes: confluence.NewStream[relay.Response](1),
			})
			streamerCtx, cancel := context.WithCancel(ctx)
			sCtx, _ := relayFlow(streamerCtx, r)
			cancel()
			Expect(sCtx.Wait()).To(MatchError(context.Canceled))
		})

		It("Should start a streamer opened before Run once Run starts", func(
			ctx SpecContext,
		) {
			freeWrites := confluence.NewStream[relay.Response](1)
			r := openRelay(relay.Config{Writes: freeWrites})
			_, res := relayFlow(ctx, r)
			Consistently(res.Outlet(), 50*time.Millisecond).ShouldNot(Receive())
			StartRun(r.Run)
			Eventually(res.Outlet()).Should(Receive())
			freeWrites.Inlet() <- freeWrite(7)
			var got relay.Response
			Eventually(res.Outlet()).Should(Receive(&got))
			Expect(got.Frame.Get(freeKey).Series[0].Data).
				To(Equal(telem.NewSeriesV[int64](7).Data))
		})

		It("Should return when its context ends while writes wait", func(
			ctx SpecContext,
		) {
			for range 20 {
				freeWrites := confluence.NewStream[relay.Response](100)
				r := openRelay(relay.Config{Writes: freeWrites})
				stop := StartRun(r.Run)
				_, res := relayFlow(ctx, r)
				Eventually(res.Outlet()).Should(Receive())
				for v := range int64(100) {
					freeWrites.Inlet() <- freeWrite(v)
				}
				stop()
			}
		})
	})

	Describe("Changes between frames", func() {
		var (
			first  = channel.NewKey(node.KeyFree, 1)
			second = channel.NewKey(node.KeyFree, 2)
			third  = channel.NewKey(node.KeyFree, 3)
		)
		open := func(r *relay.Relay, key channel.Key) (
			confluence.Inlet[relay.Request],
			confluence.Outlet[relay.Response],
			signal.Context,
		) {
			GinkgoHelper()
			s := MustSucceed(r.NewStreamer(relay.StreamerConfig{
				Keys:        channel.Keys{key},
				SendOpenAck: new(true),
			}))
			sCtx, cancel := signal.Isolated()
			req, res := confluencetestutil.Attach(s, 10)
			s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			DeferCleanup(func() {
				req.Close()
				cancel()
				confluence.Drain(res)
			})
			Eventually(res.Outlet()).Should(Receive())
			return req, res, sCtx
		}
		write := func(writes *confluence.Stream[relay.Response], key channel.Key) {
			writes.Inlet() <- relay.Response{
				Frame: frame.NewUnary(key, telem.NewSeriesV[int64](1)),
			}
		}
		expect := func(res confluence.Outlet[relay.Response], key channel.Key) {
			GinkgoHelper()
			var got relay.Response
			Eventually(res.Outlet()).Should(Receive(&got))
			Expect(got.Frame.KeysSlice()).To(Equal([]channel.Key{key}))
		}

		It("Should send the channels of a streamer that opens or changes its keys "+
			"after other frames", func() {
			writes := confluence.NewStream[relay.Response](1)
			r := openRelay(relay.Config{Writes: writes})
			StartRun(r.Run)
			req, early, _ := open(r, first)
			write(writes, first)
			expect(early, first)
			_, late, _ := open(r, second)
			write(writes, second)
			expect(late, second)
			req.Inlet() <- relay.Request{Keys: channel.Keys{third}, AckRequested: true}
			Eventually(early.Outlet()).Should(Receive(HaveField("Ack", BeTrue())))
			write(writes, third)
			expect(early, third)
		})

		It("Should buffer no frames for a streamer that ended", func() {
			ins, logs := alamostestutil.ObservedInstrumentation(zapcore.WarnLevel)
			writes := confluence.NewStream[relay.Response](1)
			r := openRelay(relay.Config{
				Instrumentation:    ins,
				Writes:             writes,
				StreamerBufferSize: 1,
			})
			StartRun(r.Run)
			req, ended, sCtx := open(r, first)
			_, live, _ := open(r, first)
			req.Close()
			Expect(sCtx.Wait()).To(Succeed())
			Eventually(ended.Outlet()).Should(BeClosed())
			for range 3 {
				write(writes, first)
				expect(live, first)
			}
			Expect(logs.FilterMessageSnippet("dropping frames").Len()).To(BeZero())
		})

		It("Should drop the streamers at a panic, and then go on", func() {
			writes := confluence.NewStream[relay.Response](1)
			r := openRelay(relay.Config{
				Writes:          writes,
				RestartInterval: telem.Millisecond,
			})
			StartRun(r.Run)
			_, _, sCtx := open(r, first)
			// The relay panics in the middle of the frame, since a series with no data
			// type has no length.
			writes.Inlet() <- relay.Response{Frame: frame.NewUnary(
				first,
				telem.Series{Data: []byte{1}, Clock: uint32(first)},
			)}
			Expect(sCtx.Wait()).
				To(MatchError(ContainSubstring("relay dropped the streamer")))
			_, res, _ := open(r, first)
			write(writes, first)
			expect(res, first)
		})
	})

	Describe("Time Range Stamping", func() {
		It(
			"Should deliver series stamped with the time range of their stamps",
			func(ctx SpecContext) {
				node := testutil.NewNode(ctx)
				data := MustSucceed(node.CreateChannels(ctx, []channel.Channel{{
					Name:     "stamp_data",
					DataType: telem.Float32T,
				}}))[0].Key()
				keys := channel.Keys{data}

				reader := MustSucceed(node.Framer.NewStreamer(relay.StreamerConfig{
					Keys:        keys,
					SendOpenAck: new(true),
				}))
				sCtx, cancel := signal.Isolated()
				defer cancel()
				streamerReq, readerRes := confluencetestutil.Attach(reader, 10)
				reader.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				var ack relay.Response
				Eventually(readerRes.Outlet()).Should(Receive(&ack))
				Expect(ack.Frame.Empty()).To(BeTrue())

				w := MustSucceed(node.Framer.OpenWriter(ctx, writer.Config{
					Keys:           keys,
					Start:          10 * telem.SecondTS,
					ControlSubject: testSubject,
				}))
				Expect(w.Write(frame.NewMulti(
					channel.Keys{w.Clocks()[data], data},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(10, 11, 12),
						telem.NewSeriesV[float32](1, 2, 3),
					},
				))).To(BeTrue())
				var res relay.Response
				Eventually(readerRes.Outlet()).Should(Receive(&res))
				Expect(res.Frame.Count()).To(Equal(2))
				expected := (10 * telem.SecondTS).Range(12*telem.SecondTS + 1)
				for i := range res.Frame.Count() {
					Expect(SeriesAt(res.Frame, i).TimeRange).To(Equal(expected))
				}
				Expect(w.Close()).To(Succeed())
				streamerReq.Close()
				confluence.Drain(readerRes)
			},
		)
	})
	Describe("Slow streamers", func() {
		It("Should not delay other streamers", func(ctx SpecContext) {
			node := testutil.NewNode(ctx)
			channels := MustSucceed(node.CreateChannels(ctx, newChannelSet()))
			keys := testutil.ChannelKeys(channels)
			openStreamer := func() confluence.Outlet[relay.Response] {
				GinkgoHelper()
				reader := MustSucceed(node.Framer.NewStreamer(relay.StreamerConfig{
					Keys:        keys,
					SendOpenAck: new(true),
				}))
				sCtx, cancel := signal.Isolated()
				req, res := confluencetestutil.Attach(reader, 1)
				reader.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				DeferCleanup(func() {
					req.Close()
					cancel()
					confluence.Drain(res)
				})
				Eventually(res.Outlet()).Should(Receive())
				return res
			}
			live := openStreamer()
			w := MustOpen(node.Framer.OpenWriter(ctx, writer.Config{
				Keys:           keys,
				Start:          10 * telem.SecondTS,
				ControlSubject: testSubject,
			}))
			openStreamer()
			// The frames fill the stalled streamer's buffer three times over.
			const batchSize = 50
			batches := 3 * relay.DefaultConfig.StreamerBufferSize / batchSize
			for range batches {
				for range batchSize {
					Expect(w.Write(frame.NewMulti(
						keys,
						[]telem.Series{
							telem.NewSeriesV[int64](1),
							telem.NewSeriesV[int64](2),
							telem.NewSeriesV[int64](3),
						},
					))).To(BeTrue())
				}
				received := 0
				Eventually(func(g Gomega) {
					for ; received < batchSize; received++ {
						g.Expect(live.Outlet()).To(Receive())
					}
				}).
					WithTimeout(500 * time.Millisecond).
					WithPolling(time.Millisecond).
					Should(Succeed())
			}
		})

		It(
			"Should not drop frames for a stalled streamer under unrelated traffic",
			func(ctx SpecContext) {
				node := testutil.NewNode(ctx)
				channels := MustSucceed(node.CreateChannels(ctx, newChannelSet()))
				keys := testutil.ChannelKeys(channels)
				quietKey, busyKeys := keys[0], keys[1:]
				busyFrames := 3 * relay.DefaultConfig.StreamerBufferSize
				openStreamer := func(
					keys channel.Keys,
					buffer int,
				) confluence.Outlet[relay.Response] {
					GinkgoHelper()
					reader := MustSucceed(node.Framer.NewStreamer(relay.StreamerConfig{
						Keys:        keys,
						SendOpenAck: new(true),
					}))
					sCtx, cancel := signal.Isolated()
					req, res := confluencetestutil.Attach(reader, buffer)
					reader.Flow(sCtx, confluence.CloseOutputInletsOnExit())
					DeferCleanup(func() {
						req.Close()
						cancel()
						confluence.Drain(res)
					})
					Eventually(res.Outlet()).Should(Receive())
					return res
				}
				quiet := openStreamer(channel.Keys{quietKey}, 1)
				busy := openStreamer(busyKeys, 1)
				w := MustOpen(node.Framer.OpenWriter(ctx, writer.Config{
					Keys:           keys,
					Start:          10 * telem.SecondTS,
					ControlSubject: testSubject,
				}))
				writeQuiet := func(v int64) {
					GinkgoHelper()
					Expect(w.Write(frame.NewUnary(
						quietKey,
						telem.NewSeriesV(v),
					))).To(BeTrue())
				}
				writeBusy := func(n int) {
					GinkgoHelper()
					for range n {
						Expect(w.Write(frame.NewMulti(
							busyKeys,
							[]telem.Series{
								telem.NewSeriesV[int64](1),
								telem.NewSeriesV[int64](2),
							},
						))).To(BeTrue())
					}
					for range n {
						Eventually(busy.Outlet()).Should(Receive())
					}
				}
				// Nobody reads the quiet streamer, so it stalls on the second frame.
				writeQuiet(1)
				writeQuiet(2)
				// The busy frames fill the stalled buffer three times over. Each batch
				// fits in the busy streamer's buffer, so the busy streamer drops none.
				const batchSize = 50
				for range busyFrames / batchSize {
					writeBusy(batchSize)
				}
				writeQuiet(3)
				// The relay handles frames in order, so this busy frame arrives only
				// after the relay handles the third quiet frame.
				writeBusy(1)
				for v := range int64(3) {
					var r relay.Response
					Eventually(quiet.Outlet()).Should(Receive(&r))
					Expect(r.Frame.Get(quietKey).Series[0].Data).
						To(Equal(telem.NewSeriesV(v + 1).Data))
				}
				Expect(w.Close()).To(Succeed())
			},
		)

		It(
			"Should warn once per drop episode, ending it when the buffer empties",
			func(ctx SpecContext) {
				ins, logs := alamostestutil.ObservedInstrumentation(zapcore.WarnLevel)
				writes := confluence.NewStream[relay.Response](10)
				r := openRelay(relay.Config{
					Instrumentation:    ins,
					Writes:             writes,
					StreamerBufferSize: 4,
				})
				StartRun(r.Run)
				key := channel.NewKey(node.KeyFree, 1)
				openStreamer := func(buffer int) confluence.Outlet[relay.Response] {
					GinkgoHelper()
					reader := MustSucceed(r.NewStreamer(relay.StreamerConfig{
						Keys:        channel.Keys{key},
						SendOpenAck: new(true),
					}))
					sCtx, cancel := signal.Isolated()
					req, res := confluencetestutil.Attach(reader, buffer)
					reader.Flow(sCtx, confluence.CloseOutputInletsOnExit())
					DeferCleanup(func() {
						req.Close()
						cancel()
						confluence.Drain(res)
					})
					Eventually(res.Outlet()).Should(Receive())
					return res
				}
				stalled := openStreamer(0)
				live := openStreamer(10)
				// The relay serves streamers in connection order, so a frame on live
				// means the relay is done with stalled.
				send := func(n int) {
					GinkgoHelper()
					for v := range int64(n) {
						writes.Inlet() <- relay.Response{
							Frame: frame.NewUnary(key, telem.NewSeriesV(v)),
						}
						Eventually(
							live.Outlet(),
						).WithPolling(time.Millisecond).
							Should(Receive())
					}
				}
				warnings := func() int {
					return logs.FilterMessageSnippet("dropping frames").Len()
				}
				// stalled holds at most one frame and buffers four.
				send(8)
				Expect(warnings()).To(Equal(1))
				// stalled takes the next buffered frame, so its buffer stays non-empty.
				Eventually(stalled.Outlet()).Should(Receive())
				send(4)
				Expect(warnings()).To(Equal(1))
				// Each failed attempt takes one frame, so this passes once stalled is
				// empty.
				Eventually(func(g Gomega) {
					g.Consistently(stalled.Outlet(), 200*time.Millisecond).
						ShouldNot(Receive())
				}).WithTimeout(5 * time.Second).Should(Succeed())
				send(6)
				Expect(warnings()).To(Equal(2))
			},
		)

		It(
			"Should send one missed marker per drop episode after the buffered frames",
			func(ctx SpecContext) {
				freeWrites := confluence.NewStream[relay.Response](10)
				r := openRelay(relay.Config{
					Writes:             freeWrites,
					StreamerBufferSize: 4,
				})
				StartRun(r.Run)
				key := channel.NewKey(node.KeyFree, 1)
				openStreamer := func(
					buffer int,
					missedRequested bool,
				) confluence.Outlet[relay.Response] {
					GinkgoHelper()
					reader := MustSucceed(r.NewStreamer(relay.StreamerConfig{
						Keys:            channel.Keys{key},
						SendOpenAck:     new(true),
						MissedRequested: new(missedRequested),
					}))
					sCtx, cancel := signal.Isolated()
					req, res := confluencetestutil.Attach(reader, buffer)
					reader.Flow(sCtx, confluence.CloseOutputInletsOnExit())
					DeferCleanup(func() {
						req.Close()
						cancel()
						confluence.Drain(res)
					})
					Eventually(res.Outlet()).Should(Receive())
					return res
				}
				stalled := openStreamer(0, true)
				unrequested := openStreamer(0, false)
				live := openStreamer(10, false)
				send := func(n int) {
					GinkgoHelper()
					for v := range int64(n) {
						freeWrites.Inlet() <- relay.Response{
							Frame: frame.NewUnary(key, telem.NewSeriesV(v)),
						}
						Eventually(
							live.Outlet(),
						).WithPolling(time.Millisecond).
							Should(Receive())
					}
				}
				// drain reads the outlet until it stays empty. It returns the frames
				// read and the number of frames read before each marker.
				drain := func(
					out confluence.Outlet[relay.Response],
				) (frames int, markers []int) {
					GinkgoHelper()
					for {
						var res relay.Response
						select {
						case res = <-out.Outlet():
						case <-time.After(200 * time.Millisecond):
							return frames, markers
						}
						if res.Missed {
							Expect(res.Frame.Empty()).To(BeTrue())
							markers = append(markers, frames)
						} else {
							frames++
						}
					}
				}
				// A stalled streamer holds one frame and buffers four, so it drops
				// three.
				send(8)
				frames, markers := drain(stalled)
				Expect(frames).To(Equal(5))
				Expect(markers).To(Equal([]int{5}))
				frames, markers = drain(unrequested)
				Expect(frames).To(Equal(5))
				Expect(markers).To(BeEmpty())
				send(2)
				frames, markers = drain(stalled)
				Expect(frames).To(Equal(2))
				Expect(markers).To(BeEmpty())
				drain(unrequested)
				send(8)
				_, markers = drain(stalled)
				Expect(markers).To(Equal([]int{5}))
				// Reading two frames between two runs of drops puts frames between the
				// runs, so each run gets its own marker. The streamer can take its next
				// frame from the buffer during the second run, which splits that run in
				// two, so the runs get two or three markers at distinct positions.
				for range 10 {
					send(8)
					for range 2 {
						Eventually(stalled.Outlet()).Should(Receive())
					}
					send(8)
					frames, markers = drain(stalled)
					Expect(markers).To(Or(HaveLen(2), HaveLen(3)))
					Expect(markers[0]).To(Equal(3))
					Expect(markers[len(markers)-1]).To(Equal(frames))
					for i := 1; i < len(markers); i++ {
						Expect(markers[i]).To(BeNumerically(">", markers[i-1]))
					}
				}
				// The relay gets two frames for each frame the test reads, so the
				// buffer never empties while the drops go on. The marker must still
				// come right after the frames buffered before the first drop.
				send(8)
				frames = 0
				for {
					var res relay.Response
					Eventually(stalled.Outlet()).Should(Receive(&res))
					if res.Missed {
						break
					}
					frames++
					Expect(frames).To(BeNumerically("<", 30))
					send(2)
				}
				Expect(frames).To(Equal(5))
			},
		)

		It(
			"Should send the time range of each channel's dropped samples",
			func(ctx SpecContext) {
				freeWrites := confluence.NewStream[relay.Response](10)
				r := openRelay(relay.Config{
					Writes:             freeWrites,
					StreamerBufferSize: 4,
				})
				StartRun(r.Run)
				var (
					ranged   = channel.NewKey(node.KeyFree, 1)
					unranged = channel.NewKey(node.KeyFree, 2)
					other    = channel.NewKey(node.KeyFree, 3)
				)
				open := func(
					keys channel.Keys,
					buffer int,
				) confluence.Outlet[relay.Response] {
					GinkgoHelper()
					reader := MustSucceed(r.NewStreamer(relay.StreamerConfig{
						Keys:            keys,
						SendOpenAck:     new(true),
						MissedRequested: new(true),
					}))
					sCtx, cancel := signal.Isolated()
					req, res := confluencetestutil.Attach(reader, buffer)
					reader.Flow(sCtx, confluence.CloseOutputInletsOnExit())
					DeferCleanup(func() {
						req.Close()
						cancel()
						confluence.Drain(res)
					})
					Eventually(res.Outlet()).Should(Receive())
					return res
				}
				stalled := open(channel.Keys{ranged, unranged}, 0)
				// live keeps other in the frames of the relay, so stalled drops it too.
				live := open(channel.Keys{ranged, other}, 10)
				series := func(start int64, hasRange bool) telem.Series {
					s := telem.NewSeriesV(start)
					if hasRange {
						s.TimeRange = telem.TimeStamp(start).SpanRange(10)
					}
					return s
				}
				// send writes frames whose samples span 10 ns from each start. The
				// unranged channel's sample at unrangedAt has no time range.
				send := func(starts []int64, unrangedAt int64) {
					GinkgoHelper()
					for _, start := range starts {
						fr := frame.NewMulti(
							channel.Keys{ranged, unranged, other},
							[]telem.Series{
								series(start, true),
								series(start, start != unrangedAt),
								series(start, true),
							},
						)
						freeWrites.Inlet() <- relay.Response{Frame: fr}
						Eventually(
							live.Outlet(),
						).WithPolling(time.Millisecond).
							Should(Receive())
					}
				}
				marker := func() relay.Response {
					GinkgoHelper()
					var res relay.Response
					Eventually(func(g Gomega) {
						g.Expect(stalled.Outlet()).To(Receive(&res))
						g.Expect(res.Missed).To(BeTrue())
					}).Should(Succeed())
					return res
				}
				// The streamer holds one frame and buffers four, so it drops the last
				// three.
				send([]int64{0, 10, 20, 30, 40, 50, 60, 70}, 60)
				Expect(marker().MissedRanges).To(Equal(
					map[channel.Key]telem.TimeRange{
						ranged:   {Start: 50, End: 80},
						unranged: {},
					},
				))
				send([]int64{100, 110, 120, 130, 140, 150, 160, 170}, -1)
				Expect(marker().MissedRanges).To(Equal(
					map[channel.Key]telem.TimeRange{
						ranged:   {Start: 150, End: 180},
						unranged: {Start: 150, End: 180},
					},
				))
			},
		)

		It(
			"Should never send a missed marker before a frame buffered before its drop",
			func(ctx SpecContext) {
				freeWrites := confluence.NewStream[relay.Response](1000)
				r := openRelay(relay.Config{
					Writes:             freeWrites,
					StreamerBufferSize: 1,
				})
				StartRun(r.Run)
				key := channel.NewKey(node.KeyFree, 1)
				reader := MustSucceed(r.NewStreamer(relay.StreamerConfig{
					Keys:            channel.Keys{key},
					SendOpenAck:     new(true),
					MissedRequested: new(true),
				}))
				sCtx, cancel := signal.Isolated()
				const count = 200000
				// A streamer that never waits on its outlet often empties its buffer
				// while the relay drops frames for it.
				req, res := confluencetestutil.Attach(reader, count+1)
				reader.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				DeferCleanup(func() {
					req.Close()
					cancel()
					confluence.Drain(res)
				})
				Eventually(res.Outlet()).Should(Receive())
				wCtx, wCancel := context.WithCancel(ctx)
				DeferCleanup(wCancel)
				go func() {
					for v := range int64(count) {
						s := telem.NewSeriesV(v)
						s.TimeRange = telem.TimeStamp(v).SpanRange(1)
						if signal.SendUnderContext(
							wCtx,
							freeWrites.Inlet(),
							relay.Response{Frame: frame.NewUnary(key, s)},
						) != nil {
							return
						}
					}
				}()
				// The frames have increasing times, so a frame after a marker must be
				// later than every sample the marker reports.
				var (
					missedEnd telem.TimeStamp
					markers   int
				)
				for {
					var got relay.Response
					Eventually(res.Outlet()).Should(Receive(&got))
					if got.Missed {
						markers++
						missedEnd = max(missedEnd, got.MissedRanges[key].End)
						if missedEnd == count {
							break
						}
						continue
					}
					start := SeriesAt(got.Frame, 0).TimeRange.Start
					Expect(start).To(BeNumerically(">=", missedEnd))
					if start == count-1 {
						break
					}
				}
				Expect(markers).To(BeNumerically(">", 0))
			},
		)

		It("Should send a pending missed marker before it fails when Run returns", func(
			ctx SpecContext,
		) {
			key := channel.NewKey(node.KeyFree, 1)
			open := func(
				r *relay.Relay,
				buffer int,
				missedRequested bool,
			) (signal.Context, confluence.Outlet[relay.Response]) {
				GinkgoHelper()
				reader := MustSucceed(r.NewStreamer(relay.StreamerConfig{
					Keys:            channel.Keys{key},
					SendOpenAck:     new(true),
					MissedRequested: new(missedRequested),
				}))
				sCtx, cancel := signal.Isolated()
				req, res := confluencetestutil.Attach(reader, buffer)
				reader.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				DeferCleanup(func() {
					req.Close()
					cancel()
					confluence.Drain(res)
				})
				Eventually(res.Outlet()).Should(Receive())
				return sCtx, res
			}
			collect := func(
				out confluence.Outlet[relay.Response],
			) <-chan []relay.Response {
				all := make(chan []relay.Response, 1)
				go func() {
					var received []relay.Response
					for res := range out.Outlet() {
						received = append(received, res)
					}
					all <- received
				}()
				return all
			}
			// Go picks at random between a pending missed signal and the closed
			// responses, so each run has a chance to drop the marker.
			for range 30 {
				freeWrites := confluence.NewStream[relay.Response](10)
				r := openRelay(relay.Config{
					Writes:             freeWrites,
					StreamerBufferSize: 1,
				})
				stop := StartRun(r.Run)
				_, live := open(r, 10, false)
				sCtx, stalled := open(r, 0, true)
				for v := range int64(5) {
					freeWrites.Inlet() <- relay.Response{
						Frame: frame.NewUnary(key, telem.NewSeriesV(v)),
					}
					Eventually(
						live.Outlet(),
					).WithPolling(time.Millisecond).
						Should(Receive())
				}
				stop()
				var received []relay.Response
				Eventually(collect(stalled)).Should(Receive(&received))
				Expect(received).To(ContainElement(HaveField("Missed", BeTrue())))
				Expect(sCtx.Wait()).
					To(MatchError(ContainSubstring("relay dropped the streamer")))
			}
		})

		It(
			"Should fail a stalled streamer that asked for missed markers when Run returns",
			func(ctx SpecContext) {
				freeWrites := confluence.NewStream[relay.Response](10)
				r := openRelay(relay.Config{
					Writes:             freeWrites,
					StreamerBufferSize: 4,
				})
				stop := StartRun(r.Run)
				key := channel.NewKey(node.KeyFree, 1)
				reader := MustSucceed(r.NewStreamer(relay.StreamerConfig{
					Keys:            channel.Keys{key},
					SendOpenAck:     new(true),
					MissedRequested: new(true),
				}))
				sCtx, cancel := signal.Isolated()
				req, res := confluencetestutil.Attach(reader, 0)
				reader.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				DeferCleanup(func() {
					req.Close()
					cancel()
					confluence.Drain(res)
				})
				Eventually(res.Outlet()).Should(Receive())
				for v := range int64(8) {
					freeWrites.Inlet() <- relay.Response{
						Frame: frame.NewUnary(key, telem.NewSeriesV(v)),
					}
				}
				stop()
				confluence.Drain(res)
				Expect(sCtx.Wait()).
					To(MatchError(ContainSubstring("relay dropped the streamer")))
			},
		)
	})
	Describe("ExcludeGroups", Ordered, func() {
		It(
			"Should filter out frames from a matching group on storage writes",
			func(ctx SpecContext) {
				channels := newChannelSet()
				node := testutil.NewNode(ctx)
				channels = MustSucceed(node.CreateChannels(ctx, channels))
				keys := testutil.ChannelKeys(channels)

				reader := MustSucceed(node.Framer.NewStreamer(relay.StreamerConfig{
					Keys:          keys,
					ExcludeGroups: []uint32{99},
					SendOpenAck:   new(true),
				}))
				sCtx, cancel := signal.Isolated()
				defer cancel()
				streamerReq, readerRes := confluencetestutil.Attach(reader, 10)
				reader.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				var ack relay.Response
				Eventually(readerRes.Outlet()).Should(Receive(&ack))
				Expect(ack.Frame.Empty()).To(BeTrue())

				w := MustSucceed(node.Framer.OpenWriter(ctx, writer.Config{
					Keys:  keys,
					Start: 10 * telem.SecondTS,
					ControlSubject: control.Subject{
						Name:  "grouped",
						Key:   "grouped",
						Group: 99,
					},
				}))
				Expect(w.Write(frame.NewMulti(
					keys,
					[]telem.Series{
						telem.NewSeriesV[int64](1, 2, 3),
						telem.NewSeriesV[int64](4, 5, 6),
						telem.NewSeriesV[int64](7, 8, 9),
					},
				))).To(BeTrue())
				Consistently(
					readerRes.Outlet(),
					100*time.Millisecond,
				).ShouldNot(Receive())

				Expect(w.Close()).To(Succeed())
				streamerReq.Close()
				confluence.Drain(readerRes)
			},
		)
		It("Should deliver frames from a non-matching group", func(ctx SpecContext) {
			channels := newChannelSet()
			node := testutil.NewNode(ctx)
			channels = MustSucceed(node.CreateChannels(ctx, channels))
			keys := testutil.ChannelKeys(channels)

			reader := MustSucceed(node.Framer.NewStreamer(relay.StreamerConfig{
				Keys:          keys,
				ExcludeGroups: []uint32{99},
				SendOpenAck:   new(true),
			}))
			sCtx, cancel := signal.Isolated()
			defer cancel()
			streamerReq, readerRes := confluencetestutil.Attach(reader, 10)
			reader.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			var ack relay.Response
			Eventually(readerRes.Outlet()).Should(Receive(&ack))
			Expect(ack.Frame.Empty()).To(BeTrue())

			w := MustSucceed(node.Framer.OpenWriter(ctx, writer.Config{
				Keys:  keys,
				Start: 10 * telem.SecondTS,
				ControlSubject: control.Subject{
					Name:  "other",
					Key:   "other",
					Group: 200,
				},
			}))
			Expect(w.Write(frame.NewMulti(
				keys,
				[]telem.Series{
					telem.NewSeriesV[int64](1, 2, 3),
					telem.NewSeriesV[int64](4, 5, 6),
					telem.NewSeriesV[int64](7, 8, 9),
				},
			))).To(BeTrue())
			var res relay.Response
			Eventually(readerRes.Outlet()).Should(Receive(&res))
			Expect(res.Frame.Count()).To(Equal(3))
			Expect(res.Group).To(Equal(uint32(200)))

			Expect(w.Close()).To(Succeed())
			streamerReq.Close()
			confluence.Drain(readerRes)
		})
		It(
			"Should deliver frames with no group even when ExcludeGroups is set",
			func(ctx SpecContext) {
				channels := newChannelSet()
				node := testutil.NewNode(ctx)
				channels = MustSucceed(node.CreateChannels(ctx, channels))
				keys := testutil.ChannelKeys(channels)

				reader := MustSucceed(node.Framer.NewStreamer(relay.StreamerConfig{
					Keys:          keys,
					ExcludeGroups: []uint32{99},
					SendOpenAck:   new(true),
				}))
				sCtx, cancel := signal.Isolated()
				defer cancel()
				streamerReq, readerRes := confluencetestutil.Attach(reader, 10)
				reader.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				var ack relay.Response
				Eventually(readerRes.Outlet()).Should(Receive(&ack))
				Expect(ack.Frame.Empty()).To(BeTrue())

				w := MustSucceed(node.Framer.OpenWriter(ctx, writer.Config{
					Keys:           keys,
					Start:          10 * telem.SecondTS,
					ControlSubject: testSubject,
				}))
				Expect(w.Write(frame.NewMulti(
					keys,
					[]telem.Series{
						telem.NewSeriesV[int64](1, 2, 3),
						telem.NewSeriesV[int64](4, 5, 6),
						telem.NewSeriesV[int64](7, 8, 9),
					},
				))).To(BeTrue())
				var res relay.Response
				Eventually(readerRes.Outlet()).Should(Receive(&res))
				Expect(res.Frame.Count()).To(Equal(3))

				Expect(w.Close()).To(Succeed())
				streamerReq.Close()
				confluence.Drain(readerRes)
			},
		)
		It(
			"Should filter out free channel frames from a matching group",
			func(ctx SpecContext) {
				channels := newChannelSet()
				svc := testutil.NewNode(ctx)
				for i, ch := range channels {
					ch.RawKey = channel.FreeKey
					ch.Virtual = true
					channels[i] = ch
				}
				channels = MustSucceed(svc.CreateChannels(ctx, channels))
				keys := testutil.ChannelKeys(channels)

				reader := MustSucceed(svc.Framer.NewStreamer(relay.StreamerConfig{
					Keys:          keys,
					ExcludeGroups: []uint32{55},
					SendOpenAck:   new(true),
				}))
				sCtx, cancel := signal.Isolated()
				defer cancel()
				streamerReq, readerRes := confluencetestutil.Attach(reader, 10)
				reader.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				var ack relay.Response
				Eventually(readerRes.Outlet()).Should(Receive(&ack))
				Expect(ack.Frame.Empty()).To(BeTrue())

				w := MustSucceed(svc.Framer.OpenWriter(ctx, writer.Config{
					Keys:  keys,
					Start: 10 * telem.SecondTS,
					ControlSubject: control.Subject{
						Name:  "free-grouped",
						Key:   "free-grouped",
						Group: 55,
					},
				}))
				Expect(w.Write(frame.NewMulti(
					keys,
					[]telem.Series{
						telem.NewSeriesV[int64](1, 2, 3),
						telem.NewSeriesV[int64](4, 5, 6),
						telem.NewSeriesV[int64](7, 8, 9),
					},
				))).To(BeTrue())
				Consistently(
					readerRes.Outlet(),
					100*time.Millisecond,
				).ShouldNot(Receive())

				Expect(w.Close()).To(Succeed())
				streamerReq.Close()
				confluence.Drain(readerRes)
			},
		)
	})
	Describe("CommittedOnly", func() {
		DescribeTable("Should deliver only frames that a read finds",
			func(
				ctx SpecContext,
				committedOnly, autoCommit bool,
				mode writer.Mode,
				delivered bool,
			) {
				node := testutil.NewNode(ctx)
				keys := testutil.ChannelKeys(
					MustSucceed(node.CreateChannels(ctx, []channel.Channel{
						{Name: "stored", DataType: telem.Int64T},
					})),
				)
				reader := MustSucceed(node.Framer.NewStreamer(relay.StreamerConfig{
					Keys:          keys,
					CommittedOnly: &committedOnly,
					SendOpenAck:   new(true),
				}))
				sCtx, cancel := signal.Isolated()
				defer cancel()
				requests, responses := confluencetestutil.Attach(reader, 10)
				reader.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				Eventually(responses.Outlet()).Should(Receive())
				write := func(mode writer.Mode, autoCommit bool, value int64) {
					GinkgoHelper()
					w := MustSucceed(node.Framer.OpenWriter(ctx, writer.Config{
						Keys:             keys,
						Start:            telem.TimeStamp(value) * telem.SecondTS,
						ControlSubject:   testSubject,
						Mode:             mode,
						EnableAutoCommit: &autoCommit,
					}))
					Expect(w.Write(frame.NewMulti(
						channel.Keys{w.Clocks()[keys[0]], keys[0]},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(telem.TimeStamp(value)),
							telem.NewSeriesV(value),
						},
					))).To(BeTrue())
					Expect(w.Close()).To(Succeed())
				}
				write(mode, autoCommit, 10)
				// A frame that every streamer gets ends the wait for the first one.
				write(writer.ModePersistStream, true, 20)
				var values []int64
				for !slices.Contains(values, 20) {
					var res relay.Response
					Eventually(responses.Outlet()).Should(Receive(&res))
					for _, s := range res.Frame.Get(keys[0]).Series {
						values = append(values, s.Unmarshal[int64]()...)
					}
				}
				if delivered {
					Expect(values).To(Equal([]int64{10, 20}))
				} else {
					Expect(values).To(Equal([]int64{20}))
				}
				requests.Close()
				confluence.Drain(responses)
			},
			Entry("from a writer that commits each write",
				true, true, writer.ModePersistStream, true),
			Entry("not from a writer that commits later",
				true, false, writer.ModePersistStream, false),
			Entry("not from a writer that only streams",
				true, true, writer.ModeStreamOnly, false),
			Entry("and all frames to a streamer that asks for them",
				false, false, writer.ModePersistStream, true),
			Entry("and unstored frames to a streamer that asks for them",
				false, true, writer.ModeStreamOnly, true),
		)

		It("Should leave out a virtual channel, which stores nothing", func(
			ctx SpecContext,
		) {
			node := testutil.NewNode(ctx)
			keys := testutil.ChannelKeys(
				MustSucceed(node.CreateChannels(ctx, []channel.Channel{
					{Name: "virtual", DataType: telem.Int64T, Virtual: true},
					{Name: "stored", DataType: telem.Int64T},
				})),
			)
			virtual, stored := keys[0], keys[1]
			reader := MustSucceed(node.Framer.NewStreamer(relay.StreamerConfig{
				Keys: keys, CommittedOnly: new(true), SendOpenAck: new(true),
			}))
			sCtx, cancel := signal.Isolated()
			defer cancel()
			requests, responses := confluencetestutil.Attach(reader, 10)
			reader.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			Eventually(responses.Outlet()).Should(Receive())
			w := MustOpen(node.Framer.OpenWriter(ctx, writer.Config{
				Keys:           channel.Keys{virtual},
				Start:          10 * telem.SecondTS,
				ControlSubject: testSubject,
			}))
			Expect(w.Write(
				frame.NewUnary(virtual, telem.NewSeriesV[int64](1)),
			)).To(BeTrue())
			w = MustOpen(node.Framer.OpenWriter(ctx, writer.Config{
				Keys:           channel.Keys{stored},
				Start:          10 * telem.SecondTS,
				ControlSubject: testSubject,
			}))
			Expect(w.Write(frame.NewMulti(
				channel.Keys{w.Clocks()[stored], stored},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(10), telem.NewSeriesV[int64](2),
				},
			))).To(BeTrue())
			// The first frame is that of the stored channel, which was written last.
			var res relay.Response
			Eventually(responses.Outlet()).Should(Receive(&res))
			Expect(res.Frame.KeysSlice()).
				To(ConsistOf(w.Clocks()[stored], stored))
			requests.Close()
			confluence.Drain(responses)
		})
	})
	// These tests cover the SendOpenAck happens-before guarantee: once a caller sees
	// the open ack, a subsequent write must be observable on the streamer. The cases
	// below also cover empty initial keys, non-free leases, a context that ends before
	// the ack, and concurrent streamers.
	Describe("SendOpenAck", Ordered, func() {
		var svc testutil.Node
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			svc = testutil.NewNode(ctx)
		})

		newChannels := func(
			ctx context.Context,
			n int,
			key channel.Key,
		) []channel.Channel {
			GinkgoHelper()
			chs := make([]channel.Channel, n)
			ts := time.Now().UnixNano()
			for i := range chs {
				chs[i] = channel.Channel{
					Name:     fmt.Sprintf("ch_%d_%d", ts, i),
					Virtual:  true,
					DataType: telem.Int64T,
					RawKey:   key,
				}
			}
			return MustSucceed(svc.CreateChannels(ctx, chs))
		}
		newFreeChannels := func(ctx context.Context, n int) []channel.Channel {
			GinkgoHelper()
			return newChannels(ctx, n, channel.FreeKey)
		}

		It(
			"Should deliver a write issued immediately after the open ack on a free channel",
			func(ctx SpecContext) {
				chs := newFreeChannels(ctx, 1)
				keys := testutil.ChannelKeys(chs)

				reader := MustSucceed(svc.Framer.NewStreamer(relay.StreamerConfig{
					Keys:        keys,
					SendOpenAck: new(true),
				}))
				sCtx, cancel := signal.Isolated()
				defer cancel()
				req, res := confluencetestutil.Attach(reader, 10)
				reader.Flow(sCtx, confluence.CloseOutputInletsOnExit())

				var ack relay.Response
				Eventually(res.Outlet()).Should(Receive(&ack))
				Expect(ack.Frame.Empty()).To(BeTrue())

				w := MustSucceed(svc.Framer.OpenWriter(ctx, writer.Config{
					Keys:           keys,
					Start:          10 * telem.SecondTS,
					ControlSubject: testSubject,
				}))
				defer func() { Expect(w.Close()).To(Succeed()) }()
				Expect(w.Write(frame.NewMulti(keys, []telem.Series{
					telem.NewSeriesV[int64](1, 2, 3),
				}))).To(BeTrue())

				var got relay.Response
				Eventually(res.Outlet()).Should(Receive(&got))
				Expect(got.Frame.Count()).To(Equal(1))
				req.Close()
				confluence.Drain(res)
			},
		)

		It(
			"Should deliver the open ack when the streamer is opened with no keys",
			func() {
				reader := MustSucceed(svc.Framer.NewStreamer(relay.StreamerConfig{
					SendOpenAck: new(true),
				}))
				sCtx, cancel := signal.Isolated()
				defer cancel()
				req, res := confluencetestutil.Attach(reader, 10)
				reader.Flow(sCtx, confluence.CloseOutputInletsOnExit())

				var ack relay.Response
				Eventually(res.Outlet()).Should(Receive(&ack))
				Expect(ack.Frame.Empty()).To(BeTrue())

				req.Close()
				confluence.Drain(res)
			},
		)

		It(
			"Should deliver the open ack when the streamer subscribes only to stored channels",
			func(ctx SpecContext) {
				chs := MustSucceed(svc.CreateChannels(ctx, newChannelSet()))
				keys := testutil.ChannelKeys(chs)

				reader := MustSucceed(svc.Framer.NewStreamer(relay.StreamerConfig{
					Keys:        keys,
					SendOpenAck: new(true),
				}))
				sCtx, cancel := signal.Isolated()
				defer cancel()
				req, res := confluencetestutil.Attach(reader, 10)
				reader.Flow(sCtx, confluence.CloseOutputInletsOnExit())

				var ack relay.Response
				Eventually(res.Outlet()).Should(Receive(&ack))
				Expect(ack.Frame.Empty()).To(BeTrue())

				req.Close()
				confluence.Drain(res)
			},
		)

		It(
			"Should not leak when the streamer's context is canceled before the open ack is delivered",
			func(ctx SpecContext) {
				chs := newFreeChannels(ctx, 1)
				keys := testutil.ChannelKeys(chs)

				reader := MustSucceed(svc.Framer.NewStreamer(relay.StreamerConfig{
					Keys:        keys,
					SendOpenAck: new(true),
				}))
				sCtx, cancel := signal.Isolated()
				req, res := confluencetestutil.Attach(reader, 10)
				reader.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				cancel()

				req.Close()
				Eventually(res.Outlet()).Should(BeClosed())
			},
		)

		It(
			"Should exit at once when the streamer flows in a canceled context",
			func(ctx SpecContext) {
				chs := newFreeChannels(ctx, 1)
				reader := MustSucceed(svc.Framer.NewStreamer(relay.StreamerConfig{
					Keys:        testutil.ChannelKeys(chs),
					SendOpenAck: new(true),
				}))
				sCtx, cancel := signal.Isolated()
				cancel()
				_, res := confluencetestutil.Attach(reader, 10)
				reader.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				Expect(sCtx.Wait()).To(MatchError(context.Canceled))
				Eventually(res.Outlet()).Should(BeClosed())
			},
		)

		It(
			"Should serve concurrent streamers on overlapping free channels without deadlocking",
			func(ctx SpecContext) {
				chs := newFreeChannels(ctx, 2)
				keys := testutil.ChannelKeys(chs)

				const streamerCount = 4
				readers := make([]relay.Streamer, streamerCount)
				outlets := make([]confluence.Outlet[relay.Response], streamerCount)
				inlets := make([]confluence.Inlet[relay.Request], streamerCount)
				sCtx, cancel := signal.Isolated()
				defer cancel()
				for i := range streamerCount {
					readers[i] = MustSucceed(
						svc.Framer.NewStreamer(relay.StreamerConfig{
							Keys:        keys,
							SendOpenAck: new(true),
						}),
					)
					inlets[i], outlets[i] = confluencetestutil.Attach(readers[i], 10)
					readers[i].Flow(sCtx, confluence.CloseOutputInletsOnExit())
				}
				for _, o := range outlets {
					var ack relay.Response
					Eventually(o.Outlet()).Should(Receive(&ack))
					Expect(ack.Frame.Empty()).To(BeTrue())
				}

				w := MustSucceed(svc.Framer.OpenWriter(ctx, writer.Config{
					Keys:           keys,
					Start:          10 * telem.SecondTS,
					ControlSubject: testSubject,
				}))
				defer func() { Expect(w.Close()).To(Succeed()) }()
				Expect(w.Write(frame.NewMulti(keys, []telem.Series{
					telem.NewSeriesV[int64](1, 2, 3),
					telem.NewSeriesV[int64](4, 5, 6),
				}))).To(BeTrue())

				for _, o := range outlets {
					var got relay.Response
					Eventually(o.Outlet()).Should(Receive(&got))
					Expect(got.Frame.Count()).To(Equal(2))
				}
				for _, i := range inlets {
					i.Close()
				}
				for _, o := range outlets {
					confluence.Drain(o)
				}
			},
		)

		It(
			"Should apply a dynamic key update before subsequent writes are dropped",
			func(ctx SpecContext) {
				chs := newFreeChannels(ctx, 1)
				keys := testutil.ChannelKeys(chs)

				reader := MustSucceed(svc.Framer.NewStreamer(relay.StreamerConfig{
					SendOpenAck: new(true),
				}))
				sCtx, cancel := signal.Isolated()
				defer cancel()
				req, res := confluencetestutil.Attach(reader, 10)
				reader.Flow(sCtx, confluence.CloseOutputInletsOnExit())

				var ack relay.Response
				Eventually(res.Outlet()).Should(Receive(&ack))
				Expect(ack.Frame.Empty()).To(BeTrue())

				req.Inlet() <- relay.Request{Keys: keys}

				w := MustSucceed(svc.Framer.OpenWriter(ctx, writer.Config{
					Keys:           keys,
					Start:          10 * telem.SecondTS,
					ControlSubject: testSubject,
				}))
				defer func() { Expect(w.Close()).To(Succeed()) }()

				// The dynamic key update propagates asynchronously, so retry the write
				// until the streamer has picked up the new keys and delivers a frame.
				var got relay.Response
				Eventually(func(g Gomega) {
					g.Expect(w.Write(frame.NewMulti(keys, []telem.Series{
						telem.NewSeriesV[int64](1, 2, 3),
					}))).To(BeTrue())
					g.Expect(res.Outlet()).To(Receive(&got))
				}).Should(Succeed())
				Expect(got.Frame.Count()).To(Equal(1))
				req.Close()
				confluence.Drain(res)
			},
		)

		Describe("Key update acks", func() {
			openStreamer := func() (
				confluence.Inlet[relay.Request],
				confluence.Outlet[relay.Response],
			) {
				GinkgoHelper()
				reader := MustSucceed(svc.Framer.NewStreamer(relay.StreamerConfig{
					SendOpenAck: new(true),
				}))
				sCtx, cancel := signal.Isolated()
				DeferCleanup(cancel)
				req, res := confluencetestutil.Attach(reader, 10)
				reader.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				var ack relay.Response
				Eventually(res.Outlet()).Should(Receive(&ack))
				Expect(ack.Ack).To(BeFalse())
				DeferCleanup(func() {
					req.Close()
					confluence.Drain(res)
				})
				return req, res
			}

			DescribeTable(
				"Should deliver a write issued immediately after a key update ack",
				func(ctx SpecContext, key channel.Key) {
					keys := testutil.ChannelKeys(newChannels(ctx, 1, key))
					req, res := openStreamer()
					req.Inlet() <- relay.Request{Keys: keys, AckRequested: true}
					var ack relay.Response
					Eventually(res.Outlet()).Should(Receive(&ack))
					Expect(ack.Ack).To(BeTrue())
					Expect(ack.Frame.Empty()).To(BeTrue())

					w := MustSucceed(svc.Framer.OpenWriter(ctx, writer.Config{
						Keys:           keys,
						Start:          10 * telem.SecondTS,
						ControlSubject: testSubject,
					}))
					defer func() { Expect(w.Close()).To(Succeed()) }()
					Expect(w.Write(frame.NewMulti(keys, []telem.Series{
						telem.NewSeriesV[int64](1, 2, 3),
					}))).To(BeTrue())
					var got relay.Response
					Eventually(res.Outlet()).Should(Receive(&got))
					Expect(got.Ack).To(BeFalse())
					Expect(got.Frame.Count()).To(Equal(1))
				},
				Entry("on a free channel", channel.FreeKey),
				Entry("on a channel leased to this node", channel.Key(0)),
			)

			It(
				"Should not ack a key update that does not request one",
				func(ctx SpecContext) {
					keys := testutil.ChannelKeys(newFreeChannels(ctx, 1))
					req, res := openStreamer()
					req.Inlet() <- relay.Request{Keys: keys}
					Consistently(
						res.Outlet(),
						100*time.Millisecond,
					).ShouldNot(Receive())
				},
			)

			It(
				"Should ack each update that requests one exactly once",
				func(ctx SpecContext) {
					keys := testutil.ChannelKeys(newFreeChannels(ctx, 2))
					req, res := openStreamer()
					req.Inlet() <- relay.Request{Keys: keys[:1], AckRequested: true}
					req.Inlet() <- relay.Request{Keys: keys}
					req.Inlet() <- relay.Request{Keys: keys[1:], AckRequested: true}
					for range 2 {
						var ack relay.Response
						Eventually(res.Outlet()).Should(Receive(&ack))
						Expect(ack.Ack).To(BeTrue())
					}
					Consistently(
						res.Outlet(),
						100*time.Millisecond,
					).ShouldNot(Receive())
				},
			)
		})
	})

	Describe("Applied", func() {
		It(
			"Should count each request since the open on every response, "+
				"one with no keys too",
			func(ctx SpecContext) {
				svc := testutil.NewNode(ctx)
				chs := MustSucceed(svc.CreateChannels(ctx, []channel.Channel{
					{Name: "applied_a", Virtual: true, DataType: telem.Int64T},
					{Name: "applied_b", Virtual: true, DataType: telem.Int64T},
				}))
				a, b := chs[0].Key(), chs[1].Key()
				reader := MustSucceed(svc.Framer.NewStreamer(relay.StreamerConfig{
					Keys:        channel.Keys{a},
					SendOpenAck: new(true),
				}))
				sCtx, cancel := signal.Isolated()
				defer cancel()
				req, res := confluencetestutil.Attach(reader, 10)
				reader.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				var got relay.Response
				Eventually(res.Outlet()).Should(Receive(&got))
				Expect(got.Applied).To(BeZero())
				req.Inlet() <- relay.Request{Keys: channel.Keys{a, b}}
				req.Inlet() <- relay.Request{
					Keys:         channel.Keys{a, b},
					AckRequested: true,
				}
				Eventually(res.Outlet()).Should(Receive(&got))
				Expect(got.Ack).To(BeTrue())
				Expect(got.Applied).To(Equal(2))
				w := MustSucceed(svc.Framer.OpenWriter(ctx, writer.Config{
					Keys:           channel.Keys{b},
					Start:          10 * telem.SecondTS,
					ControlSubject: testSubject,
				}))
				Expect(w.Write(frame.NewMulti(
					channel.Keys{b},
					[]telem.Series{telem.NewSeriesV[int64](1)},
				))).To(BeTrue())
				Expect(w.Close()).To(Succeed())
				Eventually(res.Outlet()).Should(Receive(&got))
				Expect(got.Frame.Count()).To(Equal(1))
				Expect(got.Applied).To(Equal(2))
				req.Inlet() <- relay.Request{AckRequested: true}
				Eventually(res.Outlet()).Should(Receive(&got))
				Expect(got.Ack).To(BeTrue())
				Expect(got.Applied).To(Equal(3))
				req.Close()
				confluence.Drain(res)
			},
		)
	})
	// The relay does not validate streamer keys against storage: the service layer
	// validates at open time, but a channel can be deleted between that check and the
	// connection of the streamer, and mid-stream key updates are never validated. A key
	// with no channel must not starve the streamers of the others.
	Describe("Unknown Keys", Ordered, func() {
		var svc testutil.Node
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			svc = testutil.NewNode(ctx)
		})

		newUniqueChannels := func(ctx context.Context, n int) []channel.Channel {
			GinkgoHelper()
			chs := make([]channel.Channel, n)
			ts := time.Now().UnixNano()
			for i := range chs {
				chs[i] = channel.Channel{
					Name:     fmt.Sprintf("unknown_keys_%d_%d", ts, i),
					Virtual:  true,
					DataType: telem.Int64T,
				}
			}
			return MustSucceed(svc.CreateChannels(ctx, chs))
		}

		It(
			"Should deliver frames for valid keys when the streamer also demands an unknown host-leased key",
			func(ctx SpecContext) {
				chs := newUniqueChannels(ctx, 3)
				keys := testutil.ChannelKeys(chs)
				unknown := channel.NewKey(node.KeyBootstrapper, 0xFFFFF)

				reader := MustSucceed(svc.Framer.NewStreamer(relay.StreamerConfig{
					Keys:        append(channel.Keys{unknown}, keys...),
					SendOpenAck: new(true),
				}))
				sCtx, cancel := signal.Isolated()
				defer cancel()
				req, res := confluencetestutil.Attach(reader, 10)
				reader.Flow(sCtx, confluence.CloseOutputInletsOnExit())

				var ack relay.Response
				Eventually(res.Outlet()).Should(Receive(&ack))
				Expect(ack.Frame.Empty()).To(BeTrue())

				w := MustOpen(svc.Framer.OpenWriter(ctx, writer.Config{
					Keys:           keys,
					Start:          10 * telem.SecondTS,
					ControlSubject: testSubject,
				}))
				Expect(w.Write(frame.NewMulti(keys, []telem.Series{
					telem.NewSeriesV[int64](1, 2, 3),
					telem.NewSeriesV[int64](4, 5, 6),
					telem.NewSeriesV[int64](7, 8, 9),
				}))).To(BeTrue())

				var got relay.Response
				Eventually(res.Outlet()).Should(Receive(&got))
				Expect(got.Frame.Count()).To(Equal(3))
				Expect(got.Frame.KeysSlice()).To(ConsistOf(keys))
				req.Close()
				confluence.Drain(res)
			},
		)

		It(
			"Should not starve a concurrent streamer with valid keys when another streamer demands an unknown key",
			func(ctx SpecContext) {
				chs := newUniqueChannels(ctx, 2)
				keys := testutil.ChannelKeys(chs)
				unknown := channel.NewKey(node.KeyBootstrapper, 0xFFFFE)

				// The streamer with the unknown key opens first.
				mixed := MustSucceed(svc.Framer.NewStreamer(relay.StreamerConfig{
					Keys:        append(channel.Keys{unknown}, keys...),
					SendOpenAck: new(true),
				}))
				sCtx, cancel := signal.Isolated()
				defer cancel()
				mixedReq, mixedRes := confluencetestutil.Attach(mixed, 10)
				mixed.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				var ack relay.Response
				Eventually(mixedRes.Outlet()).Should(Receive(&ack))
				Expect(ack.Frame.Empty()).To(BeTrue())

				valid := MustSucceed(svc.Framer.NewStreamer(relay.StreamerConfig{
					Keys:        keys,
					SendOpenAck: new(true),
				}))
				validReq, validRes := confluencetestutil.Attach(valid, 10)
				valid.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				Eventually(validRes.Outlet()).Should(Receive(&ack))
				Expect(ack.Frame.Empty()).To(BeTrue())

				w := MustOpen(svc.Framer.OpenWriter(ctx, writer.Config{
					Keys:           keys,
					Start:          10 * telem.SecondTS,
					ControlSubject: testSubject,
				}))
				Expect(w.Write(frame.NewMulti(keys, []telem.Series{
					telem.NewSeriesV[int64](1, 2, 3),
					telem.NewSeriesV[int64](4, 5, 6),
				}))).To(BeTrue())

				var got relay.Response
				Eventually(mixedRes.Outlet()).Should(Receive(&got))
				Expect(got.Frame.Count()).To(Equal(2))
				Eventually(validRes.Outlet()).Should(Receive(&got))
				Expect(got.Frame.Count()).To(Equal(2))

				mixedReq.Close()
				validReq.Close()
				confluence.Drain(mixedRes)
				confluence.Drain(validRes)
			},
		)

		It(
			"Should deliver frames for valid keys after a key update adds an unknown key",
			func(ctx SpecContext) {
				keys := testutil.ChannelKeys(newUniqueChannels(ctx, 1))
				unknown := channel.NewKey(node.KeyBootstrapper, 0xFFFFD)

				reader := MustSucceed(svc.Framer.NewStreamer(relay.StreamerConfig{
					SendOpenAck: new(true),
				}))
				sCtx, cancel := signal.Isolated()
				defer cancel()
				req, res := confluencetestutil.Attach(reader, 10)
				reader.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				var ack relay.Response
				Eventually(res.Outlet()).Should(Receive(&ack))
				Expect(ack.Frame.Empty()).To(BeTrue())

				req.Inlet() <- relay.Request{
					Keys:         append(channel.Keys{unknown}, keys...),
					AckRequested: true,
				}
				Eventually(res.Outlet()).Should(Receive(&ack))
				Expect(ack.Ack).To(BeTrue())

				w := MustOpen(svc.Framer.OpenWriter(ctx, writer.Config{
					Keys:           keys,
					Start:          10 * telem.SecondTS,
					ControlSubject: testSubject,
				}))
				Expect(w.Write(frame.NewMulti(keys, []telem.Series{
					telem.NewSeriesV[int64](1, 2, 3),
				}))).To(BeTrue())

				var got relay.Response
				Eventually(res.Outlet()).Should(Receive(&got))
				Expect(got.Frame.KeysSlice()).To(ConsistOf(keys))
				req.Close()
				confluence.Drain(res)
			},
		)
	})
})

func newChannelSet() []channel.Channel {
	return []channel.Channel{
		{
			Name:     "test1",
			Virtual:  true,
			DataType: telem.Int64T,
		},
		{
			Name:     "test2",
			Virtual:  true,
			DataType: telem.Int64T,
		},
		{
			Name:     "test3",
			Virtual:  true,
			DataType: telem.Int64T,
		},
	}
}

func storageScenario(ctx context.Context) scenario {
	GinkgoHelper()
	channels := newChannelSet()
	node := testutil.OpenNode(GinkgoT().Context())
	channels = MustSucceed(node.CreateChannels(ctx, channels))
	return scenario{
		name:     "Storage",
		channels: channels,
		dist:     node,
		close:    node,
	}
}

func freeScenario(ctx context.Context) scenario {
	GinkgoHelper()
	channels := newChannelSet()
	dist := testutil.OpenNode(GinkgoT().Context())
	for i, ch := range channels {
		ch.RawKey = channel.FreeKey
		ch.Virtual = true
		channels[i] = ch
	}
	channels = MustSucceed(dist.CreateChannels(ctx, channels))
	return scenario{
		name:     "Free Channel",
		channels: channels,
		dist:     dist,
		close:    dist,
	}
}
