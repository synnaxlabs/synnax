// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package metrics_test

import (
	"context"
	"fmt"
	"math"
	"os"
	"runtime"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/metrics"
	"github.com/synnaxlabs/synnax/pkg/service/node"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Metrics", func() {
	Describe("Service Creation", func() {
		It("Should create a service with valid configuration", func(ctx SpecContext) {
			svc := MustSucceed(metrics.OpenService(ctx, metrics.ServiceConfig{
				Status:             statusSvc,
				Channel:            channelSvc,
				Calculation:        calcSvc,
				Group:              groupSvc,
				Framer:             framerSvc,
				DB:                 dist.DB,
				HostKey:            dist.Identity.HostKey,
				Storage:            dist.Storage,
				CollectionInterval: 100 * time.Millisecond,
			}))
			Expect(svc.Close()).To(Succeed())
		})
		It("Should fail with missing Channel service", func(ctx SpecContext) {
			Expect(metrics.OpenService(ctx, metrics.ServiceConfig{
				Status:  statusSvc,
				Framer:  framerSvc,
				HostKey: dist.Identity.HostKey,
				Storage: dist.Storage,
			})).Error().To(MatchError(ContainSubstring("channel: must be non-nil")))
		})
		It("Should fail with a missing Calculation service", func(ctx SpecContext) {
			Expect(metrics.OpenService(ctx, metrics.ServiceConfig{
				Channel: channelSvc,
				Framer:  framerSvc,
				HostKey: dist.Identity.HostKey,
				Storage: dist.Storage,
			})).Error().To(MatchError(ContainSubstring("calculation: must be non-nil")))
		})
		It("Should fail with missing Framer service", func(ctx SpecContext) {
			Expect(metrics.OpenService(ctx, metrics.ServiceConfig{
				Status:  statusSvc,
				Channel: channelSvc,
				HostKey: dist.Identity.HostKey,
				Storage: dist.Storage,
			})).Error().To(MatchError(ContainSubstring("framer: must be non-nil")))
		})
		It("Should fail with a missing host key", func(ctx SpecContext) {
			Expect(metrics.OpenService(ctx, metrics.ServiceConfig{
				Status:  statusSvc,
				Channel: channelSvc,
				Framer:  framerSvc,
				Storage: dist.Storage,
			})).Error().To(MatchError(ContainSubstring("host_key: must be non-zero")))
		})
		It("Should fail with missing Storage", func(ctx SpecContext) {
			Expect(metrics.OpenService(ctx, metrics.ServiceConfig{
				Status:  statusSvc,
				Channel: channelSvc,
				Framer:  framerSvc,
				HostKey: dist.Identity.HostKey,
			})).Error().To(MatchError(ContainSubstring("storage: must be non-nil")))
		})
		It("Should apply default collection interval", func() {
			cfg := metrics.DefaultServiceConfig.Override(metrics.ServiceConfig{
				Status:  statusSvc,
				Channel: channelSvc,
				Framer:  framerSvc,
				HostKey: dist.Identity.HostKey,
				Storage: dist.Storage,
			})
			Expect(cfg.CollectionInterval).To(Equal(2 * time.Second))
		})
	})
	Describe("Channel Creation", func() {
		var names []string
		// context.Background() is used because the service must outlive
		// JustBeforeEach.
		JustBeforeEach(func() {
			MustOpen(
				metrics.OpenService(context.Background(), metrics.ServiceConfig{
					Status:             statusSvc,
					Channel:            channelSvc,
					Calculation:        calcSvc,
					Group:              groupSvc,
					Framer:             framerSvc,
					HostKey:            dist.Identity.HostKey,
					DB:                 dist.DB,
					Storage:            dist.Storage,
					CollectionInterval: 100 * time.Millisecond,
				}),
			)
			names = getNames(dist.Identity.HostKey)
		})
		It("Should create index channel with correct naming", func(ctx SpecContext) {
			expectedName := names[0]
			var ch channel.Channel
			Expect(channelSvc.NewRetrieve().
				Where(channel.MatchNames(expectedName)).
				Entry(&ch).
				Exec(ctx, dist.DB),
			).To(Succeed())
			Expect(ch.Name).To(Equal(expectedName))
			Expect(ch.DataType).To(Equal(telem.TimestampT))
			Expect(ch.IsIndex).To(BeTrue())
		})
		DescribeTable("Should create a metric channel on the index channel", func(
			ctx SpecContext,
			i int,
		) {
			var idx, ch channel.Channel
			Expect(channelSvc.NewRetrieve().
				Where(channel.MatchNames(names[0])).
				Entry(&idx).
				Exec(ctx, dist.DB),
			).To(Succeed())
			Expect(channelSvc.NewRetrieve().
				Where(channel.MatchNames(names[i])).
				Entry(&ch).
				Exec(ctx, dist.DB),
			).To(Succeed())
			Expect(ch.Name).To(Equal(names[i]))
			Expect(ch.DataType).To(Equal(telem.Float32T))
			Expect(ch.LocalIndex).To(Equal(idx.LocalKey))
		},
			Entry("CPU", 1),
			Entry("memory", 2),
			Entry("ts size", 4),
			Entry("kv (pebble) size", 5),
		)
		It(
			"Should create total disk size metric channel as calculated",
			func(ctx SpecContext) {
				expectedName := names[3]
				var ch channel.Channel
				Expect(channelSvc.NewRetrieve().
					Where(channel.MatchNames(expectedName)).
					Entry(&ch).
					Exec(ctx, dist.DB),
				).To(Succeed())
				Expect(ch.Name).To(Equal(expectedName))
				Expect(ch.DataType).To(Equal(telem.Float32T))
				Expect(ch.Virtual).To(BeTrue())
				var calc calculation.Calculation
				Expect(calcSvc.NewRetrieve().
					Where(calculation.MatchOutputs(ch.Key())).
					Entry(&calc).
					Exec(ctx, dist.DB),
				).To(Succeed())
				Expect(calc.Expression).To(Equal(
					"return Metrics." + names[4] + " + Metrics." + names[5],
				))
			},
		)
		It("Should reuse existing channels", func(ctx SpecContext) {
			svc2 := MustSucceed(metrics.OpenService(ctx, metrics.ServiceConfig{
				Status:             statusSvc,
				Channel:            channelSvc,
				Calculation:        calcSvc,
				Group:              groupSvc,
				Framer:             framerSvc,
				HostKey:            dist.Identity.HostKey,
				DB:                 dist.DB,
				Storage:            dist.Storage,
				CollectionInterval: 100 * time.Millisecond,
			}))
			var channels []channel.Channel
			Expect(channelSvc.
				NewRetrieve().
				Where(channel.MatchNames(names...)).
				Entries(&channels).
				Exec(ctx, dist.DB),
			).To(Succeed())
			Expect(channels).To(HaveLen(len(names)))
			Expect(svc2.Close()).To(Succeed())
		})
	})
	Describe("Group", func() {
		open := func(ctx context.Context) *metrics.Service {
			GinkgoHelper()
			return MustSucceed(metrics.OpenService(ctx, metrics.ServiceConfig{
				Status:             statusSvc,
				Channel:            channelSvc,
				Calculation:        calcSvc,
				Group:              groupSvc,
				Framer:             framerSvc,
				HostKey:            dist.Identity.HostKey,
				DB:                 dist.DB,
				Storage:            dist.Storage,
				CollectionInterval: 100 * time.Millisecond,
			}))
		}
		retrieve := func(ctx context.Context, name string) channel.Channel {
			GinkgoHelper()
			var ch channel.Channel
			Expect(channelSvc.NewRetrieve().
				Where(channel.MatchNames(name)).
				Entry(&ch).
				Exec(ctx, dist.DB)).To(Succeed())
			return ch
		}

		It(
			"Should create its channels in a top-level Metrics channel group",
			func(ctx SpecContext) {
				svc := open(ctx)
				metricsGroup := MustSucceed(
					groupSvc.CreateOrRetrieve(ctx, "Metrics", resource.TypeChannel),
				)
				Expect(retrieve(ctx, getNames(dist.Identity.HostKey)[1]).Group).
					To(Equal(&metricsGroup.Key))
				Expect(svc.Close()).To(Succeed())
			},
		)

		It(
			"Should create its index channel in the Metrics group and none for a calculated "+
				"metric",
			func(ctx SpecContext) {
				DeferCleanup(open(ctx).Close)
				metricsGroup := MustSucceed(
					groupSvc.CreateOrRetrieve(ctx, "Metrics", resource.TypeChannel),
				)
				names := getNames(dist.Identity.HostKey)
				Expect(retrieve(ctx, names[0]).Group).To(Equal(&metricsGroup.Key))
				Expect(channelSvc.NewRetrieve().
					Where(channel.MatchNames(names[3]+"_time")).
					Exists(ctx, dist.DB)).To(BeFalse())
			},
		)

		It("Should make a channel again in the Metrics group after a user moves it out",
			func(ctx SpecContext) {
				names := getNames(dist.Identity.HostKey)
				svc := open(ctx)
				mem := retrieve(ctx, names[2])
				metricsGroup := *mem.Group
				custom := MustSucceed(groupSvc.CreateOrRetrieve(
					ctx, "Custom Metrics Group", resource.TypeChannel,
				))
				Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).
						SetGroup(ctx, &custom.Key, mem.Key())
				})).To(Succeed())
				DeferCleanup(func(ctx SpecContext) {
					Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
						return channelSvc.NewWriter(tx).Delete(ctx, mem.Key(), false)
					})).To(Succeed())
				})
				Expect(svc.Close()).To(Succeed())
				svc = open(ctx)
				var held []channel.Channel
				Expect(channelSvc.NewRetrieve().
					Where(channel.MatchNames(names[2])).
					Entries(&held).
					Exec(ctx, dist.DB)).To(Succeed())
				Expect(held).To(ConsistOf(
					SatisfyAll(
						HaveField("Key()", mem.Key()),
						HaveField("Group", HaveValue(Equal(custom.Key))),
					),
					HaveField("Group", HaveValue(Equal(metricsGroup))),
				))
				Expect(svc.Close()).To(Succeed())
			})

		It("Should report one status while a calculated metric does not compile, and "+
			"clear it once the metric compiles", func(ctx SpecContext) {
			names := getNames(dist.Identity.HostKey)
			Expect(open(ctx).Close()).To(Succeed())
			ts := retrieve(ctx, names[4])
			total := retrieve(ctx, names[3])
			text := channel.Channel{
				Name:       ts.Name,
				DataType:   telem.StringT,
				LocalIndex: ts.LocalIndex,
				Group:      ts.Group,
			}
			Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
				w := channelSvc.NewWriter(tx)
				if err := w.Delete(ctx, ts.Key(), false); err != nil {
					return err
				}
				if err := w.Delete(ctx, total.Key(), false); err != nil {
					return err
				}
				return w.Create(ctx, &text)
			})).To(Succeed())
			deleteText := func(ctx SpecContext) {
				GinkgoHelper()
				Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Delete(ctx, text.Key(), false)
				})).To(Succeed())
			}
			DeferCleanup(func(ctx SpecContext) {
				deleteText(ctx)
				Expect(open(ctx).Close()).To(Succeed())
			})
			failures := func(ctx SpecContext) []status.Status[any] {
				GinkgoHelper()
				var all []status.Status[any]
				Expect(statusSvc.NewRetrieve[any]().Entries(&all).Exec(ctx, dist.DB)).
					To(Succeed())
				return lo.Filter(all, func(s status.Status[any], _ int) bool {
					return s.Message == "Failed to create calculated metrics"
				})
			}
			Expect(open(ctx).Close()).To(Succeed())
			Expect(open(ctx).Close()).To(Succeed())
			st := failures(ctx)
			Expect(st).To(HaveLen(1))
			Expect(st[0].Variant).To(Equal(status.VariantError))
			Expect(st[0].Description).To(ContainSubstring(
				"type mismatch: cannot use str and f32 in + operation",
			))
			deleteText(ctx)
			Expect(open(ctx).Close()).To(Succeed())
			Expect(failures(ctx)).To(BeEmpty())
		})
	})
	Describe("Run", func() {
		var svc *metrics.Service
		BeforeEach(func(ctx SpecContext) {
			svc = MustSucceed(metrics.OpenService(ctx, metrics.ServiceConfig{
				Status:             statusSvc,
				Channel:            channelSvc,
				Calculation:        calcSvc,
				Group:              groupSvc,
				Framer:             framerSvc,
				HostKey:            dist.Identity.HostKey,
				DB:                 dist.DB,
				Storage:            dist.Storage,
				CollectionInterval: 10 * time.Millisecond,
			}))
		})
		It("Should return an error when called twice", func(ctx SpecContext) {
			stop := StartRun(svc.Run)
			Expect(svc.Run(ctx)).To(MatchError(ContainSubstring("run called twice")))
			stop()
			Expect(svc.Close()).To(Succeed())
		})
		It("Should return an error when called after Close", func(ctx SpecContext) {
			Expect(svc.Close()).To(Succeed())
			Expect(svc.Run(ctx)).
				To(MatchError(ContainSubstring("run called after close")))
		})
		It("Should keep the metrics it wrote after Close", func(ctx SpecContext) {
			var idx channel.Channel
			Expect(channelSvc.NewRetrieve().
				Where(channel.MatchNames(getNames(dist.Identity.HostKey)[0])).
				Entry(&idx).
				Exec(ctx, dist.DB)).To(Succeed())
			tr := telem.TimeRange{Start: telem.Now(), End: telem.TimeStampMax}
			read := func() int64 {
				return MustSucceed(
					dist.Storage.TS.Read(ctx, tr, uint32(idx.Key())),
				).Len()
			}
			errs := make(chan error, 1)
			go func() { errs <- svc.Run(ctx) }()
			Eventually(read).Should(BeNumerically(">", 0))
			Expect(svc.Close()).To(Succeed())
			Eventually(errs).Should(Receive(BeNil()))
			Expect(read()).To(BeNumerically(">", 0))
		})
		It("Should return nil when ctx ends before it starts", func(ctx SpecContext) {
			runCtx, cancel := context.WithCancel(ctx)
			cancel()
			Expect(svc.Run(runCtx)).To(Succeed())
			Expect(svc.Close()).To(Succeed())
		})
	})
	Describe("Close", func() {
		It(
			"Should write each collected frame before Close returns",
			func(ctx SpecContext) {
				ticks := make(chan time.Time)
				svc := MustSucceed(metrics.OpenService(ctx, metrics.ServiceConfig{
					Channel:            channelSvc,
					Calculation:        calcSvc,
					Group:              groupSvc,
					Framer:             framerSvc,
					HostKey:            dist.Identity.HostKey,
					DB:                 dist.DB,
					Storage:            dist.Storage,
					Status:             statusSvc,
					CollectionInterval: 10 * time.Millisecond,
					NewTicker: func(time.Duration) (<-chan time.Time, func()) {
						return ticks, func() {}
					},
				}))
				var idx channel.Channel
				Expect(channelSvc.NewRetrieve().
					Where(channel.MatchNames(getNames(dist.Identity.HostKey)[0])).
					Entry(&idx).
					Exec(ctx, dist.DB)).To(Succeed())
				tr := telem.TimeRange{Start: telem.Now(), End: telem.TimeStampMax}
				errs := make(chan error, 1)
				go func() { errs <- svc.Run(ctx) }()
				const count = 5
				for range count {
					ticks <- time.Time{}
				}
				Expect(svc.Close()).To(Succeed())
				Eventually(errs).Should(Receive(BeNil()))
				Expect(
					MustSucceed(dist.Storage.TS.Read(ctx, tr, uint32(idx.Key()))).Len(),
				).
					To(BeEquivalentTo(count))
			},
		)
		It("Should return while ctx is live after the writer failed", func(
			ctx SpecContext,
		) {
			ticks := make(chan time.Time)
			svc := MustSucceed(metrics.OpenService(ctx, metrics.ServiceConfig{
				Channel:     channelSvc,
				Calculation: calcSvc,
				Group:       groupSvc,
				Framer:      framerSvc,
				HostKey:     dist.Identity.HostKey,
				DB:          dist.DB,
				Storage:     dist.Storage,
				Status:      statusSvc,
				NewTicker: func(time.Duration) (<-chan time.Time, func()) {
					return ticks, func() {}
				},
			}))
			var idx channel.Channel
			Expect(channelSvc.NewRetrieve().
				Where(channel.MatchNames(getNames(dist.Identity.HostKey)[0])).
				Entry(&idx).
				Exec(ctx, dist.DB)).To(Succeed())
			// The writer stamps each frame with the current time, which this stored
			// domain covers, so its first write fails.
			tr := telem.Now().SpanRange(telem.Hour)
			w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Start:          tr.Start,
				Keys:           channel.Keys{idx.Key()},
				ControlSubject: testSubject,
			}))
			Expect(w.Write(frame.NewUnary(
				idx.Key(), telem.NewSeriesV(tr.Start, tr.End-1),
			))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(framerSvc.DeleteTimeRange(ctx, channel.Keys{idx.Key()}, tr)).
					To(Succeed())
			})
			errs := make(chan error, 1)
			go func() { errs <- svc.Run(ctx) }()
			By("Collecting more frames than the pipeline can buffer")
			for range 100 {
				Eventually(ticks).Should(BeSent(time.Time{}))
			}
			Expect(svc.Close()).To(Succeed())
			Eventually(errs).Should(Receive(MatchError(validate.ErrValidation)))
		})
	})
	Describe("Writer Control Subject", func() {
		var (
			svc    *metrics.Service
			holder string
		)
		holders := func() []string {
			states := dist.Framer.ControlStates()
			names := make([]string, 0, len(states))
			for _, s := range states {
				names = append(names, s.Subject.Name)
			}
			return names
		}
		BeforeEach(func(ctx SpecContext) {
			svc = MustOpen(metrics.OpenService(ctx, metrics.ServiceConfig{
				Status:             statusSvc,
				Channel:            channelSvc,
				Calculation:        calcSvc,
				Group:              groupSvc,
				Framer:             framerSvc,
				HostKey:            dist.Identity.HostKey,
				DB:                 dist.DB,
				Storage:            dist.Storage,
				CollectionInterval: 100 * time.Millisecond,
			}))
			holder = fmt.Sprintf("Node %v Metrics Writer", dist.Identity.HostKey)
		})
		It("Should name the writer after the host node", func() {
			StartRun(svc.Run)
			Eventually(holders).Should(ContainElement(holder))
		})
		It("Should hold control only while Run runs", func() {
			Expect(holders()).ToNot(ContainElement(holder))
			stop := StartRun(svc.Run)
			Eventually(holders).Should(ContainElement(holder))
			stop()
			Expect(holders()).ToNot(ContainElement(holder))
		})
		It("Should stop Run and release control on Close", func(ctx SpecContext) {
			errs := make(chan error, 1)
			go func() { errs <- svc.Run(ctx) }()
			Eventually(holders).Should(ContainElement(holder))
			Expect(svc.Close()).To(Succeed())
			Eventually(errs).Should(Receive(BeNil()))
			Expect(holders()).ToNot(ContainElement(holder))
		})
	})
	Describe("Metric Collection", func() {
		var (
			streamer  framer.Streamer
			requests  confluence.Inlet[framer.StreamerRequest]
			responses confluence.Outlet[framer.StreamerResponse]
		)
		// context.Background() is used because the service and streamer are used by It
		// blocks, so the context must outlive BeforeEach.
		BeforeEach(func() {
			ctx := context.Background()
			// Write some data to time-series database so disk size metrics are non-zero
			indexCh := &channel.Channel{
				Name:     "metrics_test_index",
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(
					ctx, indexCh, channel.RetrieveIfNameExists(),
				)
			})).To(Succeed())
			dataCh := &channel.Channel{
				Name:       "metrics_test_data",
				DataType:   telem.Float32T,
				LocalIndex: indexCh.LocalKey,
			}
			Expect(dist.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(
					ctx, dataCh, channel.RetrieveIfNameExists(),
				)
			})).To(Succeed())
			w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
				Start:          telem.Now(),
				Keys:           []channel.Key{indexCh.Key(), dataCh.Key()},
				ControlSubject: testSubject,
			}))
			now := telem.Now()
			fr := frame.NewUnary(indexCh.Key(), telem.NewSeriesV(now, now+telem.MillisecondTS, now+2*telem.MillisecondTS)).
				Append(dataCh.Key(), telem.NewSeriesV[float32](1.0, 2.0, 3.0))
			MustSucceed(w.Write(fr))
			Expect(w.Close()).To(Succeed())

			svc := MustOpen(metrics.OpenService(ctx, metrics.ServiceConfig{
				Status:             statusSvc,
				Channel:            channelSvc,
				Calculation:        calcSvc,
				Group:              groupSvc,
				DB:                 dist.DB,
				Framer:             framerSvc,
				HostKey:            dist.Identity.HostKey,
				Storage:            dist.Storage,
				CollectionInterval: 50 * time.Millisecond,
			}))
			StartRun(svc.Run)
			var channels []channel.Channel
			names := getNames(dist.Identity.HostKey)
			Expect(channelSvc.NewRetrieve().
				Where(channel.MatchNames(names...)).
				Entries(&channels).
				Exec(ctx, dist.DB),
			).To(Succeed())
			Expect(channels).To(HaveLen(len(names)))
			streamer = MustSucceed(framerSvc.NewStreamer(ctx, framer.StreamerConfig{
				Keys: channel.KeysFromChannels(channels),
			}))
			sCtx, cancel := signal.WithCancel(ctx)
			DeferCleanup(cancel)
			requests, responses = confluencetestutil.Attach(streamer)
			streamer.Flow(sCtx, confluence.CloseOutputInletsOnExit())
		})
		AfterEach(func() {
			requests.Close()
			Eventually(responses.Outlet()).Should(BeClosed())
		})
		It("Should write metrics at configured interval", func(ctx SpecContext) {
			names := getNames(dist.Identity.HostKey)
			var channels []channel.Channel
			Expect(channelSvc.NewRetrieve().
				Where(channel.MatchNames(names...)).
				Entries(&channels).
				Exec(ctx, dist.DB),
			).To(Succeed())
			keyByName := make(map[string]channel.Key, len(channels))
			for _, ch := range channels {
				keyByName[ch.Name] = ch.Key()
			}

			// The raw metrics and the reactive total_size_gb calculation are
			// separate writes the streamer may batch or reorder, so accumulate the
			// first series seen per channel rather than asserting on frame shape.
			collected := make(map[channel.Key]telem.Series, len(names))
			series := func(name string) telem.Series { return collected[keyByName[name]] }
			Eventually(func(g Gomega) {
				var res framer.StreamerResponse
				g.Eventually(responses.Outlet()).Should(Receive(&res))
				for key, s := range res.Frame.Entries() {
					if _, ok := collected[key]; !ok {
						collected[key] = s
					}
				}
				for _, name := range names {
					g.Expect(collected).To(HaveKey(keyByName[name]))
				}
			}).Should(Succeed())

			timeSeries := series(names[0])
			Expect(timeSeries.DataType).To(Equal(telem.TimestampT))
			Expect(timeSeries.Len()).To(Equal(int64(1)))

			cpuSeries := series(names[1])
			Expect(cpuSeries.DataType).To(Equal(telem.Float32T))
			Expect(cpuSeries.Len()).To(Equal(int64(1)))
			cpuVal := cpuSeries.ValueAt[float32](0)
			Expect(cpuVal).To(BeNumerically(">=", 0))
			Expect(cpuVal).To(BeNumerically("<=", 100))

			memSeries := series(names[2])
			Expect(memSeries.DataType).To(Equal(telem.Float32T))
			Expect(memSeries.Len()).To(Equal(int64(1)))
			memVal := memSeries.ValueAt[float32](0)
			Expect(memVal).To(BeNumerically(">=", 0))
			Expect(memVal).To(BeNumerically("<=", 100))

			tsSizeSeries := series(names[4])
			Expect(tsSizeSeries.DataType).To(Equal(telem.Float32T))
			Expect(tsSizeSeries.Len()).To(Equal(int64(1)))
			tsSize := tsSizeSeries.ValueAt[float32](0)
			Expect(tsSize).To(BeNumerically(">", 0))

			kvSizeSeries := series(names[5])
			Expect(kvSizeSeries.DataType).To(Equal(telem.Float32T))
			Expect(kvSizeSeries.Len()).To(Equal(int64(1)))
			kvSize := kvSizeSeries.ValueAt[float32](0)
			Expect(kvSize).To(BeNumerically(">", 0))

			totalSizeSeries := series(names[3])
			Expect(totalSizeSeries.DataType).To(Equal(telem.Float32T))
			Expect(totalSizeSeries.Len()).To(Equal(int64(1)))
			totalSize := totalSizeSeries.ValueAt[float32](0)
			Expect(totalSize).To(BeNumerically("~", tsSize+kvSize, 0.0001))
		})
	})

	Describe("Collection Failure", func() {
		It(
			"Should keep writing metrics after a metric fails to collect",
			func(ctx SpecContext) {
				if runtime.GOOS != "linux" {
					Skip("gopsutil reads HOST_PROC only on Linux")
				}
				// gopsutil reads the host's process files from HOST_PROC, so an empty
				// directory makes the CPU and memory metrics fail.
				Expect(os.Setenv("HOST_PROC", GinkgoT().TempDir())).To(Succeed())
				DeferCleanup(os.Unsetenv, "HOST_PROC")
				names := getNames(dist.Identity.HostKey)
				svc := MustOpen(metrics.OpenService(ctx, metrics.ServiceConfig{
					Status:             statusSvc,
					Channel:            channelSvc,
					Calculation:        calcSvc,
					Group:              groupSvc,
					DB:                 dist.DB,
					Framer:             framerSvc,
					HostKey:            dist.Identity.HostKey,
					Storage:            dist.Storage,
					CollectionInterval: 20 * time.Millisecond,
				}))
				StartRun(svc.Run)
				var channels []channel.Channel
				Expect(channelSvc.NewRetrieve().
					Where(channel.MatchNames(names[1], names[2], names[4])).
					Entries(&channels).
					Exec(ctx, dist.DB)).To(Succeed())
				Expect(channels).To(HaveLen(3))
				keyByName := make(map[string]channel.Key, len(channels))
				for _, ch := range channels {
					keyByName[ch.Name] = ch.Key()
				}
				streamer := MustSucceed(
					framerSvc.NewStreamer(ctx, framer.StreamerConfig{
						Keys: channel.KeysFromChannels(channels),
					}),
				)
				sCtx, cancel := signal.WithCancel(context.Background())
				DeferCleanup(cancel)
				requests, responses := confluencetestutil.Attach(streamer)
				streamer.Flow(sCtx, confluence.CloseOutputInletsOnExit())
				DeferCleanup(func() {
					requests.Close()
					Eventually(responses.Outlet()).Should(BeClosed())
				})
				value := func(g Gomega, fr framer.Frame, name string) float32 {
					s := fr.Get(keyByName[name])
					g.Expect(s.Series).ToNot(BeEmpty())
					return s.Series[0].ValueAt[float32](0)
				}
				Eventually(func(g Gomega) {
					var res framer.StreamerResponse
					g.Eventually(responses.Outlet()).Should(Receive(&res))
					g.Expect(math.IsNaN(float64(value(g, res.Frame, names[1])))).
						To(BeTrue())
					g.Expect(math.IsNaN(float64(value(g, res.Frame, names[2])))).
						To(BeTrue())
					g.Expect(value(g, res.Frame, names[4])).To(BeNumerically(">", 0))
				}).Should(Succeed())
				Expect(os.Unsetenv("HOST_PROC")).To(Succeed())
				Eventually(func(g Gomega) {
					var res framer.StreamerResponse
					g.Eventually(responses.Outlet()).Should(Receive(&res))
					mem := value(g, res.Frame, names[2])
					g.Expect(mem).To(BeNumerically(">=", 0))
					g.Expect(mem).To(BeNumerically("<=", 100))
				}).Should(Succeed())
			},
		)
	})
})

func getNames(hostKey node.Key) []string {
	prefix := "sy_node_" + hostKey.String() + "_metrics_"
	return []string{
		prefix + "time",
		prefix + "cpu_percentage",
		prefix + "mem_percentage",
		prefix + "total_size_gb",
		prefix + "ts_size_gb",
		prefix + "kv_size_gb",
	}
}
