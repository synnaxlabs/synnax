// Copyright 2027 Synnax Labs, Inc.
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
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	createStored := func(ctx SpecContext) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{Name: UniqueChannelName(), DataType: telem.Float32T}
		Create(ctx, node.DB, channelSvc, &ch)
		return ch
	}

	// stored returns the saved samples of ch.
	stored := func(ctx SpecContext, ch channel.Channel) []float32 {
		GinkgoHelper()
		iter := MustSucceed(framerSvc.OpenIterator(ctx, framer.IteratorConfig{
			Keys:   channel.Keys{ch.Key()},
			Bounds: telem.TimeRangeMax,
		}))
		defer func() { Expect(iter.Close()).To(Succeed()) }()
		var samples []float32
		for ok := iter.SeekFirst(); ok && iter.Next(telem.TimeSpanMax); {
			for _, s := range iter.Value().Get(ch.Key()).Series {
				for i := range int(s.Len()) {
					samples = append(samples, s.ValueAt[float32](i))
				}
			}
		}
		return samples
	}

	// write writes a sample to ch at each of three seconds from first on, and returns
	// the clock of the samples.
	write := func(
		ctx SpecContext,
		ch channel.Channel,
		first telem.TimeStamp,
	) channel.Key {
		GinkgoHelper()
		w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
			Start:          first * telem.SecondTS,
			Keys:           channel.Keys{ch.Key()},
			ControlSubject: testSubject,
		}))
		clock := w.Clocks()[ch.Key()]
		Expect(w.Write(frame.NewMulti(
			channel.Keys{clock, ch.Key()},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(first, first+1, first+2),
				telem.NewSeriesV[float32](1, 2, 3),
			},
		))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		return clock
	}

	Describe("ServiceConfig", func() {
		Describe("Validate", func() {
			It("Should return nil for a fully specified configuration", func() {
				Expect(validCfg.Validate()).To(Succeed())
			})
			DescribeTable("Should return an error when a required field is nil",
				func(mutate func(*framer.ServiceConfig), field string) {
					cfg := validCfg
					mutate(&cfg)
					Expect(cfg.Validate()).
						To(MatchError(ContainSubstring(field + ": must be non-nil")))
				},
				Entry("framer", func(c *framer.ServiceConfig) {
					c.Framer = nil
				}, "framer"),
				Entry("db", func(c *framer.ServiceConfig) {
					c.DB = nil
				}, "db"),
				Entry("channel", func(c *framer.ServiceConfig) {
					c.Channel = nil
				}, "channel"),
				Entry("channel graph", func(c *framer.ServiceConfig) {
					c.ChannelGraph = nil
				}, "channel_graph"),
			)
		})

		Describe("Override", func() {
			It("Should retain base values when the override is empty", func() {
				res := validCfg.Override(framer.ServiceConfig{})
				Expect(res.DB).To(Equal(node.DB))
				Expect(res.Framer).To(Equal(node.Framer))
				Expect(res.Channel).To(Equal(channelSvc))
				Expect(res.ChannelGraph).To(Equal(channelGraph))
			})
			It("Should replace base values with non-nil overrides", func() {
				res := framer.ServiceConfig{}.Override(validCfg)
				Expect(res.DB).To(Equal(node.DB))
				Expect(res.Framer).To(Equal(node.Framer))
				Expect(res.Channel).To(Equal(channelSvc))
				Expect(res.ChannelGraph).To(Equal(channelGraph))
			})
			It("Should override zero-value instrumentation", func() {
				res := framer.ServiceConfig{}.Override(framer.ServiceConfig{
					Instrumentation: alamos.New("framer-test"),
				})
				Expect(res.Instrumentation.IsZero()).To(BeFalse())
			})
		})
	})

	Describe("OpenService", func() {
		It(
			"Should open and close a service from a valid configuration",
			func(ctx SpecContext) {
				Expect(MustOpen(framer.OpenService(
					ctx, newFramerConfig(ctx, testutil.NewNode(ctx)),
				))).ToNot(BeNil())
			},
		)
		It(
			"Should return an error for an invalid configuration",
			func(ctx SpecContext) {
				Expect(framer.OpenService(ctx, framer.ServiceConfig{})).
					Error().To(MatchError(ContainSubstring("must be non-nil")))
			},
		)
	})

	Describe("Run", func() {
		var svc *framer.Service
		BeforeEach(func(ctx SpecContext) {
			svc = MustSucceed(framer.OpenService(
				ctx, newFramerConfig(ctx, testutil.NewNode(ctx)),
			))
		})
		It("Should return an error when called twice", func(ctx SpecContext) {
			DeferClose(svc)
			StartRun(svc.Run)
			Expect(svc.Run(ctx)).To(MatchError(ContainSubstring("run called twice")))
		})
		It("Should not close while Run runs", func() {
			DeferClose(svc)
			StartRun(svc.Run)
			Expect(svc.Close()).
				To(MatchError(ContainSubstring("close called while Run runs")))
		})
		It("Should return an error when called after Close", func(ctx SpecContext) {
			Expect(svc.Close()).To(Succeed())
			Expect(svc.Run(ctx)).
				To(MatchError(ContainSubstring("run called after close")))
		})
	})

	Describe("OpenWriter", func() {
		It("Should open a writer and persist a frame", func(ctx SpecContext) {
			ch := createStored(ctx)
			clock := write(ctx, ch, 1)
			it := MustSucceed(framerSvc.OpenIterator(ctx, framer.IteratorConfig{
				Keys:   channel.Keys{ch.Key()},
				Bounds: telem.TimeRangeMax,
			}))
			Expect(it.SeekFirst()).To(BeTrue())
			Expect(it.Next(iterator.AutoSpan)).To(BeTrue())
			read := it.Value()
			Expect(it.Close()).To(Succeed())
			Expect(read.Get(ch.Key()).Series).
				To(ConsistOf(MatchSeriesDataV[float32](1, 2, 3)))
			Expect(read.Get(clock).Series).
				To(ConsistOf(MatchSeriesData(telem.NewSeriesSecondsTSV(1, 2, 3))))
		})
		It(
			"Should return an error when a key has no corresponding channel",
			func(ctx SpecContext) {
				Expect(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Start: telem.SecondTS,
					Keys: []channel.Key{
						distchannel.NewKey(node.Identity.HostKey, 9999),
					},
					ControlSubject: testSubject,
				})).Error().To(MatchError(query.ErrNotFound))
			},
		)
		It(
			"Should return a validation error when no keys are provided",
			func(ctx SpecContext) {
				Expect(
					framerSvc.OpenWriter(
						ctx,
						framer.WriterConfig{
							Start:          telem.SecondTS,
							ControlSubject: testSubject,
						},
					),
				).
					Error().
					To(MatchError(ContainSubstring("keys: must be non-empty")))
			},
		)
	})

	Describe("NewStreamWriter", func() {
		It("Should open a stream writer for resolved channels", func(ctx SpecContext) {
			ch := createStored(ctx)
			s := MustSucceed(framerSvc.NewStreamWriter(ctx, framer.WriterConfig{
				Start:          telem.SecondTS,
				Keys:           channel.Keys{ch.Key()},
				ControlSubject: testSubject,
				ArrivalTimed:   new(true),
			}))
			sCtx, cancel := signal.WithCancel(ctx)
			defer cancel()
			inlet, outlet := confluencetestutil.Attach(s)
			s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			inlet.Inlet() <- framer.WriterRequest{
				Command: framer.WriterCommandWrite,
				Frame: frame.NewUnary(
					ch.Key(),
					telem.NewSeriesV[float32](1, 2, 3),
				),
			}
			inlet.Close()
			Eventually(outlet.Outlet()).Should(BeClosed())
		})
		It(
			"Should return an error when a key has no corresponding channel",
			func(ctx SpecContext) {
				Expect(framerSvc.NewStreamWriter(ctx, framer.WriterConfig{
					Start: telem.SecondTS,
					Keys: []channel.Key{
						distchannel.NewKey(node.Identity.HostKey, 9999),
					},
					ControlSubject: testSubject,
				})).Error().To(MatchError(query.ErrNotFound))
			},
		)
	})

	Describe("NewTimedStreamWriter", func() {
		It("Should return the clock that storage picked for a channel", func(
			ctx SpecContext,
		) {
			ch := createStored(ctx)
			s, opened := MustSucceed2(framerSvc.NewTimedStreamWriter(
				ctx,
				framer.WriterConfig{
					Start:          telem.SecondTS,
					Keys:           channel.Keys{ch.Key()},
					ControlSubject: testSubject,
				},
			))
			Expect(opened.Clocks).To(HaveKeyWithValue(ch.Key(), Not(BeZero())))
			Expect(opened.Clocks).To(HaveLen(1))
			Expect(opened.SubjectKey).ToNot(BeEmpty())
			sCtx, cancel := signal.WithCancel(ctx)
			defer cancel()
			inlet, outlet := confluencetestutil.Attach(s)
			s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			inlet.Close()
			Eventually(outlet.Outlet()).Should(BeClosed())
		})
		It("Should return no clocks when a key has no corresponding channel", func(
			ctx SpecContext,
		) {
			Expect(framerSvc.NewTimedStreamWriter(ctx, framer.WriterConfig{
				Start: telem.SecondTS,
				Keys: []channel.Key{
					distchannel.NewKey(node.Identity.HostKey, 9999),
				},
				ControlSubject: testSubject,
			})).Error().To(MatchError(query.ErrNotFound))
		})
	})

	Describe("SubjectReference", func() {
		It("Should point at the type and the key of the resource", func() {
			id := resource.ID{Type: resource.TypeSchematic, Key: "7f0c"}
			Expect(framer.SubjectReference(id)).To(
				Equal(&control.Reference{Type: "schematic", Key: "7f0c"}),
			)
		})
	})

	Describe("OpenIterator", func() {
		It("Should iterate over previously written data", func(ctx SpecContext) {
			ch := createStored(ctx)
			clock := write(ctx, ch, 1)
			iter := MustSucceed(framerSvc.OpenIterator(ctx, framer.IteratorConfig{
				Keys:   channel.Keys{ch.Key()},
				Bounds: telem.TimeRangeMax,
			}))
			Expect(iter.SeekFirst()).To(BeTrue())
			Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
			Expect(iter.Value().Get(ch.Key()).Series[0]).
				To(MatchWrittenSeries(telem.NewSeriesV[float32](1, 2, 3)))
			Expect(iter.Value().Get(clock).Series[0]).
				To(MatchWrittenSeries(telem.NewSeriesSecondsTSV(1, 2, 3)))
			Expect(iter.Close()).To(Succeed())
		})
	})

	Describe("NewStreamIterator", func() {
		It(
			"Should stream iteration responses for resolved channels",
			func(ctx SpecContext) {
				ch := createStored(ctx)
				write(ctx, ch, 1)
				s := MustSucceed(framerSvc.NewStreamIterator(ctx, framer.IteratorConfig{
					Keys:   channel.Keys{ch.Key()},
					Bounds: telem.TimeRangeMax,
				}))
				sCtx, cancel := signal.WithCancel(ctx)
				defer cancel()
				inlet, outlet := confluencetestutil.Attach(s)
				s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				inlet.Inlet() <- framer.IteratorRequest{Command: iterator.CommandSeekFirst}
				var res framer.IteratorResponse
				Eventually(outlet.Outlet()).Should(Receive(&res))
				Expect(res.Ack).To(BeTrue())
				inlet.Close()
				Eventually(outlet.Outlet()).Should(BeClosed())
			},
		)
	})

	Describe("Clock groups", func() {
		var a, b, empty channel.Channel
		BeforeEach(func(ctx SpecContext) {
			for _, ch := range []*channel.Channel{&a, &b, &empty} {
				*ch = channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
				}
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, ch)
				})).To(Succeed())
			}
			// a and b start on one clock, and a goes on alone on a new one.
			store := func(start telem.TimeStamp, chs ...channel.Channel) {
				GinkgoHelper()
				keys := make(channel.Keys, len(chs))
				for i, ch := range chs {
					keys[i] = ch.Key()
				}
				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Start:          start,
					Keys:           keys,
					ControlSubject: testSubject,
				}))
				series := make([]telem.Series, len(chs)+1)
				series[0] = telem.NewSeriesV(start)
				for i := range chs {
					series[i+1] = telem.NewSeriesV[float32](1)
				}
				Expect(w.Write(frame.NewMulti(
					append(channel.Keys{w.Clocks()[keys[0]]}, keys...),
					series,
				))).To(BeTrue())
				Expect(w.Close()).To(Succeed())
			}
			store(10*telem.SecondTS, a, b)
			hold := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Start:          20 * telem.SecondTS,
				Keys:           channel.Keys{b.Key()},
				ControlSubject: testSubject,
			}))
			store(20*telem.SecondTS, a)
			Expect(hold.Close()).To(Succeed())
		})

		It("Should group channels by the clocks of a time range",
			func(ctx SpecContext) {
				keys := channel.Keys{a.Key(), empty.Key(), b.Key()}
				Expect(framerSvc.ClockGroups(ctx, keys, telem.NewRangeSeconds(10, 11))).
					To(Equal([]channel.Keys{{a.Key(), b.Key()}, {empty.Key()}}))
			})

		It("Should group channels by the clock of their newest sample",
			func(ctx SpecContext) {
				keys := channel.Keys{a.Key(), empty.Key(), b.Key()}
				Expect(framerSvc.LatestClockGroups(ctx, keys)).To(Equal(
					[]channel.Keys{{a.Key()}, {b.Key()}, {empty.Key()}},
				))
			})
	})

	Describe("NewStreamer", func() {
		It("Should stream live writes to resolved channels", func(ctx SpecContext) {
			ch := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Create(ctx, node.DB, channelSvc, &ch)
			keys := []channel.Key{ch.Key()}
			w := MustOpen(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Start:          telem.Now(),
				Keys:           keys,
				ControlSubject: testSubject,
			}))
			s := MustSucceed(framerSvc.NewStreamer(ctx, framer.StreamerConfig{
				Keys:        keys,
				SendOpenAck: true,
			}))
			sCtx, cancel := signal.WithCancel(ctx)
			defer cancel()
			inlet, outlet := confluencetestutil.Attach(s)
			s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			Eventually(outlet.Outlet()).Should(Receive())
			writtenFr := frame.NewUnary(ch.Key(), telem.NewSeriesV[float32](1, 2, 3))
			Expect(w.Write(writtenFr)).To(BeTrue())
			var res framer.StreamerResponse
			Eventually(outlet.Outlet()).Should(Receive(&res))
			Expect(res.Frame.Frame).To(MatchWrittenFrame(writtenFr.Frame))
			inlet.Close()
			Eventually(outlet.Outlet()).Should(BeClosed())
		})

		It("Should return an error if a channel is not found", func(ctx SpecContext) {
			Expect(framerSvc.NewStreamer(ctx, framer.StreamerConfig{
				Keys: []channel.Key{12345},
			})).Error().To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Calculations", func() {
		It("Should give a calculation the alignments of its primary in a stream and "+
			"in a later read of both", func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			cfg := newFramerConfig(ctx, n)
			svc := MustSucceed(framer.OpenService(ctx, cfg))
			DeferClose(svc)
			StartRun(svc.Run)
			create := func() channel.Channel {
				GinkgoHelper()
				ch := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
				}
				Create(ctx, n.DB, cfg.Channel, &ch)
				return ch
			}
			fast, slow := create(), create()
			creator := calctestutil.Creator{
				DB:          n.DB,
				Channel:     cfg.Channel,
				Calculation: cfg.Calculation,
			}
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Float32T,
				Expression: fmt.Sprintf("return %s + %s", fast.Name, slow.Name),
				Primary:    new(fast.Key()),
			}))
			keys := []channel.Key{calc.Key(), fast.Key()}
			s := MustSucceed(svc.NewStreamer(ctx, framer.StreamerConfig{
				Keys:        keys,
				SendOpenAck: true,
			}))
			sCtx, cancel := signal.Isolated()
			defer cancel()
			inlet, outlet := confluencetestutil.Attach(s)
			s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			Eventually(outlet.Outlet()).Should(Receive())
			w := MustSucceed(svc.OpenWriter(ctx, framer.WriterConfig{
				Start:            telem.SecondTS,
				Keys:             channel.Keys{fast.Key(), slow.Key()},
				TimeGroups:       []channel.Keys{{fast.Key()}, {slow.Key()}},
				ControlSubject:   testSubject,
				EnableAutoCommit: new(true),
			}))
			fastClock := w.Clocks()[fast.Key()]
			writeKeys := channel.Keys{
				fastClock,
				fast.Key(),
				w.Clocks()[slow.Key()],
				slow.Key(),
			}
			Expect(w.Write(frame.NewMulti(writeKeys, []telem.Series{
				telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5),
				telem.NewSeriesV[float32](1, 2, 3, 4, 5),
				telem.NewSeriesSecondsTSV(3, 5),
				telem.NewSeriesV[float32](30, 50),
			}))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
			streamed := make(map[channel.Key][]telem.Series)
			for len(streamed[calc.Key()]) == 0 || len(streamed[fast.Key()]) == 0 {
				var res framer.StreamerResponse
				Eventually(outlet.Outlet()).Should(Receive(&res))
				for k, series := range res.Frame.Entries() {
					streamed[k] = append(streamed[k], series)
				}
			}
			inlet.Close()
			Eventually(outlet.Outlet()).Should(BeClosed())
			// Stored data streams in a leading domain and reads back in its stored one,
			// so each read gives the calculation the alignments of its primary. The
			// output starts at the primary's third sample. Both share one clock, so the
			// alignment tells their time series apart.
			Expect(streamed[fast.Key()]).To(HaveLen(1))
			primary := streamed[fast.Key()][0].Alignment.AddSamples(2)
			clock := HaveField("Clock", uint32(fastClock))
			Expect(streamed[calc.Key()]).To(ConsistOf(SatisfyAll(
				MatchSeriesDataV[float32](33, 34, 55),
				HaveField("Alignment", primary),
				clock,
			)))
			Expect(streamed[fastClock]).To(ContainElement(SatisfyAll(
				MatchSeriesData(telem.NewSeriesSecondsTSV(3, 4, 5)),
				HaveField("Alignment", primary),
			)))
			iter := MustSucceed(svc.OpenIterator(ctx, framer.IteratorConfig{
				Keys:   keys,
				Bounds: telem.TimeRangeMax,
			}))
			Expect(iter.SeekFirst()).To(BeTrue())
			Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
			read := iter.Value()
			Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
			Expect(iter.Close()).To(Succeed())
			Expect(read.Get(fast.Key()).Series).To(ConsistOf(
				MatchSeriesDataV[float32](1, 2, 3, 4, 5),
			))
			primary = read.Get(fast.Key()).Series[0].Alignment.AddSamples(2)
			Expect(read.Get(calc.Key()).Series).To(ConsistOf(SatisfyAll(
				MatchSeriesDataV[float32](33, 34, 55),
				HaveField("Alignment", primary),
				clock,
			)))
			Expect(read.Get(fastClock).Series).To(ContainElement(
				HaveField("Alignment", read.Get(fast.Key()).Series[0].Alignment),
			))
		})
	})

	Describe("Control", func() {
		It("Should return each state, and report each transfer until it disconnects",
			func(ctx SpecContext) {
				key := createStored(ctx).Key()
				held := func() []framer.ControlState {
					return lo.Filter(
						framerSvc.ControlStates(),
						func(s framer.ControlState, _ int) bool {
							return s.Resource == key
						},
					)
				}
				open := func() *framer.Writer {
					GinkgoHelper()
					return MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
						ControlSubject: testSubject,
						Keys:           channel.Keys{key},
						Start:          telem.SecondTS,
						Authorities:    []control.Authority{10},
					}))
				}
				var updates []framer.ControlUpdate
				disconnect := framerSvc.OnControlUpdate(
					func(_ context.Context, u framer.ControlUpdate) {
						updates = append(updates, u)
					},
				)
				w := open()
				Expect(held()).To(HaveExactElements(SatisfyAll(
					HaveField("Subject.Name", testSubject.Name),
					HaveField("Authority", control.Authority(10)),
				)))
				state := held()[0]
				Expect(w.Close()).To(Succeed())
				Expect(held()).To(BeEmpty())
				disconnect()
				Expect(open().Close()).To(Succeed())
				Expect(updates).To(HaveExactElements(
					HaveField("Transfers", HaveExactElements(
						control.Transfer[channel.Key]{To: &state},
					)),
					HaveField("Transfers", HaveExactElements(
						control.Transfer[channel.Key]{From: &state},
					)),
				))
			})
	})

	Describe("OnHistoryChange", func() {
		It("Should report a write before the newest samples until it disconnects",
			func(ctx SpecContext) {
				ch := createStored(ctx)
				var changes []framer.HistoryChange
				disconnect := framerSvc.OnHistoryChange(
					func(_ context.Context, c framer.HistoryChange) {
						changes = append(changes, c)
					},
				)
				write(ctx, ch, 20)
				Expect(changes).To(BeEmpty())
				write(ctx, ch, 10)
				disconnect()
				write(ctx, ch, 5)
				tr := (10 * telem.SecondTS).Range(12*telem.SecondTS + 1)
				Expect(changes).To(ConsistOf(
					framer.HistoryChange{
						Key: ch.Key(), TimeRange: tr, Kind: framer.HistoryAdded,
					},
				))
			})
	})

	Describe("ExpireTimeRange", func() {
		It("Should delete the samples outside the times to keep, and report them as "+
			"expired",
			func(ctx SpecContext) {
				ch := createStored(ctx)
				write(ctx, ch, 1)
				write(ctx, ch, 4)
				var changes []framer.HistoryChange
				DeferCleanup(framerSvc.OnHistoryChange(
					func(_ context.Context, c framer.HistoryChange) {
						changes = append(changes, c)
					},
				))
				Expect(framerSvc.ExpireTimeRange(
					ctx,
					channel.Keys{ch.Key()},
					telem.NewRangeSeconds(1, 6),
					telem.NewRangeSeconds(2, 5),
				)).To(Succeed())
				Expect(stored(ctx, ch)).To(Equal([]float32{2, 3, 1, 3}))
				Expect(changes).To(ConsistOf(
					framer.HistoryChange{
						Key:       ch.Key(),
						TimeRange: telem.NewRangeSeconds(1, 2),
						Kind:      framer.HistoryExpired,
					},
					framer.HistoryChange{
						Key:       ch.Key(),
						TimeRange: telem.NewRangeSeconds(5, 6),
						Kind:      framer.HistoryExpired,
					},
				))
			})
	})

	DescribeTable("Should report the kind of a delete for each of many channels",
		func(
			ctx SpecContext,
			del func(
				*framer.Service,
				context.Context,
				channel.Keys,
				telem.TimeRange,
				...telem.TimeRange,
			) error,
			kind cesium.HistoryKind,
		) {
			// A delete takes from at most 500 channels at once.
			chs := make([]channel.Channel, 501)
			for i := range chs {
				chs[i] = channel.Channel{
					Name: UniqueChannelName(), DataType: telem.Float32T,
				}
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &chs)
			})).To(Succeed())
			keys := channel.KeysFromChannels(chs)
			w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Start:          telem.SecondTS,
				Keys:           keys,
				TimeGroups:     []channel.Keys{keys},
				ControlSubject: testSubject,
			}))
			fr := framer.Frame{}.Append(
				w.Clocks()[keys[0]], telem.NewSeriesSecondsTSV(1, 2, 3),
			)
			for _, key := range keys {
				fr = fr.Append(key, telem.NewSeriesV[float32](1, 2, 3))
			}
			Expect(w.Write(fr)).To(BeTrue())
			Expect(w.Close()).To(Succeed())

			var changes []framer.HistoryChange
			DeferCleanup(framerSvc.OnHistoryChange(
				func(_ context.Context, c framer.HistoryChange) {
					changes = append(changes, c)
				},
			))
			tr := telem.NewRangeSeconds(1, 2)
			Expect(del(framerSvc, ctx, keys, tr)).To(Succeed())
			Expect(changes).To(ConsistOf(lo.Map(
				keys,
				func(key channel.Key, _ int) framer.HistoryChange {
					return framer.HistoryChange{Key: key, TimeRange: tr, Kind: kind}
				},
			)))
			Expect(stored(ctx, chs[0])).To(Equal([]float32{2, 3}))
			Expect(stored(ctx, chs[500])).To(Equal([]float32{2, 3}))
		},
		Entry("with DeleteTimeRange",
			(*framer.Service).DeleteTimeRange, framer.HistoryDeleted),
		Entry("with ExpireTimeRange",
			(*framer.Service).ExpireTimeRange, framer.HistoryExpired),
	)

	Describe("DeleteTimeRange", func() {
		It("Should delete samples within the given range", func(ctx SpecContext) {
			ch := createStored(ctx)
			write(ctx, ch, 1)
			Expect(framerSvc.DeleteTimeRange(
				ctx,
				channel.Keys{ch.Key()},
				telem.TimeRangeMax,
			)).To(Succeed())
			iter := MustSucceed(framerSvc.OpenIterator(ctx, framer.IteratorConfig{
				Keys:   channel.Keys{ch.Key()},
				Bounds: telem.TimeRangeMax,
			}))
			Expect(iter.SeekFirst()).To(BeFalse())
			Expect(iter.Close()).To(Succeed())
		})

		DescribeTable("Should keep the samples in the times to keep, and preview the "+
			"others",
			func(ctx SpecContext, keep []telem.TimeRange, left []float32) {
				ch := createStored(ctx)
				keys := channel.Keys{ch.Key()}
				write(ctx, ch, 1)
				write(ctx, ch, 4)
				tr := telem.NewRangeSeconds(1, 6)
				all := []telem.TimeRange{telem.TimeRangeMax}
				whole := MustSucceed(framerSvc.PreviewDelete(
					ctx, keys, telem.TimeRangeMax, nil, nil,
				)).Size
				preview := MustSucceed(
					framerSvc.PreviewDelete(ctx, keys, tr, keep, all),
				)
				Expect(preview.Inside).To(Equal([]telem.Size{preview.Size}))
				Expect(framerSvc.DeleteTimeRange(ctx, keys, tr, keep...)).To(Succeed())
				Expect(stored(ctx, ch)).To(Equal(left))
				after := MustSucceed(framerSvc.PreviewDelete(
					ctx, keys, telem.TimeRangeMax, nil, nil,
				)).Size
				Expect(preview.Size).To(BeNumerically("~", whole-after, 60))
			},
			Entry("with none", nil, []float32{3}),
			Entry("in the middle",
				[]telem.TimeRange{telem.NewRangeSeconds(2, 5)}, []float32{2, 3, 1, 3}),
			Entry(
				"over both ends",
				[]telem.TimeRange{
					telem.NewRangeSeconds(5, 9),
					telem.NewRangeSeconds(0, 2),
				},
				[]float32{1, 2, 3},
			),
			Entry(
				"that overlap",
				[]telem.TimeRange{
					telem.NewRangeSeconds(2, 4),
					telem.NewRangeSeconds(3, 5),
				},
				[]float32{2, 3, 1, 3},
			),
			Entry("that cover all of it",
				[]telem.TimeRange{telem.NewRangeSeconds(0, 9)},
				[]float32{1, 2, 3, 1, 2, 3}),
		)

		It("Should delete nothing when a recording refuses one of the times between "+
			"those to keep", func(ctx SpecContext) {
			ch := createStored(ctx)
			keys := channel.Keys{ch.Key()}
			write(ctx, ch, 1)
			write(ctx, ch, 20)
			write(ctx, ch, 40)
			w := MustOpen(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Start:          10 * telem.SecondTS,
				Keys:           keys,
				ControlSubject: testSubject,
			}))
			Expect(w.Write(frame.NewMulti(
				channel.Keys{w.Clocks()[ch.Key()], ch.Key()},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(10, 11, 12),
					telem.NewSeriesV[float32](4, 5, 6),
				},
			))).To(BeTrue())
			MustCommit(w)
			keep := telem.NewRangeSeconds(35, 36)
			Expect(framerSvc.DeleteTimeRange(ctx, keys, telem.TimeRangeMax, keep)).
				To(MatchError(validate.ErrValidation))
			Expect(stored(ctx, ch)).
				To(Equal([]float32{1, 2, 3, 4, 5, 6, 1, 2, 3, 1, 2, 3}))
		})

		Describe("Of more than 500 channels", func() {
			// size is the most channels that a delete takes from at once.
			const size = 500

			// createMany creates count channels that hold no samples.
			createMany := func(
				ctx SpecContext,
				db *gorp.DB,
				svc *channel.Service,
				count int,
			) []channel.Channel {
				GinkgoHelper()
				chs := make([]channel.Channel, count)
				for i := range chs {
					chs[i] = channel.Channel{
						Name: UniqueChannelName(), DataType: telem.Float32T,
					}
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).CreateMany(ctx, &chs)
				})).To(Succeed())
				return chs
			}

			// record writes a sample to key at each of three seconds from first on
			// through w, and commits.
			record := func(w *framer.Writer, first telem.TimeStamp, keys ...channel.Key) {
				GinkgoHelper()
				fr := frame.NewMulti(
					channel.Keys{w.Clocks()[keys[0]]},
					[]telem.Series{telem.NewSeriesSecondsTSV(first, first+1, first+2)},
				)
				for _, key := range keys {
					fr = fr.Append(key, telem.NewSeriesV[float32](4, 5, 6))
				}
				Expect(w.Write(fr)).To(BeTrue())
				MustCommit(w)
			}

			It("Should delete from 500 channels at a time", func(
				ctx SpecContext,
			) {
				n := testutil.NewNode(ctx)
				cfg := newFramerConfig(ctx, n)
				svc := MustOpen(framer.OpenService(ctx, cfg))
				keys := channel.KeysFromChannels(
					createMany(ctx, n.DB, cfg.Channel, size+1),
				)
				ends := channel.Keys{keys[0], keys[size]}
				w := MustSucceed(svc.OpenWriter(ctx, framer.WriterConfig{
					Start: telem.SecondTS, Keys: ends, ControlSubject: testSubject,
				}))
				record(w, 1, ends...)
				clock := uint32(w.Clocks()[ends[0]])
				Expect(w.Close()).To(Succeed())
				asked := &clocksAsked{}
				n.Framer.SetClocks(asked)
				Expect(svc.DeleteTimeRange(ctx, keys, telem.TimeRangeMax)).To(Succeed())
				Expect(asked.deletes).To(Equal([][]cesium.ChannelKey{{clock}, {clock}}))
				usage := MustSucceed(svc.DiskUsage(ctx, ends))
				Expect(usage.Channels[uint32(ends[0])].Size).To(BeZero())
				Expect(usage.Channels[uint32(ends[1])].Size).To(BeZero())
			})

			It("Should delete nothing when one of the channels does not exist", func(
				ctx SpecContext,
			) {
				chs := createMany(ctx, node.DB, channelSvc, size+2)
				keys := channel.KeysFromChannels(chs)
				write(ctx, chs[0], 1)
				gone := chs[size+1].Key()
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Delete(ctx, gone, false)
				})).To(Succeed())
				err := framerSvc.DeleteTimeRange(ctx, keys, telem.TimeRangeMax)
				Expect(err).To(MatchError(cesium.ErrChannelNotFound))
				Expect(MustBeOK(channel.ErrorKey(err))).To(Equal(gone))
				Expect(stored(ctx, chs[0])).To(Equal([]float32{1, 2, 3}))
			})

			It(
				"Should stop at a channel that refuses, and delete the rest in the same "+
					"call again",
				func(ctx SpecContext) {
					chs := createMany(ctx, node.DB, channelSvc, 2*size+1)
					keys := channel.KeysFromChannels(chs)
					first, held := chs[0], chs[size]
					last := chs[2*size]
					for _, ch := range []channel.Channel{first, held, last} {
						write(ctx, ch, 20)
					}
					w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
						Start:          10 * telem.SecondTS,
						Keys:           channel.Keys{held.Key()},
						ControlSubject: testSubject,
					}))
					record(w, 10, held.Key())
					err := framerSvc.DeleteTimeRange(ctx, keys, telem.TimeRangeMax)
					Expect(err).To(MatchError(validate.ErrValidation))
					Expect(MustBeOK(channel.ErrorKey(err))).To(Equal(held.Key()))
					Expect(stored(ctx, first)).To(BeEmpty())
					Expect(stored(ctx, held)).To(Equal([]float32{4, 5, 6, 1, 2, 3}))
					Expect(stored(ctx, last)).To(Equal([]float32{1, 2, 3}))
					Expect(w.Close()).To(Succeed())
					Expect(framerSvc.DeleteTimeRange(ctx, keys, telem.TimeRangeMax)).
						To(Succeed())
					Expect(stored(ctx, held)).To(BeEmpty())
					Expect(stored(ctx, last)).To(BeEmpty())
				},
			)
		})

		It("Should refuse a time range that ends before it starts", func(
			ctx SpecContext,
		) {
			ch := createStored(ctx)
			keys := channel.Keys{ch.Key()}
			tr, keep := telem.NewRangeSeconds(5, 1), telem.NewRangeSeconds(2, 3)
			Expect(framerSvc.DeleteTimeRange(ctx, keys, tr, keep)).
				To(MatchError(validate.ErrValidation))
			Expect(framerSvc.PreviewDelete(
				ctx, keys, tr, []telem.TimeRange{keep}, nil,
			)).Error().To(MatchError(validate.ErrValidation))
			Expect(framerSvc.DeleteTimeRange(ctx, nil, tr)).
				To(MatchError(validate.ErrValidation))
		})
	})

	Describe("SplitDelete", func() {
		// open opens a service whose DB holds an entry for each of clocks, the time
		// channels of v0.62.
		open := func(ctx SpecContext, clocks channel.Keys) *framer.Service {
			GinkgoHelper()
			n := testutil.NewNode(ctx)
			// The open of the channel service forgets the entries that nothing uses.
			svc := MustOpen(framer.OpenService(ctx, newFramerConfig(ctx, n)))
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				w := gorp.WrapWriter[channel.Key, *channel.RetiredClock](tx)
				for _, key := range clocks {
					if err := w.Set(ctx, &channel.RetiredClock{Key: key}); err != nil {
						return err
					}
				}
				return nil
			})).To(Succeed())
			return svc
		}
		// keysFrom returns count keys from first on.
		keysFrom := func(first, count int) channel.Keys {
			return lo.Times(count, func(i int) channel.Key {
				return channel.Key(first + i)
			})
		}

		DescribeTable(
			"Should return groups of at most 500 channels, with the time "+
				"channels of v0.62 last in groups of their own",
			func(ctx SpecContext, clocks, others int, sizes ...int) {
				timing, data := keysFrom(1, clocks), keysFrom(10_001, others)
				chunks := MustSucceed(open(ctx, timing).
					SplitDelete(ctx, slices.Concat(timing, data)))
				Expect(lo.Map(chunks, func(chunk channel.Keys, _ int) int {
					return len(chunk)
				})).To(Equal(sizes))
				Expect(slices.Concat(chunks...)).To(Equal(slices.Concat(data, timing)))
			},
			Entry("of data channels only", 0, 1001, 500, 500, 1),
			Entry(
				"with room for the time channel in the last group",
				1,
				501,
				500,
				1,
				1,
			),
			Entry("of many time channels", 501, 1, 1, 500, 1),
		)

		DescribeTable(
			"Should return one group of 500 channels or fewer, in their order",
			func(ctx SpecContext, clocks, others int) {
				timing := keysFrom(1, clocks)
				keys := slices.Concat(timing, keysFrom(10_001, others))
				Expect(open(ctx, timing).SplitDelete(ctx, keys)).
					To(Equal([]channel.Keys{keys}))
			},
			Entry("of 500 with a time channel", 1, 499),
			Entry("of none", 0, 0),
		)
	})

	Describe("DiskUsage", func() {
		It("Should return the disk space of each channel and time range", func(
			ctx SpecContext,
		) {
			ch, empty := createStored(ctx), createStored(ctx)
			write(ctx, ch, 1)
			usage := MustSucceed(framerSvc.DiskUsage(
				ctx, channel.Keys{ch.Key(), empty.Key()},
			))
			all := usage.Channels[uint32(ch.Key())]
			Expect(all.Size).To(BeNumerically(">=", 3*telem.Float32T.Density()))
			Expect(all.Stored).To(Equal(
				telem.SecondTS.Range(3*telem.SecondTS + 1),
			))
			Expect(usage.Channels[uint32(empty.Key())]).To(BeZero())
			Expect(usage.Clocks.Size).To(BeNumerically(">", 0))
			usage = MustSucceed(framerSvc.DiskUsage(
				ctx,
				channel.Keys{ch.Key()},
				telem.NewRangeSeconds(0, 9), telem.NewRangeSeconds(8, 9),
			))
			Expect(usage.TimeRanges).To(Equal(
				[]telem.Size{all.Size + usage.Clocks.Size, 0},
			))
		})
	})

	It("Should count the bytes of the samples that a writer stores", func(
		ctx SpecContext,
	) {
		ch := createStored(ctx)
		before := framerSvc.Recorded()
		write(ctx, ch, 1)
		// Three samples, each with a stamp.
		Expect(framerSvc.Recorded() - before).To(Equal(telem.Size(3 * (4 + 8))))
	})

	Describe("DiskSpace", func() {
		It("Should return the space of the disk of the samples", func(ctx SpecContext) {
			store := DeferClose(storagetestutil.OpenLayer(
				GinkgoT().Context(),
				storagetestutil.OnDisk(10*telem.Gigabyte, 4*telem.Gigabyte),
			))
			node := testutil.NewNode(
				ctx,
				distribution.LayerConfig{Storage: store.Layer},
			)
			l := MustOpenContext(layer.Open(ctx, node))
			Expect(MustBeOK(l.Framer.DiskSpace())).To(Equal(storage.DiskSpace{
				Size:    10 * telem.Gigabyte,
				Free:    4 * telem.Gigabyte,
				Reserve: 500 * telem.Megabyte,
			}))
		})

		It("Should know no disk for samples in memory", func() {
			_, ok := framerSvc.DiskSpace()
			Expect(ok).To(BeFalse())
		})
	})
})

// clocksAsked holds the clocks of each delete in storage, and lets none be cut.
type clocksAsked struct{ deletes [][]cesium.ChannelKey }

func (c *clocksAsked) Unheld(
	_ context.Context,
	clocks []cesium.ChannelKey,
) ([]cesium.ChannelKey, error) {
	c.deletes = append(c.deletes, clocks)
	return nil, nil
}
