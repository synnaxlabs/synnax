// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation_test

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/arc/join"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	calcsvc "github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	calcgraph "github.com/synnaxlabs/synnax/pkg/service/calculation/graph"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/service/framer/streamer"
	framertestutil "github.com/synnaxlabs/synnax/pkg/service/framer/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Calculation", Ordered, func() {
	var (
		c            *calculation.Service
		dist         testutil.Node
		statusSvc    *status.Service
		channelSvc   *channel.Service
		channelGraph *calcgraph.Graph
		serviceCfg   calculation.ServiceConfig
		creator      calctestutil.Creator
		calcSvc      *calcsvc.Service
	)
	createVirtual := func(ctx context.Context, dt telem.DataType) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{Name: UniqueChannelName(), DataType: dt, Virtual: true}
		Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	// createDouble creates an int64 calculation that returns twice base.
	createDouble := func(ctx context.Context, base channel.Channel) channel.Channel {
		GinkgoHelper()
		return MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       UniqueChannelName(),
			DataType:   telem.Int64T,
			Expression: fmt.Sprintf("return %s * 2", base.Name),
		}))
	}
	// flushChanges returns after the Service handles each channel change made before
	// the call: the channel graph notifies one batch at a time.
	flushChanges := func(ctx context.Context) {
		GinkgoHelper()
		name := UniqueChannelName()
		seen := make(chan struct{})
		disconnect := channelGraph.Observe().OnChange(func(
			_ context.Context,
			r calcgraph.Changes,
		) {
			for ch := range r {
				if ch.Value.Name == name {
					close(seen)
				}
			}
		})
		defer disconnect()
		Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &channel.Channel{
				Name:     name,
				DataType: telem.Int64T,
				Virtual:  true,
			})
		})).To(Succeed())
		Eventually(seen).Should(BeClosed())
	}
	createStored := func(ctx context.Context, dt telem.DataType) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{Name: UniqueChannelName(), DataType: dt}
		Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	// startStream streams key until stop, or until the spec ends.
	startStream := func(key channel.Key) (
		outlet confluence.Outlet[streamer.Response],
		stop context.CancelFunc,
	) {
		GinkgoHelper()
		streamer := MustSucceed(dist.Framer.NewStreamer(framer.StreamerConfig{
			Keys:        channel.Keys{key},
			SendOpenAck: new(true),
		}))
		sCtx, cancel := signal.WithCancel(GinkgoT().Context())
		DeferCleanup(cancel)
		_, sOutlet := confluencetestutil.Attach(streamer, 1)
		streamer.Flow(sCtx)
		Eventually(sOutlet.Outlet()).Should(Receive())
		return sOutlet, cancel
	}
	// openStream streams key until the spec ends.
	openStream := func(key channel.Key) confluence.Outlet[streamer.Response] {
		GinkgoHelper()
		outlet, _ := startStream(key)
		return outlet
	}
	// store writes samples to ch in a session of its own, from the stamp first, step
	// apart. It returns once they have passed the relay, so a stream that opens next
	// does not get them.
	store := func(
		ctx context.Context,
		ch channel.Channel,
		samples telem.Series,
		first telem.TimeStamp,
		step telem.TimeSpan,
	) {
		GinkgoHelper()
		stamps := make([]telem.TimeStamp, samples.Len())
		for i := range stamps {
			stamps[i] = first.Add(telem.TimeSpan(i) * step)
		}
		passed, stop := startStream(ch.Key())
		defer stop()
		w := MustSucceed(dist.Framer.OpenWriter(ctx, framer.WriterConfig{
			Start:            first,
			Keys:             channel.Keys{ch.Key()},
			EnableAutoCommit: new(true),
			Sync:             new(true),
			ControlSubject:   testSubject,
		}))
		Expect(w.Write(frame.NewMulti(
			channel.Keys{w.Clocks()[ch.Key()], ch.Key()},
			[]telem.Series{telem.NewSeries(stamps), samples},
		))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		for left := samples.Len(); left > 0; {
			var res streamer.Response
			Eventually(passed.Outlet()).Should(Receive(&res))
			for _, d := range res.Frame.Get(ch.Key()).Series {
				left -= d.Len()
			}
		}
	}
	createBases := func(ctx context.Context, bases *[]channel.Channel) {
		GinkgoHelper()
		Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).CreateMany(ctx, bases)
		})).To(Succeed())
	}
	// eachApart puts each of keys in a time group of its own.
	eachApart := func(keys channel.Keys) []channel.Keys {
		groups := make([]channel.Keys, len(keys))
		for i, key := range keys {
			groups[i] = channel.Keys{key}
		}
		return groups
	}

	// open creates the channels that createBases has not created yet. Its writer puts
	// the keys of baseChannels in the time groups that timeGroups returns. A nil
	// timeGroups gives one group.
	open := func(
		ctx context.Context,
		timeGroups func(channel.Keys) []channel.Keys,
		baseChannels *[]channel.Channel,
		calculations []calctestutil.Calculation,
		streamKeys func([]channel.Channel) channel.Keys,
	) (
		*writer.Writer,
		confluence.Outlet[streamer.Response],
		[]channel.Channel,
		context.CancelFunc,
	) {
		GinkgoHelper()
		if (*baseChannels)[0].Key() == 0 {
			createBases(ctx, baseChannels)
		}
		calcs := MustSucceed(creator.CreateMany(ctx, calculations))
		rm := c.OpenRequestManager()
		Expect(rm.Set(ctx, channel.KeysFromChannels(calcs))).To(Succeed())
		writerKeys := channel.KeysFromChannels(*baseChannels)
		var groups []channel.Keys
		if timeGroups != nil {
			groups = timeGroups(writerKeys)
		}
		// A failed assertion skips the rest of a cleanup, so the streamer is stopped
		// in its own cleanup. A leaked streamer blocks the relay from closing.
		sCtx, cancel := signal.WithCancel(GinkgoT().Context())
		DeferCleanup(cancel)
		w := MustSucceed(serviceCfg.Writer.Open(ctx, writer.Config{
			Start:          1 * telem.SecondTS,
			Keys:           writerKeys,
			TimeGroups:     groups,
			ControlSubject: testSubject,
		}))
		streamer := MustSucceed(
			dist.Framer.NewStreamer(
				framer.StreamerConfig{
					Keys:        streamKeys(calcs),
					SendOpenAck: new(true),
				},
			),
		)
		_, sOutlet := confluencetestutil.Attach(streamer, 1)
		streamer.Flow(sCtx)
		Eventually(sOutlet.Outlet()).Should(Receive())
		return w, sOutlet, calcs, func() {
			Expect(rm.Close()).To(Succeed())
			Expect(w.Close()).To(Succeed())
		}
	}

	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		dist = testutil.NewNode(ctx)
		MustOpen(label.OpenService(ctx, label.ServiceConfig{
			DB: dist.DB,
		}))
		statusSvc = MustOpen(status.OpenService(ctx, status.ServiceConfig{
			DB: dist.DB,
		}))
		groups := MustOpen(group.OpenService(ctx, group.ServiceConfig{
			DB:        dist.DB,
			NameRules: NameRules(),
		}))
		channelSvc = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
			Channel: dist.Channel,
			TS:      dist.Storage.TS,
			Framer:  dist.Framer,
			DB:      dist.DB,
			HostKey: dist.Identity.HostKey,
			Status:  statusSvc,
			Group:   groups,
		}))
		calcSvc = MustOpen(calcsvc.OpenService(ctx, calcsvc.ServiceConfig{
			DB:      dist.DB,
			Channel: channelSvc,
			Framer:  dist.Framer,
		}))
		creator = calctestutil.Creator{
			DB:          dist.DB,
			Channel:     channelSvc,
			Calculation: calcSvc,
		}
		channelGraph = MustOpen(calcgraph.Open(ctx, calcgraph.Config{
			DB:          dist.DB,
			Calculation: calcSvc,
			Channel:     channelSvc,
			Status:      statusSvc,
			Group:       groups,
		}))
		serviceCfg = serviceConfig(dist, framertestutil.Services{
			Status:       statusSvc,
			Channel:      channelSvc,
			Calculation:  calcSvc,
			ChannelGraph: channelGraph,
		})
		c = MustOpen(calculation.OpenService(ctx, serviceCfg))
		StartRun(c.Run)
	})

	Describe("Run", func() {
		var svc *calculation.Service
		BeforeEach(func(ctx SpecContext) {
			svc = MustSucceed(calculation.OpenService(ctx, serviceCfg))
		})
		It("Should start a calculation requested before Run", func(ctx SpecContext) {
			DeferClose(svc)
			previous := c
			c = svc
			DeferCleanup(func() { c = previous })
			bases := []channel.Channel{{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
				Virtual:  true,
			}}
			w, sOutlet, calcs, cancel := open(
				ctx,
				nil,
				&bases,
				[]calctestutil.Calculation{{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: fmt.Sprintf("return %s * 2", bases[0].Name),
				}},
				channel.KeysFromChannels,
			)
			defer cancel()
			StartRun(svc.Run)
			Eventually(func(g Gomega) {
				g.Expect(w.Write(frame.NewUnary(
					bases[0].Key(),
					telem.NewSeriesV[int64](1, 2),
				))).To(BeTrue())
				var res framer.StreamerResponse
				g.Expect(sOutlet.Outlet()).To(Receive(&res))
				g.Expect(
					res.Frame.Get(calcs[0].Key()).Series[0],
				).To(MatchSeriesDataV[int64](2, 4))
			}).Should(Succeed())
		})
		It("Should fail a request after Run returns", func(ctx SpecContext) {
			DeferClose(svc)
			base := createVirtual(ctx, telem.Int64T)
			calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: "return " + base.Name,
			}}))
			stop := StartRun(svc.Run)
			stop()
			rm := svc.OpenRequestManager()
			Expect(rm.Set(ctx, channel.KeysFromChannels(calcs))).
				To(MatchError(ContainSubstring("calculation service stopped")))
			Expect(rm.Close()).To(Succeed())
		})
		It("Should stop running calculations when Run returns", func(ctx SpecContext) {
			DeferClose(svc)
			previous := c
			c = svc
			DeferCleanup(func() { c = previous })
			stop := StartRun(svc.Run)
			bases := []channel.Channel{{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
				Virtual:  true,
			}}
			w, sOutlet, calcs, cancel := open(
				ctx,
				nil,
				&bases,
				[]calctestutil.Calculation{{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: fmt.Sprintf("return %s * 2", bases[0].Name),
				}},
				channel.KeysFromChannels,
			)
			defer cancel()
			Expect(
				w.Write(
					frame.NewUnary(bases[0].Key(), telem.NewSeriesV[int64](1, 2)),
				),
			).To(BeTrue())
			var res framer.StreamerResponse
			Eventually(sOutlet.Outlet()).Should(Receive(&res))
			Expect(
				res.Frame.Get(calcs[0].Key()).Series[0],
			).To(MatchSeriesDataV[int64](2, 4))
			stop()
			Expect(
				w.Write(
					frame.NewUnary(bases[0].Key(), telem.NewSeriesV[int64](3, 4)),
				),
			).To(BeTrue())
			Consistently(sOutlet.Outlet(), 50*time.Millisecond).ShouldNot(Receive())
		})
		It(
			"Should return the cause when a request ends before Run takes it",
			func(ctx SpecContext) {
				DeferClose(svc)
				base := createVirtual(ctx, telem.Int64T)
				calcs := MustSucceed(creator.CreateMany(
					ctx,
					[]calctestutil.Calculation{{
						Name:       UniqueChannelName(),
						DataType:   telem.Int64T,
						Expression: fmt.Sprintf("return %s * 2", base.Name),
					}},
				))
				keys := channel.KeysFromChannels(calcs)
				compiling := make(chan struct{})
				release := make(chan struct{})
				blockOnce := sync.OnceFunc(func() { close(compiling); <-release })
				blocked := MustSucceed(calculation.OpenService(
					ctx,
					serviceCfg,
					calculation.ServiceConfig{
						Compile: func(
							compileCtx context.Context,
							db *gorp.DB,
							cfgs ...compiler.Config,
						) (compiler.Module, error) {
							blockOnce()
							return compiler.Compile(compileCtx, db, cfgs...)
						},
					},
				))
				DeferClose(blocked)
				StartRun(blocked.Run)
				unblock := sync.OnceFunc(func() { close(release) })
				DeferCleanup(unblock)
				held := blocked.OpenRequestManager()
				DeferCleanup(func() { Expect(held.Close()).To(Succeed()) })
				heldErrs := make(chan error, 1)
				go func() { heldErrs <- held.Set(ctx, keys) }()
				Eventually(compiling).Should(BeClosed())
				ended := errors.New("request ended")
				reqCtx, cancelReq := context.WithCancelCause(ctx)
				canceled := blocked.OpenRequestManager()
				canceledErrs := make(chan error, 1)
				go func() { canceledErrs <- canceled.Set(reqCtx, keys) }()
				cancelReq(ended)
				Eventually(canceledErrs).Should(Receive(MatchError(ended)))
				unblock()
				Eventually(heldErrs).Should(Receive(BeNil()))
				Expect(canceled.Close()).To(Succeed())
			},
		)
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

	// statusOwner returns the owner of the status of the calculation that writes
	// output.
	statusOwner := func(ctx context.Context, output channel.Channel) resource.ID {
		GinkgoHelper()
		c := MustSucceed(creator.CalculationOf(ctx, output.Key()))
		return calcsvc.ResourceID(c.Key)
	}

	Describe("Calculation records", func() {
		It("Should run and recompile a calculation that only its record holds", func(
			ctx SpecContext,
		) {
			base := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
				Virtual:  true,
			}
			output := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
				Virtual:  true,
			}
			record := calcsvc.Calculation{
				Expression: fmt.Sprintf("return %s * 2", base.Name),
			}
			Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
				w := channelSvc.NewWriter(tx)
				if err := w.Create(ctx, &base); err != nil {
					return err
				}
				if err := w.Create(ctx, &output); err != nil {
					return err
				}
				record.Output = output.Key()
				return calcSvc.NewWriter(tx).Create(ctx, &record)
			})).To(Succeed())
			rm := c.OpenRequestManager()
			Expect(rm.Set(ctx, channel.Keys{output.Key()})).To(Succeed())
			DeferCleanup(func() { Expect(rm.Close()).To(Succeed()) })
			sCtx, cancel := signal.Isolated()
			DeferCleanup(cancel)
			w := MustSucceed(dist.Framer.OpenWriter(ctx, framer.WriterConfig{
				ControlSubject: testSubject,
				Start:          1 * telem.SecondTS,
				Keys:           channel.Keys{base.Key()},
			}))
			DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
			streamer := MustSucceed(dist.Framer.NewStreamer(framer.StreamerConfig{
				Keys:        channel.Keys{output.Key()},
				SendOpenAck: new(true),
			}))
			_, sOutlet := confluencetestutil.Attach(streamer, 1)
			streamer.Flow(sCtx)
			Eventually(sOutlet.Outlet()).Should(Receive())
			Expect(
				w.Write(
					frame.NewUnary(base.Key(), telem.NewSeriesV[int64](1, 2)),
				),
			).To(BeTrue())
			var res framer.StreamerResponse
			Eventually(sOutlet.Outlet(), 1*time.Second).Should(Receive(&res))
			Expect(res.Frame.Get(output.Key()).Series[0]).
				To(MatchSeriesDataV[int64](2, 4))

			By("Editing the expression of the calculation")
			Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := calcSvc.NewWriter(tx).Apply(
					ctx,
					record.Key,
					calcsvc.NewSetExpressionAction(calcsvc.SetExpressionPayload{
						Expression: fmt.Sprintf("return %s * 3", base.Name),
					}),
				)
				return err
			})).To(Succeed())
			Eventually(func(g Gomega) {
				g.Expect(
					w.Write(
						frame.NewUnary(base.Key(), telem.NewSeriesV[int64](3)),
					),
				).To(BeTrue())
				var res framer.StreamerResponse
				g.Eventually(sOutlet.Outlet(), 200*time.Millisecond).
					Should(Receive(&res))
				g.Expect(res.Frame.Get(output.Key()).Series[0]).
					To(MatchSeriesDataV[int64](9))
			}, 5*time.Second, 10*time.Millisecond).Should(Succeed())
		})
	})

	Describe("Data type changes", func() {
		// writeReopened closes w and writes samples to ch through a new writer: an open
		// writer keeps the data type that it opened with.
		writeReopened := func(
			ctx context.Context,
			w *writer.Writer,
			ch channel.Channel,
			samples telem.Series,
		) {
			GinkgoHelper()
			Expect(w.Close()).To(Succeed())
			reopened := MustSucceed(serviceCfg.Writer.Open(ctx, writer.Config{
				Start:          1 * telem.SecondTS,
				Keys:           channel.Keys{ch.Key()},
				ControlSubject: testSubject,
			}))
			Expect(reopened.Write(frame.NewUnary(ch.Key(), samples))).To(BeTrue())
			Expect(reopened.Close()).To(Succeed())
		}

		It("Should recompile a calculation when a channel it reads changes type", func(
			ctx SpecContext,
		) {
			bases := []channel.Channel{{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
				Virtual:  true,
			}}
			w, sOutlet, calcs, cancel := open(
				ctx,
				nil,
				&bases,
				[]calctestutil.Calculation{{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: fmt.Sprintf("return %s * 2", bases[0].Name),
				}},
				channel.KeysFromChannels,
			)
			defer cancel()
			calcCh := calcs[0]
			Expect(w.Write(frame.NewUnary(
				bases[0].Key(),
				telem.NewSeriesV[int64](1, 2),
			))).To(BeTrue())
			var res framer.StreamerResponse
			Eventually(sOutlet.Outlet()).Should(Receive(&res))
			Expect(res.Frame.Get(calcCh.Key()).Series[0]).
				To(MatchSeriesDataV[int64](2, 4))
			Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := channelSvc.NewWriter(tx).Apply(
					ctx,
					bases[0].Key(),
					channel.NewSetAction(channel.SetPayload{
						Path:  []string{"data_type"},
						Value: telem.Float32T,
					}),
				)
				return err
			})).To(Succeed())
			Eventually(func(g Gomega) {
				var stored channel.Channel
				g.Expect(channelSvc.NewRetrieve().
					Where(channel.MatchKeys(calcCh.Key())).
					Entry(&stored).
					Exec(ctx, dist.DB)).To(Succeed())
				g.Expect(stored.DataType).To(Equal(telem.Float32T))
			}).Should(Succeed())
			flushChanges(ctx)
			writeReopened(ctx, w, bases[0], telem.NewSeriesV[float32](1.5, 2.5))
			Eventually(sOutlet.Outlet()).Should(Receive(&res))
			Expect(res.Frame.Get(calcCh.Key()).Series[0]).
				To(MatchSeriesDataV[float32](3, 5))
		})

		It("Should recompile a calculation whose own type stays the same", func(
			ctx SpecContext,
		) {
			bases := []channel.Channel{{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
				Virtual:  true,
			}}
			w, sOutlet, calcs, cancel := open(
				ctx,
				nil,
				&bases,
				[]calctestutil.Calculation{{
					Name:       UniqueChannelName(),
					Expression: fmt.Sprintf("return %s > 2", bases[0].Name),
				}},
				channel.KeysFromChannels,
			)
			defer cancel()
			before := calcs[0].DataType
			Expect(w.Write(frame.NewUnary(
				bases[0].Key(),
				telem.NewSeriesV[int64](1, 3),
			))).To(BeTrue())
			var res framer.StreamerResponse
			Eventually(sOutlet.Outlet()).Should(Receive(&res))
			Expect(res.Frame.Get(calcs[0].Key()).Series[0].Data).To(Equal([]byte{0, 1}))
			Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := channelSvc.NewWriter(tx).Apply(
					ctx,
					bases[0].Key(),
					channel.NewSetAction(channel.SetPayload{
						Path:  []string{"data_type"},
						Value: telem.Float32T,
					}),
				)
				return err
			})).To(Succeed())
			flushChanges(ctx)
			writeReopened(ctx, w, bases[0], telem.NewSeriesV[float32](1.5, 2.5))
			Eventually(sOutlet.Outlet()).Should(Receive(&res))
			series := res.Frame.Get(calcs[0].Key()).Series[0]
			Expect(series.DataType).To(Equal(before))
			Expect(series.Data).To(Equal([]byte{0, 1}))
		})

		// The slow input holds the samples 10, 20, and 30 from before the change.
		DescribeTable("Should start a calculation on stored samples from before the "+
			"change", func(ctx SpecContext, after []float64, want float64) {
			fast := createStored(ctx, telem.Float64T)
			slow := createStored(ctx, telem.Float32T)
			store(
				ctx,
				fast,
				telem.NewSeriesV[float64](1, 2, 3, 4),
				3600*telem.MillisecondTS,
				100*telem.Millisecond,
			)
			store(
				ctx,
				slow,
				telem.NewSeriesV[float32](10, 20, 30),
				telem.SecondTS,
				telem.Second,
			)
			Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).
					ChangeDataType(ctx, slow.Key(), telem.Float64T)
			})).To(Succeed())
			if len(after) > 0 {
				store(
					ctx,
					slow,
					telem.NewSeries(after),
					4*telem.SecondTS,
					telem.Second,
				)
			}
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Float64T,
				Expression: fmt.Sprintf("return %s + %s", fast.Name, slow.Name),
				Primary:    new(fast.Key()),
			}))
			flushChanges(ctx)
			sOutlet := openStream(calc.Key())
			requests := c.OpenRequestManager()
			defer func() { Expect(requests.Close()).To(Succeed()) }()
			Expect(requests.Set(ctx, channel.Keys{calc.Key()})).To(Succeed())
			store(
				ctx,
				fast,
				telem.NewSeriesV[float64](5),
				4100*telem.MillisecondTS,
				telem.Second,
			)
			var res framer.StreamerResponse
			Eventually(sOutlet.Outlet()).Should(Receive(&res))
			Expect(res.Frame.Get(calc.Key()).Series[0]).To(MatchSeriesDataV(want))
		},
			Entry("and after it", []float64{40.5}, 45.5),
			Entry("and none after it", nil, 35.0),
		)

		It("Should hold the last value of an input through its change", func(
			ctx SpecContext,
		) {
			fast := createStored(ctx, telem.Float64T)
			slow := createStored(ctx, telem.Float32T)
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Float64T,
				Expression: fmt.Sprintf("return %s + f64(%s)", fast.Name, slow.Name),
				Primary:    new(fast.Key()),
			}))
			flushChanges(ctx)
			sOutlet := openStream(calc.Key())
			requests := c.OpenRequestManager()
			defer func() { Expect(requests.Close()).To(Succeed()) }()
			Expect(requests.Set(ctx, channel.Keys{calc.Key()})).To(Succeed())
			store(
				ctx,
				slow,
				telem.NewSeriesV[float32](30),
				telem.SecondTS,
				telem.Second,
			)
			expectNext := func(stamp telem.TimeStamp, value, want float64) {
				GinkgoHelper()
				store(ctx, fast, telem.NewSeriesV(value), stamp, telem.Second)
				var res framer.StreamerResponse
				Eventually(sOutlet.Outlet()).Should(Receive(&res))
				Expect(res.Frame.Get(calc.Key()).Series[0]).To(MatchSeriesDataV(want))
			}
			expectNext(2*telem.SecondTS, 1, 31)
			Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).
					ChangeDataType(ctx, slow.Key(), telem.Float64T)
			})).To(Succeed())
			flushChanges(ctx)
			expectNext(1000*telem.SecondTS, 2, 32)
		})
	})

	Describe("No primary", func() {
		// receive returns the data of the next n values of calc in the stream.
		receive := func(
			out confluence.Outlet[streamer.Response],
			calc channel.Channel,
			n int,
		) []byte {
			GinkgoHelper()
			var got []byte
			for n > 0 {
				var res framer.StreamerResponse
				Eventually(out.Outlet(), 10*time.Second).Should(Receive(&res))
				for _, s := range res.Frame.Get(calc.Key()).Series {
					got = append(got, s.Data...)
					n -= int(s.Len())
				}
			}
			return got
		}

		It("Should give the output of a slow input after a fast one stopped, with no "+
			"further sample", func(ctx SpecContext) {
			fast := createStored(ctx, telem.Float64T)
			slow := createStored(ctx, telem.Float64T)
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Float64T,
				Expression: fmt.Sprintf("return %s + %s", fast.Name, slow.Name),
			}))
			flushChanges(ctx)
			store(
				ctx,
				slow,
				telem.NewSeriesV[float64](100),
				telem.SecondTS,
				telem.Second,
			)
			sOutlet := openStream(calc.Key())
			requests := c.OpenRequestManager()
			Expect(requests.Set(ctx, channel.Keys{calc.Key()})).To(Succeed())
			stopped := time.Now()
			store(
				ctx,
				fast,
				telem.NewSeriesV[float64](1, 2, 3, 4, 5),
				2*telem.SecondTS,
				250*telem.Millisecond,
			)
			Expect(receive(sOutlet, calc, 5)).To(Equal(
				telem.NewSeriesV[float64](101, 102, 103, 104, 105).Data,
			))
			// The fast input could still lead at this stamp, so the output waits until
			// that input has stopped.
			store(
				ctx,
				slow,
				telem.NewSeriesV[float64](200),
				3500*telem.MillisecondTS,
				telem.Second,
			)
			Expect(receive(sOutlet, calc, 1)).To(Equal(
				telem.NewSeriesV[float64](205).Data,
			))
			Expect(time.Since(stopped)).To(BeNumerically(">=", join.Stop.Duration()))
			Expect(requests.Close()).To(Succeed())
		})

		It(
			"Should give live what history has when a calculation of slow inputs waits for "+
				"a named primary",
			func(ctx SpecContext) {
				a := createStored(ctx, telem.Int64T)
				b := createStored(ctx, telem.Int64T)
				trigger := createStored(ctx, telem.Int64T)
				sum := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: fmt.Sprintf("return %s + %s", a.Name, b.Name),
				}))
				flushChanges(ctx)
				total := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: fmt.Sprintf("return %s + %s", sum.Name, trigger.Name),
					Primary:    new(trigger.Key()),
				}))
				flushChanges(ctx)
				sOutlet := openStream(total.Key())
				requests := c.OpenRequestManager()
				Expect(requests.Set(ctx, channel.Keys{total.Key()})).To(Succeed())
				// Each sum has a series of its own, since inputs this slow have no
				// lead.
				stamps := telem.NewSeriesSecondsTSV(2, 4, 6, 8)
				w := MustSucceed(serviceCfg.Writer.Open(ctx, writer.Config{
					Start: 2 * telem.SecondTS,
					Keys:  channel.Keys{a.Key(), b.Key(), trigger.Key()},
					TimeGroups: []channel.Keys{
						{a.Key()}, {b.Key()}, {trigger.Key()},
					},
					EnableAutoCommit: new(true),
					Sync:             new(true),
					ControlSubject:   testSubject,
				}))
				Expect(w.Write(frame.NewMulti(
					channel.Keys{
						w.Clocks()[a.Key()],
						a.Key(),
						w.Clocks()[b.Key()],
						b.Key(),
					},
					[]telem.Series{
						stamps, telem.NewSeriesV[int64](1, 2, 3, 4),
						stamps, telem.NewSeriesV[int64](10, 20, 30, 40),
					},
				))).To(BeTrue())
				Expect(w.Write(frame.NewMulti(
					channel.Keys{w.Clocks()[trigger.Key()], trigger.Key()},
					[]telem.Series{stamps, telem.NewSeriesV[int64](100, 200, 300, 400)},
				))).To(BeTrue())
				want := telem.NewSeriesV[int64](111, 222, 333, 444).Data
				Expect(receive(sOutlet, total, 4)).To(Equal(want))
				Expect(w.Close()).To(Succeed())
				Expect(requests.Close()).To(Succeed())
				iter := MustSucceed(serviceCfg.Iterator.Open(ctx, iterator.Config{
					Keys:   channel.Keys{total.Key()},
					Bounds: telem.TimeRangeMax,
				}))
				Expect(iter.SeekFirst()).To(BeTrue())
				Expect(iter.Next(telem.Minute)).To(BeTrue())
				Expect(DataOf(iter.Value().Get(total.Key()))).To(Equal(want))
				Expect(iter.Close()).To(Succeed())
			},
		)

		It("Should not count an input as stopped while a frame of it waits for a "+
			"calculation that is busy", func(ctx SpecContext) {
			a := createStored(ctx, telem.Int64T)
			b := createStored(ctx, telem.Int64T)
			sum := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: fmt.Sprintf("return %s + %s", a.Name, b.Name),
			}))
			failing := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: fmt.Sprintf("return 1000 / %s + %s", a.Name, sum.Name),
			}))
			flushChanges(ctx)
			// The service saves the status of a failed step before it takes the next
			// frame, so an observer of statuses keeps it busy.
			var (
				busy    = make(chan struct{})
				release = make(chan struct{})
				once    sync.Once
			)
			DeferCleanup(statusSvc.Observe().OnChange(func(
				_ context.Context,
				changes gorp.TxReader[status.Key, *status.Status[any]],
			) {
				for change := range changes {
					if change.Value == nil ||
						change.Value.Message != "Failed to run calculation" {
						continue
					}
					once.Do(func() {
						close(busy)
						<-release
					})
				}
			}))
			outputs := openStream(sum.Key())
			requests := c.OpenRequestManager()
			Expect(
				requests.Set(ctx, channel.Keys{sum.Key(), failing.Key()}),
			).To(Succeed())
			// The samples of b lie half a step after those of a.
			send := func(second int, values ...int64) {
				GinkgoHelper()
				first := telem.TimeStamp(second) * telem.SecondTS
				store(
					ctx,
					b,
					telem.NewSeriesV[int64](100, 200, 300, 400),
					first.Add(125*telem.Millisecond),
					250*telem.Millisecond,
				)
				store(
					ctx,
					a,
					telem.NewSeries(values),
					first,
					250*telem.Millisecond,
				)
			}
			send(1, 1, 2, 3, 4)
			send(2, 5, 6, 7, 0)
			Eventually(busy).Should(BeClosed())
			send(3, 9, 10, 11, 12)
			time.Sleep((join.Stop + 100*telem.Millisecond).Duration())
			close(release)
			// The outputs of the first second depend on what is stored at the open.
			want := telem.NewSeriesV[int64](405, 106, 207, 300, 409, 110, 211, 312).Data
			var got []byte
			for !bytes.HasSuffix(got, telem.NewSeriesV[int64](312).Data) {
				got = append(got, receive(outputs, sum, 1)...)
			}
			Expect(got[max(0, len(got)-len(want)):]).To(Equal(want))
			Expect(requests.Close()).To(Succeed())
		})

		It("Should give the state of two valves at each change of one", func(
			ctx SpecContext,
		) {
			a := createStored(ctx, telem.BooleanT)
			b := createStored(ctx, telem.BooleanT)
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.BooleanT,
				Expression: fmt.Sprintf("return %s or %s", a.Name, b.Name),
			}))
			flushChanges(ctx)
			set := func(ch channel.Channel, second int, open bool) {
				GinkgoHelper()
				store(
					ctx,
					ch,
					telem.NewSeriesV(open),
					telem.TimeStamp(second)*telem.SecondTS,
					telem.Second,
				)
			}
			set(a, 1, false)
			set(b, 1, false)
			sOutlet := openStream(calc.Key())
			requests := c.OpenRequestManager()
			Expect(requests.Set(ctx, channel.Keys{calc.Key()})).To(Succeed())
			for _, change := range []struct {
				ch     channel.Channel
				second int
				open   bool
				want   bool
			}{
				{ch: a, second: 10, open: true, want: true},
				{ch: b, second: 20, open: true, want: true},
				{ch: a, second: 30, open: false, want: true},
				{ch: b, second: 40, open: false, want: false},
			} {
				set(change.ch, change.second, change.open)
				Expect(receive(sOutlet, calc, 1)).To(Equal(
					telem.NewSeriesV(change.want).Data,
				))
			}
			Expect(requests.Close()).To(Succeed())
		})
	})

	Describe("Quiet inputs", func() {
		DescribeTable(
			"Should hold a stored sample that a calculation reads as a string",
			func(ctx SpecContext, sample telem.Series, length int64) {
				number := createStored(ctx, telem.Int64T)
				text := createStored(ctx, sample.DataType)
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
					Expression: fmt.Sprintf(
						"return %s + i64(len(%s))",
						number.Name,
						text.Name,
					),
				}))
				flushChanges(ctx)
				store(ctx, text, sample, telem.SecondTS, telem.Second)
				sOutlet := openStream(calc.Key())
				requests := c.OpenRequestManager()
				Expect(requests.Set(ctx, channel.Keys{calc.Key()})).To(Succeed())
				store(
					ctx,
					number,
					telem.NewSeriesV[int64](100),
					2*telem.SecondTS,
					telem.Second,
				)
				var res framer.StreamerResponse
				Eventually(sOutlet.Outlet()).Should(Receive(&res))
				Expect(res.Frame.Get(calc.Key()).Series).To(ConsistOf(
					MatchSeriesDataV(100 + length),
				))
				Expect(requests.Close()).To(Succeed())
			},
			Entry("text", telem.NewSeriesV("abc"), int64(3)),
			Entry(
				"JSON",
				MustSucceed(telem.NewJSONSeriesV(map[string]int{"a": 1})),
				int64(7),
			),
			Entry("a UUID", telem.NewSeriesV(uuid.New()), int64(36)),
		)

		It(
			"Should give outputs once the primary reaches the oldest loaded sample of an "+
				"input far ahead of it",
			func(ctx SpecContext) {
				slow := createStored(ctx, telem.Float64T)
				dense := createStored(ctx, telem.Float64T)
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Float64T,
					Expression: fmt.Sprintf("return %s + %s", slow.Name, dense.Name),
					Primary:    new(slow.Key()),
				}))
				flushChanges(ctx)
				// A load reads back at most 65,536 samples, which here start after 5 s.
				values := make([]float64, 70_000)
				for i := range values {
					values[i] = float64(i)
				}
				store(
					ctx,
					dense,
					telem.NewSeries(values),
					telem.SecondTS,
					telem.Millisecond,
				)
				sOutlet := openStream(calc.Key())
				requests := c.OpenRequestManager()
				Expect(requests.Set(ctx, channel.Keys{calc.Key()})).To(Succeed())
				push := func(at telem.TimeStamp) {
					GinkgoHelper()
					store(ctx, slow, telem.NewSeriesV(0.5), at, telem.Second)
				}
				push(2 * telem.SecondTS)
				for _, second := range []int{51, 61} {
					push(telem.TimeStamp(second) * telem.SecondTS)
					var res framer.StreamerResponse
					Eventually(sOutlet.Outlet(), 10*time.Second).Should(Receive(&res))
					Expect(res.Frame.Get(calc.Key()).Series).To(ConsistOf(
						MatchSeriesDataV(float64((second-1)*1000) + 0.5),
					))
				}
				Expect(requests.Close()).To(Succeed())
			},
		)

		It("Should hold an offset that two writers set, for a stream opened later and "+
			"after a restart too", func(ctx SpecContext) {
			fast := createStored(ctx, telem.Float64T)
			offset := createStored(ctx, telem.Float64T)
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Float64T,
				Expression: fmt.Sprintf("return %s + %s", fast.Name, offset.Name),
				Primary:    new(fast.Key()),
			}))
			flushChanges(ctx)
			setOffset := func(at telem.TimeStamp, value float64) {
				GinkgoHelper()
				store(ctx, offset, telem.NewSeriesV(value), at, telem.Second)
			}
			// expectEach writes a sample of fast at each of seconds, and expects one
			// output for each that adds held.
			expectEach := func(svc *calculation.Service, held float64, seconds ...int) {
				GinkgoHelper()
				sOutlet := openStream(calc.Key())
				requests := svc.OpenRequestManager()
				Expect(requests.Set(ctx, channel.Keys{calc.Key()})).To(Succeed())
				for _, s := range seconds {
					store(
						ctx,
						fast,
						telem.NewSeriesV(float64(s)),
						telem.TimeStamp(s)*telem.SecondTS,
						telem.Second,
					)
					var res framer.StreamerResponse
					Eventually(sOutlet.Outlet()).Should(Receive(&res))
					Expect(res.Frame.Get(calc.Key()).Series).To(ConsistOf(
						MatchSeriesDataV(float64(s) + held),
					))
				}
				Expect(requests.Close()).To(Succeed())
			}
			setOffset(telem.SecondTS, 0.25)
			expectEach(c, 0.25, 2, 3)
			setOffset(11*telem.SecondTS, 0.5)
			expectEach(c, 0.5, 12, 13, 14, 40, 41, 42, 1000)
			// A day later, on a stream that opens then.
			expectEach(c, 0.5, 86_400, 86_401)
			restarted := MustOpen(
				calculation.OpenService(ctx, serviceCfg),
			)
			StartRun(restarted.Run)
			expectEach(restarted, 0.5, 172_800)
			var st calculation.Status
			Expect(statusSvc.NewRetrieve[struct{}]().
				Where(status.MatchOwners[struct{}](statusOwner(ctx, calc))).
				Entry(&st).
				Exec(ctx, dist.DB)).To(MatchError(query.ErrNotFound))
		})

		It("Should store a warning while an input has no value, and a success at the "+
			"first output", func(ctx SpecContext) {
			fast := createStored(ctx, telem.Float64T)
			offset := createStored(ctx, telem.Float64T)
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Float64T,
				Expression: fmt.Sprintf("return %s + %s", fast.Name, offset.Name),
				Primary:    new(fast.Key()),
			}))
			flushChanges(ctx)
			requests := c.OpenRequestManager()
			defer func() { Expect(requests.Close()).To(Succeed()) }()
			Expect(requests.Set(ctx, channel.Keys{calc.Key()})).To(Succeed())
			setFast := func(second int) {
				GinkgoHelper()
				store(
					ctx,
					fast,
					telem.NewSeriesV(float64(second)),
					telem.TimeStamp(second)*telem.SecondTS,
					telem.Second,
				)
			}
			expectStatus := func(variant status.Variant, message, description string) {
				GinkgoHelper()
				Eventually(func(g Gomega) {
					var st calculation.Status
					g.Expect(statusSvc.NewRetrieve[struct{}]().
						Where(status.MatchOwners[struct{}](statusOwner(ctx, calc))).
						Entry(&st).
						Exec(ctx, dist.DB)).To(Succeed())
					g.Expect(st.Variant).To(Equal(variant))
					g.Expect(st.Message).To(Equal(message))
					g.Expect(st.Description).To(Equal(description))
				}).Should(Succeed())
			}
			for second := range 4 {
				setFast(second + 1)
			}
			expectStatus(status.VariantWarning, "Input has no value", fmt.Sprintf(
				"%s has no value yet, so %s has no output.", offset.Name, calc.Name,
			))
			store(
				ctx,
				offset,
				telem.NewSeriesV(0.5),
				5*telem.SecondTS,
				telem.Second,
			)
			setFast(6)
			expectStatus(status.VariantSuccess, "Calculation running", "")
		})

		Describe("Calculated inputs", func() {
			// create creates a float64 calculation of expression.
			create := func(
				ctx SpecContext,
				primary *channel.Key,
				expression string,
				operations ...calcsvc.Operation,
			) channel.Channel {
				GinkgoHelper()
				return MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Float64T,
					Expression: "return " + expression,
					Primary:    primary,
					Operations: operations,
				}))
			}
			// first writes 5 to input at 5 s and calls after. It returns the first
			// value of calc.
			first := func(
				ctx SpecContext,
				calc, input channel.Channel,
				after func(),
			) float64 {
				GinkgoHelper()
				flushChanges(ctx)
				sOutlet := openStream(calc.Key())
				requests := c.OpenRequestManager()
				defer func() { Expect(requests.Close()).To(Succeed()) }()
				Expect(requests.Set(ctx, channel.Keys{calc.Key()})).To(Succeed())
				store(ctx, input, telem.NewSeriesV(5.0), 5*telem.SecondTS, telem.Second)
				after()
				var res framer.StreamerResponse
				Eventually(sOutlet.Outlet()).Should(Receive(&res))
				series := res.Frame.Get(calc.Key()).Series
				Expect(series).To(HaveLen(1))
				return series[0].ValueAt[float64](0)
			}

			It("Should use the value of a chain from before the stream opened", func(
				ctx SpecContext,
			) {
				fast := createStored(ctx, telem.Float64T)
				offset := createStored(ctx, telem.Float64T)
				doubled := create(ctx, nil, offset.Name+" * 2.0")
				chain := create(ctx, nil, doubled.Name+" * 2.0")
				calc := create(ctx, new(fast.Key()), fast.Name+" + "+chain.Name)
				store(
					ctx,
					offset,
					telem.NewSeriesV(0.25, 0.5),
					telem.SecondTS,
					telem.Second,
				)
				Expect(first(ctx, calc, fast, func() {})).To(Equal(7.0))
			})

			It("Should wait for the next value of a maximum with no window", func(
				ctx SpecContext,
			) {
				fast := createStored(ctx, telem.Float64T)
				offset := createStored(ctx, telem.Float64T)
				largest := create(ctx, nil, offset.Name,
					calcsvc.Operation{Variant: calcsvc.MaxOperation{}})
				calc := create(ctx, new(fast.Key()), fast.Name+" + "+largest.Name)
				store(
					ctx,
					offset,
					telem.NewSeriesV(100.0),
					telem.SecondTS,
					telem.Second,
				)
				Expect(first(ctx, calc, fast, func() {
					store(
						ctx,
						offset,
						telem.NewSeriesV(0.5),
						6*telem.SecondTS,
						telem.Second,
					)
					store(
						ctx,
						fast,
						telem.NewSeriesV(7.0),
						7*telem.SecondTS,
						telem.Second,
					)
				})).To(Equal(7.5))
			})

			It(
				"Should warn that a calculation of a channel with no stored samples has "+
					"no value",
				func(ctx SpecContext) {
					fast := createStored(ctx, telem.Float64T)
					offset := createStored(ctx, telem.Float64T)
					live := createVirtual(ctx, telem.Float64T)
					mixed := create(ctx, new(offset.Key()), offset.Name+" + "+live.Name)
					calc := create(ctx, new(fast.Key()), fast.Name+" + "+mixed.Name)
					store(
						ctx,
						offset,
						telem.NewSeriesV(0.25),
						telem.SecondTS,
						telem.Second,
					)
					flushChanges(ctx)
					requests := c.OpenRequestManager()
					defer func() { Expect(requests.Close()).To(Succeed()) }()
					Expect(requests.Set(ctx, channel.Keys{calc.Key()})).To(Succeed())
					for second := range 5 {
						store(
							ctx,
							fast,
							telem.NewSeriesV(float64(second)),
							telem.TimeStamp(second+5)*telem.SecondTS,
							telem.Second,
						)
					}
					Eventually(func(g Gomega) {
						var st calculation.Status
						g.Expect(statusSvc.NewRetrieve[struct{}]().
							Where(status.MatchOwners[struct{}](statusOwner(ctx, calc))).
							Entry(&st).
							Exec(ctx, dist.DB)).To(Succeed())
						g.Expect(st.Message).To(Equal("Input has no value"))
					}).Should(Succeed())
				},
			)
		})
	})

	Describe("Requests", func() {
		It("Should start a requested channel once a calculation writes it", func(
			ctx SpecContext,
		) {
			base := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
				Virtual:  true,
			}
			output := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
				Virtual:  true,
			}
			Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
				w := channelSvc.NewWriter(tx)
				if err := w.Create(ctx, &base); err != nil {
					return err
				}
				return w.Create(ctx, &output)
			})).To(Succeed())
			rm := c.OpenRequestManager()
			Expect(rm.Set(ctx, channel.Keys{output.Key()})).To(Succeed())
			DeferCleanup(func() { Expect(rm.Close()).To(Succeed()) })
			sCtx, cancel := signal.Isolated()
			DeferCleanup(cancel)
			w := MustSucceed(dist.Framer.OpenWriter(ctx, framer.WriterConfig{
				ControlSubject: testSubject,
				Start:          1 * telem.SecondTS,
				Keys:           channel.Keys{base.Key()},
			}))
			DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
			streamer := MustSucceed(dist.Framer.NewStreamer(framer.StreamerConfig{
				Keys:        channel.Keys{output.Key()},
				SendOpenAck: new(true),
			}))
			_, sOutlet := confluencetestutil.Attach(streamer, 1)
			streamer.Flow(sCtx)
			Eventually(sOutlet.Outlet()).Should(Receive())
			record := calcsvc.Calculation{
				Output:     output.Key(),
				Expression: fmt.Sprintf("return %s * 2", base.Name),
			}
			Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return calcSvc.NewWriter(tx).Create(ctx, &record)
			})).To(Succeed())
			Eventually(func(g Gomega) {
				g.Expect(
					w.Write(
						frame.NewUnary(base.Key(), telem.NewSeriesV[int64](3)),
					),
				).To(BeTrue())
				var res framer.StreamerResponse
				g.Eventually(sOutlet.Outlet(), 200*time.Millisecond).
					Should(Receive(&res))
				g.Expect(res.Frame.Get(output.Key()).Series[0]).
					To(MatchSeriesDataV[int64](6))
			}, 5*time.Second, 10*time.Millisecond).Should(Succeed())
		})
	})

	Describe("Calculation Patterns", func() {
		Specify("Single Virtual Channel as Base", func(ctx SpecContext) {
			bases := []channel.Channel{{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
				Virtual:  true,
			}}
			calculations := []calctestutil.Calculation{{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: fmt.Sprintf("return %s * 2", bases[0].Name),
			}}
			w, sOutlet, calcs, cancel := open(
				ctx,
				nil,
				&bases,
				calculations,
				channel.KeysFromChannels,
			)
			defer cancel()
			baseCh := bases[0]
			calcCh := calcs[0]
			Expect(
				w.Write(
					frame.NewUnary(baseCh.Key(), telem.NewSeriesV[int64](1, 2)),
				),
			).To(BeTrue())
			var res framer.StreamerResponse
			Eventually(sOutlet.Outlet(), 1*time.Second).Should(Receive(&res))
			Expect(res.Frame.KeysSlice()).To(ConsistOf(calcCh.Key()))
			Expect(
				res.Frame.Get(calcCh.Key()).Series[0],
			).To(MatchSeriesDataV[int64](2, 4))
			Consistently(sOutlet.Outlet(), 10*time.Millisecond).ShouldNot(Receive())
		})

		Describe("Two Virtual Channels as Bases", func() {
			var (
				bases        []channel.Channel
				calculations []calctestutil.Calculation
			)
			BeforeEach(func() {
				bases = []channel.Channel{
					{
						Name:     UniqueChannelName(),
						DataType: telem.Int64T,
						Virtual:  true,
					},
					{
						Name:     UniqueChannelName(),
						DataType: telem.Int64T,
						Virtual:  true,
					},
				}
				calculations = []calctestutil.Calculation{
					{
						Name:     UniqueChannelName(),
						DataType: telem.Int64T,
						Expression: fmt.Sprintf(
							"return %s * %s",
							bases[0].Name,
							bases[1].Name,
						),
					},
				}
			})
			Specify("Single Write with Data for Both Channels", func(ctx SpecContext) {
				w, sOutlet, calcs, cancel := open(
					ctx,
					nil,
					&bases,
					calculations,
					channel.KeysFromChannels,
				)
				defer cancel()
				baseCh1 := bases[0]
				baseCh2 := bases[1]
				calcCh := calcs[0]
				Expect(w.Write(frame.NewMulti(
					[]channel.Key{baseCh1.Key(), baseCh2.Key()},
					[]telem.Series{
						telem.NewSeriesV[int64](1, 2),
						telem.NewSeriesV[int64](2, 4),
					},
				))).To(BeTrue())
				var res framer.StreamerResponse
				Eventually(sOutlet.Outlet(), 1*time.Second).Should(Receive(&res))
				Expect(
					res.Frame.KeysSlice(),
				).To(ConsistOf(calcCh.Key()))
				Expect(
					res.Frame.Get(calcCh.Key()).Series[0],
				).To(MatchSeriesDataV[int64](2, 8))
				Consistently(sOutlet.Outlet(), 10*time.Millisecond).ShouldNot(Receive())
			})

			Specify(
				"Two Writes with Data for Individual Channels",
				func(ctx SpecContext) {
					w, sOutlet, calcs, cancel := open(
						ctx,
						nil,
						&bases,
						calculations,
						channel.KeysFromChannels,
					)
					defer cancel()
					baseCh1 := bases[0]
					baseCh2 := bases[1]
					calcCh := calcs[0]
					Expect(
						w.Write(
							frame.NewUnary(
								baseCh1.Key(),
								telem.NewSeriesV[int64](1, 2),
							),
						),
					).To(BeTrue())
					Expect(
						w.Write(
							frame.NewUnary(
								baseCh2.Key(),
								telem.NewSeriesV[int64](2, 4),
							),
						),
					).To(BeTrue())
					var res framer.StreamerResponse
					Eventually(sOutlet.Outlet()).Should(Receive(&res))
					Expect(
						res.Frame.KeysSlice(),
					).To(ConsistOf(calcCh.Key()))
					Expect(
						res.Frame.Get(calcCh.Key()).Series[0],
					).To(MatchSeriesDataV[int64](2, 8))
					Consistently(
						sOutlet.Outlet(),
						10*time.Millisecond,
					).ShouldNot(Receive())
				},
			)
		})

		Specify("Single Data Channel as Base", func(ctx SpecContext) {
			var (
				bases = []channel.Channel{{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
				}}
				calculations = []calctestutil.Calculation{{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: fmt.Sprintf("return %s * 2", bases[0].Name),
				}}
			)
			w, sOutlet, calcs, cancel := open(
				ctx,
				nil,
				&bases,
				calculations,
				channel.KeysFromChannels,
			)
			defer cancel()
			baseCh := bases[0]
			calcCh := calcs[0]
			clock := w.Clocks()[baseCh.Key()]
			Expect(w.Write(frame.NewMulti(
				[]channel.Key{clock, baseCh.Key()},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(1, 2),
					telem.NewSeriesV[int64](1, 2),
				},
			))).To(BeTrue())
			var res framer.StreamerResponse
			Eventually(sOutlet.Outlet(), 1*time.Second).Should(Receive(&res))
			Expect(res.Frame.KeysSlice()).To(ConsistOf(calcCh.Key(), clock))
			Expect(
				res.Frame.Get(calcCh.Key()).Series[0],
			).To(MatchSeriesDataV[int64](2, 4))
			Consistently(sOutlet.Outlet(), 10*time.Millisecond).ShouldNot(Receive())
		})

		Describe("Multiple Data Channels as Base", func() {
			Specify("Shared Clock", func(ctx SpecContext) {
				var (
					bases = []channel.Channel{
						{
							Name:     UniqueChannelName(),
							DataType: telem.Float32T,
						},
						{
							Name:     UniqueChannelName(),
							DataType: telem.Float32T,
						},
					}
					calculations = []calctestutil.Calculation{
						{
							Name:     UniqueChannelName(),
							DataType: telem.Float32T,
							Expression: fmt.Sprintf(
								"return %s * %s",
								bases[0].Name,
								bases[1].Name,
							),
						},
					}
				)
				w, sOutlet, calcs, cancel := open(
					ctx,
					nil,
					&bases,
					calculations,
					channel.KeysFromChannels,
				)
				defer cancel()
				baseCh1 := bases[0]
				baseCh2 := bases[1]
				calcCh := calcs[0]
				Expect(w.Write(frame.NewMulti(
					[]channel.Key{
						w.Clocks()[baseCh1.Key()],
						baseCh1.Key(),
						baseCh2.Key(),
					},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(1, 2),
						telem.NewSeriesV[float32](1, 2),
						telem.NewSeriesV[float32](2, 4),
					},
				))).To(BeTrue())
				var res framer.StreamerResponse
				Eventually(sOutlet.Outlet(), 1*time.Second).Should(Receive(&res))
				Expect(
					res.Frame.Get(calcCh.Key()).Series[0],
				).To(MatchSeriesDataV[float32](2, 8))
			})

			It(
				"Should give an output for each sample of two channels in "+
					"one time group",
				func(ctx SpecContext) {
					bases := []channel.Channel{
						{Name: UniqueChannelName(), DataType: telem.Float32T},
						{Name: UniqueChannelName(), DataType: telem.Float32T},
					}
					Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
					})).To(Succeed())
					calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name:     UniqueChannelName(),
						DataType: telem.Float32T,
						Expression: fmt.Sprintf(
							"return %s - %s",
							bases[0].Name,
							bases[1].Name,
						),
					}))
					flushChanges(ctx)
					sOutlet := openStream(calc.Key())
					requests := c.OpenRequestManager()
					defer func() { Expect(requests.Close()).To(Succeed()) }()
					Expect(requests.Set(ctx, channel.Keys{calc.Key()})).To(Succeed())
					a, b := bases[0].Key(), bases[1].Key()
					w := MustSucceed(serviceCfg.Writer.Open(ctx, writer.Config{
						Start:          telem.SecondTS,
						Keys:           channel.Keys{a, b},
						TimeGroups:     []channel.Keys{{a, b}},
						ControlSubject: testSubject,
					}))
					defer func() { Expect(w.Close()).To(Succeed()) }()
					clock := w.Clocks()[a]
					Expect(w.Clocks()[b]).To(Equal(clock))
					for first := telem.TimeStamp(1); first < 7; first += 3 {
						stamps := telem.NewSeriesSecondsTSV(first, first+1, first+2)
						v := float32(first)
						Expect(w.Write(frame.NewMulti(
							channel.Keys{clock, a, b},
							[]telem.Series{
								stamps,
								telem.NewSeriesV(10*v, 10*v+10, 10*v+20),
								telem.NewSeriesV(v, v+1, v+2),
							},
						))).To(BeTrue())
						var res framer.StreamerResponse
						Eventually(sOutlet.Outlet()).Should(Receive(&res))
						Expect(res.Frame.Get(calc.Key()).Series).To(ConsistOf(
							MatchSeriesDataV(9*v, 9*v+9, 9*v+18),
						))
						Expect(res.Frame.TimeOf(calc.Key()).Series).To(ConsistOf(
							MatchSeriesData(stamps),
						))
					}
				},
			)

			It("Should give an output for each sample of the first frame", func(
				ctx SpecContext,
			) {
				bases := []channel.Channel{
					{Name: UniqueChannelName(), DataType: telem.Float32T},
					{Name: UniqueChannelName(), DataType: telem.Float32T},
				}
				w, sOutlet, calcs, cancel := open(
					ctx,
					nil,
					&bases,
					[]calctestutil.Calculation{{
						Name:     UniqueChannelName(),
						DataType: telem.Float32T,
						Expression: fmt.Sprintf(
							"return %s + %s",
							bases[0].Name,
							bases[1].Name,
						),
					}},
					channel.KeysFromChannels,
				)
				defer cancel()
				const samples = 100
				var (
					stamps = make([]telem.TimeStamp, samples)
					values = make([]float32, samples)
					want   = make([]float32, samples)
				)
				for i := range samples {
					stamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
					values[i], want[i] = float32(i), float32(2*i)
				}
				Expect(w.Write(frame.NewMulti(
					[]channel.Key{
						w.Clocks()[bases[0].Key()], bases[0].Key(), bases[1].Key(),
					},
					[]telem.Series{
						telem.NewSeries(stamps),
						telem.NewSeries(values),
						telem.NewSeries(values),
					},
				))).To(BeTrue())
				var res framer.StreamerResponse
				Eventually(sOutlet.Outlet()).Should(Receive(&res))
				Expect(res.Frame.Get(calcs[0].Key()).Series[0]).
					To(MatchSeriesData(telem.NewSeries(want)))
			})

			Specify("Output takes the clock and stamps of its stored primary", func(
				ctx SpecContext,
			) {
				bases := []channel.Channel{
					{Name: UniqueChannelName(), DataType: telem.Float32T},
					{Name: UniqueChannelName(), DataType: telem.Float32T},
				}
				createBases(ctx, &bases)
				w, sOutlet, calcs, cancel := open(
					ctx,
					eachApart,
					&bases,
					[]calctestutil.Calculation{{
						Name:     UniqueChannelName(),
						DataType: telem.Float32T,
						Expression: fmt.Sprintf(
							"return %s * %s",
							bases[0].Name,
							bases[1].Name,
						),
						Primary: new(bases[0].Key()),
					}},
					func(calcs []channel.Channel) channel.Keys {
						return channel.Keys{calcs[0].Key(), bases[0].Key()}
					},
				)
				defer cancel()
				clock := w.Clocks()[bases[0].Key()]
				Expect(w.Write(frame.NewMulti(
					[]channel.Key{
						clock,
						bases[0].Key(),
						w.Clocks()[bases[1].Key()],
						bases[1].Key(),
					},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(1, 2, 3),
						telem.NewSeriesV[float32](1, 2, 3),
						telem.NewSeriesSecondsTSV(2, 3),
						telem.NewSeriesV[float32](2, 4),
					},
				))).To(BeTrue())
				var primary, out framer.Frame
				for out.Empty() || primary.Empty() {
					var res framer.StreamerResponse
					Eventually(sOutlet.Outlet(), 1*time.Second).Should(Receive(&res))
					if res.Frame.Get(calcs[0].Key()).Len() > 0 {
						out = res.Frame
					} else {
						primary = res.Frame
					}
				}
				Expect(primary.KeysSlice()).
					To(ConsistOf(clock, bases[0].Key()))
				Expect(out.KeysSlice()).To(ConsistOf(calcs[0].Key(), clock))
				// The output starts at the primary's second sample.
				output := out.Get(calcs[0].Key()).Series[0]
				Expect(output).To(MatchSeriesDataV[float32](4, 12))
				Expect(output.Clock).To(Equal(uint32(clock)))
				Expect(output.Alignment).
					To(Equal(primary.Get(clock).Series[0].Alignment.AddSamples(1)))
				stamps := out.Get(clock).Series[0]
				Expect(stamps).To(MatchSeriesData(telem.NewSeriesSecondsTSV(2, 3)))
				Expect(stamps.Clock).To(Equal(uint32(clock)))
				Expect(stamps.Alignment).To(Equal(output.Alignment))
			})

			Specify("Unique Clocks", func(ctx SpecContext) {
				var (
					bases = []channel.Channel{
						{
							Name:     UniqueChannelName(),
							DataType: telem.Float32T,
						},
						{
							Name:     UniqueChannelName(),
							DataType: telem.Float32T,
						},
					}
					calculations = []calctestutil.Calculation{
						{
							Name:     UniqueChannelName(),
							DataType: telem.Float32T,
							Expression: fmt.Sprintf(
								"return %s * %s",
								bases[0].Name,
								bases[1].Name,
							),
						},
					}
				)
				createBases(ctx, &bases)
				calculations[0].Primary = new(bases[0].Key())
				w, sOutlet, calcs, cancel := open(
					ctx,
					eachApart,
					&bases,
					calculations,
					channel.KeysFromChannels,
				)
				defer cancel()
				var (
					baseCh1 = bases[0]
					baseCh2 = bases[1]
					calcCh  = calcs[0]
				)
				Expect(w.Write(frame.NewMulti(
					[]channel.Key{
						w.Clocks()[baseCh1.Key()],
						w.Clocks()[baseCh2.Key()],
						baseCh1.Key(),
						baseCh2.Key(),
					},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(1, 2),
						telem.NewSeriesV(
							500*telem.MillisecondTS,
							1500*telem.MillisecondTS,
						),
						telem.NewSeriesV[float32](1, 2),
						telem.NewSeriesV[float32](2, 4),
					},
				))).To(BeTrue())
				var res framer.StreamerResponse
				Eventually(sOutlet.Outlet(), 1*time.Second).Should(Receive(&res))
				Expect(
					res.Frame.Get(calcCh.Key()).Series[0],
				).To(MatchSeriesDataV[float32](2, 8))
			})

			Specify("Unique Clocks, Separate Writes", func(ctx SpecContext) {
				var (
					bases = []channel.Channel{
						{
							Name:     UniqueChannelName(),
							DataType: telem.Float32T,
						},
						{
							Name:     UniqueChannelName(),
							DataType: telem.Float32T,
						},
					}
					calculations = []calctestutil.Calculation{
						{
							Name:     UniqueChannelName(),
							DataType: telem.Float32T,
							Expression: fmt.Sprintf(
								"return %s * %s",
								bases[0].Name,
								bases[1].Name,
							),
						},
					}
				)
				createBases(ctx, &bases)
				calculations[0].Primary = new(bases[0].Key())
				w, sOutlet, calcs, cancel := open(
					ctx,
					eachApart,
					&bases,
					calculations,
					channel.KeysFromChannels,
				)
				defer cancel()
				var (
					baseCh1 = bases[0]
					baseCh2 = bases[1]
					calcCh  = calcs[0]
				)
				// A live join waits for no input, so the input other than the primary
				// writes first.
				Expect(w.Write(frame.NewMulti(
					[]channel.Key{w.Clocks()[baseCh2.Key()], baseCh2.Key()},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(1, 2),
						telem.NewSeriesV[float32](2, 4),
					},
				))).To(BeTrue())
				Expect(w.Write(frame.NewMulti(
					[]channel.Key{w.Clocks()[baseCh1.Key()], baseCh1.Key()},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(3, 4),
						telem.NewSeriesV[float32](2, 4),
					},
				))).To(BeTrue())
				var res framer.StreamerResponse
				Eventually(sOutlet.Outlet(), 1*time.Second).Should(Receive(&res))
				// At 3s and 4s, the second input holds its sample at 2s.
				Expect(
					res.Frame.Get(calcCh.Key()).Series[0],
				).To(MatchSeriesDataV[float32](8, 16))
			})

			Specify("Unique Clocks, Input Written Before The First Step", func(
				ctx SpecContext,
			) {
				var (
					bases = []channel.Channel{
						{
							Name:     UniqueChannelName(),
							DataType: telem.Float32T,
						},
						{
							Name:     UniqueChannelName(),
							DataType: telem.Float32T,
						},
					}
					calculations = []calctestutil.Calculation{
						{
							Name:     UniqueChannelName(),
							DataType: telem.Float32T,
							Expression: fmt.Sprintf(
								"return %s * %s",
								bases[0].Name,
								bases[1].Name,
							),
						},
					}
				)
				createBases(ctx, &bases)
				calculations[0].Primary = new(bases[0].Key())
				w, sOutlet, calcs, cancel := open(
					ctx,
					eachApart,
					&bases,
					calculations,
					channel.KeysFromChannels,
				)
				defer cancel()
				var (
					baseCh1 = bases[0]
					baseCh2 = bases[1]
					calcCh  = calcs[0]
				)
				// The group streams the inputs once its streamer acks, and its join
				// loads the stored samples of the second input at its first step. These
				// samples arrive between the two, so the join gets them from the load
				// and from the stream, and keeps each once.
				Expect(w.Write(frame.NewMulti(
					[]channel.Key{w.Clocks()[baseCh2.Key()], baseCh2.Key()},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(1, 2),
						telem.NewSeriesV[float32](3, 5),
					},
				))).To(BeTrue())
				Expect(w.Write(frame.NewMulti(
					[]channel.Key{w.Clocks()[baseCh1.Key()], baseCh1.Key()},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(2, 3),
						telem.NewSeriesV[float32](2, 4),
					},
				))).To(BeTrue())
				var res framer.StreamerResponse
				Eventually(sOutlet.Outlet(), 1*time.Second).Should(Receive(&res))
				// At 2s and 3s, the second input holds its sample at 2s.
				Expect(res.Frame.Get(calcCh.Key()).Series).To(HaveLen(1))
				Expect(
					res.Frame.Get(calcCh.Key()).Series[0],
				).To(MatchSeriesDataV[float32](10, 20))
			})
		})

		Describe("Nested Calculations", func() {
			var (
				bases        []channel.Channel
				calculations []calctestutil.Calculation
			)
			BeforeEach(func() {
				calc1Name := UniqueChannelName()
				bases = []channel.Channel{{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
					Virtual:  true,
				}}
				calculations = []calctestutil.Calculation{{
					Name:       calc1Name,
					DataType:   telem.Int64T,
					Expression: fmt.Sprintf("return %s * 2", bases[0].Name),
				}, {
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: fmt.Sprintf("return %s * 2", calc1Name),
				}}
			})
			Specify("Base and Derived Requested", func(ctx SpecContext) {
				w, sOutlet, calcs, cancel := open(
					ctx,
					nil,
					&bases,
					calculations,
					channel.KeysFromChannels,
				)
				defer cancel()
				baseCh := bases[0]
				calcCh := calcs[0]
				calc2Ch := calcs[1]
				Expect(
					w.Write(
						frame.NewUnary(baseCh.Key(), telem.NewSeriesV[int64](1, 2)),
					),
				).To(BeTrue())

				var res framer.StreamerResponse
				Eventually(sOutlet.Outlet(), 1*time.Second).Should(Receive(&res))
				Expect(res.Frame.KeysSlice()).To(ConsistOf(calcCh.Key(), calc2Ch.Key()))
				Expect(
					res.Frame.Get(calcCh.Key()).Series[0],
				).To(MatchSeriesDataV[int64](2, 4))
				Expect(
					res.Frame.Get(calc2Ch.Key()).Series[0],
				).To(MatchSeriesDataV[int64](4, 8))
			})

			Specify(
				"Calculations of Calculations, Base Not Requested",
				func(ctx SpecContext) {
					w, sOutlet, calcs, cancel := open(
						ctx,
						nil,
						&bases,
						calculations,
						func(calcs []channel.Channel) channel.Keys {
							return []channel.Key{calcs[1].Key()}
						},
					)
					defer cancel()
					baseCh := bases[0]
					calc2Ch := calcs[1]
					Expect(
						w.Write(
							frame.NewUnary(
								baseCh.Key(),
								telem.NewSeriesV[int64](1, 2),
							),
						),
					).To(BeTrue())

					var res framer.StreamerResponse
					Eventually(sOutlet.Outlet(), 1*time.Second).Should(Receive(&res))
					Expect(res.Frame.KeysSlice()).
						To(ConsistOf(calc2Ch.Key()))
					Expect(
						res.Frame.Get(calc2Ch.Key()).Series[0],
					).To(MatchSeriesDataV[int64](4, 8))
				},
			)
		})

		Specify("Calculation of Calculations in Separate Groups", func(
			ctx SpecContext,
		) {
			bases := make([]channel.Channel, 5)
			for i := range bases {
				bases[i] = channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
					Virtual:  true,
				}
			}
			sumA, sumB := UniqueChannelName(), UniqueChannelName()
			calculations := []calctestutil.Calculation{
				{
					Name:     sumA,
					DataType: telem.Int64T,
					Expression: fmt.Sprintf(
						"return %s + %s",
						bases[0].Name,
						bases[1].Name,
					),
				},
				{
					Name:     sumB,
					DataType: telem.Int64T,
					Expression: fmt.Sprintf(
						"return %s + %s + %s",
						bases[2].Name,
						bases[3].Name,
						bases[4].Name,
					),
				},
				{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: fmt.Sprintf("return %s + %s", sumA, sumB),
				},
			}
			w, sOutlet, calcs, cancel := open(
				ctx,
				nil,
				&bases,
				calculations,
				func(calcs []channel.Channel) channel.Keys {
					return []channel.Key{calcs[2].Key()}
				},
			)
			defer cancel()
			est := calcs[2]
			for _, v := range []int64{1, 10} {
				series := make([]telem.Series, len(bases))
				for i := range bases {
					series[i] = telem.NewSeriesV(v)
				}
				Expect(w.Write(frame.NewMulti(
					channel.KeysFromChannels(bases),
					series,
				))).To(BeTrue())
				var res framer.StreamerResponse
				Eventually(sOutlet.Outlet(), 1*time.Second).Should(Receive(&res))
				Expect(res.Frame.Get(est.Key()).Series).To(HaveLen(1))
				Expect(res.Frame.Get(est.Key()).Series[0]).
					To(MatchSeriesDataV(5 * v))
				Consistently(sOutlet.Outlet(), 100*time.Millisecond).
					ShouldNot(Receive())
			}
		})

		It(
			"Should keep the state of a calculation when a request replaces it with one "+
				"that reads it",
			func(ctx SpecContext) {
				base := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
					Virtual:  true,
				}
				Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &base)
				})).To(Succeed())
				peak := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: "return " + base.Name,
					Operations: []calcsvc.Operation{{Variant: calcsvc.MaxOperation{}}},
				}))
				doubled := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: "return " + peak.Name + " * 2",
				}))
				rm := c.OpenRequestManager()
				defer func() { Expect(rm.Close()).To(Succeed()) }()
				Expect(rm.Set(ctx, channel.Keys{peak.Key()})).To(Succeed())
				sCtx, cancel := signal.WithCancel(ctx)
				defer cancel()
				w := MustOpen(dist.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:          telem.SecondTS,
					Keys:           channel.Keys{base.Key()},
					ControlSubject: testSubject,
				}))
				streamer := MustSucceed(dist.Framer.NewStreamer(framer.StreamerConfig{
					Keys:        channel.Keys{peak.Key(), doubled.Key()},
					SendOpenAck: new(true),
				}))
				_, sOutlet := confluencetestutil.Attach(streamer, 1)
				streamer.Flow(sCtx)
				Eventually(sOutlet.Outlet()).Should(Receive())
				var res framer.StreamerResponse
				Expect(w.Write(frame.NewUnary(
					base.Key(), telem.NewSeriesV[int64](10),
				))).To(BeTrue())
				Eventually(sOutlet.Outlet()).Should(Receive(&res))
				Expect(res.Frame.Get(peak.Key()).Series).
					To(ConsistOf(MatchSeriesDataV[int64](10)))
				Expect(rm.Set(ctx, channel.Keys{doubled.Key()})).To(Succeed())
				Expect(w.Write(frame.NewUnary(
					base.Key(), telem.NewSeriesV[int64](5),
				))).To(BeTrue())
				Eventually(sOutlet.Outlet()).Should(Receive(&res))
				Expect(res.Frame.Get(doubled.Key()).Series).
					To(ConsistOf(MatchSeriesDataV[int64](20)))
			},
		)

		Describe("Reset Channels", func() {
			var base, sig channel.Channel
			// Requests only calc, writes [10, 20, 30] with the signal off, then [5, 7]
			// with the signal on for the first sample, and expects the max to clear.
			expectReset := func(
				ctx context.Context,
				calc channel.Channel,
				off, on telem.Series,
			) {
				GinkgoHelper()
				rm := c.OpenRequestManager()
				Expect(rm.Set(ctx, channel.Keys{calc.Key()})).To(Succeed())
				sCtx, cancel := signal.WithCancel(ctx)
				defer cancel()
				w := MustSucceed(dist.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:          1 * telem.SecondTS,
					Keys:           channel.Keys{base.Key(), sig.Key()},
					ControlSubject: testSubject,
				}))
				defer func() {
					Expect(rm.Close()).To(Succeed())
					Expect(w.Close()).To(Succeed())
				}()
				strm := MustSucceed(dist.Framer.NewStreamer(framer.StreamerConfig{
					Keys:        channel.Keys{calc.Key()},
					SendOpenAck: new(true),
				}))
				_, sOutlet := confluencetestutil.Attach(strm, 1)
				strm.Flow(sCtx)
				Eventually(sOutlet.Outlet()).Should(Receive())

				keys := []channel.Key{base.Key(), sig.Key()}
				Expect(w.Write(frame.NewMulti(
					keys,
					[]telem.Series{telem.NewSeriesV[int64](10, 20, 30), off},
				))).To(BeTrue())
				var res framer.StreamerResponse
				Eventually(sOutlet.Outlet(), 1*time.Second).Should(Receive(&res))
				Expect(res.Frame.Get(calc.Key()).Series[0]).
					To(MatchSeriesDataV[int64](30))

				Expect(w.Write(frame.NewMulti(
					keys,
					[]telem.Series{telem.NewSeriesV[int64](5, 7), on},
				))).To(BeTrue())
				Eventually(sOutlet.Outlet(), 1*time.Second).Should(Receive(&res))
				Expect(res.Frame.Get(calc.Key()).Series[0]).
					To(MatchSeriesDataV[int64](7))
			}

			BeforeEach(func() {
				base = channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
					Virtual:  true,
				}
			})

			It("Should reset from a virtual boolean channel", func(ctx SpecContext) {
				sig = channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.BooleanT,
					Virtual:  true,
				}
				Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &base)
				})).To(Succeed())
				Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &sig)
				})).To(Succeed())
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: "return " + base.Name,
					Operations: []calcsvc.Operation{{
						Variant: calcsvc.MaxOperation{
							Window: calcsvc.Window{Reset: new(sig.Key())},
						},
					}},
				}))
				expectReset(
					ctx,
					calc,
					telem.NewSeriesV(false, false, false),
					telem.NewSeriesV(true, false),
				)
			})

			It("Should reset from a calculated boolean channel", func(ctx SpecContext) {
				sig = channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Uint8T,
					Virtual:  true,
				}
				Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &base)
				})).To(Succeed())
				Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &sig)
				})).To(Succeed())
				resetCalc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.BooleanT,
					Expression: fmt.Sprintf("return %s != 0", sig.Name),
				}))
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: "return " + base.Name,
					Operations: []calcsvc.Operation{{
						Variant: calcsvc.MaxOperation{
							Window: calcsvc.Window{Reset: new(resetCalc.Key())},
						},
					}},
				}))
				expectReset(
					ctx,
					calc,
					telem.NewSeriesV[uint8](0, 0, 0),
					telem.NewSeriesV[uint8](1, 0),
				)
			})
		})
	})

	Describe("Requests", func() {
		It(
			"Should calculate a source write issued right after the request",
			func(ctx SpecContext) {
				base := createVirtual(ctx, telem.Int64T)
				calc := createDouble(ctx, base)
				w := MustSucceed(dist.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:          telem.Now(),
					Keys:           channel.Keys{base.Key()},
					ControlSubject: testSubject,
				}))
				defer func() { Expect(w.Close()).To(Succeed()) }()
				s := MustSucceed(dist.Framer.NewStreamer(framer.StreamerConfig{
					Keys:        channel.Keys{calc.Key()},
					SendOpenAck: new(true),
				}))
				sCtx, cancel := signal.WithCancel(ctx)
				defer cancel()
				_, outlet := confluencetestutil.Attach(s, 1)
				s.Flow(sCtx)
				Eventually(outlet.Outlet()).Should(Receive())
				rm := c.OpenRequestManager()
				Expect(rm.Set(ctx, channel.Keys{calc.Key()})).To(Succeed())
				defer func() { Expect(rm.Close()).To(Succeed()) }()
				Expect(
					w.Write(
						frame.NewUnary(base.Key(), telem.NewSeriesV[int64](1, 2)),
					),
				).To(BeTrue())
				var res framer.StreamerResponse
				Eventually(outlet.Outlet()).Should(Receive(&res))
				Expect(
					res.Frame.Get(calc.Key()).Series[0],
				).To(MatchSeriesDataV[int64](2, 4))
			},
		)

		It(
			"Should keep a calculation that another request holds when a request "+
				"with a repeated key closes",
			func(ctx SpecContext) {
				base := createVirtual(ctx, telem.Int64T)
				calc := createDouble(ctx, base)
				w := MustSucceed(dist.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:          telem.Now(),
					Keys:           channel.Keys{base.Key()},
					ControlSubject: testSubject,
				}))
				defer func() { Expect(w.Close()).To(Succeed()) }()
				s := MustSucceed(dist.Framer.NewStreamer(framer.StreamerConfig{
					Keys:        channel.Keys{calc.Key()},
					SendOpenAck: new(true),
				}))
				sCtx, cancel := signal.WithCancel(ctx)
				defer cancel()
				_, outlet := confluencetestutil.Attach(s, 1)
				s.Flow(sCtx)
				Eventually(outlet.Outlet()).Should(Receive())
				repeated := c.OpenRequestManager()
				Expect(repeated.Set(ctx, channel.Keys{calc.Key(), calc.Key()})).
					To(Succeed())
				held := c.OpenRequestManager()
				Expect(held.Set(ctx, channel.Keys{calc.Key()})).To(Succeed())
				defer func() { Expect(held.Close()).To(Succeed()) }()
				Expect(repeated.Close()).To(Succeed())
				Expect(
					w.Write(
						frame.NewUnary(base.Key(), telem.NewSeriesV[int64](1, 2)),
					),
				).To(BeTrue())
				var res framer.StreamerResponse
				Eventually(outlet.Outlet()).Should(Receive(&res))
				Expect(
					res.Frame.Get(calc.Key()).Series[0],
				).To(MatchSeriesDataV[int64](2, 4))
			},
		)

		It(
			"Should keep a calculation that another request holds when a rejected "+
				"request closes",
			func(ctx SpecContext) {
				base := createVirtual(ctx, telem.Int64T)
				calc := createDouble(ctx, base)
				var compileFails atomic.Bool
				compileFails.Store(true)
				svc := MustSucceed(calculation.OpenService(
					ctx,
					serviceCfg,
					calculation.ServiceConfig{
						Compile: func(
							compileCtx context.Context,
							db *gorp.DB,
							cfgs ...compiler.Config,
						) (compiler.Module, error) {
							if compileFails.Load() {
								return compiler.Module{}, errors.New("compile failed")
							}
							return compiler.Compile(compileCtx, db, cfgs...)
						},
					},
				))
				defer func() { Expect(svc.Close()).To(Succeed()) }()
				stop := StartRun(svc.Run)
				defer stop()
				w := MustSucceed(dist.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:          telem.Now(),
					Keys:           channel.Keys{base.Key()},
					ControlSubject: testSubject,
				}))
				defer func() { Expect(w.Close()).To(Succeed()) }()
				s := MustSucceed(dist.Framer.NewStreamer(framer.StreamerConfig{
					Keys:        channel.Keys{calc.Key()},
					SendOpenAck: new(true),
				}))
				sCtx, cancel := signal.WithCancel(ctx)
				defer cancel()
				_, outlet := confluencetestutil.Attach(s, 1)
				s.Flow(sCtx)
				Eventually(outlet.Outlet()).Should(Receive())
				rejected := svc.OpenRequestManager()
				Expect(rejected.Set(ctx, channel.Keys{calc.Key()})).To(Succeed())
				compileFails.Store(false)
				held := svc.OpenRequestManager()
				Expect(held.Set(ctx, channel.Keys{calc.Key()})).To(Succeed())
				defer func() { Expect(held.Close()).To(Succeed()) }()
				Expect(rejected.Close()).To(Succeed())
				Expect(
					w.Write(
						frame.NewUnary(base.Key(), telem.NewSeriesV[int64](1, 2)),
					),
				).To(BeTrue())
				var res framer.StreamerResponse
				Eventually(outlet.Outlet()).Should(Receive(&res))
				Expect(
					res.Frame.Get(calc.Key()).Series[0],
				).To(MatchSeriesDataV[int64](2, 4))
			},
		)

		It(
			"Should keep a calculation that another request holds when a request "+
				"that failed to start closes",
			func(ctx SpecContext) {
				healthyBase := createVirtual(ctx, telem.Int64T)
				brokenBase := createVirtual(ctx, telem.Int64T)
				healthy := createDouble(ctx, healthyBase)
				broken := createDouble(ctx, brokenBase)
				svc := MustSucceed(calculation.OpenService(
					ctx,
					serviceCfg,
					calculation.ServiceConfig{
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
					},
				))
				defer func() { Expect(svc.Close()).To(Succeed()) }()
				stop := StartRun(svc.Run)
				defer stop()
				w := MustSucceed(dist.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:          telem.Now(),
					Keys:           channel.Keys{healthyBase.Key()},
					ControlSubject: testSubject,
				}))
				defer func() { Expect(w.Close()).To(Succeed()) }()
				s := MustSucceed(dist.Framer.NewStreamer(framer.StreamerConfig{
					Keys:        channel.Keys{healthy.Key()},
					SendOpenAck: new(true),
				}))
				sCtx, cancel := signal.WithCancel(ctx)
				defer cancel()
				_, outlet := confluencetestutil.Attach(s, 1)
				s.Flow(sCtx)
				Eventually(outlet.Outlet()).Should(Receive())
				held := svc.OpenRequestManager()
				Expect(held.Set(ctx, channel.Keys{healthy.Key()})).To(Succeed())
				defer func() { Expect(held.Close()).To(Succeed()) }()
				moved := svc.OpenRequestManager()
				Expect(moved.Set(ctx, channel.Keys{healthy.Key()})).To(Succeed())
				Expect(moved.Set(ctx, channel.Keys{broken.Key()})).
					To(MatchError(ContainSubstring("failed to open calculator")))
				Expect(moved.Close()).To(Succeed())
				Expect(
					w.Write(frame.NewUnary(
						healthyBase.Key(),
						telem.NewSeriesV[int64](1, 2),
					)),
				).To(BeTrue())
				var res framer.StreamerResponse
				Eventually(outlet.Outlet()).Should(Receive(&res))
				Expect(
					res.Frame.Get(healthy.Key()).Series[0],
				).To(MatchSeriesDataV[int64](2, 4))
			},
		)

		It(
			"Should start the waiting request of a calculation that another "+
				"calculation reads when the calculation is created again",
			func(ctx SpecContext) {
				base := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
					Virtual:  true,
				}
				Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &base)
				})).To(Succeed())
				output := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: fmt.Sprintf("return %s * 2", base.Name),
				}))
				dependent := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: fmt.Sprintf("return %s + 1", output.Name),
				}))
				tripled := fmt.Sprintf("return %s * 3", base.Name)
				var (
					rejected  = make(chan struct{}, 1)
					recreated = make(chan struct{}, 1)
				)
				// The dependent compiles only while a calculation writes output, so
				// the graph keeps output as its dependency while output has none.
				svc := MustSucceed(calculation.OpenService(
					ctx,
					serviceCfg,
					calculation.ServiceConfig{
						Compile: func(
							compileCtx context.Context,
							db *gorp.DB,
							cfgs ...compiler.Config,
						) (compiler.Module, error) {
							key := cfgs[0].Channel.Key()
							if key == dependent.Key() {
								calcs, err := calcSvc.Outputs(
									compileCtx,
									db,
									output.Key(),
								)
								if err != nil {
									return compiler.Module{}, err
								}
								if _, ok := calcs[output.Key()]; !ok {
									select {
									case rejected <- struct{}{}:
									default:
									}
									return compiler.Module{}, errors.New(
										"compile failed",
									)
								}
							}
							if key == output.Key() &&
								cfgs[0].Calculation.Expression == tripled {
								select {
								case recreated <- struct{}{}:
								default:
								}
							}
							return compiler.Compile(compileCtx, db, cfgs...)
						},
					},
				))
				defer func() { Expect(svc.Close()).To(Succeed()) }()
				stop := StartRun(svc.Run)
				defer stop()
				w := MustSucceed(dist.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:          telem.Now(),
					Keys:           channel.Keys{base.Key()},
					ControlSubject: testSubject,
				}))
				defer func() { Expect(w.Close()).To(Succeed()) }()
				s := MustSucceed(dist.Framer.NewStreamer(framer.StreamerConfig{
					Keys:        channel.Keys{output.Key()},
					SendOpenAck: new(true),
				}))
				sCtx, cancel := signal.Isolated()
				defer cancel()
				_, outlet := confluencetestutil.Attach(s, 1)
				s.Flow(sCtx)
				Eventually(outlet.Outlet()).Should(Receive())
				reader := svc.OpenRequestManager()
				Expect(reader.Set(ctx, channel.Keys{dependent.Key()})).To(Succeed())
				held := svc.OpenRequestManager()
				Expect(held.Set(ctx, channel.Keys{output.Key()})).To(Succeed())
				defer func() { Expect(held.Close()).To(Succeed()) }()
				record := MustSucceed(
					calcSvc.Outputs(ctx, dist.DB, output.Key()),
				)[output.Key()]
				Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return calcSvc.NewWriter(tx).Delete(ctx, record.Key)
				})).To(Succeed())
				Eventually(rejected).Should(Receive())
				Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return calcSvc.NewWriter(tx).Create(ctx, &calcsvc.Calculation{
						Output:     output.Key(),
						Expression: tripled,
					})
				})).To(Succeed())
				Eventually(recreated).Should(Receive())
				Expect(reader.Close()).To(Succeed())
				Eventually(func(g Gomega) {
					g.Expect(w.Write(
						frame.NewUnary(base.Key(), telem.NewSeriesV[int64](1, 2)),
					)).To(BeTrue())
					var res framer.StreamerResponse
					g.Eventually(outlet.Outlet(), 200*time.Millisecond).
						Should(Receive(&res))
					g.Expect(res.Frame.Get(output.Key()).Series[0]).
						To(MatchSeriesDataV[int64](3, 6))
				}, 5*time.Second, 10*time.Millisecond).Should(Succeed())
			},
		)
	})

	Describe("Rejected Requests", func() {
		var (
			base       channel.Channel
			calc       channel.Channel
			svc        *calculation.Service
			w          *framer.Writer
			outlet     confluence.Outlet[streamer.Response]
			compileErr atomic.Pointer[error]
			compiles   atomic.Int32
			failures   atomic.Int32
		)
		// setUp opens a service whose compiles fail with compileErr, a writer to base,
		// and a streamer of calc. Each spec calls it, as the writer closes with the
		// context that opens it.
		setUp := func(ctx context.Context) {
			GinkgoHelper()
			base = createVirtual(ctx, telem.Int64T)
			calc = createDouble(ctx, base)
			failed := errors.New("compile failed")
			compileErr.Store(&failed)
			compiles.Store(0)
			failures.Store(0)
			svc = MustOpen(
				calculation.OpenService(ctx, serviceCfg, calculation.ServiceConfig{
					Compile: func(
						compileCtx context.Context,
						db *gorp.DB,
						cfgs ...compiler.Config,
					) (compiler.Module, error) {
						compiles.Add(1)
						if err := compileErr.Load(); err != nil {
							failures.Add(1)
							return compiler.Module{}, *err
						}
						return compiler.Compile(compileCtx, db, cfgs...)
					},
				}),
			)
			StartRun(svc.Run)
			w = MustOpen(dist.Framer.OpenWriter(ctx, framer.WriterConfig{
				Start:          telem.Now(),
				Keys:           channel.Keys{base.Key()},
				ControlSubject: testSubject,
			}))
			s := MustSucceed(dist.Framer.NewStreamer(framer.StreamerConfig{
				Keys:        channel.Keys{calc.Key()},
				SendOpenAck: new(true),
			}))
			sCtx, cancel := signal.Isolated()
			DeferCleanup(cancel)
			_, outlet = confluencetestutil.Attach(s, 1)
			s.Flow(sCtx)
			Eventually(outlet.Outlet()).Should(Receive())
		}
		// request opens a request for calc that the graph rejects.
		request := func(ctx context.Context) *calculation.RequestManager {
			GinkgoHelper()
			rm := svc.OpenRequestManager()
			Expect(rm.Set(ctx, channel.Keys{calc.Key()})).To(Succeed())
			return rm
		}
		setExpression := func(ctx context.Context, expression string) {
			GinkgoHelper()
			record := MustSucceed(calcSvc.Outputs(ctx, dist.DB, calc.Key()))[calc.Key()]
			Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := calcSvc.NewWriter(tx).Apply(
					ctx,
					record.Key,
					calcsvc.NewSetExpressionAction(calcsvc.SetExpressionPayload{
						Expression: expression,
					}),
				)
				return err
			})).To(Succeed())
		}
		// expectOutput waits until a write of in to base gives out on calc.
		expectOutput := func(in, out int64) {
			GinkgoHelper()
			Eventually(func(g Gomega) {
				g.Expect(w.Write(
					frame.NewUnary(base.Key(), telem.NewSeriesV(in)),
				)).To(BeTrue())
				var res framer.StreamerResponse
				g.Eventually(outlet.Outlet(), 200*time.Millisecond).
					Should(Receive(&res))
				g.Expect(res.Frame.Get(calc.Key()).Series[0]).
					To(MatchSeriesDataV(out))
			}, 5*time.Second, 10*time.Millisecond).Should(Succeed())
		}
		// expectStopped waits until a write to base gives nothing on calc.
		expectStopped := func() {
			GinkgoHelper()
			Eventually(func(g Gomega) {
				g.Expect(w.Write(
					frame.NewUnary(base.Key(), telem.NewSeriesV[int64](1)),
				)).To(BeTrue())
				g.Consistently(outlet.Outlet(), 100*time.Millisecond).
					ShouldNot(Receive())
			}, 5*time.Second).Should(Succeed())
		}

		It(
			"Should start a rejected request when a change fixes the calculation",
			func(ctx SpecContext) {
				setUp(ctx)
				rm := request(ctx)
				DeferCleanup(func() { Expect(rm.Close()).To(Succeed()) })
				compileErr.Store(nil)
				setExpression(ctx, fmt.Sprintf("return %s * 3", base.Name))
				expectOutput(1, 3)
			},
		)

		It(
			"Should start a rejected request when a retry compiles the calculation",
			func(ctx SpecContext) {
				setUp(ctx)
				rm := request(ctx)
				DeferCleanup(func() { Expect(rm.Close()).To(Succeed()) })
				changed := resolver.ErrLookupsChanged
				compileErr.Store(&changed)
				// retried schedules a retry, and its close leaves only the rejected
				// request for the retry to start.
				retried := svc.OpenRequestManager()
				Expect(retried.Set(ctx, channel.Keys{calc.Key()})).To(Succeed())
				Expect(retried.Close()).To(Succeed())
				compileErr.Store(nil)
				expectOutput(1, 2)
			},
		)

		It(
			"Should stop the calculation once each request that a fix started closes",
			func(ctx SpecContext) {
				setUp(ctx)
				first, second := request(ctx), request(ctx)
				compileErr.Store(nil)
				setExpression(ctx, fmt.Sprintf("return %s * 3", base.Name))
				expectOutput(1, 3)
				Expect(first.Close()).To(Succeed())
				expectOutput(2, 6)
				Expect(second.Close()).To(Succeed())
				expectStopped()
			},
		)

		It(
			"Should keep one rejected request and report the new error when a change "+
				"fails again",
			func(ctx SpecContext) {
				setUp(ctx)
				rm := request(ctx)
				again := errors.New("compile failed again")
				compileErr.Store(&again)
				setExpression(ctx, fmt.Sprintf("return %s * 3", base.Name))
				owner := statusOwner(ctx, calc)
				Eventually(func(g Gomega) {
					var st calculation.Status
					g.Expect(statusSvc.NewRetrieve[struct{}]().
						Where(status.MatchOwners[struct{}](owner)).
						Entry(&st).
						Exec(ctx, dist.DB)).To(Succeed())
					g.Expect(st.Message).To(Equal("Failed to request calculation"))
					g.Expect(st.Description).To(ContainSubstring(again.Error()))
				}).Should(Succeed())
				compileErr.Store(nil)
				setExpression(ctx, fmt.Sprintf("return %s * 4", base.Name))
				expectOutput(1, 4)
				Expect(rm.Close()).To(Succeed())
				expectStopped()
			},
		)

		It(
			"Should compile a calculation that fails again once for all of its "+
				"rejected requests",
			func(ctx SpecContext) {
				setUp(ctx)
				requests := []*calculation.RequestManager{
					request(ctx),
					request(ctx),
					request(ctx),
				}
				DeferCleanup(func() {
					for _, rm := range requests {
						Expect(rm.Close()).To(Succeed())
					}
				})
				Eventually(failures.Load).Should(BeEquivalentTo(len(requests)))
				failures.Store(0)
				again := errors.New("compile failed again")
				compileErr.Store(&again)
				setExpression(ctx, fmt.Sprintf("return %s * 3", base.Name))
				Eventually(failures.Load).Should(BeEquivalentTo(1))
				Consistently(failures.Load, 200*time.Millisecond).
					Should(BeEquivalentTo(1))
			},
		)

		It(
			"Should start a rejected request for a calculation that reads the fixed "+
				"one through another calculation",
			func(ctx SpecContext) {
				setUp(ctx)
				middle := createDouble(ctx, calc)
				top := createDouble(ctx, middle)
				s := MustSucceed(dist.Framer.NewStreamer(framer.StreamerConfig{
					Keys:        channel.Keys{top.Key()},
					SendOpenAck: new(true),
				}))
				sCtx, cancel := signal.Isolated()
				DeferCleanup(cancel)
				_, topOutlet := confluencetestutil.Attach(s, 1)
				s.Flow(sCtx)
				Eventually(topOutlet.Outlet()).Should(Receive())
				rm := svc.OpenRequestManager()
				Expect(rm.Set(ctx, channel.Keys{top.Key()})).To(Succeed())
				DeferCleanup(func() { Expect(rm.Close()).To(Succeed()) })
				compileErr.Store(nil)
				setExpression(ctx, fmt.Sprintf("return %s * 3", base.Name))
				Eventually(func(g Gomega) {
					g.Expect(w.Write(
						frame.NewUnary(base.Key(), telem.NewSeriesV[int64](1)),
					)).To(BeTrue())
					var res framer.StreamerResponse
					g.Eventually(topOutlet.Outlet(), 200*time.Millisecond).
						Should(Receive(&res))
					g.Expect(res.Frame.Get(top.Key()).Series[0]).
						To(MatchSeriesDataV[int64](12))
				}, 5*time.Second, 10*time.Millisecond).Should(Succeed())
			},
		)

		// reported returns the stored status of ch.
		reported := func(
			ctx context.Context,
			ch channel.Channel,
		) (calculation.Status, error) {
			GinkgoHelper()
			var st calculation.Status
			owner := statusOwner(ctx, ch)
			err := statusSvc.NewRetrieve[struct{}]().
				Where(status.MatchOwners[struct{}](owner)).
				Entry(&st).
				Exec(ctx, dist.DB)
			return st, err
		}

		// edit sets the expression of the calculation that writes ch.
		edit := func(ctx context.Context, ch channel.Channel, expression string) {
			GinkgoHelper()
			Expect(creator.Apply(
				ctx,
				ch.Key(),
				calcsvc.NewSetExpressionAction(calcsvc.SetExpressionPayload{
					Expression: expression,
				}),
			)).To(Succeed())
		}

		// refuseEdit requests calc and a reader of it, then saves an edit of calc that
		// the reader cannot compile with. It returns the reader and its requests.
		refuseEdit := func(
			ctx context.Context,
		) (channel.Channel, *calculation.RequestManager) {
			GinkgoHelper()
			setUp(ctx)
			compileErr.Store(nil)
			reader := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				Expression: "return i64(1) + " + calc.Name,
			}))
			rm, reading := request(ctx), svc.OpenRequestManager()
			DeferCleanup(func() { Expect(rm.Close()).To(Succeed()) })
			Expect(reading.Set(ctx, channel.Keys{reader.Key()})).To(Succeed())
			expectOutput(1, 2)
			// The reader cannot add an int64 and the float64 that calc now writes.
			setExpression(ctx, fmt.Sprintf("return f64(%s) * 3.0", base.Name))
			Eventually(reported, 5*time.Second).WithContext(ctx).WithArguments(calc).
				Should(HaveField("Message", "Failed to compile calculation"))
			return reader, reading
		}
		// expectEdited waits until calc gives the output of the edit of refuseEdit.
		expectEdited := func() {
			GinkgoHelper()
			Eventually(func(g Gomega) {
				g.Expect(w.Write(
					frame.NewUnary(base.Key(), telem.NewSeriesV[int64](1)),
				)).To(BeTrue())
				var res framer.StreamerResponse
				g.Eventually(outlet.Outlet(), 200*time.Millisecond).
					Should(Receive(&res))
				g.Expect(res.Frame.Get(calc.Key()).Series[0]).
					To(MatchSeriesDataV(3.0))
			}, 5*time.Second, 10*time.Millisecond).Should(Succeed())
		}

		DescribeTable(
			"Should take an edit that a reader refused once the reader",
			func(
				ctx SpecContext,
				release func(context.Context, channel.Channel, *calculation.RequestManager),
			) {
				reader, reading := refuseEdit(ctx)
				release(ctx, reader, reading)
				expectEdited()
				Expect(reading.Close()).To(Succeed())
			},
			Entry("stops", func(
				ctx context.Context,
				_ channel.Channel,
				reading *calculation.RequestManager,
			) {
				Expect(reading.Set(ctx, nil)).To(Succeed())
			}),
			Entry("no longer reads it", func(
				ctx context.Context,
				reader channel.Channel,
				_ *calculation.RequestManager,
			) {
				edit(ctx, reader, "return "+base.Name)
			}),
		)

		It(
			"Should not compile a refused request again for a change that it does not "+
				"read",
			func(ctx SpecContext) {
				setUp(ctx)
				rm := request(ctx)
				DeferCleanup(func() { Expect(rm.Close()).To(Succeed()) })
				Eventually(failures.Load).Should(BeEquivalentTo(1))
				createDouble(ctx, createVirtual(ctx, telem.Int64T))
				Consistently(failures.Load, 200*time.Millisecond).
					Should(BeEquivalentTo(1))
			},
		)

		DescribeTable(
			"Should take an edit refused for a cycle once the calculation between",
			func(
				ctx SpecContext,
				release func(
					ctx context.Context,
					middle, top channel.Channel,
					reading *calculation.RequestManager,
				),
			) {
				setUp(ctx)
				compileErr.Store(nil)
				create := func(expression string) channel.Channel {
					GinkgoHelper()
					return MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name:       UniqueChannelName(),
						Expression: expression,
					}))
				}
				middle := create("return " + calc.Name)
				top := create("return i64(1) + " + middle.Name)
				rm, reading := request(ctx), svc.OpenRequestManager()
				DeferCleanup(func() { Expect(rm.Close()).To(Succeed()) })
				Expect(reading.Set(ctx, channel.Keys{top.Key()})).To(Succeed())
				expectOutput(1, 2)
				failed := HaveField("Message", "Failed to compile calculation")
				// The graph keeps the middle that reads calc, since top cannot compile
				// with the new one. So the edit of calc closes a cycle in the graph,
				// and none in the store.
				edit(ctx, middle, fmt.Sprintf("return f64(%s)", base.Name))
				Eventually(reported, 5*time.Second).WithContext(ctx).
					WithArguments(middle).Should(failed)
				setExpression(ctx, fmt.Sprintf("return i64(%s) + 4", middle.Name))
				Eventually(reported, 5*time.Second).WithContext(ctx).
					WithArguments(calc).Should(failed)
				release(ctx, middle, top, reading)
				expectOutput(1, 5)
				Expect(reading.Close()).To(Succeed())
			},
			Entry("stops", func(
				ctx context.Context,
				_, _ channel.Channel,
				reading *calculation.RequestManager,
			) {
				Expect(reading.Set(ctx, nil)).To(Succeed())
			}),
			// The edit of top lets the graph take the one of middle, and only that lets
			// it take the one of calc.
			Entry("changes", func(
				ctx context.Context,
				middle, top channel.Channel,
				_ *calculation.RequestManager,
			) {
				edit(ctx, top, "return f64(1) + "+middle.Name)
			}),
		)

		It(
			"Should report an edit when the group of the calculation cannot start",
			func(ctx SpecContext) {
				setUp(ctx)
				compileErr.Store(nil)
				sibling := createDouble(ctx, base)
				rm := svc.OpenRequestManager()
				Expect(rm.Set(ctx, channel.Keys{calc.Key(), sibling.Key()})).
					To(Succeed())
				DeferCleanup(func() { Expect(rm.Close()).To(Succeed()) })
				expectOutput(1, 2)
				Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Delete(ctx, sibling.Key(), false)
				})).To(Succeed())
				setExpression(ctx, fmt.Sprintf("return %s * 3", base.Name))
				Eventually(reported, 5*time.Second).WithContext(ctx).
					WithArguments(calc).
					Should(HaveField("Message", "Failed to start calculation"))
			},
		)

		It(
			"Should not compile a refused request again when a plot of a channel that "+
				"it reads opens or closes",
			func(ctx SpecContext) {
				setUp(ctx)
				open := func(key channel.Key) *calculation.RequestManager {
					GinkgoHelper()
					rm := svc.OpenRequestManager()
					DeferCleanup(func() { Expect(rm.Close()).To(Succeed()) })
					Expect(rm.Set(ctx, channel.Keys{key})).To(Succeed())
					return rm
				}
				readers := channel.Keys{
					createDouble(ctx, calc).Key(),
					createDouble(ctx, base).Key(),
				}
				flushChanges(ctx)
				open(readers[0])
				open(readers[1])
				Expect(compiles.Load()).To(BeEquivalentTo(2))
				compileErr.Store(nil)
				By("Starting a calculation")
				open(calc.Key())
				Expect(compiles.Load()).To(BeEquivalentTo(3))
				By("Requesting a calculation that runs")
				second := open(calc.Key())
				Expect(compiles.Load()).To(BeEquivalentTo(3))
				By("Requesting a channel that no calculation writes")
				plain := open(base.Key())
				Expect(compiles.Load()).To(BeEquivalentTo(3))
				By("Releasing a calculation that still runs")
				Expect(second.Set(ctx, nil)).To(Succeed())
				Expect(compiles.Load()).To(BeEquivalentTo(3))
				By("Releasing a channel that no calculation writes")
				Expect(plain.Set(ctx, nil)).To(Succeed())
				Expect(compiles.Load()).To(BeEquivalentTo(3))
			},
		)
	})

	Describe("Cancelled Requests", func() {
		It(
			"Should keep a running calculation when a request that joins its group "+
				"is cancelled",
			func(ctx SpecContext) {
				base := createVirtual(ctx, telem.Int64T)
				calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
					{
						Name:       UniqueChannelName(),
						DataType:   telem.Int64T,
						Expression: fmt.Sprintf("return %s * 2", base.Name),
					},
					{
						Name:       UniqueChannelName(),
						DataType:   telem.Int64T,
						Expression: fmt.Sprintf("return %s * 3", base.Name),
					},
				}))
				held, joined := calcs[0], calcs[1]
				reqCtx, cancelReq := context.WithCancel(ctx)
				defer cancelReq()
				svc := MustSucceed(calculation.OpenService(
					ctx,
					serviceCfg,
					calculation.ServiceConfig{
						Compile: func(
							compileCtx context.Context,
							db *gorp.DB,
							cfgs ...compiler.Config,
						) (compiler.Module, error) {
							if cfgs[0].Channel.Key() != joined.Key() {
								return compiler.Compile(compileCtx, db, cfgs...)
							}
							mod, err := compiler.Compile(ctx, db, cfgs...)
							cancelReq()
							return mod, err
						},
					},
				))
				defer func() { Expect(svc.Close()).To(Succeed()) }()
				stop := StartRun(svc.Run)
				defer stop()
				w := MustSucceed(dist.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:          telem.Now(),
					Keys:           channel.Keys{base.Key()},
					ControlSubject: testSubject,
				}))
				defer func() { Expect(w.Close()).To(Succeed()) }()
				s := MustSucceed(dist.Framer.NewStreamer(framer.StreamerConfig{
					Keys:        channel.Keys{held.Key()},
					SendOpenAck: new(true),
				}))
				sCtx, cancel := signal.WithCancel(ctx)
				defer cancel()
				_, outlet := confluencetestutil.Attach(s, 1)
				s.Flow(sCtx)
				Eventually(outlet.Outlet()).Should(Receive())
				heldRM := svc.OpenRequestManager()
				Expect(heldRM.Set(ctx, channel.Keys{held.Key()})).To(Succeed())
				defer func() { Expect(heldRM.Close()).To(Succeed()) }()
				joinedRM := svc.OpenRequestManager()
				Expect(joinedRM.Set(reqCtx, channel.Keys{joined.Key()})).To(Succeed())
				defer func() { Expect(joinedRM.Close()).To(Succeed()) }()
				Expect(
					w.Write(
						frame.NewUnary(base.Key(), telem.NewSeriesV[int64](1, 2)),
					),
				).To(BeTrue())
				var res framer.StreamerResponse
				Eventually(outlet.Outlet()).Should(Receive(&res))
				Expect(
					res.Frame.Get(held.Key()).Series[0],
				).To(MatchSeriesDataV[int64](2, 4))
			},
		)

		It(
			"Should keep a group running when a calculator that joins it fails to open",
			func(ctx SpecContext) {
				base := createVirtual(ctx, telem.Int64T)
				calcs := MustSucceed(creator.CreateMany(ctx, []calctestutil.Calculation{
					{
						Name:       UniqueChannelName(),
						DataType:   telem.Int64T,
						Expression: fmt.Sprintf("return %s * 2", base.Name),
					},
					{
						Name:       UniqueChannelName(),
						DataType:   telem.Int64T,
						Expression: fmt.Sprintf("return %s * 3", base.Name),
					},
				}))
				held, joined := calcs[0], calcs[1]
				var compiled atomic.Int32
				svc := MustSucceed(calculation.OpenService(
					ctx,
					serviceCfg,
					calculation.ServiceConfig{
						Compile: func(
							compileCtx context.Context,
							db *gorp.DB,
							cfgs ...compiler.Config,
						) (compiler.Module, error) {
							mod, err := compiler.Compile(compileCtx, db, cfgs...)
							if err == nil && cfgs[0].Channel.Key() == joined.Key() &&
								compiled.Add(1) == 1 {
								mod.WASM = []byte{1, 2, 3}
							}
							return mod, err
						},
					},
				))
				defer func() { Expect(svc.Close()).To(Succeed()) }()
				stop := StartRun(svc.Run)
				defer stop()
				w := MustSucceed(dist.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:          telem.Now(),
					Keys:           channel.Keys{base.Key()},
					ControlSubject: testSubject,
				}))
				defer func() { Expect(w.Close()).To(Succeed()) }()
				s := MustSucceed(dist.Framer.NewStreamer(framer.StreamerConfig{
					Keys:        channel.Keys{held.Key(), joined.Key()},
					SendOpenAck: new(true),
				}))
				sCtx, cancel := signal.WithCancel(ctx)
				defer cancel()
				_, outlet := confluencetestutil.Attach(s, 1)
				s.Flow(sCtx)
				Eventually(outlet.Outlet()).Should(Receive())
				heldRM := svc.OpenRequestManager()
				Expect(heldRM.Set(ctx, channel.Keys{held.Key()})).To(Succeed())
				defer func() { Expect(heldRM.Close()).To(Succeed()) }()
				joinedRM := svc.OpenRequestManager()
				Expect(
					joinedRM.Set(ctx, channel.Keys{joined.Key()}),
				).Error().
					To(MatchError(ContainSubstring("failed to open calculator")))
				defer func() { Expect(joinedRM.Close()).To(Succeed()) }()
				Expect(w.Write(frame.NewUnary(
					base.Key(),
					telem.NewSeriesV[int64](1, 2),
				))).To(BeTrue())
				var res framer.StreamerResponse
				Eventually(outlet.Outlet()).Should(Receive(&res))
				Expect(res.Frame.Get(held.Key()).Series[0]).
					To(MatchSeriesDataV[int64](2, 4))

				By("Opening the calculator again after a change to its channel")
				Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Rename(
						ctx, joined.Key(), UniqueChannelName(), false,
					)
				})).To(Succeed())
				Eventually(func(g Gomega) {
					g.Expect(w.Write(frame.NewUnary(
						base.Key(),
						telem.NewSeriesV[int64](1, 2),
					))).To(BeTrue())
					g.Expect(outlet.Outlet()).To(Receive(&res))
					g.Expect(res.Frame.Get(joined.Key()).Series).To(HaveLen(1))
				}).Should(Succeed())
				Expect(res.Frame.Get(joined.Key()).Series[0]).
					To(MatchSeriesDataV[int64](3, 6))
				Expect(res.Frame.Get(held.Key()).Series[0]).
					To(MatchSeriesDataV[int64](2, 4))
			},
		)
	})

	Describe("Calculation Status", func() {
		Specify(
			"Should persist error status on invalid expression request",
			func(ctx SpecContext) {
				base := createVirtual(ctx, telem.Int64T)
				calc := createDouble(ctx, base)
				Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Delete(
						ctx, base.Key(), false,
					)
				})).To(Succeed())
				owner := statusOwner(ctx, calc)
				stored := func() (calculation.Status, error) {
					var st calculation.Status
					err := statusSvc.NewRetrieve[struct{}]().
						Where(status.MatchOwners[struct{}](owner)).
						Entry(&st).
						Exec(ctx, dist.DB)
					return st, err
				}
				Eventually(stored).
					Should(HaveField("Message", "Failed to compile calculation"))
				rm := c.OpenRequestManager()
				Expect(
					rm.Set(ctx, channel.KeysFromChannels([]channel.Channel{calc})),
				).To(Succeed())
				st := MustSucceed(stored())
				Expect(st.Variant).To(Equal(status.VariantError))
				Expect(st.Name).To(Equal(calc.Name))
				Expect(st.Message).To(Equal("Failed to request calculation"))
				Expect(st.Description).To(ContainSubstring(base.Name))
				Expect(rm.Close()).To(Succeed())
			},
		)
		Specify(
			"Should name the channel of a Cesium channel error in a rejected request",
			func(ctx SpecContext) {
				base := createVirtual(ctx, telem.Int64T)
				calc := createDouble(ctx, base)
				svc := MustOpen(
					calculation.OpenService(ctx, serviceCfg, calculation.ServiceConfig{
						Compile: func(
							ctx context.Context,
							db *gorp.DB,
							cfgs ...compiler.Config,
						) (compiler.Module, error) {
							if cfgs[0].Channel.Key() != calc.Key() {
								return compiler.Compile(ctx, db, cfgs...)
							}
							return compiler.Module{}, cesium.ChannelError{
								Key: uint32(base.Key()),
								Err: errors.New("storage failed"),
							}
						},
					}),
				)
				StartRun(svc.Run)
				rm := svc.OpenRequestManager()
				Expect(rm.Set(ctx, channel.Keys{calc.Key()})).To(Succeed())
				var st calculation.Status
				owner := statusOwner(ctx, calc)
				Eventually(func(g Gomega) {
					g.Expect(statusSvc.NewRetrieve[struct{}]().
						Where(status.MatchOwners[struct{}](owner)).
						Entry(&st).
						Exec(ctx, dist.DB)).To(Succeed())
					g.Expect(st.Message).To(Equal("Failed to request calculation"))
					g.Expect(st.Description).To(Equal(fmt.Sprintf(
						"failed to compile calculated channel %s: channel %q: "+
							"storage failed",
						calc,
						base.Name,
					)))
				}).Should(Succeed())
				Expect(rm.Close()).To(Succeed())
			},
		)
		Specify(
			"Should persist error status on calculation update failure",
			func(ctx SpecContext) {
				base := createVirtual(ctx, telem.Float64T)
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Float64T,
					Expression: fmt.Sprintf("return %s + 1", base.Name),
				}))
				rm := c.OpenRequestManager()
				Expect(rm.Set(ctx, channel.Keys{calc.Key()})).To(Succeed())
				// Delete the dependency, then rename the calc to force a write of its
				// record. The runtime reacts to writes of the calc channel by
				// recompiling it, which now fails because the dependency no longer
				// resolves. Rename (unlike Create) persists the record without
				// re-analyzing the expression, so the failure surfaces asynchronously
				// as an error status rather than synchronously.
				Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Delete(ctx, base.Key(), false)
				})).To(Succeed())
				Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Rename(
						ctx, calc.Key(), UniqueChannelName(), false,
					)
				})).To(Succeed())
				var st calculation.Status
				owner := statusOwner(ctx, calc)
				Eventually(func(g Gomega) {
					g.Expect(statusSvc.NewRetrieve[struct{}]().
						Where(status.MatchOwners[struct{}](owner)).
						Entry(&st).
						Exec(ctx, dist.DB)).To(Succeed())
					g.Expect(st.Variant).To(Equal(status.VariantError))
					g.Expect(st.Message).To(Equal("Failed to compile calculation"))
					g.Expect(st.Description).To(ContainSubstring(base.Name))
				}).Should(Succeed())
				Expect(rm.Close()).To(Succeed())
			},
		)
		Specify(
			"Should write runtime failures of a dependency after a rejected request",
			func(ctx SpecContext) {
				base := createVirtual(ctx, telem.Int64T)
				dep := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: "return 100 / " + base.Name,
				}))
				stored := func() (calculation.Status, error) {
					var st calculation.Status
					err := statusSvc.NewRetrieve[struct{}]().
						Where(status.MatchOwners[struct{}](statusOwner(ctx, dep))).
						Entry(&st).
						Exec(ctx, dist.DB)
					return st, err
				}
				name := base.Name
				Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Rename(
						ctx, base.Key(), UniqueChannelName(), false,
					)
				})).To(Succeed())
				Eventually(stored).
					Should(HaveField("Message", "Failed to compile calculation"))
				depRM := c.OpenRequestManager()
				Expect(depRM.Set(ctx, channel.Keys{dep.Key()})).To(Succeed())
				Expect(stored()).
					To(HaveField("Message", "Failed to request calculation"))
				// An open rejected request starts dep once the rename fixes it, so dep
				// would not start only as a dependency of reader.
				Expect(depRM.Close()).To(Succeed())
				Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Rename(ctx, base.Key(), name, false)
				})).
					To(Succeed())
				Eventually(func() error {
					_, err := stored()
					return err
				}).Should(MatchError(query.ErrNotFound))
				reader := createDouble(ctx, dep)
				readerRM := c.OpenRequestManager()
				DeferCleanup(func(ctx SpecContext) {
					Expect(readerRM.Close()).To(Succeed())
				})
				Expect(readerRM.Set(ctx, channel.Keys{reader.Key()})).To(Succeed())
				w := MustSucceed(dist.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:          1 * telem.SecondTS,
					Keys:           channel.Keys{base.Key()},
					ControlSubject: testSubject,
				}))
				DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
				Eventually(func(g Gomega) {
					g.Expect(w.Write(frame.NewUnary(
						base.Key(),
						telem.NewSeriesV[int64](0),
					))).To(BeTrue())
					g.Expect(stored()).To(SatisfyAll(
						HaveField("Message", "Failed to run calculation"),
						HaveField(
							"Description",
							ContainSubstring("integer divide by zero"),
						),
					))
				}).Should(Succeed())
			},
		)

		Describe("Runtime", func() {
			var (
				w      *writer.Writer
				out    confluence.Outlet[streamer.Response]
				base   channel.Channel
				calc   channel.Channel
				mu     sync.Mutex
				writes []calculation.Status
			)
			// openCalc must run in the spec body: the writer closes with its context.
			openCalc := func(ctx context.Context) {
				GinkgoHelper()
				bases := []channel.Channel{{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
					Virtual:  true,
				}}
				calculations := []calctestutil.Calculation{{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: "return 100 / " + bases[0].Name,
				}}
				var (
					calcs  []channel.Channel
					cancel context.CancelFunc
				)
				w, out, calcs, cancel = open(
					ctx,
					nil,
					&bases,
					calculations,
					channel.KeysFromChannels,
				)
				DeferCleanup(cancel)
				base, calc = bases[0], calcs[0]
				mu.Lock()
				writes = nil
				mu.Unlock()
				owner := statusOwner(ctx, calc)
				DeferCleanup(statusSvc.Observe().OnChange(func(
					_ context.Context,
					r gorp.TxReader[status.Key, *status.Status[any]],
				) {
					mu.Lock()
					defer mu.Unlock()
					for ch := range r {
						if ch.Kind != gorp.ChangeDelete &&
							ch.Value.Owner != nil && *ch.Value.Owner == owner {
							writes = append(writes, calculation.Status{
								Variant:     ch.Value.Variant,
								Message:     ch.Value.Message,
								Description: ch.Value.Description,
							})
						}
					}
				}))
			}
			written := func() []calculation.Status {
				mu.Lock()
				defer mu.Unlock()
				return slices.Clone(writes)
			}
			write := func(values ...int64) {
				GinkgoHelper()
				Expect(w.Write(frame.NewUnary(
					base.Key(),
					telem.NewSeriesV(values...),
				))).To(BeTrue())
			}
			// A good frame flushes the frames before it, since one goroutine runs the
			// calculation of every frame in order.
			writeGood := func() {
				GinkgoHelper()
				write(5)
				var res framer.StreamerResponse
				Eventually(out.Outlet()).Should(Receive(&res))
				Expect(res.Frame.Get(calc.Key()).Series[0]).
					To(MatchSeriesDataV[int64](20))
			}
			failure := func() types.GomegaMatcher {
				return SatisfyAll(
					HaveField("Variant", status.VariantError),
					HaveField("Message", "Failed to run calculation"),
					HaveField(
						"Description",
						ContainSubstring("integer divide by zero"),
					),
				)
			}
			success := calculation.Status{
				Variant: status.VariantSuccess,
				Message: "Calculation running",
			}

			It(
				"Should write a failure once until its text changes",
				func(ctx SpecContext) {
					openCalc(ctx)
					write(0)
					write(0)
					write(0)
					Eventually(written).Should(ConsistOf(failure()))
					write(0, 0)
					Eventually(written).Should(HaveLen(2))
					got := written()
					Expect(got).To(HaveEach(failure()))
					Expect(got[1].Description).ToNot(Equal(got[0].Description))
					writeGood()
					Eventually(written).Should(HaveLen(3))
				},
			)

			It(
				"Should write a success on the first good frame after a failure",
				func(ctx SpecContext) {
					openCalc(ctx)
					writeGood()
					Expect(written()).To(BeEmpty())
					write(0)
					Eventually(written).Should(ConsistOf(failure()))
					writeGood()
					writeGood()
					Eventually(written).
						Should(HaveExactElements(failure(), success))
				},
			)

			It(
				"Should write a success after a rebuild during a failure",
				func(ctx SpecContext) {
					openCalc(ctx)
					write(0)
					Eventually(written).Should(ConsistOf(failure()))
					sibling := createDouble(ctx, base)
					rm := c.OpenRequestManager()
					Expect(rm.Set(ctx, channel.Keys{sibling.Key()})).To(Succeed())
					DeferCleanup(func(ctx SpecContext) {
						Expect(rm.Close()).To(Succeed())
					})
					writeGood()
					Eventually(written).
						Should(HaveExactElements(failure(), success))
				},
			)

			It(
				"Should keep a failure after a rename of the channel",
				func(ctx SpecContext) {
					openCalc(ctx)
					write(0)
					Eventually(written).Should(ConsistOf(failure()))
					renamed := UniqueChannelName()
					Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Rename(
							ctx, calc.Key(), renamed, false,
						)
					})).To(Succeed())
					flushChanges(ctx)
					// The rename gives the failure the new name of the channel.
					Eventually(written).Should(HaveExactElements(failure(), failure()))
					var st calculation.Status
					Expect(statusSvc.NewRetrieve[struct{}]().
						Where(status.MatchOwners[struct{}](statusOwner(ctx, calc))).
						Entry(&st).
						Exec(ctx, dist.DB)).To(Succeed())
					Expect(st.Name).To(Equal(renamed))
					writeGood()
					Eventually(written).
						Should(HaveExactElements(failure(), failure(), success))
				},
			)

			It(
				"Should keep a failure after a second request of the channel",
				func(ctx SpecContext) {
					openCalc(ctx)
					write(0)
					Eventually(written).Should(ConsistOf(failure()))
					rm := c.OpenRequestManager()
					Expect(rm.Set(ctx, channel.Keys{calc.Key()})).To(Succeed())
					DeferCleanup(func(ctx SpecContext) {
						Expect(rm.Close()).To(Succeed())
					})
					writeGood()
					Eventually(written).
						Should(HaveExactElements(failure(), success))
				},
			)
			// failAndRebuild sends a failing and a good frame, rebuilds the group with
			// a sibling calculation of baseName, and sends a good frame.
			failAndRebuild := func(ctx context.Context, baseName string) {
				GinkgoHelper()
				write(0)
				writeGood()
				sibling := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: fmt.Sprintf("return %s * 2", baseName),
				}))
				rm := c.OpenRequestManager()
				Expect(rm.Set(ctx, channel.Keys{sibling.Key()})).To(Succeed())
				DeferCleanup(func(ctx SpecContext) {
					Expect(rm.Close()).To(Succeed())
				})
				writeGood()
			}
			compileFailure := func() types.GomegaMatcher {
				return HaveField("Message", "Failed to compile calculation")
			}

			It(
				"Should keep a compile failure through runtime failures and rebuilds",
				func(ctx SpecContext) {
					openCalc(ctx)
					dependent := MustSucceed(
						creator.Create(ctx, calctestutil.Calculation{
							Name:       UniqueChannelName(),
							DataType:   telem.Int64T,
							Expression: fmt.Sprintf("return %s * 2", calc.Name),
						}),
					)
					// A save refuses a cycle, so renames close one: dependent takes the
					// name that calc reads.
					moved := UniqueChannelName()
					Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
						w := channelSvc.NewWriter(tx)
						if err := w.Rename(ctx, base.Key(), moved, false); err != nil {
							return err
						}
						return w.Rename(ctx, dependent.Key(), base.Name, false)
					})).To(Succeed())
					Eventually(written).Should(ContainElement(SatisfyAll(
						compileFailure(),
						HaveField("Description", ContainSubstring("circular")),
					)))
					failAndRebuild(ctx, moved)
					Expect(written()).To(HaveEach(compileFailure()))
				},
			)

			It(
				"Should keep a compile failure after a dependency rename without a save",
				func(ctx SpecContext) {
					openCalc(ctx)
					baseName := UniqueChannelName()
					Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).
							Rename(ctx, base.Key(), baseName, false)
					})).
						To(Succeed())
					Eventually(written).Should(ContainElement(compileFailure()))
					failAndRebuild(ctx, baseName)
					Expect(written()).To(HaveEach(compileFailure()))
				},
			)

			It(
				"Should write a failure again after a dependency is renamed away and back",
				func(ctx SpecContext) {
					openCalc(ctx)
					write(0)
					Eventually(written).Should(ConsistOf(failure()))
					name := base.Name
					Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Rename(
							ctx, base.Key(), UniqueChannelName(), false,
						)
					})).To(Succeed())
					Eventually(written).Should(ContainElement(compileFailure()))
					Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).
							Rename(ctx, base.Key(), name, false)
					})).
						To(Succeed())
					stored := func() (calculation.Status, error) {
						var st calculation.Status
						err := statusSvc.NewRetrieve[struct{}]().
							Where(status.MatchOwners[struct{}](statusOwner(ctx, calc))).
							Entry(&st).
							Exec(ctx, dist.DB)
						return st, err
					}
					Eventually(func() error {
						_, err := stored()
						return err
					}).Should(MatchError(query.ErrNotFound))
					flushChanges(ctx)
					write(0)
					Eventually(stored).Should(failure())
				},
			)
		})

		Specify(
			"Should not write a status for a channel after its last request closes",
			func(ctx SpecContext) {
				base := createVirtual(ctx, telem.Int64T)
				calc := createDouble(ctx, base)
				rm := c.OpenRequestManager()
				Expect(rm.Set(ctx, channel.Keys{calc.Key()})).To(Succeed())
				Expect(rm.Close()).To(Succeed())
				Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Rename(
						ctx, calc.Key(), UniqueChannelName(), false,
					)
				})).To(Succeed())
				flushChanges(ctx)
				var st calculation.Status
				Expect(statusSvc.NewRetrieve[struct{}]().
					Where(status.MatchOwners[struct{}](statusOwner(ctx, calc))).
					Entry(&st).
					Exec(ctx, dist.DB)).To(MatchError(query.ErrNotFound))
			},
		)

		Specify(
			"Should make the calculated channel own its status",
			func(ctx SpecContext) {
				base := createVirtual(ctx, telem.Int64T)
				calc := createDouble(ctx, base)
				Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Delete(ctx, base.Key(), false)
				})).To(Succeed())
				rm := c.OpenRequestManager()
				Expect(rm.Set(ctx, channel.Keys{calc.Key()})).To(Succeed())
				var st calculation.Status
				owner := statusOwner(ctx, calc)
				Expect(statusSvc.NewRetrieve[struct{}]().
					Where(status.MatchOwners[struct{}](owner)).
					Entry(&st).
					Exec(ctx, dist.DB)).To(Succeed())
				Expect(st.Owner).To(HaveValue(Equal(owner)))
				Expect(rm.Close()).To(Succeed())
			},
		)
	})

	Describe("Calculation Updates", func() {
		// openChanging opens a Service, used by the specs in place of c, whose compile
		// of target reports a change of its lookups while changes is positive, and runs
		// onChanged, when set, before it returns.
		openChanging := func(
			ctx context.Context,
			retryDelay telem.TimeSpan,
			target *atomic.Uint32,
			changes *atomic.Int32,
			changed chan struct{},
			onChanged func(),
		) *calculation.Service {
			GinkgoHelper()
			svc := MustOpen(
				calculation.OpenService(ctx, serviceCfg, calculation.ServiceConfig{
					RetryDelay: retryDelay,
					Compile: func(
						ctx context.Context,
						db *gorp.DB,
						cfgs ...compiler.Config,
					) (compiler.Module, error) {
						if uint32(cfgs[0].Channel.Key()) == target.Load() &&
							changes.Add(-1) >= 0 {
							changed <- struct{}{}
							if onChanged != nil {
								onChanged()
							}
							return compiler.Module{}, resolver.ErrLookupsChanged
						}
						return compiler.Compile(ctx, db, cfgs...)
					},
				}),
			)
			StartRun(svc.Run)
			previous := c
			c = svc
			DeferCleanup(func() { c = previous })
			return svc
		}

		Specify("Window Kept Through A Rename", func(ctx SpecContext) {
			bases := []channel.Channel{{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
				Virtual:  true,
			}}
			w, out, calcs, cancel := open(
				ctx,
				nil,
				&bases,
				[]calctestutil.Calculation{{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: "return " + bases[0].Name,
					Operations: []calcsvc.Operation{{
						Variant: calcsvc.MaxOperation{
							Window: calcsvc.Window{Duration: new(telem.Hour)},
						},
					}},
				}},
				channel.KeysFromChannels,
			)
			DeferCleanup(cancel)
			calc := calcs[0]
			expectMax := func(values []int64, want int64) {
				GinkgoHelper()
				Expect(w.Write(frame.NewUnary(
					bases[0].Key(),
					telem.NewSeriesV(values...),
				))).To(BeTrue())
				var res framer.StreamerResponse
				Eventually(out.Outlet()).Should(Receive(&res))
				Expect(res.Frame.Get(calc.Key()).Series[0]).
					To(MatchSeriesDataV(want))
			}
			expectMax([]int64{10, 30, 20}, 30)
			// A rename compiles the calculation again with an equal window in a new
			// record. A restart of the group would clear the maximum.
			Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Rename(
					ctx, calc.Key(), UniqueChannelName(), false,
				)
			})).To(Succeed())
			flushChanges(ctx)
			expectMax([]int64{5, 7}, 30)
		})

		Specify("Lookups Changed During A Request", func(ctx SpecContext) {
			const retryDelay = 200 * telem.Millisecond
			var (
				target  atomic.Uint32
				changes atomic.Int32
				changed = make(chan struct{}, 10)
			)
			changing := openChanging(ctx, retryDelay, &target, &changes, changed, nil)
			bases := []channel.Channel{{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
				Virtual:  true,
			}}
			Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calculations := make([]calctestutil.Calculation, 3)
			for i := range calculations {
				calculations[i] = calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: fmt.Sprintf("return %s * %d", bases[0].Name, i+2),
				}
			}
			calcs := MustSucceed(creator.CreateMany(ctx, calculations))
			keys := channel.KeysFromChannels(calcs)
			w := MustSucceed(dist.Framer.OpenWriter(ctx, framer.WriterConfig{
				Start:          1 * telem.SecondTS,
				Keys:           channel.KeysFromChannels(bases),
				ControlSubject: testSubject,
			}))
			DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
			sCtx, cancel := signal.WithCancel(GinkgoT().Context())
			DeferCleanup(cancel)
			streamer := MustSucceed(dist.Framer.NewStreamer(framer.StreamerConfig{
				Keys:        keys,
				SendOpenAck: new(true),
			}))
			_, sOutlet := confluencetestutil.Attach(streamer, 1)
			streamer.Flow(sCtx)
			Eventually(sOutlet.Outlet()).Should(Receive())
			write := func() {
				GinkgoHelper()
				Expect(w.Write(
					frame.NewUnary(bases[0].Key(), telem.NewSeriesV[int64](1, 2)),
				)).To(BeTrue())
			}

			// A request closed before its retry starts no calculation.
			target.Store(uint32(keys[2]))
			changes.Store(1)
			closed := changing.OpenRequestManager()
			Expect(closed.Set(ctx, keys[2:])).To(Succeed())
			Expect(changed).To(Receive())
			Expect(closed.Close()).To(Succeed())

			target.Store(uint32(keys[1]))
			changes.Store(1)
			rm := changing.OpenRequestManager()
			Expect(rm.Set(ctx, keys[:2])).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(rm.Close()).To(Succeed())
			})
			Expect(changed).To(Receive())
			var res framer.StreamerResponse
			Eventually(func(g Gomega) {
				write()
				g.Eventually(sOutlet.Outlet(), 200*time.Millisecond).
					Should(Receive(&res))
				g.Expect(res.Frame.Get(keys[1]).Series).To(HaveLen(1))
			}, 5*time.Second).Should(Succeed())
			Expect(res.Frame.Get(keys[0]).Series[0]).
				To(MatchSeriesDataV[int64](2, 4))
			Expect(res.Frame.Get(keys[1]).Series[0]).
				To(MatchSeriesDataV[int64](3, 6))
			Consistently(func(g Gomega) {
				write()
				g.Eventually(sOutlet.Outlet(), 200*time.Millisecond).
					Should(Receive(&res))
				g.Expect(res.Frame.Get(keys[2]).Series).To(BeEmpty())
			}, 2*retryDelay.Duration()).Should(Succeed())
		})

		Specify("Pending Request For A Deleted Channel", func(ctx SpecContext) {
			const retryDelay = 500 * telem.Millisecond
			var (
				target  atomic.Uint32
				changes atomic.Int32
				changed = make(chan struct{}, 10)
			)
			// The first compile deletes the channel before it returns, so each retry
			// runs after the delete commits.
			var (
				calc      channel.Channel
				deleteErr error
				deleting  sync.Once
			)
			changing := openChanging(
				ctx,
				retryDelay,
				&target,
				&changes,
				changed,
				func() {
					deleting.Do(func() {
						deleteErr = dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
							return channelSvc.NewWriter(tx).
								Delete(ctx, calc.Key(), false)
						})
					})
				},
			)
			bases := []channel.Channel{{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
				Virtual:  true,
			}}
			Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calc = MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: fmt.Sprintf("return %s * 2", bases[0].Name),
			}))
			target.Store(uint32(calc.Key()))
			changes.Store(10)
			rm := changing.OpenRequestManager()
			Expect(rm.Set(ctx, channel.Keys{calc.Key()})).To(Succeed())
			Expect(changed).To(Receive())
			Expect(deleteErr).ToNot(HaveOccurred())
			// The retry finds no channel, so it compiles nothing.
			Consistently(changed, 3*retryDelay.Duration()).ShouldNot(Receive())
			Expect(rm.Close()).To(Succeed())
		})

		Specify("Pending Request For A Channel Deleted While A Change Waits", func(
			ctx SpecContext,
		) {
			const retryDelay = 500 * telem.Millisecond
			var (
				target  atomic.Uint32
				changes atomic.Int32
				changed = make(chan struct{}, 10)
			)
			// The first compile holds the service's lock. It renames the channel, so a
			// change reads the calculation and waits on the lock, and then deletes it.
			var (
				calc    channel.Channel
				hookErr error
				hook    sync.Once
			)
			changing := openChanging(
				ctx,
				retryDelay,
				&target,
				&changes,
				changed,
				func() {
					hook.Do(func() {
						hookErr = dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
							return channelSvc.NewWriter(tx).
								Rename(ctx, calc.Key(), UniqueChannelName(), false)
						})
						// No hook marks the change's read, so a wait lets it read.
						time.Sleep(time.Second)
						hookErr = errors.Join(hookErr, dist.DB.WithTx(
							ctx,
							func(tx gorp.Tx) error {
								return channelSvc.NewWriter(tx).
									Delete(ctx, calc.Key(), false)
							},
						))
					})
				},
			)
			bases := []channel.Channel{{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
				Virtual:  true,
			}}
			Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
			})).To(Succeed())
			calc = MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: fmt.Sprintf("return %s * 2", bases[0].Name),
			}))
			target.Store(uint32(calc.Key()))
			changes.Store(10)
			rm := changing.OpenRequestManager()
			Expect(rm.Set(ctx, channel.Keys{calc.Key()})).To(Succeed())
			Expect(changed).To(Receive())
			Expect(hookErr).ToNot(HaveOccurred())
			// The change reads the calculations once it holds the lock, after the
			// delete, so it requests nothing.
			Consistently(changed, 3*retryDelay.Duration()).ShouldNot(Receive())
			Expect(rm.Close()).To(Succeed())
		})

		Specify(
			"Lookups Changed During A Pending Request And An Update",
			func(ctx SpecContext) {
				const retryDelay = 500 * telem.Millisecond
				var (
					target  atomic.Uint32
					changes atomic.Int32
					changed = make(chan struct{}, 10)
				)
				changing := openChanging(
					ctx,
					retryDelay,
					&target,
					&changes,
					changed,
					nil,
				)
				bases := []channel.Channel{{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
					Virtual:  true,
				}}
				Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).CreateMany(ctx, &bases)
				})).To(Succeed())
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: fmt.Sprintf("return %s * 2", bases[0].Name),
				}))
				w := MustSucceed(dist.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:          1 * telem.SecondTS,
					Keys:           channel.KeysFromChannels(bases),
					ControlSubject: testSubject,
				}))
				DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
				sCtx, cancel := signal.WithCancel(GinkgoT().Context())
				DeferCleanup(cancel)
				streamer := MustSucceed(dist.Framer.NewStreamer(framer.StreamerConfig{
					Keys:        channel.Keys{calc.Key()},
					SendOpenAck: new(true),
				}))
				_, sOutlet := confluencetestutil.Attach(streamer, 1)
				streamer.Flow(sCtx)
				Eventually(sOutlet.Outlet()).Should(Receive())

				target.Store(uint32(calc.Key()))
				changes.Store(1)
				pending := changing.OpenRequestManager()
				Expect(pending.Set(ctx, channel.Keys{calc.Key()})).To(Succeed())
				Expect(changed).To(Receive())
				DeferCleanup(func(ctx SpecContext) {
					Expect(pending.Close()).To(Succeed())
				})
				// A second request adds the channel while the first is pending.
				added := changing.OpenRequestManager()
				Expect(added.Set(ctx, channel.Keys{calc.Key()})).To(Succeed())
				DeferCleanup(func(ctx SpecContext) {
					Expect(added.Close()).To(Succeed())
				})
				changes.Store(1)
				Expect(creator.Apply(
					ctx,
					calc.Key(),
					calcsvc.NewSetExpressionAction(calcsvc.SetExpressionPayload{
						Expression: fmt.Sprintf("return %s * 3", bases[0].Name),
					}),
				)).To(Succeed())
				Eventually(changed).Should(Receive())

				Eventually(func(g Gomega) {
					Expect(w.Write(
						frame.NewUnary(
							bases[0].Key(),
							telem.NewSeriesV[int64](1, 2),
						),
					)).To(BeTrue())
					var res framer.StreamerResponse
					g.Eventually(sOutlet.Outlet(), 200*time.Millisecond).
						Should(Receive(&res))
					g.Expect(res.Frame.Get(calc.Key()).Series[0]).
						To(MatchSeriesDataV[int64](3, 6))
				}, 5*time.Second).Should(Succeed())
			},
		)

		Specify("Modified Expression, No New Dependencies", func(ctx SpecContext) {
			bases := []channel.Channel{{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
				Virtual:  true,
			}}
			calculations := []calctestutil.Calculation{{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: fmt.Sprintf("return %s * 2", bases[0].Name),
			}}
			w, sOutlet, calcs, cancel := open(
				ctx,
				nil,
				&bases,
				calculations,
				channel.KeysFromChannels,
			)
			defer cancel()
			baseCh := bases[0]
			calcCh := calcs[0]
			Expect(
				w.Write(
					frame.NewUnary(baseCh.Key(), telem.NewSeriesV[int64](1, 2)),
				),
			).To(BeTrue())
			var res framer.StreamerResponse
			Eventually(sOutlet.Outlet(), 1*time.Second).Should(Receive(&res))
			Expect(res.Frame.KeysSlice()).To(ConsistOf(calcCh.Key()))
			Expect(
				res.Frame.Get(calcCh.Key()).Series[0],
			).To(MatchSeriesDataV[int64](2, 4))

			Expect(creator.Apply(
				ctx,
				calcs[0].Key(),
				calcsvc.NewSetExpressionAction(calcsvc.SetExpressionPayload{
					Expression: fmt.Sprintf("return %s * 3", bases[0].Name),
				}),
			)).To(Succeed())

			Eventually(func(g Gomega) {
				Expect(
					w.Write(
						frame.NewUnary(baseCh.Key(), telem.NewSeriesV[int64](1, 2)),
					),
				).To(BeTrue())
				g.Eventually(sOutlet.Outlet(), 200*time.Millisecond).
					Should(Receive(&res))
				g.Expect(res.Frame.KeysSlice()).
					To(ConsistOf(calcCh.Key()))
				g.Expect(res.Frame.Get(calcCh.Key()).Series[0]).
					To(MatchSeriesDataV[int64](3, 6))
			}, 5*time.Second).Should(Succeed())

			Consistently(sOutlet.Outlet(), 10*time.Millisecond).ShouldNot(Receive())
		})

		Specify("Lookups Changed During Each Compile", func(ctx SpecContext) {
			const retryDelay = 300 * telem.Millisecond
			var (
				target  atomic.Uint32
				changes atomic.Int32
				changed = make(chan struct{}, 10)
			)
			retrying := openChanging(ctx, retryDelay, &target, &changes, changed, nil)
			bases := []channel.Channel{{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
				Virtual:  true,
			}}
			calculations := []calctestutil.Calculation{{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: fmt.Sprintf("return %s * 2", bases[0].Name),
			}}
			w, sOutlet, calcs, cancel := open(
				ctx,
				nil,
				&bases,
				calculations,
				channel.KeysFromChannels,
			)
			defer cancel()
			baseCh := bases[0]
			calcCh := calcs[0]
			Expect(
				w.Write(
					frame.NewUnary(baseCh.Key(), telem.NewSeriesV[int64](1, 2)),
				),
			).To(BeTrue())
			var res framer.StreamerResponse
			Eventually(sOutlet.Outlet(), 1*time.Second).Should(Receive(&res))
			Expect(res.Frame.Get(calcCh.Key()).Series[0]).
				To(MatchSeriesDataV[int64](2, 4))

			target.Store(uint32(calcCh.Key()))
			changes.Store(3)
			Expect(creator.Apply(
				ctx,
				calcCh.Key(),
				calcsvc.NewSetExpressionAction(calcsvc.SetExpressionPayload{
					Expression: fmt.Sprintf("return %s * 3", baseCh.Name),
				}),
			)).To(Succeed())
			Eventually(changed).Should(Receive())
			// A request runs on the goroutine of Run, so it returns well before the
			// retry when Run does not block on the retry wait.
			rm := retrying.OpenRequestManager()
			DeferCleanup(func(ctx SpecContext) {
				Expect(rm.Close()).To(Succeed())
			})
			start := time.Now()
			Expect(rm.Set(ctx, channel.Keys{baseCh.Key()})).To(Succeed())
			Expect(time.Since(start)).To(BeNumerically("<", retryDelay.Duration()/2))

			Eventually(func(g Gomega) {
				Expect(
					w.Write(
						frame.NewUnary(baseCh.Key(), telem.NewSeriesV[int64](1, 2)),
					),
				).To(BeTrue())
				g.Eventually(sOutlet.Outlet(), 200*time.Millisecond).
					Should(Receive(&res))
				g.Expect(res.Frame.Get(calcCh.Key()).Series[0]).
					To(MatchSeriesDataV[int64](3, 6))
			}, 5*time.Second).Should(Succeed())
			Expect(changes.Load()).To(BeNumerically("<", 0))
		})

		Specify("Modified Expression, New Dependencies", func(ctx SpecContext) {
			bases := []channel.Channel{{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
				Virtual:  true,
			}, {
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
				Virtual:  true,
			}}
			calculations := []calctestutil.Calculation{{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: fmt.Sprintf("return %s * 2", bases[0].Name),
			}}
			w, sOutlet, calcs, cancel := open(
				ctx,
				nil,
				&bases,
				calculations,
				channel.KeysFromChannels,
			)
			defer cancel()
			baseCh := bases[0]
			baseCh2 := bases[1]
			calcCh := calcs[0]
			Expect(
				w.Write(
					frame.NewUnary(baseCh.Key(), telem.NewSeriesV[int64](1, 2)),
				),
			).To(BeTrue())
			var res framer.StreamerResponse
			Eventually(sOutlet.Outlet(), 1*time.Second).Should(Receive(&res))
			Expect(res.Frame.KeysSlice()).To(ConsistOf(calcCh.Key()))
			Expect(
				res.Frame.Get(calcCh.Key()).Series[0],
			).To(MatchSeriesDataV[int64](2, 4))

			Expect(creator.Apply(
				ctx,
				calcs[0].Key(),
				calcsvc.NewSetExpressionAction(calcsvc.SetExpressionPayload{
					Expression: fmt.Sprintf("return %s * 3", baseCh2.Name),
				}),
			)).To(Succeed())

			Eventually(func(g Gomega) {
				Expect(
					w.Write(
						frame.NewUnary(
							baseCh2.Key(),
							telem.NewSeriesV[int64](1, 2),
						),
					),
				).To(BeTrue())
				g.Eventually(sOutlet.Outlet(), 200*time.Millisecond).
					Should(Receive(&res))
				g.Expect(res.Frame.KeysSlice()).
					To(ConsistOf(calcCh.Key()))
				g.Expect(res.Frame.Get(calcCh.Key()).Series[0]).
					To(MatchSeriesDataV[int64](3, 6))
			}, 5*time.Second).Should(Succeed())

			Consistently(sOutlet.Outlet(), 10*time.Millisecond).ShouldNot(Receive())
		})
	})
})
