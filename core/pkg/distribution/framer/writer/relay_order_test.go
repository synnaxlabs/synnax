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
	"sync"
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
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("The relay of an auto commit session", func() {
	var (
		r         *testRelay
		db        *testDB
		idx, data cesium.ChannelKey
	)
	BeforeEach(func(ctx SpecContext) {
		r = newTestRelay(10_000)
		db = mustOpenRelayDB(ctx, r)
		idx, data = db.createIndexed(ctx, telem.Int64T)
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
	// open opens a session of name in mode on keys at the absolute authority.
	open := func(
		ctx context.Context,
		name string,
		mode writer.Mode,
		keys ...cesium.ChannelKey,
	) *writer.Writer {
		GinkgoHelper()
		return openWith(
			ctx,
			name,
			mode,
			10*telem.SecondTS,
			keys,
			control.AuthorityAbsolute,
		)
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
	clockAt := func(seconds ...telem.TimeStamp) frame.Frame {
		return frame.NewUnary(channel.Key(idx), telem.NewSeriesSecondsTSV(seconds...))
	}
	values := func(key cesium.ChannelKey, v ...int64) frame.Frame {
		return frame.NewUnary(channel.Key(key), telem.NewSeriesV(v...))
	}
	// stamps returns the bytes of the stamps of the clock that reads can see.
	stamps := func(ctx context.Context) []byte {
		GinkgoHelper()
		return DataOf(MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx)).Get(idx))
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
	// openHolders opens the session clock, which writes idx at 10 seconds, and the
	// session c, which writes 1 to data at that stamp, both at authority 100. The data
	// session b, at authority 200 on data, then takes data from c at its next write.
	openHolders := func(
		ctx SpecContext,
		clockCtx context.Context,
	) (clock, c *writer.Writer) {
		GinkgoHelper()
		clock = openAt(clockCtx, "clock", []cesium.ChannelKey{idx}, 100)
		Expect(clock.Write(clockAt(10))).To(BeTrue())
		next(ctx)
		c = openAt(ctx, "c", []cesium.ChannelKey{data}, 100)
		Expect(c.Write(values(data, 1))).To(BeTrue())
		next(ctx)
		return clock, c
	}

	DescribeTable(
		"Should store its stamps before it relays them, and relay them before "+
			"another session that writes data on them",
		func(ctx SpecContext, mode writer.Mode) {
			clock := open(ctx, "clock", writer.ModePersistStream, idx)
			Expect(clock.Write(clockAt(10))).To(BeTrue())
			Expect(next(ctx).Get(channel.Key(idx)).Series).
				To(ConsistOf(MatchSeriesData(telem.NewSeriesSecondsTSV(10))))
			d := open(ctx, "data", mode, data)
			var (
				visible []byte
				dWrites <-chan bool
			)
			r.onSend(func() {
				defer GinkgoRecover()
				visible = stamps(ctx)
				dWrites = write(d, values(data, 1, 2, 3))
				// Cesium gives d the stamps 11 and 12 that clock stored, so d waits for
				// the relay of clock.
				Consistently(dWrites, 200*time.Millisecond).ShouldNot(Receive())
			})
			Expect(clock.Write(clockAt(11, 12))).To(BeTrue())
			Eventually(ctx, dWrites).Should(Receive(BeTrue()))
			Expect(visible).To(Equal(secondsAt(10, 11, 12)))
			Expect(next(ctx).Get(channel.Key(idx)).Series).
				To(ConsistOf(MatchSeriesData(telem.NewSeriesSecondsTSV(11, 12))))
			repeat := next(ctx)
			Expect(DataOf(repeat.Get(channel.Key(data)))).
				To(Equal(telem.NewSeriesV[int64](1, 2, 3).Data))
			Expect(
				DataOf(repeat.Get(channel.Key(idx))),
			).To(Equal(secondsAt(10, 11, 12)))
			Expect(stamps(ctx)).To(Equal(secondsAt(10, 11, 12)))
			Expect(d.Close()).To(Succeed())
			Expect(clock.Close()).To(Succeed())
		},
		Entry("with the data on an own writer", writer.ModeStreamOnly),
		Entry("with two sessions on shared writers", writer.ModePersistStream),
	)

	It("Should store each frame before it relays it", func(ctx SpecContext) {
		other := GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesiumtestutil.Channel{Key: other, Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
		clock := open(ctx, "clock", writer.ModePersistStream, idx, data)
		d := open(ctx, "other", writer.ModePersistStream, other)
		// stored returns the bytes of key that reads can see in the span of the frames.
		stored := func(key cesium.ChannelKey) []byte {
			GinkgoHelper()
			span := (10 * telem.SecondTS).Range(13 * telem.SecondTS)
			return DataOf(MustSucceed(db.Read(ctx, span, key)).Get(key))
		}
		var clockStored, dataStored, otherStored []byte
		r.onSend(func() {
			defer GinkgoRecover()
			clockStored, dataStored = stored(idx), stored(data)
		})
		Expect(clock.Write(frame.NewMulti(
			[]channel.Key{channel.Key(idx), channel.Key(data)},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(10, 11, 12),
				telem.NewSeriesV[int64](1, 2, 3),
			},
		))).To(BeTrue())
		Expect(clockStored).To(Equal(secondsAt(10, 11, 12)))
		Expect(dataStored).To(Equal(telem.NewSeriesV[int64](1, 2, 3).Data))
		next(ctx)
		// A session of data alone relays the stamps of its samples too.
		r.onSend(func() {
			defer GinkgoRecover()
			otherStored = stored(other)
		})
		Expect(d.Write(values(other, 4, 5, 6))).To(BeTrue())
		Expect(otherStored).To(Equal(telem.NewSeriesV[int64](4, 5, 6).Data))
		repeat := next(ctx)
		Expect(DataOf(repeat.Get(channel.Key(other)))).
			To(Equal(telem.NewSeriesV[int64](4, 5, 6).Data))
		Expect(DataOf(repeat.Get(channel.Key(idx)))).To(Equal(secondsAt(10, 11, 12)))
		Expect(d.Close()).To(Succeed())
		Expect(clock.Close()).To(Succeed())
	})

	It("Should relay nothing and fail the session when the commit of a write fails",
		func(ctx SpecContext) {
			src, a, v := GenerateChannelKey(), GenerateChannelKey(), GenerateChannelKey()
			Expect(db.CreateChannel(
				ctx,
				cesiumtestutil.Channel{Key: src, Index: idx, DataType: telem.Int64T},
				cesiumtestutil.Channel{Key: a, Index: idx, DataType: telem.Int64T},
				virtualChannel(v),
			)).To(Succeed())
			s := openWith(
				ctx,
				"source",
				writer.ModePersistStream,
				5*telem.SecondTS,
				[]cesium.ChannelKey{idx, src},
			)
			Expect(s.Write(frame.NewMulti(
				[]channel.Key{channel.Key(idx), channel.Key(src)},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(5, 6),
					telem.NewSeriesV[int64](1, 2),
				},
			))).To(BeTrue())
			next(ctx)
			// w takes its time from src from 7 seconds, which src does not stamp yet.
			w := MustSucceed(db.svc.Open(ctx, writer.Config{
				ControlSubject: control.Subject{
					Key:  "time-of",
					Name: "time-of",
				},
				Keys:                     channel.Keys{channel.Key(a), channel.Key(v)},
				TimeOf:                   channel.Key(src),
				Start:                    7 * telem.SecondTS,
				Mode:                     writer.ModePersistStream,
				EnableAutoCommit:         new(true),
				AutoIndexPersistInterval: telem.Hour,
				Sync:                     new(true),
			}))
			Expect(w.Write(values(a, 1, 2))).To(BeTrue())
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
				[]channel.Key{channel.Key(a), channel.Key(v)},
				[]telem.Series{
					telem.NewSeriesV[int64](3, 4),
					telem.NewSeriesV[int64](9),
				},
			))).Error().To(noSample)
			Expect(w.Close()).To(noSample)
			Expect(db.writes.Outlet()).ToNot(Receive())
		})

	It("Should let two sessions that each write one clock and data on the other write "+
		"at once, and relay each stamp before a write of data relays it again",
		func(ctx SpecContext) {
			idxY, dataY := db.createIndexed(ctx, telem.Int64T)
			Expect(idx).To(BeNumerically("<", idxY))
			// x lists the lower clock first, and y lists the higher clock first.
			x := openAt(ctx, "x", []cesium.ChannelKey{idx, dataY})
			y := openAt(ctx, "y", []cesium.ChannelKey{idxY, data})
			const writes = 50
			writeAll := func(
				w *writer.Writer,
				clock, other cesium.ChannelKey,
				done chan<- struct{},
			) {
				defer GinkgoRecover()
				defer close(done)
				for i := range writes {
					Expect(w.Write(frame.NewMulti(
						[]channel.Key{channel.Key(clock), channel.Key(other)},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(telem.TimeStamp(10 + i)),
							telem.NewSeriesV(int64(i)),
						},
					))).To(BeTrue())
				}
			}
			xDone, yDone := make(chan struct{}), make(chan struct{})
			go writeAll(x, idx, dataY, xDone)
			go writeAll(y, idxY, data, yDone)
			Eventually(xDone, 10*time.Second).Should(BeClosed())
			Eventually(yDone, 10*time.Second).Should(BeClosed())
			seen := map[cesium.ChannelKey]set.Set[string]{
				idx:  make(set.Set[string]),
				idxY: make(set.Set[string]),
			}
			for range 2 * writes {
				var res relay.Response
				Eventually(ctx, db.writes.Outlet()).Should(Receive(&res))
				for clock, stamped := range seen {
					repeated := res.Repeats.Contains(channel.Key(clock))
					for _, series := range res.Frame.Get(channel.Key(clock)).Series {
						for i := range int(series.Len()) {
							stamp := string(series.At(i))
							if repeated {
								Expect(stamped.Contains(stamp)).To(BeTrue())
							} else {
								stamped.Add(stamp)
							}
						}
					}
				}
			}
			Expect(x.Close()).To(Succeed())
			Expect(y.Close()).To(Succeed())
			Expect(stamps(ctx)).To(HaveLen(8 * writes))
		})

	It("Should commit the stamps of a clock that a session of data takes before it "+
		"relays them", func(ctx SpecContext) {
		clock := open(ctx, "clock", writer.ModePersistStream, idx)
		Expect(clock.Write(clockAt(10, 11, 12))).To(BeTrue())
		Expect(clock.Close()).To(Succeed())
		d := open(ctx, "data", writer.ModePersistStream, data)
		Expect(d.Write(values(data, 1, 2, 3))).To(BeTrue())
		var visible []byte
		r.onSend(func() {
			defer GinkgoRecover()
			visible = stamps(ctx)
		})
		Expect(d.Write(frame.NewMulti(
			[]channel.Key{channel.Key(idx), channel.Key(data)},
			[]telem.Series{telem.NewSeriesSecondsTSV(20), telem.NewSeriesV[int64](4)},
		))).To(BeTrue())
		Expect(visible).To(Equal(secondsAt(10, 11, 12, 20)))
		Expect(stamps(ctx)).To(Equal(secondsAt(10, 11, 12, 20)))
		Expect(d.Close()).To(Succeed())
	})
	It("Should relay the stamps of the holder of a clock before a session that takes "+
		"a data channel from another session relays them again", func(ctx SpecContext) {
		clock, c := openHolders(ctx, ctx)
		b := openAt(ctx, "b", []cesium.ChannelKey{data}, 200)
		var bWrites <-chan bool
		r.onSend(func() {
			defer GinkgoRecover()
			bWrites = write(b, values(data, 2, 3))
			// The handoff of data from c to b would commit the stamps 11 and 12 of
			// clock, so b waits for the relay of clock.
			Consistently(bWrites, 200*time.Millisecond).ShouldNot(Receive())
		})
		Expect(clock.Write(clockAt(11, 12))).To(BeTrue())
		Eventually(ctx, bWrites).Should(Receive(BeTrue()))
		expectSeries(next(ctx), idx, telem.NewSeriesSecondsTSV(11, 12))
		repeat := next(ctx)
		expectSeries(repeat, data, telem.NewSeriesV[int64](2, 3))
		expectSeries(repeat, idx, telem.NewSeriesSecondsTSV(11, 12))
		Expect(b.Close()).To(Succeed())
		Expect(c.Close()).To(Succeed())
		Expect(clock.Close()).To(Succeed())
	})

	It("Should relay the stamps of the holder of a clock before a session that takes "+
		"the whole clock relays its own", func(ctx SpecContext) {
		shared := GenerateChannelKey()
		Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
			Key:         shared,
			IsIndex:     true,
			DataType:    telem.TimestampT,
			Concurrency: cesiumtestutil.Concurrency(control.ConcurrencyShared),
		})).To(Succeed())
		at := func(seconds ...telem.TimeStamp) frame.Frame {
			return frame.NewUnary(
				channel.Key(shared),
				telem.NewSeriesSecondsTSV(seconds...),
			)
		}
		// b opens first below clock, so once it rises to the authority of clock, it
		// leads the clock that both share, and clock keeps control.
		b := openAt(ctx, "b", []cesium.ChannelKey{shared}, 90)
		clock := openAt(ctx, "clock", []cesium.ChannelKey{shared}, 100)
		Expect(clock.Write(at(10))).To(BeTrue())
		next(ctx)
		var bWrites <-chan bool
		r.onSend(func() {
			defer GinkgoRecover()
			Expect(b.SetAuthority(writer.Config{
				Keys:        channel.Keys{channel.Key(shared)},
				Authorities: []control.Authority{100},
			})).To(Succeed())
			bWrites = write(b, at(13))
			// The move of the whole clock to b would commit the stamps 11 and 12 of
			// clock, so b waits for the relay of clock.
			Consistently(bWrites, 200*time.Millisecond).ShouldNot(Receive())
		})
		Expect(clock.Write(at(11, 12))).To(BeTrue())
		Eventually(ctx, bWrites).Should(Receive(BeTrue()))
		expectSeries(next(ctx), shared, telem.NewSeriesSecondsTSV(11, 12))
		expectSeries(next(ctx), shared, telem.NewSeriesSecondsTSV(13))
		Expect(b.Close()).To(Succeed())
		Expect(clock.Close()).To(Succeed())
	})

	It("Should let a session that waits for the relay of a clock go on when that "+
		"relay fails", func(ctx SpecContext) {
		// The relay holds one frame that no one reads, so the next send waits.
		r = newTestRelay(1)
		db = mustOpenRelayDB(ctx, r)
		idx, data = db.createIndexed(ctx, telem.Int64T)
		clockCtx, cancel := context.WithCancel(ctx)
		DeferCleanup(cancel)
		clock, c := openHolders(ctx, clockCtx)
		b := openAt(ctx, "b", []cesium.ChannelKey{data}, 200)
		r.Inlet() <- relay.Response{}
		var bWrites <-chan bool
		r.onSend(func() {
			defer GinkgoRecover()
			bWrites = write(b, values(data, 2, 3))
			Consistently(bWrites, 200*time.Millisecond).ShouldNot(Receive())
			cancel()
		})
		Expect(clock.Write(clockAt(11, 12))).Error().To(MatchError(writer.ErrClosed))
		Eventually(ctx, db.writes.Outlet()).Should(Receive())
		Eventually(ctx, bWrites).Should(Receive(BeTrue()))
		expectSeries(next(ctx), data, telem.NewSeriesV[int64](2, 3))
		// The handoff of b to data can commit the stamps 11 and 12 that the failed
		// write of clock stored, or the close of clock can drop them first. Either
		// way b keeps a sample only at a stamp, and drops none in silence.
		closed := make(chan error, 1)
		go func() { closed <- b.Close() }()
		var closeErr error
		Eventually(ctx, closed).Should(Receive(&closeErr))
		Expect(c.Close()).To(Succeed())
		Expect(clock.Close()).To(Succeed())
		read := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Get(data)
		stored := make([]int64, 0, read.Len())
		for _, series := range read.Series {
			stored = append(stored, series.Unmarshal[int64]()...)
		}
		if closeErr == nil {
			Expect(stored).To(Equal([]int64{1, 2, 3}))
		} else {
			Expect(closeErr).To(SatisfyAll(
				MatchError(cesium.ErrSamplesDropped),
				MatchError(ContainSubstring("count 2")),
			))
			Expect(stored).To(Equal([]int64{1}))
		}
	})

	DescribeTable("Should let a write that waits for a leased channel go on while the "+
		"session that lost it waits for the relay of a clock",
		func(ctx SpecContext, takes bool) {
			v := GenerateChannelKey()
			Expect(db.CreateChannel(ctx, virtualChannel(v))).To(Succeed())
			clock, c := openHolders(ctx, ctx)
			b := openAt(ctx, "b", []cesium.ChannelKey{data, v}, 200, 1)
			first := telem.TimeStamp(11)
			if !takes {
				Expect(clock.Write(clockAt(first))).To(BeTrue())
				next(ctx)
				Expect(b.Write(values(data, 2))).To(BeTrue())
				next(ctx)
				first++
			}
			var bWrites <-chan bool
			r.onSend(func() {
				defer GinkgoRecover()
				bWrites = write(b, frame.NewMulti(
					[]channel.Key{channel.Key(data), channel.Key(v)},
					[]telem.Series{
						telem.NewSeriesV[int64](3, 4),
						telem.NewSeriesV[int64](7),
					},
				))
				Consistently(bWrites, 200*time.Millisecond).ShouldNot(Receive())
				// h takes v from the write of b in flight, so the write of h waits
				// until b drops v. b drops it while it waits for the relay of clock,
				// which this hook holds until h writes.
				h := openAt(ctx, "h", []cesium.ChannelKey{v}, 2)
				Eventually(ctx, write(h, values(v, 8))).Should(Receive(BeTrue()))
				Expect(h.Close()).To(Succeed())
			})
			Expect(clock.Write(clockAt(first, first+1))).To(BeTrue())
			// b lost v during its write, so the write refuses it.
			Eventually(ctx, bWrites).Should(Receive(BeFalse()))
			expectSeries(next(ctx), v, telem.NewSeriesV[int64](8))
			relayed := telem.NewSeriesSecondsTSV(first, first+1)
			expectSeries(next(ctx), idx, relayed)
			repeat := next(ctx)
			expectSeries(repeat, data, telem.NewSeriesV[int64](3, 4))
			expectSeries(repeat, idx, relayed)
			Expect(repeat.Get(channel.Key(v)).Series).To(BeEmpty())
			Expect(b.Close()).To(Succeed())
			Expect(c.Close()).To(Succeed())
			Expect(clock.Close()).To(Succeed())
		},
		Entry("before it takes a data channel from another session", true),
		Entry("whose stamps its own data channel repeats", false),
	)

	It("Should let a session take a data channel from another session while the "+
		"holder of the clock writes back to back", func(ctx SpecContext) {
		clock, c := openHolders(ctx, ctx)
		b := openAt(ctx, "b", []cesium.ChannelKey{data}, 200)
		var (
			mu       sync.Mutex
			relayed  []frame.Frame
			writes   atomic.Int64
			stop     = make(chan struct{})
			stopped  = make(chan struct{})
			drained  = make(chan struct{})
			started  = make(chan (<-chan bool), 1)
			received = func(res relay.Response) {
				mu.Lock()
				relayed = append(relayed, res.Frame)
				mu.Unlock()
			}
		)
		// The stream takes the frames of clock as they come, so clock never waits on a
		// full stream.
		go func() {
			defer close(drained)
			for {
				select {
				case res := <-db.writes.Outlet():
					received(res)
				case <-stopped:
					for {
						select {
						case res := <-db.writes.Outlet():
							received(res)
						default:
							return
						}
					}
				}
			}
		}()
		go func() {
			defer GinkgoRecover()
			defer close(stopped)
			for t := telem.TimeStamp(11); ; t++ {
				select {
				case <-stop:
					return
				default:
				}
				Expect(clock.Write(clockAt(t))).To(BeTrue())
				writes.Add(1)
			}
		}()
		halt := sync.OnceFunc(func() { close(stop) })
		DeferCleanup(halt)
		Eventually(ctx, writes.Load).Should(BeNumerically(">=", 50))
		// b starts its write while a write of clock waits for its relay.
		r.onSend(func() {
			defer GinkgoRecover()
			started <- write(b, values(data, 2, 3))
		})
		var bWrites <-chan bool
		Eventually(ctx, started).Should(Receive(&bWrites))
		Eventually(bWrites, 2*time.Second).Should(Receive(BeTrue()))
		wrote := writes.Load()
		Eventually(ctx, writes.Load).Should(BeNumerically(">", wrote))
		halt()
		Eventually(ctx, drained).Should(BeClosed())
		var (
			seen   = make(set.Set[string])
			repeat frame.Frame
		)
		for _, fr := range relayed {
			if fr.Get(channel.Key(data)).Len() > 0 {
				repeat = fr
				break
			}
			for _, s := range fr.Get(channel.Key(idx)).Series {
				for i := range int(s.Len()) {
					seen.Add(string(s.At(i)))
				}
			}
		}
		expectSeries(repeat, data, telem.NewSeriesV[int64](2, 3))
		repeated := repeat.Get(channel.Key(idx)).Series
		Expect(repeated).To(HaveLen(1))
		Expect(repeated[0].Len()).To(Equal(int64(2)))
		for i := range int(repeated[0].Len()) {
			Expect(seen.Contains(string(repeated[0].At(i)))).To(BeTrue())
		}
		Expect(b.Close()).To(Succeed())
		Expect(c.Close()).To(Succeed())
		Expect(clock.Close()).To(Succeed())
	})

	It("Should let two sessions that each take a data channel of the clock of the "+
		"other write at once", func(ctx SpecContext) {
		idxY := GenerateChannelKey()
		ax, bx, ay, by := GenerateChannelKey(), GenerateChannelKey(),
			GenerateChannelKey(), GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesiumtestutil.Channel{
				Key:      idxY,
				IsIndex:  true,
				DataType: telem.TimestampT,
			},
			cesiumtestutil.Channel{Key: ax, Index: idx, DataType: telem.Int64T},
			cesiumtestutil.Channel{Key: bx, Index: idx, DataType: telem.Int64T},
			cesiumtestutil.Channel{Key: ay, Index: idxY, DataType: telem.Int64T},
			cesiumtestutil.Channel{Key: by, Index: idxY, DataType: telem.Int64T},
		)).To(Succeed())
		Expect(idx).To(BeNumerically("<", idxY))
		for _, clock := range []cesium.ChannelKey{idx, idxY} {
			w := openAt(ctx, "clock", []cesium.ChannelKey{clock})
			Expect(w.Write(frame.NewUnary(
				channel.Key(clock),
				telem.NewSeriesSecondsTSV(10, 11, 12),
			))).To(BeTrue())
			next(ctx)
			Expect(w.Close()).To(Succeed())
		}
		multi := func(keys []cesium.ChannelKey, v ...int64) frame.Frame {
			chs := make([]channel.Key, len(keys))
			series := make([]telem.Series, len(keys))
			for i, k := range keys {
				chs[i] = channel.Key(k)
				series[i] = telem.NewSeriesV(v[i])
			}
			return frame.NewMulti(chs, series)
		}
		// a writes ax on the clock idx, and b writes by on the clock idxY. Each then
		// takes the channel on the clock of the other that the other wrote.
		a := openAt(ctx, "a", []cesium.ChannelKey{ax, bx, ay}, 100, 100, 50)
		b := openAt(ctx, "b", []cesium.ChannelKey{by, ay, bx}, 100, 100, 50)
		Expect(a.Write(multi([]cesium.ChannelKey{ax, bx}, 1, 1))).To(BeTrue())
		next(ctx)
		Expect(b.Write(multi([]cesium.ChannelKey{by, ay}, 1, 1))).To(BeTrue())
		next(ctx)
		Expect(a.SetAuthority(writer.Config{
			Keys:        channel.Keys{channel.Key(ay)},
			Authorities: []control.Authority{200},
		})).To(Succeed())
		Expect(b.SetAuthority(writer.Config{
			Keys:        channel.Keys{channel.Key(bx)},
			Authorities: []control.Authority{200},
		})).To(Succeed())
		// b lists by first. If a session wrote its clocks in the order of its keys, b
		// would write by on idxY, then wait for a on idx while a waits for b on idxY.
		var aWrites <-chan bool
		r.onSend(func() {
			defer GinkgoRecover()
			aWrites = write(a, multi([]cesium.ChannelKey{ax, bx, ay}, 2, 2, 2))
			// The handoff of ay from b would commit the write of b in flight, so a
			// waits for the relay of b.
			Consistently(aWrites, 200*time.Millisecond).ShouldNot(Receive())
		})
		// Each session lacks the channel that the other took, so its writes refuse it.
		Expect(b.Write(multi([]cesium.ChannelKey{by, ay}, 2, 2))).To(BeFalse())
		bWrites := write(b, multi([]cesium.ChannelKey{by, ay, bx}, 3, 3, 2))
		Eventually(aWrites, 5*time.Second).Should(Receive(BeFalse()))
		Eventually(bWrites, 5*time.Second).Should(Receive(BeFalse()))
		Expect(a.Close()).To(Succeed())
		Expect(b.Close()).To(Succeed())
		read := MustSucceed(db.Read(ctx, telem.TimeRangeMax, ax, bx, ay, by))
		for _, k := range []cesium.ChannelKey{ax, bx, ay} {
			Expect(DataOf(read.Get(k))).To(Equal(telem.NewSeriesV[int64](1, 2).Data))
		}
		Expect(DataOf(read.Get(by))).To(Equal(telem.NewSeriesV[int64](1, 2, 3).Data))
	})
})
