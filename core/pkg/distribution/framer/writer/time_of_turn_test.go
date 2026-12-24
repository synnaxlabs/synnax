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
	"slices"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("A time_of writer whose source loses control", func() {
	var (
		db            *testDB
		data, derived cesium.ChannelKey
		source, timed *writer.Writer
	)
	// writeSource writes the value second at that second, and returns whether w has
	// control of the source.
	writeSource := func(w *writer.Writer, second int64) bool {
		GinkgoHelper()
		return MustSucceed(w.Write(timedFrame(
			w,
			[]telem.TimeStamp{telem.TimeStamp(second)},
			channel.Keys{channel.Key(data)},
			telem.NewSeriesV(second),
		)))
	}
	writeTimed := func(values ...int64) {
		GinkgoHelper()
		for _, v := range values {
			Expect(timed.Write(frame.NewUnary(
				channel.Key(derived),
				telem.NewSeriesV(v),
			))).To(BeTrue())
		}
	}
	openLive := func(ctx SpecContext, mode writer.Mode) *writer.Writer {
		GinkgoHelper()
		cfg := controlConfig("live", 250, channel.Key(data))
		cfg.Mode, cfg.EnableAutoCommit = mode, new(true)
		return MustSucceed(db.svc.Open(ctx, cfg))
	}
	openSource := func(ctx SpecContext) {
		GinkgoHelper()
		cfg := controlConfig("source", 200, channel.Key(data))
		cfg.EnableAutoCommit = new(true)
		source = MustOpen(db.svc.Open(ctx, cfg))
		Expect(writeSource(source, 10)).To(BeTrue())
	}
	openTimed := func(ctx SpecContext) {
		GinkgoHelper()
		cfg := controlConfig("timed", 200, channel.Key(derived))
		cfg.TimeOf, cfg.EnableAutoCommit = channel.Key(data), new(true)
		timed = MustSucceed(db.svc.Open(ctx, cfg))
	}
	expectStored := func(ctx SpecContext, key cesium.ChannelKey, seconds ...int64) {
		GinkgoHelper()
		stamps := make([]telem.TimeStamp, len(seconds))
		for i, s := range seconds {
			stamps[i] = telem.TimeStamp(s) * telem.SecondTS
		}
		Expect(db.values(ctx, telem.TimeRangeMax, key)).To(Equal(seconds))
		Expect(db.stamps(ctx, key)).To(Equal(stamps))
	}
	BeforeEach(func(ctx SpecContext) {
		db = openTestDB(ctx, fs.NewMem())
		data = db.createStored(ctx, telem.Int64T)
		derived = db.createStored(ctx, telem.Int64T)
	})

	DescribeTable(
		"Should drop the samples that wait for a sample that the source did not write",
		func(ctx SpecContext, mode writer.Mode, refused bool, stored ...int64) {
			openSource(ctx)
			openTimed(ctx)
			writeTimed(10, 11, 12)
			Expect(writeSource(source, 11)).To(BeTrue())
			live := openLive(ctx, mode)
			if refused {
				Expect(writeSource(source, 12)).To(BeFalse())
			}
			Expect(writeSource(live, 12)).To(BeTrue())
			Expect(live.Close()).To(Succeed())
			Expect(writeSource(source, 13)).To(BeTrue())
			Expect(timed.Close()).To(MatchError(cesium.ErrSamplesDropped))
			expectStored(ctx, derived, 10, 11)
			expectStored(ctx, data, stored...)
		},
		Entry(
			"a stream-only writer took the turn of a silent source",
			writer.ModeStreamOnly, false, int64(10), int64(11), int64(13),
		),
		Entry(
			"a stream-only writer took the turn of a refused source",
			writer.ModeStreamOnly, true, int64(10), int64(11), int64(13),
		),
		Entry(
			"a writer that stores took the turn of a silent source",
			writer.ModePersistStream, false,
			int64(10), int64(11), int64(12), int64(13),
		),
		Entry(
			"a writer that stores took the turn of a refused source",
			writer.ModePersistStream, true,
			int64(10), int64(11), int64(12), int64(13),
		),
	)

	DescribeTable(
		"Should store the samples ahead of the source when the other writer wrote none",
		func(ctx SpecContext, mode writer.Mode) {
			openSource(ctx)
			openTimed(ctx)
			writeTimed(10, 11, 12)
			Expect(writeSource(source, 11)).To(BeTrue())
			Expect(openLive(ctx, mode).Close()).To(Succeed())
			Expect(writeSource(source, 12)).To(BeTrue())
			writeTimed(13)
			Expect(writeSource(source, 13)).To(BeTrue())
			Expect(timed.Close()).To(Succeed())
			expectStored(ctx, derived, 10, 11, 12, 13)
		},
		Entry("a stream-only writer", writer.ModeStreamOnly),
		Entry("a writer that stores", writer.ModePersistStream),
	)

	It("Should refuse each write after a session streamed samples of the source", func(
		ctx SpecContext,
	) {
		openSource(ctx)
		openTimed(ctx)
		writeTimed(10)
		live := openLive(ctx, writer.ModeStreamOnly)
		Expect(writeSource(live, 11)).To(BeTrue())
		Expect(live.Close()).To(Succeed())
		Expect(writeSource(source, 12)).To(BeTrue())
		for range 2 {
			Expect(timed.Write(frame.NewUnary(
				channel.Key(derived), telem.NewSeriesV[int64](12),
			))).Error().To(SatisfyAll(
				MatchError(cesium.ErrSamplesDropped),
				MatchError(ContainSubstring("Open a new writer")),
			))
		}
		Expect(timed.Close()).To(MatchError(cesium.ErrSamplesDropped))
		expectStored(ctx, derived, 10)
	})

	It("Should go on after a session that stored its samples of the source", func(
		ctx SpecContext,
	) {
		openSource(ctx)
		openTimed(ctx)
		writeTimed(10)
		live := openLive(ctx, writer.ModePersistStream)
		Expect(writeSource(live, 11)).To(BeTrue())
		Expect(live.Close()).To(Succeed())
		Expect(writeSource(source, 12)).To(BeTrue())
		writeTimed(11, 12)
		Expect(timed.Close()).To(Succeed())
		expectStored(ctx, derived, 10, 11, 12)
	})

	DescribeTable(
		"Should store no value of a sample that the source lost at its close",
		func(ctx SpecContext, ahead bool) {
			openSource(ctx)
			Expect(source.Close()).To(Succeed())
			cfg := controlConfig("lossy", 200, channel.Key(data))
			cfg.Start, cfg.EnableAutoCommit = 11*telem.SecondTS, new(false)
			lossy := MustSucceed(db.svc.Open(ctx, cfg))
			openTimed(ctx)
			writeTimed(10)
			Expect(writeSource(lossy, 11)).To(BeTrue())
			if ahead {
				writeTimed(11)
			}
			Expect(lossy.Close()).To(Succeed())
			cfg.Start, cfg.EnableAutoCommit = 12*telem.SecondTS, new(true)
			next := MustOpen(db.svc.Open(ctx, cfg))
			Expect(writeSource(next, 12)).To(BeTrue())
			if ahead {
				Expect(timed.Close()).To(MatchError(cesium.ErrSamplesDropped))
			} else {
				Expect(timed.Write(frame.NewUnary(
					channel.Key(derived), telem.NewSeriesV[int64](11),
				))).Error().To(MatchError(cesium.ErrSamplesDropped))
				Expect(timed.Close()).To(MatchError(cesium.ErrSamplesDropped))
			}
			expectStored(ctx, derived, 10)
			expectStored(ctx, data, 10, 12)
		},
		Entry("a value written before the close", true),
		Entry("a value written after the close", false),
	)

	It("Should refuse a value of a sample that a failed close took back", func(
		ctx SpecContext,
	) {
		faulty := WrapFaultyFS(fs.NewMem())
		db = newTestDBOn(ctx, faulty, newTestRelay(100))
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.Close(ctx)).To(MatchError(ErrFault))
		})
		StartRun(db.Run, MatchError(ErrFault))
		data = db.createStored(ctx, telem.Int64T)
		derived = db.createStored(ctx, telem.Int64T)
		openSource(ctx)
		Expect(source.Close()).To(Succeed())
		cfg := controlConfig("failing", 200, channel.Key(data))
		cfg.Start, cfg.EnableAutoCommit = 11*telem.SecondTS, new(true)
		cfg.AutoIndexPersistInterval = telem.Hour
		failing := MustSucceed(db.svc.Open(ctx, cfg))
		openTimed(ctx)
		writeTimed(10)
		Expect(writeSource(failing, 11)).To(BeTrue())
		faulty.SetOptions(WithFailSync())
		Expect(failing.Close()).To(MatchError(ErrFault))
		Expect(timed.Write(frame.NewUnary(
			channel.Key(derived), telem.NewSeriesV[int64](11),
		))).Error().To(MatchError(cesium.ErrSamplesDropped))
		Expect(timed.Close()).To(MatchError(cesium.ErrSamplesDropped))
	})

	It("Should go on after a close of a source that committed its samples", func(
		ctx SpecContext,
	) {
		openSource(ctx)
		Expect(source.Close()).To(Succeed())
		cfg := controlConfig("committed", 200, channel.Key(data))
		cfg.Start, cfg.EnableAutoCommit = 11*telem.SecondTS, new(false)
		committed := MustSucceed(db.svc.Open(ctx, cfg))
		openTimed(ctx)
		Expect(writeSource(committed, 11)).To(BeTrue())
		MustSucceed2(committed.Commit())
		Expect(committed.Close()).To(Succeed())
		writeTimed(10, 11)
		Expect(timed.Close()).To(Succeed())
		expectStored(ctx, derived, 10, 11)
	})

	It(
		"Should store no later sample when the source writes another channel in the turn",
		func(ctx SpecContext) {
			other := db.createStored(ctx, telem.Int64T)
			cfg := controlConfig("pair", 200, channel.Key(data), channel.Key(other))
			cfg.EnableAutoCommit = new(true)
			pair := MustOpen(db.svc.Open(ctx, cfg))
			writePair := func(second int64) bool {
				GinkgoHelper()
				return MustSucceed(pair.Write(timedFrame(
					pair,
					[]telem.TimeStamp{telem.TimeStamp(second)},
					channel.Keys{channel.Key(data), channel.Key(other)},
					telem.NewSeriesV(second),
					telem.NewSeriesV(second),
				)))
			}
			Expect(writePair(10)).To(BeTrue())
			openTimed(ctx)
			writeTimed(10, 11, 12, 13)
			Expect(writePair(11)).To(BeTrue())
			live := openLive(ctx, writer.ModeStreamOnly)
			Expect(writeSource(live, 12)).To(BeTrue())
			Expect(writePair(12)).To(BeFalse())
			Expect(live.Close()).To(Succeed())
			Expect(writePair(13)).To(BeTrue())
			Expect(timed.Close()).To(MatchError(cesium.ErrSamplesDropped))
			expectStored(ctx, derived, 10, 11)
			expectStored(ctx, data, 10, 11, 13)
			expectStored(ctx, other, 10, 11, 12, 13)
		},
	)

	It(
		"Should drop the samples ahead of a source that lacks its channel for a write",
		func(ctx SpecContext) {
			other := db.createStored(ctx, telem.Int64T)
			cfg := controlConfig("pair", 200, channel.Key(data), channel.Key(other))
			cfg.EnableAutoCommit = new(true)
			pair := MustOpen(db.svc.Open(ctx, cfg))
			write := func(second int64, keys ...cesium.ChannelKey) bool {
				GinkgoHelper()
				series := make([]telem.Series, len(keys))
				for i := range keys {
					series[i] = telem.NewSeriesV(second)
				}
				return MustSucceed(pair.Write(timedFrame(
					pair,
					[]telem.TimeStamp{telem.TimeStamp(second)},
					channel.KeysFromUint32(keys),
					series...,
				)))
			}
			Expect(write(10, data, other)).To(BeTrue())
			openTimed(ctx)
			writeTimed(10, 13)
			// The holder has control of the source, and writes nothing.
			live := openLive(ctx, writer.ModePersistStream)
			Expect(write(11, data, other)).To(BeFalse())
			Expect(live.Close()).To(Succeed())
			Expect(write(13, data, other)).To(BeTrue())
			Expect(timed.Close()).To(MatchError(cesium.ErrSamplesDropped))
			expectStored(ctx, data, 10, 13)
			expectStored(ctx, other, 10, 11, 13)
			expectStored(ctx, derived, 10)
		},
	)

	It("Should store the samples ahead of a source that took its channel back", func(
		ctx SpecContext,
	) {
		openSource(ctx)
		live := DeferClose(openLive(ctx, writer.ModePersistStream))
		Expect(writeSource(live, 11)).To(BeTrue())
		Expect(live.SetAuthority(writer.Config{
			Authorities: []control.Authority{100},
		})).To(Succeed())
		Expect(writeSource(source, 12)).To(BeTrue())
		openTimed(ctx)
		writeTimed(10, 11, 12, 13)
		Expect(writeSource(source, 13)).To(BeTrue())
		Expect(timed.Close()).To(Succeed())
		expectStored(ctx, derived, 10, 11, 12, 13)
	})

	It("Should drop the samples ahead of a source that is a time_of channel too", func(
		ctx SpecContext,
	) {
		openSource(ctx)
		openTimed(ctx)
		writeTimed(10)
		second := db.createStored(ctx, telem.Int64T)
		cfg := controlConfig("second", 200, channel.Key(second))
		cfg.TimeOf, cfg.EnableAutoCommit = channel.Key(derived), new(true)
		w := MustSucceed(db.svc.Open(ctx, cfg))
		for _, v := range []int64{10, 11} {
			Expect(w.Write(frame.NewUnary(
				channel.Key(second), telem.NewSeriesV(v),
			))).To(BeTrue())
		}
		cfg = controlConfig("live", 250, channel.Key(derived))
		cfg.Mode = writer.ModeStreamOnly
		live := MustSucceed(db.svc.Open(ctx, cfg))
		Expect(live.Write(timedFrame(
			live,
			[]telem.TimeStamp{11},
			channel.Keys{channel.Key(derived)},
			telem.NewSeriesV[int64](11),
		))).To(BeTrue())
		Expect(live.Close()).To(Succeed())
		Expect(writeSource(source, 12)).To(BeTrue())
		writeTimed(12)
		Expect(w.Close()).To(MatchError(cesium.ErrSamplesDropped))
		expectStored(ctx, second, 10)
		Expect(timed.Close()).To(Succeed())
		expectStored(ctx, derived, 10, 12)
	})

	It("Should end a lost turn of two channels that take their times from each other",
		func(ctx SpecContext) {
			store := func(key cesium.ChannelKey, second int64) {
				GinkgoHelper()
				cfg := controlConfig("store", 200, channel.Key(key))
				cfg.Start = telem.TimeStamp(second) * telem.SecondTS
				cfg.EnableAutoCommit = new(true)
				w := MustSucceed(db.svc.Open(ctx, cfg))
				Expect(w.Write(timedFrame(
					w,
					[]telem.TimeStamp{telem.TimeStamp(second)},
					channel.Keys{channel.Key(key)},
					telem.NewSeriesV(second),
				))).To(BeTrue())
				Expect(w.Close()).To(Succeed())
			}
			store(data, 10)
			store(derived, 50)
			// Each one writes one channel at the time of the other channel.
			openEach := func(key, of cesium.ChannelKey, start telem.TimeStamp) {
				GinkgoHelper()
				cfg := controlConfig("each", 200, channel.Key(key))
				cfg.ControlSubject.Key += strconv.Itoa(int(key))
				cfg.TimeOf, cfg.Start = channel.Key(of), start
				MustOpen(db.svc.Open(ctx, cfg))
			}
			openEach(derived, data, 10*telem.SecondTS)
			openEach(data, derived, 50*telem.SecondTS)
			cfg := controlConfig("live", 250, channel.Key(data))
			cfg.Mode, cfg.Start = writer.ModeStreamOnly, 60*telem.SecondTS
			live := MustSucceed(db.svc.Open(ctx, cfg))
			wrote := make(chan bool, 1)
			go func() {
				defer GinkgoRecover()
				wrote <- writeSource(live, 60)
			}()
			Eventually(wrote).Should(Receive(BeTrue()))
			Expect(live.Close()).To(Succeed())
		},
	)

	It("Should store samples ahead of a source that lost a turn before the open", func(
		ctx SpecContext,
	) {
		openSource(ctx)
		live := openLive(ctx, writer.ModeStreamOnly)
		Expect(writeSource(live, 11)).To(BeTrue())
		Expect(live.Close()).To(Succeed())
		openTimed(ctx)
		writeTimed(10, 12, 13)
		Expect(writeSource(source, 12)).To(BeTrue())
		Expect(writeSource(source, 13)).To(BeTrue())
		Expect(timed.Close()).To(Succeed())
		expectStored(ctx, derived, 10, 12, 13)
	})

	It("Should drop the samples ahead of a writer that gives the source back", func(
		ctx SpecContext,
	) {
		openSource(ctx)
		live := DeferClose(openLive(ctx, writer.ModePersistStream))
		setAuthority := func(auth control.Authority) {
			GinkgoHelper()
			Expect(live.SetAuthority(writer.Config{
				Authorities: []control.Authority{auth},
			})).To(Succeed())
		}
		Expect(writeSource(live, 11)).To(BeTrue())
		openTimed(ctx)
		writeTimed(10, 11, 12)
		setAuthority(100)
		Expect(writeSource(source, 12)).To(BeTrue())
		setAuthority(250)
		Expect(writeSource(live, 13)).To(BeTrue())
		Expect(timed.Close()).To(MatchError(cesium.ErrSamplesDropped))
		expectStored(ctx, derived, 10, 11)
		expectStored(ctx, data, 10, 11, 12, 13)
	})

	DescribeTable(
		"Should drop the samples ahead of a source that restarts after another writer",
		func(ctx SpecContext, before bool, mode writer.Mode, stored ...int64) {
			cfg := controlConfig("source", 200, channel.Key(data))
			cfg.EnableAutoCommit = new(true)
			first := MustSucceed(db.svc.Open(ctx, cfg))
			for _, second := range []int64{10, 20, 30} {
				Expect(writeSource(first, second)).To(BeTrue())
			}
			if before {
				openTimed(ctx)
			}
			Expect(first.Close()).To(Succeed())
			if !before {
				openTimed(ctx)
			}
			writeTimed(10, 20, 30, 40)
			other := controlConfig("other", 200, channel.Key(data))
			other.Start, other.Mode = 40*telem.SecondTS, mode
			other.EnableAutoCommit = new(true)
			live := MustSucceed(db.svc.Open(ctx, other))
			Expect(writeSource(live, 40)).To(BeTrue())
			Expect(live.Close()).To(Succeed())
			if slices.Contains(stored, 42) {
				other.Start, other.Mode = 42*telem.SecondTS, writer.ModePersistStream
				live = MustSucceed(db.svc.Open(ctx, other))
				Expect(writeSource(live, 42)).To(BeTrue())
				Expect(live.Close()).To(Succeed())
			}
			// The start is less than 1.5 steps after 30, so the source goes on in its
			// domain unless something ends it.
			cfg.Start = 44 * telem.SecondTS
			again := MustOpen(db.svc.Open(ctx, cfg))
			Expect(writeSource(again, 44)).To(BeTrue())
			err := timed.Close()
			expectStored(ctx, data, stored...)
			values := db.values(ctx, telem.TimeRangeMax, derived)
			for i, at := range db.stamps(ctx, derived) {
				Expect(at).To(Equal(telem.TimeStamp(values[i]) * telem.SecondTS))
			}
			if len(values) < 4 {
				Expect(err).To(MatchError(cesium.ErrSamplesDropped))
			}
		},
		Entry(
			"that only streams", true, writer.ModeStreamOnly,
			int64(10), int64(20), int64(30), int64(44),
		),
		Entry(
			"that only streams, with an open after the close", false,
			writer.ModeStreamOnly, int64(10), int64(20), int64(30), int64(44),
		),
		Entry(
			"that stores", true, writer.ModePersistStream,
			int64(10), int64(20), int64(30), int64(40), int64(44),
		),
		Entry(
			"that stores, with an open after the close", false,
			writer.ModePersistStream,
			int64(10), int64(20), int64(30), int64(40), int64(44),
		),
		Entry(
			"that only streams, before one that stores", true, writer.ModeStreamOnly,
			int64(10), int64(20), int64(30), int64(42), int64(44),
		),
		Entry(
			"that only persists", true, writer.ModePersistOnly,
			int64(10), int64(20), int64(30), int64(40), int64(44),
		),
	)

	DescribeTable(
		"Should keep the domain of a source whose time_of writer closed before the turn",
		func(ctx SpecContext, mode writer.Mode, stored ...int64) {
			openSource(ctx)
			openTimed(ctx)
			Expect(timed.Close()).To(Succeed())
			live := openLive(ctx, mode)
			Expect(writeSource(live, 11)).To(BeTrue())
			Expect(live.Close()).To(Succeed())
			Expect(writeSource(source, 12)).To(BeTrue())
			series := MustSucceed(
				db.Read(ctx, telem.TimeRangeMax, data),
			).Get(data).
				Series
			Expect(series[len(series)-1].Alignment.DomainIndex()).
				To(Equal(series[0].Alignment.DomainIndex()))
			expectStored(ctx, data, stored...)
		},
		Entry("of a stream-only writer", writer.ModeStreamOnly, int64(10), int64(12)),
		Entry(
			"of a writer that stores",
			writer.ModePersistStream, int64(10), int64(11), int64(12),
		),
	)
})
