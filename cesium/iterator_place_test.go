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
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// seekAgain is the debug log of a parked read that finds the place of a key again by
// stamp, as the key changed since its last call.
const seekAgain = "a read seeks a key again, as the key changed since its last call"

// keepPlace is the debug log of a parked read that gets the place of a key back, as the
// key loads the same Channel as at its last call.
const keepPlace = "a read keeps the place of a key from its last call"

// headTaken is the debug log of the engine as the state takes the parts of a head. The
// publish count has moved by then, so the next call of a parked read loads again.
const headTaken = "the state takes the parts of a head"

// switchHead moves fake past the switch interval of the DB that logs to logs, and waits
// until the state takes the parts of the next head. The file of the head reads whole
// before the state takes its parts, so a wait on the file ends too early.
func switchHead(fake *timetestutil.Clock, logs *observer.ObservedLogs) {
	GinkgoHelper()
	taken := func() int { return logs.FilterMessage(headTaken).Len() }
	before := taken()
	fake.Advance(25 * time.Hour)
	Eventually(taken).Should(BeNumerically(">", before))
}

// stamps returns n stamps one second apart from start.
func stamps(start telem.TimeStamp, n int) telem.Series {
	out := make([]telem.TimeStamp, n)
	for i := range out {
		out[i] = start + telem.TimeStamp(i)*telem.SecondTS
	}
	return telem.NewSeries(out)
}

// counting returns the int64 values from first, n of them.
func counting(first int64, n int) []int64 {
	out := make([]int64, n)
	for i := range out {
		out[i] = first + int64(i)
	}
	return out
}

