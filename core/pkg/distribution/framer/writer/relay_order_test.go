// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	"context"
	"slices"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("The relay of an auto commit session", func() {
	var (
		r  *testRelay
		db *testDB
		// The session clock writes src, and the sessions of data take its time.
		src, data cesium.ChannelKey
	)
	BeforeEach(func(ctx SpecContext) {
		r = newTestRelay(10_000)
		db = mustOpenRelayDB(ctx, r)
		src, data = db.createStored(
			ctx,
			telem.Int64T,
		), db.createStored(
			ctx,
			telem.Int64T,
		)
	})
	// openWith opens a session of name in mode on keys from start at auths, which auto
	// commits.
	openWith := func(
		ctx context.Context,
		name string,
		mode writer.Mode,
		start telem.TimeStamp,
		keys []cesium.ChannelKey,
		auths ...control.Authority,
	) *writer.Writer {
		GinkgoHelper()
		return db.openSession(ctx, name, mode, keys, start, true, auths...)
	}
	// openAt opens a session of name that persists and streams keys from 10 seconds at
	// auths.
	openAt := func(
		ctx context.Context,
		name string,
		keys []cesium.ChannelKey,
		auths ...control.Authority,
	) *writer.Writer {
		GinkgoHelper()
		return openWith(
			ctx,
			name,
			writer.ModePersistStream,
			10*telem.SecondTS,
			keys,
			auths...,
		)
	}
	// openOf opens a session of name that persists and streams keys at the times of src
	// from start at auths.
	openOf := func(
		ctx context.Context,
		name string,
		start telem.TimeStamp,
		keys []cesium.ChannelKey,
		auths ...control.Authority,
	) *writer.Writer {
		GinkgoHelper()
		return MustSucceed(db.svc.Open(ctx, writer.Config{
			ControlSubject:           control.Subject{Key: name, Name: name},
			Keys:                     channel.KeysFromUint32(keys),
			TimeOf:                   channel.Key(src),
			Start:                    start,
			Mode:                     writer.ModePersistStream,
			Authorities:              auths,
			EnableAutoCommit:         new(true),
			AutoIndexPersistInterval: telem.Hour,
			Sync:                     new(true),
		}))
	}
	// write writes fr through w in a goroutine, and returns the channel that gets
	// whether w had control.
	write := func(w *writer.Writer, fr frame.Frame) <-chan bool {
		authorized := make(chan bool, 1)
		go func() {
			defer GinkgoRecover()
			authorized <- MustSucceed(w.Write(fr))
		}()
		return authorized
	}
	// clockAt returns a frame of src for w with a sample at each of seconds.
	clockAt := func(w *writer.Writer, seconds ...telem.TimeStamp) frame.Frame {
		GinkgoHelper()
		return clockedFrame(w, channel.Keys{channel.Key(src)}, seconds...)
	}
	// timesIn returns the stamps that fr holds under the clock of src in w.
	timesIn := func(w *writer.Writer, fr frame.Frame) []byte {
		return DataOf(fr.Get(w.Clocks[channel.Key(src)]))
	}
	values := func(key cesium.ChannelKey, v ...int64) frame.Frame {
		return frame.NewUnary(channel.Key(key), telem.NewSeriesV(v...))
	}
	// stamps returns the stamps of src that reads can see.
	stamps := func(ctx context.Context) []telem.TimeStamp {
		GinkgoHelper()
		return db.stamps(ctx, src)
	}
	stampsAt := func(seconds ...telem.TimeStamp) []telem.TimeStamp {
		return telem.NewSeriesSecondsTSV(seconds...).Unmarshal[telem.TimeStamp]()
	}
	secondsAt := func(seconds ...telem.TimeStamp) []byte {
		return telem.NewSeriesSecondsTSV(seconds...).Data
	}
	// next returns the next frame that a session relays.
	next := func(ctx SpecContext) frame.Frame {
		GinkgoHelper()
		var res relay.Response
		Eventually(ctx, db.writes.Outlet()).Should(Receive(&res))
		return res.Frame
	}
	// expectSeries expects the series of key in fr to hold the data of want.
	expectSeries := func(fr frame.Frame, key cesium.ChannelKey, want telem.Series) {
		GinkgoHelper()
		Expect(fr.Get(channel.Key(key)).Series).To(ConsistOf(MatchSeriesData(want)))
	}
	// openHolder opens a session that writes src at 10 seconds at authority 100. A
	// session that takeControl raises then takes src from it at its next write.
	openHolder := func(ctx SpecContext, sessionCtx context.Context) *writer.Writer {
		GinkgoHelper()
		w := openAt(sessionCtx, "holder", []cesium.ChannelKey{src}, 100)
		Expect(w.Write(clockAt(w, 10))).To(BeTrue())
		next(ctx)
		return w
	}
	// takeControl raises w above the holder of src, which keeps the control that its
	// running write read.
	takeControl := func(w *writer.Writer) {
		GinkgoHelper()
		Expect(w.SetAuthority(writer.Config{
			Keys:        channel.Keys{channel.Key(src)},
			Authorities: []control.Authority{200},
		})).To(Succeed())
	}

	It("Should store its stamps before it relays them, and let another session that "+
		"takes its time from them write before that relay", func(ctx SpecContext) {
		clock := openAt(ctx, "clock", []cesium.ChannelKey{src})
		Expect(clock.Write(clockAt(clock, 10))).To(BeTrue())
		Expect(timesIn(clock, next(ctx))).To(Equal(secondsAt(10)))
		d := openOf(ctx, "data", 10*telem.SecondTS, []cesium.ChannelKey{data})
		var visible []telem.TimeStamp
		r.onSend(func() {
			defer GinkgoRecover()
			visible = stamps(ctx)
			Eventually(ctx, write(d, values(data, 1, 2, 3))).
				Should(Receive(BeTrue()))
		})
		Expect(clock.Write(clockAt(clock, 11, 12))).To(BeTrue())
		Expect(visible).To(Equal(stampsAt(10, 11, 12)))
		repeat := next(ctx)
		expectSeries(repeat, data, telem.NewSeriesV[int64](1, 2, 3))
		Expect(timesIn(clock, repeat)).To(Equal(secondsAt(10, 11, 12)))
		Expect(timesIn(clock, next(ctx))).To(Equal(secondsAt(11, 12)))
		Expect(db.stamps(ctx, data)).To(Equal(stampsAt(10, 11, 12)))
		Expect(d.Close()).To(Succeed())
		Expect(clock.Close()).To(Succeed())
	})

	It("Should store each frame before it relays it", func(ctx SpecContext) {
		clock := openAt(ctx, "clock", []cesium.ChannelKey{src})
		d := openOf(ctx, "data", 10*telem.SecondTS, []cesium.ChannelKey{data})
		var srcTimes, dataTimes []telem.TimeStamp
		var srcStored, dataStored []int64
		r.onSend(func() {
			defer GinkgoRecover()
			srcTimes = stamps(ctx)
			srcStored = db.values(ctx, telem.TimeRangeMax, src)
		})
		Expect(clock.Write(clockAt(clock, 10, 11, 12))).To(BeTrue())
		Expect(srcTimes).To(Equal(stampsAt(10, 11, 12)))
		Expect(srcStored).To(Equal([]int64{10, 11, 12}))
		next(ctx)
		// A session that takes its time from src relays the stamps of its samples too.
		r.onSend(func() {
			defer GinkgoRecover()
			dataTimes = db.stamps(ctx, data)
			dataStored = db.values(ctx, telem.TimeRangeMax, data)
		})
		Expect(d.Write(values(data, 4, 5, 6))).To(BeTrue())
		Expect(dataTimes).To(Equal(stampsAt(10, 11, 12)))
		Expect(dataStored).To(Equal([]int64{4, 5, 6}))
		repeat := next(ctx)
		expectSeries(repeat, data, telem.NewSeriesV[int64](4, 5, 6))
		Expect(timesIn(clock, repeat)).To(Equal(secondsAt(10, 11, 12)))
		Expect(d.Close()).To(Succeed())
		Expect(clock.Close()).To(Succeed())
	})

	It("Should relay nothing and fail the session when the commit of a write fails",
		func(ctx SpecContext) {
			v := GenerateChannelKey()
			Expect(db.CreateChannel(ctx, virtualChannel(v))).To(Succeed())
			s := openWith(
				ctx,
				"source",
				writer.ModePersistStream,
				5*telem.SecondTS,
				[]cesium.ChannelKey{src},
			)
			Expect(s.Write(clockAt(s, 5, 6))).To(BeTrue())
			next(ctx)
			// w takes its time from src from 7 seconds, which src does not stamp yet.
			w := openOf(ctx, "time-of", 7*telem.SecondTS, []cesium.ChannelKey{data, v})
			Expect(w.Write(values(data, 1, 2))).To(BeTrue())
			next(ctx)
			// No writer of src can stamp 7 seconds once s closes, so the next commit of
			// w fails.
			Expect(s.Close()).To(Succeed())
			noSample := SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(func(err error) bool {
					return errors.Is(err, cesium.ErrNoSampleAtStart)
				}, "is cesium.ErrNoSampleAtStart"),
			)
			Expect(w.Write(frame.NewMulti(
				[]channel.Key{channel.Key(data), channel.Key(v)},
				[]telem.Series{
					telem.NewSeriesV[int64](3, 4),
					telem.NewSeriesV[int64](9),
				},
			))).Error().To(noSample)
			Expect(w.Close()).To(noSample)
			Expect(db.writes.Outlet()).ToNot(Receive())
		})

	It("Should relay the samples of the leader of a shared channel before the session "+
		"that leads it next relays its own", func(ctx SpecContext) {
		shared := GenerateChannelKey()
		Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
			Key:         shared,
			DataType:    telem.Int64T,
			Concurrency: cesiumtestutil.Concurrency(control.ConcurrencyShared),
		})).To(Succeed())
		at := func(w *writer.Writer, seconds ...telem.TimeStamp) frame.Frame {
			GinkgoHelper()
			return clockedFrame(w, channel.Keys{channel.Key(shared)}, seconds...)
		}
		// b opens first below clock, so once it rises to the authority of clock, it
		// leads the channel that both share, and clock keeps control.
		b := openAt(ctx, "b", []cesium.ChannelKey{shared}, 90)
		clock := openAt(ctx, "clock", []cesium.ChannelKey{shared}, 100)
		Expect(clock.Write(at(clock, 10))).To(BeTrue())
		next(ctx)
		var bWrites <-chan bool
		r.onSend(func() {
			defer GinkgoRecover()
			Expect(b.SetAuthority(writer.Config{
				Keys:        channel.Keys{channel.Key(shared)},
				Authorities: []control.Authority{100},
			})).To(Succeed())
			bWrites = write(b, at(b, 13))
			// The move of the channel to b would commit the samples 11 and 12 of clock,
			// so b waits for the relay of clock.
			Consistently(bWrites, 200*time.Millisecond).ShouldNot(Receive())
		})
		Expect(clock.Write(at(clock, 11, 12))).To(BeTrue())
		Eventually(ctx, bWrites).Should(Receive(BeTrue()))
		expectSeries(next(ctx), shared, telem.NewSeriesV[int64](11, 12))
		expectSeries(next(ctx), shared, telem.NewSeriesV[int64](13))
		Expect(b.Close()).To(Succeed())
		Expect(clock.Close()).To(Succeed())
	})

	It(
		"Should let a session that waits for the relay of the holder of a channel go on "+
			"when that relay fails",
		func(ctx SpecContext) {
			// The relay holds one frame that no one reads, so the next send waits.
			r = newTestRelay(1)
			db = mustOpenRelayDB(ctx, r)
			src, data = db.createStored(
				ctx,
				telem.Int64T,
			), db.createStored(
				ctx,
				telem.Int64T,
			)
			holderCtx, cancel := context.WithCancel(ctx)
			DeferCleanup(cancel)
			holder := openHolder(ctx, holderCtx)
			b := openAt(ctx, "b", []cesium.ChannelKey{src}, 90)
			r.Inlet() <- relay.Response{}
			var bWrites <-chan bool
			r.onSend(func() {
				defer GinkgoRecover()
				takeControl(b)
				bWrites = write(b, clockAt(b, 13))
				Consistently(bWrites, 200*time.Millisecond).ShouldNot(Receive())
				cancel()
			})
			Expect(holder.Write(clockAt(holder, 11, 12))).Error().
				To(MatchError(writer.ErrClosed))
			Eventually(ctx, db.writes.Outlet()).Should(Receive())
			Eventually(ctx, bWrites).Should(Receive(BeTrue()))
			expectSeries(next(ctx), src, telem.NewSeriesV[int64](13))
			Expect(b.Close()).To(Succeed())
			Expect(holder.Close()).To(Succeed())
			// The failed write stored its samples before its relay, so they stay.
			Expect(stamps(ctx)).To(Equal(stampsAt(10, 11, 12, 13)))
		},
	)

	It(
		"Should let a write that waits for a leased channel go on while the session that "+
			"lost it waits for the relay of a holder",
		func(ctx SpecContext) {
			v := GenerateChannelKey()
			Expect(db.CreateChannel(ctx, virtualChannel(v))).To(Succeed())
			holder := openHolder(ctx, ctx)
			b := openAt(ctx, "b", []cesium.ChannelKey{src, v}, 90, 1)
			var bWrites <-chan bool
			r.onSend(func() {
				defer GinkgoRecover()
				takeControl(b)
				fr := clockAt(b, 13, 14)
				bWrites = write(
					b,
					fr.Append(channel.Key(v), telem.NewSeriesV[int64](7)),
				)
				Consistently(bWrites, 200*time.Millisecond).ShouldNot(Receive())
				// h takes v from the write of b in flight, so the write of h waits
				// until b drops v. b drops it while it waits for the relay of holder,
				// which this hook holds until h writes.
				h := openAt(ctx, "h", []cesium.ChannelKey{v}, 2)
				Eventually(ctx, write(h, values(v, 8))).Should(Receive(BeTrue()))
				Expect(h.Close()).To(Succeed())
			})
			Expect(holder.Write(clockAt(holder, 11, 12))).To(BeTrue())
			// b lost v during its write, so the write refuses it.
			Eventually(ctx, bWrites).Should(Receive(BeFalse()))
			expectSeries(next(ctx), v, telem.NewSeriesV[int64](8))
			Expect(timesIn(holder, next(ctx))).To(Equal(secondsAt(11, 12)))
			taken := next(ctx)
			Expect(timesIn(b, taken)).To(Equal(secondsAt(13, 14)))
			expectSeries(taken, src, telem.NewSeriesV[int64](13, 14))
			Expect(taken.Get(channel.Key(v)).Series).To(BeEmpty())
			Expect(b.Close()).To(Succeed())
			Expect(holder.Close()).To(Succeed())
		},
	)

	It("Should let a session take a channel from a holder that writes back to back, "+
		"and relay no sample of the holder after its own", func(ctx SpecContext) {
		holder := openHolder(ctx, ctx)
		b := openAt(ctx, "b", []cesium.ChannelKey{src}, 90)
		var (
			relayed []frame.Frame
			writes  atomic.Int64
			stopped = make(chan struct{})
			drained = make(chan struct{})
		)
		// The stream takes the frames as they come, so no session waits on a full
		// stream.
		go func() {
			defer close(drained)
			for {
				select {
				case res := <-db.writes.Outlet():
					relayed = append(relayed, res.Frame)
				case <-stopped:
					for {
						select {
						case res := <-db.writes.Outlet():
							relayed = append(relayed, res.Frame)
						default:
							return
						}
					}
				}
			}
		}()
		// holder writes until b takes src from it.
		lost := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(lost)
			for t := telem.TimeStamp(11); MustSucceed(holder.Write(clockAt(holder, t))); t++ {
				writes.Add(1)
			}
		}()
		Eventually(ctx, writes.Load).Should(BeNumerically(">=", 50))
		// b starts its write while a write of holder waits for its relay.
		started := make(chan (<-chan bool), 1)
		r.onSend(func() {
			defer GinkgoRecover()
			takeControl(b)
			started <- write(b, clockAt(b, 1_000_000))
		})
		var bWrites <-chan bool
		Eventually(ctx, started).Should(Receive(&bWrites))
		Eventually(bWrites, 2*time.Second).Should(Receive(BeTrue()))
		Eventually(ctx, lost).Should(BeClosed())
		close(stopped)
		Eventually(ctx, drained).Should(BeClosed())
		// The write that holder lost control for relays a frame with no series.
		relayed = slices.DeleteFunc(relayed, func(fr frame.Frame) bool {
			return fr.Empty()
		})
		Expect(relayed).To(HaveLen(int(writes.Load()) + 1))
		expectSeries(
			relayed[len(relayed)-1],
			src,
			telem.NewSeriesV[int64](1_000_000),
		)
		Expect(b.Close()).To(Succeed())
		Expect(holder.Close()).To(Succeed())
	})

	It("Should let two sessions that each take a channel of the other write at once",
		func(ctx SpecContext) {
			ax, bx := db.createStored(
				ctx,
				telem.Int64T,
			), db.createStored(
				ctx,
				telem.Int64T,
			)
			ay, by := db.createStored(
				ctx,
				telem.Int64T,
			), db.createStored(
				ctx,
				telem.Int64T,
			)
			openGroups := func(
				name string,
				auths []control.Authority,
				groups ...[]cesium.ChannelKey,
			) *writer.Writer {
				GinkgoHelper()
				return MustSucceed(db.svc.Open(ctx, writer.Config{
					ControlSubject: control.Subject{Key: name, Name: name},
					Keys:           channel.KeysFromUint32(slices.Concat(groups...)),
					TimeGroups: []channel.Keys{
						channel.KeysFromUint32(groups[0]),
						channel.KeysFromUint32(groups[1]),
					},
					Start:                    10 * telem.SecondTS,
					Authorities:              auths,
					EnableAutoCommit:         new(true),
					AutoIndexPersistInterval: telem.Hour,
					Sync:                     new(true),
				}))
			}
			multi := func(
				w *writer.Writer,
				second telem.TimeStamp,
				keys []cesium.ChannelKey,
			) frame.Frame {
				GinkgoHelper()
				return clockedFrame(w, channel.KeysFromUint32(keys), second)
			}
			// a writes ax and bx on one clock, and b writes by and ay on another. Each
			// then takes the channel that the other wrote, on a clock of its own.
			auths := []control.Authority{100, 100, 50}
			a := openGroups("a", auths,
				[]cesium.ChannelKey{ax, bx}, []cesium.ChannelKey{ay})
			b := openGroups("b", auths,
				[]cesium.ChannelKey{by, ay}, []cesium.ChannelKey{bx})
			Expect(a.Write(multi(a, 10, []cesium.ChannelKey{ax, bx}))).To(BeTrue())
			next(ctx)
			Expect(b.Write(multi(b, 10, []cesium.ChannelKey{by, ay}))).To(BeTrue())
			next(ctx)
			Expect(a.SetAuthority(writer.Config{
				Keys:        channel.Keys{channel.Key(ay)},
				Authorities: []control.Authority{200},
			})).To(Succeed())
			Expect(b.SetAuthority(writer.Config{
				Keys:        channel.Keys{channel.Key(bx)},
				Authorities: []control.Authority{200},
			})).To(Succeed())
			// If a session held one of its groups while it waited for the other, b
			// would wait for a on bx while a waits for b on ay.
			var aWrites <-chan bool
			r.onSend(func() {
				defer GinkgoRecover()
				aWrites = write(a, multi(a, 11, []cesium.ChannelKey{ax, bx, ay}))
				// The handoff of ay from b would commit the write of b in flight, so a
				// waits for the relay of b.
				Consistently(aWrites, 200*time.Millisecond).ShouldNot(Receive())
			})
			// Each session lacks the channel that the other took, so its writes refuse
			// it.
			Expect(b.Write(multi(b, 11, []cesium.ChannelKey{by, ay}))).To(BeFalse())
			bWrites := write(b, multi(b, 12, []cesium.ChannelKey{by, ay, bx}))
			Eventually(aWrites, 5*time.Second).Should(Receive(BeFalse()))
			Eventually(bWrites, 5*time.Second).Should(Receive(BeFalse()))
			Expect(a.Close()).To(Succeed())
			Expect(b.Close()).To(Succeed())
			for key, want := range map[cesium.ChannelKey][]int64{
				ax: {10, 11},
				bx: {10, 12},
				ay: {10, 11},
				by: {10, 11, 12},
			} {
				Expect(db.values(ctx, telem.TimeRangeMax, key)).To(Equal(want))
			}
		})
})
