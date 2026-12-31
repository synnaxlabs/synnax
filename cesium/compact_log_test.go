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
	"fmt"
	"maps"
	"math"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/rewrite"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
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
		gc    rewrite.GCConfig
		db    *cesium.DB
		stop  func()
		// ended matches the error of the end of the run, and of the close after it.
		ended types.GomegaMatcher
		errs  *errorLog
		idx   cesium.ChannelKey
		data  cesium.ChannelKey
		text  cesium.ChannelKey
		// chTypes holds the data types of idx, data, and text.
		chTypes map[cesium.ChannelKey]telem.DataType
		// fake is the clock of the Rate specs, or nil.
		fake *timetestutil.Clock
		// partSize is the part size of the DB, or 0 for the default.
		partSize telem.Size
		// room is the free space for the copies that only encode. With none, the
		// default, only deletes start a rewrite.
		room atomic.Int64
	)
	BeforeEach(func() {
		DeferCleanup(func() { fs, db, stop, fake = nil, nil, nil, nil })
	})
	open := func(ctx context.Context) {
		GinkgoHelper()
		db = MustOpenContext(cesium.Open(
			ctx,
			"",
			cesium.WithFS(fs),
			heldIdentity(fs),
			cesium.WithClock(clock),
			cesium.WithGCConfig(gc),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithPartSize(partSize),
			cesium.WithRewriteRoom(
				func() telem.Size { return telem.Size(room.Load()) },
			),
			errs.handler(),
		))
		run := GoRun(GinkgoT().Context(), db.Run)
		stop = sync.OnceFunc(func() {
			GinkgoHelper()
			Expect(run()).To(ended)
		})
		DeferCleanup(stop)
		if fake != nil {
			awaitSwitchArmed(fake)
		}
	}
	closeDB := func(ctx context.Context) {
		GinkgoHelper()
		stop()
		Expect(db.Close(ctx)).To(ended)
	}
	BeforeEach(func() {
		fs, clock, gc, fake = xfs.NewMem(), xtime.Real, rewrite.GCConfig{}, nil
		errs = &errorLog{}
		partSize = 0
		room.Store(0)
		ended = Succeed()
	})
	JustBeforeEach(func(ctx SpecContext) {
		open(ctx)
		idx, data, text = GenerateChannelKey(), GenerateChannelKey(), GenerateChannelKey()
		chTypes = testutil.Types(
			testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
			testutil.Channel{Key: text, Index: idx, DataType: telem.StringT},
		)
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
		Expect(commitOn(
			ctx, db, idx, stamp(first), chTypes,
			telem.MultiFrame(
				keys,
				[]telem.Series{telem.NewSeries(stamps), s},
			),
		)).To(Succeed())
	}
	// files returns the sizes of the segment files of key, by name.
	files := func(key cesium.ChannelKey) map[string]int64 {
		GinkgoHelper()
		return segmentFiles(fs, key)
	}
	// encoded waits until n segments of the clock hold their stamps as progressions in
	// one block. It advances the fake clock.
	encoded := func(n int) {
		GinkgoHelper()
		Eventually(func() int {
			if fake.Pending() > 0 {
				fake.Advance(time.Second)
			}
			return lo.Count(slices.Collect(maps.Values(files(idx))), 65_540)
		}).Should(Equal(n))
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
		Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{key}, nil, tr)).To(Succeed())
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
		return readValues[int64](ctx, db, data)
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
	// words returns values as strings of 4 bytes, which take the 8 bytes of an int64
	// each. No method encodes them, so only their clock is a candidate of encoding.
	words := func(values []int64) []string {
		return lo.Map(values, func(v int64, _ int) string {
			return fmt.Sprintf("%04x", uint16(v))
		})
	}
	lastWord := telem.NewSeries(words([]int64{-1}))
	// holdWords expects text to hold words of values.
	holdWords := func(ctx context.Context, values []int64) {
		GinkgoHelper()
		got := lo.Map(samples(ctx, text), func(b []byte, _ int) string {
			return string(b)
		})
		Expect(got).To(Equal(words(values)))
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
		closeDB(ctx)
		open(ctx)
		Expect(values(ctx)).To(Equal(want))
		Expect(errs.sent()).To(BeEmpty())
	})

	It("Should rewrite a segment under a read that is idle between its calls, and "+
		"give the read the rewritten segment at its next call", func(ctx SpecContext) {
		old := sealed(ctx, data, telem.NewSeries(count(blocks)), last)
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Channels:      []cesium.ChannelKey{data},
			Bounds:        telem.TimeRangeMax,
			AutoChunkSize: 1 << 12,
		}))
		DeferCleanup(func() { Expect(iter.Close()).To(Succeed()) })
		var got []int64
		next := func() bool {
			GinkgoHelper()
			if !iter.Next(ctx, cesium.AutoSpan) {
				return false
			}
			for _, s := range iter.Value().Get(data).Series {
				got = append(got, s.Unmarshal[int64]()...)
			}
			return true
		}
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		Expect(next()).To(BeTrue())
		Expect(next()).To(BeTrue())
		Expect(got).To(Equal(count(2 << 12)))
		done := replaced(data, old)
		deleteRange(ctx, data, 2<<12, blocks)
		Eventually(done).Should(BeTrue())
		for next() {
		}
		Expect(iter.Error()).To(Succeed())
		Expect(got).To(Equal(kept([2]int{2 << 12, blocks})))
		Expect(errs.sent()).To(BeEmpty())
	})

	It("Should keep a segment whose dead share is under the threshold", func(
		ctx SpecContext,
	) {
		old := sealed(ctx, data, telem.NewSeries(count(6<<13)), last)
		size := files(data)[old]
		// The delete frees one block of six, under the default threshold of a fifth.
		deleteRange(ctx, data, 2, 2+1<<13)
		Consistently(func() map[string]int64 { return files(data) }).
			Should(HaveKeyWithValue(old, size))
	})

	It("Should rewrite a segment that a delete cut while open", func(ctx SpecContext) {
		write(ctx, data, telem.NewSeries(count(blocks)), 0)
		done := replaced(data, slices.Collect(maps.Keys(files(data)))[0])
		deleteRange(ctx, data, 2, cut)
		Eventually(done).Should(BeTrue())
		Expect(files(data)).To(ConsistOf(int64(65_540)))
		write(ctx, data, last, 1<<22)
		Expect(values(ctx)).To(Equal(kept([2]int{2, cut})))
	})

	Context("Of a live writer", func() {
		var (
			w   *cesium.Writer
			old string
		)
		// add writes the samples of data from first up to end, with their stamps.
		add := func(ctx context.Context, first, end int) {
			GinkgoHelper()
			stamps := make([]telem.TimeStamp, end-first)
			for i := range stamps {
				stamps[i] = stamp(first + i)
			}
			MustSucceed2(w.Write(ctx, telem.MultiFrame(
				[]cesium.ChannelKey{idx, data},
				[]telem.Series{
					telem.NewSeries(stamps),
					telem.NewSeries(count(end)[first:]),
				},
			), nil))
		}
		JustBeforeEach(func(ctx SpecContext) {
			w = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{idx, data},
				Types:    chTypes,
				Clock:    idx,
				Start:    stamp(0),
			}))
			add(ctx, 0, blocks)
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Sync(ctx)).To(Succeed())
			Eventually(w.SyncDue()).ShouldNot(Receive())
			old = slices.Collect(maps.Keys(files(data)))[0]
		})
		// all returns the integers up to end, less the ones from 2 up to cut.
		all := func(end int) []int64 { return slices.Delete(count(end), 2, cut) }

		It("Should ask for a sync that gives the space back, and go on in a new file",
			func(ctx SpecContext) {
				done := replaced(data, old)
				deleteRange(ctx, data, 2, cut)
				Eventually(w.SyncDue()).Should(Receive())
				Expect(w.Sync(ctx)).To(Succeed())
				Eventually(done).Should(BeTrue())
				Expect(files(data)).To(ConsistOf(int64(65_540)))
				add(ctx, blocks, blocks+5)
				MustSucceed2(w.Commit(ctx, nil))
				Expect(files(data)).To(HaveLen(2))
				Expect(w.Close(ctx)).To(Succeed())
				Expect(values(ctx)).To(Equal(all(blocks + 5)))
				Expect(errs.sent()).To(BeEmpty())
			})

		It("Should end the file at the next commit when it holds uncommitted samples",
			func(ctx SpecContext) {
				add(ctx, blocks, blocks+5)
				deleteRange(ctx, data, 2, cut)
				Eventually(w.SyncDue()).Should(Receive())
				Expect(w.Sync(ctx)).To(Succeed())
				Consistently(func() map[string]int64 { return files(data) }).
					Should(SatisfyAll(HaveKey(old), HaveLen(1)))
				MustSucceed2(w.Commit(ctx, nil))
				Eventually(w.SyncDue()).Should(Receive())
				Expect(w.Sync(ctx)).To(Succeed())
				Eventually(func() map[string]int64 { return files(data) }).
					Should(SatisfyAll(Not(HaveKey(old)), HaveLen(1)))
				Expect(values(ctx)).To(Equal(all(blocks + 5)))
				Expect(w.Close(ctx)).To(Succeed())
			})

		It("Should end the file when the writer closes with no sync", func(
			ctx SpecContext,
		) {
			done := replaced(data, old)
			deleteRange(ctx, data, 2, cut)
			add(ctx, blocks, blocks+5)
			Expect(w.Close(ctx)).To(Succeed())
			Eventually(done).Should(BeTrue())
			Expect(values(ctx)).To(Equal(all(blocks)))
		})

		It("Should keep the file when a rewrite would free too little", func(
			ctx SpecContext,
		) {
			deleteRange(ctx, data, 2, 100)
			Expect(w.SyncDue()).ToNot(Receive())
			Expect(w.Sync(ctx)).To(Succeed())
			add(ctx, blocks, blocks+5)
			Expect(w.Close(ctx)).To(Succeed())
			Expect(files(data)).To(SatisfyAll(HaveKey(old), HaveLen(1)))
		})
	})

	Context("Threshold at open", func() {
		BeforeEach(func() { gc = rewrite.GCConfig{Threshold: 0.9} })

		It("Should rewrite a segment that passes the threshold of the next open",
			func(ctx SpecContext) {
				old := sealed(ctx, data, telem.NewSeries(count(blocks)), last)
				deleteRange(ctx, data, 2, cut)
				Consistently(func() map[string]int64 { return files(data) }).
					Should(HaveKey(old))
				closeDB(ctx)
				gc = rewrite.GCConfig{}
				open(ctx)
				Eventually(func() map[string]int64 { return files(data) }).
					Should(SatisfyAll(Not(HaveKey(old)), HaveLen(2)))
				Expect(values(ctx)).To(Equal(kept([2]int{2, cut})))
			})

		It(
			"Should end an open file that passes it at the first sync of the next writer",
			func(ctx SpecContext) {
				write(ctx, data, telem.NewSeries(count(blocks)), 0)
				old := slices.Collect(maps.Keys(files(data)))[0]
				deleteRange(ctx, data, 2, cut)
				closeDB(ctx)
				gc = rewrite.GCConfig{}
				open(ctx)
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{idx, data},
					Types:    chTypes,
					Clock:    idx,
					Start:    stamp(blocks),
				}))
				Expect(files(data)).To(SatisfyAll(HaveKey(old), HaveLen(1)))
				Expect(w.Sync(ctx)).To(Succeed())
				Eventually(func() map[string]int64 { return files(data) }).
					Should(SatisfyAll(Not(HaveKey(old)), HaveLen(1)))
				Expect(w.Close(ctx)).To(Succeed())
				Expect(values(ctx)).To(Equal(slices.Delete(count(blocks), 2, cut)))
			},
		)
	})

	Context("Segments that a part holds", func() {
		BeforeEach(func() {
			fake = timetestutil.NewClock(time.Unix(1, 0))
			clock, partSize = fake, telem.Byte
		})
		// switchHead moves the clock past the switch interval and waits for the next
		// head, which writes each sealed record that no part holds to a new part.
		switchHead := func() {
			GinkgoHelper()
			before := waitNewest(fs)
			fake.Advance(25 * time.Hour)
			Eventually(func() uint64 { return waitNewest(fs) }).
				Should(BeNumerically(">", before))
		}

		It("Should write the head after a Replace and a Kept, and keep the Kept "+
			"mark across an open", func(ctx SpecContext) {
			room.Store(math.MaxInt64)
			// No method shrinks noise, so the try of its sealed segment ends in a Kept.
			noise := make([]int64, 0, 2<<13+1)
			r := rand.New(rand.NewPCG(1, 2))
			for range 2 << 13 {
				noise = append(noise, int64(r.Uint64()))
			}
			sealed(ctx, data, telem.NewSeries(noise), last)
			write(ctx, text, telem.NewSeries(words(count(blocks))), 2<<22)
			old := slices.Collect(maps.Keys(files(text)))[0]
			write(ctx, text, lastWord, 3<<22)
			// The second clock waits for its try behind the noise.
			encoded(2)
			done := replaced(text, old)
			deleteRange(ctx, text, 2<<22+2, 2<<22+cut)
			Eventually(func() bool {
				if fake.Pending() > 0 {
					fake.Advance(time.Second)
				}
				return done()
			}).Should(BeTrue())
			switchHead()
			switchHead()
			Expect(errs.sent()).To(BeEmpty())
			// The close stops the compactor, so no try is in progress.
			closeDB(ctx)
			unpacked := files(data)
			open(ctx)
			Expect(values(ctx)).To(Equal(append(noise, -1)))
			holdWords(ctx, kept([2]int{2, cut}))
			Consistently(func() map[string]int64 { return files(data) }).
				Should(Equal(unpacked))
			Expect(errs.sent()).To(BeEmpty())
		})

		It("Should make no candidate of a segment that a part holds at an open with "+
			"a lower threshold", func(ctx SpecContext) {
			closeDB(ctx)
			gc = rewrite.GCConfig{Threshold: 0.9}
			open(ctx)
			old := sealed(ctx, data, telem.NewSeries(count(blocks)), last)
			deleteRange(ctx, data, 2, cut)
			switchHead()
			switchHead()
			Expect(files(data)).To(HaveKey(old))
			closeDB(ctx)
			gc = rewrite.GCConfig{}
			open(ctx)
			Consistently(func() map[string]int64 { return files(data) }).
				Should(HaveKey(old))
			Expect(values(ctx)).To(Equal(kept([2]int{2, cut})))
			Expect(errs.sent()).To(BeEmpty())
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
		old := sealed(ctx, data, telem.NewSeries(count(blocks)), last)
		dir := strconv.FormatUint(uint64(data), 10)
		f := MustSucceed(fs.Open(dir+"/"+old, os.O_RDWR))
		// The bytes are in the third block, which holds the live samples.
		MustSucceed(f.WriteAt([]byte{0xFF, 0xFF}, 140_000))
		Expect(f.Close()).To(Succeed())
		deleteRange(ctx, data, 0, 2<<13)
		Eventually(errs.sent).Should(ConsistOf(MatchError(ContainSubstring(
			"failed a block check, so it is not rewritten until the next open",
		))))
		deleteRange(ctx, data, 2<<13, 2<<13+10)
		Consistently(errs.sent).Should(HaveLen(1))
		Expect(files(data)).To(HaveKey(old))
		Expect(files(data)).To(HaveLen(2))
	})

	Context("With a file that fails a read", func() {
		var faulty *FaultyFS
		BeforeEach(func() {
			DeferCleanup(func() { faulty = nil })
		})
		BeforeEach(func() {
			faulty = WrapFaultyFS(xfs.NewMem())
			fs = faulty
		})

		It("Should keep the segment, report it once, and rewrite the later "+
			"candidates", func(ctx SpecContext) {
			old := sealed(ctx, data, telem.NewSeries(count(blocks)), last)
			strs := []string{
				strings.Repeat("a", 200<<10),
				strings.Repeat("b", 200<<10),
				"c",
			}
			write(ctx, text, telem.NewSeries(strs), 2<<22)
			write(ctx, text, telem.NewSeries([]string{"z"}), 3<<22)
			oldText := slices.Sorted(maps.Keys(files(text)))[0]
			dir := strconv.FormatUint(uint64(data), 10)
			faulty.SetOptions(WithFailReadAt(dir + "/" + old))
			done := replaced(text, oldText)
			deleteRange(ctx, data, 0, 2<<13)
			deleteRange(ctx, text, 2<<22, 2<<22+2)
			Eventually(done).Should(BeTrue())
			Eventually(errs.sent).Should(ConsistOf(SatisfyAll(
				MatchError(ErrFault),
				MatchError(ContainSubstring(
					"failed a read, so it is not rewritten until the next open",
				)),
			)))
			deleteRange(ctx, data, 2<<13, 2<<13+10)
			Consistently(errs.sent).Should(HaveLen(1))
			Expect(files(data)).To(HaveKey(old))
			faulty.SetOptions()
			Expect(samples(ctx, text)).To(Equal([][]byte{[]byte("c"), []byte("z")}))
		})
	})

	Context("With a file that fails to open", func() {
		var faulty *FaultyFS
		BeforeEach(func() {
			DeferCleanup(func() { faulty = nil })
		})
		BeforeEach(func() {
			faulty = WrapFaultyFS(xfs.NewMem())
			fs = faulty
		})

		It("Should report the segment once, rewrite the later candidates, and "+
			"rewrite the segment once its file opens", func(ctx SpecContext) {
			old := sealed(ctx, data, telem.NewSeries(count(blocks)), last)
			strs := []string{
				strings.Repeat("a", 200<<10),
				strings.Repeat("b", 200<<10),
				"c",
			}
			write(ctx, text, telem.NewSeries(strs), 2<<22)
			write(ctx, text, telem.NewSeries([]string{"z"}), 3<<22)
			oldText := slices.Sorted(maps.Keys(files(text)))[0]
			closeDB(ctx)
			dir := strconv.FormatUint(uint64(data), 10)
			faulty.SetOptions(WithFailOpen(dir + "/" + old))
			open(ctx)
			textDone := replaced(text, oldText)
			deleteRange(ctx, data, 0, 2<<13)
			deleteRange(ctx, text, 2<<22, 2<<22+2)
			Eventually(textDone).Should(BeTrue())
			Eventually(errs.sent).Should(ConsistOf(SatisfyAll(
				MatchError(ErrFault),
				MatchError(ContainSubstring("so a later pass tries it again")),
			)))
			deleteRange(ctx, data, 2<<13, 2<<13+10)
			Consistently(errs.sent).Should(HaveLen(1))
			Expect(files(data)).To(HaveKey(old))
			faulty.SetOptions()
			done := replaced(data, old)
			deleteRange(ctx, data, 2<<13+10, 2<<13+20)
			Eventually(done).Should(BeTrue())
			Expect(values(ctx)).To(Equal(append(count(blocks)[2<<13+20:], -1)))
			Expect(errs.sent()).To(HaveLen(1))
		})
	})

	Describe("Rate", func() {
		var base int
		BeforeEach(func() {
			fake = timetestutil.NewClock(time.Unix(1, 0))
			clock, gc = fake, rewrite.GCConfig{Rate: 1 << 20}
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
			Expect(errs.sent()).To(BeEmpty())
		})

		// all returns the key of each segment file of the clock and the text, by name.
		all := func() map[string]cesium.ChannelKey {
			GinkgoHelper()
			out := make(map[string]cesium.ChannelKey)
			for _, key := range []cesium.ChannelKey{idx, text} {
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
			write(ctx, text, telem.NewSeries(words(count(blocks))), 0)
			write(ctx, text, lastWord, 1<<22)
			deleteRange(ctx, text, 2, cut)
			closeDB(ctx)
			before := all()
			room.Store(math.MaxInt64)
			open(ctx)
			_, keys := rewrites(before, 2)
			Expect(keys).To(Equal([]cesium.ChannelKey{text, idx}))
			holdWords(ctx, kept([2]int{2, cut}))
			Expect(errs.sent()).To(BeEmpty())
		})

		It("Should free the space of a new delete before it encodes the next clock",
			func(ctx SpecContext) {
				for i := range 3 {
					write(ctx, text, telem.NewSeries(words(count(blocks))), i<<22)
				}
				write(ctx, text, lastWord, 3<<22)
				closeDB(ctx)
				before := all()
				room.Store(math.MaxInt64)
				open(ctx)
				Eventually(func() map[string]int64 { return files(idx) }).
					Should(HaveLen(5), "the first clock waits on the rate")
				deleteRange(ctx, text, 2, cut)
				_, keys := rewrites(before, 4)
				Expect(keys).To(Equal([]cesium.ChannelKey{idx, text, idx, idx}))
				Expect(errs.sent()).To(BeEmpty())
			})

		It("Should make a file that only encodes for each 4 MiB of Rate, and one that "+
			"frees space at once", func(ctx SpecContext) {
			base = fake.Pending()
			const segments = 3
			for i := range segments {
				write(ctx, text, telem.NewSeries(words(count(blocks))), i<<22)
				deleteRange(ctx, text, i<<22+2, i<<22+cut)
			}
			write(ctx, text, lastWord, segments<<22)
			closeDB(ctx)
			before := all()
			room.Store(math.MaxInt64)
			open(ctx)
			const step = 10 * time.Millisecond
			var took time.Duration
			// rewritten returns the time on the clock until each segment of key but the
			// last has a new file.
			rewritten := func(key cesium.ChannelKey) time.Duration {
				GinkgoHelper()
				Eventually(func() int {
					if fake.Pending() > base {
						fake.Advance(step)
						took += step
					}
					return lo.CountBy(lo.Keys(files(key)), func(f string) bool {
						_, ok := before[f]
						return ok
					})
				}).WithTimeout(time.Minute).WithPolling(time.Millisecond).
					Should(Equal(1))
				return took
			}
			// Rate is 1 MiB, so a file that only encodes counts as 4 seconds.
			Expect(rewritten(text)).To(BeNumerically("<", time.Second))
			Expect(rewritten(idx)).To(And(
				BeNumerically(">=", (segments-1)*4*time.Second),
				BeNumerically("<", segments*4*time.Second),
			))
			Expect(errs.sent()).To(BeEmpty())
		})

		It("Should write a clock that a delete cut once, as progressions", func(
			ctx SpecContext,
		) {
			write(ctx, text, telem.NewSeries(words(count(blocks))), 0)
			write(ctx, text, lastWord, 1<<22)
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{idx, text},
				nil,
				stamp(2).Range(stamp(2+1<<13)),
			)).To(Succeed())
			closeDB(ctx)
			before := all()
			room.Store(math.MaxInt64)
			open(ctx)
			names, keys := rewrites(before, 2)
			Expect(keys).To(Equal([]cesium.ChannelKey{idx, text}))
			Expect(files(idx)).To(HaveKeyWithValue(names[0], int64(65_540)))
			id := func(name string) uint64 {
				GinkgoHelper()
				hex := strings.TrimSuffix(name, ".seg")
				return MustSucceed(strconv.ParseUint(hex, 16, 64))
			}
			Expect(id(names[1])).To(Equal(id(names[0]) + 1))
			holdWords(ctx, kept([2]int{2, 2 + 1<<13}))
			Expect(errs.sent()).To(BeEmpty())
		})

		It("Should encode one clock in a pass that a new delete waits for", func(
			ctx SpecContext,
		) {
			for i := range 2 {
				write(ctx, text, telem.NewSeries(words(count(blocks))), i<<22)
			}
			write(ctx, text, lastWord, 2<<22)
			deleteRange(ctx, text, 2, cut)
			closeDB(ctx)
			before := all()
			room.Store(math.MaxInt64)
			open(ctx)
			Eventually(func() map[string]int64 { return files(text) }).
				Should(HaveLen(4), "the rewrite of the text waits on the rate")
			deleteRange(ctx, text, 1<<22+2, 1<<22+cut)
			_, keys := rewrites(before, 4)
			Expect(keys).To(Equal([]cesium.ChannelKey{text, idx, text, idx}))
			Expect(errs.sent()).To(BeEmpty())
		})

		It("Should free the space of a delete that comes during an encode with no "+
			"wait for the next one", func(ctx SpecContext) {
			for i := range 2 {
				write(ctx, text, telem.NewSeries(words(count(blocks))), i<<22)
			}
			write(ctx, text, lastWord, 2<<22)
			closeDB(ctx)
			clocks := len(files(idx))
			cutFile := slices.Min(slices.Collect(maps.Keys(files(text))))
			room.Store(math.MaxInt64)
			open(ctx)
			Eventually(func() map[string]int64 { return files(idx) }).
				Should(HaveLen(clocks+1), "the encode waits on the rate")
			deleteRange(ctx, text, 2, cut)
			const step = 10 * time.Millisecond
			var took time.Duration
			Eventually(func() map[string]int64 {
				if fake.Pending() > 0 {
					fake.Advance(step)
					took += step
				}
				return files(text)
			}).WithTimeout(time.Minute).WithPolling(time.Millisecond).
				ShouldNot(HaveKey(cutFile))
			// Rate is 1 MiB, so the next encode waits 4 seconds.
			Expect(took).To(BeNumerically("<", 2*time.Second))
			Expect(errs.sent()).To(BeEmpty())
		})

		It("Should encode a clock while deletes keep changing the one before it", func(
			ctx SpecContext,
		) {
			for i := range 2 {
				write(ctx, text, telem.NewSeries(words(count(blocks))), i<<22)
			}
			write(ctx, text, lastWord, 2<<22)
			closeDB(ctx)
			clocks := slices.Sorted(maps.Keys(files(idx)))
			room.Store(math.MaxInt64)
			open(ctx)
			next := 2
			Eventually(func() map[string]int64 {
				Expect(db.DeleteTimeRange(
					ctx,
					[]cesium.ChannelKey{idx, text},
					nil,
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
			Expect(errs.sent()).To(BeEmpty())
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
				cesium.WithGCConfig(rewrite.GCConfig{Rate: -1}),
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("gc_rate")),
			))
		})

		Context("Storage faults", func() {
			var faults *syncFaults
			BeforeEach(func() {
				DeferCleanup(func() { faults = nil })
			})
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
				return errs.sent()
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
				// The removal of the old clock file can start another pass, whose copy
				// stays until the clock advances and the log refuses it too.
				Eventually(func() map[string]int64 {
					failed()
					return files(data)
				}).Should(SatisfyAll(HaveLen(2), HaveKey(old)))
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
					// The restart reads the log as the failed sync left it.
					Expect(values(ctx)).To(Equal(append(count(n)[n/3:], -1)))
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
