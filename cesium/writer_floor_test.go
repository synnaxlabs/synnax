// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"context"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe(
	"A writer whose clock is behind the writer it takes over from",
	func() {
		const (
			ms = telem.MillisecondTS
			s  = telem.SecondTS
		)
		var (
			root                fs.FS
			db                  *cesium.DB
			clock, data, beside cesium.ChannelKey
			chTypes             map[cesium.ChannelKey]telem.DataType
			stop                func()
		)
		start := func(ctx SpecContext) {
			GinkgoHelper()
			db = openDBOnFS(
				ctx,
				root,
				cesium.WithClockKeys((&clockLease{}).take),
			)
			db.SetRecordedClocks([]cesium.ChannelKey{clock})
			stop = StartRun(db.Run)
		}
		closeDB := func(ctx SpecContext) {
			GinkgoHelper()
			stop()
			Expect(db.Close(ctx)).To(Succeed())
		}
		BeforeEach(func(ctx SpecContext) {
			root = fs.NewMem()
			clock, data, beside = GenerateChannelKey(), GenerateChannelKey(),
				GenerateChannelKey()
			chTypes = map[cesium.ChannelKey]telem.DataType{
				clock:  telem.TimestampT,
				data:   telem.Int64T,
				beside: telem.Int64T,
			}
			start(ctx)
			DeferCleanup(closeDB)
		})
		// openAt opens an inheriting writer of keys, which hold the clock, from start.
		openAt := func(
			ctx context.Context,
			start telem.TimeStamp,
			keys ...cesium.ChannelKey,
		) *cesium.Writer {
			GinkgoHelper()
			return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels:   keys,
				Types:      chTypes,
				Clock:      clock,
				Start:      start,
				Inheriting: true,
			}))
		}
		open := func(ctx context.Context, keys ...cesium.ChannelKey) *cesium.Writer {
			GinkgoHelper()
			return openAt(ctx, 1*s, keys...)
		}
		// openBounded opens a bounded writer of keys, which hold the clock, from 1 s.
		openBounded := func(
			ctx context.Context,
			keys ...cesium.ChannelKey,
		) *cesium.Writer {
			GinkgoHelper()
			return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Types:    chTypes,
				Clock:    clock,
				Start:    1 * s,
				Bounded:  true,
			}))
		}
		// openPicked opens an inheriting writer of keys on a clock that storage picks.
		openPicked := func(
			ctx context.Context,
			keys ...cesium.ChannelKey,
		) *cesium.Writer {
			GinkgoHelper()
			return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:      chTypes,
				Groups:     []cesium.Group{{Keys: keys}},
				Start:      1 * s,
				Inheriting: true,
			}))
		}
		// frame returns a sample of each of keys at each of stamps under the clock at.
		// Each value is the milliseconds of its stamp, so a spec sees a moved time.
		frame := func(
			at cesium.ChannelKey,
			stamps []telem.TimeStamp,
			keys ...cesium.ChannelKey,
		) cesium.Frame {
			values := make([]int64, len(stamps))
			for i, stamp := range stamps {
				values[i] = int64(stamp / ms)
			}
			series := make([]telem.Series, 1+len(keys))
			series[0] = telem.NewSeries(stamps)
			for i := range keys {
				series[i+1] = telem.NewSeries(values)
			}
			return telem.MultiFrame(
				slices.Concat([]cesium.ChannelKey{at}, keys),
				series,
			)
		}
		put := func(
			ctx context.Context,
			w *cesium.Writer,
			at cesium.ChannelKey,
			stamps []telem.TimeStamp,
			keys ...cesium.ChannelKey,
		) {
			GinkgoHelper()
			mustWrite(ctx, w, frame(at, stamps, keys...))
			mustCommit(ctx, w)
		}
		at := func(stamps ...telem.TimeStamp) []telem.TimeStamp { return stamps }
		stampsOf := func(
			ctx context.Context,
			key cesium.ChannelKey,
		) (stamps []telem.TimeStamp) {
			GinkgoHelper()
			for _, s := range MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).
				Get(key).Series {
				stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
			}
			return stamps
		}
		valuesOf := func(ctx context.Context, key cesium.ChannelKey) (values []int64) {
			GinkgoHelper()
			for _, s := range MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).
				Get(key).Series {
				values = append(values, s.Unmarshal[int64]()...)
			}
			return values
		}
		movedOf := func(w *cesium.Writer) []cesium.MovedSamples {
			moved, _ := w.TakeMoved()
			return moved
		}
		expectRefused := func(ctx context.Context, w *cesium.Writer, fr cesium.Frame) {
			GinkgoHelper()
			_, _, err := w.Write(ctx, fr, nil)
			if err == nil {
				_, _, err = w.Commit(ctx, nil)
			}
			Expect(
				err,
			).To(MatchError(validate.ErrValidation), "the write or the commit")
			Expect(movedOf(w)).To(BeEmpty())
			Expect(w.Close(ctx)).To(MatchError(validate.ErrValidation), "the close")
		}

		It(
			"Should store each sample at the next free nanosecond until its stamps pass "+
				"those of the last writer",
			func(ctx SpecContext) {
				ahead, behind := open(ctx, clock, data), open(ctx, clock, data)
				put(ctx, ahead, clock, at(9*s, 10*s), data)
				Expect(db.Handoff(ctx, clock, ahead, behind)).To(Succeed())
				Expect(ahead.Close(ctx)).To(Succeed())
				put(ctx, behind, clock, at(8100*ms, 8200*ms, 10300*ms), data)
				Expect(movedOf(behind)).To(Equal([]cesium.MovedSamples{{
					Key:     data,
					Count:   2,
					Largest: telem.TimeSpan(1900*ms + 1),
				}}))
				put(ctx, behind, clock, at(10400*ms), data)
				Expect(movedOf(behind)).To(BeEmpty())
				Expect(stampsOf(ctx, clock)).To(Equal(
					at(9*s, 10*s, 10*s+1, 10*s+2, 10300*ms, 10400*ms),
				))
				Expect(valuesOf(ctx, data)).To(Equal(
					[]int64{9000, 10000, 8100, 8200, 10300, 10400},
				))
				Expect(behind.Close(ctx)).To(Succeed())
			},
		)

		It("Should keep moving over several writes, and refuse a stamp that goes back "+
			"behind the last one that the caller sent", func(ctx SpecContext) {
			ahead, behind := open(ctx, clock, data), open(ctx, clock, data)
			put(ctx, ahead, clock, at(10*s), data)
			Expect(db.Handoff(ctx, clock, ahead, behind)).To(Succeed())
			Expect(ahead.Close(ctx)).To(Succeed())
			put(ctx, behind, clock, at(5*s), data)
			put(ctx, behind, clock, at(6*s), data)
			Expect(stampsOf(ctx, clock)).To(Equal(at(10*s, 10*s+1, 10*s+2)))
			Expect(movedOf(behind)).To(Equal([]cesium.MovedSamples{{
				Key:     data,
				Count:   2,
				Largest: telem.TimeSpan(5*s + 1),
			}}))
			expectRefused(ctx, behind, frame(clock, at(5500*ms), data))
			Expect(stampsOf(ctx, clock)).To(HaveLen(3))
		})

		It(
			"Should return the stored stamps, and leave the frame of the caller as it is",
			func(ctx SpecContext) {
				ahead, behind := open(ctx, clock, data), open(ctx, clock, data)
				put(ctx, ahead, clock, at(10*s), data)
				Expect(db.Handoff(ctx, clock, ahead, behind)).To(Succeed())
				Expect(ahead.Close(ctx)).To(Succeed())
				fr := frame(clock, at(8*s, 9*s), data)
				written := mustWrite(ctx, behind, fr)
				got := written.Get(clock).Series[0]
				Expect(got.Unmarshal[telem.TimeStamp]()).To(Equal(at(10*s+1, 10*s+2)))
				Expect(got.TimeRange).To(Equal((10*s + 1).Range(10*s + 3)))
				Expect(fr.Get(clock).Series[0].Unmarshal[telem.TimeStamp]()).
					To(Equal(at(8*s, 9*s)))
				mustCommit(ctx, behind)
				Expect(behind.Close(ctx)).To(Succeed())
			},
		)

		It("Should count a moved sample only once a commit stores it", func(
			ctx SpecContext,
		) {
			ahead, behind := open(ctx, clock, data), open(ctx, clock, data)
			put(ctx, ahead, clock, at(10*s), data)
			Expect(db.Handoff(ctx, clock, ahead, behind)).To(Succeed())
			Expect(ahead.Close(ctx)).To(Succeed())
			mustWrite(ctx, behind, frame(clock, at(8*s), data))
			Expect(movedOf(behind)).To(BeEmpty())
			mustCommit(ctx, behind)
			Expect(movedOf(behind)).To(HaveLen(1))
			Expect(movedOf(behind)).To(BeEmpty())
			Expect(behind.Close(ctx)).To(Succeed())
		})

		It(
			"Should report that its next sample can move until its stamps pass those of "+
				"the last writer",
			func(ctx SpecContext) {
				ahead, behind := open(ctx, clock, data), open(ctx, clock, data)
				put(ctx, ahead, clock, at(10*s), data)
				_, moving := ahead.TakeMoved()
				Expect(moving).To(BeFalse())
				Expect(db.Handoff(ctx, clock, ahead, behind)).To(Succeed())
				Expect(ahead.Close(ctx)).To(Succeed())
				put(ctx, behind, clock, at(8*s), data)
				_, moving = behind.TakeMoved()
				Expect(moving).To(BeTrue())
				put(ctx, behind, clock, at(11*s), data)
				_, moving = behind.TakeMoved()
				Expect(moving).To(BeFalse())
				Expect(behind.Close(ctx)).To(Succeed())
			},
		)

		It(
			"Should move its samples after the last writer closed",
			func(ctx SpecContext) {
				ahead, behind := open(ctx, clock, data), open(ctx, clock, data)
				put(ctx, ahead, clock, at(10*s), data)
				Expect(ahead.Close(ctx)).To(Succeed())
				put(ctx, behind, clock, at(8*s), data)
				Expect(stampsOf(ctx, clock)).To(Equal(at(10*s, 10*s+1)))
				Expect(movedOf(behind)).To(HaveLen(1))
				Expect(behind.Close(ctx)).To(Succeed())
			},
		)

		It("Should move its samples when it opened after the last sample of a writer "+
			"that was still open", func(ctx SpecContext) {
			ahead := open(ctx, clock, data)
			put(ctx, ahead, clock, at(10*s), data)
			behind := openAt(ctx, 0, clock, data)
			Expect(db.Handoff(ctx, clock, ahead, behind)).To(Succeed())
			Expect(ahead.Close(ctx)).To(Succeed())
			put(ctx, behind, clock, at(8*s), data)
			Expect(stampsOf(ctx, clock)).To(Equal(at(10*s, 10*s+1)))
			Expect(movedOf(behind)).To(HaveLen(1))
			Expect(behind.Close(ctx)).To(Succeed())
		})

		// closedFirst returns a writer that opened after a writer stored 7 s and 10 s
		// and closed, and that waited for one that stored nothing.
		closedFirst := func(ctx SpecContext) *cesium.Writer {
			GinkgoHelper()
			ahead := open(ctx, clock, data)
			put(ctx, ahead, clock, at(7*s, 10*s), data)
			Expect(ahead.Close(ctx)).To(Succeed())
			silent, behind := openAt(ctx, 0, clock, data), openAt(ctx, 0, clock, data)
			Expect(silent.Close(ctx)).To(Succeed())
			return behind
		}

		It("Should store a sample at its own stamp when the writer that stored the "+
			"later ones closed before it opened", func(ctx SpecContext) {
			behind := closedFirst(ctx)
			put(ctx, behind, clock, at(5*s), data)
			Expect(stampsOf(ctx, clock)).To(Equal(at(5*s, 7*s, 10*s)))
			Expect(movedOf(behind)).To(BeEmpty())
			Expect(behind.Close(ctx)).To(Succeed())
		})

		It(
			"Should refuse a sample inside the samples of a writer that closed before it "+
				"opened",
			func(ctx SpecContext) {
				expectRefused(ctx, closedFirst(ctx), frame(clock, at(8*s), data))
				Expect(stampsOf(ctx, clock)).To(Equal(at(7*s, 10*s)))
			},
		)

		It("Should store a sample at its own stamp when a writer that stored nothing "+
			"went on with the segment of a closed one", func(ctx SpecContext) {
			ahead := open(ctx, clock, data)
			put(ctx, ahead, clock, at(7*s, 10*s), data)
			Expect(ahead.Close(ctx)).To(Succeed())
			silent, behind := openAt(
				ctx,
				11*s,
				clock,
				data,
			), openAt(
				ctx,
				0,
				clock,
				data,
			)
			Expect(silent.Close(ctx)).To(Succeed())
			put(ctx, behind, clock, at(5*s), data)
			Expect(stampsOf(ctx, clock)).To(Equal(at(5*s, 7*s, 10*s)))
			Expect(movedOf(behind)).To(BeEmpty())
			Expect(behind.Close(ctx)).To(Succeed())
		})

		It("Should move a sample past a writer that went on with the segment of a "+
			"closed one and stored a sample", func(ctx SpecContext) {
			ahead := open(ctx, clock, data)
			put(ctx, ahead, clock, at(7*s, 10*s), data)
			Expect(ahead.Close(ctx)).To(Succeed())
			next, behind := openAt(ctx, 11*s, clock, data), openAt(ctx, 0, clock, data)
			put(ctx, next, clock, at(12*s), data)
			Expect(next.Close(ctx)).To(Succeed())
			put(ctx, behind, clock, at(5*s), data)
			Expect(stampsOf(ctx, clock)).To(Equal(at(7*s, 10*s, 12*s, 12*s+1)))
			Expect(movedOf(behind)).To(HaveLen(1))
			Expect(behind.Close(ctx)).To(Succeed())
		})

		DescribeTable("Should store a sample at its own stamp after a writer of data "+
			"against later stored stamps",
			func(
				ctx SpecContext,
				give func(ctx SpecContext, against, behind *cesium.Writer),
			) {
				times := openAt(ctx, 100*s, clock)
				put(ctx, times, clock, at(100*s, 101*s))
				Expect(times.Close(ctx)).To(Succeed())
				against := openAt(ctx, 100*s, data)
				behind := openAt(ctx, 0, clock, data)
				mustWrite(ctx, against, telem.UnaryFrame(
					data,
					telem.NewSeriesV[int64](100_000, 101_000),
				))
				mustCommit(ctx, against)
				give(ctx, against, behind)
				put(ctx, behind, clock, at(8*s), data)
				Expect(stampsOf(ctx, clock)).To(Equal(at(8*s, 100*s, 101*s)))
				Expect(valuesOf(ctx, data)).To(Equal([]int64{8000, 100_000, 101_000}))
				Expect(movedOf(behind)).To(BeEmpty())
				Expect(behind.Close(ctx)).To(Succeed())
			},
			Entry("that closed", func(ctx SpecContext, against, _ *cesium.Writer) {
				Expect(against.Close(ctx)).To(Succeed())
			}),
			Entry("that handed the data over", func(
				ctx SpecContext,
				against, behind *cesium.Writer,
			) {
				Expect(db.Handoff(ctx, clock, against, behind, data)).To(Succeed())
				Expect(against.Close(ctx)).To(Succeed())
			}),
		)

		It(
			"Should move its samples when it opened with no start",
			func(ctx SpecContext) {
				ahead, behind := open(ctx, clock, data), openAt(ctx, 0, clock, data)
				put(ctx, ahead, clock, at(10*s), data)
				Expect(db.Handoff(ctx, clock, ahead, behind)).To(Succeed())
				Expect(ahead.Close(ctx)).To(Succeed())
				put(ctx, behind, clock, at(8*s), data)
				Expect(stampsOf(ctx, clock)).To(Equal(at(10*s, 10*s+1)))
				Expect(behind.Close(ctx)).To(Succeed())
			},
		)

		It("Should move the samples of the first writer when it takes the channel back",
			func(ctx SpecContext) {
				a, b := open(ctx, clock, data), open(ctx, clock, data)
				put(ctx, a, clock, at(5*s), data)
				Expect(db.Handoff(ctx, clock, a, b)).To(Succeed())
				put(ctx, b, clock, at(10*s), data)
				Expect(movedOf(a)).To(BeEmpty())
				Expect(db.Handoff(ctx, clock, b, a)).To(Succeed())
				put(ctx, a, clock, at(6*s), data)
				Expect(stampsOf(ctx, clock)).To(Equal(at(5*s, 10*s, 10*s+1)))
				Expect(b.Close(ctx)).To(Succeed())
				Expect(a.Close(ctx)).To(Succeed())
			})

		It(
			"Should refuse the samples when it also writes a channel that the last writer "+
				"did not",
			func(ctx SpecContext) {
				ahead, behind := open(ctx, clock, data), open(ctx, clock, data, beside)
				put(ctx, ahead, clock, at(7*s, 10*s), data)
				Expect(db.Handoff(ctx, clock, ahead, behind)).To(Succeed())
				Expect(ahead.Close(ctx)).To(Succeed())
				expectRefused(ctx, behind, frame(clock, at(8*s), data, beside))
				Expect(stampsOf(ctx, clock)).To(Equal(at(7*s, 10*s)))
			},
		)

		It(
			"Should refuse the samples after a close when it also writes a channel that "+
				"the last writer did not",
			func(ctx SpecContext) {
				ahead, behind := open(ctx, clock, data), open(ctx, clock, data, beside)
				put(ctx, ahead, clock, at(7*s, 10*s), data)
				Expect(ahead.Close(ctx)).To(Succeed())
				expectRefused(ctx, behind, frame(clock, at(8*s), data, beside))
				Expect(stampsOf(ctx, clock)).To(Equal(at(7*s, 10*s)))
			},
		)

		It("Should refuse the samples of a bounded writer after the last writer closed",
			func(ctx SpecContext) {
				ahead := openAt(ctx, 0, clock, data)
				replay := openBounded(ctx, clock, data)
				put(ctx, ahead, clock, at(7*s, 10*s), data)
				Expect(ahead.Close(ctx)).To(Succeed())
				expectRefused(ctx, replay, frame(clock, at(8*s), data))
				Expect(stampsOf(ctx, clock)).To(Equal(at(7*s, 10*s)))
			})

		It("Should refuse the samples after a bounded writer closed", func(
			ctx SpecContext,
		) {
			replay := openBounded(ctx, clock, data)
			behind := openAt(ctx, 0, clock, data)
			put(ctx, replay, clock, at(7*s, 10*s), data)
			Expect(replay.Close(ctx)).To(Succeed())
			expectRefused(ctx, behind, frame(clock, at(8*s), data))
			Expect(stampsOf(ctx, clock)).To(Equal(at(7*s, 10*s)))
		})

		DescribeTable(
			"Should move samples past the last live writer when a replay closed after it",
			func(ctx SpecContext, replayed []telem.TimeStamp) {
				ahead := openAt(ctx, 0, clock, data)
				behind := openAt(ctx, 0, clock, data)
				put(ctx, ahead, clock, at(7*s, 10*s), data)
				Expect(ahead.Close(ctx)).To(Succeed())
				replay := openBounded(ctx, clock, data)
				put(ctx, replay, clock, replayed, data)
				Expect(replay.Close(ctx)).To(Succeed())
				put(ctx, behind, clock, at(8*s), data)
				want := append(at(7*s, 10*s, 10*s+1), replayed...)
				slices.Sort(want)
				Expect(stampsOf(ctx, clock)).To(Equal(want))
				Expect(behind.Close(ctx)).To(Succeed())
			},
			Entry("before the samples of that writer", at(2*s, 3*s)),
			Entry("after the samples of that writer", at(20*s, 30*s)),
		)

		DescribeTable("Should move samples past the last writer that stored some",
			func(
				ctx SpecContext,
				pass func(ctx SpecContext, ahead, silent, behind *cesium.Writer),
			) {
				ahead := openAt(ctx, 0, clock, data)
				silent := openAt(ctx, 0, clock, data)
				behind := openAt(ctx, 0, clock, data)
				put(ctx, ahead, clock, at(7*s, 10*s), data)
				pass(ctx, ahead, silent, behind)
				put(ctx, behind, clock, at(8*s), data)
				Expect(stampsOf(ctx, clock)).To(Equal(at(7*s, 10*s, 10*s+1)))
				Expect(valuesOf(ctx, data)).To(Equal([]int64{7000, 10_000, 8000}))
				Expect(behind.Close(ctx)).To(Succeed())
			},
			Entry("when the writer between them closed with no commit", func(
				ctx SpecContext,
				ahead, silent, _ *cesium.Writer,
			) {
				Expect(ahead.Close(ctx)).To(Succeed())
				mustWrite(ctx, silent, frame(clock, at(9*s), data))
				Expect(silent.Close(ctx)).To(Succeed())
			}),
			Entry("when the writer between them handed off with no commit", func(
				ctx SpecContext,
				ahead, silent, behind *cesium.Writer,
			) {
				Expect(db.Handoff(ctx, clock, ahead, silent)).To(Succeed())
				Expect(ahead.Close(ctx)).To(Succeed())
				Expect(db.Handoff(ctx, clock, silent, behind)).To(Succeed())
				Expect(silent.Close(ctx)).To(Succeed())
			}),
		)

		It(
			"Should move a sample past the stamps that a delete of the data keeps",
			func(
				ctx SpecContext,
			) {
				ahead := openAt(ctx, 0, clock, data)
				behind := openAt(ctx, 0, clock, data)
				put(ctx, ahead, clock, at(7*s, 10*s), data)
				Expect(ahead.Close(ctx)).To(Succeed())
				Expect(db.DeleteTimeRange(
					ctx,
					[]cesium.ChannelKey{data},
					[]cesium.ChannelKey{clock},
					telem.TimeRange{Start: 0, End: 11 * s},
				)).To(Succeed())
				put(ctx, behind, clock, at(8*s), data)
				Expect(stampsOf(ctx, clock)).To(Equal(at(7*s, 10*s, 10*s+1)))
				Expect(valuesOf(ctx, data)).To(Equal([]int64{8000}))
				Expect(behind.Close(ctx)).To(Succeed())
			},
		)

		It(
			"Should store a sample in a gap at its own stamp when it also writes a "+
				"channel that the last writer did not",
			func(ctx SpecContext) {
				ahead, behind := open(ctx, clock, data), open(ctx, clock, data, beside)
				put(ctx, ahead, clock, at(10*s), data)
				Expect(db.Handoff(ctx, clock, ahead, behind)).To(Succeed())
				Expect(ahead.Close(ctx)).To(Succeed())
				put(ctx, behind, clock, at(8*s), data, beside)
				Expect(movedOf(behind)).To(BeEmpty())
				Expect(stampsOf(ctx, clock)).To(Equal(at(8*s, 10*s)))
				Expect(valuesOf(ctx, data)).To(Equal([]int64{8000, 10000}))
				Expect(valuesOf(ctx, beside)).To(Equal([]int64{8000}))
				Expect(behind.Close(ctx)).To(Succeed())
			},
		)

		It(
			"Should move a sample past the latest of two writers when the last one only "+
				"carried one of its channels",
			func(ctx SpecContext) {
				first := open(ctx, clock, data, beside)
				carrier := open(ctx, clock, data)
				behind := open(ctx, clock, data, beside)
				put(ctx, first, clock, at(7*s, 9*s), data, beside)
				Expect(db.Handoff(ctx, clock, first, carrier)).To(Succeed())
				put(ctx, carrier, clock, at(10*s), data)
				Expect(db.Handoff(ctx, clock, carrier, behind)).To(Succeed())
				Expect(first.Close(ctx)).To(Succeed())
				Expect(carrier.Close(ctx)).To(Succeed())
				put(ctx, behind, clock, at(8*s), data, beside)
				Expect(stampsOf(ctx, clock)).To(Equal(at(7*s, 9*s, 10*s, 10*s+1)))
				Expect(behind.Close(ctx)).To(Succeed())
			},
		)

		It("Should refuse to open inside stored data, with no writer to take over from",
			func(ctx SpecContext) {
				w := open(ctx, clock, data)
				put(ctx, w, clock, at(8*s, 10*s), data)
				Expect(w.Close(ctx)).To(Succeed())
				Expect(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{clock, data},
					Types:    chTypes,
					Clock:    clock,
					Start:    9 * s,
				})).Error().To(MatchError(validate.ErrValidation))
			})

		It(
			"Should let the next session go on with the stretch after moved samples",
			func(
				ctx SpecContext,
			) {
				ahead, behind := open(ctx, clock, data), open(ctx, clock, data)
				put(ctx, ahead, clock, at(10*s), data)
				Expect(db.Handoff(ctx, clock, ahead, behind)).To(Succeed())
				Expect(ahead.Close(ctx)).To(Succeed())
				put(ctx, behind, clock, at(8*s, 9*s, 11*s, 12*s), data)
				Expect(behind.Close(ctx)).To(Succeed())
				next := openAt(ctx, 13*s, clock, data)
				put(ctx, next, clock, at(13*s), data)
				Expect(next.Close(ctx)).To(Succeed())
				domains := make([]uint32, 0, 3)
				for _, s := range MustSucceed(db.Read(ctx, telem.TimeRangeMax, clock)).
					Get(clock).Series {
					domains = append(domains, s.Alignment.DomainIndex())
				}
				Expect(slices.Compact(domains)).To(HaveLen(2))
			},
		)

		It("Should read the moved stamps after a reopen", func(ctx SpecContext) {
			ahead, behind := open(ctx, clock, data), open(ctx, clock, data)
			put(ctx, ahead, clock, at(10*s), data)
			Expect(db.Handoff(ctx, clock, ahead, behind)).To(Succeed())
			Expect(ahead.Close(ctx)).To(Succeed())
			put(ctx, behind, clock, at(8*s, 9*s, 11*s), data)
			Expect(behind.Close(ctx)).To(Succeed())
			closeDB(ctx)
			start(ctx)
			Expect(stampsOf(ctx, clock)).To(Equal(at(10*s, 10*s+1, 10*s+2, 11*s)))
			Expect(valuesOf(ctx, data)).To(Equal([]int64{10000, 8000, 9000, 11000}))
		})

		It("Should read the synced moved stamps after a crash", func(ctx SpecContext) {
			closeDB(ctx)
			disk := MustSucceed(fault.New(fault.Config{}))
			root = disk
			start(ctx)
			ahead, behind := open(ctx, clock, data), open(ctx, clock, data)
			put(ctx, ahead, clock, at(10*s), data)
			Expect(db.Handoff(ctx, clock, ahead, behind)).To(Succeed())
			put(ctx, behind, clock, at(8*s, 9*s), data)
			Expect(behind.Sync(ctx)).To(Succeed())
			image := MustSucceed(disk.Crash(fault.CrashConfig{}))
			Expect(ahead.Close(ctx)).To(Succeed())
			Expect(behind.Close(ctx)).To(Succeed())
			closeDB(ctx)
			root = image
			start(ctx)
			Expect(stampsOf(ctx, clock)).To(Equal(at(10*s, 10*s+1, 10*s+2)))
			Expect(valuesOf(ctx, data)).To(Equal([]int64{10000, 8000, 9000}))
		})

		Context("with a Movable", func() {
			// takeBy returns a writer that asks movable. It took the clock by give
			// from a writer that stored 7 s and 10 s.
			takeBy := func(
				ctx SpecContext,
				movable func(telem.TimeStamp) bool,
				give func(ctx SpecContext, ahead, behind *cesium.Writer),
			) *cesium.Writer {
				GinkgoHelper()
				ahead := open(ctx, clock, data)
				behind := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels:   []cesium.ChannelKey{clock, data},
					Types:      chTypes,
					Clock:      clock,
					Start:      1 * s,
					Inheriting: true,
					Movable:    movable,
				}))
				put(ctx, ahead, clock, at(7*s, 10*s), data)
				give(ctx, ahead, behind)
				Expect(ahead.Close(ctx)).To(Succeed())
				return behind
			}
			handOff := func(ctx SpecContext, ahead, behind *cesium.Writer) {
				GinkgoHelper()
				Expect(db.Handoff(ctx, clock, ahead, behind)).To(Succeed())
			}
			// closeOnly gives nothing, so the next write claims the clock after the
			// close.
			closeOnly := func(SpecContext, *cesium.Writer, *cesium.Writer) {}
			never := func(telem.TimeStamp) bool { return false }

			It("Should ask once for each handoff, with the first stamp of the writer",
				func(ctx SpecContext) {
					var asked []telem.TimeStamp
					behind := takeBy(ctx, func(first telem.TimeStamp) bool {
						asked = append(asked, first)
						return true
					}, handOff)
					put(ctx, behind, clock, at(8*s, 9*s), data)
					put(ctx, behind, clock, at(9500*ms), data)
					Expect(asked).To(Equal(at(8 * s)))
					Expect(movedOf(behind)).To(HaveLen(1))
					Expect(behind.Close(ctx)).To(Succeed())
				})

			DescribeTable(
				"Should store samples that are not movable at their own stamps in free time",
				func(
					ctx SpecContext,
					give func(ctx SpecContext, ahead, behind *cesium.Writer),
				) {
					behind := takeBy(ctx, never, give)
					put(ctx, behind, clock, at(5*s, 6*s), data)
					Expect(stampsOf(ctx, clock)).To(Equal(at(5*s, 6*s, 7*s, 10*s)))
					Expect(movedOf(behind)).To(BeEmpty())
					Expect(behind.Close(ctx)).To(Succeed())
				},
				Entry("after a handoff", handOff),
				Entry("after a close", closeOnly),
			)

			DescribeTable("Should refuse samples over stored ones that are not movable",
				func(
					ctx SpecContext,
					give func(ctx SpecContext, ahead, behind *cesium.Writer),
				) {
					behind := takeBy(ctx, never, give)
					expectRefused(ctx, behind, frame(clock, at(8*s), data))
					Expect(stampsOf(ctx, clock)).To(Equal(at(7*s, 10*s)))
				},
				Entry("after a handoff", handOff),
				Entry("after a close", closeOnly),
			)

			It(
				"Should treat samples that are not movable the same after a takeover",
				func(
					ctx SpecContext,
				) {
					ahead := openPicked(ctx, data)
					behind := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Types:      chTypes,
						Groups:     []cesium.Group{{Keys: []cesium.ChannelKey{data}}},
						Start:      1 * s,
						Inheriting: true,
						Movable:    never,
					}))
					put(ctx, ahead, ahead.Clocks()[0], at(7*s, 10*s), data)
					Expect(db.Takeover(ctx, ahead, behind, data)).To(Succeed())
					Expect(ahead.Close(ctx)).To(Succeed())
					own := behind.Clocks()[0]
					put(ctx, behind, own, at(5*s), data)
					Expect(stampsOf(ctx, own)).To(Equal(at(5 * s)))
					expectRefused(ctx, behind, frame(own, at(8*s), data))
					Expect(valuesOf(ctx, data)).To(Equal([]int64{5000, 7000, 10_000}))
				},
			)
		})

		Context("on another clock", func() {
			It(
				"Should store a sample at its own stamp after a delete of the later ones",
				func(ctx SpecContext) {
					ahead, behind := openPicked(ctx, data), openPicked(ctx, data)
					put(ctx, ahead, ahead.Clocks()[0], at(7*s, 10*s), data)
					Expect(ahead.Close(ctx)).To(Succeed())
					Expect(db.DeleteTimeRange(
						ctx,
						[]cesium.ChannelKey{data},
						nil,
						telem.TimeRange{Start: 0, End: 11 * s},
					)).To(Succeed())
					put(ctx, behind, behind.Clocks()[0], at(8*s), data)
					Expect(stampsOf(ctx, behind.Clocks()[0])).To(Equal(at(8 * s)))
					Expect(movedOf(behind)).To(BeEmpty())
					Expect(behind.Close(ctx)).To(Succeed())
				},
			)

			It(
				"Should move its samples past the last one of the channel, there and back",
				func(ctx SpecContext) {
					a, b := openPicked(ctx, data), openPicked(ctx, data)
					ca, cb := a.Clocks()[0], b.Clocks()[0]
					Expect(ca).ToNot(Equal(cb))
					put(ctx, a, ca, at(10*s), data)
					Expect(db.Takeover(ctx, a, b, data)).To(Succeed())
					put(ctx, b, cb, at(8*s), data)
					Expect(movedOf(b)).To(Equal([]cesium.MovedSamples{{
						Key:     data,
						Count:   1,
						Largest: telem.TimeSpan(2*s + 1),
					}}))
					Expect(db.Takeover(ctx, b, a, data)).To(Succeed())
					put(ctx, a, ca, at(10*s+1, 11*s), data)
					Expect(
						valuesOf(ctx, data),
					).To(Equal([]int64{10000, 8000, 10000, 11000}))
					Expect(stampsOf(ctx, ca)).To(Equal(at(10*s, 10*s+2, 11*s)))
					Expect(stampsOf(ctx, cb)).To(Equal(at(10*s + 1)))
					Expect(a.Close(ctx)).To(Succeed())
					Expect(b.Close(ctx)).To(Succeed())
				},
			)

			It(
				"Should refuse the samples when a channel of the writer did not move",
				func(
					ctx SpecContext,
				) {
					a, b := openPicked(ctx, data), openPicked(ctx, data, beside)
					put(ctx, a, a.Clocks()[0], at(7*s, 10*s), data)
					Expect(db.Takeover(ctx, a, b, data)).To(Succeed())
					expectRefused(ctx, b, frame(b.Clocks()[0], at(8*s), data, beside))
					Expect(a.Close(ctx)).To(Succeed())
				},
			)

			It(
				"Should move the samples of the channels that it takes from two clocks of "+
					"one writer",
				func(ctx SpecContext) {
					a := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Types: chTypes,
						Groups: []cesium.Group{
							{Keys: []cesium.ChannelKey{data}},
							{Keys: []cesium.ChannelKey{beside}},
						},
						Start: 1 * s,
					}))
					b := openPicked(ctx, data, beside)
					first, second := a.Clocks()[0], a.Clocks()[1]
					mustWrite(ctx, a, frame(first, at(9*s), data).
						Extend(frame(second, at(10*s), beside)))
					mustCommit(ctx, a)
					Expect(db.Takeover(ctx, a, b, data, beside)).To(Succeed())
					put(ctx, b, b.Clocks()[0], at(8*s), data, beside)
					Expect(movedOf(b)).To(HaveLen(2))
					Expect(stampsOf(ctx, b.Clocks()[0])).To(Equal(at(10*s + 1)))
					Expect(valuesOf(ctx, data)).To(Equal([]int64{9000, 8000}))
					Expect(valuesOf(ctx, beside)).To(Equal([]int64{10000, 8000}))
					Expect(a.Close(ctx)).To(Succeed())
					Expect(b.Close(ctx)).To(Succeed())
				},
			)

			It(
				"Should go on moving the samples of the channel that a writer keeps",
				func(
					ctx SpecContext,
				) {
					a := openPicked(ctx, data, beside)
					b, c := openPicked(ctx, data, beside), openPicked(ctx, data)
					put(ctx, a, a.Clocks()[0], at(10*s), data, beside)
					Expect(db.Takeover(ctx, a, b, data, beside)).To(Succeed())
					put(ctx, b, b.Clocks()[0], at(7*s), data, beside)
					Expect(db.Takeover(ctx, b, c, data)).To(Succeed())
					MustSucceed2(b.Write(
						ctx,
						frame(b.Clocks()[0], at(8*s), data, beside),
						func(k cesium.ChannelKey) bool { return k == data },
					))
					mustCommit(ctx, b)
					Expect(valuesOf(ctx, beside)).To(Equal([]int64{10000, 7000, 8000}))
					Expect(valuesOf(ctx, data)).To(Equal([]int64{10000, 7000}))
					Expect(a.Close(ctx)).To(Succeed())
					Expect(c.Close(ctx)).To(Succeed())
					Expect(b.Close(ctx)).To(Succeed())
				},
			)

			It(
				"Should go on moving the samples when a channel comes back with no new "+
					"sample",
				func(ctx SpecContext) {
					a := openPicked(ctx, data, beside)
					b, c := openPicked(ctx, data, beside), openPicked(ctx, data)
					put(ctx, a, a.Clocks()[0], at(10*s), data, beside)
					Expect(db.Takeover(ctx, a, b, data, beside)).To(Succeed())
					put(ctx, b, b.Clocks()[0], at(7*s), data, beside)
					Expect(db.Takeover(ctx, b, c, data)).To(Succeed())
					Expect(db.Takeover(ctx, c, b, data)).To(Succeed())
					put(ctx, b, b.Clocks()[0], at(8*s), data, beside)
					Expect(valuesOf(ctx, data)).To(Equal([]int64{10000, 7000, 8000}))
					Expect(valuesOf(ctx, beside)).To(Equal([]int64{10000, 7000, 8000}))
					Expect(a.Close(ctx)).To(Succeed())
					Expect(c.Close(ctx)).To(Succeed())
					Expect(b.Close(ctx)).To(Succeed())
				},
			)

			It(
				"Should move the samples past those of the writer before one that wrote "+
					"nothing",
				func(ctx SpecContext) {
					a, idle := openPicked(ctx, data), openPicked(ctx, data)
					b := openPicked(ctx, data)
					put(ctx, a, a.Clocks()[0], at(7*s, 10*s), data)
					Expect(db.Takeover(ctx, a, idle, data)).To(Succeed())
					Expect(db.Takeover(ctx, idle, b, data)).To(Succeed())
					put(ctx, b, b.Clocks()[0], at(8*s), data)
					Expect(valuesOf(ctx, data)).To(Equal([]int64{7000, 10000, 8000}))
					Expect(a.Close(ctx)).To(Succeed())
					Expect(idle.Close(ctx)).To(Succeed())
					Expect(b.Close(ctx)).To(Succeed())
				},
			)

			It(
				"Should refuse the samples when a channel comes back past the ones that "+
					"the writer still moves",
				func(ctx SpecContext) {
					a := openPicked(ctx, data, beside)
					b, c := openPicked(ctx, data, beside), openPicked(ctx, data)
					put(ctx, a, a.Clocks()[0], at(10*s), data, beside)
					Expect(db.Takeover(ctx, a, b, data, beside)).To(Succeed())
					put(ctx, b, b.Clocks()[0], at(7*s), data, beside)
					Expect(movedOf(b)).To(HaveLen(2))
					Expect(db.Takeover(ctx, b, c, data)).To(Succeed())
					put(ctx, c, c.Clocks()[0], at(20*s), data)
					Expect(db.Takeover(ctx, c, b, data)).To(Succeed())
					expectRefused(ctx, b, frame(b.Clocks()[0], at(8*s), data, beside))
					Expect(valuesOf(ctx, data)).To(Equal([]int64{10000, 7000, 20000}))
					Expect(valuesOf(ctx, beside)).To(Equal([]int64{10000, 7000}))
					Expect(a.Close(ctx)).To(Succeed())
					Expect(c.Close(ctx)).To(Succeed())
				},
			)
		})
	},
)
