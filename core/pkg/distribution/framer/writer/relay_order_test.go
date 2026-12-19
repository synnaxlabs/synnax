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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("The relay of an auto commit session", func() {
	var (
		r         *testRelay
		db        *testDB
		idx, data cesium.ChannelKey
	)
	BeforeEach(func(ctx SpecContext) {
		r = newTestRelay(10_000)
		db = mustOpenRelayDB(ctx, true, r)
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
		chs := make(channel.Keys, len(keys))
		for i, k := range keys {
			chs[i] = channel.Key(k)
		}
		return MustSucceed(db.svc.Open(ctx, writer.Config{
			ControlSubject:           control.Subject{Key: name, Name: name},
			Keys:                     chs,
			Start:                    start,
			Mode:                     mode,
			Authorities:              auths,
			EnableAutoCommit:         new(true),
			AutoIndexPersistInterval: telem.Hour,
			Sync:                     new(true),
		}))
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
		return MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx)).Get(idx).Data()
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

	DescribeTable("Should relay its stamps before another session can write data on "+
		"them", func(ctx SpecContext, mode writer.Mode) {
		clock := open(ctx, "clock", writer.ModePersistStream, idx)
		Expect(clock.Write(clockAt(10))).To(BeTrue())
		Expect(next(ctx).Get(channel.Key(idx)).Series).
			To(ConsistOf(MatchSeriesData(telem.NewSeriesSecondsTSV(10))))
		d := open(ctx, "data", mode, data)
		var (
			visible []byte
			wrote   bool
		)
		r.onSend(func() {
			defer GinkgoRecover()
			visible = stamps(ctx)
			wrote = MustSucceed(d.Write(values(data, 1, 2, 3)))
		})
		Expect(clock.Write(clockAt(11, 12))).To(BeTrue())
		Expect(wrote).To(BeTrue())
		Expect(visible).To(Equal(secondsAt(10)))
		repeat := next(ctx)
		Expect(repeat.Get(channel.Key(data)).Data()).
			To(Equal(telem.NewSeriesV[int64](1, 2, 3).Data))
		Expect(repeat.Get(channel.Key(idx)).Series).
			To(ConsistOf(MatchSeriesData(telem.NewSeriesSecondsTSV(10))))
		Expect(next(ctx).Get(channel.Key(idx)).Series).
			To(ConsistOf(MatchSeriesData(telem.NewSeriesSecondsTSV(11, 12))))
		Expect(stamps(ctx)).To(Equal(secondsAt(10, 11, 12)))
		Expect(d.Close()).To(Succeed())
		Expect(clock.Close()).To(Succeed())
	},
		Entry("with the data on an own writer", writer.ModeStreamOnly),
		Entry("with two sessions on shared writers", writer.ModePersistStream),
	)

	It("Should relay the stamps of a clock that a session of data takes before it "+
		"commits them", func(ctx SpecContext) {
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
		Expect(visible).To(Equal(secondsAt(10, 11, 12)))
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
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key:         shared,
			IsIndex:     true,
			DataType:    telem.TimestampT,
			Concurrency: cesium.Concurrency(control.ConcurrencyShared),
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
		db = mustOpenRelayDB(ctx, true, r)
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
		Expect(b.Close()).To(Succeed())
		Expect(c.Close()).To(Succeed())
		Expect(clock.Close()).To(Succeed())
	})

	It("Should let a write that waits for a leased channel go on while the session "+
		"that lost it waits for the relay of a clock", func(ctx SpecContext) {
		v := GenerateChannelKey()
		Expect(db.CreateChannel(ctx, virtualChannel(v))).To(Succeed())
		clock, c := openHolders(ctx, ctx)
		b := openAt(ctx, "b", []cesium.ChannelKey{data, v}, 200, 1)
		var bWrites <-chan bool
		r.onSend(func() {
			defer GinkgoRecover()
			bWrites = write(b, frame.NewMulti(
				[]channel.Key{channel.Key(data), channel.Key(v)},
				[]telem.Series{
					telem.NewSeriesV[int64](2, 3),
					telem.NewSeriesV[int64](7),
				},
			))
			Consistently(bWrites, 200*time.Millisecond).ShouldNot(Receive())
			// h takes v from the write of b in flight, so the write of h waits until b
			// drops v. b drops it while it waits for the relay of clock, which this
			// hook holds until h writes.
			h := openAt(ctx, "h", []cesium.ChannelKey{v}, 2)
			Eventually(ctx, write(h, values(v, 8))).Should(Receive(BeTrue()))
			Expect(h.Close()).To(Succeed())
		})
		Expect(clock.Write(clockAt(11, 12))).To(BeTrue())
		// b lost v during its write, so the write refuses it.
		Eventually(ctx, bWrites).Should(Receive(BeFalse()))
		expectSeries(next(ctx), v, telem.NewSeriesV[int64](8))
		expectSeries(next(ctx), idx, telem.NewSeriesSecondsTSV(11, 12))
		repeat := next(ctx)
		expectSeries(repeat, data, telem.NewSeriesV[int64](2, 3))
		expectSeries(repeat, idx, telem.NewSeriesSecondsTSV(11, 12))
		Expect(repeat.Get(channel.Key(v)).Series).To(BeEmpty())
		Expect(b.Close()).To(Succeed())
		Expect(c.Close()).To(Succeed())
		Expect(clock.Close()).To(Succeed())
	})
})
