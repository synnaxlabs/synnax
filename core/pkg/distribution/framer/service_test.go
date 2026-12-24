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
	"context"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Service", func() {
	var (
		svc   *framer.Service
		store storagetestutil.Layer
	)
	BeforeEach(func() {
		next := cesium.ChannelKey(channel.NewKey(1, 1_000_000))
		store = DeferClose(storagetestutil.OpenLayer(
			GinkgoT().Context(),
			storage.LayerConfig{
				ClockKeys: func(_ context.Context, n int) ([]cesium.ChannelKey, error) {
					keys := make([]cesium.ChannelKey, n)
					for i := range keys {
						keys[i] = next
						next++
					}
					return keys, nil
				},
			},
		))
		store.TS.SetRecordedClocks(nil)
		svc = MustSucceed(framer.OpenService(framer.ServiceConfig{TS: store.TS}))
	})
	stream := func(
		ctx SpecContext,
	) (signal.Context, confluence.Outlet[framer.StreamerResponse]) {
		GinkgoHelper()
		s := MustSucceed(svc.NewStreamer(framer.StreamerConfig{
			Keys:        channel.Keys{channel.NewKey(node.KeyFree, 1)},
			SendOpenAck: new(true),
		}))
		sCtx, cancel := signal.WithCancel(ctx)
		req, res := confluencetestutil.Attach(s, 1)
		s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
		DeferCleanup(func() {
			req.Close()
			cancel()
			confluence.Drain(res)
		})
		return sCtx, res
	}

	Describe("Run", func() {
		It("Should serve streamers until its context ends", func(ctx SpecContext) {
			stop := StartRun(svc.Run)
			_, res := stream(ctx)
			Eventually(res.Outlet()).Should(Receive())
			stop()
		})

		It("Should fail streamers that start after it returns", func(ctx SpecContext) {
			StartRun(svc.Run)()
			sCtx, _ := stream(ctx)
			Expect(sCtx.Wait()).To(MatchError(ContainSubstring("relay stopped")))
		})

		It("Should fail a second Run", func(ctx SpecContext) {
			StartRun(svc.Run)
			Expect(svc.Run(ctx)).To(MatchError(ContainSubstring("run called twice")))
		})
	})

	Describe("Close", func() {
		It("Should fail waiting streamers and a later Run", func(ctx SpecContext) {
			sCtx, _ := stream(ctx)
			Expect(svc.Close()).To(Succeed())
			Expect(sCtx.Wait()).To(MatchError(ContainSubstring("relay stopped")))
			Expect(svc.Run(ctx)).
				To(MatchError(ContainSubstring("run called after close")))
		})
	})

	Describe("Writer after Run stops", func() {
		DescribeTable("Should not block a write once the relay stops",
			func(ctx SpecContext, stored bool) {
				key := channel.NewKey(node.KeyFree, 1)
				resolved := records{key: {
					Leaseholder: node.KeyFree,
					LocalKey:    1,
					Virtual:     true,
					DataType:    telem.TimestampT,
				}}
				if stored {
					key = channel.NewKey(1, 1)
					resolved = records{key: {
						Leaseholder: 1,
						LocalKey:    1,
						DataType:    telem.TimestampT,
					}}
				}
				svc.SetChannelResolver(resolved)
				StartRun(svc.Run)()
				w := MustSucceed(svc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           channel.Keys{key},
					Start:          telem.SecondTS,
					ControlSubject: testSubject,
				}))
				written := make(chan struct{})
				go func() {
					defer GinkgoRecover()
					defer close(written)
					// More frames than the write pipeline holds.
					for i := range 4_100 {
						stamp := telem.SecondTS + telem.TimeStamp(i)
						fr := frame.NewUnary(key, telem.NewSeriesV(stamp))
						if stored {
							fr = fr.Append(w.Clocks[key], telem.NewSeriesV(stamp))
						}
						MustSucceed(w.Write(fr))
					}
					Expect(w.Close()).To(Succeed())
				}()
				// A blocked write never ends, so the bound only has to outlast 4,100
				// writes under the race detector on a loaded runner.
				Eventually(written).WithTimeout(time.Minute).Should(BeClosed())
			},
			Entry("a stored channel", true),
			Entry("a free channel", false),
		)
	})

	Describe("NewTimedStreamWriter", func() {
		It("Should return the clock that storage picked for a stored channel",
			func(ctx SpecContext) {
				clock := cesium.ChannelKey(channel.NewKey(1, 1_000_000))
				store := DeferClose(storagetestutil.OpenLayer(ctx, storage.LayerConfig{
					ClockKeys: func(context.Context, int) ([]cesium.ChannelKey, error) {
						return []cesium.ChannelKey{clock}, nil
					},
				}))
				store.TS.SetRecordedClocks(nil)
				svc := MustSucceed(
					framer.OpenService(framer.ServiceConfig{TS: store.TS}),
				)
				key := channel.NewKey(1, 1)
				svc.SetChannelResolver(records{key: {
					Leaseholder: 1,
					LocalKey:    key.LocalKey(),
					DataType:    telem.Int64T,
				}})
				StartRun(svc.Run)
				w, picked := MustSucceed2(svc.NewTimedStreamWriter(
					ctx,
					framer.WriterConfig{
						Keys:           channel.Keys{key},
						Start:          telem.SecondTS,
						ControlSubject: testSubject,
					},
				))
				Expect(picked).To(Equal(writer.PickedClocks{key: channel.Key(clock)}))
				sCtx, cancel := signal.Isolated()
				defer cancel()
				in, _ := confluencetestutil.Attach(w, 1)
				w.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				in.Close()
				Expect(sCtx.Wait()).To(Succeed())
			},
		)
	})

	Describe("Control", func() {
		var (
			a    = channel.NewKey(1, 1)
			b    = channel.NewKey(1, 2)
			keys = channel.Keys{a, b}
			low  = control.Subject{
				Key: "low", Name: "Low", Group: 3,
				Source: &control.Reference{Type: "schematic", Key: "1"},
				Owner:  &control.Reference{Type: "user", Key: "2"},
			}
			high = control.Subject{Key: "high", Name: "High"}
		)
		BeforeEach(func() {
			svc.SetChannelResolver(records{
				a: {
					Leaseholder: 1,
					LocalKey:    a.LocalKey(),
					DataType:    telem.Float64T,
				},
				b: {
					Leaseholder: 1,
					LocalKey:    b.LocalKey(),
					DataType:    telem.Int64T,
				},
			})
		})
		open := func(
			ctx SpecContext,
			subject control.Subject,
			authority control.Authority,
		) *framer.Writer {
			GinkgoHelper()
			return MustSucceed(svc.OpenWriter(ctx, framer.WriterConfig{
				ControlSubject: subject,
				Keys:           keys,
				Start:          10 * telem.SecondTS,
				Authorities:    []control.Authority{authority},
			}))
		}

		Describe("ControlStates", func() {
			It(
				"Should return the state of each controlled channel",
				func(ctx SpecContext) {
					Expect(svc.ControlStates()).To(BeEmpty())
					w := open(ctx, low, 10)
					state := func(key channel.Key) writer.ControlState {
						return writer.ControlState{
							Subject:   low,
							Resource:  key,
							Authority: 10,
						}
					}
					Expect(svc.ControlStates()).To(ConsistOf(state(a), state(b)))
					Expect(w.Close()).To(Succeed())
					Expect(svc.ControlStates()).To(BeEmpty())
				},
			)
		})

		Describe("OnControlUpdate", func() {
			It("Should notify each transfer of control", func(ctx SpecContext) {
				updates := make(chan writer.ControlUpdate, 10)
				DeferCleanup(svc.OnControlUpdate(
					func(_ context.Context, u writer.ControlUpdate) { updates <- u },
				))
				w1 := open(ctx, low, 10)
				Eventually(updates).Should(Receive(
					HaveField("Transfers", HaveEach(HaveField("To.Subject", low))),
				))
				w2 := open(ctx, high, 20)
				var u writer.ControlUpdate
				Eventually(updates).Should(Receive(&u))
				Expect(u.Transfers).To(HaveLen(2))
				for _, t := range u.Transfers {
					Expect(t.From.Subject).To(Equal(low))
					Expect(t.To.Subject).To(Equal(high))
				}
				Expect(w2.Close()).To(Succeed())
				Expect(w1.Close()).To(Succeed())
			})
		})

		Describe("ClaimDelete", func() {
			var (
				v      = channel.NewKey(1, 3)
				leased = channel.Keys{v}
			)
			BeforeEach(func() {
				svc.SetChannelResolver(records{v: {
					Leaseholder: 1,
					LocalKey:    3,
					Virtual:     true,
					DataType:    telem.Float64T,
				}})
			})
			openLeased := func(ctx context.Context) (*framer.Writer, error) {
				return svc.OpenWriter(ctx, framer.WriterConfig{
					ControlSubject: low,
					Keys:           leased,
					Start:          10 * telem.SecondTS,
				})
			}

			It(
				"Should refuse a claim on a leased virtual channel that a writer holds",
				func(ctx SpecContext) {
					w := MustSucceed(openLeased(ctx))
					Expect(svc.ClaimDelete(leased)).Error().
						To(MatchError(cesium.ErrOpen))
					Expect(w.Close()).To(Succeed())
				},
			)

			It(
				"Should make a writer open wait until the claim releases",
				func(ctx SpecContext) {
					release := MustSucceed(svc.ClaimDelete(leased))
					opened := make(chan error, 1)
					go func() {
						w, err := openLeased(ctx)
						if err == nil {
							err = w.Close()
						}
						opened <- err
					}()
					Consistently(opened).ShouldNot(Receive())
					release()
					Eventually(opened).Should(Receive(BeNil()))
				},
			)
		})

		Describe("DeleteTimeRange", func() {
			It(
				"Should name the writer that holds part of the time range",
				func(ctx SpecContext) {
					w := open(ctx, low, 10)
					Expect(svc.DeleteTimeRange(
						ctx,
						keys,
						(5 * telem.SecondTS).Range(30*telem.SecondTS),
					)).To(SatisfyAll(
						MatchError(control.ErrUnauthorized),
						MatchError(ContainSubstring(fmt.Sprintf(
							"cannot access time range %v because writer %v holds it",
							(10*telem.SecondTS).Range(30*telem.SecondTS),
							low,
						))),
					))
					Expect(w.Close()).To(Succeed())
				},
			)

			It(
				"Should delete a time range that no writer holds",
				func(ctx SpecContext) {
					Expect(svc.DeleteTimeRange(
						ctx,
						keys,
						(5 * telem.SecondTS).Range(30*telem.SecondTS),
					)).To(Succeed())
				},
			)
		})
	})
})

// records resolves each of its keys to its channel.
type records map[channel.Key]channel.Channel

func (r records) Resolve(
	_ context.Context,
	keys channel.Keys,
) (map[channel.Key]channel.Channel, error) {
	resolved := make(map[channel.Key]channel.Channel, len(keys))
	for _, k := range keys {
		if ch, ok := r[k]; ok {
			resolved[k] = ch
		}
	}
	return resolved, nil
}
