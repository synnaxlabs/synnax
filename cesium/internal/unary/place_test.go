// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package unary_test

import (
	"encoding/binary"
	"math"
	"path"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium/internal/channel"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/internal/unary"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("Place", func() {
	const (
		clock   = "clock"
		numbers = "numbers"
		words   = "words"
	)
	// Each channel has a domain with a sample at each second from 12 to 18, from 20 to
	// 27, and from 30 to 33. The specs change the entry of the second or the third one.
	var (
		fs       *FaultyFS
		channels map[string]channel.Channel
	)
	open := func(ctx SpecContext, name string) (*unary.DB, *observer.ObservedLogs) {
		GinkgoHelper()
		ins, logs := ObservedInstrumentation(zapcore.WarnLevel)
		return MustSucceed(unary.Open(ctx, unary.Config{
			FS:              MustSucceed(fs.Sub(name)),
			Channel:         channels[name],
			GCThreshold:     math.SmallestNonzeroFloat32,
			Instrumentation: ins,
		})), logs
	}
	samples := func(name string, from, to int) telem.Series {
		GinkgoHelper()
		var (
			stamps []telem.TimeStamp
			ints   []int64
			texts  []string
		)
		for s := from; s <= to; s++ {
			stamps = append(stamps, telem.TimeStamp(s))
			ints = append(ints, int64(s))
			texts = append(texts, strings.Repeat("a", s))
		}
		switch name {
		case clock:
			return telem.NewSeriesSecondsTSV(stamps...)
		case numbers:
			return telem.NewSeries(ints)
		default:
			return telem.NewSeriesV(texts...)
		}
	}
	BeforeEach(func(ctx SpecContext) {
		fs = WrapFaultyFS(xfs.NewMem())
		index := channel.Channel{
			Key:      GenerateChannelKey(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		channels = map[string]channel.Channel{
			clock: index,
			numbers: {
				Key:      GenerateChannelKey(),
				DataType: telem.Int64T,
				Index:    index.Key,
			},
			words: {
				Key:      GenerateChannelKey(),
				DataType: telem.StringT,
				Index:    index.Key,
			},
		}
		idx, _ := open(ctx, clock)
		for _, name := range []string{clock, numbers, words} {
			db := idx
			if name != clock {
				db, _ = open(ctx, name)
				db.SetIndex(idx.Index())
			}
			for _, d := range [][2]int{{12, 18}, {20, 27}, {30, 33}} {
				Expect(unary.Write(
					ctx,
					db,
					telem.TimeStamp(d[0])*telem.SecondTS,
					samples(name, d[0], d[1]),
				)).To(Succeed())
			}
			if name != clock {
				Expect(db.Close()).To(Succeed())
			}
		}
		Expect(idx.Close()).To(Succeed())
	})
	readIndex := func(name string) []byte {
		GinkgoHelper()
		return MustSucceed(xfs.ReadFile(fs, path.Join(name, "index.domain")))
	}
	// entry is the encoded pointer of a domain.
	type entry []byte
	setRange := func(start, end telem.TimeStamp) func(entry) {
		return func(e entry) {
			binary.LittleEndian.PutUint64(e, uint64(start))
			binary.LittleEndian.PutUint64(e[8:], uint64(end))
		}
	}
	setSize := func(size uint32) func(entry) {
		return func(e entry) { binary.LittleEndian.PutUint32(e[22:], size) }
	}
	// change applies changes to the entry of domain i of the channel name.
	change := func(name string, i int, changes ...func(entry)) {
		GinkgoHelper()
		b := readIndex(name)
		for _, c := range changes {
			c(b[26*i : 26*(i+1)])
		}
		Expect(xfs.WriteFile(fs, path.Join(name, "index.domain"), b)).To(Succeed())
	}
	// openOnClock opens the channel name on its clock, and closes both after the spec.
	openOnClock := func(
		ctx SpecContext,
		name string,
	) (*unary.DB, *observer.ObservedLogs) {
		GinkgoHelper()
		db, logs := open(ctx, name)
		DeferClose(db)
		if name != clock {
			idx, _ := open(ctx, clock)
			DeferClose(idx)
			db.SetIndex(idx.Index())
		}
		return db, logs
	}
	// read returns the samples of db in its domains, in order.
	read := func(ctx SpecContext, db *unary.DB) [][]byte {
		GinkgoHelper()
		fr := MustSucceed(ReadUnary(ctx, db, telem.TimeRangeMax))
		series := fr.SeriesSlice()
		data := make([][]byte, 0, len(series))
		for _, s := range series {
			data = append(data, s.Data)
		}
		return data
	}
	// lost stores a start of 0 for a domain whose last sample is at the second s.
	lost := func(s telem.TimeStamp) func(entry) {
		return setRange(0, s*telem.SecondTS+1)
	}

	DescribeTable("Should read a domain with a lost bound at its own timestamps",
		func(ctx SpecContext, name string) {
			change(name, 1, lost(27))
			db, logs := openOnClock(ctx, name)
			Expect(db.HasUnplaced()).To(BeTrue())
			Expect(db.Place(ctx)).To(Succeed())
			Expect(db.HasUnplaced()).To(BeFalse())
			Expect(logs.Len()).To(BeZero())
			fr := MustSucceed(ReadUnary(
				ctx,
				db,
				(22 * telem.SecondTS).Range(24*telem.SecondTS+1),
			))
			Expect(fr.Count()).To(Equal(1))
			Expect(SeriesAt(fr, 0).Data).To(Equal(samples(name, 22, 24).Data))
			Expect(read(ctx, db)).To(Equal([][]byte{
				samples(name, 12, 18).Data,
				samples(name, 20, 27).Data,
				samples(name, 30, 33).Data,
			}))
		},
		Entry("of an index", clock),
		Entry("of a fixed-density channel", numbers),
		Entry("of a variable-density channel", words),
	)

	DescribeTable("Should keep a domain out of reads when the timestamps do not fit it",
		func(ctx SpecContext, names []string, i int, changes ...func(entry)) {
			for _, name := range names {
				change(name, i, changes...)
				stored := readIndex(name)
				db, logs := openOnClock(ctx, name)
				Expect(db.Place(ctx)).To(Succeed())
				Expect(db.HasUnplaced()).To(BeTrue())
				Expect(logs.FilterLevelExact(zapcore.WarnLevel).All()).To(ConsistOf(
					HaveField("ContextMap()", SatisfyAll(
						HaveKeyWithValue("channel", channels[name].String()),
						HaveKeyWithValue("file", "1.domain"),
						HaveKey("bytes"),
						HaveKey("domain"),
					)),
				))
				want := [][]byte{
					samples(name, 12, 18).Data,
					samples(name, 20, 27).Data,
					samples(name, 30, 33).Data,
				}
				Expect(read(ctx, db)).To(Equal(slices.Delete(want, i, i+1)))
				Expect(readIndex(name)).To(Equal(stored))
			}
		},
		Entry("for a data channel whose place another domain takes",
			[]string{numbers, words}, 2, lost(27)),
		Entry("for a data channel that ends between two timestamps",
			[]string{numbers, words}, 1, setRange(0, 25*telem.SecondTS+5)),
		Entry("for a data channel that ends after the index does",
			[]string{numbers, words}, 2, lost(35)),
		Entry("for a data channel with a lost end and more than one sample",
			[]string{numbers, words}, 1, setRange(20*telem.SecondTS, 1)),
		Entry("for a data channel whose last sample is cut",
			[]string{numbers}, 1, lost(27), setSize(8*8-1)),
		Entry("for an index whose last timestamp is cut",
			[]string{clock}, 1, lost(27), setSize(8*8-1)),
		Entry("for an index that ends before its last timestamp",
			[]string{clock}, 1, setRange(0, 27*telem.SecondTS)),
		Entry("for an index whose place another domain takes",
			[]string{clock}, 1, lost(30)),
		Entry("for an index with a lost end and more than one timestamp",
			[]string{clock}, 1, setRange(20*telem.SecondTS, 1)),
		Entry("for an index with a lost end that starts after its timestamp",
			[]string{clock}, 1, setRange(21*telem.SecondTS, 1), setSize(8)),
	)

	It("Should keep a domain out of reads when its index has a hole in it", func(
		ctx SpecContext,
	) {
		// The entry of the index starts two timestamps later.
		change(clock, 1, func(e entry) {
			binary.LittleEndian.PutUint64(e, uint64(22*telem.SecondTS))
			binary.LittleEndian.PutUint32(e[18:], 7*8+2*8)
			binary.LittleEndian.PutUint32(e[22:], 6*8)
		})
		for _, name := range []string{numbers, words} {
			change(name, 1, lost(27))
			db, _ := openOnClock(ctx, name)
			Expect(db.Place(ctx)).To(Succeed())
			Expect(db.HasUnplaced()).To(BeTrue())
			Expect(read(ctx, db)).To(Equal([][]byte{
				samples(name, 12, 18).Data,
				samples(name, 30, 33).Data,
			}))
		}
	})

	It("Should keep a domain of strings whose last sample is cut", func(
		ctx SpecContext,
	) {
		size := uint32(samples(words, 20, 27).Size())
		change(words, 1, lost(27), setSize(size-1))
		db, _ := openOnClock(ctx, words)
		Expect(db.Place(ctx)).To(Succeed())
		Expect(db.HasUnplaced()).To(BeTrue())
	})

	It("Should keep every sample of a placed domain through a compaction", func(
		ctx SpecContext,
	) {
		change(words, 1, lost(27))
		db, _ := openOnClock(ctx, words)
		Expect(db.Place(ctx)).To(Succeed())
		Expect(deleteRange(ctx, db, (12 * telem.SecondTS).Range(19*telem.SecondTS))).
			To(Succeed())
		Expect(db.GarbageCollect(ctx)).To(Succeed())
		rest := slices.Concat(
			samples(words, 20, 27).Data,
			samples(words, 30, 33).Data,
		)
		Expect(MustSucceed(fs.Stat(path.Join(words, "1.domain"))).Size()).
			To(BeEquivalentTo(len(rest)))
		Expect(slices.Concat(read(ctx, db)...)).To(Equal(rest))
	})

	DescribeTable("Should return the error of a read, and keep the domain",
		func(ctx SpecContext, name string) {
			change(name, 1, lost(27))
			db, _ := openOnClock(ctx, name)
			fs.SetOptions(WithFailReadAt())
			Expect(db.Place(ctx)).To(SatisfyAll(
				MatchError(ErrFault),
				MatchError(ContainSubstring(channels[name].String())),
			))
			Expect(db.HasUnplaced()).To(BeTrue())
			fs.SetOptions()
			Expect(db.Place(ctx)).To(Succeed())
			Expect(db.HasUnplaced()).To(BeFalse())
		},
		Entry("of an index", clock),
		Entry("of a fixed-density channel", numbers),
		Entry("of a variable-density channel", words),
	)
})
