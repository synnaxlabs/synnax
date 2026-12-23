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
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/sift/fake"
	"github.com/synnaxlabs/synnax/pkg/service/sift/ingest"
	"github.com/synnaxlabs/x/breaker"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

var _ = Describe("Fills", func() {
	const (
		index channel.Key = 1
		a     channel.Key = 2
		b     channel.Key = 3
		free  channel.Key = 4
	)

	fill := func(key channel.Key, start, end int) ingest.Fill {
		return ingest.Fill{Channel: key, TimeRange: at(start).Range(at(end))}
	}

	var fills *ingest.Fills

	BeforeEach(func() {
		fills = ingest.NewFills()
		fills.Track(map[channel.Key]channel.Key{a: index, b: index, free: 0})
	})

	Describe("Start", func() {
		It("Should replace every fill with the ones it is given", func() {
			Expect(fills.Started()).To(BeFalse())
			fills.Start(at(0))
			Expect(fills.Started()).To(BeTrue())
			Expect(fills.Add(fill(index, 1, 2))).To(BeTrue())
			fills.Start(at(0), fill(a, 5, 6))
			Expect(fills.All()).To(Equal([]ingest.Fill{fill(a, 5, 6)}))
		})
	})

	Describe("Add", func() {
		It("Should ignore a fill before Start", func() {
			Expect(fills.Add(fill(index, 1, 2))).To(BeFalse())
			fills.Start(at(0))
			Expect(fills.All()).To(BeEmpty())
		})

		DescribeTable("Should keep what the stream owes",
			func(added []ingest.Fill, last bool, want ...ingest.Fill) {
				fills.Start(at(10))
				var changed bool
				for _, f := range added {
					changed = fills.Add(f)
				}
				Expect(changed).To(Equal(last))
				Expect(fills.All()).To(Equal(want))
			},
			Entry("each of two spans with a gap",
				[]ingest.Fill{fill(index, 30, 40), fill(index, 10, 20)}, true,
				fill(index, 10, 20), fill(index, 30, 40)),
			Entry("one span for two that touch",
				[]ingest.Fill{fill(index, 10, 20), fill(index, 20, 30)}, true,
				fill(index, 10, 30)),
			Entry("one span for three that overlap",
				[]ingest.Fill{
					fill(index, 10, 20), fill(index, 30, 40), fill(index, 15, 35),
				}, true,
				fill(index, 10, 40)),
			Entry("no change for a span inside another",
				[]ingest.Fill{fill(index, 10, 20), fill(index, 12, 14)}, false,
				fill(index, 10, 20)),
			Entry("the index in place of its channels",
				[]ingest.Fill{
					fill(a, 10, 20), fill(b, 10, 20), fill(index, 10, 20),
				}, true,
				fill(index, 10, 20)),
			Entry("no channel that its index covers",
				[]ingest.Fill{fill(index, 10, 20), fill(a, 10, 20)}, false,
				fill(index, 10, 20)),
			Entry("a channel that its index covers in part",
				[]ingest.Fill{fill(index, 10, 20), fill(a, 15, 25)}, true,
				fill(index, 10, 20), fill(a, 15, 25)),
			Entry("a channel with no index beside an index",
				[]ingest.Fill{fill(index, 10, 20), fill(free, 10, 20)}, true,
				fill(index, 10, 20), fill(free, 10, 20)),
			Entry("only the part from the start on",
				[]ingest.Fill{fill(index, 5, 15)}, true,
				fill(index, 10, 15)),
		)

		It("Should join the two nearest spans of a channel above 1,000", func() {
			fills.Start(at(0))
			Expect(fills.Add(fill(free, 1, 2))).To(BeTrue())
			want := make([]ingest.Fill, 0, 1001)
			for i := range 1001 {
				start := 20 * i
				if i == 501 {
					// The gap before this span is 5 s, and every other one 10 s or
					// more.
					start -= 5
				}
				span := fill(index, start, 20*i+10)
				Expect(fills.Add(span)).To(BeTrue())
				if i == 501 {
					want[500].TimeRange.End = span.TimeRange.End
				} else {
					want = append(want, span)
				}
			}
			Expect(want).To(HaveLen(1000))
			Expect(fills.All()).To(Equal(append(want, fill(free, 1, 2))))
		})

		DescribeTable("Should ignore what the stream does not owe",
			func(f ingest.Fill) {
				fills.Start(at(10))
				Expect(fills.Add(f)).To(BeFalse())
				Expect(fills.All()).To(BeEmpty())
			},
			Entry("a span before the start", fill(index, 5, 10)),
			Entry("an empty span", fill(index, 12, 12)),
			Entry("a channel that is not tracked", fill(9, 10, 20)),
		)
	})

	Describe("Track", func() {
		It("Should drop the fills of the channels that it leaves out", func() {
			fills.Start(at(0))
			Expect(fills.Add(fill(index, 1, 2))).To(BeTrue())
			Expect(fills.Add(fill(a, 3, 4))).To(BeTrue())
			Expect(fills.Add(fill(b, 3, 4))).To(BeTrue())
			fills.Track(map[channel.Key]channel.Key{b: index})
			Expect(fills.All()).To(Equal([]ingest.Fill{
				fill(index, 1, 2), fill(b, 3, 4),
			}))
			fills.Track(map[channel.Key]channel.Key{free: 0})
			Expect(fills.All()).To(BeEmpty())
		})
	})

	Describe("Stream", func() {
		var (
			server *fake.Server
			conn   *grpc.ClientConn
			rec    *recorder
			mu     sync.Mutex
			// owed holds the fills at each checkpoint, and kept the fills at each
			// retry.
			owed, kept [][]ingest.Fill
			// onOwed receives the fills at each checkpoint, unless it is nil.
			onOwed func([]ingest.Fill)
			// clock is the clock of the engine, or the real clock when nil.
			clock xtime.Clock
			// interval is the checkpoint interval of the engine.
			interval telem.TimeSpan
		)

		BeforeEach(func() {
			server = MustOpen(fake.Open(fake.Config{}))
			conn = MustOpen(grpc.NewClient(
				server.Address(),
				grpc.WithTransportCredentials(insecure.NewCredentials()),
			))
			rec, owed, kept, onOwed, clock = &recorder{}, nil, nil, nil, nil
			interval = 10 * telem.Millisecond
			fills = ingest.NewFills()
			DeferCleanup(framerSvc.OnHistoryChange(
				func(_ context.Context, c framer.HistoryChange) {
					fills.Add(ingest.Fill{Channel: c.Key, TimeRange: c.TimeRange})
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
			var (
				keys    = channel.KeysFromChannels(channels)
				indexes = make(map[channel.Key]channel.Key, len(channels))
			)
			for _, ch := range channels {
				indexes[ch.Key()] = ch.Index()
			}
			fills.Track(indexes)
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
				Clock:   clock,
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
			go func() { done <- e.Stream(ctx, from, nil) }()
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
			idx, ch channel.Channel,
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
			write(ctx, idx, stamps,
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
			clock = newStepClock(time.Millisecond)
			idx := createIndex(ctx)
			ch := createData(ctx, idx, telem.Float64T)
			fills.Track(map[channel.Key]channel.Key{ch.Key(): idx.Key()})
			fills.Start(at(0))
			write(ctx, idx, []telem.TimeStamp{at(100)},
				map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(100.0)})
			// Storage reports the index and the channel one after the other. Both
			// reports are in before the stream starts, so it sends one fill.
			want := writeLong(ctx, idx, ch, count)
			stream(ctx, ingest.Positions{idx.Key(): at(20)}, ch)
			end := at(1).Add((count-1)*telem.Millisecond) + 1
			Eventually(fills.All).WithTimeout(10 * time.Second).Should(BeEmpty())
			// ConsistOf compares each pair, which is slow for this many points.
			Expect(points(ch)()).To(Equal(append(want, point(at(100), 100.0))))
			expectSamples(count + 1)
			mu.Lock()
			defer mu.Unlock()
			Expect(owed).To(ContainElement(HaveExactElements(SatisfyAll(
				HaveField("Channel", idx.Key()),
				HaveField("TimeRange.Start", BeNumerically(">", at(1))),
				HaveField("TimeRange.End", end),
			))))
			Expect(rec.last().Positions).To(Equal(
				ingest.Positions{idx.Key(): at(100) + 1},
			))
		})

		It("Should go on with a long fill from the last part that Sift confirmed",
			func(ctx SpecContext) {
				const count = 500
				sendInParts()
				clock = newStepClock(time.Millisecond)
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				fills.Track(map[channel.Key]channel.Key{ch.Key(): idx.Key()})
				fills.Start(at(0))
				write(ctx, idx, []telem.TimeStamp{at(100)},
					map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(100.0)})
				writeLong(ctx, idx, ch, count)
				failed := false
				onOwed = func(owed []ingest.Fill) {
					if failed || len(owed) == 0 || owed[0].TimeRange.Start <= at(1) {
						return
					}
					failed = true
					server.Fail(status.Error(codes.Unavailable, "down"))
				}
				stream(ctx, ingest.Positions{idx.Key(): at(20)}, ch)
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
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				stream(ctx, ingest.Positions{idx.Key(): at(0)}, ch)
				put := func(s int) {
					GinkgoHelper()
					write(
						ctx,
						idx,
						[]telem.TimeStamp{at(s)},
						map[channel.Key]telem.Series{
							ch.Key(): telem.NewSeriesV(float64(s)),
						},
					)
				}
				want := make([]fake.Point, 0, 2*count)
				for i := range count {
					live := 10 * (i + 1)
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

		It("Should send the fill of a channel twice at most, when storage gives its "+
			"next value", func(ctx SpecContext) {
			idx := createIndex(ctx)
			ch := createData(ctx, idx, telem.Float64T)
			other := createData(ctx, idx, telem.Float64T)
			write(ctx, idx, []telem.TimeStamp{at(100)},
				map[channel.Key]telem.Series{other.Key(): telem.NewSeriesV(100.0)})
			stream(ctx, ingest.Positions{idx.Key(): at(0)}, ch, other)
			Eventually(points(other)).Should(HaveLen(1))
			keys := channel.Keys{idx.Key(), ch.Key()}
			persist(ctx, at(1), keys,
				telem.NewSeriesV(at(1), at(2)), telem.NewSeriesV(1.0, 2.0))
			Eventually(points(ch)).Should(HaveLen(2))
			expectSamples(3)
			// A fill moves no time of a last value, so the read that finds the next
			// value sends the two values of the fill again.
			persist(ctx, at(101), keys,
				telem.NewSeriesV(at(101)), telem.NewSeriesV(101.0))
			expectSamples(6)
			persist(ctx, at(102), keys,
				telem.NewSeriesV(at(102)), telem.NewSeriesV(102.0))
			expectSamples(7)
			Expect(points(ch)()).To(Equal([]fake.Point{
				point(at(1), 1.0),
				point(at(2), 2.0),
				point(at(101), 101.0),
				point(at(102), 102.0),
			}))
			Expect(fills.All()).To(BeEmpty())
		})

		It("Should keep a fill that Sift did not confirm", func(ctx SpecContext) {
			idx := createIndex(ctx)
			ch := createData(ctx, idx, telem.Float64T)
			write(ctx, idx, []telem.TimeStamp{at(100)},
				map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(100.0)})
			stream(ctx, ingest.Positions{idx.Key(): at(0)}, ch)
			Eventually(points(ch)).Should(HaveLen(1))
			server.Fail(status.Error(codes.Unavailable, "down"))
			write(ctx, idx, []telem.TimeStamp{at(5), at(6)},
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

		It("Should send once a fill that its position still covers",
			func(ctx SpecContext) {
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				fills.Track(map[channel.Key]channel.Key{ch.Key(): idx.Key()})
				fills.Start(at(0))
				for _, s := range []int{100, 50, 5} {
					write(
						ctx,
						idx,
						[]telem.TimeStamp{at(s)},
						map[channel.Key]telem.Series{
							ch.Key(): telem.NewSeriesV(float64(s)),
						},
					)
				}
				Expect(fills.All()).To(HaveLen(2))
				stream(ctx, ingest.Positions{idx.Key(): at(20)}, ch)
				Eventually(fills.All).Should(BeEmpty())
				Eventually(points(ch)).Should(ConsistOf(
					point(at(5), 5.0), point(at(50), 50.0), point(at(100), 100.0),
				))
				expectSamples(3)
			})

		It("Should keep a fill ahead of its position when the read of it fails",
			func(ctx SpecContext) {
				const count = 5000
				idx := createIndex(ctx)
				ch := createData(ctx, idx, telem.Float64T)
				fills.Track(map[channel.Key]channel.Key{ch.Key(): idx.Key()})
				fills.Start(at(0))
				var (
					stamps = make([]telem.TimeStamp, count)
					values = make([]float64, count)
				)
				for i := range count {
					stamps[i] = at(100) + telem.TimeStamp(i)
					values[i] = float64(i)
				}
				write(ctx, idx, stamps,
					map[channel.Key]telem.Series{ch.Key(): telem.NewSeries(values)})
				for _, s := range []int{50, 5} {
					write(
						ctx,
						idx,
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
				stream(ctx, ingest.Positions{idx.Key(): at(20)}, ch)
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

		It("Should send the late values of a channel with no index",
			func(ctx SpecContext) {
				ch := createData(ctx, channel.Channel{}, telem.Float64T)
				put := func(s int) {
					GinkgoHelper()
					w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
						Keys:           channel.Keys{ch.Key()},
						TimeGroups:     []channel.Keys{{ch.Key()}},
						Start:          at(s),
						ControlSubject: testSubject,
						Sync:           new(true),
					}))
					clock := w.Clocks[ch.Key()]
					stamps := telem.NewSeriesV(at(s))
					value := telem.NewSeriesV(float64(s))
					stamps.Clock, value.Clock = uint32(clock), uint32(clock)
					Expect(MustSucceed(w.Write(frame.NewMulti(
						channel.Keys{clock, ch.Key()},
						[]telem.Series{stamps, value},
					)))).To(BeTrue())
					Expect(w.Close()).To(Succeed())
				}
				put(100)
				stream(ctx, ingest.Positions{ch.Key(): at(0)}, ch)
				Eventually(points(ch)).Should(HaveLen(1))
				put(5)
				Eventually(points(ch)).Should(ConsistOf(
					point(at(5), 5.0), point(at(100), 100.0),
				))
				Eventually(fills.All).Should(BeEmpty())
				expectSamples(2)
				Expect(rec.last().Positions).To(Equal(
					ingest.Positions{ch.Key(): at(100) + 1},
				))
			})

		It("Should send the late values of a channel with no index that lie on the "+
			"index of another channel", func(ctx SpecContext) {
			idx := createIndex(ctx)
			src := createData(ctx, idx, telem.Float64T)
			ch := createData(ctx, channel.Channel{}, telem.Float64T)
			put := func(s int) {
				GinkgoHelper()
				source := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:             channel.Keys{idx.Key(), src.Key()},
					Start:            at(s),
					ControlSubject:   testSubject,
					EnableAutoCommit: new(true),
					Sync:             new(true),
				}))
				Expect(MustSucceed(source.Write(frame.NewMulti(
					channel.Keys{idx.Key(), src.Key()},
					[]telem.Series{
						telem.NewSeriesV(at(s)),
						telem.NewSeriesV(float64(s)),
					},
				)))).To(BeTrue())
				w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
					Keys:             channel.Keys{ch.Key()},
					TimeOf:           src.Key(),
					Start:            at(s),
					ControlSubject:   testSubject,
					EnableAutoCommit: new(true),
					Sync:             new(true),
				}))
				Expect(w.Clocks[ch.Key()]).To(Equal(idx.Key()))
				Expect(MustSucceed(w.Write(
					frame.NewUnary(ch.Key(), telem.NewSeriesV(float64(s))),
				))).To(BeTrue())
				Expect(w.Close()).To(Succeed())
				Expect(source.Close()).To(Succeed())
			}
			put(100)
			stream(ctx, ingest.Positions{idx.Key(): at(0), ch.Key(): at(0)}, src, ch)
			Eventually(points(ch)).Should(ConsistOf(point(at(100), 100.0)))
			Eventually(points(src)).Should(ConsistOf(point(at(100), 100.0)))
			put(5)
			want := ConsistOf(point(at(5), 5.0), point(at(100), 100.0))
			Eventually(points(src)).Should(want)
			// A fill goes away once Sift confirms it, so no fill is left to send ch.
			Eventually(fills.All).Should(BeEmpty())
			Expect(points(ch)()).To(want)
		})

		It("Should skip the values that its index does not time in a fill",
			func(ctx SpecContext) {
				idxA, idxB := createIndex(ctx), createIndex(ctx)
				ch := createData(ctx, idxB, telem.Float64T)
				write(ctx, idxB, []telem.TimeStamp{at(100)},
					map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(100.0)})
				// The framer times each channel by its index, so only storage can put
				// ch on the clock of idxA, as before a move of the channel.
				clock, key := uint32(idxA.Key()), uint32(ch.Key())
				w := MustSucceed(node.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
					Clock:    clock,
					Channels: []cesium.ChannelKey{clock, key},
					Types: map[cesium.ChannelKey]telem.DataType{
						clock: telem.TimestampT,
						key:   telem.Float64T,
					},
					Start: at(5),
				}))
				MustSucceed2(w.Write(ctx, telem.MultiFrame(
					[]cesium.ChannelKey{clock, key},
					[]telem.Series{telem.NewSeriesV(at(5)), telem.NewSeriesV(5.0)},
				), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
				stream(ctx, ingest.Positions{idxB.Key(): at(50)}, ch)
				Eventually(points(ch)).Should(HaveLen(1))
				write(ctx, idxB, []telem.TimeStamp{at(4), at(5), at(6)}, nil)
				Eventually(fills.All).Should(BeEmpty())
				Expect(rec.retryErrors()).To(BeEmpty())
				Expect(points(ch)()).To(ConsistOf(point(at(100), 100.0)))
			})

		It("Should drop the fill of a channel that the engine left out",
			func(ctx SpecContext) {
				idx := createIndex(ctx)
				ch, mixed := createData(ctx, idx, telem.Float64T),
					createData(ctx, idx, telem.StringT)
				write(ctx, idx, []telem.TimeStamp{at(100)},
					map[channel.Key]telem.Series{ch.Key(): telem.NewSeriesV(100.0)})
				stream(ctx, ingest.Positions{idx.Key(): at(0)}, ch)
				fills.Track(map[channel.Key]channel.Key{
					ch.Key(): idx.Key(), mixed.Key(): idx.Key(),
				})
				Expect(fills.Add(ingest.Fill{
					Channel: mixed.Key(), TimeRange: at(5).Range(at(6)),
				})).To(BeTrue())
				Eventually(fills.All).Should(BeEmpty())
			})
	})
})
