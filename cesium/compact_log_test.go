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
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Compaction on the pointer log", func() {
	var (
		fs    xfs.FS
		clock xtime.Clock
		gc    cesium.GCConfig
		db    *cesium.DB
		stop  func()
		// ended matches the error of the end of the run, and of the close after it.
		ended  types.GomegaMatcher
		errsMu sync.Mutex
		errs   []error
		idx    cesium.ChannelKey
		data   cesium.ChannelKey
		text   cesium.ChannelKey
	)
	open := func(ctx context.Context) {
		GinkgoHelper()
		db = MustOpenContext(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs),
			cesium.WithPointerLog(),
			cesium.WithClock(clock),
			cesium.WithGCConfig(gc),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithErrorHandler(func(err error) {
				errsMu.Lock()
				defer errsMu.Unlock()
				errs = append(errs, err)
			}),
		))
		run := GoRun(GinkgoT().Context(), db.Run)
		stop = sync.OnceFunc(func() {
			GinkgoHelper()
			Expect(run()).To(ended)
		})
		DeferCleanup(stop)
	}
	closeDB := func(ctx context.Context) {
		GinkgoHelper()
		stop()
		Expect(db.Close(ctx)).To(ended)
	}
	reported := func() []error {
		errsMu.Lock()
		defer errsMu.Unlock()
		return slices.Clone(errs)
	}
	BeforeEach(func() {
		fs, clock, gc, errs = xfs.NewMem(), xtime.Real, cesium.GCConfig{}, nil
		ended = Succeed()
	})
	JustBeforeEach(func(ctx SpecContext) {
		open(ctx)
		idx, data, text = GenerateChannelKey(), GenerateChannelKey(), GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
			cesium.Channel{Key: text, Index: idx, DataType: telem.StringT},
		)).To(Succeed())
	})
	stamp := func(i int) telem.TimeStamp { return telem.TimeStamp(i+1) * telem.SecondTS }
	// write writes s to key from sample first on, with the stamps of its samples.
	write := func(ctx context.Context, key cesium.ChannelKey, s telem.Series, first int) {
		GinkgoHelper()
		stamps := make([]telem.TimeStamp, s.Len())
		for i := range stamps {
			stamps[i] = stamp(first + i)
		}
		keys := []cesium.ChannelKey{idx, key}
		w := MustSucceed(db.OpenWriter(
			ctx,
			cesium.WriterConfig{Channels: keys, Clock: idx, Start: stamp(first)},
		))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			keys,
			[]telem.Series{telem.NewSeries(stamps), s},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	}
	// files returns the sizes of the segment files of key, by name.
	files := func(key cesium.ChannelKey) map[string]int64 {
		GinkgoHelper()
		out := make(map[string]int64)
		for _, e := range MustSucceed(fs.List(strconv.FormatUint(uint64(key), 10))) {
			if strings.HasSuffix(e.Name(), ".seg") {
				out[e.Name()] = e.Size()
			}
		}
		return out
	}
	// sealed writes s to key in a segment that a later write far past the span bound
	// seals, and returns the name of its file.
	sealed := func(ctx context.Context, key cesium.ChannelKey, s, last telem.Series) string {
		GinkgoHelper()
		write(ctx, key, s, 0)
		write(ctx, key, last, 1<<22)
		names := slices.Sorted(maps.Keys(files(key)))
		Expect(names).To(HaveLen(2))
		return names[0]
	}
	// replaced returns a function that reports whether the file old of key is gone and
	// one new file took its place.
	replaced := func(key cesium.ChannelKey, old string) func() bool {
		GinkgoHelper()
		n := len(files(key))
		return func() bool {
			now := files(key)
			_, kept := now[old]
			return len(now) == n && !kept
		}
	}
	deleteRange := func(ctx context.Context, key cesium.ChannelKey, start, end int) {
		GinkgoHelper()
		tr := stamp(start).Range(stamp(end))
		Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{key}, tr)).To(Succeed())
	}
	samples := func(ctx context.Context, key cesium.ChannelKey) [][]byte {
		GinkgoHelper()
		var out [][]byte
		for _, s := range MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).
			Get(key).Series {
			for b := range s.Samples() {
				out = append(out, slices.Clone(b))
			}
		}
		return out
	}
	values := func(ctx context.Context) []int64 {
		GinkgoHelper()
		var out []int64
		for _, s := range MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).
			Get(data).Series {
			for i := range int(s.Len()) {
				out = append(out, s.ValueAt[int64](i))
			}
		}
		return out
	}
	count := func(n int) []int64 {
		out := make([]int64, n)
		for i := range out {
			out[i] = int64(i)
		}
		return out
	}
	last := telem.NewSeries([]int64{-1})

	It("Should rewrite a segment that a delete leaves past the dead share with its "+
		"live samples", func(ctx SpecContext) {
		old := sealed(ctx, data, telem.NewSeries(count(10)), last)
		done := replaced(data, old)
		deleteRange(ctx, data, 2, 6)
		Eventually(done).Should(BeTrue())
		Expect(files(data)).To(ConsistOf(int64(6*8), int64(8)))
		want := []int64{0, 1, 6, 7, 8, 9, -1}
		Expect(values(ctx)).To(Equal(want))
		closeDB(ctx)
		open(ctx)
		Expect(values(ctx)).To(Equal(want))
		Expect(reported()).To(BeEmpty())
	})

	It("Should keep a segment whose dead share is under the threshold", func(
		ctx SpecContext,
	) {
		old := sealed(ctx, data, telem.NewSeries(count(10)), last)
		deleteRange(ctx, data, 2, 3)
		Consistently(func() map[string]int64 { return files(data) }).
			Should(HaveKeyWithValue(old, int64(80)))
	})

	It("Should rewrite a segment that a delete cut while open, once a later write "+
		"seals it", func(ctx SpecContext) {
		write(ctx, data, telem.NewSeries(count(10)), 0)
		names := slices.Collect(maps.Keys(files(data)))
		Expect(names).To(HaveLen(1))
		old := names[0]
		deleteRange(ctx, data, 2, 6)
		write(ctx, data, last, 1<<22)
		Eventually(func() bool {
			now := files(data)
			_, kept := now[old]
			return !kept && len(now) == 2
		}).Should(BeTrue())
		Expect(values(ctx)).To(Equal([]int64{0, 1, 6, 7, 8, 9, -1}))
	})

	Context("Threshold at open", func() {
		BeforeEach(func() { gc = cesium.GCConfig{Threshold: 0.9} })

		It("Should rewrite a segment that passes the threshold of the next open",
			func(ctx SpecContext) {
				old := sealed(ctx, data, telem.NewSeries(count(10)), last)
				deleteRange(ctx, data, 2, 6)
				closeDB(ctx)
				gc = cesium.GCConfig{}
				open(ctx)
				Eventually(replaced(data, old)).Should(BeTrue())
				Expect(values(ctx)).To(Equal([]int64{0, 1, 6, 7, 8, 9, -1}))
			})
	})

	It("Should copy a fixed-density segment over many jobs", func(ctx SpecContext) {
		const n = 300_000
		old := sealed(ctx, data, telem.NewSeries(count(n)), last)
		done := replaced(data, old)
		deleteRange(ctx, data, 0, n/3)
		Eventually(done).Should(BeTrue())
		want := append(count(n)[n/3:], -1)
		Expect(values(ctx)).To(Equal(want))
		closeDB(ctx)
		open(ctx)
		Expect(values(ctx)).To(Equal(want))
	})

	It("Should copy a variable-density segment over many jobs, with a sample longer "+
		"than a job between small ones", func(ctx SpecContext) {
		strs := []string{
			strings.Repeat("a", 10),
			strings.Repeat("b", 1500<<10),
			strings.Repeat("c", 2<<20),
			strings.Repeat("d", 500<<10),
			"e",
			strings.Repeat("f", 900<<10),
		}
		old := sealed(ctx, text, telem.NewSeries(strs), telem.NewSeries([]string{"z"}))
		done := replaced(text, old)
		deleteRange(ctx, text, 1, 2)
		Eventually(done).Should(BeTrue())
		want := make([][]byte, 0, len(strs))
		for _, s := range slices.Concat(strs[:1], strs[2:], []string{"z"}) {
			want = append(want, []byte(s))
		}
		Expect(samples(ctx, text)).To(Equal(want))
		closeDB(ctx)
		open(ctx)
		Expect(samples(ctx, text)).To(Equal(want))
	})

	It("Should keep a segment that fails a block check, report it once, and keep it "+
		"out of the rewrites until the next open", func(ctx SpecContext) {
		const n = 20_000
		old := sealed(ctx, data, telem.NewSeries(count(n)), last)
		dir := strconv.FormatUint(uint64(data), 10)
		f := MustSucceed(fs.Open(dir+"/"+old, os.O_RDWR))
		MustSucceed(f.WriteAt([]byte{0xFF, 0xFF}, 70_000))
		Expect(f.Close()).To(Succeed())
		deleteRange(ctx, data, 0, n/2)
		Eventually(reported).Should(ConsistOf(MatchError(ContainSubstring(
			"failed a block check, so it is not rewritten until the next open",
		))))
		deleteRange(ctx, data, n/2, n/2+10)
		Consistently(reported).Should(HaveLen(1))
		Expect(files(data)).To(HaveKey(old))
		Expect(files(data)).To(HaveLen(2))
	})

	Context("With a file that fails a read", func() {
		var faulty *FaultyFS
		BeforeEach(func() {
			faulty = WrapFaultyFS(xfs.NewMem())
			fs = faulty
		})

		It("Should keep the segment, report it once, and rewrite the later "+
			"candidates", func(ctx SpecContext) {
			const n = 20_000
			old := sealed(ctx, data, telem.NewSeries(count(n)), last)
			write(ctx, text, telem.NewSeries([]string{"a", "b", "c"}), 2<<22)
			write(ctx, text, telem.NewSeries([]string{"z"}), 3<<22)
			oldText := slices.Sorted(maps.Keys(files(text)))[0]
			dir := strconv.FormatUint(uint64(data), 10)
			faulty.SetOptions(WithFailReadAt(dir + "/" + old))
			done := replaced(text, oldText)
			deleteRange(ctx, data, 0, n/2)
			deleteRange(ctx, text, 2<<22+1, 2<<22+2)
			Eventually(done).Should(BeTrue())
			Eventually(reported).Should(ConsistOf(SatisfyAll(
				MatchError(ErrFault),
				MatchError(ContainSubstring(
					"failed a read, so it is not rewritten until the next open",
				)),
			)))
			deleteRange(ctx, data, n/2, n/2+10)
			Consistently(reported).Should(HaveLen(1))
			Expect(files(data)).To(HaveKey(old))
			faulty.SetOptions()
			Expect(samples(ctx, text)).To(Equal([][]byte{
				[]byte("a"), []byte("c"), []byte("z"),
			}))
		})
	})

	Context("With a file that fails to open", func() {
		var faulty *FaultyFS
		BeforeEach(func() {
			faulty = WrapFaultyFS(xfs.NewMem())
			fs = faulty
		})

		It("Should report the segment once, rewrite the later candidates, and "+
			"rewrite the segment once its file opens", func(ctx SpecContext) {
			const n = 20_000
			old := sealed(ctx, data, telem.NewSeries(count(n)), last)
			write(ctx, text, telem.NewSeries([]string{"a", "b", "c"}), 2<<22)
			write(ctx, text, telem.NewSeries([]string{"z"}), 3<<22)
			oldText := slices.Sorted(maps.Keys(files(text)))[0]
			closeDB(ctx)
			dir := strconv.FormatUint(uint64(data), 10)
			faulty.SetOptions(WithFailOpen(dir + "/" + old))
			open(ctx)
			textDone := replaced(text, oldText)
			deleteRange(ctx, data, 0, n/2)
			deleteRange(ctx, text, 2<<22+1, 2<<22+2)
			Eventually(textDone).Should(BeTrue())
			Eventually(reported).Should(ConsistOf(SatisfyAll(
				MatchError(ErrFault),
				MatchError(ContainSubstring("so a later pass tries it again")),
			)))
			deleteRange(ctx, data, n/2, n/2+10)
			Consistently(reported).Should(HaveLen(1))
			Expect(files(data)).To(HaveKey(old))
			faulty.SetOptions()
			done := replaced(data, old)
			deleteRange(ctx, data, n/2+10, n/2+20)
			Eventually(done).Should(BeTrue())
			Expect(values(ctx)).To(Equal(append(count(n)[n/2+20:], -1)))
			Expect(reported()).To(HaveLen(1))
		})
	})

	Describe("Rate", func() {
		var (
			fake *timetestutil.Clock
			base int
		)
		BeforeEach(func() {
			fake = timetestutil.NewClock(time.Unix(1, 0))
			clock, gc = fake, cesium.GCConfig{Rate: 1 << 20}
		})
		// paced waits until the compactor waits for the clock, then advances the clock
		// by the time of one job at the rate.
		paced := func() {
			GinkgoHelper()
			Eventually(fake.Pending).Should(Equal(base + 1))
			fake.Advance(time.Second)
		}
		const n = 300_000

		It("Should read at most Rate bytes a second of the clock", func(
			ctx SpecContext,
		) {
			old := sealed(ctx, data, telem.NewSeries(count(n)), last)
			base = fake.Pending()
			done := replaced(data, old)
			deleteRange(ctx, data, 0, n/3)
			// The first job reads 1 MiB, so it waits one second at a Rate of 1 MiB.
			Eventually(fake.Pending).Should(Equal(base + 1))
			fake.Advance(time.Second - time.Millisecond)
			Expect(fake.Pending()).To(Equal(base + 1))
			fake.Advance(time.Millisecond)
			Expect(done()).To(BeFalse())
			paced()
			Eventually(done).Should(BeTrue())
			Expect(values(ctx)).To(Equal(append(count(n)[n/3:], -1)))
		})

		It("Should drop a copy that a delete makes stale, and rewrite the segment "+
			"again", func(ctx SpecContext) {
			old := sealed(ctx, data, telem.NewSeries(count(n)), last)
			base = fake.Pending()
			deleteRange(ctx, data, 0, n/3)
			Eventually(fake.Pending).Should(Equal(base + 1))
			deleteRange(ctx, data, n/3, n/2)
			Eventually(func() bool {
				if fake.Pending() > base {
					fake.Advance(time.Second)
				}
				now := files(data)
				_, kept := now[old]
				return !kept && len(now) == 2
			}).Should(BeTrue())
			Expect(values(ctx)).To(Equal(append(count(n)[n/2:], -1)))
			Expect(reported()).To(BeEmpty())
		})

		It("Should drop a rewrite in progress at close, and keep the old segment",
			func(ctx SpecContext) {
				old := sealed(ctx, data, telem.NewSeries(count(n)), last)
				base = fake.Pending()
				deleteRange(ctx, data, 0, n/3)
				Eventually(fake.Pending).Should(Equal(base + 1))
				Expect(files(data)).To(HaveLen(3))
				closeDB(ctx)
				Expect(files(data)).To(HaveLen(2))
				Expect(files(data)).To(HaveKey(old))
				open(ctx)
				Expect(values(ctx)).To(Equal(append(count(n)[n/3:], -1)))
			})

		It("Should refuse an open with a negative Rate", func(ctx SpecContext) {
			Expect(cesium.Open(
				ctx,
				"",
				cesium.WithFS(xfs.NewMem()),
				cesium.WithPointerLog(),
				cesium.WithGCConfig(cesium.GCConfig{Rate: -1}),
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("gc_rate")),
			))
		})

		Context("Storage faults", func() {
			var faults *syncFaults
			BeforeEach(func() {
				faults = &syncFaults{}
				fs = syncFaultFS{FS: fs, faults: faults}
			})
			// failed advances the clock past each wait of the compactor, and returns
			// the reported errors.
			failed := func() []error {
				if fake.Pending() > base {
					fake.Advance(time.Second)
				}
				return reported()
			}

			It("Should remove the copy of a rewrite that a full log refuses, and "+
				"rewrite the segment again after the next delete", func(
				ctx SpecContext,
			) {
				old := sealed(ctx, data, telem.NewSeries(count(n)), last)
				base = fake.Pending()
				done := replaced(data, old)
				deleteRange(ctx, data, 0, n/3)
				Eventually(fake.Pending).Should(Equal(base + 1))
				Expect(files(data)).To(HaveLen(3))
				faults.logFull.Store(true)
				Eventually(failed).Should(ContainElement(SatisfyAll(
					MatchError(syscall.ENOSPC),
					MatchError(ContainSubstring("rewrite of segment")),
				)))
				Expect(files(data)).To(SatisfyAll(HaveLen(2), HaveKey(old)))
				faults.logFull.Store(false)
				deleteRange(ctx, data, n/3, n/2)
				Eventually(func() bool {
					failed()
					return done()
				}).Should(BeTrue())
				Expect(values(ctx)).To(Equal(append(count(n)[n/2:], -1)))
			})

			It(
				"Should keep the copy of a rewrite after a failed log sync, and make no "+
					"other until the next open",
				func(ctx SpecContext) {
					old := sealed(ctx, data, telem.NewSeries(count(n)), last)
					write(ctx, text, telem.NewSeriesV("a", "b"), 1<<23)
					base = fake.Pending()
					done := replaced(data, old)
					deleteRange(ctx, data, 0, n/3)
					Eventually(fake.Pending).Should(Equal(base + 1))
					// The signal of this delete waits until the rewrite ends.
					deleteRange(ctx, text, 1<<23, 1<<23+1)
					faults.logSyncs.Store(true)
					Eventually(failed).Should(ContainElement(SatisfyAll(
						MatchError(cesium.ErrLogSyncFailed),
						MatchError(ContainSubstring("rewrite of segment")),
					)))
					Consistently(func() int {
						failed()
						return len(files(data))
					}, 50*time.Millisecond).Should(Equal(3))
					faults.logSyncs.Store(false)
					ended = MatchError(cesium.ErrLogSyncFailed)
					closeDB(ctx)
					ended = Succeed()
					open(ctx)
					Eventually(done).Should(BeTrue())
					Expect(values(ctx)).To(Equal(append(count(n)[n/3:], -1)))
				},
			)

			It("Should report a stale copy that it cannot remove as a failed clean",
				func(ctx SpecContext) {
					sealed(ctx, data, telem.NewSeries(count(n)), last)
					base = fake.Pending()
					deleteRange(ctx, data, 0, n/3)
					Eventually(fake.Pending).Should(Equal(base + 1))
					deleteRange(ctx, data, n/3, n/2)
					faults.segmentRemoves.Store(true)
					Eventually(failed).Should(ContainElement(SatisfyAll(
						beMarked(cesium.ErrCleanFailed),
						MatchError(errRemoveFault),
						MatchError(ContainSubstring("removal of the rewrite file")),
					)))
					faults.segmentRemoves.Store(false)
				})
		})
	})
})
