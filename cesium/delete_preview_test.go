// Copyright 2027 Synnax Labs, Inc.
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
	"math"
	"math/rand/v2"
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/rewrite"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("PreviewDelete", func() {
	const blockSize = 8 * blockSamples
	var r *usageRoot
	BeforeEach(func(ctx SpecContext) {
		// The preview cannot know what packing saves, so with no room to encode, and
		// with samples that no method shrinks, each copy is raw.
		r = createUsageRoot(ctx, xfs.NewMem(),
			cesium.WithRewriteRoom(func() telem.Size { return 0 }))
	})

	stored := func(ctx context.Context) (size telem.Size) {
		GinkgoHelper()
		keys := lo.Map(
			MustSucceed(r.db.Keys()),
			func(k cesium.StoredKey, _ int) cesium.ChannelKey { return k.Key },
		)
		for _, u := range r.usage(ctx, keys).Channels {
			size += u.Size
		}
		return size
	}

	type span struct{ first, end int }

	// check returns the preview of a delete of spans from keys, and checks that the
	// delete takes and frees that much. The size can be off by some block checksums,
	// which lie between the samples of a file.
	check := func(
		ctx SpecContext,
		keys []cesium.ChannelKey,
		spans ...span,
	) cesium.DeletePreview {
		GinkgoHelper()
		trs := make([]telem.TimeRange, len(spans))
		for i, s := range spans {
			trs[i] = secondsRange(s.first, s.end)
		}
		clocks := MustSucceed(r.db.Clocks(
			ctx, keys, secondsRange(spans[0].first, spans[len(spans)-1].end),
		))
		size, files := stored(ctx), r.fileSize()
		p := MustSucceed(r.db.PreviewDelete(ctx, keys, clocks, trs, trs))
		Expect(stored(ctx)).To(Equal(size))
		Expect(r.fileSize()).To(Equal(files))
		var in telem.Size
		for _, n := range p.Inside {
			in += n
		}
		Expect(in).To(Equal(p.Size))
		// With a delete for each span, a rewrite between two of them can free less.
		Expect(r.db.DeleteTimeRange(ctx, keys, clocks, trs...)).To(Succeed())
		Expect(stored(ctx)).To(BeNumerically("~", size-p.Size, 100))
		freed := Equal(files - p.Freed)
		Eventually(func() telem.Size { return r.fileSize() }).Should(freed)
		if p.Freed == 0 {
			Consistently(func() telem.Size { return r.fileSize() }).Should(freed)
		}
		return p
	}

	DescribeTable("Should return what the delete takes and frees for",
		func(
			ctx SpecContext,
			samples int,
			spans []span,
			size, freed int,
		) {
			r.write(ctx, 0, samples, usageIndex, usageInt)
			p := check(ctx, []cesium.ChannelKey{usageInt}, spans...)
			Expect(p.Size).To(BeNumerically("~", size, 32))
			Expect(p.Freed).To(BeNumerically("~", freed, 32))
		},
		Entry("all of a file", 1_000, []span{{0, 1_000}}, 8_000, 8_000),
		Entry("a time range with no samples", 1_000, []span{{2_000, 3_000}}, 0, 0),
		Entry("a part of a file of less than one block", 1_000, []span{{0, 500}},
			4_000, 0),
		Entry("the end of a file", 4*blockSamples,
			[]span{{2 * blockSamples, 4 * blockSamples}}, 2*blockSize, 2*blockSize),
		Entry("the middle of a file", 4*blockSamples,
			[]span{{blockSamples, 3 * blockSamples}}, 2*blockSize, 2*blockSize),
		Entry("too little of a file for a rewrite", 10*blockSamples,
			[]span{{0, blockSamples}}, blockSize, 0),
		Entry("two parts of a file that only together are enough for a rewrite",
			10*blockSamples,
			[]span{
				{0, 3 * blockSamples / 2},
				{5 * blockSamples, 13 * blockSamples / 2},
			}, 3*blockSize, 3*blockSize),
	)

	It("Should add up the files that a delete reaches", func(ctx SpecContext) {
		for i := range 3 {
			r.write(ctx, i*farAhead, 1_000, usageIndex, usageInt)
		}
		p := check(
			ctx,
			[]cesium.ChannelKey{usageIndex, usageInt},
			span{0, farAhead + 500},
		)
		Expect(p.Size).To(BeNumerically("~", 24_000, 32))
		Expect(p.Freed).To(Equal(telem.Size(16_000)))
	})

	It("Should count as freed what earlier deletes left in the file", func(
		ctx SpecContext,
	) {
		r.write(ctx, 0, 10*blockSamples, usageIndex, usageInt)
		r.delete(ctx, 0, blockSamples, usageInt)
		p := check(
			ctx,
			[]cesium.ChannelKey{usageInt},
			span{blockSamples, 3 * blockSamples},
		)
		Expect(p.Size).To(BeNumerically("~", 2*blockSize, 32))
		Expect(p.Freed).To(BeNumerically("~", 3*blockSize, 32))
	})

	DescribeTable("Should return what the delete takes and frees of",
		func(ctx SpecContext, key cesium.ChannelKey, samples int) {
			r.write(ctx, 0, samples, usageIndex, key)
			p := check(ctx, []cesium.ChannelKey{key}, span{samples / 2, samples})
			Expect(p.Freed).To(BeNumerically(">", 0))
		},
		Entry("strings", usageString, 4*blockSamples),
		Entry("video", usageVideo, 400),
	)

	// expectAgreement checks previews of random deletes between random writes, in the
	// order that key gives. It calls between before each delete.
	expectAgreement := func(ctx SpecContext, key int, between func()) {
		GinkgoHelper()
		var (
			rng    = rand.New(rand.NewPCG(uint64(key), 1))
			next   = 0
			groups = [][]cesium.ChannelKey{
				{usageIndex, usageVideo}, {usageAlone, usageAlone2}, {usageAlone},
			}
			deletes = append(
				slices.Clone(groups),
				[]cesium.ChannelKey{usageVideo},
				[]cesium.ChannelKey{usageAlone2},
			)
		)
		for range 12 {
			for range 1 + rng.IntN(3) {
				n := 1 + rng.IntN(500)
				r.write(ctx, next, n, groups[rng.IntN(len(groups))]...)
				if next += n; rng.IntN(3) == 0 {
					next += farAhead
				}
			}
			if rng.IntN(2) == 0 {
				between()
			}
			var spans []span
			for at := rng.IntN(next); at < next && len(spans) < 3; {
				end := at + 1 + rng.IntN(next-at)
				spans = append(spans, span{at, end})
				at = end + rng.IntN(next)
			}
			check(ctx, deletes[rng.IntN(len(deletes))], spans...)
		}
	}
	for key := range Sweep(8, 200) {
		It(fmt.Sprintf("Should agree with random deletes, key %d", key), func(
			ctx SpecContext,
		) {
			expectAgreement(ctx, key, func() {})
		})

		It(fmt.Sprintf("Should agree with random deletes over parts, key %d", key),
			func(ctx SpecContext) {
				var (
					start = time.Date(
						2026,
						time.November,
						1,
						0,
						0,
						0,
						0,
						time.UTC,
					)
					clock       = timetestutil.NewClock(start)
					watch, head = watchHeads()
				)
				r = createUsageRoot(
					ctx,
					xfs.NewMem(),
					watch,
					cesium.WithClock(clock),
					cesium.WithPartSize(telem.Byte),
					// A rewrite that has to wait for its rate waits for clock.
					cesium.WithGCConfig(rewrite.GCConfig{Rate: math.MaxInt64}),
				)
				expectAgreement(ctx, key, func() { switchTwice(clock, head) })
			})
	}

	It("Should free the packed file of a clock only with its last stamp", func(
		ctx SpecContext,
	) {
		r = createUsageRoot(ctx, xfs.NewMem())
		r.write(ctx, 0, 4*blockSamples, usageIndex)
		r.write(ctx, farAhead, 1, usageIndex)
		Eventually(func() telem.Size { return r.fileSize() }).
			Should(BeNumerically("<", 2*blockSize))
		file, keys := r.fileSize()-8, []cesium.ChannelKey{usageIndex}
		p := MustSucceed(r.db.PreviewDelete(
			ctx, keys, nil, []telem.TimeRange{secondsRange(0, 3*blockSamples)}, nil,
		))
		Expect(p.Size).To(BeNumerically("~", file*3/4, 1))
		Expect(p.Freed).To(BeZero())
		r.delete(ctx, 0, 3*blockSamples, usageIndex)
		Consistently(func() telem.Size { return r.fileSize() }).Should(Equal(file + 8))
		p = check(ctx, keys, span{0, farAhead})
		Expect(p.Size).To(Equal(file))
		Expect(p.Freed).To(Equal(file))
	})

	Describe("A clock with no channel", func() {
		It("Should take the stamps that no other channel uses", func(ctx SpecContext) {
			r.write(ctx, 0, 1_000, usageAlone, usageAlone2)
			r.write(ctx, 5_000, 1_000, usageAlone)
			r.write(ctx, farAhead, 1_000, usageAlone)
			p := check(ctx, []cesium.ChannelKey{usageAlone}, span{0, 2 * farAhead})
			Expect(p.Size).To(Equal(telem.Size(40_000)))
			// The first file of the clock keeps the stamps of the other channel.
			Expect(p.Freed).To(Equal(telem.Size(32_000)))
		})

		It("Should leave the stamps that the channels do not use", func(
			ctx SpecContext,
		) {
			r.write(ctx, 0, 1_000, usageAlone)
			r.write(ctx, 5_000, 1_000, usageAlone)
			keys, tr := []cesium.ChannelKey{usageAlone}, secondsRange(0, 1_000)
			clocks := MustSucceed(r.db.Clocks(ctx, keys, tr))
			Expect(clocks).To(HaveLen(1))
			Expect(r.db.DeleteTimeRange(ctx, keys, nil, tr)).To(Succeed())
			size := stored(ctx)
			Expect(r.db.PreviewDelete(ctx, keys, clocks, []telem.TimeRange{tr}, nil)).
				To(HaveField("Size", BeZero()))
			Expect(r.db.DeleteTimeRange(ctx, keys, clocks, tr)).To(Succeed())
			Expect(stored(ctx)).To(Equal(size))
		})

		It("Should take the stamps of two channels in one delete", func(
			ctx SpecContext,
		) {
			r.write(ctx, 0, 1_000, usageAlone, usageAlone2)
			p := check(
				ctx,
				[]cesium.ChannelKey{usageAlone, usageAlone2},
				span{0, 1_000},
			)
			Expect(p.Size).To(Equal(telem.Size(24_000)))
			Expect(p.Freed).To(Equal(telem.Size(24_000)))
		})
	})

	It("Should leave out what a rewrite that waits frees without the delete", func(
		ctx SpecContext,
	) {
		// A rewrite waits for clock, which never moves, to keep to its rate.
		clock := timetestutil.NewClock(
			time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC),
		)
		r = createUsageRoot(ctx, xfs.NewMem(), cesium.WithClock(clock))
		r.write(ctx, 0, 4*blockSamples, usageAlone)
		r.write(ctx, farAhead, 1, usageAlone)
		size := r.fileSize(usageAlone)
		r.delete(ctx, 0, 2*blockSamples, usageAlone)
		p := MustSucceed(r.db.PreviewDelete(
			ctx,
			[]cesium.ChannelKey{usageAlone},
			nil,
			[]telem.TimeRange{secondsRange(2*blockSamples, 3*blockSamples)},
			nil,
		))
		Expect(p.Size).To(BeNumerically("~", blockSize, 4))
		Expect(p.Freed).To(BeNumerically("~", blockSize, 4))
		Expect(r.fileSize(usageAlone)).To(Equal(size))
	})

	It("Should return what a delete beside a recording takes and frees", func(
		ctx SpecContext,
	) {
		w := r.open(ctx, 0, usageIndex, usageInt)
		// The rest of the last block has space for the samples after the delete.
		samples := 4*blockSamples - 10
		r.commit(ctx, w, 0, samples, usageIndex, usageInt)
		// A delete keeps the samples of a recording that are not durable yet.
		Expect(w.Sync(ctx)).To(Succeed())
		tr := secondsRange(0, 2*blockSamples)
		p := MustSucceed(r.db.PreviewDelete(
			ctx, []cesium.ChannelKey{usageInt}, nil, []telem.TimeRange{tr}, nil,
		))
		file := r.fileSize(usageInt)
		Expect(p.Freed).To(BeNumerically("~", 2*blockSize, 100))
		r.delete(ctx, 0, 2*blockSamples, usageInt)
		// The writer seals the file at its next Sync.
		r.commit(ctx, w, samples, 1, usageIndex, usageInt)
		Expect(w.Sync(ctx)).To(Succeed())
		Eventually(func() telem.Size { return r.fileSize(usageInt) }).
			Should(Equal(file - p.Freed))
		Expect(w.Close(ctx)).To(Succeed())
	})

	// writeOldFile leaves 1,000 seconds after each write.
	const second, end = 4_096 * 1_001, 4_097 * 1_001
	DescribeTable("Should free an old data file only when the delete takes its last "+
		"sample",
		func(ctx SpecContext, first span, size telem.Size) {
			// One segment holds the records of at most 4096 writes.
			writes := make([]int, 4_096, 4_097)
			for i := range writes {
				writes[i] = 1
			}
			fs := xfs.NewMem()
			writeOldFile(fs, append(writes, 50)...)
			r = createUsageRoot(ctx, fs)
			keys := []cesium.ChannelKey{usageIndex}
			Expect(check(ctx, keys, first)).To(Equal(cesium.DeletePreview{
				Size: size, Inside: []telem.Size{size},
			}))
			all, rest := telem.Size(8*(4_096+50)), 8*(4_096+50)-size
			Expect(check(ctx, keys, span{0, end})).To(Equal(cesium.DeletePreview{
				Size: rest, Freed: all, Inside: []telem.Size{rest},
			}))
		},
		Entry("in the second segment", span{0, second}, telem.Size(8*4_096)),
		Entry("in the first segment", span{second, end}, telem.Size(8*50)),
	)

	It("Should return for many channels what it returns for one with samples", func(
		ctx SpecContext,
	) {
		r.write(ctx, 0, 4*blockSamples, usageIndex, usageInt)
		keys := []cesium.ChannelKey{usageInt}
		trs := []telem.TimeRange{secondsRange(0, 2*blockSamples)}
		inside := []telem.TimeRange{
			secondsRange(0, 100),
			secondsRange(50, 9*blockSamples),
		}
		one := MustSucceed(r.db.PreviewDelete(ctx, keys, nil, trs, inside))
		Expect(one.Inside[0]).To(BeNumerically("~", 800, 8))
		Expect(one.Inside[1]).To(BeNumerically("~", 2*blockSize-400, 16))
		many := make([]cesium.ChannelKey, 100)
		for i := range many {
			many[i] = 1_000 + cesium.ChannelKey(i)
		}
		many[50] = usageInt
		Expect(r.db.PreviewDelete(ctx, many, nil, trs, inside)).To(Equal(one))
	})

	It("Should take nothing with no time range", func(ctx SpecContext) {
		r.write(ctx, 0, 100, usageIndex, usageInt)
		Expect(r.db.PreviewDelete(
			ctx,
			[]cesium.ChannelKey{usageInt},
			nil,
			nil,
			[]telem.TimeRange{telem.TimeRangeMax},
		)).To(Equal(cesium.DeletePreview{Inside: []telem.Size{0}}))
	})

	It("Should fail when it cannot read a part that can hold samples", func(
		ctx SpecContext,
	) {
		p := createPartRoot(ctx)
		p.reopen(ctx)
		p.fail(".part")
		whole := []telem.TimeRange{telem.TimeRangeMax}
		Expect(
			p.db.PreviewDelete(ctx, []cesium.ChannelKey{2}, nil, whole, nil),
		).Error().
			To(MatchError(cesium.ErrPartReadFailed))
		Expect(p.db.PreviewDelete(ctx, []cesium.ChannelKey{4}, nil, whole, nil)).
			To(Equal(cesium.DeletePreview{Inside: []telem.Size{}}))
	})

	It("Should fail for a channel whose folder Open skipped", func(ctx SpecContext) {
		fs := xfs.NewMem()
		bad := MustSucceed(fs.Sub("999999"))
		Expect(xfs.WriteFile(bad, "meta.json", nil)).To(Succeed())
		r = createUsageRoot(ctx, fs)
		Expect(r.db.PreviewDelete(
			ctx,
			[]cesium.ChannelKey{999999},
			nil,
			[]telem.TimeRange{telem.TimeRangeMax},
			nil,
		)).Error().To(MatchError(cesium.ErrMetaInvalid))
	})

	It("Should return the errors of a delete", func(ctx SpecContext) {
		keys := []cesium.ChannelKey{usageInt}
		whole := []telem.TimeRange{telem.TimeRangeMax}
		wrong := []telem.TimeRange{{Start: 2, End: 1}}
		Expect(r.db.PreviewDelete(ctx, keys, nil, wrong, nil)).Error().
			To(MatchError(validate.ErrValidation))
		Expect(r.db.PreviewDelete(ctx, keys, nil, whole, wrong)).Error().
			To(MatchError(validate.ErrValidation))
		r.close(ctx)
		Expect(r.db.PreviewDelete(ctx, keys, nil, whole, nil)).Error().
			To(MatchError(cesium.ErrDBClosed))
	})
})
