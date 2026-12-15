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
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Data against stored stamps on the pointer log", func() {
	var (
		db        *testDB
		idx, data cesium.ChannelKey
	)
	BeforeEach(func(ctx SpecContext) {
		db = mustOpenLogDBOnFS(ctx, fs.NewMem())
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
	})
	// openMode opens a session of name in mode on keys from start.
	openMode := func(
		ctx context.Context,
		name string,
		mode writer.Mode,
		keys []cesium.ChannelKey,
		start telem.TimeStamp,
		autoCommit bool,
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
			Authorities:              []control.Authority{control.AuthorityAbsolute},
			EnableAutoCommit:         new(autoCommit),
			AutoIndexPersistInterval: telem.Hour,
			Sync:                     new(true),
		}))
	}
	// open opens a session of name that persists and streams.
	open := func(
		ctx context.Context,
		name string,
		keys []cesium.ChannelKey,
		start telem.TimeStamp,
		autoCommit bool,
	) *writer.Writer {
		GinkgoHelper()
		return openMode(ctx, name, writer.ModePersistStream, keys, start, autoCommit)
	}
	// idleClockIn opens a session in mode that holds the clock and auto commits its
	// stamps from 10 seconds on. Its first write syncs, and its second commits stamps
	// at 11 and 12 seconds that no sync makes durable within the hour.
	idleClockIn := func(ctx context.Context, mode writer.Mode) *writer.Writer {
		GinkgoHelper()
		clock := openMode(
			ctx,
			"clock",
			mode,
			[]cesium.ChannelKey{idx},
			10*telem.SecondTS,
			true,
		)
		for _, seconds := range [][]telem.TimeStamp{{10}, {11, 12}} {
			Expect(clock.Write(frame.NewUnary(
				channel.Key(idx),
				telem.NewSeriesSecondsTSV(seconds...),
			))).To(BeTrue())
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
		d := open(ctx, "data", []cesium.ChannelKey{data}, 11*telem.SecondTS, false)
		Expect(d.Write(frame.NewUnary(
			channel.Key(data),
			telem.NewSeriesV[int64](1, 2),
		))).To(BeTrue())
		Eventually(commit(d)).WithTimeout(5 * time.Second).Should(Receive(BeNil()))
		Expect(d.Close()).To(Succeed())
		Expect(clock.Close()).To(Succeed())
		Expect(read(ctx, data)).To(ConsistOf(MatchSeriesDataV[int64](1, 2)))
	})

	It("Should sync a session that writes a clock of its own and data against the "+
		"stamps of an idle session", func(ctx SpecContext) {
		ownIdx, ownData := GenerateChannelKey(), GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: ownIdx, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: ownData, Index: ownIdx, DataType: telem.Int64T},
		)).To(Succeed())
		clock := idleClock(ctx)
		both := open(
			ctx,
			"both",
			[]cesium.ChannelKey{ownIdx, ownData, data},
			11*telem.SecondTS,
			false,
		)
		Expect(both.Write(frame.NewMulti(
			channel.Keys{channel.Key(ownIdx), channel.Key(ownData)},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(11, 12),
				telem.NewSeriesV[int64](3, 4),
			},
		))).To(BeTrue())
		Expect(both.Write(frame.NewUnary(
			channel.Key(data),
			telem.NewSeriesV[int64](1, 2),
		))).To(BeTrue())
		Eventually(commit(both)).WithTimeout(5 * time.Second).Should(Receive(BeNil()))
		Expect(both.Close()).To(Succeed())
		Expect(clock.Close()).To(Succeed())
		Expect(read(ctx, data)).To(ConsistOf(MatchSeriesDataV[int64](1, 2)))
		Expect(read(ctx, ownData)).To(ConsistOf(MatchSeriesDataV[int64](3, 4)))
	})

	Describe("With a session that only streams in control of a channel", func() {
		var (
			held   cesium.ChannelKey
			keys   channel.Keys
			d      *writer.Writer
			viewer *writer.Writer
		)
		// write writes v to both channels of d, which lacks control of held once viewer
		// is open.
		write := func(v ...int64) {
			GinkgoHelper()
			MustSucceed(d.Write(frame.NewMulti(
				keys,
				[]telem.Series{telem.NewSeriesV(v...), telem.NewSeriesV(v...)},
			)))
		}
		view := func(ctx context.Context) {
			GinkgoHelper()
			viewer = openMode(
				ctx,
				"viewer",
				writer.ModeStreamOnly,
				[]cesium.ChannelKey{held},
				10*telem.SecondTS,
				false,
			)
		}
		backfill := func() writer.Config {
			return writer.Config{
				ControlSubject: control.Subject{Key: "backfill", Name: "backfill"},
				Keys:           channel.Keys{channel.Key(held)},
				Start:          10 * telem.SecondTS,
				Mode:           writer.ModePersistOnly,
				Sync:           new(true),
			}
		}
		BeforeEach(func(ctx SpecContext) {
			held = GenerateChannelKey()
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: held, Index: idx, DataType: telem.Int64T},
			)).To(Succeed())
			for _, seconds := range [][]telem.TimeStamp{{10, 11}, {20, 21}} {
				clock := open(
					ctx,
					"clock",
					[]cesium.ChannelKey{idx},
					seconds[0]*telem.SecondTS,
					true,
				)
				Expect(clock.Write(frame.NewUnary(
					channel.Key(idx),
					telem.NewSeriesSecondsTSV(seconds...),
				))).To(BeTrue())
				Expect(clock.Close()).To(Succeed())
			}
			keys = channel.Keys{channel.Key(data), channel.Key(held)}
			d = MustSucceed(db.svc.Open(context.WithoutCancel(ctx), writer.Config{
				ControlSubject:   control.Subject{Key: "data", Name: "data"},
				Keys:             keys,
				Start:            10 * telem.SecondTS,
				Mode:             writer.ModePersistStream,
				Authorities:      []control.Authority{1},
				EnableAutoCommit: new(false),
				Sync:             new(true),
			}))
		})

		It("Should keep the time of a sample that waits for its commit from a session "+
			"that only persists", func(ctx SpecContext) {
			write(1)
			view(ctx)
			MustSucceed2(d.Commit())
			write(2, 3)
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
			write(1, 2, 3)
			MustSucceed2(d.Commit())
			b := MustSucceed(db.svc.Open(ctx, backfill()))
			MustSucceed(b.Write(frame.NewUnary(
				channel.Key(held),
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
		d := openMode(
			ctx,
			"data",
			dataMode,
			[]cesium.ChannelKey{data},
			11*telem.SecondTS,
			false,
		)
		Expect(d.Write(frame.NewUnary(
			channel.Key(data),
			telem.NewSeriesV[int64](1, 2),
		))).To(BeTrue())
		Eventually(commit(d)).WithTimeout(5 * time.Second).Should(Receive(BeNil()))
		Expect(d.Close()).To(Succeed())
		Expect(clock.Close()).To(Succeed())
		Expect(read(ctx, data)).To(ConsistOf(MatchSeriesDataV[int64](1, 2)))
	},
		Entry("holding the clock", writer.ModePersistOnly, writer.ModePersistStream),
		Entry("writing the data", writer.ModePersistStream, writer.ModePersistOnly),
	)

	It("Should keep the data of a session that closes while a persist-only session "+
		"that holds the clock closes", func(ctx SpecContext) {
		for range 50 {
			idx, data = GenerateChannelKey(), GenerateChannelKey()
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
			)).To(Succeed())
			clock := idleClockIn(ctx, writer.ModePersistOnly)
			d := open(ctx, "data", []cesium.ChannelKey{data}, 11*telem.SecondTS, true)
			Expect(d.Write(frame.NewUnary(
				channel.Key(data),
				telem.NewSeriesV[int64](1, 2),
			))).To(BeTrue())
			closed := make(chan error, 1)
			go func() { closed <- clock.Close() }()
			Expect(d.Close()).To(Succeed())
			Expect(receive(ctx, closed)).To(Succeed())
			Expect(read(ctx, data)).To(ConsistOf(MatchSeriesDataV[int64](1, 2)))
		}
	})

	It("Should keep the data of an auto commit session that closes before the "+
		"session that holds the clock syncs its stamps", func(ctx SpecContext) {
		clock := idleClock(ctx)
		d := open(ctx, "data", []cesium.ChannelKey{data}, 11*telem.SecondTS, true)
		Expect(d.Write(frame.NewUnary(
			channel.Key(data),
			telem.NewSeriesV[int64](1),
		))).To(BeTrue())
		Expect(clock.Write(frame.NewUnary(
			channel.Key(idx),
			telem.NewSeriesSecondsTSV(13),
		))).To(BeTrue())
		Expect(d.Write(frame.NewUnary(
			channel.Key(data),
			telem.NewSeriesV[int64](2, 3),
		))).To(BeTrue())
		Expect(d.Close()).To(Succeed())
		Expect(clock.Close()).To(Succeed())
		Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Get(data).Data()).
			To(Equal(telem.NewSeriesV[int64](1, 2, 3).Data))
	})

	DescribeTable(
		"Should sync the clock for a writer of data while the session that "+
			"holds the clock writes, with no deadlock",
		func(
			ctx SpecContext,
			clockMode writer.Mode,
			autoCommit bool,
		) {
			const n = 50
			clock := openMode(
				ctx,
				"clock",
				clockMode,
				[]cesium.ChannelKey{idx},
				10*telem.SecondTS,
				true,
			)
			stamps := make([]telem.TimeStamp, n)
			for i := range stamps {
				stamps[i] = telem.TimeStamp(10 + i)
			}
			Expect(clock.Write(frame.NewUnary(
				channel.Key(idx),
				telem.NewSeriesSecondsTSV(stamps...),
			))).To(BeTrue())
			d := open(
				ctx,
				"data",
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
					if _, err := clock.Write(frame.NewUnary(
						channel.Key(idx),
						telem.NewSeriesSecondsTSV(telem.TimeStamp(10+n+i)),
					)); err != nil {
						clocked <- err
						return
					}
				}
			}()
			written := make(chan error, 1)
			go func() {
				defer GinkgoRecover()
				for i := range n {
					if _, err := d.Write(frame.NewUnary(
						channel.Key(data),
						telem.NewSeriesV(int64(i)),
					)); err != nil {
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

	Describe("The switch to the clock through the distribution writer", func() {
		var data2 cesium.ChannelKey
		BeforeEach(func(ctx SpecContext) {
			data2 = GenerateChannelKey()
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: data2, Index: idx, DataType: telem.Int64T},
			)).To(Succeed())
		})
		// openAt opens a session of name in mode on keys from start, at auth.
		openAt := func(
			ctx context.Context,
			name string,
			mode writer.Mode,
			keys []cesium.ChannelKey,
			start telem.TimeStamp,
			auth control.Authority,
			autoCommit bool,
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
				Authorities:              []control.Authority{auth},
				EnableAutoCommit:         new(autoCommit),
				AutoIndexPersistInterval: telem.Hour,
				Sync:                     new(true),
			}))
		}
		openClock := func(ctx context.Context, auth control.Authority) *writer.Writer {
			GinkgoHelper()
			return openAt(
				ctx,
				"clock",
				writer.ModePersistStream,
				[]cesium.ChannelKey{idx},
				10*telem.SecondTS,
				auth,
				false,
			)
		}
		openData := func(ctx context.Context, auth control.Authority) *writer.Writer {
			GinkgoHelper()
			return openAt(
				ctx,
				"data",
				writer.ModePersistStream,
				[]cesium.ChannelKey{data},
				10*telem.SecondTS,
				auth,
				false,
			)
		}
		clockAt := func(seconds ...telem.TimeStamp) frame.Frame {
			return frame.NewUnary(
				channel.Key(idx),
				telem.NewSeriesSecondsTSV(seconds...),
			)
		}
		values := func(v ...int64) frame.Frame {
			return frame.NewUnary(channel.Key(data), telem.NewSeriesV(v...))
		}
		stamped := func(seconds []telem.TimeStamp, v ...int64) frame.Frame {
			return frame.NewMulti(
				[]channel.Key{channel.Key(idx), channel.Key(data)},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(seconds...),
					telem.NewSeriesV(v...),
				},
			)
		}
		committed := func(w *writer.Writer) {
			GinkgoHelper()
			_, authorized := MustSucceed2(w.Commit())
			Expect(authorized).To(BeTrue())
		}
		stored := func(ctx context.Context, key cesium.ChannelKey) []byte {
			GinkgoHelper()
			return MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key).Data()
		}
		stampsAt := func(seconds ...telem.TimeStamp) []byte {
			return telem.NewSeriesSecondsTSV(seconds...).Data
		}

		It("Should commit the samples of the clock's holder, then switch a session of "+
			"data that takes the clock at a higher authority", func(ctx SpecContext) {
			clock := openClock(ctx, 100)
			Expect(clock.Write(clockAt(10, 11, 12))).To(BeTrue())
			committed(clock)
			Expect(clock.Write(clockAt(13))).To(BeTrue())
			d := openData(ctx, 200)
			Expect(d.Write(values(1, 2, 3))).To(BeTrue())
			committed(d)
			Expect(d.Write(stamped([]telem.TimeStamp{20}, 4))).To(BeTrue())
			Expect(clock.Write(clockAt(21))).To(BeFalse())
			committed(d)
			Expect(d.Close()).To(Succeed())
			Expect(clock.Close()).To(Succeed())
			Expect(stored(ctx, idx)).To(Equal(stampsAt(10, 11, 12, 13, 20)))
			Expect(
				stored(ctx, data),
			).To(Equal(telem.NewSeriesV[int64](1, 2, 3, 4).Data))
		})

		It("Should leave the clock to its holder at an empty series of the clock, and "+
			"switch at its first series with samples", func(ctx SpecContext) {
			clock := openClock(ctx, 100)
			Expect(clock.Write(clockAt(10, 11, 12))).To(BeTrue())
			committed(clock)
			d := openData(ctx, 200)
			Expect(d.Write(values(1, 2, 3))).To(BeTrue())
			committed(d)
			Expect(d.Write(stamped(nil))).To(BeTrue())
			Expect(clock.Write(clockAt(13))).To(BeTrue())
			committed(clock)
			Expect(d.Write(stamped([]telem.TimeStamp{20}, 4))).To(BeTrue())
			Expect(clock.Write(clockAt(21))).To(BeFalse())
			committed(d)
			Expect(d.Close()).To(Succeed())
			Expect(clock.Close()).To(Succeed())
			Expect(stored(ctx, idx)).To(Equal(stampsAt(10, 11, 12, 13, 20)))
			Expect(
				stored(ctx, data),
			).To(Equal(telem.NewSeriesV[int64](1, 2, 3, 4).Data))
		})

		DescribeTable(
			"Should commit the samples of a data channel that another session took, "+
				"take the clock, and leave out the series of that channel",
			func(ctx SpecContext, openFS Factory) {
				db = mustOpenLogDBOnFS(ctx, openFS())
				Expect(db.CreateChannel(
					ctx,
					cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
					cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
					cesium.Channel{Key: data2, Index: idx, DataType: telem.Int64T},
				)).To(Succeed())
				withData2 := func(fr frame.Frame, v ...int64) frame.Frame {
					return fr.Append(channel.Key(data2), telem.NewSeriesV(v...))
				}
				clock := openClock(ctx, 100)
				Expect(clock.Write(clockAt(10, 11))).To(BeTrue())
				committed(clock)
				Expect(clock.Close()).To(Succeed())
				d := openAt(
					ctx,
					"data",
					writer.ModePersistStream,
					[]cesium.ChannelKey{data, data2},
					10*telem.SecondTS,
					100,
					false,
				)
				Expect(d.Write(withData2(values(1, 2), 5, 6))).To(BeTrue())
				other := openAt(
					ctx,
					"other",
					writer.ModeStreamOnly,
					[]cesium.ChannelKey{data2},
					10*telem.SecondTS,
					200,
					false,
				)
				Expect(d.Write(withData2(stamped([]telem.TimeStamp{20}, 3), 7))).
					To(BeFalse())
				_, authorized := MustSucceed2(d.Commit())
				Expect(authorized).To(BeFalse())
				Expect(other.Close()).To(Succeed())
				Expect(d.Write(withData2(stamped([]telem.TimeStamp{21}, 4), 8))).
					To(BeTrue())
				committed(d)
				Expect(d.Close()).To(Succeed())
				Expect(stored(ctx, idx)).To(Equal(stampsAt(10, 11, 20, 21)))
				Expect(
					stored(ctx, data),
				).To(Equal(telem.NewSeriesV[int64](1, 2, 3, 4).Data))
				Expect(
					stored(ctx, data2),
				).To(Equal(telem.NewSeriesV[int64](5, 6, 8).Data))
			},
			Entry("in memory", FileSystems["memFS"]),
			Entry("on disk", FileSystems["osFS"]),
		)

		took := MatchError(ContainSubstring(
			"the writer writes the index since its first frame that held it",
		))
		DescribeTable(
			"Should fail the session on a refused frame after the switch, and name "+
				"the switch only for a frame that leaves out the clock or its data",
			func(ctx SpecContext, next func() frame.Frame, cause types.GomegaMatcher) {
				clock := openClock(ctx, 100)
				Expect(clock.Write(clockAt(10, 11))).To(BeTrue())
				committed(clock)
				Expect(clock.Close()).To(Succeed())
				d := openData(ctx, 100)
				Expect(d.Write(stamped([]telem.TimeStamp{20}, 1))).To(BeTrue())
				refused := SatisfyAll(MatchError(validate.ErrValidation), cause)
				Expect(d.Write(next())).Error().To(refused)
				Expect(d.Commit()).Error().To(refused)
				Expect(d.Close()).To(refused)
				Expect(stored(ctx, idx)).To(Equal(stampsAt(10, 11)))
				Expect(stored(ctx, data)).To(BeEmpty())
			},
			Entry("data alone", func() frame.Frame { return values(2) }, took),
			Entry("the clock alone", func() frame.Frame { return clockAt(21) }, took),
			Entry(
				"the clock and its data at two lengths",
				func() frame.Frame { return stamped([]telem.TimeStamp{21, 22}, 2) },
				SatisfyAll(
					MatchError(ContainSubstring(
						"frame must have the same length for all series",
					)),
					Not(took),
				),
			),
		)

		It("Should refuse the write of the clock below the authority of its holder, "+
			"and switch once the holder leaves", func(ctx SpecContext) {
			clock := openClock(ctx, 200)
			Expect(clock.Write(clockAt(10, 11, 12))).To(BeTrue())
			committed(clock)
			d := openData(ctx, 100)
			Expect(d.Write(values(1, 2))).To(BeTrue())
			committed(d)
			Expect(d.Write(stamped([]telem.TimeStamp{20}, 3))).To(BeFalse())
			_, authorized := MustSucceed2(d.Commit())
			Expect(authorized).To(BeFalse())
			Expect(clock.Write(clockAt(13))).To(BeTrue())
			committed(clock)
			Expect(clock.Close()).To(Succeed())
			Expect(d.Write(stamped([]telem.TimeStamp{21}, 4))).To(BeTrue())
			committed(d)
			Expect(d.Close()).To(Succeed())
			Expect(stored(ctx, idx)).To(Equal(stampsAt(10, 11, 12, 13, 21)))
			Expect(stored(ctx, data)).To(Equal(telem.NewSeriesV[int64](1, 2, 4).Data))
		})

		It("Should hand the clock from a switched session to the next holder at its "+
			"first write", func(ctx SpecContext) {
			clock := openClock(ctx, 50)
			Expect(clock.Write(clockAt(10))).To(BeTrue())
			committed(clock)
			d := openData(ctx, 100)
			Expect(d.Write(values(1))).To(BeTrue())
			committed(d)
			Expect(d.Write(stamped([]telem.TimeStamp{20}, 2))).To(BeTrue())
			committed(d)
			next := openAt(
				ctx,
				"next",
				writer.ModePersistStream,
				[]cesium.ChannelKey{idx},
				10*telem.SecondTS,
				250,
				false,
			)
			Expect(next.Write(clockAt(30))).To(BeTrue())
			committed(next)
			Expect(d.Write(stamped([]telem.TimeStamp{31}, 3))).To(BeFalse())
			Expect(next.Close()).To(Succeed())
			Expect(d.Close()).To(Succeed())
			Expect(clock.Close()).To(Succeed())
			Expect(stored(ctx, idx)).To(Equal(stampsAt(10, 20, 30)))
			Expect(stored(ctx, data)).To(Equal(telem.NewSeriesV[int64](1, 2).Data))
		})

		It("Should leave the clock writable for its last holder when the switch "+
			"fails", func(ctx SpecContext) {
			clock := openClock(ctx, 100)
			Expect(clock.Write(clockAt(10, 11, 12, 13, 14, 15))).To(BeTrue())
			committed(clock)
			d := openData(ctx, 200)
			Expect(d.Write(values(1, 2))).To(BeTrue())
			committed(d)
			Expect(d.Write(stamped([]telem.TimeStamp{12}, 3))).Error().
				To(MatchError(ContainSubstring("inside its stored data")))
			Expect(clock.Write(clockAt(16))).To(BeTrue())
			committed(clock)
			Expect(clock.Close()).To(Succeed())
			Expect(d.Close()).To(MatchError(ContainSubstring("inside its stored data")))
			Expect(stored(ctx, idx)).To(Equal(stampsAt(10, 11, 12, 13, 14, 15, 16)))
			Expect(stored(ctx, data)).To(Equal(telem.NewSeriesV[int64](1, 2).Data))
		})

		It("Should keep the data that a switch commits from a delete of the clock "+
			"until the first sync of the switched session", func(ctx SpecContext) {
			clock := openClock(ctx, 100)
			Expect(clock.Write(clockAt(10, 11, 12, 13, 14, 15))).To(BeTrue())
			committed(clock)
			d := openData(ctx, 200)
			Expect(d.Write(values(1, 2, 3))).To(BeTrue())
			Expect(d.Write(stamped([]telem.TimeStamp{20}, 4))).To(BeTrue())
			free := (14 * telem.SecondTS).Range(15 * telem.SecondTS)
			Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{idx}, free)).
				To(MatchError(ContainSubstring("held by another writer")))
			Eventually(commit(d)).WithTimeout(5 * time.Second).Should(Receive(BeNil()))
			Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{idx}, free)).
				To(Succeed())
			Expect(d.Close()).To(Succeed())
			Expect(clock.Close()).To(Succeed())
			Expect(stored(ctx, idx)).To(Equal(stampsAt(10, 11, 12, 13, 15, 20)))
		})

		DescribeTable("Should take the clock at the data authority that a "+
			"SetAuthority set before the switch, and move the clock with a "+
			"SetAuthority after it",
			func(ctx SpecContext, keyed bool) {
				clock := openClock(ctx, 100)
				Expect(clock.Write(clockAt(10, 11, 12))).To(BeTrue())
				committed(clock)
				d := openData(ctx, 50)
				Expect(d.Write(values(1))).To(BeTrue())
				committed(d)
				Expect(d.SetAuthority(writer.Config{
					Keys:        channel.Keys{channel.Key(data)},
					Authorities: []control.Authority{200},
				})).To(Succeed())
				Expect(d.Write(stamped([]telem.TimeStamp{20}, 2))).To(BeTrue())
				committed(d)
				after := writer.Config{Authorities: []control.Authority{10}}
				if keyed {
					after.Keys = channel.Keys{channel.Key(data)}
				}
				Expect(d.SetAuthority(after)).To(Succeed())
				Expect(clock.Write(clockAt(21))).To(BeTrue())
				committed(clock)
				Expect(d.Write(stamped([]telem.TimeStamp{22}, 3))).To(BeFalse())
				Expect(d.Close()).To(Succeed())
				Expect(clock.Close()).To(Succeed())
				Expect(stored(ctx, idx)).To(Equal(stampsAt(10, 11, 12, 20, 21)))
				Expect(stored(ctx, data)).To(Equal(telem.NewSeriesV[int64](1, 2).Data))
			},
			Entry("named for the data channel", true),
			Entry("with no keys", false),
		)

		It("Should refuse the write of the clock below the authority of its holder "+
			"for a session that errs on an unauthorized open", func(ctx SpecContext) {
			clock := openClock(ctx, 200)
			Expect(clock.Write(clockAt(10))).To(BeTrue())
			committed(clock)
			d := MustSucceed(db.svc.Open(ctx, writer.Config{
				ControlSubject:           control.Subject{Key: "data", Name: "data"},
				Keys:                     channel.Keys{channel.Key(data)},
				Start:                    10 * telem.SecondTS,
				Mode:                     writer.ModePersistStream,
				Authorities:              []control.Authority{100},
				ErrOnUnauthorized:        new(true),
				EnableAutoCommit:         new(false),
				AutoIndexPersistInterval: telem.Hour,
				Sync:                     new(true),
			}))
			Expect(d.Write(stamped([]telem.TimeStamp{20}, 1))).To(BeFalse())
			Expect(d.Close()).To(Succeed())
			Expect(clock.Close()).To(Succeed())
		})

		It("Should leave the clock writable for its last holder when the switch "+
			"fails after it claims the clock", func(ctx SpecContext) {
			tsFS := WrapFaultyFS(fs.NewMem())
			db = mustOpenLogDBOnFS(ctx, tsFS)
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
			)).To(Succeed())
			clock := openClock(ctx, 100)
			Expect(clock.Write(clockAt(10, 11, 12))).To(BeTrue())
			committed(clock)
			d := openData(ctx, 200)
			Expect(d.Write(values(1, 2))).To(BeTrue())
			committed(d)
			tsFS.SetOptions(WithFailOpen())
			Expect(d.Write(stamped([]telem.TimeStamp{20}, 3))).Error().
				To(MatchError(ContainSubstring("faulty file system")))
			tsFS.SetOptions()
			Expect(clock.Write(clockAt(21))).To(BeTrue())
			committed(clock)
			Expect(clock.Close()).To(Succeed())
			Expect(d.Close()).To(MatchError(ContainSubstring("faulty file system")))
			Expect(stored(ctx, idx)).To(Equal(stampsAt(10, 11, 12, 21)))
		})

		It("Should take the control of the clock for a session that only streams, and "+
			"leave the stored clock to its holder", func(ctx SpecContext) {
			clock := openClock(ctx, 100)
			Expect(clock.Write(clockAt(10, 11))).To(BeTrue())
			committed(clock)
			d := openAt(
				ctx,
				"data",
				writer.ModeStreamOnly,
				[]cesium.ChannelKey{data},
				10*telem.SecondTS,
				200,
				false,
			)
			Expect(d.Write(stamped([]telem.TimeStamp{20}, 1))).To(BeTrue())
			Expect(clock.Write(clockAt(12))).To(BeFalse())
			_, authorized := MustSucceed2(clock.Commit())
			Expect(authorized).To(BeFalse())
			Expect(d.Close()).To(Succeed())
			Expect(clock.Write(clockAt(13))).To(BeTrue())
			committed(clock)
			Expect(clock.Close()).To(Succeed())
			Expect(stored(ctx, idx)).To(Equal(stampsAt(10, 11, 13)))
			Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Get(data).Len()).
				To(BeZero())
		})

		It("Should end the domain of a session that only streams and joined the "+
			"clock with no sync of the writers of the clock", func(ctx SpecContext) {
			tsFS := WrapFaultyFS(fs.NewMem())
			db = mustOpenLogDBOnFS(ctx, tsFS)
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
			)).To(Succeed())
			clock := idleClockIn(ctx, writer.ModePersistOnly)
			leader := openAt(
				ctx,
				"leader",
				writer.ModeStreamOnly,
				[]cesium.ChannelKey{idx},
				10*telem.SecondTS,
				200,
				false,
			)
			d := openAt(
				ctx,
				"data",
				writer.ModeStreamOnly,
				[]cesium.ChannelKey{data},
				11*telem.SecondTS,
				100,
				false,
			)
			Expect(d.Write(stamped([]telem.TimeStamp{20}, 1))).To(BeFalse())
			Expect(leader.Close()).To(Succeed())
			tsFS.SetOptions(WithFailSync())
			Expect(MustSucceed(d.EndDomain(channel.Keys{channel.Key(idx)}))).
				To(BeTrue())
			tsFS.SetOptions()
			Expect(d.Close()).To(Succeed())
			Expect(clock.Close()).To(Succeed())
		})

		It("Should sync a switched session that only persists for a writer of data "+
			"against its stamps", func(ctx SpecContext) {
			clock := openClock(ctx, 100)
			Expect(clock.Write(clockAt(10, 11))).To(BeTrue())
			committed(clock)
			Expect(clock.Close()).To(Succeed())
			d := openAt(
				ctx,
				"data",
				writer.ModePersistOnly,
				[]cesium.ChannelKey{data},
				10*telem.SecondTS,
				control.AuthorityAbsolute,
				true,
			)
			Expect(d.Write(values(1, 2))).To(BeTrue())
			Expect(d.Write(stamped([]telem.TimeStamp{20, 21}, 3, 4))).To(BeTrue())
			other := openAt(
				ctx,
				"other",
				writer.ModePersistStream,
				[]cesium.ChannelKey{data2},
				20*telem.SecondTS,
				control.AuthorityAbsolute,
				false,
			)
			Expect(other.Write(frame.NewUnary(
				channel.Key(data2),
				telem.NewSeriesV[int64](5, 6),
			))).To(BeTrue())
			Eventually(
				commit(other),
			).WithTimeout(5 * time.Second).
				Should(Receive(BeNil()))
			Expect(other.Close()).To(Succeed())
			Expect(d.Close()).To(Succeed())
			Expect(stored(ctx, data2)).To(Equal(telem.NewSeriesV[int64](5, 6).Data))
			Expect(stored(ctx, idx)).To(Equal(stampsAt(10, 11, 20, 21)))
			Expect(
				stored(ctx, data),
			).To(Equal(telem.NewSeriesV[int64](1, 2, 3, 4).Data))
		})

		Describe("At the file size cap", func() {
			var text cesium.ChannelKey
			BeforeEach(func(ctx SpecContext) {
				db = openTestDB(
					ctx,
					fs.NewMem(),
					true,
					alamos.Instrumentation{},
					cesium.WithFileSizeCap(32),
				)
				idx, text = GenerateChannelKey(), GenerateChannelKey()
				Expect(db.CreateChannel(
					ctx,
					cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
					cesium.Channel{Key: text, Index: idx, DataType: telem.StringT},
				)).To(Succeed())
			})

			It("Should end the domain of a session that joined the clock and seals "+
				"its segment against stamps of an idle session that no sync made "+
				"durable",
				func(ctx SpecContext) {
					clock := idleClockIn(ctx, writer.ModePersistOnly)
					leader := openAt(
						ctx,
						"leader",
						writer.ModeStreamOnly,
						[]cesium.ChannelKey{idx},
						10*telem.SecondTS,
						200,
						false,
					)
					d := openAt(
						ctx,
						"data",
						writer.ModePersistStream,
						[]cesium.ChannelKey{text},
						11*telem.SecondTS,
						100,
						false,
					)
					samples := telem.NewSeriesV(
						"a sample past the file size cap",
						"a second sample past the cap",
					)
					Expect(d.Write(frame.NewUnary(channel.Key(text), samples))).
						To(BeTrue())
					Expect(d.Write(frame.NewMulti(
						[]channel.Key{channel.Key(idx), channel.Key(text)},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(20),
							telem.NewSeriesV("a refused sample"),
						},
					))).To(BeFalse())
					Expect(leader.Close()).To(Succeed())
					ended := make(chan bool, 1)
					go func() {
						defer GinkgoRecover()
						ended <- MustSucceed(
							d.EndDomain(channel.Keys{channel.Key(idx)}),
						)
					}()
					Eventually(ended).WithTimeout(5 * time.Second).
						Should(Receive(BeTrue()))
					Expect(d.Close()).To(Succeed())
					Expect(clock.Close()).To(Succeed())
					Expect(stored(ctx, text)).To(Equal(samples.Data))
				})
		})
	})
})
