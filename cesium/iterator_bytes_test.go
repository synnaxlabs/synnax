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
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/place"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap/zapcore"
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
		if cfg.Bounds == (telem.TimeRange{}) {
			cfg.Bounds = telem.TimeRangeMax
		}
		iter := MustOpen(db.OpenIterator(cfg))
		seek, move := iter.SeekFirst, iter.Next
		if prev {
			seek, move = iter.SeekLast, iter.Prev
		}
		Expect(seek(ctx)).To(BeTrue())
		for move(ctx, cesium.AutoSpan) {
			chunks = append(chunks, iter.Value())
		}
		Expect(iter.Error()).To(Succeed())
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
			db, all := open(ctx, even, stretches, cesium.WithChunkSize(int64(size/8)))
			chunks := auto(ctx, db, prev, cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{text},
			})
			Expect(join(chunks)).To(Equal(all))
			Expect(counts(text, chunks)).To(Equal(expected))
		},
		Entry("forward, two samples a chunk", 248*telem.Byte, false,
			[]int{2, 2, 2, 2, 2, 2}),
		Entry("forward, over two stretches", 704*telem.Byte, false, []int{7, 5}),
		Entry("forward, exactly two samples", 200*telem.Byte, false,
			[]int{2, 2, 2, 2, 2, 2}),
		Entry("forward, less than a sample", 8*telem.Byte, false,
			slices.Repeat([]int{1}, 12)),
		Entry("forward, all", telem.Megabyte, false, []int{12}),
		Entry("backward, two samples a chunk", 248*telem.Byte, true,
			[]int{2, 2, 2, 2, 2, 2}),
		Entry("backward, over two stretches", 752*telem.Byte, true, []int{5, 7}),
		Entry("backward, less than a sample", 8*telem.Byte, true,
			slices.Repeat([]int{1}, 12)),
		Entry("backward, all", telem.Megabyte, true, []int{12}),
	)

	DescribeTable("Should read the texts of a span beside the numbers", func(
		ctx SpecContext,
		bounds telem.TimeRange,
		move func(context.Context, *cesium.Iterator) bool,
		first, last int64,
	) {
		db, all := open(ctx, even, stretches)
		iter := MustOpen(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   bounds,
			Channels: []cesium.ChannelKey{text, number},
		}))
		Expect(move(ctx, iter)).To(BeTrue())
		Expect(textsOf(iter.Value())).To(Equal(all[first : last+1]))
		numbers := make([]int64, 0, last-first+1)
		for value := first; value <= last; value++ {
			numbers = append(numbers, value)
		}
		Expect(int64s(iter.Value(), number)).To(Equal(numbers))
	},
		Entry("forward, all", telem.TimeRangeMax,
			func(ctx context.Context, i *cesium.Iterator) bool {
				return i.SeekFirst(ctx) && i.Next(ctx, telem.TimeSpanMax)
			}, int64(0), int64(11)),
		Entry("backward, all", telem.TimeRangeMax,
			func(ctx context.Context, i *cesium.Iterator) bool {
				return i.SeekLast(ctx) && i.Prev(ctx, telem.TimeSpanMax)
			}, int64(0), int64(11)),
		Entry("in bounds inside a stretch", (2*second).Range(5*second),
			func(ctx context.Context, i *cesium.Iterator) bool {
				return i.SeekFirst(ctx) && i.Next(ctx, telem.TimeSpanMax)
			}, int64(1), int64(3)),
		Entry("from a seek", telem.TimeRangeMax,
			func(ctx context.Context, i *cesium.Iterator) bool {
				return i.SeekGE(ctx, 22*second) && i.Next(ctx, 2*telem.Second)
			}, int64(9), int64(10)),
	)

	DescribeTable(
		"Should give a sample larger than the bytes a chunk of its own",
		func(ctx SpecContext, prev bool) {
			db, all := open(
				ctx,
				map[telem.TimeStamp]int{1: 20, 2: 20, 3: 200_000, 4: 20, 5: 20},
				[][]telem.TimeStamp{{1, 2, 3, 4, 5}},
				cesium.WithChunkSize(13),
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
			db, all := open(ctx, even, stretches, cesium.WithChunkSize(31))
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
			db, all := open(ctx, even, stretches, cesium.WithChunkSize(31))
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
				stamps = make([]telem.TimeStamp, 0, 3_000)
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

	// store writes a stretch of values of key at the stamps of seconds on clock.
	store := func(
		ctx context.Context,
		db *cesium.DB,
		clock, key cesium.ChannelKey,
		values telem.Series,
		seconds ...telem.TimeStamp,
	) {
		GinkgoHelper()
		Expect(write(ctx, db, seconds[0]*second, telem.MultiFrame(
			[]cesium.ChannelKey{clock, key},
			[]telem.Series{telem.NewSeriesSecondsTSV(seconds...), values},
		), withIndex(clock, key, values.DataType)...)).To(Succeed())
	}
	texts := func(n int) telem.Series {
		values := make([]string, n)
		for i := range values {
			values[i] = strings.Repeat(strconv.Itoa(i), 96)
		}
		return telem.NewSeries(values)
	}

	DescribeTable(
		"Should cut the texts of a channel that changed its type to the bytes",
		func(ctx SpecContext, textFirst, prev bool, span telem.TimeSpan) {
			fs := xfs.NewMem()
			numbers := telem.NewSeriesV[int64](1, 2, 3, 4)
			older, newer := numbers, texts(4)
			if textFirst {
				older, newer = newer, older
			}
			check := func(db *cesium.DB) {
				GinkgoHelper()
				iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
					Bounds:   second.Range(15 * second),
					Channels: []cesium.ChannelKey{text},
				}))
				seek, stream := iter.SeekFirst, iter.NextChunks
				if prev {
					seek, stream = iter.SeekLast, iter.PrevChunks
				}
				samples := 0
				// Cesium calls emit, so the offset keeps a failure on the line that
				// checks.
				emit := func(fr cesium.Frame) error {
					var size telem.Size
					for _, series := range fr.Get(text).Series {
						samples += int(series.Len())
						if series.DataType.IsVariable() {
							size += series.Size()
						}
					}
					ExpectWithOffset(0, size).To(BeNumerically("<=", 31*8))
					return nil
				}
				Expect(seek(ctx)).To(BeTrue())
				for MustSucceed(stream(ctx, span, emit)) {
				}
				Expect(iter.Close()).To(Succeed())
				Expect(samples).To(Equal(8))
			}
			db := openDBOnFS(ctx, fs, cesium.WithChunkSize(31))
			stop := StartRun(db.Run)
			store(ctx, db, idx, text, older, 1, 2, 3, 4)
			// The read gives the engine the older type.
			MustSucceed(db.Read(ctx, telem.TimeRangeMax, text))
			store(ctx, db, idx, text, newer, 11, 12, 13, 14)
			check(db)
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			check(mustOpenDBOnFS(ctx, fs, cesium.WithChunkSize(31)))
		},
		Entry("text to number, forward, auto span", true, false, cesium.AutoSpan),
		Entry("text to number, backward, auto span", true, true, cesium.AutoSpan),
		Entry("text to number, forward, fixed span", true, false, telem.TimeSpanMax),
		Entry("text to number, backward, fixed span", true, true, telem.TimeSpanMax),
		Entry("number to text, forward, auto span", false, false, cesium.AutoSpan),
		Entry("number to text, backward, auto span", false, true, cesium.AutoSpan),
		Entry("number to text, forward, fixed span", false, false, telem.TimeSpanMax),
		Entry("number to text, backward, fixed span", false, true, telem.TimeSpanMax),
	)

	It("Should cut the texts that only a part holds to the bytes", func(
		ctx SpecContext,
	) {
		d := openPartedDB(ctx, true)
		store(ctx, d.DB, idx, text, texts(4), 1, 2, 3, 4)
		d.switchHead()
		store(ctx, d.DB, idx, text, telem.NewSeriesV[int64](1, 2, 3, 4), 11, 12, 13, 14)
		d.switchHead()
		d.opts = []cesium.Option{cesium.WithChunkSize(31)}
		d.reopen(ctx)
		chunks := auto(ctx, d.DB, false, cesium.IteratorConfig{
			Channels: []cesium.ChannelKey{text},
		})
		Expect(counts(text, chunks)).To(Equal([]int{2, 6}))
	})

	It("Should remove the cap once a delete takes the last text", func(
		ctx SpecContext,
	) {
		db := mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithChunkSize(31))
		store(ctx, db, idx, text, texts(4), 1, 2, 3, 4)
		store(ctx, db, idx, text, telem.NewSeriesV[int64](1, 2, 3, 4), 11, 12, 13, 14)
		iter := MustOpen(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{text},
		}))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
		Expect(iter.Value().Get(text).Len()).To(BeEquivalentTo(2))
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{text},
			nil,
			second.Range(5*second),
		)).To(Succeed())
		Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
		Expect(iter.Value().Get(text).Len()).To(BeEquivalentTo(4))
	})

	It("Should split the bytes over the channels of variable types", func(
		ctx SpecContext,
	) {
		db := mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithChunkSize(31))
		note := GenerateChannelKey()
		store(ctx, db, idx, text, texts(4), 1, 2, 3, 4)
		store(ctx, db, GenerateChannelKey(), note, texts(4), 1, 2, 3, 4)
		chunks := auto(ctx, db, false, cesium.IteratorConfig{
			Channels: []cesium.ChannelKey{text, note},
		})
		Expect(counts(text, chunks)).To(Equal([]int{1, 1, 1, 1}))
		Expect(counts(note, chunks)).To(Equal([]int{1, 1, 1, 1}))
	})

	// wide writes 10 samples of 1 to 10 seconds to each of 8 channels of dt, on one
	// clock, or each on its own when apart is set, and returns the channels.
	wide := func(
		ctx context.Context,
		db *cesium.DB,
		dt telem.DataType,
		apart bool,
	) []cesium.ChannelKey {
		GinkgoHelper()
		const count, n = 8, 10
		stamps := make([]telem.TimeStamp, n)
		for i := range stamps {
			stamps[i] = telem.TimeStamp(i + 1)
		}
		data := telem.Series{
			DataType: dt,
			Data:     make([]byte, dt.Density().Size(n)),
		}
		var (
			keys   = make([]cesium.ChannelKey, count)
			chs    = []testutil.Channel{withIndex(idx, idx, dt)[0]}
			series = []telem.Series{telem.NewSeriesSecondsTSV(stamps...)}
		)
		for i := range keys {
			keys[i] = GenerateChannelKey()
			if apart {
				store(ctx, db, GenerateChannelKey(), keys[i], data, stamps...)
				continue
			}
			chs = append(chs, withIndex(idx, keys[i], dt)[1])
			series = append(series, data)
		}
		if !apart {
			Expect(write(ctx, db, second, telem.MultiFrame(
				append([]cesium.ChannelKey{idx}, keys...), series,
			), chs...)).To(Succeed())
		}
		return keys
	}

	DescribeTable(
		"Should hold at most the bytes of an automatic span over the channels",
		func(
			ctx SpecContext,
			dt telem.DataType,
			apart, prev bool,
			expected []int,
		) {
			const size = 32
			db := mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithChunkSize(size))
			keys := wide(ctx, db, dt, apart)
			chunks := auto(ctx, db, prev, cesium.IteratorConfig{
				Channels: keys,
				Timed:    keys,
			})
			for _, key := range keys {
				Expect(counts(key, chunks)).To(Equal(expected))
			}
			for _, fr := range chunks {
				var samples, stamps telem.Size
				for key, s := range fr.Entries() {
					if slices.Contains(keys, key) {
						samples += s.Size()
					} else {
						stamps += s.Size()
					}
				}
				Expect(samples).To(BeNumerically("<=", 8*size))
				Expect(
					stamps,
				).To(And(BeNumerically(">", 0), BeNumerically("<=", 8*size)))
			}
		},
		Entry("on one clock", telem.Int64T, false, false, []int{4, 4, 2}),
		Entry("on one clock, backward", telem.Int64T, false, true, []int{2, 4, 4}),
		Entry("each on its own clock", telem.Int64T, true, false, []int{4, 4, 2}),
		Entry("of a type below 8 bytes", telem.Uint8T, true, false, []int{4, 4, 2}),
		Entry("of a type above 8 bytes", telem.UUIDT, false, false,
			[]int{2, 2, 2, 2, 2}),
	)

	It("Should not cut an automatic span whose channels fit", func(ctx SpecContext) {
		db := mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithChunkSize(32))
		keys := wide(ctx, db, telem.Int64T, false)
		chunks := auto(ctx, db, false, cesium.IteratorConfig{
			Channels:      keys,
			AutoChunkSize: 3,
		})
		Expect(counts(keys[0], chunks)).To(Equal([]int{3, 3, 3, 1}))
	})

	It("Should leave out of the share a channel with no sample in the bounds", func(
		ctx SpecContext,
	) {
		db := mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithChunkSize(4))
		keys := wide(ctx, db, telem.Int64T, true)
		stamps := make([]telem.TimeStamp, 10)
		for i := range stamps {
			stamps[i] = telem.TimeStamp(i + 101)
		}
		values := telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6, 7, 8, 9, 10)
		store(ctx, db, idx, number, values, stamps...)
		chunks := auto(ctx, db, false, cesium.IteratorConfig{
			Bounds:   (101 * second).Range(telem.TimeStampMax),
			Channels: append(keys, number),
		})
		// The 32 bytes hold 4 samples of the one channel that has any.
		Expect(counts(number, chunks)).To(Equal([]int{4, 4, 2}))
	})

	It("Should not cut the points of a limit", func(ctx SpecContext) {
		db := mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithChunkSize(8))
		keys := wide(ctx, db, telem.Int64T, false)
		chunks := auto(ctx, db, false, cesium.IteratorConfig{
			Channels: keys,
			Reduction: telem.Reduction{
				Variant: telem.LimitReduction{
					PointLimit:  100,
					Aggregation: telem.AggregationAverage,
				},
			},
		})
		Expect(counts(keys[0], chunks)).To(Equal([]int{10}))
	})

	It("Should leave the bytes of the texts to them beside many fixed channels", func(
		ctx SpecContext,
	) {
		db, all := open(ctx, even, stretches, cesium.WithChunkSize(64))
		keys := wide(ctx, db, telem.Int64T, true)
		chunks := auto(ctx, db, false, cesium.IteratorConfig{
			Channels: append([]cesium.ChannelKey{text}, keys...),
		})
		Expect(join(chunks)).To(Equal(all))
		// Half of the 512 bytes hold 3 samples of each of the 9 channels.
		Expect(slices.Max(counts(text, chunks))).To(Equal(3))
		for _, key := range keys {
			Expect(counts(key, chunks)[:4]).To(Equal([]int{3, 3, 3, 1}))
		}
	})

	// number is on idx and other, so the cap of the texts on idx holds on other too.
	It("Should end the chunks of clocks that a channel joins together", func(
		ctx SpecContext,
	) {
		db := mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithChunkSize(31))
		other, last := GenerateChannelKey(), GenerateChannelKey()
		numbers := telem.NewSeriesV[int64](1, 2, 3, 4)
		Expect(write(ctx, db, second, telem.MultiFrame(
			[]cesium.ChannelKey{idx, text, number},
			[]telem.Series{telem.NewSeriesSecondsTSV(1, 2, 3, 4), texts(4), numbers},
		), slices.Concat(
			withIndex(idx, text, telem.StringT),
			withIndex(idx, number, telem.Int64T)[1:],
		)...)).To(Succeed())
		Expect(write(ctx, db, 11*second, telem.MultiFrame(
			[]cesium.ChannelKey{other, number, last},
			[]telem.Series{telem.NewSeriesSecondsTSV(11, 12, 13, 14), numbers, numbers},
		), slices.Concat(
			withIndex(other, number, telem.Int64T),
			withIndex(other, last, telem.Int64T)[1:],
		)...)).To(Succeed())
		chunks := auto(ctx, db, false, cesium.IteratorConfig{
			Channels: []cesium.ChannelKey{text, number, last},
		})
		Expect(counts(text, chunks)[0]).To(Equal(2))
		Expect(counts(number, chunks)[0]).To(Equal(2))
		Expect(counts(last, chunks)[0]).To(Equal(2))
	})

	// A delete ends the first range in block 2 of the texts. The trailer of the block
	// counts one sample too few, so the search for the last sample ends past the range.
	It("Should refuse a sample found past the end of its range", func(ctx SpecContext) {
		fs := xfs.NewMem()
		db := mustOpenDBOnFS(ctx, fs)
		stamps := make([]telem.TimeStamp, 3_000)
		for i := range stamps {
			stamps[i] = telem.TimeStamp(i + 1)
		}
		values := slices.Repeat([]string{strings.Repeat("a", 96)}, len(stamps))
		store(ctx, db, idx, text, telem.NewSeries(values), stamps...)
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{text},
			nil,
			(1_501 * second).SpanRange(telem.Second),
		)).To(Succeed())
		last := (1_500 * second).SpanRange(telem.Second)
		Expect(textsOf(MustSucceed(db.Read(ctx, last, text)))).To(Equal(values[:1]))
		flip(fs, text, 2*(65_536+16)+65_536)
		Expect(db.Read(ctx, last, text)).Error().To(MatchError(place.ErrCorrupt))
	})

	It("Should fail and return no other sample when a trailer counts wrong, with no "+
		"read checks", func(ctx SpecContext) {
		fs := xfs.NewMem()
		db := mustOpenDBOnFS(ctx, fs)
		stamps := make([]telem.TimeStamp, 3_000)
		values := make([]string, len(stamps))
		for i := range stamps {
			stamps[i] = telem.TimeStamp(i + 1)
			values[i] = fmt.Sprintf("%096d", i)
		}
		store(ctx, db, idx, text, telem.NewSeries(values), stamps...)
		// Each block holds 655.36 samples, so sample 2,200 starts in block 3.
		at := (2_201 * second).SpanRange(telem.Second)
		Expect(textsOf(MustSucceed(db.Read(ctx, at, text)))).
			To(Equal(values[2_200:2_201]))
		// The first byte of the trailer of block 1 is the low byte of first_pos.
		flip(fs, text, (65_536+16)+65_536)
		Expect(db.Read(ctx, at, text)).Error().To(MatchError(place.ErrCorrupt))
	})

	DescribeTable(
		"Should end the chunks of a clock together after a text channel moved off it",
		func(ctx SpecContext, prev bool) {
			db := mustOpenDBOnFS(ctx, xfs.NewMem(), cesium.WithChunkSize(31))
			other := GenerateChannelKey()
			chs := slices.Concat(
				withIndex(idx, text, telem.StringT),
				withIndex(idx, number, telem.Int64T)[1:],
			)
			Expect(write(ctx, db, second, telem.MultiFrame(
				[]cesium.ChannelKey{idx, text, number},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(1, 2, 3, 4),
					texts(4),
					telem.NewSeriesV[int64](1, 2, 3, 4),
				},
			), chs...)).To(Succeed())
			store(ctx, db, other, text, texts(2), 11, 12)
			cfg := cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{text, number},
				Timed:    []cesium.ChannelKey{text, number},
			}
			got := auto(ctx, db, prev, cfg)
			// A chunk of two samples holds the bytes of a chunk, so it cuts the same.
			cfg.AutoChunkSize = 2
			want := auto(ctx, db, prev, cfg)
			for _, key := range []cesium.ChannelKey{text, number, idx, other} {
				Expect(counts(key, got)).To(Equal(counts(key, want)))
			}
			Expect(counts(text, got)).To(Equal([]int{2, 2, 2}))
		},
		Entry("forward", false),
		Entry("backward", true),
	)

	DescribeTable(
		"Should read the other channels past a damaged trailer of a text",
		func(ctx SpecContext, span telem.TimeSpan) {
			fs := xfs.NewMem()
			ins, logs := ObservedInstrumentation(zapcore.ErrorLevel)
			db := mustOpenDBOnFS(ctx, fs, cesium.WithReadsChecked(),
				cesium.WithChunkSize(25_000), cesium.WithInstrumentation(ins))
			const count = 3_000
			stamps := make([]telem.TimeStamp, count)
			values := make([]string, count)
			numbers := make([]int64, count)
			for i := range count {
				stamps[i] = telem.TimeStamp(i+1) * second
				values[i], numbers[i] = strings.Repeat("a", 96), int64(i)
			}
			Expect(write(ctx, db, second, telem.MultiFrame(
				[]cesium.ChannelKey{idx, text, number},
				[]telem.Series{
					telem.NewSeries(stamps),
					telem.NewSeries(values),
					telem.NewSeries(numbers),
				},
			), slices.Concat(
				withIndex(idx, text, telem.StringT),
				withIndex(idx, number, telem.Int64T)[1:],
			)...)).To(Succeed())
			// The low bit of the first trailer byte of each full block.
			for b := range int64(4) {
				flip(fs, text, b*(65_536+16)+65_536)
			}
			iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Bounds:   second.Range((count + 1) * second),
				Channels: []cesium.ChannelKey{text, number},
			}))
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			n := 0
			for MustSucceed(iter.NextChunks(ctx, span, func(fr cesium.Frame) error {
				n += int(fr.Get(number).Len())
				return nil
			})) {
			}
			Expect(n).To(Equal(count))
			Expect(logs.FilterMessage("read of a channel failed").All()).To(HaveLen(1))
			Expect(iter.Close()).To(MatchError(place.ErrCorrupt))
		},
		Entry("auto span", cesium.AutoSpan),
		Entry("fixed span", telem.TimeSpanMax),
	)
})
