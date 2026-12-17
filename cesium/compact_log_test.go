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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

var _ = Describe("Compaction on the pointer log", func() {
	var (
		fs     xfs.FS
		clock  xtime.Clock
		gc     cesium.GCConfig
		db     *cesium.DB
		stop   func()
		errsMu sync.Mutex
		errs   []error
		idx    cesium.ChannelKey
		data   cesium.ChannelKey
		text   cesium.ChannelKey
		// fake is the clock of the Rate specs, or nil.
		fake *timetestutil.Clock
	)
	open := func(ctx context.Context) {
		GinkgoHelper()
		db = MustOpen(cesium.Open(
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
		stop = StartRun(db.Run)
	}
	closeDB := func() {
		GinkgoHelper()
		stop()
		Expect(db.Close()).To(Succeed())
	}
	reported := func() []error {
		errsMu.Lock()
		defer errsMu.Unlock()
		return slices.Clone(errs)
	}
	BeforeEach(func() {
		fs, clock, gc, errs, fake = xfs.NewMem(), xtime.Real, cesium.GCConfig{}, nil, nil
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
		Expect(w.Close()).To(Succeed())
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
	// encoded waits, when the clock holds n stamps, 2 blocks or more, until the
	// compactor stores them as progressions in one block. It advances the fake clock of
	// the Rate specs.
	encoded := func(n int) {
		GinkgoHelper()
		if n < 2<<13 {
			return
		}
		Eventually(func() []int64 {
			if fake != nil && fake.Pending() > 0 {
				fake.Advance(time.Second)
			}
			return slices.Collect(maps.Values(files(idx)))
		}).Should(ContainElement(int64(65_540)))
	}
	// sealed writes s to key in a segment that a later write far past the span bound
	// seals, waits until the clock is encoded, and returns the name of its file.
	sealed := func(ctx context.Context, key cesium.ChannelKey, s, last telem.Series) string {
		GinkgoHelper()
		write(ctx, key, s, 0)
		write(ctx, key, last, 1<<22)
		names := slices.Sorted(maps.Keys(files(key)))
		Expect(names).To(HaveLen(2))
		encoded(int(s.Len()))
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
	// blocks samples of int64 fill 3 blocks, and a delete of the samples from 2 to cut
	// leaves one block live, so its rewrite frees two of them.
	const blocks, cut = 3 << 13, 2 + 2<<13
	// kept returns the integers from 0 to blocks that no range of dead holds, then -1.
	kept := func(dead ...[2]int) []int64 {
		var out []int64
		for i := range blocks {
			if !slices.ContainsFunc(dead, func(d [2]int) bool {
				return i >= d[0] && i < d[1]
			}) {
				out = append(out, int64(i))
			}
		}
		return append(out, -1)
	}

	It("Should rewrite a segment that a delete leaves past the dead share with its "+
		"live samples", func(ctx SpecContext) {
		old := sealed(ctx, data, telem.NewSeries(count(blocks)), last)
		done := replaced(data, old)
		deleteRange(ctx, data, 2, cut)
		Eventually(done).Should(BeTrue())
		Expect(files(data)).To(ConsistOf(int64(65_540), int64(8)), "padded to a block")
		want := kept([2]int{2, cut})
		Expect(values(ctx)).To(Equal(want))
		closeDB()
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
		write(ctx, data, telem.NewSeries(count(blocks)), 0)
		names := slices.Collect(maps.Keys(files(data)))
		Expect(names).To(HaveLen(1))
		old := names[0]
		deleteRange(ctx, data, 2, cut)
		write(ctx, data, last, 1<<22)
		encoded(blocks)
		Eventually(func() bool {
			now := files(data)
			_, held := now[old]
			return !held && len(now) == 2
		}).Should(BeTrue())
		Expect(values(ctx)).To(Equal(kept([2]int{2, cut})))
	})

	Context("Threshold at open", func() {
		BeforeEach(func() { gc = cesium.GCConfig{Threshold: 0.9} })

		It("Should rewrite a segment that passes the threshold of the next open",
			func(ctx SpecContext) {
				old := sealed(ctx, data, telem.NewSeries(count(blocks)), last)
				deleteRange(ctx, data, 2, cut)
				Consistently(func() map[string]int64 { return files(data) }).
					Should(HaveKey(old))
				closeDB()
				gc = cesium.GCConfig{}
				open(ctx)
				Eventually(func() map[string]int64 { return files(data) }).
					Should(SatisfyAll(Not(HaveKey(old)), HaveLen(2)))
				Expect(values(ctx)).To(Equal(kept([2]int{2, cut})))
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
		closeDB()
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
		closeDB()
		open(ctx)
		Expect(samples(ctx, text)).To(Equal(want))
	})

	It("Should keep a segment that fails a block check, report it once, and keep it "+
		"out of the rewrites until the next open", func(ctx SpecContext) {
		old := sealed(ctx, data, telem.NewSeries(count(blocks)), last)
		dir := strconv.FormatUint(uint64(data), 10)
		f := MustSucceed(fs.Open(dir+"/"+old, os.O_RDWR))
		// The bytes are in the third block, which holds the live samples.
		MustSucceed(f.WriteAt([]byte{0xFF, 0xFF}, 140_000))
		Expect(f.Close()).To(Succeed())
		deleteRange(ctx, data, 0, 2<<13)
		Eventually(reported).Should(ConsistOf(MatchError(ContainSubstring(
			"failed a block check, so it is not rewritten until the next open",
		))))
		deleteRange(ctx, data, 2<<13, 2<<13+10)
		Consistently(reported).Should(HaveLen(1))
		Expect(files(data)).To(HaveKey(old))
		Expect(files(data)).To(HaveLen(2))
	})

	Describe("Rate", func() {
		var base int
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

		// all returns the key of each segment file of the clock and the data, by name.
		all := func() map[string]cesium.ChannelKey {
			GinkgoHelper()
			out := make(map[string]cesium.ChannelKey)
			for _, key := range []cesium.ChannelKey{idx, data} {
				for name := range files(key) {
					out[name] = key
				}
			}
			return out
		}
		// rewrites advances the clock until n files that before does not hold replace n
		// that it holds. It returns the names of the new files in the order that the
		// compactor made them, and their keys.
		rewrites := func(before map[string]cesium.ChannelKey, n int) (
			[]string,
			[]cesium.ChannelKey,
		) {
			GinkgoHelper()
			names := make([]string, 0, n)
			keys := make([]cesium.ChannelKey, 0, n)
			Eventually(func() bool {
				if fake.Pending() > 0 {
					fake.Advance(time.Second)
				}
				now := all()
				names, keys = names[:0], keys[:0]
				for _, name := range slices.Sorted(maps.Keys(now)) {
					if _, ok := before[name]; !ok {
						names, keys = append(names, name), append(keys, now[name])
					}
				}
				return len(names) == n && len(now) == len(before)
			}).Should(BeTrue())
			return names, keys
		}

		It("Should free the space of a delete before it encodes an older clock", func(
			ctx SpecContext,
		) {
			write(ctx, data, telem.NewSeries(count(blocks)), 0)
			write(ctx, data, last, 1<<22)
			deleteRange(ctx, data, 2, cut)
			closeDB()
			before := all()
			open(ctx)
			_, keys := rewrites(before, 2)
			Expect(keys).To(Equal([]cesium.ChannelKey{data, idx}))
			Expect(values(ctx)).To(Equal(kept([2]int{2, cut})))
			Expect(reported()).To(BeEmpty())
		})

		It("Should free the space of a new delete before it encodes the next clock",
			func(ctx SpecContext) {
				for i := range 3 {
					write(ctx, data, telem.NewSeries(count(blocks)), i<<22)
				}
				write(ctx, data, last, 3<<22)
				closeDB()
				before := all()
				open(ctx)
				Eventually(func() map[string]int64 { return files(idx) }).
					Should(HaveLen(5), "the first clock waits on the rate")
				deleteRange(ctx, data, 2, cut)
				_, keys := rewrites(before, 4)
				Expect(keys).To(Equal([]cesium.ChannelKey{idx, data, idx, idx}))
				Expect(reported()).To(BeEmpty())
			})

		It("Should write a clock that a delete cut once, as progressions", func(
			ctx SpecContext,
		) {
			write(ctx, data, telem.NewSeries(count(blocks)), 0)
			write(ctx, data, last, 1<<22)
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{idx, data},
				stamp(2).Range(stamp(2+1<<13)),
			)).To(Succeed())
			closeDB()
			before := all()
			open(ctx)
			names, keys := rewrites(before, 2)
			Expect(keys).To(Equal([]cesium.ChannelKey{idx, data}))
			Expect(files(idx)).To(HaveKeyWithValue(names[0], int64(65_540)))
			id := func(name string) uint64 {
				GinkgoHelper()
				hex := strings.TrimSuffix(name, ".seg")
				return MustSucceed(strconv.ParseUint(hex, 16, 64))
			}
			Expect(id(names[1])).To(Equal(id(names[0]) + 1))
			Expect(values(ctx)).To(Equal(kept([2]int{2, 2 + 1<<13})))
			Expect(reported()).To(BeEmpty())
		})

		It("Should encode one clock in a pass that a new delete waits for", func(
			ctx SpecContext,
		) {
			for i := range 2 {
				write(ctx, data, telem.NewSeries(count(blocks)), i<<22)
			}
			write(ctx, data, last, 2<<22)
			deleteRange(ctx, data, 2, cut)
			closeDB()
			before := all()
			open(ctx)
			Eventually(func() map[string]int64 { return files(data) }).
				Should(HaveLen(4), "the rewrite of the data waits on the rate")
			deleteRange(ctx, data, 1<<22+2, 1<<22+cut)
			_, keys := rewrites(before, 4)
			Expect(keys).To(Equal([]cesium.ChannelKey{data, idx, data, idx}))
			Expect(reported()).To(BeEmpty())
		})

		It("Should encode a clock while deletes keep changing the one before it", func(
			ctx SpecContext,
		) {
			for i := range 2 {
				write(ctx, data, telem.NewSeries(count(blocks)), i<<22)
			}
			write(ctx, data, last, 2<<22)
			closeDB()
			clocks := slices.Sorted(maps.Keys(files(idx)))
			open(ctx)
			next := 2
			Eventually(func() map[string]int64 {
				Expect(db.DeleteTimeRange(
					ctx,
					[]cesium.ChannelKey{idx, data},
					stamp(next).Range(stamp(next+1)),
				)).To(Succeed())
				next++
				if fake.Pending() > 0 {
					fake.Advance(time.Second)
				}
				return files(idx)
			}).ShouldNot(HaveKey(clocks[1]))
			// Once the deletes stop, the tries wrap around to the first clock.
			Eventually(func() map[string]int64 {
				if fake.Pending() > 0 {
					fake.Advance(time.Second)
				}
				return files(idx)
			}).ShouldNot(HaveKey(clocks[0]))
			Expect(reported()).To(BeEmpty())
		})

		It("Should drop a rewrite in progress at close, and keep the old segment",
			func(ctx SpecContext) {
				old := sealed(ctx, data, telem.NewSeries(count(n)), last)
				base = fake.Pending()
				deleteRange(ctx, data, 0, n/3)
				Eventually(fake.Pending).Should(Equal(base + 1))
				Expect(files(data)).To(HaveLen(3))
				closeDB()
				Expect(files(data)).To(HaveLen(2))
				Expect(files(data)).To(HaveKey(old))
				open(ctx)
				Expect(values(ctx)).To(Equal(append(count(n)[n/3:], -1)))
			})
	})
})

var _ = Describe("Compaction over parts", func() {
	It("Should read the samples of a segment once after a crash, when a part held it "+
		"under another threshold than the one that rewrote it", func(ctx SpecContext) {
		const (
			idx  cesium.ChannelKey = 1
			data cesium.ChannelKey = 2
		)
		clock := timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
		open := func(root xfs.FS, threshold float32) (*cesium.DB, func()) {
			GinkgoHelper()
			db := MustSucceed(cesium.Open(
				ctx,
				"",
				cesium.WithFS(root),
				cesium.WithPointerLog(),
				cesium.WithClock(clock),
				cesium.WithLogFileSize(minLogFileSize),
				cesium.WithPartSize(telem.Byte),
				cesium.WithGCConfig(cesium.GCConfig{Threshold: threshold}),
				cesium.WithErrorHandler(func(err error) {
					defer GinkgoRecover()
					Expect(err).ToNot(HaveOccurred())
				}),
			))
			stop := sync.OnceFunc(StartRun(db.Run))
			shut := sync.OnceFunc(func() {
				stop()
				Expect(db.Close()).To(Succeed())
			})
			DeferCleanup(shut)
			return db, shut
		}
		writeTen := func(db *cesium.DB, first int) {
			GinkgoHelper()
			stamps, values := make([]telem.TimeStamp, 10), make([]int64, 10)
			for i := range 10 {
				stamps[i] = telem.TimeStamp(first+i+1) * telem.SecondTS
				values[i] = int64(first + i)
			}
			Expect(write(ctx, db, stamps[0], telem.MultiFrame(
				[]cesium.ChannelKey{idx, data},
				[]telem.Series{telem.NewSeries(stamps), telem.NewSeries(values)},
			))).To(Succeed())
		}
		read := func(db *cesium.DB) []int64 {
			GinkgoHelper()
			out := make([]int64, 0, 16)
			for _, s := range MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).
				Get(data).Series {
				out = append(out, s.Unmarshal[int64]()...)
			}
			return out
		}
		// named returns the names of the files in dir of root that end in suffix.
		named := func(root xfs.FS, dir, suffix string) []string {
			GinkgoHelper()
			files := MustSucceed(root.List(dir))
			out := make([]string, 0, len(files))
			for _, e := range files {
				if strings.HasSuffix(e.Name(), suffix) {
					out = append(out, e.Name())
				}
			}
			slices.Sort(out)
			return out
		}

		disk := MustSucceed(fault.New(fault.Config{}))
		db, shut := open(disk, 0.9)
		createWithIndex(ctx, db, idx, data, telem.Int64T)
		writeTen(db, 0)
		Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{data}, telem.TimeRange{
			Start: 3 * telem.SecondTS,
			End:   7 * telem.SecondTS,
		})).To(Succeed())
		switchTwice(clock, disk)
		Expect(named(disk, "", ".part")).To(HaveLen(1))
		old := named(disk, "2", ".seg")
		Expect(old).To(HaveLen(1))
		shut()

		want := []int64{0, 1, 6, 7, 8, 9}
		db, shut = open(disk, 0.2)
		Eventually(func() []string {
			// The rate of the compactor waits on the clock.
			clock.Advance(time.Millisecond)
			return named(disk, "2", ".seg")
		}).Should(SatisfyAll(HaveLen(1), Not(Equal(old))))
		Expect(read(db)).To(Equal(want))
		image := MustSucceed(disk.Crash(fault.CrashConfig{EntrySurvivalRate: 1}))
		shut()

		db, _ = open(image, 0.9)
		Expect(read(db)).To(Equal(want))
		// The index holds 10 samples and the data channel 6, at 8 bytes each.
		Expect(db.Metrics().DiskSize).To(Equal(telem.Size(128)))
		heads := named(image, "", ".head")
		writeTen(db, 100)
		clock.Advance(25 * time.Hour)
		Eventually(func() string {
			return slices.Max(named(image, "", ".head"))
		}).ShouldNot(Equal(slices.Max(heads)))
		Expect(read(db)).To(Equal(slices.Concat(
			want,
			[]int64{100, 101, 102, 103, 104, 105, 106, 107, 108, 109},
		)))
	})
})
