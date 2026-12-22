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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// layout is the channels that a spec writes, and how the Core stores them.
type layout struct {
	pointerLog bool
	// virtual is true for a leased virtual channel, and false for a stored channel and
	// its index.
	virtual bool
}

var _ = Describe("Writes across a handoff", func() {
	var idx, data cesium.ChannelKey
	BeforeEach(func() {
		idx, data = GenerateChannelKey(), GenerateChannelKey()
	})
	// createClock creates the index and the data channel of keys with concurrency.
	createClock := func(
		ctx SpecContext,
		db *testDB,
		keys channel.Keys,
		concurrency control.Concurrency,
	) {
		GinkgoHelper()
		index, data := cesium.ChannelKey(keys[0]), cesium.ChannelKey(keys[1])
		Expect(db.CreateChannel(
			ctx,
			cesiumtestutil.Channel{
				Key:         index,
				IsIndex:     true,
				DataType:    telem.TimestampT,
				Concurrency: cesiumtestutil.Concurrency(concurrency),
			},
			cesiumtestutil.Channel{
				Key:         data,
				Index:       index,
				DataType:    telem.Int64T,
				Concurrency: cesiumtestutil.Concurrency(concurrency),
			},
		)).To(Succeed())
	}
	createChannels := func(ctx SpecContext, db *testDB, l layout) channel.Keys {
		GinkgoHelper()
		if l.virtual {
			Expect(db.CreateChannel(ctx, virtualChannel(data))).To(Succeed())
			return channel.Keys{channel.Key(data)}
		}
		keys := channel.Keys{channel.Key(idx), channel.Key(data)}
		createClock(ctx, db, keys, control.ConcurrencyExclusive)
		return keys
	}
	// open opens a writer of name on keys in ctx, which bounds the writer's life.
	open := func(
		ctx context.Context,
		db *testDB,
		name string,
		auth control.Authority,
		keys channel.Keys,
	) (*writer.Writer, error) {
		return db.svc.Open(ctx, controlConfig(name, auth, keys...))
	}
	// frameOf returns a frame of keys that writes value to each data channel at second
	// s of its index. keys holds one virtual channel, or pairs of an index and its data
	// channel.
	frameOf := func(keys channel.Keys, s telem.TimeStamp, value int64) frame.Frame {
		if len(keys) == 1 {
			return frame.NewMulti(keys, []telem.Series{telem.NewSeriesV(value)})
		}
		series := make([]telem.Series, 0, len(keys))
		for range len(keys) / 2 {
			series = append(
				series,
				telem.NewSeriesSecondsTSV(s),
				telem.NewSeriesV(value),
			)
		}
		return frame.NewMulti(keys, series)
	}
	// written returns the value that res writes to the data channel.
	written := func(res relay.Response) int64 {
		GinkgoHelper()
		series := res.Frame.Get(channel.Key(data)).Series
		Expect(series).To(HaveLen(1))
		return series[0].Unmarshal[int64]()[0]
	}
	// write writes fr through w in the background, and returns where the result goes.
	write := func(w *writer.Writer, fr frame.Frame) chan bool {
		authorized := make(chan bool, 1)
		go func() {
			defer GinkgoRecover()
			authorized <- MustSucceed(w.Write(fr))
		}()
		return authorized
	}
	// holdSend holds the next send of a writer into r until the spec releases it or
	// ends. It returns a channel that closes once the send is held, and the release.
	holdSend := func(
		ctx SpecContext,
		r *testRelay,
	) (held chan struct{}, release func()) {
		held = make(chan struct{})
		released := make(chan struct{})
		r.onSend(func() {
			close(held)
			select {
			case <-released:
			case <-ctx.Done():
			}
		})
		return held, sync.OnceFunc(func() { close(released) })
	}
	// openAutoCommit opens a writer of name on keys at second 10, with auths for keys.
	// It commits each write, and closes when the spec ends.
	openAutoCommit := func(
		ctx SpecContext,
		db *testDB,
		name string,
		keys channel.Keys,
		auths ...control.Authority,
	) *writer.Writer {
		GinkgoHelper()
		return DeferClose(MustSucceed(db.svc.Open(ctx, writer.Config{
			ControlSubject:   control.Subject{Key: name, Name: name},
			Keys:             keys,
			Start:            10 * telem.SecondTS,
			Authorities:      auths,
			EnableAutoCommit: new(true),
			Sync:             new(true),
		})))
	}
	// raise sets the authority of w on keys to auth.
	raise := func(w *writer.Writer, keys channel.Keys, auth control.Authority) {
		GinkgoHelper()
		auths := make([]control.Authority, len(keys))
		for i := range auths {
			auths[i] = auth
		}
		Expect(w.SetAuthority(writer.Config{Keys: keys, Authorities: auths})).
			To(Succeed())
	}
	// takeover takes control of keys from every writer, then gives it back.
	takeover := func(ctx SpecContext, db *testDB, keys channel.Keys) {
		GinkgoHelper()
		Expect(MustSucceed(open(ctx, db, "takeover", 9, keys)).Close()).To(Succeed())
	}
	// clockKeys returns new keys for an index and a data channel on it. Keys rise in
	// the order that the calls make them, and so do their clocks.
	clockKeys := func() channel.Keys {
		return channel.Keys{
			channel.Key(GenerateChannelKey()),
			channel.Key(GenerateChannelKey()),
		}
	}
	dirOf := func(keys channel.Keys) string { return strconv.Itoa(int(keys[1])) }
	// storedValues returns the samples that db stores for key, in order.
	storedValues := func(ctx SpecContext, db *testDB, key channel.Key) []int64 {
		GinkgoHelper()
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, cesium.ChannelKey(key)))
		stored := fr.Get(cesium.ChannelKey(key))
		values := make([]int64, 0, stored.Len())
		for _, series := range stored.Series {
			values = append(values, series.Unmarshal[int64]()...)
		}
		return values
	}
	// streamedFrames returns the next n frames that r streams.
	streamedFrames := func(ctx SpecContext, r *testRelay, n int) []frame.Frame {
		GinkgoHelper()
		frames := make([]frame.Frame, n)
		for i := range frames {
			var res relay.Response
			Eventually(ctx, r.Outlet()).Should(Receive(&res))
			frames[i] = res.Frame
		}
		return frames
	}
	// valuesIn returns the samples of key in frames, in order.
	valuesIn := func(frames []frame.Frame, key channel.Key) []int64 {
		var values []int64
		for _, fr := range frames {
			for _, series := range fr.Get(key).Series {
				values = append(values, series.Unmarshal[int64]()...)
			}
		}
		return values
	}

	DescribeTable(
		"Should open a takeover while the old holder's frame waits to stream, and "+
			"stream that frame first",
		func(ctx SpecContext, l layout) {
			r := newTestRelay(10)
			db := mustOpenRelayDB(ctx, l.pointerLog, r)
			keys := createChannels(ctx, db, l)
			low := DeferClose(MustSucceed(open(ctx, db, "low", 1, keys)))
			held, release := holdSend(ctx, r)
			lowWrites := write(low, frameOf(keys, 10, 1))
			Eventually(ctx, held).Should(BeClosed())
			opened := make(chan *writer.Writer, 1)
			go func() {
				defer GinkgoRecover()
				opened <- MustSucceed(open(ctx, db, "high", 2, keys))
			}()
			var high *writer.Writer
			Eventually(ctx, opened).Should(Receive(&high))
			DeferClose(high)
			highWrites := write(high, frameOf(keys, 11, 2))
			release()
			Expect(receive(ctx, lowWrites)).To(BeTrue())
			Expect(receive(ctx, highWrites)).To(BeTrue())
			var first, second relay.Response
			Eventually(ctx, r.Outlet()).Should(Receive(&first))
			Eventually(ctx, r.Outlet()).Should(Receive(&second))
			Expect([]int64{written(first), written(second)}).To(Equal([]int64{1, 2}))
		},
		Entry("on a leased virtual channel", layout{virtual: true}),
		Entry("on a stored channel on the pointer log", layout{pointerLog: true}),
	)

	DescribeTable(
		"Should store the data of two sessions on one index as transfers move the "+
			"index between them",
		func(ctx SpecContext, pointerLog bool) {
			db := mustOpenRelayDB(ctx, pointerLog, newTestRelay(10))
			other := GenerateChannelKey()
			firstKeys := channel.Keys{channel.Key(idx), channel.Key(data)}
			secondKeys := channel.Keys{channel.Key(idx), channel.Key(other)}
			createClock(ctx, db, firstKeys, control.ConcurrencyExclusive)
			Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
				Key:      other,
				Index:    idx,
				DataType: telem.Int64T,
			})).To(Succeed())
			// commit commits w, which holds the index, and returns the end.
			commit := func(w *writer.Writer) telem.TimeStamp {
				GinkgoHelper()
				end, authorized := MustSucceed2(w.Commit())
				Expect(authorized).To(BeTrue())
				return end
			}
			first := MustSucceed(open(ctx, db, "first", 1, firstKeys))
			Expect(first.Write(frameOf(firstKeys, 10, 1))).To(BeTrue())
			Expect(commit(first)).To(Equal(10*telem.SecondTS + 1))
			second := MustSucceed(open(ctx, db, "second", 2, secondKeys))
			// second takes the index, so first lacks control until second closes.
			Expect(first.Write(frameOf(firstKeys, 11, 9))).To(BeFalse())
			_, authorized := MustSucceed2(first.Commit())
			Expect(authorized).To(BeFalse())
			Expect(second.Write(frameOf(secondKeys, 11, 2))).To(BeTrue())
			Expect(commit(second)).To(Equal(11*telem.SecondTS + 1))
			Expect(second.Close()).To(Succeed())
			Expect(first.Write(frameOf(firstKeys, 12, 3))).To(BeTrue())
			Expect(commit(first)).To(Equal(12*telem.SecondTS + 1))
			Expect(first.Close()).To(Succeed())
			Expect(storedValues(ctx, db, channel.Key(idx))).To(Equal([]int64{
				int64(10 * telem.SecondTS),
				int64(11 * telem.SecondTS),
				int64(12 * telem.SecondTS),
			}))
			// read returns the series of key over [start, end) in seconds.
			read := func(key cesium.ChannelKey, start, end telem.TimeStamp) []telem.Series {
				GinkgoHelper()
				tr := (start * telem.SecondTS).Range(end * telem.SecondTS)
				return MustSucceed(db.Read(ctx, tr, key)).Get(key).Series
			}
			Expect(read(data, 10, 11)).To(HaveExactElements(MatchSeriesDataV[int64](1)))
			Expect(
				read(other, 11, 12),
			).To(HaveExactElements(MatchSeriesDataV[int64](2)))
			Expect(read(data, 11, 12)).To(BeEmpty())
			Expect(read(data, 12, 13)).To(HaveExactElements(MatchSeriesDataV[int64](3)))
		},
		Entry("on the pointer log", true),
	)

	cancelWriter := func(_ *testRelay, cancel context.CancelFunc) { cancel() }
	stopRelay := func(r *testRelay, _ context.CancelFunc) { close(r.stopped) }
	expectClosed := func(w *writer.Writer, fr frame.Frame) {
		GinkgoHelper()
		Expect(w.Write(fr)).Error().To(MatchError(writer.ErrClosed))
	}
	expectUnsent := func(w *writer.Writer, fr frame.Frame) {
		GinkgoHelper()
		Expect(w.Write(fr)).To(BeTrue())
	}
	DescribeTable(
		"Should not hold the next holder after a write that ended in its send",
		func(
			ctx SpecContext,
			l layout,
			end func(r *testRelay, cancel context.CancelFunc),
			check func(w *writer.Writer, fr frame.Frame),
		) {
			// The relay holds one frame that no one reads, so the next send waits.
			r := newTestRelay(1)
			r.Inlet() <- relay.Response{}
			db := mustOpenRelayDB(ctx, true, r)
			keys := createChannels(ctx, db, l)
			lowCtx, cancel := context.WithCancel(ctx)
			DeferCleanup(cancel)
			low := MustSucceed(open(lowCtx, db, "low", 1, keys))
			sending := make(chan struct{})
			r.onSend(func() { close(sending) })
			lowEnded := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(lowEnded)
				check(low, frameOf(keys, 10, 1))
			}()
			Eventually(ctx, sending).Should(BeClosed())
			high := DeferClose(MustSucceed(open(ctx, db, "high", 2, keys)))
			end(r, cancel)
			Eventually(ctx, lowEnded).Should(BeClosed())
			Expect(low.Close()).To(Succeed())
			Eventually(ctx, r.Outlet()).Should(Receive())
			Eventually(ctx, write(high, frameOf(keys, 11, 2))).Should(Receive(BeTrue()))
		},
		Entry(
			"when the writer's context ends, on a stored channel",
			layout{},
			cancelWriter,
			expectClosed,
		),
		Entry(
			"when the writer's context ends, on a leased virtual channel",
			layout{virtual: true},
			cancelWriter,
			expectClosed,
		),
		Entry(
			"when the relay stops, on a stored channel",
			layout{},
			stopRelay,
			expectUnsent,
		),
		Entry(
			"when the relay stops, on a leased virtual channel",
			layout{virtual: true},
			stopRelay,
			expectUnsent,
		),
	)

	DescribeTable(
		"Should not hold the next holder after a write that failed after its read",
		func(
			ctx SpecContext,
			fail func(
				ctx SpecContext,
				db *testDB,
				low *writer.Writer,
				keys channel.Keys,
			),
		) {
			db := mustOpenRelayDB(ctx, true, newTestRelay(10))
			keys := createChannels(ctx, db, layout{})
			low := MustSucceed(open(ctx, db, "low", 1, keys))
			fail(ctx, db, low, keys)
			high := DeferClose(MustSucceed(open(ctx, db, "high", 3, keys)))
			Eventually(ctx, write(high, frameOf(keys, 11, 3))).Should(Receive(BeTrue()))
		},
		Entry(
			"when Cesium refuses the frame",
			func(_ SpecContext, _ *testDB, low *writer.Writer, keys channel.Keys) {
				fr := frame.NewMulti(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(12, 11),
					telem.NewSeriesV[int64](1, 2),
				})
				DeferCleanup(func() {
					Expect(low.Close()).To(MatchError(validate.ErrValidation))
				})
				Expect(low.Write(fr)).Error().To(MatchError(validate.ErrValidation))
			},
		),
		Entry(
			"when the writer lacks control of a channel of the frame",
			func(ctx SpecContext, db *testDB, low *writer.Writer, keys channel.Keys) {
				DeferClose(low)
				DeferClose(MustSucceed(open(ctx, db, "holder", 2, keys[1:])))
				Expect(low.Write(frameOf(keys, 10, 1))).To(BeFalse())
			},
		),
	)

	DescribeTable(
		"Should not hold a write for the write in progress of an equal writer",
		func(ctx SpecContext, l layout) {
			r := newTestRelay(10)
			db := mustOpenRelayDB(ctx, true, r)
			keys := createChannels(ctx, db, l)
			first := DeferClose(MustSucceed(open(ctx, db, "first", 1, keys)))
			second := DeferClose(MustSucceed(open(ctx, db, "second", 1, keys)))
			held, release := holdSend(ctx, r)
			firstWrites := write(first, frameOf(keys, 10, 1))
			Eventually(ctx, held).Should(BeClosed())
			Eventually(
				ctx,
				write(second, frameOf(keys, 11, 2)),
			).Should(Receive(BeTrue()))
			release()
			Expect(receive(ctx, firstWrites)).To(BeTrue())
		},
		Entry("on a leased virtual channel", layout{virtual: true}),
	)

	DescribeTable(
		"Should leave out of the stream a leased channel that a write lost while it "+
			"waited",
		func(ctx SpecContext, stored bool) {
			r := newTestRelay(10)
			db := mustOpenRelayDB(ctx, true, r)
			v, u := GenerateChannelKey(), GenerateChannelKey()
			Expect(
				db.CreateChannel(ctx, virtualChannel(v), virtualChannel(u)),
			).To(Succeed())
			vKeys, uKeys := channel.Keys{channel.Key(v)}, channel.Keys{channel.Key(u)}
			midKeys := channel.Keys{channel.Key(v), channel.Key(u)}
			series := []telem.Series{
				telem.NewSeriesV[int64](2),
				telem.NewSeriesV[int64](2),
			}
			if stored {
				midKeys = append(midKeys, createChannels(ctx, db, layout{})...)
				series = append(
					series,
					telem.NewSeriesSecondsTSV(10),
					telem.NewSeriesV[int64](2),
				)
			}
			low := DeferClose(MustSucceed(open(ctx, db, "low", 1, vKeys)))
			held, release := holdSend(ctx, r)
			lowWrites := write(low, frameOf(vKeys, 10, 1))
			Eventually(ctx, held).Should(BeClosed())
			// mid takes v from the held write, so its write waits for that write.
			mid := DeferClose(MustSucceed(open(ctx, db, "mid", 2, midKeys)))
			midWrites := write(mid, frame.NewMulti(midKeys, series))
			Consistently(midWrites).ShouldNot(Receive())
			// high takes u from mid while mid waits.
			high := DeferClose(MustSucceed(open(ctx, db, "high", 3, uKeys)))
			Eventually(
				ctx,
				write(high, frameOf(uKeys, 11, 3)),
			).Should(Receive(BeTrue()))
			release()
			Expect(receive(ctx, lowWrites)).To(BeTrue())
			Expect(receive(ctx, midWrites)).To(BeFalse())
			var res relay.Response
			for range 3 {
				Eventually(ctx, r.Outlet()).Should(Receive(&res))
			}
			Expect(res.Frame.Get(channel.Key(v)).Series).To(HaveLen(1))
			Expect(res.Frame.Get(channel.Key(u)).Series).To(BeEmpty())
		},
		Entry("on a writer of leased channels only", false),
		Entry("on a writer of leased and stored channels", true),
	)

	It(
		"Should read a clock again when its channels change hands while a write waits",
		func(ctx SpecContext) {
			r := newTestRelay(10)
			db := mustOpenRelayDB(ctx, true, r)
			v := GenerateChannelKey()
			Expect(db.CreateChannel(ctx, virtualChannel(v))).To(Succeed())
			stored := createChannels(ctx, db, layout{})
			vKeys := channel.Keys{channel.Key(v)}
			low := DeferClose(MustSucceed(open(ctx, db, "low", 1, vKeys)))
			held, release := holdSend(ctx, r)
			lowWrites := write(low, frameOf(vKeys, 10, 1))
			Eventually(ctx, held).Should(BeClosed())
			// mid takes v from the held write, so its write waits for that write.
			midKeys := append(channel.Keys{channel.Key(v)}, stored...)
			mid := DeferClose(MustSucceed(open(ctx, db, "mid", 2, midKeys)))
			midWrites := write(mid, frame.NewMulti(midKeys, []telem.Series{
				telem.NewSeriesV[int64](2),
				telem.NewSeriesSecondsTSV(10),
				telem.NewSeriesV[int64](2),
			}))
			Consistently(midWrites).ShouldNot(Receive())
			// high takes the stored channels from mid while mid waits.
			high := DeferClose(MustSucceed(open(ctx, db, "high", 3, stored)))
			Eventually(
				ctx,
				write(high, frameOf(stored, 11, 3)),
			).Should(Receive(BeTrue()))
			_, committed := MustSucceed2(high.Commit())
			Expect(committed).To(BeTrue())
			release()
			Expect(receive(ctx, lowWrites)).To(BeTrue())
			Expect(receive(ctx, midWrites)).To(BeFalse())
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
			Expect(
				fr.Get(data).Series,
			).To(HaveExactElements(MatchSeriesDataV[int64](3)))
		},
	)

	DescribeTable(
		"Should stream a channel that a waiting write already stored, and hold its "+
			"next holder until that write ends",
		func(ctx SpecContext, pointerLog bool) {
			// x's clock comes before y's, so a write stores x before it waits for y.
			x, y := clockKeys(), clockKeys()
			r := newTestRelay(10)
			fs := newWriteHoldFS(dirOf(x))
			DeferCleanup(fs.free)
			db := openTestDBOn(ctx, fs, pointerLog, r)
			createClock(ctx, db, x, control.ConcurrencyExclusive)
			createClock(ctx, db, y, control.ConcurrencyExclusive)
			xy := slices.Concat(x, y)
			z := openAutoCommit(ctx, db, "z", y, 1, 1)
			held, release := holdSend(ctx, r)
			zWrites := write(z, frameOf(y, 10, 1))
			Eventually(ctx, held).Should(BeClosed())
			// a takes y from the held write, so a stores x, then waits before y.
			a := openAutoCommit(ctx, db, "a", xy, 2, 2, 2, 2)
			fs.armed.Store(true)
			aWrites := write(a, frameOf(xy, 11, 2))
			// The write of a must run before c opens, or c takes x with no write to
			// wait for.
			Eventually(ctx, fs.entered).Should(BeClosed())
			fs.free()
			Consistently(aWrites).ShouldNot(Receive())
			// c takes x from a while a waits.
			c := openAutoCommit(ctx, db, "c", x, 3, 3)
			cWrites := write(c, frameOf(x, 12, 3))
			Consistently(cWrites).ShouldNot(Receive())
			release()
			Expect(receive(ctx, zWrites)).To(BeTrue())
			Expect(receive(ctx, aWrites)).To(BeTrue())
			Expect(receive(ctx, cWrites)).To(BeTrue())
			Expect(valuesIn(streamedFrames(ctx, r, 3), x[1])).To(Equal([]int64{2, 3}))
			Expect(storedValues(ctx, db, x[1])).To(Equal([]int64{2, 3}))
		},
		Entry("on the pointer log, with the old write held in its send", true),
	)

	It(
		"Should finish two shared writers that each lose a clock while one of them "+
			"waits between its clocks",
		func(ctx SpecContext) {
			p, m, q := clockKeys(), clockKeys(), clockKeys()
			r := newTestRelay(10)
			fs := newWriteHoldFS(dirOf(m))
			DeferCleanup(fs.free)
			db := openTestDBOn(ctx, fs, true, r)
			createClock(ctx, db, p, control.ConcurrencyExclusive)
			createClock(ctx, db, m, control.ConcurrencyExclusive)
			createClock(ctx, db, q, control.ConcurrencyShared)
			pq, pmq := slices.Concat(p, q), slices.Concat(p, m, q)
			// b holds q at the same authority as a, and leads it, so only b stores q.
			b := openAutoCommit(ctx, db, "b", pmq, 2, 2, 1, 1, 1, 1)
			a := openAutoCommit(ctx, db, "a", pq, 1, 1, 1, 1)
			fs.armed.Store(true)
			bWrites := write(b, frameOf(pmq, 11, 1))
			// b stores p, then Cesium holds its call on m.
			Eventually(ctx, fs.entered).Should(BeClosed())
			raise(a, p, 3)
			aWrites := write(a, frameOf(pq, 12, 2))
			Consistently(aWrites).ShouldNot(Receive())
			// If a read q before its wait at p, b and a would wait for each other.
			takeover(ctx, db, q)
			fs.free()
			Expect(receive(ctx, bWrites)).To(BeTrue())
			Expect(receive(ctx, aWrites)).To(BeFalse())
			frames := streamedFrames(ctx, r, 2)
			for key, values := range map[channel.Key][]int64{
				p[1]: {1, 2},
				m[1]: {1},
				q[1]: {1},
			} {
				Expect(valuesIn(frames, key)).To(Equal(values))
				Expect(storedValues(ctx, db, key)).To(Equal(values))
			}
		},
	)

	It("Should make durable at its close the samples of the last holder of a clock "+
		"that a commit refused before a handoff", func(ctx SpecContext) {
		fsys := MustSucceed(fault.New(fault.Config{}))
		db := mustOpenLogDBOnFS(ctx, fsys)
		keys := clockKeys()
		createClock(ctx, db, keys, control.ConcurrencyExclusive)
		last := MustSucceed(open(ctx, db, "last", 1, keys))
		for s := telem.TimeStamp(10); s <= 13; s++ {
			Expect(last.Write(frameOf(keys, s, int64(s)))).To(BeTrue())
		}
		next := MustSucceed(open(ctx, db, "next", 2, keys))
		Expect(last.Commit()).To(BeZero())
		Expect(next.Write(frameOf(keys, 14, 14))).To(BeTrue())
		Expect(last.Close()).To(Succeed())
		image := MustSucceed(fsys.Crash(fault.CrashConfig{}))
		Expect(next.Close()).To(Succeed())
		reopened := mustOpenLogDBOnFS(ctx, image)
		Expect(storedValues(ctx, reopened, keys[1])).To(Equal([]int64{10, 11, 12, 13}))
	})

	DescribeTable(
		"Should leave the clock with its holder, and make the holder's samples durable "+
			"at its sync, when another session takes a data channel and not the clock",
		func(
			ctx SpecContext,
			concurrency control.Concurrency,
			auths []control.Authority,
			takerFrame func(channel.Keys) frame.Frame,
			takerErr types.GomegaMatcher,
		) {
			fsys := MustSucceed(fault.New(fault.Config{}))
			db := mustOpenLogDBOnFS(ctx, fsys)
			keys := clockKeys()
			createClock(ctx, db, keys, concurrency)
			holder := DeferClose(MustSucceed(open(ctx, db, "holder", 2, keys)))
			Expect(holder.Write(frameOf(keys, 10, 10))).To(BeTrue())
			taker := MustSucceed(db.svc.Open(ctx, writer.Config{
				ControlSubject:   control.Subject{Key: "taker", Name: "taker"},
				Keys:             keys,
				Start:            10 * telem.SecondTS,
				Authorities:      auths,
				EnableAutoCommit: new(false),
				Sync:             new(true),
			}))
			DeferCleanup(func() { Expect(taker.Close()).To(takerErr) })
			Expect(taker.Write(takerFrame(keys))).Error().To(takerErr)
			MustSucceed2(holder.Commit())
			image := MustSucceed(fsys.Crash(fault.CrashConfig{}))
			reopened := mustOpenLogDBOnFS(ctx, image)
			Expect(storedValues(ctx, reopened, keys[1])).To(Equal([]int64{10}))
			// A move of the clock to the taker and back would start a new stretch.
			MustSucceed(holder.Write(frameOf(keys, 12, 12)))
			MustSucceed2(holder.Commit())
			index := cesium.ChannelKey(keys[0])
			Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, index)).Get(index).
				Series).To(HaveLen(1))
		},
		Entry(
			"that lacks control of the clock",
			control.ConcurrencyExclusive,
			[]control.Authority{1, 3},
			func(keys channel.Keys) frame.Frame { return frameOf(keys, 11, 11) },
			Succeed(),
		),
		Entry(
			"that does not lead the clock that it shares",
			control.ConcurrencyShared,
			[]control.Authority{2, 3},
			func(keys channel.Keys) frame.Frame { return frameOf(keys, 11, 11) },
			Succeed(),
		),
		Entry(
			"whose frame holds only the data channel",
			control.ConcurrencyExclusive,
			[]control.Authority{3, 3},
			func(keys channel.Keys) frame.Frame {
				return frame.NewMulti(
					keys[1:],
					[]telem.Series{telem.NewSeriesV[int64](11)},
				)
			},
			SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("received no data for index channel")),
			),
		),
	)

	It(
		"Should finish two writes that each lost a channel that the other then reads",
		func(ctx SpecContext) {
			v := GenerateChannelKey()
			xIdx, xData := GenerateChannelKey(), GenerateChannelKey()
			fs := newWriteHoldFS(strconv.Itoa(int(xData)))
			DeferCleanup(fs.free)
			db := mustOpenDBOnFS(ctx, fs)
			shared := cesiumtestutil.Concurrency(control.ConcurrencyShared)
			Expect(db.CreateChannel(
				ctx,
				virtualChannel(v),
				cesiumtestutil.Channel{
					Key:      xIdx,
					IsIndex:  true,
					DataType: telem.TimestampT,
				},
				cesiumtestutil.Channel{Key: xData, Index: xIdx, DataType: telem.Int64T},
				cesiumtestutil.Channel{
					Key:         idx,
					IsIndex:     true,
					DataType:    telem.TimestampT,
					Concurrency: shared,
				},
				cesiumtestutil.Channel{
					Key:         data,
					Index:       idx,
					DataType:    telem.Int64T,
					Concurrency: shared,
				},
			)).To(Succeed())
			y := channel.Keys{channel.Key(idx), channel.Key(data)}
			firstKeys := append(
				channel.Keys{channel.Key(v), channel.Key(xIdx), channel.Key(xData)},
				y...,
			)
			secondKeys := append(channel.Keys{channel.Key(v)}, y...)
			first := DeferClose(MustSucceed(open(ctx, db, "first", 1, firstKeys)))
			second := DeferClose(MustSucceed(open(ctx, db, "second", 1, secondKeys)))
			fs.armed.Store(true)
			firstWrites := write(first, frame.NewMulti(firstKeys, []telem.Series{
				telem.NewSeriesV[int64](1),
				telem.NewSeriesSecondsTSV(20),
				telem.NewSeriesV[int64](1),
				telem.NewSeriesSecondsTSV(21),
				telem.NewSeriesV[int64](1),
			}))
			// Cesium holds the first write while its sample of v is in flight.
			Eventually(ctx, fs.entered).Should(BeClosed())
			// v changes hands and comes back, so the second write waits for the first.
			takeover(ctx, db, channel.Keys{channel.Key(v)})
			secondWrites := write(second, frame.NewMulti(secondKeys, []telem.Series{
				telem.NewSeriesV[int64](2),
				telem.NewSeriesSecondsTSV(22),
				telem.NewSeriesV[int64](2),
			}))
			Consistently(secondWrites).ShouldNot(Receive())
			// The second write then loses y in flight, and the first reads y next.
			takeover(ctx, db, y)
			fs.free()
			// Whether each write keeps all its channels depends on when it reads
			// control against the takeovers, so only the end of both writes is fixed.
			Eventually(ctx, firstWrites).Should(Receive())
			Eventually(ctx, secondWrites).Should(Receive())
		},
	)

	DescribeTable(
		"Should refuse a commit over stored data of the session that takes a key, and "+
			"store every sample of the first holder once the key comes back to it",
		func(ctx SpecContext, at telem.TimeStamp, values ...int64) {
			db := mustOpenLogDBOnFS(ctx, xfs.NewMem())
			keys := channel.Keys{channel.Key(idx), channel.Key(data)}
			createClock(ctx, db, keys, control.ConcurrencyExclusive)
			stored := MustSucceed(db.DB.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{idx, data},
				Clock:    idx,
				Start:    100 * telem.SecondTS,
				Types: cesiumtestutil.Types(
					cesiumtestutil.Channel{
						Key:      idx,
						IsIndex:  true,
						DataType: telem.TimestampT,
					},
					cesiumtestutil.Channel{
						Key:      data,
						Index:    idx,
						DataType: telem.Int64T,
					},
				),
			}))
			MustSucceed2(stored.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{idx, data},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(100, 101),
					telem.NewSeriesV[int64](100, 101),
				},
			), nil))
			MustSucceed2(stored.Commit(ctx, nil))
			Expect(stored.Close(ctx)).To(Succeed())
			first := MustSucceed(open(ctx, db, "first", 1, keys))
			Eventually(
				ctx,
				write(first, frameOf(keys, 10, 1)),
			).Should(Receive(BeTrue()))
			second := MustSucceed(db.svc.Open(ctx, writer.Config{
				ControlSubject:   control.Subject{Key: "second", Name: "second"},
				Keys:             keys,
				Start:            100*telem.SecondTS + 500*telem.MillisecondTS,
				Authorities:      []control.Authority{2},
				EnableAutoCommit: new(false),
				Sync:             new(true),
			}))
			// The handoff commits the samples of first.
			overlap := MatchError(ContainSubstring("overlaps its stored data"))
			Expect(MustSucceed(second.Write(frameOf(keys, 101, 2)))).To(BeTrue())
			Expect(second.Commit()).Error().To(overlap)
			Expect(second.Close()).To(overlap)
			Eventually(
				ctx,
				write(first, frameOf(keys, at, 3)),
			).Should(Receive(BeTrue()))
			Expect(MustCommit(first)).To(Equal(at*telem.SecondTS + 1))
			Expect(first.Close()).To(Succeed())
			Expect(storedValues(ctx, db, channel.Key(data))).
				To(Equal(values))
		},
		Entry(
			"before the stored data",
			telem.TimeStamp(11),
			int64(1),
			int64(3),
			int64(100),
			int64(101),
		),
		Entry(
			"after the stored data",
			telem.TimeStamp(102),
			int64(1),
			int64(100),
			int64(101),
			int64(3),
		),
	)

	DescribeTable(
		"Should hold the open of a writer on the data channel until Cesium ends the "+
			"held write of the clock's writer, then drop and report its data-only write",
		func(ctx SpecContext, autoCommit bool) {
			keys := clockKeys()
			reports := make(chan error, 16)
			fs := newWriteHoldFS(strconv.Itoa(int(keys[0])))
			DeferCleanup(fs.free)
			db := openTestDBOn(
				ctx,
				fs,
				true,
				newTestRelay(100),
				cesium.WithErrorHandler(func(err error) { reports <- err }),
			)
			createClock(ctx, db, keys, control.ConcurrencyExclusive)
			cfg := func(
				name string,
				auth control.Authority,
				start telem.TimeStamp,
				keys channel.Keys,
				autoCommit bool,
			) writer.Config {
				return writer.Config{
					ControlSubject:   control.Subject{Key: name, Name: name},
					Keys:             keys,
					Start:            start,
					Authorities:      []control.Authority{auth},
					EnableAutoCommit: new(autoCommit),
					Sync:             new(true),
				}
			}
			goWrite := func(w *writer.Writer, fr frame.Frame) <-chan error {
				done := make(chan error, 1)
				go func() {
					defer GinkgoRecover()
					Expect(w.Write(fr)).To(BeTrue())
					done <- nil
				}()
				return done
			}
			clock := MustSucceed(db.svc.Open(ctx, cfg("clock", 100, 10*telem.SecondTS,
				keys[:1], false)))
			Expect(clock.Write(frame.NewUnary(keys[0], telem.NewSeriesSecondsTSV(10)))).
				To(BeTrue())
			MustSucceed2(clock.Commit())
			Expect(clock.Close()).To(Succeed())
			low := MustSucceed(db.svc.Open(ctx, cfg("low", 100, 11*telem.SecondTS,
				keys, true)))
			fs.armed.Store(true)
			lowWrites := goWrite(low, frameOf(keys, 11, 1))
			Eventually(ctx, fs.entered).Should(BeClosed())
			opened := make(chan *writer.Writer, 1)
			go func() {
				defer GinkgoRecover()
				opened <- MustSucceed(db.svc.Open(ctx, cfg("high", 200,
					11*telem.SecondTS, keys[1:], autoCommit)))
			}()
			Consistently(opened, 100*time.Millisecond).ShouldNot(Receive())
			fs.free()
			Expect(receive(ctx, lowWrites)).To(Succeed())
			high := receive(ctx, opened)
			Expect(high.Write(frame.NewUnary(keys[1], telem.NewSeriesV[int64](2)))).
				To(BeTrue())
			if !autoCommit {
				MustSucceed2(high.Commit())
			}
			Expect(high.Close()).To(SatisfyAll(
				MatchError(cesium.ErrSamplesDropped),
				MatchError(ContainSubstring("count 1")),
				WithTransform(func(err error) cesium.ChannelKey {
					chErr, _ := errors.AsType[cesium.ChannelError](err)
					return chErr.Key
				}, Equal(cesium.ChannelKey(keys[1]))),
			))
			Expect(low.Close()).To(Succeed())
			Expect(storedValues(ctx, db, keys[1])).To(Equal([]int64{1}))
			// Close returns the drop, so Cesium reports it to no other place.
			Expect(reports).To(BeEmpty())
		},
		Entry("that commits each write", true),
		Entry("that commits once", false),
	)
})

// errSegmentSyncFault is the error of a Sync of a segment file that a
// segmentSyncFaultFS fails.
var errSegmentSyncFault = errors.New("segment sync fault")

// segmentSyncFaultFS fails each Sync of a segment file while failing is set.
type segmentSyncFaultFS struct {
	xfs.FS
	failing *atomic.Bool
}

func (f *segmentSyncFaultFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return &segmentSyncFaultFS{FS: sub, failing: f.failing}, nil
}

func (f *segmentSyncFaultFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || !strings.HasSuffix(name, ".seg") {
		return file, err
	}
	return segmentSyncFaultFile{File: file, failing: f.failing}, nil
}

type segmentSyncFaultFile struct {
	xfs.File
	failing *atomic.Bool
}

func (f segmentSyncFaultFile) Sync() error {
	if f.failing.Load() {
		return errSegmentSyncFault
	}
	return f.File.Sync()
}
