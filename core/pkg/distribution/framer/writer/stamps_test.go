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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Data at the stored stamps of another channel", func() {
	var (
		db *testDB
		// source is the channel whose stamps the writers of data take.
		source, data cesium.ChannelKey
	)
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenLogDBOnFS(ctx, fs.NewMem())
		source = db.createStored(ctx, telem.Int64T)
		data = db.createStored(ctx, telem.Int64T)
	})
	// openTimeOf opens a session of name in mode on keys from start, which takes the
	// stamps of source.
	openTimeOf := func(
		ctx context.Context,
		name string,
		mode writer.Mode,
		keys []cesium.ChannelKey,
		start telem.TimeStamp,
		autoCommit bool,
	) *writer.Writer {
		GinkgoHelper()
		return MustSucceed(db.svc.Open(context.WithoutCancel(ctx), writer.Config{
			ControlSubject:           control.Subject{Key: name, Name: name},
			Keys:                     channel.KeysFromUint32(keys),
			TimeOf:                   channel.Key(source),
			Start:                    start,
			Mode:                     mode,
			EnableAutoCommit:         new(autoCommit),
			AutoIndexPersistInterval: telem.Hour,
			Sync:                     new(true),
		}))
	}
	// open opens a session that persists and streams.
	open := func(
		ctx context.Context,
		keys []cesium.ChannelKey,
		start telem.TimeStamp,
		autoCommit bool,
	) *writer.Writer {
		GinkgoHelper()
		return openTimeOf(
			ctx,
			"data",
			writer.ModePersistStream,
			keys,
			start,
			autoCommit,
		)
	}
	// openSource opens a session in mode that writes source and auto commits.
	openSource := func(
		ctx context.Context,
		mode writer.Mode,
		start telem.TimeStamp,
	) *writer.Writer {
		GinkgoHelper()
		return db.openSession(
			ctx,
			"clock",
			mode,
			[]cesium.ChannelKey{source},
			start,
			true,
			control.AuthorityAbsolute,
		)
	}
	// sourceAt returns a frame of w with a sample of source at each of seconds.
	sourceAt := func(w *writer.Writer, seconds ...telem.TimeStamp) frame.Frame {
		return frame.NewMulti(
			channel.Keys{w.Clocks()[channel.Key(source)], channel.Key(source)},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(seconds...),
				telem.NewSeries(make([]int64, len(seconds))),
			},
		)
	}
	// dataAt returns a frame of w with the samples v of data at seconds.
	dataAt := func(
		w *writer.Writer,
		seconds []telem.TimeStamp,
		v ...int64,
	) frame.Frame {
		GinkgoHelper()
		return timedFrame(
			w,
			seconds,
			channel.Keys{channel.Key(data)},
			telem.NewSeries(v),
		)
	}
	// idleClockIn opens a session in mode that writes source and auto commits its
	// stamps from 10 seconds on. Its first write syncs, and its second commits stamps
	// at 11 and 12 seconds that no sync makes durable within the hour.
	idleClockIn := func(ctx context.Context, mode writer.Mode) *writer.Writer {
		GinkgoHelper()
		clock := openSource(ctx, mode, 10*telem.SecondTS)
		for _, seconds := range [][]telem.TimeStamp{{10}, {11, 12}} {
			Expect(clock.Write(sourceAt(clock, seconds...))).To(BeTrue())
		}
		return clock
	}
	idleClock := func(ctx context.Context) *writer.Writer {
		GinkgoHelper()
		return idleClockIn(ctx, writer.ModePersistStream)
	}
	// commit commits w in the background, and returns where its error goes.
	commit := func(w *writer.Writer) chan error {
		errs := make(chan error, 1)
		go func() {
			_, _, err := w.Commit()
			errs <- err
		}()
		return errs
	}
	read := func(ctx context.Context, key cesium.ChannelKey) []telem.Series {
		GinkgoHelper()
		return MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key).Series
	}

	It("Should sync a writer of data and return while the session that holds the "+
		"clock is idle with stamps that no sync made durable", func(ctx SpecContext) {
		clock := idleClock(ctx)
		d := open(ctx, []cesium.ChannelKey{data}, 11*telem.SecondTS, false)
		Expect(d.Write(dataAt(d, []telem.TimeStamp{11, 12}, 1, 2))).To(BeTrue())
		Eventually(commit(d)).WithTimeout(5 * time.Second).Should(Receive(BeNil()))
		Expect(d.Close()).To(Succeed())
		Expect(clock.Close()).To(Succeed())
		Expect(read(ctx, data)).To(ConsistOf(MatchSeriesDataV[int64](1, 2)))
	})

	Describe("With a session that only streams in control of a channel", func() {
		var (
			held   cesium.ChannelKey
			keys   channel.Keys
			d      *writer.Writer
			viewer *writer.Writer
		)
		// write writes v to both channels of d at seconds. d lacks control of held once
		// viewer is open.
		write := func(seconds []telem.TimeStamp, v ...int64) {
			GinkgoHelper()
			MustSucceed(d.Write(timedFrame(
				d,
				seconds,
				keys,
				telem.NewSeriesV(v...),
				telem.NewSeriesV(v...),
			)))
		}
		view := func(ctx context.Context) {
			GinkgoHelper()
			viewer = db.openSession(
				ctx,
				"viewer",
				writer.ModeStreamOnly,
				[]cesium.ChannelKey{held},
				10*telem.SecondTS,
				false,
				control.AuthorityAbsolute,
			)
		}
		backfill := func() writer.Config {
			return writer.Config{
				ControlSubject: control.Subject{Key: "backfill", Name: "backfill"},
				Keys:           channel.Keys{channel.Key(held)},
				TimeOf:         channel.Key(source),
				Start:          10 * telem.SecondTS,
				Mode:           writer.ModePersistOnly,
				Sync:           new(true),
			}
		}
		BeforeEach(func(ctx SpecContext) {
			held = db.createStored(ctx, telem.Int64T)
			clock := openSource(ctx, writer.ModePersistStream, 10*telem.SecondTS)
			Expect(clock.Write(sourceAt(clock, 10, 11))).To(BeTrue())
			Expect(clock.EndDomain(channel.Keys{
				clock.Clocks()[channel.Key(source)],
			})).To(BeTrue())
			Expect(clock.Write(sourceAt(clock, 20, 21))).To(BeTrue())
			Expect(clock.Close()).To(Succeed())
			keys = channel.Keys{channel.Key(data), channel.Key(held)}
			d = MustSucceed(db.svc.Open(context.WithoutCancel(ctx), writer.Config{
				ControlSubject:   control.Subject{Key: "data", Name: "data"},
				Keys:             keys,
				TimeOf:           channel.Key(source),
				Start:            10 * telem.SecondTS,
				Mode:             writer.ModePersistStream,
				Authorities:      []control.Authority{1},
				EnableAutoCommit: new(false),
				Sync:             new(true),
			}))
		})

		It("Should keep the time of a sample that waits for its commit from a session "+
			"that only persists", func(ctx SpecContext) {
			write([]telem.TimeStamp{10}, 1)
			view(ctx)
			MustSucceed2(d.Commit())
			write([]telem.TimeStamp{11, 20}, 2, 3)
			MustSucceed2(d.Commit())
			Expect(db.svc.Open(ctx, backfill())).Error().To(SatisfyAll(
				MatchError(control.ErrUnauthorized),
				MatchError(ContainSubstring("because writer [data]<data> holds it")),
			))
			Expect(viewer.Close()).To(Succeed())
			MustSucceed2(d.Commit())
			Expect(d.Close()).To(Succeed())
			Expect(read(ctx, data)).To(ConsistOf(
				MatchSeriesDataV[int64](1, 2),
				MatchSeriesDataV[int64](3),
			))
			Expect(read(ctx, held)).To(ConsistOf(MatchSeriesDataV[int64](1)))
		})

		It("Should leave the time before the last commit free for a session that only "+
			"persists when no sample of the channel waits", func(ctx SpecContext) {
			view(ctx)
			write([]telem.TimeStamp{10, 11, 20}, 1, 2, 3)
			MustSucceed2(d.Commit())
			b := MustSucceed(db.svc.Open(ctx, backfill()))
			MustSucceed(b.Write(timedFrame(
				b,
				[]telem.TimeStamp{10, 11},
				channel.Keys{channel.Key(held)},
				telem.NewSeriesV[int64](7, 8),
			)))
			MustSucceed2(b.Commit())
			Expect(b.Close()).To(Succeed())
			Expect(viewer.Close()).To(Succeed())
			MustSucceed2(d.Commit())
			Expect(d.Close()).To(Succeed())
			Expect(read(ctx, data)).To(ConsistOf(
				MatchSeriesDataV[int64](1, 2),
				MatchSeriesDataV[int64](3),
			))
			Expect(read(ctx, held)).To(ConsistOf(MatchSeriesDataV[int64](7, 8)))
		})
	})

	DescribeTable("Should sync a writer of data and return while an idle session "+
		"that only persists takes part", func(
		ctx SpecContext,
		clockMode, dataMode writer.Mode,
	) {
		clock := idleClockIn(ctx, clockMode)
		d := openTimeOf(
			ctx,
			"data",
			dataMode,
			[]cesium.ChannelKey{data},
			11*telem.SecondTS,
			false,
		)
		Expect(d.Write(dataAt(d, []telem.TimeStamp{11, 12}, 1, 2))).To(BeTrue())
		Eventually(commit(d)).WithTimeout(5 * time.Second).Should(Receive(BeNil()))
		Expect(d.Close()).To(Succeed())
		Expect(clock.Close()).To(Succeed())
		Expect(read(ctx, data)).To(ConsistOf(MatchSeriesDataV[int64](1, 2)))
	},
		Entry("writing the source", writer.ModePersistOnly, writer.ModePersistStream),
		Entry("writing the data", writer.ModePersistStream, writer.ModePersistOnly),
	)

	It("Should keep the data of a session that closes while a persist-only session "+
		"that writes the source closes", func(ctx SpecContext) {
		for range 50 {
			source = db.createStored(ctx, telem.Int64T)
			data = db.createStored(ctx, telem.Int64T)
			clock := idleClockIn(ctx, writer.ModePersistOnly)
			d := open(ctx, []cesium.ChannelKey{data}, 11*telem.SecondTS, true)
			Expect(d.Write(dataAt(d, []telem.TimeStamp{11, 12}, 1, 2))).To(BeTrue())
			closed := make(chan error, 1)
			go func() { closed <- clock.Close() }()
			Expect(d.Close()).To(Succeed())
			Expect(receive(ctx, closed)).To(Succeed())
			Expect(read(ctx, data)).To(ConsistOf(MatchSeriesDataV[int64](1, 2)))
		}
	})

	It("Should keep the data of an auto commit session that closes before the "+
		"session that writes the source syncs its stamps", func(ctx SpecContext) {
		clock := idleClock(ctx)
		d := open(ctx, []cesium.ChannelKey{data}, 11*telem.SecondTS, true)
		Expect(d.Write(dataAt(d, []telem.TimeStamp{11}, 1))).To(BeTrue())
		Expect(clock.Write(sourceAt(clock, 13))).To(BeTrue())
		Expect(d.Write(dataAt(d, []telem.TimeStamp{12, 13}, 2, 3))).To(BeTrue())
		Expect(d.Close()).To(Succeed())
		Expect(clock.Close()).To(Succeed())
		Expect(DataOf(MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Get(data))).
			To(Equal(telem.NewSeriesV[int64](1, 2, 3).Data))
	})

	DescribeTable(
		"Should sync the source for a writer of data while the session that "+
			"writes the source writes, with no deadlock",
		func(
			ctx SpecContext,
			clockMode writer.Mode,
			autoCommit bool,
		) {
			const n = 50
			clock := openSource(ctx, clockMode, 10*telem.SecondTS)
			stamps := make([]telem.TimeStamp, n)
			for i := range stamps {
				stamps[i] = telem.TimeStamp(10 + i)
			}
			Expect(clock.Write(sourceAt(clock, stamps...))).To(BeTrue())
			d := open(
				ctx,
				[]cesium.ChannelKey{data},
				10*telem.SecondTS,
				autoCommit,
			)
			stop, clocked := make(chan struct{}), make(chan error, 1)
			stopClock := sync.OnceFunc(func() { close(stop) })
			DeferCleanup(stopClock)
			go func() {
				defer GinkgoRecover()
				for i := 0; ; i++ {
					select {
					case <-stop:
						clocked <- nil
						return
					default:
					}
					if _, err := clock.Write(
						sourceAt(clock, telem.TimeStamp(10+n+i)),
					); err != nil {
						clocked <- err
						return
					}
				}
			}()
			written := make(chan error, 1)
			go func() {
				defer GinkgoRecover()
				for i := range n {
					if _, err := d.Write(
						dataAt(d, stamps[i:i+1], int64(i)),
					); err != nil {
						written <- err
						return
					}
					if autoCommit {
						continue
					}
					if _, _, err := d.Commit(); err != nil {
						written <- err
						return
					}
				}
				written <- d.Close()
			}()
			Eventually(written).WithTimeout(10 * time.Second).Should(Receive(BeNil()))
			stopClock()
			Eventually(clocked).WithTimeout(10 * time.Second).Should(Receive(BeNil()))
			Expect(clock.Close()).To(Succeed())
			Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Get(data).Len()).
				To(Equal(int64(n)))
		},
		Entry(
			"through the shared writer, at each commit",
			writer.ModePersistStream,
			false,
		),
		Entry("through its own writer, at each commit", writer.ModePersistOnly, false),
		Entry("through the shared writer, at close", writer.ModePersistStream, true),
		Entry("through its own writer, at close", writer.ModePersistOnly, true),
	)
})
