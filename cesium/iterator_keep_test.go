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
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// takeBack is the debug log of a read that takes back the load of its last call, as
// the state published nothing since.
const takeBack = "a read takes back the load of its last call"

var _ = Describe("Reads on the pointer log that take back the load of their last call",
	func() {
		var (
			db          *cesium.DB
			logs        *observer.ObservedLogs
			memFS       xfs.FS
			idx, data   cesium.ChannelKey
			oIdx, other cesium.ChannelKey
			iter        *cesium.Iterator
			// fake is the clock of the DB, which only the spec moves, or nil for the
			// real one.
			fake *timetestutil.Clock
			// extra are the options of the DB past those of every spec.
			extra []cesium.Option
		)
		BeforeEach(func() {
			fake, extra = nil, nil
			DeferCleanup(func() {
				db, logs, memFS, iter, fake, extra = nil, nil, nil, nil, nil, nil
			})
		})
		// pair writes value and value+1 to key at value and value+1 seconds.
		pair := func(ctx context.Context, clock, key cesium.ChannelKey, value int64) {
			GinkgoHelper()
			start := telem.TimeStamp(value) * telem.SecondTS
			Expect(write(ctx, db, start, telem.MultiFrame(
				[]cesium.ChannelKey{clock, key},
				[]telem.Series{stamps(start, 2), telem.NewSeriesV(value, value+1)},
			), withIndex(clock, key, telem.Int64T)...)).To(Succeed())
		}
		JustBeforeEach(func(ctx SpecContext) {
			ins, observed := ObservedInstrumentation(zapcore.DebugLevel)
			logs, memFS = observed, xfs.NewMem()
			// The cap of two samples makes each pair a segment of its own.
			opts := append([]cesium.Option{
				cesium.WithInstrumentation(ins),
				cesium.WithFileSizeCap(16 * telem.Byte),
			}, extra...)
			if fake != nil {
				opts = append(opts, cesium.WithClock(fake))
			}
			db = mustOpenDBOnFS(ctx, memFS, opts...)
			if fake != nil {
				awaitSwitchArmed(fake)
			}
			idx, data = GenerateChannelKey(), GenerateChannelKey()
			oIdx, other = GenerateChannelKey(), GenerateChannelKey()
			for _, value := range []int64{10, 20, 30, 40} {
				pair(ctx, idx, data, value)
			}
			pair(ctx, oIdx, other, 10)
			iter = MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Channels:      []cesium.ChannelKey{data},
				Bounds:        telem.TimeStamp(0).Range(1000 * telem.SecondTS),
				AutoChunkSize: 2,
			}))
			DeferCleanup(func() { Expect(iter.Close()).To(Succeed()) })
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
		})
		// next reads the next chunk of data, which must hold want.
		next := func(ctx context.Context, want ...int64) {
			GinkgoHelper()
			Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
			series := iter.Value().Get(data).Series
			Expect(series).To(HaveLen(1))
			Expect(series[0]).To(MatchSeriesDataV(want...))
		}
		takes := func() int { return logs.FilterMessage(takeBack).Len() }
		// segments returns the number of segment files of data.
		segments := func() int {
			GinkgoHelper()
			n := 0
			for _, e := range MustSucceed(memFS.List(strconv.Itoa(int(data)))) {
				if strings.HasSuffix(e.Name(), ".seg") {
					n++
				}
			}
			return n
		}

		It("Should load once across calls while the state publishes nothing",
			func(ctx SpecContext) {
				next(ctx, 10, 11)
				next(ctx, 20, 21)
				next(ctx, 30, 31)
				next(ctx, 40, 41)
				Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeFalse())
				Expect(takes()).To(Equal(5))
				Expect(logs.FilterMessage(keepPlace).Len()).To(Equal(5))
				Expect(logs.FilterMessage(seekAgain).Len()).To(BeZero())
			})

		DescribeTable("Should load again at the call after a change between two calls",
			func(ctx SpecContext, change func(context.Context), last []int64) {
				next(ctx, 10, 11)
				next(ctx, 20, 21)
				Expect(takes()).To(Equal(2))
				change(ctx)
				next(ctx, 30, 31)
				Expect(takes()).To(Equal(2))
				next(ctx, last...)
				Expect(takes()).To(Equal(3))
			},
			Entry("a write to the channel of the read", func(ctx context.Context) {
				GinkgoHelper()
				pair(ctx, idx, data, 50)
			}, []int64{40, 41}),
			Entry("a write to another channel", func(ctx context.Context) {
				GinkgoHelper()
				pair(ctx, oIdx, other, 50)
			}, []int64{40, 41}),
			Entry("a delete of a time range", func(ctx context.Context) {
				GinkgoHelper()
				Expect(db.DeleteTimeRange(
					ctx,
					[]cesium.ChannelKey{data},
					nil,
					(41 * telem.SecondTS).Range(42*telem.SecondTS),
				)).To(Succeed())
			}, []int64{40}),
			Entry("a delete of another channel", func(context.Context) {
				GinkgoHelper()
				deleteKeys(db, other)
			}, []int64{40, 41}),
		)

		It(
			"Should load again at the call after a delete of its clock stamps froze the "+
				"keys of the read during a call",
			func(ctx SpecContext) {
				next(ctx, 10, 11)
				Expect(takes()).To(Equal(1))
				var out []int64
				deleted := false
				Expect(
					iter.NextChunks(ctx, cesium.AutoSpan, func(fr cesium.Frame) error {
						for _, s := range fr.Get(data).Series {
							out = append(out, s.Unmarshal[int64]()...)
						}
						if !deleted {
							deleted = true
							Expect(db.DeleteTimeRange(
								ctx,
								[]cesium.ChannelKey{idx, data},
								nil,
								(41 * telem.SecondTS).Range(42*telem.SecondTS),
							)).To(Succeed())
						}
						return nil
					}),
				).To(BeTrue())
				Expect(out).To(HaveExactElements(int64(20), int64(21)))
				Expect(takes()).To(Equal(2))
				next(ctx, 30, 31)
				Expect(takes()).To(Equal(2))
				next(ctx, 40)
				Expect(takes()).To(Equal(3))
			},
		)

		It("Should read on after a chunked read whose caller failed", func(
			ctx SpecContext,
		) {
			next(ctx, 10, 11)
			errCaller := errors.New("the caller failed")
			Expect(iter.NextChunks(ctx, cesium.AutoSpan, func(cesium.Frame) error {
				return errCaller
			})).Error().To(MatchError(errCaller))
			Expect(iter.Error()).To(Succeed())
			next(ctx, 30, 31)
		})

		It("Should fail the call after a delete of the channel of the read",
			func(ctx SpecContext) {
				next(ctx, 10, 11)
				deleteKeys(db, data)
				Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeFalse())
				Expect(iter.Error()).To(MatchError(cesium.ErrChannelNotFound))
				Expect(iter.Close()).To(MatchError(cesium.ErrChannelNotFound))
				Expect(takes()).To(Equal(1))
			})

		Context("On a clock that the spec moves", func() {
			BeforeEach(func() {
				fake = timetestutil.NewClock(time.Unix(1, 0))
				extra = []cesium.Option{cesium.WithPartSize(telem.Byte)}
			})

			It("Should load again at the call after a switch moves the records of "+
				"the read to a part", func(ctx SpecContext) {
				next(ctx, 10, 11)
				// A sample far past the bounds of the read seals the segments of the
				// read, so the switch writes their records to a part.
				pair(ctx, idx, data, 1<<22)
				next(ctx, 20, 21)
				base := takes()
				switchHead(fake, logs)
				next(ctx, 30, 31)
				Expect(takes()).To(Equal(base))
				next(ctx, 40, 41)
				Expect(takes()).To(Equal(base + 1))
			})
		})

		It("Should let a delete between two calls unlink the segments of the read, "+
			"and keep no count after Close", func(ctx SpecContext) {
			next(ctx, 10, 11)
			next(ctx, 20, 21)
			Expect(takes()).To(Equal(2))
			Expect(segments()).To(Equal(4))
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{data},
				nil,
				telem.TimeStamp(0).Range(25*telem.SecondTS),
			)).To(Succeed())
			Eventually(segments).WithTimeout(10 * time.Second).Should(Equal(2))
			next(ctx, 30, 31)
			next(ctx, 40, 41)
			Expect(takes()).To(Equal(3))
			Expect(iter.Close()).To(Succeed())
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{data},
				nil,
				telem.TimeStamp(0).Range(50*telem.SecondTS),
			)).To(Succeed())
			Eventually(segments).WithTimeout(10 * time.Second).Should(BeZero())
		})

		It("Should read each sample in order while a writer publishes and deletes "+
			"between the calls of the read", func(ctx SpecContext) {
			const writes = 60
			done := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(done)
				for i := range int64(writes) {
					value := 100 + 10*i
					pair(ctx, idx, data, value)
					if i%4 == 3 {
						Expect(db.DeleteTimeRange(
							ctx,
							[]cesium.ChannelKey{data},
							nil,
							telem.TimeStamp(0).Range(telem.TimeStamp(value-20)*
								telem.SecondTS),
						)).To(Succeed())
					}
					if i%8 == 7 {
						pair(ctx, oIdx, other, value)
					}
				}
			}()
			passes := 0
			for writing := true; writing; passes++ {
				select {
				case <-done:
					writing = false
				default:
				}
				// The newest pair stays, and the first pairs stay until the first
				// delete, so each pass finds data.
				Expect(iter.SeekFirst(ctx)).To(BeTrue())
				last := int64(-1)
				for iter.Next(ctx, cesium.AutoSpan) {
					for _, s := range iter.Value().Get(data).Series {
						for _, value := range s.Unmarshal[int64]() {
							Expect(value).To(BeNumerically(">", last))
							last = value
						}
					}
				}
				Expect(iter.Error()).To(Succeed())
			}
			Eventually(done).Should(BeClosed())
			Expect(passes).To(BeNumerically(">", 1))
			Expect(takes()).To(BeNumerically(">", 0))
		})
	},
)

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
