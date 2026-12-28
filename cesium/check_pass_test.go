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
	"strings"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/rewrite"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap/zapcore"
)

// oldDataBytes returns the bytes of the old data files of keys on fs.
func oldDataBytes(fs xfs.FS, keys ...cesium.ChannelKey) int64 {
	GinkgoHelper()
	var n int64
	for _, key := range keys {
		for _, info := range MustSucceed(fs.List(channelKeyToPath(key))) {
			name := info.Name()
			if strings.HasSuffix(name, ".domain") && name != "index.domain" &&
				name != "counter.domain" {
				n += info.Size()
			}
		}
	}
	return n
}

var _ = Describe("Check pass on the pointer log", func() {
	var (
		disk *fault.FS
		old  passSamples
	)
	BeforeEach(func() {
		disk = MustSucceed(fault.New(fault.Config{}))
		old = writePassRoot(disk)
		disk.Writeback()
	})

	It("Should give each converted segment its check file and its checks, and read "+
		"each sample as before", func(ctx SpecContext) {
		segs := segmentCounts(disk, passKeys...)
		Expect(segs[passIdx]).To(BeNumerically(">", 2))
		// The orphan pass of the second open keeps the check file of a checked segment
		// only, and its reads check each block against it.
		for _, opts := range [][]cesium.Option{nil, {cesium.WithReadsChecked()}} {
			p := openPass(ctx, disk, nil, opts...)
			p.rounds(1)
			Expect(checkFiles(disk, passKeys...)).To(Equal(segs))
			Expect(dataOf(ctx, p.DB, passKeys)).To(Equal(old.without()))
			Expect(p.cuts()).To(BeEmpty())
			p.close()
		}
		ptr := indexPointers(disk, passI32)[0]
		zero(disk, oldFileName(passI32, ptr), ptr.offset, 1)
		p := openPass(ctx, disk, nil, cesium.WithReadsChecked())
		Expect(dataOf(ctx, p.DB, passKeys)).Error().To(MatchError(place.ErrCorrupt))
	})

	DescribeTable("Should check each block of which two of three reads agree", func(
		ctx SpecContext,
		masks ...byte,
	) {
		on := fstestutil.Intercept(disk)
		p := openPass(ctx, on, func() { flipReads(on, oldReads, masks...) })
		p.rounds(1)
		p.close()
		Expect(p.cuts()).To(BeEmpty())
		Expect(
			checkFiles(disk, passKeys...),
		).To(Equal(segmentCounts(disk, passKeys...)))
		p = openPass(ctx, disk, nil, cesium.WithReadsChecked())
		Expect(dataOf(ctx, p.DB, passKeys)).To(Equal(old.without()))
	},
		Entry("when the first read is wrong", byte(0xFF)),
		Entry("when the second read is wrong", byte(0), byte(0xFF)),
	)

	It("Should read a check file again when its first read is wrong, and refuse a "+
		"read of its segment when both are", func(ctx SpecContext) {
		p := openPass(ctx, disk, nil)
		p.rounds(1)
		p.close()
		on := fstestutil.Intercept(disk)
		checkReads := at(".chk", fstestutil.OpRead)
		flip := flipReads(on, checkReads, 0xFF)
		p = openPass(ctx, on, nil, cesium.WithReadsChecked())
		Expect(dataOf(ctx, p.DB, passKeys)).To(Equal(old.without()))
		p.close()
		flip.Stop()
		flipReads(on, checkReads, 1, 2)
		p = openPass(ctx, on, nil, cesium.WithReadsChecked())
		// The read of a data key reads the stamps of its clock too, so the error names
		// the key of the segment.
		Expect(dataOf(ctx, p.DB, []cesium.ChannelKey{passI32})).Error().To(SatisfyAll(
			MatchError(place.ErrCorrupt),
			MatchError(ContainSubstring("key 1: check file of segment ")),
			MatchError(ContainSubstring(" fails its checksum")),
		))
	})

	It("Should remove the check file of a checked segment that a delete buries", func(
		ctx SpecContext,
	) {
		p := openPass(ctx, disk, nil)
		p.rounds(1)
		Expect(
			checkFiles(disk, passKeys...),
		).To(Equal(segmentCounts(disk, passKeys...)))
		Expect(p.DeleteTimeRange(ctx, passKeys, nil, telem.TimeRangeMax)).To(Succeed())
		Eventually(checkFiles).WithArguments(disk, passIdx, passI32, passStr).
			Should(HaveEach(0))
	})

	It("Should leave a segment unchecked when no two reads of a block agree, and log "+
		"it once, newest segment first", func(ctx SpecContext) {
		var (
			on   = fstestutil.Intercept(disk)
			errs errorLog
			flip *fstestutil.Rule
		)
		p := openPass(
			ctx,
			on,
			func() { flip = flipReads(on, oldReads, 1, 2, 3) },
			errs.handler(),
		)
		p.rounds(1)
		total := lo.Sum(lo.Values(segmentCounts(disk, passKeys...)))
		Expect(errs.sent()).To(HaveLen(total))
		Expect(errs.sent()).To(HaveEach(MatchError(place.ErrCorrupt)))
		failed := p.logs.FilterMessage(failedRead).All()
		Expect(failed).To(HaveLen(total))
		// The conversion numbers the segments of a key from its oldest to its newest.
		last := make(map[any]any)
		for _, entry := range failed {
			fields := entry.ContextMap()
			if id, ok := last[fields["key"]]; ok {
				Expect(fields["segment"]).To(BeNumerically("<", id))
			}
			last[fields["key"]] = fields["segment"]
		}
		Expect(checkFiles(disk, passKeys...)).To(HaveEach(0))
		flip.Stop()
		Expect(dataOf(ctx, p.DB, passKeys)).To(Equal(old.without()))
	})

	It(
		"Should cut the index after a reopen when an earlier open checked the timed "+
			"key only",
		func(ctx SpecContext) {
			r := fallenRoot{index: 1, data: 2, stamps: []int64{1, 3, 2, 4}, first: 3}
			on := fstestutil.Intercept(xfs.NewMem())
			r.write(on)
			var flip *fstestutil.Rule
			p := openPass(ctx, on, func() {
				flip = flipReads(on, readsOf("1/1.domain"), 1, 2, 3)
			})
			p.rounds(1)
			Expect(counted(p.logs, failedRead)()).To(Equal(1))
			Expect(p.cuts()).To(BeEmpty())
			Expect(checkFiles(on, r.index, r.data)).
				To(Equal(map[cesium.ChannelKey]int{r.index: 0, r.data: 1}))
			p.close()
			flip.Stop()
			p = openPass(ctx, on, nil)
			p.rounds(1)
			Expect(p.cuts()).To(HaveLen(1))
			r.expectSeconds(ctx, p.DB, map[int64]int32{1: 1, 3: 2, 4: 4})
			Expect(checkFiles(on, r.index, r.data)).To(HaveEach(1))
		},
	)

	It("Should drop the check of a segment that a delete buries during its pass", func(
		ctx SpecContext,
	) {
		p := holdPass(ctx, disk)
		Expect(p.DeleteTimeRange(ctx, passKeys, nil, telem.TimeRangeMax)).To(Succeed())
		p.release()
		p.rounds(1)
		Expect(counted(p.logs, staleCheck)()).To(Equal(1))
		Expect(checkFiles(disk, passKeys...)).To(HaveEach(0))
		Expect(p.logs.FilterLevelExact(zapcore.ErrorLevel).Len()).To(BeZero())
		Expect(dataOf(ctx, p.DB, passKeys)).To(HaveEach(BeEmpty()))
	})

	DescribeTable("Should drop the check of a segment whose key a Drop takes during "+
		"its pass, and remove the directory with no error", func(
		ctx SpecContext,
		call fstestutil.Match,
	) {
		var (
			on   = fstestutil.Intercept(disk)
			errs errorLog
			gate *fstestutil.Gate
		)
		p := openPass(ctx, on, func() { gate = on.Hold(nth(1, call)) }, errs.handler())
		Eventually(gate.Held).Should(BeClosed())
		// Delete returns once its intent is durable, so the Check of the pass refuses
		// the key. A pass that goes on first checks the segment with no error, and the
		// Drop comes after it.
		Expect(p.Delete(passKeys)).To(Succeed())
		gate.Release()
		for _, key := range passKeys {
			Eventually(disk.Exists).WithArguments(channelKeyToPath(key)).
				Should(BeFalse())
		}
		Eventually(counted(p.logs, staleCheck)).Should(BeNumerically(">=", 1))
		Expect(p.logs.FilterLevelExact(zapcore.ErrorLevel).Len()).To(BeZero())
		Expect(errs.sent()).To(BeEmpty())
	},
		Entry("at the read of a block", oldReads),
		Entry("at the create of the check file", at(".chk", fstestutil.OpOpen)),
		Entry("at the sync of the directory of the check file",
			at(channelKeyToPath(passStr), fstestutil.OpSyncDir)),
	)

	It(
		"Should keep the check file of a Check whose log entry failed its sync, which "+
			"a restart can replay",
		func(ctx SpecContext) {
			on := fstestutil.Intercept(disk)
			// The failed sync leaves the bytes of the entry for a restart to read. The
			// file of the next log, which the DB prepares early, syncs.
			var checked atomic.Bool
			on.After(at(".chk", fstestutil.OpSync), func() { checked.Store(true) })
			firstLog := syncOf(log.Name(1))
			failNext(on, func(c *fstestutil.Call) bool {
				return checked.Load() && firstLog(c)
			}, errors.New("sync failed"))
			ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
			db := openDBOnFS(
				ctx,
				on,
				cesium.WithInstrumentation(ins),
				cesium.WithErrorHandler(func(error) {}),
			)
			stop := StartRun(db.Run, MatchError(cesium.ErrLogSyncFailed))
			Eventually(counted(logs, roundDone)).Should(Equal(1))
			stop()
			Expect(db.Close(ctx)).To(MatchError(cesium.ErrLogSyncFailed))
			p := openPass(ctx, disk, nil, cesium.WithReadsChecked())
			Expect(dataOf(ctx, p.DB, passKeys)).To(Equal(old.without()))
		},
	)
})