var _ = Describe(
	"Reads on the pointer log that keep their place between calls",
	func() {
		var (
			db          *cesium.DB
			logs        *observer.ObservedLogs
			idx, data   cesium.ChannelKey
			other, oIdx cesium.ChannelKey
			iter        *cesium.Iterator
			memFS       xfs.FS
			// fake is the clock of the DB, which only the spec moves, or nil for
			// the real one.
			fake *timetestutil.Clock
			// extra are the options of the DB past those of every spec.
			extra []cesium.Option
		)
		BeforeEach(func() {
			fake, extra = nil, nil
			DeferCleanup(
				func() { db, logs, iter, memFS, fake, extra = nil, nil, nil, nil, nil, nil },
			)
		})
		JustBeforeEach(func(ctx SpecContext) {
			ins, observed := ObservedInstrumentation(zapcore.DebugLevel)
			logs, memFS = observed, xfs.NewMem()
			opts := append([]cesium.Option{
				cesium.WithPointerLog(),
				cesium.WithInstrumentation(ins),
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
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
				cesium.Channel{Key: oIdx, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: other, Index: oIdx, DataType: telem.Int64T},
			)).To(Succeed())
			Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
				[]cesium.ChannelKey{idx, data},
				[]telem.Series{
					stamps(10*telem.SecondTS, 20),
					telem.NewSeries(counting(0, 20)),
				},
			))).To(Succeed())
			iter = MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Channels:      []cesium.ChannelKey{data},
				Bounds:        telem.TimeStamp(0).Range(1000 * telem.SecondTS),
				AutoChunkSize: 5,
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
		seeks := func() int { return logs.FilterMessage(seekAgain).Len() }
		keeps := func() int { return logs.FilterMessage(keepPlace).Len() }

		It("Should keep the place of a read across calls while no write lands", func(
			ctx SpecContext,
		) {
			next(ctx, counting(0, 5)...)
			next(ctx, counting(5, 5)...)
			next(ctx, counting(10, 5)...)
			next(ctx, counting(15, 5)...)
			Expect(seeks()).To(BeZero())
			Expect(keeps()).To(Equal(4))
		})

		It("Should keep the place of a read across calls while a writer commits to "+
			"another channel", func(ctx SpecContext) {
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{oIdx, other},
				Clock:    oIdx,
				Start:    10 * telem.SecondTS,
			}))
			commit := func(i int) {
				GinkgoHelper()
				start := telem.TimeStamp(10+i) * telem.SecondTS
				MustSucceed2(w.Write(ctx, telem.MultiFrame(
					[]cesium.ChannelKey{oIdx, other},
					[]telem.Series{stamps(start, 1), telem.NewSeriesV(int64(i))},
				), nil))
				MustSucceed2(w.Commit(ctx, nil))
			}
			for i := range 4 {
				commit(i)
				next(ctx, counting(int64(5*i), 5)...)
			}
			Expect(w.Close(ctx)).To(Succeed())
			Expect(seeks()).To(BeZero())
			Expect(keeps()).To(Equal(4))
		})

		DescribeTable(
			"Should seek a read again at the call after a change to its channel",
			func(
				ctx SpecContext,
				change func(ctx context.Context),
				last []int64,
			) {
				next(ctx, counting(0, 5)...)
				next(ctx, counting(5, 5)...)
				Expect(seeks()).To(BeZero())
				Expect(keeps()).To(Equal(2))
				change(ctx)
				next(ctx, counting(10, 5)...)
				Expect(seeks()).To(Equal(1))
				Expect(keeps()).To(Equal(2))
				next(ctx, last...)
				Expect(seeks()).To(Equal(1))
				Expect(keeps()).To(Equal(3))
			},
			Entry("a commit", func(ctx context.Context) {
				GinkgoHelper()
				Expect(write(ctx, db, 100*telem.SecondTS, telem.MultiFrame(
					[]cesium.ChannelKey{idx, data},
					[]telem.Series{
						stamps(100*telem.SecondTS, 1),
						telem.NewSeriesV[int64](99),
					},
				))).To(Succeed())
			}, counting(15, 5)),
			Entry("a delete of a time range", func(ctx context.Context) {
				GinkgoHelper()
				Expect(db.DeleteTimeRange(
					ctx,
					[]cesium.ChannelKey{data},
					nil,
					(27 * telem.SecondTS).Range(30*telem.SecondTS),
				)).To(Succeed())
			}, counting(15, 2)),
		)

		Context("On a clock that the spec moves", func() {
			BeforeEach(func() {
				fake = timetestutil.NewClock(time.Unix(1, 0))
				extra = []cesium.Option{
					cesium.WithPartSize(telem.Byte),
					cesium.WithGCConfig(
						cesium.GCConfig{Rate: 1 << 20, Threshold: 0.01},
					),
				}
			})
			// seal writes a sample far past the bounds of the read, which starts
			// a segment and seals the one that holds the samples of the read.
			seal := func(ctx context.Context) {
				GinkgoHelper()
				start := 1 << 22 * telem.SecondTS
				Expect(write(ctx, db, start, telem.MultiFrame(
					[]cesium.ChannelKey{idx, data},
					[]telem.Series{stamps(start, 1), telem.NewSeriesV[int64](-1)},
				))).To(Succeed())
			}
			It("Should seek a read again at the call after a checkpoint of its channel",
				func(ctx SpecContext) {
					next(ctx, counting(0, 5)...)
					seal(ctx)
					next(ctx, counting(5, 5)...)
					base, kept := seeks(), keeps()
					// The switch writes the sealed record of the segment to a part.
					switchHead(fake, logs)
					next(ctx, counting(10, 5)...)
					Expect(seeks()).To(Equal(base + 1))
					next(ctx, counting(15, 5)...)
					Expect(seeks()).To(Equal(base + 1))
					Expect(keeps()).To(Equal(kept + 1))
				})

			It("Should seek a read again at the call after a compaction of its channel",
				func(ctx SpecContext) {
					// A rewrite frees whole blocks, so the segment holds three
					// blocks of samples and the delete frees more than one.
					const n = 3 << 13
					bigIdx, big := GenerateChannelKey(), GenerateChannelKey()
					Expect(db.CreateChannel(
						ctx,
						cesium.Channel{
							Key:      bigIdx,
							IsIndex:  true,
							DataType: telem.TimestampT,
						},
						cesium.Channel{Key: big, Index: bigIdx, DataType: telem.Int64T},
					)).To(Succeed())
					keys := []cesium.ChannelKey{bigIdx, big}
					Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
						keys,
						[]telem.Series{
							stamps(10*telem.SecondTS, n),
							telem.NewSeries(counting(0, n)),
						},
					))).To(Succeed())
					far := 1 << 22 * telem.SecondTS
					Expect(write(ctx, db, far, telem.MultiFrame(
						keys,
						[]telem.Series{stamps(far, 1), telem.NewSeriesV[int64](-1)},
					))).To(Succeed())
					segments := func() []string {
						GinkgoHelper()
						var out []string
						dir := strconv.FormatUint(uint64(big), 10)
						for _, e := range MustSucceed(memFS.List(dir)) {
							if strings.HasSuffix(e.Name(), ".seg") {
								out = append(out, e.Name())
							}
						}
						return out
					}
					it := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
						Channels:      []cesium.ChannelKey{big},
						Bounds:        telem.TimeStamp(0).Range(1000 * telem.SecondTS),
						AutoChunkSize: 5,
					}))
					DeferCleanup(func() { Expect(it.Close()).To(Succeed()) })
					read := func(want ...int64) {
						GinkgoHelper()
						Expect(it.Next(ctx, cesium.AutoSpan)).To(BeTrue())
						series := it.Value().Get(big).Series
						Expect(series).To(HaveLen(1))
						Expect(series[0]).To(MatchSeriesDataV(want...))
					}
					Expect(it.SeekFirst(ctx)).To(BeTrue())
					read(counting(0, 5)...)
					base, before := seeks(), segments()
					Expect(db.DeleteTimeRange(
						ctx,
						[]cesium.ChannelKey{big},
						nil,
						(30 * telem.SecondTS).Range(9030*telem.SecondTS),
					)).To(Succeed())
					read(counting(5, 5)...)
					Expect(seeks()).To(Equal(base + 1))
					Eventually(func() []string {
						if fake.Pending() > 1 {
							fake.Advance(time.Second)
						}
						return segments()
					}).ShouldNot(ContainElements(before))
					read(counting(10, 5)...)
					Expect(seeks()).To(Equal(base + 2))
					kept := keeps()
					read(counting(15, 5)...)
					Expect(seeks()).To(Equal(base + 2))
					Expect(keeps()).To(Equal(kept + 1))
				})
		})
	},
)
