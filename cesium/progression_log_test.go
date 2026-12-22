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
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Progressions on the pointer log", func() {
	var (
		mem       xfs.FS
		fs        countFS
		rate      telem.Size
		checked   bool
		db        *cesium.DB
		stop      func()
		errsMu    sync.Mutex
		errs      []error
		idx, data cesium.ChannelKey
	)
	BeforeEach(func() {
		DeferCleanup(func() { mem, fs, db, stop = nil, countFS{}, nil, nil })
	})
	open := func(ctx context.Context) {
		GinkgoHelper()
		opts := []cesium.Option{
			cesium.WithFS(fs),
			cesium.WithPointerLog(),
			heldIdentity(fs),
			cesium.WithGCConfig(cesium.GCConfig{Rate: rate}),
			cesium.WithErrorHandler(func(err error) {
				errsMu.Lock()
				defer errsMu.Unlock()
				errs = append(errs, err)
			}),
		}
		if checked {
			opts = append(opts, cesium.WithReadsChecked())
		}
		db = MustOpenContext(cesium.Open(ctx, "", opts...))
		stop = StartRun(db.Run)
	}
	reopen := func(ctx context.Context) {
		GinkgoHelper()
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		open(ctx)
	}
	reported := func() []error {
		errsMu.Lock()
		defer errsMu.Unlock()
		return slices.Clone(errs)
	}
	BeforeEach(func() {
		mem, rate, checked, errs = xfs.NewMem(), 1<<30, false, nil
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		fs = countFS{
			FS:      mem,
			counted: strconv.FormatUint(uint64(idx), 10),
			reads:   &atomic.Int64{},
			creates: &atomic.Int64{},
		}
	})
	JustBeforeEach(func(ctx SpecContext) {
		open(ctx)
	})
	// files returns the sizes of the segment files of key.
	files := func(key cesium.ChannelKey) func() []int64 {
		return func() []int64 {
			var out []int64
			for _, e := range MustSucceed(mem.List(strconv.FormatUint(uint64(key), 10))) {
				if strings.HasSuffix(e.Name(), ".seg") {
					out = append(out, e.Size())
				}
			}
			return out
		}
	}
	// fill writes stamps to the clock and their positions to data, per stamps a write,
	// and leaves the segments open.
	fill := func(ctx context.Context, stamps []telem.TimeStamp, per int) {
		GinkgoHelper()
		keys := []cesium.ChannelKey{idx, data}
		w := MustSucceed(db.OpenWriter(
			ctx,
			cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    stamps[0],
				Types:    testutil.Types(withIndex(idx, data, telem.Int64T)...),
			},
		))
		for i := 0; i < len(stamps); i += per {
			s := stamps[i:min(i+per, len(stamps))]
			values := make([]int64, len(s))
			for j := range values {
				values[j] = int64(i + j)
			}
			MustSucceed2(w.Write(ctx, telem.MultiFrame(
				keys,
				[]telem.Series{telem.NewSeries(s), telem.NewSeries(values)},
			), nil))
			MustSucceed2(w.Commit(ctx, nil))
		}
		Expect(w.Close(ctx)).To(Succeed())
	}
	// seal writes a last sample far past the span bound after stamps, whose writer
	// seals the segments of stamps.
	seal := func(ctx context.Context, stamps []telem.TimeStamp) {
		GinkgoHelper()
		keys := []cesium.ChannelKey{idx, data}
		last := stamps[len(stamps)-1] + (1<<22)*telem.SecondTS
		w := MustSucceed(db.OpenWriter(
			ctx,
			cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    last,
				Types:    testutil.Types(withIndex(idx, data, telem.Int64T)...),
			},
		))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			keys,
			[]telem.Series{
				telem.NewSeries([]telem.TimeStamp{last}),
				telem.NewSeries([]int64{-1}),
			},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	}
	// write writes stamps as fill does, and seals their segments.
	write := func(ctx context.Context, stamps []telem.TimeStamp, per int) {
		GinkgoHelper()
		fill(ctx, stamps, per)
		seal(ctx, stamps)
	}
	// read returns the stamps of the clock and the values of data in tr, with the
	// alignment of each series of data.
	read := func(ctx context.Context, tr telem.TimeRange) (
		stamps []telem.TimeStamp,
		values []int64,
		alignments []telem.Alignment,
	) {
		GinkgoHelper()
		fr := MustSucceed(db.Read(ctx, tr, idx, data))
		for _, s := range fr.Get(idx).Series {
			for i := range int(s.Len()) {
				stamps = append(stamps, s.ValueAt[telem.TimeStamp](i))
			}
		}
		for _, s := range fr.Get(data).Series {
			for i := range int(s.Len()) {
				values = append(values, s.ValueAt[int64](i))
			}
			alignments = append(alignments, s.Alignment)
		}
		return stamps, values, alignments
	}
	deleteData := func(ctx context.Context, tr telem.TimeRange) {
		GinkgoHelper()
		Expect(
			db.DeleteTimeRange(ctx, []cesium.ChannelKey{data}, nil, tr),
		).To(Succeed())
	}
	// driver returns the stamps of writes of 125 stamps 40 µs apart, with a gap before
	// each write.
	driver := func(writes int) []telem.TimeStamp {
		r := rand.New(rand.NewPCG(1, 2))
		out := make([]telem.TimeStamp, 0, 125*writes)
		x := telem.SecondTS
		for range writes {
			x += telem.TimeStamp(40_000 + 1 + r.Int64N(40_000))
			for range 125 {
				out = append(out, x)
				x += 40_000
			}
		}
		return out
	}
	// irregular returns 40,000 stamps at random gaps of up to 1 ms, which do not
	// encode.
	irregular := func() []telem.TimeStamp {
		r := rand.New(rand.NewPCG(3, 4))
		out := make([]telem.TimeStamp, 40_000)
		x := telem.SecondTS
		for i := range out {
			x += telem.TimeStamp(1 + r.Int64N(1_000_000))
			out[i] = x
		}
		return out
	}
	// encoded reports whether the clock holds a segment file of one block and its
	// trailer, which only version 2 gives a clock of the size of these specs.
	encoded := func() bool { return slices.Contains(files(idx)(), int64(65_540)) }

	for _, check := range []bool{false, true} {
		Describe(fmt.Sprintf("A regular clock, reads checked: %t", check), func() {
			var stamps []telem.TimeStamp
			// A rate of one byte a second holds off each encoding until a reopen raises
			// it.
			BeforeEach(func() { stamps, rate, checked = driver(400), 1, check })

			It("Should encode, and read, search, and cut as version 1 did", func(
				ctx SpecContext,
			) {
				write(ctx, stamps, 125)
				mid := stamps[1_000].Range(stamps[30_000])
				s1, v1, a1 := read(ctx, telem.TimeRangeMax)
				s2, v2, a2 := read(ctx, mid)
				Expect(v2[0]).To(BeEquivalentTo(1_000))
				Expect(encoded()).To(BeFalse())
				rate = 1 << 30
				reopen(ctx)
				Eventually(encoded).Should(BeTrue())
				s, v, a := read(ctx, telem.TimeRangeMax)
				Expect(s).To(Equal(s1))
				Expect(v).To(Equal(v1))
				Expect(a).To(Equal(a1))
				s, v, a = read(ctx, mid)
				Expect(s).To(Equal(s2))
				Expect(v).To(Equal(v2))
				Expect(a).To(Equal(a2))
				deleteData(ctx, stamps[20_010].Range(stamps[20_050]))
				want := make([]int64, 0, 60)
				for i := 20_000; i < 20_100; i++ {
					if i < 20_010 || i >= 20_050 {
						want = append(want, int64(i))
					}
				}
				_, v, _ = read(ctx, stamps[20_000].Range(stamps[20_100]))
				Expect(v).To(Equal(want))
				reopen(ctx)
				_, v, _ = read(ctx, stamps[20_000].Range(stamps[20_100]))
				Expect(v).To(Equal(want))
				Expect(reported()).To(BeEmpty())
			})

			It("Should encode a clock with a dead middle range, and read it as before",
				func(ctx SpecContext) {
					write(ctx, stamps, 125)
					dead := stamps[10_000].Range(stamps[30_000])
					Expect(
						db.DeleteTimeRange(
							ctx,
							[]cesium.ChannelKey{data, idx},
							nil,
							dead,
						),
					).
						To(Succeed())
					s1, v1, a1 := read(ctx, telem.TimeRangeMax)
					Expect(v1).To(HaveLen(len(stamps) - 20_000 + 1))
					rate = 1 << 30
					reopen(ctx)
					Eventually(encoded).Should(BeTrue())
					s, v, a := read(ctx, telem.TimeRangeMax)
					Expect(s).To(Equal(s1))
					Expect(v).To(Equal(v1))
					Expect(a).To(Equal(a1))
					_, v, _ = read(ctx, stamps[9_990].Range(stamps[30_010]))
					Expect(v).To(HaveLen(20))
					Expect(v[10]).To(BeEquivalentTo(30_000))
					Expect(reported()).To(BeEmpty())
				})

			It(
				"Should cut an encoded clock inside a progression, and unlink it once nothing "+
					"of it is live",
				func(ctx SpecContext) {
					write(ctx, stamps, 125)
					rate = 1 << 30
					reopen(ctx)
					Eventually(encoded).Should(BeTrue())
					keys := []cesium.ChannelKey{data, idx}
					cut := stamps[20_010].Range(stamps[20_050])
					Expect(db.DeleteTimeRange(ctx, keys, nil, cut)).To(Succeed())
					want := slices.Concat(stamps[20_000:20_010], stamps[20_050:20_100])
					around := stamps[20_000].Range(stamps[20_100])
					s, v, _ := read(ctx, around)
					Expect(s).To(Equal(want))
					Expect(v).To(HaveLen(60))
					Expect(v[10]).To(BeEquivalentTo(20_050))
					reopen(ctx)
					s, _, _ = read(ctx, around)
					Expect(s).To(Equal(want))
					whole := stamps[0].Range(stamps[len(stamps)-1] + 1)
					Expect(db.DeleteTimeRange(ctx, keys, nil, whole)).To(Succeed())
					Eventually(files(idx)).Should(Equal([]int64{8}))
					_, v, _ = read(ctx, telem.TimeRangeMax)
					Expect(v).To(Equal([]int64{-1}))
					Expect(reported()).To(BeEmpty())
				},
			)
		})
	}

	It("Should keep an irregular clock at version 1, and read it no more after a "+
		"reopen", func(ctx SpecContext) {
		stamps := irregular()
		write(ctx, stamps, 1_000)
		// The pass at open tries the sealed clock before the pass of the delete, which
		// pads the 20,000 live samples of data to 3 blocks.
		reopen(ctx)
		deleteData(ctx, stamps[0].Range(stamps[20_000]))
		Eventually(files(data)).Should(ContainElement(int64(196_620)))
		before := files(idx)()
		Expect(before).To(ConsistOf(int64(320_016), int64(8)), "the try left no file")
		reopen(ctx)
		// The delete searches the clock, so the count starts after it. The pass of the
		// delete then pads the 1,000 live samples of data to one block.
		deleteData(ctx, stamps[20_000].Range(stamps[39_000]))
		fs.reads.Store(0)
		Eventually(files(data)).Should(ContainElement(int64(65_540)))
		Expect(fs.reads.Load()).To(BeZero())
		Expect(files(idx)()).To(Equal(before))
		Expect(reported()).To(BeEmpty())
	})

	// writeHalf writes the stamps of irregular, deletes the middle half of them from
	// both channels, and seals their segments. It returns the stamps. The delete comes
	// before the seal, so no try sees the whole clock.
	writeHalf := func(ctx context.Context) []telem.TimeStamp {
		GinkgoHelper()
		stamps := irregular()
		fill(ctx, stamps, 1_000)
		dead := stamps[10_000].Range(stamps[30_000])
		Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{data, idx}, nil, dead)).
			To(Succeed())
		seal(ctx, stamps)
		return stamps
	}

	It("Should free the dead half of an irregular clock with a version 1 copy", func(
		ctx SpecContext,
	) {
		writeHalf(ctx)
		s1, v1, a1 := read(ctx, telem.TimeRangeMax)
		Expect(v1).To(HaveLen(20_000 + 1))
		Eventually(files(idx)).Should(ConsistOf(int64(196_620), int64(8)),
			"20,000 live stamps padded to 3 blocks")
		s, v, a := read(ctx, telem.TimeRangeMax)
		Expect(s).To(Equal(s1))
		Expect(v).To(Equal(v1))
		Expect(a).To(Equal(a1))
		reopen(ctx)
		s, v, a = read(ctx, telem.TimeRangeMax)
		Expect(s).To(Equal(s1))
		Expect(v).To(Equal(v1))
		Expect(a).To(Equal(a1))
		Expect(reported()).To(BeEmpty())
	})

	It(
		"Should try the version 1 copy of an irregular clock once, and never again",
		func(
			ctx SpecContext,
		) {
			stamps := writeHalf(ctx)
			kept := ConsistOf(int64(196_620), int64(8))
			Eventually(files(idx)).Should(kept)
			// The signal of a small delete starts a pass that tries the copy. The
			// writers created 2 files, and the compactor a try, the copy, and a try of
			// the copy.
			deleteData(ctx, stamps[0].Range(stamps[10]))
			Eventually(fs.creates.Load).Should(BeEquivalentTo(5))
			Eventually(files(idx)).Should(kept, "the last try left no file")
			reopen(ctx)
			// The second pass starts after the first one ends, with any try in it.
			deleteData(ctx, stamps[10].Range(stamps[5_000]))
			Eventually(files(data)).Should(ContainElement(int64(131_080)))
			deleteData(ctx, stamps[5_000].Range(stamps[39_000]))
			Eventually(files(data)).Should(ContainElement(int64(65_540)))
			Expect(fs.creates.Load()).To(BeEquivalentTo(5))
			Expect(files(idx)()).To(kept)
			Expect(reported()).To(BeEmpty())
		},
	)
})
