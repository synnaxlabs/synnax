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
	"syscall"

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
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// layout is the channels that a spec writes.
type layout struct {
	// virtual is true for a leased virtual channel, and false for two stored channels.
	virtual bool
}

var _ = Describe("Writes across a handoff", func() {
	var side, data cesium.ChannelKey
	BeforeEach(func() {
		side, data = GenerateChannelKey(), GenerateChannelKey()
	})
	// create creates the stored channels of keys.
	create := func(
		ctx SpecContext,
		db *testDB,
		keys channel.Keys,
	) {
		GinkgoHelper()
		for _, key := range keys {
			Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
				Key:      cesium.ChannelKey(key),
				DataType: telem.Int64T,
			})).To(Succeed())
		}
	}
	createChannels := func(ctx SpecContext, db *testDB, l layout) channel.Keys {
		GinkgoHelper()
		if l.virtual {
			Expect(db.CreateChannel(ctx, virtualChannel(data))).To(Succeed())
			return channel.Keys{channel.Key(data)}
		}
		keys := channel.Keys{channel.Key(side), channel.Key(data)}
		create(ctx, db, keys)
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
	// frameOf returns a frame for w that writes value to each of keys, with second s
	// under the clock of each stored one.
	frameOf := func(
		w *writer.Writer,
		keys channel.Keys,
		s telem.TimeStamp,
		value int64,
	) frame.Frame {
		var fr frame.Frame
		for _, key := range keys {
			clock, stored := w.Clocks()[key]
			if stored && len(fr.Get(clock).Series) == 0 {
				fr = fr.Append(clock, telem.NewSeriesSecondsTSV(s))
			}
			fr = fr.Append(key, telem.NewSeriesV(value))
		}
		return fr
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
	// openAutoCommit opens a writer of name on keys at second 10, with auths for keys
	// and a clock for each of them. It commits each write, and closes when the spec
	// ends.
	openAutoCommit := func(
		ctx SpecContext,
		db *testDB,
		name string,
		keys channel.Keys,
		auths ...control.Authority,
	) *writer.Writer {
		GinkgoHelper()
		groups := make([]channel.Keys, len(keys))
		for i, key := range keys {
			groups[i] = channel.Keys{key}
		}
		return DeferClose(MustSucceed(db.svc.Open(ctx, writer.Config{
			ControlSubject:   control.Subject{Key: name, Name: name},
			Keys:             keys,
			TimeGroups:       groups,
			Start:            10 * telem.SecondTS,
			Authorities:      auths,
			EnableAutoCommit: new(true),
			Sync:             new(true),
		})))
	}
	// newKey returns the key of a new channel. Keys rise in the order that the calls
	// make them, and so do the groups that they start.
	newKey := func() channel.Keys {
		return channel.Keys{channel.Key(GenerateChannelKey())}
	}
	dirOf := func(keys channel.Keys) string { return strconv.Itoa(int(keys[0])) }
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
			db := mustOpenRelayDB(ctx, r)
			keys := createChannels(ctx, db, l)
			low := DeferClose(MustSucceed(open(ctx, db, "low", 1, keys)))
			held, release := holdSend(ctx, r)
			lowWrites := write(low, frameOf(low, keys, 10, 1))
			Eventually(ctx, held).Should(BeClosed())
			opened := make(chan *writer.Writer, 1)
			go func() {
				defer GinkgoRecover()
				opened <- MustSucceed(open(ctx, db, "high", 2, keys))
			}()
			var high *writer.Writer
			Eventually(ctx, opened).Should(Receive(&high))
			DeferClose(high)
			highWrites := write(high, frameOf(high, keys, 11, 2))
			release()
			Expect(receive(ctx, lowWrites)).To(BeTrue())
			Expect(receive(ctx, highWrites)).To(BeTrue())
			var first, second relay.Response
			Eventually(ctx, r.Outlet()).Should(Receive(&first))
			Eventually(ctx, r.Outlet()).Should(Receive(&second))
			Expect([]int64{written(first), written(second)}).To(Equal([]int64{1, 2}))
		},
		Entry("on a leased virtual channel", layout{virtual: true}),
		Entry("on a stored channel", layout{}),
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
			db := mustOpenRelayDB(ctx, r)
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
				check(low, frameOf(low, keys, 10, 1))
			}()
			Eventually(ctx, sending).Should(BeClosed())
			high := DeferClose(MustSucceed(open(ctx, db, "high", 2, keys)))
			end(r, cancel)
			Eventually(ctx, lowEnded).Should(BeClosed())
			Expect(low.Close()).To(Succeed())
			Eventually(ctx, r.Outlet()).Should(Receive())
			Eventually(
				ctx,
				write(high, frameOf(high, keys, 11, 2)),
			).Should(Receive(BeTrue()))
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
			db := mustOpenRelayDB(ctx, newTestRelay(10))
			keys := createChannels(ctx, db, layout{})
			low := MustSucceed(open(ctx, db, "low", 1, keys))
			fail(ctx, db, low, keys)
			high := DeferClose(MustSucceed(open(ctx, db, "high", 3, keys)))
			Eventually(
				ctx,
				write(high, frameOf(high, keys, 11, 3)),
			).Should(Receive(BeTrue()))
		},
		Entry(
			"when Cesium refuses the frame",
			func(_ SpecContext, _ *testDB, low *writer.Writer, keys channel.Keys) {
				fr := clockedFrame(low, keys, 12, 11)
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
				Expect(low.Write(frameOf(low, keys, 10, 1))).To(BeFalse())
			},
		),
	)

	DescribeTable(
		"Should not hold a write for the write in progress of an equal writer",
		func(ctx SpecContext, l layout) {
			r := newTestRelay(10)
			db := mustOpenRelayDB(ctx, r)
			keys := createChannels(ctx, db, l)
			first := DeferClose(MustSucceed(open(ctx, db, "first", 1, keys)))
			second := DeferClose(MustSucceed(open(ctx, db, "second", 1, keys)))
			held, release := holdSend(ctx, r)
			firstWrites := write(first, frameOf(first, keys, 10, 1))
			Eventually(ctx, held).Should(BeClosed())
			Eventually(
				ctx,
				write(second, frameOf(second, keys, 11, 2)),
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
			db := mustOpenRelayDB(ctx, r)
			v, u := GenerateChannelKey(), GenerateChannelKey()
			Expect(
				db.CreateChannel(ctx, virtualChannel(v), virtualChannel(u)),
			).To(Succeed())
			vKeys, uKeys := channel.Keys{channel.Key(v)}, channel.Keys{channel.Key(u)}
			midKeys := channel.Keys{channel.Key(v), channel.Key(u)}
			if stored {
				midKeys = append(midKeys, createChannels(ctx, db, layout{})...)
			}
			low := DeferClose(MustSucceed(open(ctx, db, "low", 1, vKeys)))
			held, release := holdSend(ctx, r)
			lowWrites := write(low, frameOf(low, vKeys, 10, 1))
			Eventually(ctx, held).Should(BeClosed())
			// mid takes v from the held write, so its write waits for that write.
			mid := DeferClose(MustSucceed(open(ctx, db, "mid", 2, midKeys)))
			midWrites := write(mid, frameOf(mid, midKeys, 10, 2))
			Consistently(midWrites).ShouldNot(Receive())
			// high takes u from mid while mid waits.
			high := DeferClose(MustSucceed(open(ctx, db, "high", 3, uKeys)))
			Eventually(
				ctx,
				write(high, frameOf(high, uKeys, 11, 3)),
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
		"Should read a group again when its channels change hands while a write waits",
		func(ctx SpecContext) {
			r := newTestRelay(10)
			db := mustOpenRelayDB(ctx, r)
			v := GenerateChannelKey()
			Expect(db.CreateChannel(ctx, virtualChannel(v))).To(Succeed())
			stored := createChannels(ctx, db, layout{})
			vKeys := channel.Keys{channel.Key(v)}
			low := DeferClose(MustSucceed(open(ctx, db, "low", 1, vKeys)))
			held, release := holdSend(ctx, r)
			lowWrites := write(low, frameOf(low, vKeys, 10, 1))
			Eventually(ctx, held).Should(BeClosed())
			// mid takes v from the held write, so its write waits for that write.
			midKeys := append(channel.Keys{channel.Key(v)}, stored...)
			mid := DeferClose(MustSucceed(open(ctx, db, "mid", 2, midKeys)))
			midWrites := write(mid, frameOf(mid, midKeys, 10, 2))
			Consistently(midWrites).ShouldNot(Receive())
			// high takes the stored channels from mid while mid waits.
			high := DeferClose(MustSucceed(open(ctx, db, "high", 3, stored)))
			Eventually(
				ctx,
				write(high, frameOf(high, stored, 11, 3)),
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

	It(
		"Should stream a channel that a waiting write already stored, and hold its "+
			"next holder until that write ends, with the old write held in its send",
		func(ctx SpecContext) {
			// x comes before y, so a write stores x before it waits for y.
			x, y := newKey(), newKey()
			r := newTestRelay(10)
			fs := newWriteHoldFS(dirOf(x))
			DeferCleanup(fs.free)
			db := openTestDBOn(ctx, fs, r)
			create(ctx, db, x)
			create(ctx, db, y)
			xy := slices.Concat(x, y)
			z := openAutoCommit(ctx, db, "z", y, 1)
			held, release := holdSend(ctx, r)
			zWrites := write(z, frameOf(z, y, 10, 1))
			Eventually(ctx, held).Should(BeClosed())
			// a takes y from the held write, so a stores x, then waits before y.
			a := openAutoCommit(ctx, db, "a", xy, 2, 2)
			fs.armed.Store(true)
			aWrites := write(a, frameOf(a, xy, 11, 2))
			// The write of a must run before c opens, or c takes x with no write to
			// wait for.
			Eventually(ctx, fs.entered).Should(BeClosed())
			fs.free()
			Consistently(aWrites).ShouldNot(Receive())
			// c takes x from a while a waits.
			c := openAutoCommit(ctx, db, "c", x, 3)
			cWrites := write(c, frameOf(c, x, 12, 3))
			Consistently(cWrites).ShouldNot(Receive())
			release()
			Expect(receive(ctx, zWrites)).To(BeTrue())
			Expect(receive(ctx, aWrites)).To(BeTrue())
			Expect(receive(ctx, cWrites)).To(BeTrue())
			Expect(valuesIn(streamedFrames(ctx, r, 3), x[0])).To(Equal([]int64{2, 3}))
			Expect(storedValues(ctx, db, x[0])).To(Equal([]int64{2, 3}))
		},
	)

	It("Should make durable at its close the samples of the last holder of a channel "+
		"that a commit refused before a handoff", func(ctx SpecContext) {
		fsys := MustSucceed(fault.New(fault.Config{}))
		db := mustOpenLogDBOnFS(ctx, fsys)
		keys := newKey()
		create(ctx, db, keys)
		last := MustSucceed(open(ctx, db, "last", 1, keys))
		for s := telem.TimeStamp(10); s <= 13; s++ {
			Expect(last.Write(frameOf(last, keys, s, int64(s)))).To(BeTrue())
		}
		next := MustSucceed(open(ctx, db, "next", 2, keys))
		Expect(last.Commit()).To(BeZero())
		Expect(next.Write(frameOf(next, keys, 14, 14))).To(BeTrue())
		Expect(last.Close()).To(Succeed())
		image := MustSucceed(fsys.Crash(fault.CrashConfig{}))
		Expect(next.Close()).To(Succeed())
		reopened := mustOpenLogDBOnFS(ctx, image)
		Expect(storedValues(ctx, reopened, keys[0])).To(Equal([]int64{10, 11, 12, 13}))
	})

	DescribeTable(
		"Should make the holder's samples durable at its sync, and keep its other "+
			"channel in one piece, when another session takes one of its channels",
		func(
			ctx SpecContext,
			auths []control.Authority,
			written int,
		) {
			fsys := MustSucceed(fault.New(fault.Config{}))
			db := mustOpenLogDBOnFS(ctx, fsys)
			keys := channel.Keys{channel.Key(side), channel.Key(data)}
			create(ctx, db, keys)
			holder := DeferClose(MustSucceed(open(ctx, db, "holder", 2, keys)))
			Expect(holder.Write(frameOf(holder, keys, 10, 10))).To(BeTrue())
			taker := DeferClose(MustSucceed(db.svc.Open(ctx, writer.Config{
				ControlSubject:   control.Subject{Key: "taker", Name: "taker"},
				Keys:             keys,
				Start:            10 * telem.SecondTS,
				Authorities:      auths,
				EnableAutoCommit: new(false),
				Sync:             new(true),
			})))
			MustSucceed(taker.Write(frameOf(taker, keys[len(keys)-written:], 11, 11)))
			MustSucceed2(holder.Commit())
			image := MustSucceed(fsys.Crash(fault.CrashConfig{}))
			reopened := mustOpenLogDBOnFS(ctx, image)
			Expect(storedValues(ctx, reopened, keys[0])).To(Equal([]int64{10}))
			Expect(storedValues(ctx, reopened, keys[1])).To(Equal([]int64{10}))
			// A move of the other channel to the taker and back would start a new
			// stretch.
			MustSucceed(holder.Write(frameOf(holder, keys, 12, 12)))
			MustSucceed2(holder.Commit())
			Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, side)).Get(side).
				Series).To(HaveLen(1))
		},
		Entry(
			"that lacks control of the other channel",
			[]control.Authority{1, 3},
			2,
		),
		Entry(
			"whose frame holds only the one channel",
			[]control.Authority{3, 3},
			1,
		),
	)

	DescribeTable(
		"Should refuse a commit over stored data of the session that takes a key, and "+
			"store every sample of the first holder once the key comes back to it",
		func(ctx SpecContext, at telem.TimeStamp, values ...int64) {
			db := mustOpenLogDBOnFS(ctx, xfs.NewMem())
			keys := channel.Keys{channel.Key(data)}
			clock := MustSucceed(newClockKeys(ctx, 1))[0]
			create(ctx, db, keys)
			stored := MustSucceed(db.DB.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{clock, data},
				Clock:    clock,
				Start:    100 * telem.SecondTS,
				Types: map[cesium.ChannelKey]telem.DataType{
					clock: telem.TimestampT,
					data:  telem.Int64T,
				},
			}))
			MustSucceed2(stored.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{clock, data},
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
				write(first, frameOf(first, keys, 10, 1)),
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
			Expect(
				MustSucceed(second.Write(frameOf(second, keys, 101, 2))),
			).To(BeTrue())
			Expect(second.Commit()).Error().To(overlap)
			Expect(second.Close()).To(overlap)
			Eventually(
				ctx,
				write(first, frameOf(first, keys, at, 3)),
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

	It("Should refuse the open of a writer that takes its time from a channel while "+
		"Cesium holds the write of its start, and open it once that write ends",
		func(ctx SpecContext) {
			source, key := newKey(), newKey()
			reports := make(chan error, 16)
			fs := newWriteHoldFS(dirOf(source))
			DeferCleanup(fs.free)
			db := openTestDBOn(
				ctx,
				fs,
				newTestRelay(100),
				cesium.WithErrorHandler(func(err error) { reports <- err }),
			)
			create(ctx, db, source)
			create(ctx, db, key)
			cfg := func(
				name string,
				start telem.TimeStamp,
				keys channel.Keys,
				timeOf channel.Key,
			) writer.Config {
				return writer.Config{
					ControlSubject: control.Subject{Key: name, Name: name},
					Keys:           keys,
					TimeOf:         timeOf,
					Start:          start,
					Sync:           new(true),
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
			low := MustSucceed(db.svc.Open(
				ctx,
				cfg("low", 11*telem.SecondTS, source, 0),
			))
			fs.armed.Store(true)
			lowWrites := goWrite(low, frameOf(low, source, 11, 1))
			Eventually(ctx, fs.entered).Should(BeClosed())
			highCfg := cfg("high", 11*telem.SecondTS, key, source[0])
			Expect(db.svc.Open(ctx, highCfg)).Error().
				To(MatchError(ContainSubstring("has no stored sample at the start")))
			fs.free()
			Expect(receive(ctx, lowWrites)).To(Succeed())
			high := MustSucceed(db.svc.Open(ctx, highCfg))
			Expect(high.Write(frameOf(high, key, 11, 2))).To(BeTrue())
			Expect(high.Close()).To(Succeed())
			Expect(low.Close()).To(Succeed())
			Expect(storedValues(ctx, db, source[0])).To(Equal([]int64{1}))
			Expect(storedValues(ctx, db, key[0])).To(Equal([]int64{2}))
			Expect(reports).To(BeEmpty())
		},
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

var _ = Describe("Stored samples across a handoff", func() {
	var s *storeSpec
	BeforeEach(func(ctx SpecContext) { s = newStoreSpec(ctx) })
	eio := MatchError(syscall.EIO)
	auto := func(cfg writer.Config) writer.Config { return autoCommits(cfg, telem.Hour) }
	// The holder is a, and b takes its channels.
	a, b := groupsConfig("a", 5, groupA), groupsConfig("b", 6, groupA)

	DescribeTable("Should store and make durable the samples of the last holder when",
		func(ctx SpecContext, steps ...storeStep) { s.play(ctx, s.visible, steps...) },
		Entry(
			"it closes after the first write of the next holder",
			openStep(a),
			writeStep("a", 10, keyA),
			openStep(b).syncs(),
			writeStep("b", 11, keyA).holds("A 10").syncs("A 10"),
			closeStep("a").syncs("A 10"),
			commitStep("b", after(11), true).holds("A 10 | 11"),
		),
		Entry(
			"control refused its commit before the first write of the next holder",
			openStep(a),
			writeStep("a", 10, keyA),
			openStep(b),
			commitStep("a", 0, false).syncs(),
			writeStep("b", 11, keyA).holds("A 10"),
			closeStep("a").syncs("A 10"),
			commitStep("b", after(11), true).holds("A 10 | 11"),
		),
		Entry(
			"it committed them with no sync",
			openStep(auto(a)),
			writeStep("a", 10, keyA).holds("A 10").syncs(),
			openStep(b),
			writeStep("b", 11, keyA).syncs("A 10"),
		),
		Entry(
			"an earlier commit of a third writer waits for a sync",
			openStep(auto(groupsConfig("early", 4, groupA))),
			writeStep("early", 10, keyA).holds("A 10").syncs(),
			openStep(a),
			writeStep("a", 11, keyA).syncs("A 10"),
			openStep(b).syncs("A 10"),
			writeStep("b", 12, keyA).holds("A 10 | 11").syncs("A 10 | 11"),
		),
		Entry(
			"control comes back to it after the next holder wrote and closed",
			openStep(a),
			writeStep("a", 10, keyA),
			openStep(b),
			writeStep("b", 11, keyA).holds("A 10"),
			commitStep("b", after(11), true).holds("A 10 | 11"),
			closeStep("b"),
			writeStep("a", 12, keyA),
			commitStep("a", after(12), true).holds("A 10 | 11 | 12"),
			closeStep("a").syncs("A 10 | 11 | 12"),
		),
		Entry(
			"the next holder writes nothing and closes",
			openStep(a),
			writeStep("a", 10, keyA),
			openStep(b),
			closeStep("b"),
			commitStep("a", after(10), true).holds("A 10"),
			writeStep("a", 12, keyA),
			commitStep("a", after(12), true).holds("A 10 12"),
			closeStep("a").syncs("A 10 12"),
		),
		Entry(
			"the next holder lowers its authority to zero with no write",
			openStep(a),
			writeStep("a", 10, keyA),
			openStep(b),
			setStep("b", 0),
			commitStep("a", after(10), true).holds("A 10"),
		),
		Entry(
			"a writer that only streams held the channel, and closes",
			openStep(a),
			writeStep("a", 10, keyA),
			commitStep("a", after(10), true).holds("A 10"),
			openStep(streamsOnly(b)),
			closeStep("b"),
			writeStep("a", 11, keyA),
			commitStep("a", after(11), true).holds("A 10 11"),
		),
		Entry(
			"a writer that only streams held the channel, and lowers its authority",
			openStep(a),
			writeStep("a", 10, keyA),
			commitStep("a", after(10), true).holds("A 10"),
			openStep(streamsOnly(b)),
			setStep("b", 0),
			writeStep("a", 11, keyA),
			commitStep("a", after(11), true).holds("A 10 11"),
		),
		Entry(
			"two channels move between a writer that groups them and one that does not",
			openStep(auto(groupsConfig("apart", 1, groupA, channel.Keys{keyA2}))),
			openStep(auto(groupsConfig("joined", 2, groupAA))),
			writeStep("joined", 10, groupAA...).holds("A 10", "A2 10"),
			setStep("apart", 3),
			writeStep("apart", 11, groupAA...).holds("A 10 | 11", "A2 10 | 11"),
			setStep("apart", 1),
			writeStep("joined", 12, groupAA...).
				holds("A 10 | 11 | 12", "A2 10 | 11 | 12"),
			setStep("apart", 3),
			writeStep("apart", 13, groupAA...).
				holds("A 10 | 11 | 12 | 13", "A2 10 | 11 | 12 | 13"),
			setStep("apart", 1),
			writeStep("joined", 14, groupAA...).
				holds("A 10 | 11 | 12 | 13 | 14", "A2 10 | 11 | 12 | 13 | 14"),
			closeStep("apart"),
			closeStep("joined").
				syncs("A 10 | 11 | 12 | 13 | 14", "A2 10 | 11 | 12 | 13 | 14"),
		),
	)

	DescribeTable("Should drop the samples that the last holder did not commit when",
		func(ctx SpecContext, steps ...storeStep) { s.play(ctx, s.visible, steps...) },
		Entry(
			"it closes before the first write of the next holder",
			openStep(a),
			writeStep("a", 10, keyA),
			openStep(b),
			closeStep("a").syncs(),
			writeStep("b", 11, keyA),
			commitStep("b", after(11), true).holds("A 11"),
		),
		Entry(
			"control refused its commit, and it closes before that write",
			openStep(a),
			writeStep("a", 10, keyA),
			openStep(b),
			commitStep("a", 0, false),
			closeStep("a").syncs(),
			writeStep("b", 11, keyA),
			commitStep("b", after(11), true).holds("A 11"),
		),
		Entry(
			"it gets control back and closes",
			openStep(a),
			writeStep("a", 10, keyA),
			openStep(b),
			setStep("b", 4),
			closeStep("a"),
			writeStep("b", 11, keyA),
			commitStep("b", after(11), true).holds("A 11"),
		),
		Entry(
			"it closes in control, before a writer that never had it",
			openStep(a),
			openStep(groupsConfig("never", 4, groupA)),
			writeStep("a", 10, keyA),
			closeStep("a"),
			closeStep("never"),
		),
		Entry(
			"it closes in control, after a writer that never had it",
			openStep(a),
			openStep(groupsConfig("never", 4, groupA)),
			writeStep("a", 10, keyA),
			closeStep("never"),
			closeStep("a"),
		),
	)

	DescribeTable("Should lose only the samples that a failed sync covers when",
		func(ctx SpecContext, steps ...storeStep) { s.play(ctx, s.visible, steps...) },
		Entry(
			"the first commit of the next holder fails",
			openStep(a),
			writeStep("a", 10, keyA),
			openStep(b),
			writeStep("b", 11, keyA).holds("A 10").syncs("A 10"),
			// Nothing of a is left to sync, so its commit meets no failed sync.
			whileSyncsFail(
				commitStep("a", after(10), true),
				failedCommit("b", eio),
			).syncs("A 10"),
			failedClose("b", eio),
			openStep(from(groupsConfig("later", 7, groupA), 12)),
			writeStep("later", 12, keyA),
			commitStep("later", after(12), true).holds("A 10 | 12"),
			closeStep("later"),
			closeStep("a").syncs("A 10 | 12"),
		),
		Entry(
			"the last holder synced its samples before the handoff",
			openStep(a),
			writeStep("a", 10, keyA),
			commitStep("a", after(10), true).holds("A 10").syncs("A 10"),
			openStep(b),
			writeStep("b", 12, keyA),
			whileSyncsFail(failedCommit("b", eio)).syncs("A 10"),
			commitStep("a", after(10), true),
			closeStep("a"),
			failedClose("b", eio).syncs("A 10"),
		),
		Entry(
			"the last holder wrote more after its synced commit",
			openStep(a),
			writeStep("a", 10, keyA),
			commitStep("a", after(10), true).holds("A 10").syncs("A 10"),
			writeStep("a", 11, keyA),
			openStep(b),
			writeStep("b", 12, keyA).holds("A 10 11"),
			whileSyncsFail(failedCommit("b", eio)).syncs("A 10 11"),
			commitStep("a", after(11), true),
			closeStep("a"),
			failedClose("b", eio).syncs("A 10 11"),
		),
		Entry(
			"the first write of the next holder cannot sync those of the last one",
			openStep(a),
			writeStep("a", 10, keyA),
			writeStep("a", 11, keyA),
			openStep(b),
			whileSyncsFail(writeStep("b", 12, keyA)),
			failedCommit("a", eio),
			commitStep("b", after(12), true).holds("A 12"),
			closeStep("b"),
			failedClose("a", eio).syncs("A 12"),
		),
		// The samples of a span the seven days that a segment holds at most.
		Entry(
			"that write follows a sealed segment",
			openStep(a),
			writeStep("a", 10, keyA),
			writeStep("a", 10+weekOfWrites, keyA),
			openStep(b),
			whileSyncsFail(writeStep("b", 12+weekOfWrites, keyA)),
			failedCommit("a", eio),
			commitStep("b", after(12+weekOfWrites), true).holds("A 60492"),
			closeStep("b"),
			failedClose("a", eio).syncs("A 60492"),
		),
		Entry(
			"the next holder has one of the two channels of the last one",
			openStep(groupsConfig("a", 5, groupAA)),
			writeStep("a", 10, groupAA...),
			openStep(b),
			whileSyncsFail(writeStep("b", 12, keyA)),
			failedCommit("a", eio),
			commitStep("b", after(12), true).holds("A 12"),
			closeStep("b"),
			failedClose("a", eio).syncs("A 12"),
		),
		Entry(
			"the close of the last holder cannot sync its auto commits",
			openStep(auto(a)),
			writeStep("a", 10, keyA).holds("A 10"),
			openStep(b),
			whileSyncsFail(failedClose("a", eio)).holds(),
			writeStep("b", 11, keyA),
			commitStep("b", after(11), true).holds("A 11").syncs("A 11"),
		),
	)
})

// weekOfWrites is seven days in the unit of the time of a write.
const weekOfWrites = telem.TimeStamp(7 * telem.Day / (10 * telem.Second))
