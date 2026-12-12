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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Service", func() {
	createIndexed := func(ctx SpecContext) (channel.Channel, channel.Channel) {
		GinkgoHelper()
		idxCh := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &idxCh)
		})).To(Succeed())
		dataCh := channel.Channel{
			Name:       UniqueChannelName(),
			DataType:   telem.Float32T,
			LocalIndex: idxCh.LocalKey,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &dataCh)
		})).To(Succeed())
		return idxCh, dataCh
	}

	write := func(ctx SpecContext, idxCh, dataCh channel.Channel) {
		GinkgoHelper()
		w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
			Start:          telem.SecondTS,
			Keys:           []channel.Key{idxCh.Key(), dataCh.Key()},
			ControlSubject: testSubject,
		}))
		Expect(w.Write(frame.NewMulti(
			[]channel.Key{idxCh.Key(), dataCh.Key()},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(1, 2, 3),
				telem.NewSeriesV[float32](1, 2, 3),
			},
		))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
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
			idxCh, dataCh := createIndexed(ctx)
			w := MustOpen(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Start:          telem.SecondTS,
				Keys:           []channel.Key{idxCh.Key(), dataCh.Key()},
				ControlSubject: testSubject,
			}))
			Expect(w.Write(frame.NewMulti(
				[]channel.Key{idxCh.Key(), dataCh.Key()},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(1, 2, 3),
					telem.NewSeriesV[float32](1, 2, 3),
				},
			))).To(BeTrue())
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
			idxCh, dataCh := createIndexed(ctx)
			s := MustSucceed(framerSvc.NewStreamWriter(ctx, framer.WriterConfig{
				Start:          telem.SecondTS,
				Keys:           []channel.Key{idxCh.Key(), dataCh.Key()},
				ControlSubject: testSubject,
			}))
			sCtx, cancel := signal.WithCancel(ctx)
			defer cancel()
			inlet, outlet := confluencetestutil.Attach(s)
			s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			inlet.Inlet() <- framer.WriterRequest{
				Command: framer.WriterCommandWrite,
				Frame: frame.NewMulti(
					[]channel.Key{idxCh.Key(), dataCh.Key()},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(1, 2, 3),
						telem.NewSeriesV[float32](1, 2, 3),
					},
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

	Describe("OpenIterator", func() {
		It("Should iterate over previously written data", func(ctx SpecContext) {
			idxCh, dataCh := createIndexed(ctx)
			write(ctx, idxCh, dataCh)
			iter := MustSucceed(framerSvc.OpenIterator(ctx, framer.IteratorConfig{
				Keys:   []channel.Key{idxCh.Key(), dataCh.Key()},
				Bounds: telem.TimeRangeMax,
			}))
			Expect(iter.SeekFirst()).To(BeTrue())
			Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
			Expect(iter.Value().Get(idxCh.Key()).Series[0]).
				To(MatchWrittenSeries(telem.NewSeriesSecondsTSV(1, 2, 3)))
			Expect(iter.Close()).To(Succeed())
		})
	})

	Describe("NewStreamIterator", func() {
		It(
			"Should stream iteration responses for resolved channels",
			func(ctx SpecContext) {
				idxCh, dataCh := createIndexed(ctx)
				write(ctx, idxCh, dataCh)
				s := MustSucceed(framerSvc.NewStreamIterator(ctx, framer.IteratorConfig{
					Keys:   []channel.Key{idxCh.Key(), dataCh.Key()},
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

	Describe("NewStreamer", func() {
		It("Should stream live writes to resolved channels", func(ctx SpecContext) {
			ch := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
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

	Describe("DeleteTimeRange", func() {
		It("Should delete samples within the given range", func(ctx SpecContext) {
			idxCh, dataCh := createIndexed(ctx)
			write(ctx, idxCh, dataCh)
			Expect(framerSvc.DeleteTimeRange(
				ctx,
				channel.Keys{idxCh.Key(), dataCh.Key()},
				telem.TimeRangeMax,
			)).To(Succeed())
			iter := MustSucceed(framerSvc.OpenIterator(ctx, framer.IteratorConfig{
				Keys:   []channel.Key{idxCh.Key(), dataCh.Key()},
				Bounds: telem.TimeRangeMax,
			}))
			Expect(iter.SeekFirst()).To(BeFalse())
			Expect(iter.Close()).To(Succeed())
		})
	})
})
