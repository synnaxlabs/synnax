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
	"encoding/binary"
	"fmt"
	"path"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/index"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Open after a delete of v0.62.0 lost a bound of a domain", func() {
	// The stamps of each domain, in seconds. The sample of a data channel at a stamp is
	// the stamp in seconds: an integer, or that number of letters.
	type seconds = []telem.TimeStamp
	var (
		first  = seconds{12, 13, 14, 15, 16, 17, 18}
		second = seconds{20, 21, 22, 23, 24, 25, 26, 27}
		third  = seconds{30, 31, 32, 33}
		all    = slices.Concat(first, second, third)

		disk               *FaultyFS
		clock, ints, texts cesium.ChannelKey
	)
	BeforeEach(func() {
		disk = WrapFaultyFS(fs.NewMem())
		clock, ints, texts = GenerateChannelKey(),
			GenerateChannelKey(),
			GenerateChannelKey()
	})
	// create writes the samples of domains to a clock and two data channels on it, each
	// domain with a writer of its own. The clock has one domain when whole is true.
	create := func(ctx SpecContext, whole bool, domains ...seconds) {
		GinkgoHelper()
		db := openDBOnFS(ctx, disk)
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: clock, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: ints, Index: clock, DataType: telem.Int64T},
			cesium.Channel{Key: texts, Index: clock, DataType: telem.StringT},
		)).To(Succeed())
		if whole {
			stamps := slices.Concat(domains...)
			Expect(write(ctx, db, stamps[0]*telem.SecondTS, telem.UnaryFrame(
				clock,
				telem.NewSeriesSecondsTSV(stamps...),
			))).To(Succeed())
		}
		for _, d := range domains {
			var (
				numbers = make([]int64, len(d))
				words   = make([]string, len(d))
			)
			for i, s := range d {
				numbers[i], words[i] = int64(s), strings.Repeat("a", int(s))
			}
			fr := telem.MultiFrame(
				[]cesium.ChannelKey{ints, texts},
				[]telem.Series{
					telem.NewSeriesV(numbers...),
					telem.NewSeriesV(words...),
				},
			)
			if !whole {
				fr = fr.Append(
					clock,
					telem.NewSeriesSecondsTSV(slices.Clone(d)...),
				)
			}
			Expect(write(ctx, db, d[0]*telem.SecondTS, fr)).To(Succeed())
		}
		Expect(db.Close()).To(Succeed())
	}
	indexFile := func(key cesium.ChannelKey) string {
		return path.Join(channelKeyToPath(key), "index.domain")
	}
	readIndex := func(key cesium.ChannelKey) []byte {
		GinkgoHelper()
		return MustSucceed(fs.ReadFile(disk, indexFile(key)))
	}
	// setRange stores tr as the range of domain i of the channel key.
	setRange := func(key cesium.ChannelKey, i int, tr telem.TimeRange) {
		GinkgoHelper()
		b := readIndex(key)
		binary.LittleEndian.PutUint64(b[26*i:], uint64(tr.Start))
		binary.LittleEndian.PutUint64(b[26*i+8:], uint64(tr.End))
		Expect(fs.WriteFile(disk, indexFile(key), b)).To(Succeed())
	}
	loseStart := func(key cesium.ChannelKey, i int) {
		GinkgoHelper()
		b := readIndex(key)
		clear(b[26*i : 26*i+8])
		Expect(fs.WriteFile(disk, indexFile(key), b)).To(Succeed())
	}
	// read returns the stamps that the channel key holds a sample at, in seconds, and
	// expects each sample to be the one of its stamp.
	read := func(ctx SpecContext, db *cesium.DB, key cesium.ChannelKey) seconds {
		GinkgoHelper()
		var found seconds
		for s := range telem.TimeStamp(50) {
			fr := MustSucceed(db.Read(
				ctx,
				(s * telem.SecondTS).SpanRange(telem.Nanosecond),
				key,
			))
			if fr.Count() == 0 || SeriesAt(fr, 0).Len() == 0 {
				continue
			}
			found = append(found, s)
			switch key {
			case clock:
				Expect(SeriesAt(fr, 0)).
					To(MatchSeriesData(telem.NewSeriesSecondsTSV(s)))
			case ints:
				Expect(SeriesAt(fr, 0)).To(MatchSeriesData(telem.NewSeriesV(int64(s))))
			case texts:
				Expect(SeriesAt(fr, 0)).
					To(MatchSeriesData(telem.NewSeriesV(strings.Repeat("a", int(s)))))
			}
		}
		return found
	}
	// expectReads opens the DB without an error and expects each channel to read want.
	expectReads := func(ctx SpecContext, want seconds) {
		GinkgoHelper()
		db, errs := openReporting(ctx, disk)
		for _, key := range []cesium.ChannelKey{clock, ints, texts} {
			Expect(read(ctx, db, key)).To(Equal(want))
		}
		Expect(db.Close()).To(Succeed())
		Expect(errs).ToNot(Receive())
	}

	DescribeTable(
		"Should read each sample at its own stamp after a lost start",
		func(ctx SpecContext, whole bool, ofClock, ofData []int) {
			create(ctx, whole, first, second, third)
			want := map[cesium.ChannelKey][]byte{}
			for _, key := range []cesium.ChannelKey{clock, ints, texts} {
				want[key] = readIndex(key)
			}
			for _, i := range ofClock {
				loseStart(clock, i)
			}
			for _, i := range ofData {
				loseStart(ints, i)
				loseStart(texts, i)
			}
			expectReads(ctx, all)
			for key, b := range want {
				Expect(readIndex(key)).To(Equal(b))
			}
			expectReads(ctx, all)
		},
		Entry("of the first domain of a data channel", true, nil, []int{0}),
		Entry("of a later domain of a data channel", true, nil, []int{1}),
		Entry("of two domains of a data channel", true, nil, []int{0, 2}),
		Entry("of every domain of a data channel", false, nil, []int{0, 1, 2}),
		Entry("of the first domain of a clock", false, []int{0}, nil),
		Entry("of a later domain of a clock", false, []int{1}, nil),
		Entry("of a domain of a clock and of its data channels",
			false, []int{1}, []int{1}),
		Entry("of every domain of a clock and of its data channels",
			false, []int{0, 1, 2}, []int{0, 1, 2}),
	)

	DescribeTable(
		"Should read the sample of a domain with a lost end",
		func(ctx SpecContext, whole, ofClock, ofData bool) {
			create(ctx, whole, first, seconds{20}, third)
			// The delete of v0.62.0 starts the domain 1 ns after the last stamp that
			// it cut, and not at the sample.
			lost := (19*telem.SecondTS + 1).Range(1)
			if ofClock {
				setRange(clock, 1, lost)
			}
			if ofData {
				setRange(ints, 1, lost)
				setRange(texts, 1, lost)
			}
			want := slices.Concat(first, seconds{20}, third)
			expectReads(ctx, want)
			expectReads(ctx, want)
		},
		Entry("of a data channel", true, false, true),
		Entry("of a clock", false, true, false),
	)

	It("Should read a domain once its clock holds the stamps for it again", func(
		ctx SpecContext,
	) {
		create(ctx, false, first, second, third)
		whole := readIndex(clock)
		// The clock ends before the samples do.
		setRange(clock, 1, (20 * telem.SecondTS).Range(26*telem.SecondTS))
		loseStart(ints, 1)
		loseStart(texts, 1)
		lost := readIndex(ints)
		db, errs := openReporting(ctx, disk)
		rest := slices.Concat(first, third)
		Expect(read(ctx, db, ints)).To(Equal(rest))
		Expect(read(ctx, db, texts)).To(Equal(rest))
		Expect(db.Close()).To(Succeed())
		Expect(errs).ToNot(Receive())
		Expect(readIndex(ints)).To(Equal(lost))

		Expect(fs.WriteFile(disk, indexFile(clock), whole)).To(Succeed())
		expectReads(ctx, all)
	})

	Describe("A start of 0 that is right", func() {
		zero := seconds{0, 1, 2, 3, 4, 5}
		It("Should read as stored", func(ctx SpecContext) {
			create(ctx, false, zero, second)
			stored := readIndex(ints)
			expectReads(ctx, slices.Concat(zero, second))
			Expect(readIndex(ints)).To(Equal(stored))
		})

		It("Should read up to the end of a clock that a crash cut", func(
			ctx SpecContext,
		) {
			create(ctx, false, zero)
			b := readIndex(clock)
			binary.LittleEndian.PutUint64(b[8:], uint64(3*telem.SecondTS+1))
			binary.LittleEndian.PutUint32(b[22:], 4*8)
			Expect(fs.WriteFile(disk, indexFile(clock), b)).To(Succeed())
			expectReads(ctx, zero[:4])
		})
	})

	It("Should report a failed write of the index, and read every sample", func(
		ctx SpecContext,
	) {
		create(ctx, true, first, second, third)
		loseStart(ints, 1)
		lost := readIndex(ints)
		disk.SetOptions(WithFailRename())
		db, errs := openReporting(ctx, disk)
		Expect(errs).To(Receive(SatisfyAll(
			beMarked(cesium.ErrTruncateFailed),
			MatchError(ErrFault),
			MatchError(ContainSubstring(fmt.Sprintf(
				"failed to place the domains of a channel on its index: channel <%d>",
				ints,
			))),
		)))
		Expect(errs).ToNot(Receive())
		disk.SetOptions()
		Expect(read(ctx, db, ints)).To(Equal(all))
		Expect(db.Close()).To(Succeed())
		Expect(readIndex(ints)).To(Equal(lost))
		expectReads(ctx, all)
	})

	Describe("A clock with a domain that has no place", func() {
		// The stored end of the domain of the clock puts it over the one after it.
		over := telem.TimeStamp(0).Range(30*telem.SecondTS + 1)

		It("Should cut no sample of its data channels", func(ctx SpecContext) {
			create(ctx, false, first, second, third)
			whole := readIndex(clock)
			setRange(clock, 1, over)
			lost := readIndex(clock)
			db, errs := openReporting(ctx, disk)
			Expect(read(ctx, db, clock)).
				To(Equal(slices.Concat(first, third)))
			Expect(db.Close()).To(Succeed())
			Expect(errs).ToNot(Receive())
			Expect(readIndex(clock)).To(Equal(lost))

			Expect(fs.WriteFile(disk, indexFile(clock), whole)).To(Succeed())
			expectReads(ctx, all)
		})

		It("Should read the samples that the clock holds stamps for", func(
			ctx SpecContext,
		) {
			create(ctx, false, first, second, third)
			setRange(clock, 1, over)
			db, errs := openReporting(ctx, disk)
			for _, key := range []cesium.ChannelKey{ints, texts} {
				for _, stamps := range []seconds{first, third} {
					fr := MustSucceed(db.Read(
						ctx,
						(stamps[0] * telem.SecondTS).
							Range(stamps[len(stamps)-1]*telem.SecondTS+1),
						key,
					))
					Expect(fr.Count()).To(Equal(1))
					Expect(SeriesAt(fr, 0).Len()).To(BeEquivalentTo(len(stamps)))
				}
				Expect(db.Read(
					ctx,
					(20 * telem.SecondTS).Range(28*telem.SecondTS),
					key,
				)).Error().To(MatchError(index.ErrDiscontinuous))
			}
			Expect(db.Close()).To(Succeed())
			Expect(errs).ToNot(Receive())
		})
	})
})
