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
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Chunks of a variable type", func() {
	const second = telem.SecondTS
	var idx, text, number cesium.ChannelKey
	BeforeEach(func() {
		idx, text, number = GenerateChannelKey(), GenerateChannelKey(),
			GenerateChannelKey()
	})
	// open opens a DB with a text and a number channel on one clock. Each of batches is
	// a stretch of samples of its own, one per stamp in seconds, whose text has the
	// size of the stamp in sizes and starts with the count of the sample.
	open := func(
		ctx context.Context,
		sizes map[telem.TimeStamp]int,
		batches [][]telem.TimeStamp,
		opts ...cesium.Option,
	) (*cesium.DB, []string) {
		GinkgoHelper()
		db := mustOpenDBOnFS(ctx, xfs.NewMem(), opts...)
		chs := slices.Concat(
			withIndex(idx, text, telem.StringT),
			withIndex(idx, number, telem.Int64T)[1:],
		)
		var all []string
		for _, batch := range batches {
			var (
				stamps  = make([]telem.TimeStamp, len(batch))
				texts   = make([]string, len(batch))
				numbers = make([]int64, len(batch))
			)
			for i, at := range batch {
				head := fmt.Sprintf("%d,", len(all))
				stamps[i], numbers[i] = at*second, int64(len(all))
				texts[i] = head + strings.Repeat("a", max(0, sizes[at]-len(head)))
				all = append(all, texts[i])
			}
			Expect(write(ctx, db, stamps[0], telem.MultiFrame(
				[]cesium.ChannelKey{idx, text, number},
				[]telem.Series{
					telem.NewSeries(stamps),
					telem.NewSeries(texts),
					telem.NewSeries(numbers),
				},
			), chs...)).To(Succeed())
		}
		return db, all
	}
	// textsOf returns the texts of fr in time order.
	textsOf := func(fr cesium.Frame) (out []string) {
		for _, s := range fr.Get(text).Series {
			out = append(out, s.Unmarshal[string]()...)
		}
		return out
	}
	// counts returns the number of samples of key in each of chunks.
	counts := func(key cesium.ChannelKey, chunks []cesium.Frame) (out []int) {
		for _, fr := range chunks {
			out = append(out, int(fr.Get(key).Len()))
		}
		return out
	}
	// auto reads keys in chunks of AutoSpan.
	auto := func(
		ctx context.Context,
		db *cesium.DB,
		prev bool,
		cfg cesium.IteratorConfig,
	) (chunks []cesium.Frame) {
		GinkgoHelper()
		cfg.Bounds = telem.TimeRangeMax
		iter := MustOpen(db.OpenIterator(cfg))
		seek, move := iter.SeekFirst, iter.Next
		if prev {
			seek, move = iter.SeekLast, iter.Prev
		}
		Expect(seek(ctx)).To(BeTrue())
		for move(ctx, cesium.AutoSpan) {
			chunks = append(chunks, iter.Value())
		}
		Expect(iter.Error()).ToNot(HaveOccurred())
		if prev {
			slices.Reverse(chunks)
		}
		return chunks
	}
	join := func(chunks []cesium.Frame) (out []string) {
		for _, fr := range chunks {
			out = append(out, textsOf(fr)...)
		}
		return out
	}
	stretches := [][]telem.TimeStamp{{1, 2, 3, 4, 5}, {11, 12, 13}, {21, 22, 23, 24}}
	even := make(map[telem.TimeStamp]int)
	for _, at := range slices.Concat(stretches...) {
		even[at] = 96
	}

	DescribeTable(
		"Should hold at most the bytes, and return each sample once",
		func(ctx SpecContext, size telem.Size, prev bool, expected []int) {
			db, all := open(ctx, even, stretches, cesium.WithChunkBytes(size))
			chunks := auto(ctx, db, prev, cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{text},
			})
			Expect(join(chunks)).To(Equal(all))
			Expect(counts(text, chunks)).To(Equal(expected))
		},
		Entry("forward, two samples a chunk", 250*telem.Byte, false,
			[]int{2, 2, 2, 2, 2, 2}),
		Entry("forward, over two stretches", 700*telem.Byte, false, []int{7, 5}),
		Entry("forward, exactly two samples", 200*telem.Byte, false,
			[]int{2, 2, 2, 2, 2, 2}),
		Entry("forward, less than a sample", 10*telem.Byte, false,
			slices.Repeat([]int{1}, 12)),
		Entry("forward, all", telem.Megabyte, false, []int{12}),
		Entry("backward, two samples a chunk", 250*telem.Byte, true,
			[]int{2, 2, 2, 2, 2, 2}),
		Entry("backward, over two stretches", 750*telem.Byte, true, []int{5, 7}),
		Entry("backward, less than a sample", 10*telem.Byte, true,
			slices.Repeat([]int{1}, 12)),
		Entry("backward, all", telem.Megabyte, true, []int{12}),
	)

	DescribeTable(
		"Should give a sample larger than the bytes a chunk of its own",
		func(ctx SpecContext, prev bool) {
			db, all := open(
				ctx,
				map[telem.TimeStamp]int{1: 20, 2: 20, 3: 200_000, 4: 20, 5: 20},
				[][]telem.TimeStamp{{1, 2, 3, 4, 5}},
				cesium.WithChunkBytes(100*telem.Byte),
			)
			chunks := auto(ctx, db, prev, cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{text},
			})
			Expect(join(chunks)).To(Equal(all))
			Expect(counts(text, chunks)).To(ContainElement(1))
			Expect(len(chunks)).To(BeNumerically("<=", 4))
		},
		Entry("forward", false),
		Entry("backward", true),
	)

	DescribeTable(
		"Should end the chunks of the channels of one clock together",
		func(ctx SpecContext, prev bool) {
			db, all := open(ctx, even, stretches, cesium.WithChunkBytes(250*telem.Byte))
			chunks := auto(ctx, db, prev, cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{text, number},
				Timed:    []cesium.ChannelKey{text, number},
			})
			Expect(join(chunks)).To(Equal(all))
			expected := []int{2, 2, 2, 2, 2, 2}
			Expect(counts(text, chunks)).To(Equal(expected))
			Expect(counts(number, chunks)).To(Equal(expected))
			Expect(counts(idx, chunks)).To(Equal(expected))
		},
		Entry("forward", false),
		Entry("backward", true),
	)

	DescribeTable(
		"Should cut a fixed span to the bytes",
		func(ctx SpecContext, prev bool) {
			db, all := open(ctx, even, stretches, cesium.WithChunkBytes(250*telem.Byte))
			iter := MustOpen(db.OpenIterator(cesium.IteratorConfig{
				Bounds:   (1 * second).Range(25 * second),
				Channels: []cesium.ChannelKey{text, number},
			}))
			var chunks []cesium.Frame
			emit := func(fr cesium.Frame) error {
				chunks = append(chunks, fr)
				return nil
			}
			seek, stream := iter.SeekFirst, iter.NextChunks
			if prev {
				seek, stream = iter.SeekLast, iter.PrevChunks
			}
			Expect(seek(ctx)).To(BeTrue())
			Expect(stream(ctx, telem.TimeSpanMax, emit)).To(BeTrue())
			Expect(join(chunks)).To(Equal(all))
			Expect(counts(number, chunks)).To(Equal(counts(text, chunks)))
			Expect(slices.Max(counts(text, chunks))).To(Equal(2))
		},
		Entry("forward", false),
		Entry("backward", true),
	)

	DescribeTable(
		"Should find each sample of a large range by its position",
		func(ctx SpecContext, opts ...cesium.Option) {
			var (
				stamps []telem.TimeStamp
				sizes  = make(map[telem.TimeStamp]int)
			)
			for i := range 3_000 {
				at := telem.TimeStamp(i + 1)
				stamps, sizes[at] = append(stamps, at), i*37%400
				if i%700 == 5 {
					sizes[at] = 150_000
				}
			}
			db, all := open(ctx, sizes, [][]telem.TimeStamp{stamps}, opts...)
			for i := 0; i < len(all); i += Sweep(41, 1) {
				n := min(1+i%5, len(all)-i)
				tr := stamps[i] * second
				fr := MustSucceed(db.Read(
					ctx,
					tr.SpanRange(telem.TimeSpan(n)*telem.Second),
					text,
				))
				Expect(textsOf(fr)).To(Equal(all[i:i+n]), "sample %d", i)
			}
		},
		Entry("without read checks"),
		Entry("with read checks", cesium.WithReadsChecked()),
	)
})