var _ = Describe("Check pass reads on the pointer log", func() {
	Describe("Rate", func() {
		var (
			disk *fault.FS
			on   *fstestutil.Interceptor
			p    heldPass
		)
		BeforeEach(func() {
			DeferCleanup(func() { disk, on, p = nil, nil, heldPass{} })
			disk = MustSucceed(fault.New(fault.Config{}))
		})
		// start opens disk at rate with the pass at its first read.
		start := func(ctx context.Context, rate telem.Size, opts ...cesium.Option) {
			GinkgoHelper()
			disk.Writeback()
			on = fstestutil.Intercept(disk)
			p = holdPass(ctx, on, append(
				opts,
				cesium.WithGCConfig(rewrite.GCConfig{Rate: rate}),
			)...)
		}
		// elapsed advances the clock while background work waits for it, until done
		// returns true, and returns the time that this took on the clock.
		elapsed := func(done func() bool) (took time.Duration) {
			GinkgoHelper()
			const step = 10 * time.Millisecond
			Eventually(func() bool {
				if done() {
					return true
				}
				if p.fake.Pending() > p.base {
					p.fake.Advance(step)
					took += step
				}
				return false
			}).WithTimeout(time.Minute).WithPolling(time.Millisecond).Should(BeTrue())
			return took
		}
		// checked returns the number of check files that the pass made.
		checked := func() int {
			GinkgoHelper()
			return lo.Sum(lo.Values(MustSucceed(checkFiles(disk, passKeys...))))
		}
		// expectTime expects the round to take want of the clock.
		expectTime := func(want time.Duration) {
			GinkgoHelper()
			Expect(elapsed(func() bool { return counted(p.logs, roundDone)() == 1 })).
				To(And(
					BeNumerically(">=", want),
					BeNumerically("<", want+time.Second/2),
				))
		}

		It("Should read each block of an old file twice, at the rate of the "+
			"background reads", func(ctx SpecContext) {
			const n = 3 * segment.BlockSize / 8
			stamps := make([]int64, n)
			for i := range stamps {
				stamps[i] = int64(i + 1)
			}
			key := fallenKey(passIdx, passIdx, stamps, [2]int{0, n})
			Expect(oldlayout.Write(disk, key)).To(Succeed())
			// At half the old bytes a second, one read of each block takes two seconds.
			start(ctx, 3*segment.BlockSize/2)
			p.release()
			expectTime(4 * time.Second)
			Expect(checkFiles(disk, passIdx)).
				To(Equal(map[cesium.ChannelKey]int{passIdx: 1}))
		})

		It("Should make a check file for each 4 MiB of the rate", func(
			ctx SpecContext,
		) {
			writePassRoot(disk)
			start(ctx, 4<<20)
			p.release()
			n := lo.Sum(lo.Values(segmentCounts(disk, passKeys...)))
			Expect(n).To(BeNumerically(">", 2))
			expectTime(time.Duration(n-1) * time.Second)
			Expect(
				checkFiles(disk, passKeys...),
			).To(Equal(segmentCounts(disk, passKeys...)))
		})

		It("Should read only the unchecked segments after a restart in the middle of "+
			"the pass", func(ctx SpecContext) {
			writePassRoot(disk)
			start(ctx, 4<<20)
			p.release()
			elapsed(func() bool { return checked() == 2 })
			// The pass waits for the clock before the next check file.
			Eventually(p.fake.Pending).Should(Equal(p.base + 1))
			p.close()
			n := lo.Sum(lo.Values(segmentCounts(disk, passKeys...)))
			disk.Writeback()
			start(ctx, 4<<20)
			p.release()
			expectTime(time.Duration(n-2-1) * time.Second)
			Expect(
				checkFiles(disk, passKeys...),
			).To(Equal(segmentCounts(disk, passKeys...)))
		})

		DescribeTable(
			"Should report nothing at a stop while the pass waits for the clock",
			func(ctx SpecContext, rate telem.Size, files int) {
				writePassRoot(disk)
				var errs errorLog
				start(ctx, rate, errs.handler())
				p.release()
				elapsed(func() bool { return checked() == files })
				Eventually(p.fake.Pending).Should(Equal(p.base + 1))
				Expect(checked()).To(Equal(files))
				p.close()
				p.expectQuiet(&errs)
				Expect(counted(p.logs, roundDone)()).To(BeZero())
			},
			Entry("in the middle of a segment", 16*telem.Byte, 0),
			Entry("before the check of the next segment", 4<<20*telem.Byte, 1),
		)

		It("Should give back the space of a delete with no wait for the check files",
			func(ctx SpecContext) {
				writePassRoot(disk)
				start(ctx, 4<<20)
				p.release()
				const (
					index, data cesium.ChannelKey = 100, 101
					// The samples fill 4 blocks, and their stamps less than 2, which
					// no rewrite encodes.
					n = 16_000
				)
				stamp := func(i int) telem.TimeStamp {
					return telem.TimeStamp(i+1) * telem.SecondTS
				}
				// Each write far past the span bound seals the segment before it.
				const segments, far = 3, 1 << 22
				for i := range segments + 1 {
					stamps := make([]telem.TimeStamp, n)
					for j := range stamps {
						stamps[j] = stamp(i*far + j)
					}
					Expect(commitOn(
						ctx,
						p.DB,
						index,
						stamps[0],
						map[cesium.ChannelKey]telem.DataType{
							index: telem.TimestampT,
							data:  telem.UUIDT,
						},
						telem.MultiFrame(
							[]cesium.ChannelKey{index, data},
							[]telem.Series{
								telem.NewSeries(stamps),
								telem.MakeSeries(telem.UUIDT, n),
							},
						),
					)).To(Succeed())
				}
				before := segmentFiles(disk, data)
				Expect(before).To(HaveLen(segments + 1))
				for i := range segments {
					Expect(p.DeleteTimeRange(
						ctx,
						[]cesium.ChannelKey{data},
						nil,
						stamp(i*far+2).Range(stamp(i*far+n/2+2)),
					)).To(Succeed())
				}
				Expect(elapsed(func() bool {
					now := segmentFiles(disk, data)
					kept := lo.CountBy(lo.Keys(now), func(f string) bool {
						_, ok := before[f]
						return ok
					})
					return kept == 1 && len(now) == segments+1
				})).To(BeNumerically("<", time.Second))
				Expect(counted(p.logs, roundDone)()).To(BeZero())
			})

		It("Should count the three reads of each block of which no two agree", func(
			ctx SpecContext,
		) {
			writePassRoot(disk)
			// At half the old bytes a second, one read of each block takes two seconds.
			start(ctx, telem.Size(oldDataBytes(disk, passKeys...)/2))
			flipReads(on, oldReads, 1, 2, 3)
			p.release()
			expectTime(6 * time.Second)
			Expect(counted(p.logs, failedRead)()).To(BeNumerically(">", 1))
		})
	})

	It("Should read an old file that the conversion cuts into several segments about "+
		"twice, not once a segment", func(ctx SpecContext) {
		// The conversion makes segments of at most 4,096 pointers.
		const n, each = 3*4096 + 100, 3
		stamps, pointers := make([]int64, n*each), make([][2]int, n)
		for i := range stamps {
			stamps[i] = int64(i + 1)
		}
		for i := range pointers {
			pointers[i] = [2]int{i * each, (i + 1) * each}
		}
		disk := fstestutil.Intercept(xfs.NewMem())
		Expect(
			oldlayout.Write(disk, fallenKey(1, 1, stamps, pointers...)),
		).To(Succeed())
		var read atomic.Int64
		p := openPass(ctx, disk, func() {
			disk.Add(readsOf("1/1.domain"), func(
				c *fstestutil.Call,
				next func() error,
			) error {
				err := next()
				read.Add(int64(len(c.Data)))
				return err
			})
		})
		p.rounds(1)
		Expect(checkFiles(disk, 1)).To(Equal(map[cesium.ChannelKey]int{1: 4}))
		// Each segment after the first can read again the block that it shares with
		// the one before it.
		const size = 8 * n * each
		Expect(read.Load()).To(SatisfyAll(
			BeNumerically(">=", 2*size),
			BeNumerically("<=", 2*size+2*3*segment.BlockSize),
		))
	})
})
