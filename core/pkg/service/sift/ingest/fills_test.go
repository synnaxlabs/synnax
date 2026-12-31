// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ingest_test

import (
	"context"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/late"
	"github.com/synnaxlabs/synnax/pkg/service/sift/fake"
	"github.com/synnaxlabs/synnax/pkg/service/sift/ingest"
	"github.com/synnaxlabs/x/breaker"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

var _ = Describe("Fills", func() {
	var fills *late.Fills

	Describe("Stream", func() {
		var (
			server *fake.Server
			conn   *grpc.ClientConn
			rec    *recorder
			mu     sync.Mutex
			// owed holds the fills at each checkpoint, and kept the fills at each
			// retry.
			owed, kept [][]late.Fill
			// onOwed receives the fills at each checkpoint, unless it is nil.
			onOwed func([]late.Fill)
			// interval is the checkpoint interval of the engine.
			interval telem.TimeSpan
		)

		BeforeEach(func() {
			server = MustOpen(fake.Open(fake.Config{}))
			conn = MustOpen(grpc.NewClient(
				server.Address(),
				grpc.WithTransportCredentials(insecure.NewCredentials()),
			))
			rec, owed, kept, onOwed = &recorder{}, nil, nil, nil
			interval = 10 * telem.Millisecond
			fills = late.NewFills(0)
			DeferCleanup(framerSvc.OnHistoryChange(
				func(_ context.Context, c framer.HistoryChange) {
					fills.Add(late.Fill{Channel: c.Key, TimeRange: c.TimeRange})
				},
			))
		})

		// stream streams the channels from the given positions, with their fills from
		// 0 s on.
		stream := func(
			ctx context.Context,
			from ingest.Positions,
			channels ...channel.Channel,
		) {
			GinkgoHelper()
			keys := channel.KeysFromChannels(channels)
			fills.Track(keys)
			if !fills.Started() {
				fills.Start(at(0))
			}
			e := MustSucceed(ingest.New(ctx, ingest.Config{
				DB:      db,
				Framer:  framerSvc,
				Channel: channelSvc,
				Conn:    conn,
				Asset:   "stand",
				Keys:    keys,
				Fills:   fills,
				OnCheckpoint: func(ctx context.Context, cp ingest.Checkpoint) error {
					all := fills.All()
					mu.Lock()
					owed = append(owed, all)
					mu.Unlock()
					if onOwed != nil {
						onOwed(all)
					}
					return rec.onCheckpoint(ctx, cp)
				},
				OnRetry: func(ctx context.Context, err error) {
					mu.Lock()
					kept = append(kept, fills.All())
					mu.Unlock()
					rec.onRetry(ctx, err)
				},
				CheckpointInterval: interval,
				ChunkSize:          10,
				Retry: breaker.Config{
					BaseInterval: 5 * time.Millisecond,
					MaxRetries:   breaker.InfiniteRetries,
				},
			}))
			done := make(chan error, 1)
			// The cleanup stops the stream after the ctx of the spec has ended.
			ctx = context.WithoutCancel(ctx)
			go func() { done <- e.Stream(ctx, from) }()
			DeferCleanup(func() {
				e.Stop()
				Eventually(done).Should(Receive(Succeed()))
			})
		}

		// sendInParts makes the engine wait for Sift after each read of a fill, so a
		// fill of several chunks takes several checkpoints on a host of any speed.
		sendInParts := func() { interval = telem.Nanosecond }

		points := func(ch channel.Channel) func() []fake.Point {
			return func() []fake.Point { return server.Points("stand", ch.Name) }
		}

		// writeLong writes count samples 1 ms apart from 1 s on, and returns their
		// points.
		writeLong := func(
			ctx context.Context,
			ch channel.Channel,
			count int,
		) []fake.Point {
			GinkgoHelper()
			var (
				stamps = make([]telem.TimeStamp, count)
				values = make([]float64, count)
				want   = make([]fake.Point, count)
			)
			for i := range count {
				stamps[i] = at(1).Add(telem.TimeSpan(i) * telem.Millisecond)
				values[i] = float64(i)
				want[i] = point(stamps[i], values[i])
			}
			write(ctx, stamps,
				map[channel.Key]telem.Series{ch.Key(): telem.NewSeries(values)})
			return want
		}

		// expectSamples asserts that Sift confirms n values and no more. The server
		// keeps one value for each time, so its points do not show a value sent twice.
		expectSamples := func(n uint64) {
			GinkgoHelper()
			Eventually(rec.samples).Should(Equal(n))
			Consistently(rec.samples).WithTimeout(200 * time.Millisecond).
				Should(Equal(n))
		}

		It("Should send a long fill in steps, each value once", func(ctx SpecContext) {
			const count = 500
			sendInParts()
			ch := createData(ctx, telem.Float64T)
			fills.Track(channel.Keys{ch.Key()})
			fills.Start(at(0))
			write(ctx, []telem.TimeStamp{at(100)},
				map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(100.0)})
			want := writeLong(ctx, ch, count)
			stream(ctx, ingest.Positions{ch.Key(): at(20)}, ch)
			end := at(1).Add((count-1)*telem.Millisecond) + 1
			Eventually(fills.All).WithTimeout(10 * time.Second).Should(BeEmpty())
			// ConsistOf compares each pair, which is slow for this many points.
			Expect(points(ch)()).To(Equal(append(want, point(at(100), 100.0))))
			expectSamples(count + 1)
			mu.Lock()
			defer mu.Unlock()
			Expect(owed).To(ContainElement(HaveExactElements(SatisfyAll(
				HaveField("Channel", ch.Key()),
				HaveField("TimeRange.Start", BeNumerically(">", at(1))),
				HaveField("TimeRange.End", end),
			))))
			Expect(rec.last().Positions).To(Equal(
				ingest.Positions{ch.Key(): at(100) + 1},
			))
		})

		It("Should go on with a long fill from the last part that Sift confirmed",
			func(ctx SpecContext) {
				const count = 500
				sendInParts()
				ch := createData(ctx, telem.Float64T)
				fills.Track(channel.Keys{ch.Key()})
				fills.Start(at(0))
				write(ctx, []telem.TimeStamp{at(100)},
					map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(100.0)})
				writeLong(ctx, ch, count)
				failed := false
				onOwed = func(owed []late.Fill) {
					if failed || len(owed) == 0 || owed[0].TimeRange.Start <= at(1) {
						return
					}
					failed = true
					server.Fail(status.Error(codes.Unavailable, "down"))
				}
				stream(ctx, ingest.Positions{ch.Key(): at(20)}, ch)
				Eventually(fills.All).WithTimeout(10 * time.Second).Should(BeEmpty())
				Expect(points(ch)()).To(HaveLen(count + 1))
				// A fill that went out again from its start would add to the count.
				expectSamples(count + 1)
				Expect(rec.retryErrors()).To(HaveExactElements(
					MatchError(ContainSubstring("down")),
				))
				mu.Lock()
				defer mu.Unlock()
				Expect(kept).To(HaveExactElements(HaveExactElements(
					HaveField("TimeRange.Start", BeNumerically(">", at(1))),
				)))
			})

		It("Should send every value while late data lands just behind the live samples",
			func(ctx SpecContext) {
				const count = 100
				ch := createData(ctx, telem.Float64T)
				stream(ctx, ingest.Positions{ch.Key(): at(0)}, ch)
				put := func(s int) {
					GinkgoHelper()
					write(
						ctx,
						[]telem.TimeStamp{at(s)},
						map[channel.Key]telem.Series{
							ch.Key(): telem.NewSeriesV(float64(s)),
						},
					)
				}
				want := make([]fake.Point, 0, 2*count)
				for i := range count {
					// Storage joins writers at a regular step, and then takes no late
					// value between them.
					live := 10 + 100*(i/2) + 10*(i%2)
					put(live)
					put(live - 5)
					want = append(
						want,
						point(at(live), float64(live)),
						point(at(live-5), float64(live-5)),
					)
				}
				Eventually(points(ch)).WithTimeout(10 * time.Second).
					Should(ConsistOf(want))
				// Storage shows a commit before it reports it, so a read can send a
				// late value that then goes out again as a fill. This counts no
				// samples.
				Eventually(fills.All).Should(BeEmpty())
			})

		It("Should send once the stored values of a channel that other channels are "+
			"ahead of", func(ctx SpecContext) {
			ch := createData(ctx, telem.Float64T)
			other := createData(ctx, telem.Float64T)
			write(ctx, []telem.TimeStamp{at(100)},
				map[channel.Key]telem.Series{other.Key(): telem.NewSeriesV(100.0)})
			stream(
				ctx,
				ingest.Positions{ch.Key(): at(0), other.Key(): at(0)},
				ch,
				other,
			)
			Eventually(points(other)).Should(HaveLen(1))
			want := make([]fake.Point, 0, 4)
			for _, seconds := range [][]int{{1, 2}, {101}, {102}} {
				var (
					stamps = make([]telem.TimeStamp, len(seconds))
					values = make([]float64, len(seconds))
				)
				for i, s := range seconds {
					stamps[i], values[i] = at(s), float64(s)
					want = append(want, point(at(s), float64(s)))
				}
				persist(ctx, stamps, map[channel.Key]telem.Series{
					ch.Key(): telem.NewSeries(values),
				})
				Eventually(points(ch)).Should(Equal(want))
			}
			Eventually(fills.All).Should(BeEmpty())
			expectSamples(5)
		})

		It("Should keep a fill that Sift did not confirm", func(ctx SpecContext) {
			ch := createData(ctx, telem.Float64T)
			write(ctx, []telem.TimeStamp{at(100)},
				map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(100.0)})
			stream(ctx, ingest.Positions{ch.Key(): at(0)}, ch)
			Eventually(points(ch)).Should(HaveLen(1))
			server.Fail(status.Error(codes.Unavailable, "down"))
			write(ctx, []telem.TimeStamp{at(5), at(6)},
				map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(5.0, 6.0)})
			Eventually(points(ch)).Should(ConsistOf(
				point(at(5), 5.0), point(at(6), 6.0), point(at(100), 100.0),
			))
			Expect(rec.retryErrors()).To(HaveExactElements(
				MatchError(ContainSubstring("down")),
			))
			Eventually(fills.All).Should(BeEmpty())
			expectSamples(3)
		})

		DescribeTable("Should send what an import stores after a delete of the newest",
			func(ctx SpecContext, failures int) {
				ch := createData(ctx, telem.Float64T)
				put := func(s int) {
					GinkgoHelper()
					write(ctx, []telem.TimeStamp{at(s)}, map[channel.Key]telem.Series{
						ch.Key(): telem.NewSeriesV(float64(s)),
					})
				}
				put(5)
				put(100)
				from := ingest.Positions{ch.Key(): at(0)}
				stream(ctx, from, ch)
				Eventually(points(ch)).Should(HaveLen(2))
				Expect(framerSvc.DeleteTimeRange(
					ctx, channel.Keys{ch.Key()}, at(100).Range(at(101)),
				)).To(Succeed())
				Expect(fills.MoveBack(ch.Key(), at(5)+1)).To(BeTrue())
				for range failures {
					server.Fail(status.Error(codes.Unavailable, "down"))
				}
				put(50)
				Eventually(points(ch)).Should(ConsistOf(
					point(at(5), 5.0), point(at(50), 50.0), point(at(100), 100.0),
				))
				at100 := ingest.Positions{ch.Key(): at(100)}
				Eventually(func() ingest.Positions { return fills.Lower(at100) }).
					Should(Equal(at100))
				Eventually(func() ingest.Positions { return rec.last().Positions }).
					Should(Equal(ingest.Positions{ch.Key(): at(50) + 1}))
				expectSamples(3)
			},
			Entry("in one attempt", 0),
			Entry("after an attempt that fails", 1),
		)

		It("Should send once a fill that its position still covers",
			func(ctx SpecContext) {
				ch := createData(ctx, telem.Float64T)
				fills.Track(channel.Keys{ch.Key()})
				fills.Start(at(0))
				for _, s := range []int{100, 50, 5} {
					write(
						ctx,
						[]telem.TimeStamp{at(s)},
						map[channel.Key]telem.Series{
							ch.Key(): telem.NewSeriesV(float64(s)),
						},
					)
				}
				Expect(fills.All()).To(HaveLen(2))
				stream(ctx, ingest.Positions{ch.Key(): at(20)}, ch)
				Eventually(fills.All).Should(BeEmpty())
				Eventually(points(ch)).Should(ConsistOf(
					point(at(5), 5.0), point(at(50), 50.0), point(at(100), 100.0),
				))
				expectSamples(3)
			})

		It("Should keep a fill ahead of its position when the read of it fails",
			func(ctx SpecContext) {
				const count = 5000
				ch := createData(ctx, telem.Float64T)
				fills.Track(channel.Keys{ch.Key()})
				fills.Start(at(0))
				var (
					stamps = make([]telem.TimeStamp, count)
					values = make([]float64, count)
				)
				for i := range count {
					stamps[i] = at(100) + telem.TimeStamp(i)
					values[i] = float64(i)
				}
				write(ctx, stamps,
					map[channel.Key]telem.Series{ch.Key(): telem.NewSeries(values)})
				for _, s := range []int{50, 5} {
					write(
						ctx,
						[]telem.TimeStamp{at(s)},
						map[channel.Key]telem.Series{
							ch.Key(): telem.NewSeriesV(float64(s)),
						},
					)
				}
				late := fills.All()
				Expect(late).To(HaveLen(2))
				server.Fail(
					status.Error(codes.Unavailable, "down"),
					status.Error(codes.Unavailable, "down"),
				)
				stream(ctx, ingest.Positions{ch.Key(): at(20)}, ch)
				Eventually(fills.All).WithTimeout(10 * time.Second).Should(BeEmpty())
				Eventually(points(ch)).Should(HaveLen(count + 2))
				Expect(points(ch)()).To(ContainElements(
					point(at(5), 5.0), point(at(50), 50.0),
				))
				expectSamples(count + 2)
				mu.Lock()
				defer mu.Unlock()
				Expect(kept).To(HaveExactElements(Equal(late), Equal(late)))
			})

		It("Should send the late values of a channel that lie on the clock of another "+
			"channel", func(ctx SpecContext) {
			src, ch := createData(ctx, telem.Float64T), createData(ctx, telem.Float64T)
			put := func(s int) {
				GinkgoHelper()
				source := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:             channel.Keys{src.Key()},
					Start:            at(s),
					ControlSubject:   testSubject,
					EnableAutoCommit: new(true),
					Sync:             new(true),
				}))
				Expect(MustSucceed(source.Write(timed(
					source,
					[]telem.TimeStamp{at(s)},
					map[channel.Key]telem.Series{
						src.Key(): telem.NewSeriesV(float64(s)),
					},
				)))).To(BeTrue())
				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:             channel.Keys{ch.Key()},
					TimeOf:           src.Key(),
					Start:            at(s),
					ControlSubject:   testSubject,
					EnableAutoCommit: new(true),
					Sync:             new(true),
				}))
				Expect(w.Clocks()[ch.Key()]).To(Equal(source.Clocks()[src.Key()]))
				Expect(MustSucceed(w.Write(timed(
					w,
					[]telem.TimeStamp{at(s)},
					map[channel.Key]telem.Series{
						ch.Key(): telem.NewSeriesV(float64(s)),
					},
				)))).To(BeTrue())
				Expect(w.Close()).To(Succeed())
				Expect(source.Close()).To(Succeed())
			}
			put(100)
			stream(ctx, ingest.Positions{src.Key(): at(0), ch.Key(): at(0)}, src, ch)
			Eventually(points(ch)).Should(ConsistOf(point(at(100), 100.0)))
			Eventually(points(src)).Should(ConsistOf(point(at(100), 100.0)))
			put(5)
			want := ConsistOf(point(at(5), 5.0), point(at(100), 100.0))
			Eventually(points(src)).Should(want)
			// A fill goes away once Sift confirms it, so no fill is left to send ch.
			Eventually(fills.All).Should(BeEmpty())
			Expect(points(ch)()).To(want)
		})

		It("Should drop the fill of a channel that the engine left out",
			func(ctx SpecContext) {
				ch, mixed := createData(ctx, telem.Float64T),
					createData(ctx, telem.StringT)
				write(ctx, []telem.TimeStamp{at(100)},
					map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(100.0)})
				stream(ctx, ingest.Positions{ch.Key(): at(0), mixed.Key(): at(0)}, ch)
				fills.Track(channel.Keys{ch.Key(), mixed.Key()})
				Expect(fills.Add(late.Fill{
					Channel: mixed.Key(), TimeRange: at(5).Range(at(6)),
				})).To(BeTrue())
				Eventually(fills.All).Should(BeEmpty())
			})
	})
})
