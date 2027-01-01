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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/rewrite"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// These are the debug logs of a parked read at its next call.
const (
	// takeBack says that the read takes back the load of its last call, as the state
	// published nothing since.
	takeBack = "a read takes back the load of its last call"
	// keepPlace says that the read gets the place of a key back, as the key loads the
	// same Channel as at its last call.
	keepPlace = "a read keeps the place of a key from its last call"
	// seekAgain says that the read finds the place of a key again by stamp, as the key
	// changed since its last call.
	seekAgain = "a read seeks a key again, as the key changed since its last call"
)

// counting returns the int64 values from first, n of them.
func counting(first int64, n int) []int64 {
	out := make([]int64, n)
	for i := range out {
		out[i] = first + int64(i)
	}
	return out
}

var _ = Describe("Reads on the pointer log between their calls", func() {
	const idx, data, oIdx, other cesium.ChannelKey = 1, 2, 3, 4
	var (
		db    *cesium.DB
		logs  *observer.ObservedLogs
		memFS xfs.FS
		iter  *cesium.Iterator
		// fake is the clock of the DB, which only the spec moves, or nil for the real
		// one.
		fake *timetestutil.Clock
	)
	BeforeEach(func() {
		DeferCleanup(func() { db, logs, memFS, iter, fake = nil, nil, nil, nil, nil })
	})
	// put writes n samples to key with one writer, whose values from first are also
	// their stamps in seconds.
	put := func(
		ctx context.Context, clock, key cesium.ChannelKey, first int64, n int,
	) {
		GinkgoHelper()
		values := counting(first, n)
		stamps := make([]telem.TimeStamp, n)
		for i, value := range values {
			stamps[i] = telem.TimeStamp(value) * telem.SecondTS
		}
		Expect(write(ctx, db, stamps[0], telem.MultiFrame(
			[]cesium.ChannelKey{clock, key},
			[]telem.Series{telem.NewSeries(stamps), telem.NewSeries(values)},
		), withIndex(clock, key, telem.Int64T)...)).To(Succeed())
	}
	// remove deletes the samples [from, to) of keys, in seconds.
	remove := func(ctx context.Context, from, to int64, keys ...cesium.ChannelKey) {
		GinkgoHelper()
		tr := (telem.TimeStamp(from) * telem.SecondTS).
			Range(telem.TimeStamp(to) * telem.SecondTS)
		Expect(db.DeleteTimeRange(ctx, keys, nil, tr)).To(Succeed())
	}
	// open writes the samples from 10 on to data, each perSegment of them to a segment
	// of its own, and one sample to other. Then it opens a read of data at the first
	// sample, with five samples a call.
	open := func(ctx context.Context, samples, perSegment int) {
		GinkgoHelper()
		ins, observed := ObservedInstrumentation(zapcore.DebugLevel)
		logs, memFS = observed, xfs.NewMem()
		opts := []cesium.Option{cesium.WithInstrumentation(ins)}
		if perSegment < samples {
			opts = append(opts, cesium.WithFileSizeCap(
				telem.Size(perSegment)*telem.Size(telem.Bit64),
			))
		}
		if fake != nil {
			opts = append(
				opts,
				cesium.WithClock(fake),
				cesium.WithPartSize(telem.Byte),
				cesium.WithGCConfig(rewrite.GCConfig{Rate: 1 << 20, Threshold: 0.01}),
			)
		}
		db = mustOpenDBOnFS(ctx, memFS, opts...)
		if fake != nil {
			awaitSwitchArmed(fake)
		}
		for i := 0; i < samples; i += perSegment {
			put(ctx, idx, data, int64(10+i), perSegment)
		}
		put(ctx, oIdx, other, 10, 1)
		Expect(segments(memFS, data)).To(HaveLen(samples / perSegment))
		iter = MustOpen(db.OpenIterator(cesium.IteratorConfig{
			Channels:      []cesium.ChannelKey{data},
			Bounds:        telem.TimeStamp(0).Range(1000 * telem.SecondTS),
			AutoChunkSize: 5,
		}))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
	}
	// next reads the next chunk of data, which must hold the n values from first.
	next := func(ctx context.Context, first int64, n int) {
		GinkgoHelper()
		Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
		series := iter.Value().Get(data).Series
		Expect(series).To(HaveLen(1))
		Expect(series[0]).To(MatchSeriesDataV(counting(first, n)...))
	}
	takes := func() int { return logs.FilterMessage(takeBack).Len() }
	keeps := func() int { return logs.FilterMessage(keepPlace).Len() }
	seeks := func() int { return logs.FilterMessage(seekAgain).Len() }

	DescribeTable(
		"Should load once and keep its place while the state publishes nothing",
		func(ctx SpecContext, perSegment int) {
			open(ctx, 20, perSegment)
			for first := int64(10); first < 30; first += 5 {
				next(ctx, first, 5)
			}
			Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeFalse())
			Expect(takes()).To(Equal(5))
			Expect(keeps()).To(Equal(5))
			Expect(seeks()).To(BeZero())
		},
		Entry("inside a segment", 20),
		Entry("at the end of a segment", 5),
	)

	DescribeTable(
		"Should load again at the call after a change, and seek only when its "+
			"channel changed",
		func(ctx SpecContext, change func(context.Context), wantSeeks, last int) {
			open(ctx, 20, 20)
			next(ctx, 10, 5)
			next(ctx, 15, 5)
			Expect(takes()).To(Equal(2))
			Expect(keeps()).To(Equal(2))
			change(ctx)
			next(ctx, 20, 5)
			Expect(takes()).To(Equal(2))
			Expect(seeks()).To(Equal(wantSeeks))
			Expect(keeps()).To(Equal(3 - wantSeeks))
			next(ctx, 25, last)
			Expect(takes()).To(Equal(3))
			Expect(seeks()).To(Equal(wantSeeks))
			Expect(keeps()).To(Equal(4 - wantSeeks))
		},
		Entry("a write to the channel of the read", func(ctx context.Context) {
			GinkgoHelper()
			put(ctx, idx, data, 50, 1)
		}, 1, 5),
		Entry("a write to another channel", func(ctx context.Context) {
			GinkgoHelper()
			put(ctx, oIdx, other, 50, 1)
		}, 0, 5),
		Entry("a delete of a time range", func(ctx context.Context) {
			GinkgoHelper()
			remove(ctx, 27, 30, data)
		}, 1, 2),
		Entry("a delete of another channel", func(context.Context) {
			GinkgoHelper()
			deleteKeys(db, other)
		}, 0, 5),
	)

	It(
		"Should load again at the call after a delete of its clock stamps froze the keys "+
			"of the read during a call",
		func(ctx SpecContext) {
			open(ctx, 20, 5)
			next(ctx, 10, 5)
			Expect(takes()).To(Equal(1))
			var out []int64
			Expect(iter.NextChunks(ctx, cesium.AutoSpan, func(fr cesium.Frame) error {
				if len(out) == 0 {
					remove(ctx, 29, 30, idx, data)
				}
				out = append(out, int64s(fr, data)...)
				return nil
			})).To(BeTrue())
			Expect(out).To(Equal(counting(15, 5)))
			Expect(takes()).To(Equal(2))
			next(ctx, 20, 5)
			Expect(takes()).To(Equal(2))
			next(ctx, 25, 4)
			Expect(takes()).To(Equal(3))
		},
	)

	It(
		"Should read on after a chunked read whose caller failed",
		func(ctx SpecContext) {
			open(ctx, 20, 5)
			next(ctx, 10, 5)
			errCaller := errors.New("the caller failed")
			Expect(iter.NextChunks(ctx, cesium.AutoSpan, func(cesium.Frame) error {
				return errCaller
			})).Error().To(MatchError(errCaller))
			Expect(iter.Error()).To(Succeed())
			next(ctx, 20, 5)
		},
	)

	It("Should fail the call after a delete of the channel of the read",
		func(ctx SpecContext) {
			open(ctx, 20, 5)
			next(ctx, 10, 5)
			deleteKeys(db, data)
			Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeFalse())
			Expect(iter.Error()).To(MatchError(cesium.ErrChannelNotFound))
			// SetBounds clears the error of a failed call, but not this one.
			iter.SetBounds(telem.TimeRangeMax)
			Expect(iter.Error()).To(MatchError(cesium.ErrChannelNotFound))
			Expect(iter.Close()).To(MatchError(cesium.ErrChannelNotFound))
			Expect(takes()).To(Equal(1))
		})

	Context("On a clock that the spec moves", func() {
		// far is a stamp in seconds far past the bounds of the read. A sample there
		// starts a segment, and seals the one that holds the samples of the read.
		const far = 1 << 22
		BeforeEach(func() { fake = timetestutil.NewClock(time.Unix(1, 0)) })

		It(
			"Should load and seek again at the call after a switch moves the records of "+
				"the read to a part",
			func(ctx SpecContext) {
				open(ctx, 20, 20)
				next(ctx, 10, 5)
				put(ctx, idx, data, far, 1)
				next(ctx, 15, 5)
				taken, kept, sought := takes(), keeps(), seeks()
				switchHead(fake, logs)
				next(ctx, 20, 5)
				Expect(takes()).To(Equal(taken))
				Expect(seeks()).To(Equal(sought + 1))
				next(ctx, 25, 5)
				Expect(takes()).To(Equal(taken + 1))
				Expect(seeks()).To(Equal(sought + 1))
				Expect(keeps()).To(Equal(kept + 1))
			},
		)

		It("Should seek again at the call after a compaction of its channel",
			func(ctx SpecContext) {
				// A rewrite frees whole blocks, so the segment holds three blocks of
				// samples and the delete frees more than one.
				const n = 3 * samplesPerBlock
				open(ctx, n, n)
				put(ctx, idx, data, far, 1)
				next(ctx, 10, 5)
				sought, before := seeks(), segments(memFS, data)
				remove(ctx, 30, 9030, data)
				next(ctx, 15, 5)
				Expect(seeks()).To(Equal(sought + 1))
				Eventually(func() []string {
					if fake.Pending() > 1 {
						fake.Advance(time.Second)
					}
					return segments(memFS, data)
				}).ShouldNot(ContainElements(before))
				next(ctx, 20, 5)
				Expect(seeks()).To(Equal(sought + 2))
				kept := keeps()
				next(ctx, 25, 5)
				Expect(seeks()).To(Equal(sought + 2))
				Expect(keeps()).To(Equal(kept + 1))
			})
	})

	It(
		"Should let a delete between two calls unlink the segments of the read, and keep "+
			"no count after Close",
		func(ctx SpecContext) {
			open(ctx, 20, 5)
			next(ctx, 10, 5)
			next(ctx, 15, 5)
			left := func() []string { return segments(memFS, data) }
			remove(ctx, 0, 20, data)
			Eventually(left).WithTimeout(10 * time.Second).Should(HaveLen(2))
			next(ctx, 20, 5)
			next(ctx, 25, 5)
			Expect(takes()).To(Equal(3))
			Expect(iter.Close()).To(Succeed())
			remove(ctx, 0, 50, data)
			Eventually(left).WithTimeout(10 * time.Second).Should(BeEmpty())
		},
	)

	It("Should read each sample in order while a writer publishes and deletes between "+
		"the calls of the read", func(ctx SpecContext) {
		open(ctx, 20, 5)
		done := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(done)
			for i := range int64(60) {
				value := 100 + 10*i
				put(ctx, idx, data, value, 5)
				if i%4 == 3 {
					remove(ctx, 0, value-20, data)
				}
				if i%8 == 7 {
					put(ctx, oIdx, other, value, 1)
				}
			}
		}()
		passes := 0
		var read []int64
		for writing := true; writing; passes++ {
			select {
			case <-done:
				writing = false
			default:
			}
			// The newest five samples stay, and the first ones stay until the first
			// delete, so each pass finds data.
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			read = read[:0]
			for iter.Next(ctx, cesium.AutoSpan) {
				values := int64s(iter.Value(), data)
				// The writer commits and deletes whole groups of five samples.
				Expect(values).To(Equal(counting(values[0], 5)))
				if len(read) > 0 {
					Expect(values[0]).To(BeNumerically(">", read[len(read)-1]))
				}
				read = append(read, values...)
			}
			Expect(iter.Error()).To(Succeed())
		}
		// The last pass starts after the last delete, which leaves three groups.
		Expect(read).To(Equal(slices.Concat(
			counting(670, 5), counting(680, 5), counting(690, 5),
		)))
		Expect(passes).To(BeNumerically(">", 1))
		Expect(takes()).To(BeNumerically(">", 0))
	})
})

var _ = Describe("Reads over a part that fails a call", func() {
	It("Should load again at the call after a part read failed, and read the part "+
		"once it reads", func(ctx SpecContext) {
		r := createPartRoot(ctx)
		r.fail(".part")
		iter := MustSucceed(r.db.OpenIterator(cesium.IteratorConfig{
			Channels: []cesium.ChannelKey{2},
			Bounds:   telem.TimeRangeMax,
		}))
		Expect(iter.SeekFirst(ctx)).To(BeFalse())
		Expect(iter.Error()).To(MatchError(cesium.ErrPartReadFailed))
		r.fail("")
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
		Expect(iter.Value().Get(2).Series).To(HaveLen(1))
		Expect(iter.Value().Get(2).Series[0]).To(MatchSeriesDataV[int64](10, 11, 12))
		Expect(iter.Close()).To(Succeed())
	})
})
