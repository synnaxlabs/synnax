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
	"github.com/onsi/gomega/types"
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
		Expect(db.Close(ctx)).To(Succeed())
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
		Expect(db.Close(ctx)).To(Succeed())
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
			// The delete of v0.62.0 starts the domain 1 ns after the last stamp that it
			// cut, and not at the sample.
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
		Expect(db.Close(ctx)).To(Succeed())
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

	It("Should report a failed write of the index, read every sample, and write the "+
		"index at the close", func(ctx SpecContext) {
		create(ctx, true, first, second, third)
		whole := readIndex(ints)
		loseStart(ints, 1)
		lost := readIndex(ints)
		disk.SetOptions(WithFailRename())
		db, errs := openReporting(ctx, disk)
		Expect(errs).To(Receive(SatisfyAll(
			beMarked(cesium.ErrPlaceFailed),
			MatchError(ErrFault),
			MatchError(ContainSubstring(fmt.Sprintf(
				"failed to place the domains of a channel: channel <%d>",
				ints,
			))),
		)))
		Expect(errs).ToNot(Receive())
		disk.SetOptions()
		Expect(read(ctx, db, ints)).To(Equal(all))
		Expect(readIndex(ints)).To(Equal(lost))
		Expect(db.Close(ctx)).To(Succeed())
		Expect(readIndex(ints)).To(Equal(whole))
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
			Expect(db.Close(ctx)).To(Succeed())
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
			Expect(db.Close(ctx)).To(Succeed())
			Expect(errs).ToNot(Receive())
		})
	})

	Describe("A delete over a domain that has no place", func() {
		clockHole := (20 * telem.SecondTS).Range(26 * telem.SecondTS)

		It("Should not let the sample that a write replaced come back", func(
			ctx SpecContext,
		) {
			// The domain with the sample of 28 s loses its end. A write starts at 20 s,
			// the first stamp after the start of that domain.
			create(ctx, true, first, second, seconds{28}, third)
			for _, key := range []cesium.ChannelKey{ints, texts} {
				setRange(key, 2, (19*telem.SecondTS + 1).Range(1))
			}
			db, errs := openReporting(ctx, disk)
			Expect(read(ctx, db, ints)).To(Equal(all))
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{ints, texts},
				nil,
				(20 * telem.SecondTS).Range(28*telem.SecondTS),
			)).To(Succeed())
			Expect(db.Close(ctx)).To(Succeed())
			Expect(errs).ToNot(Receive())

			db, errs = openReporting(ctx, disk)
			Expect(read(ctx, db, ints)).To(Equal(slices.Concat(first, third)))
			Expect(read(ctx, db, texts)).To(Equal(slices.Concat(first, third)))
			Expect(db.Close(ctx)).To(Succeed())
			Expect(errs).ToNot(Receive())
		})

		DescribeTable(
			"Should not let samples come back when the clock gets their stamps",
			func(ctx SpecContext, tr telem.TimeRange, left seconds) {
				create(ctx, false, first, second, third)
				whole := readIndex(clock)
				setRange(clock, 1, clockHole)
				loseStart(ints, 1)
				loseStart(texts, 1)
				db, errs := openReporting(ctx, disk)
				Expect(db.DeleteTimeRange(
					ctx,
					[]cesium.ChannelKey{ints},
					nil,
					tr,
				)).To(Succeed())
				Expect(db.Close(ctx)).To(Succeed())
				Expect(errs).ToNot(Receive())

				Expect(fs.WriteFile(disk, indexFile(clock), whole)).To(Succeed())
				db, errs = openReporting(ctx, disk)
				Expect(read(ctx, db, ints)).To(Equal(left))
				Expect(read(ctx, db, texts)).To(Equal(all))
				Expect(db.Close(ctx)).To(Succeed())
				Expect(errs).ToNot(Receive())
			},
			Entry("after a delete of the gap",
				(18*telem.SecondTS+1).Range(28*telem.SecondTS),
				slices.Concat(first, third)),
			Entry("after a delete that also cuts the domains beside it",
				(18*telem.SecondTS).Range(30*telem.SecondTS+1),
				slices.Concat(first[:6], third[1:])),
		)

		Context("When the domain did not read at the open", func() {
			part := (24 * telem.SecondTS).Range(28 * telem.SecondTS)
			// openUnread opens the DB while no sample reads.
			openUnread := func(ctx SpecContext) *cesium.DB {
				GinkgoHelper()
				disk.SetOptions(WithFailReadAt("1.domain"))
				db, errs := openReporting(ctx, disk)
				Expect(errs).ToNot(BeEmpty())
				for range len(errs) {
					Expect(errs).To(Receive(beMarked(cesium.ErrPlaceFailed)))
				}
				disk.SetOptions()
				return db
			}
			refuse := func() types.GomegaMatcher {
				return SatisfyAll(
					MatchError(ContainSubstring(fmt.Sprintf("channel <%d>", clock))),
					MatchError(ContainSubstring("restart the Core and delete again")),
				)
			}

			It("Should fail over a part of it and change no channel, then work after "+
				"an open that reads it", func(ctx SpecContext) {
				create(ctx, false, first, second, third)
				loseStart(clock, 1)
				keys := []cesium.ChannelKey{clock, ints, texts}
				stored := make([][]byte, len(keys))
				for i, key := range keys {
					stored[i] = readIndex(key)
				}
				db := openUnread(ctx)
				Expect(db.DeleteTimeRange(ctx, keys, nil, part)).To(refuse())
				Expect(db.Close(ctx)).To(Succeed())
				for i, key := range keys {
					Expect(readIndex(key)).To(Equal(stored[i]))
				}

				db, errs := openReporting(ctx, disk)
				Expect(db.DeleteTimeRange(ctx, keys, nil, part)).To(Succeed())
				Expect(db.Close(ctx)).To(Succeed())
				Expect(errs).ToNot(Receive())
				expectReads(ctx, slices.Concat(first, second[:4], third))
			})

			DescribeTable("Should work over the whole gap, and let nothing come back",
				func(ctx SpecContext, ofData bool) {
					create(ctx, false, first, second, third)
					loseStart(clock, 1)
					if ofData {
						loseStart(ints, 1)
						loseStart(texts, 1)
					}
					db := openUnread(ctx)
					Expect(db.DeleteTimeRange(
						ctx,
						[]cesium.ChannelKey{clock, ints, texts},
						nil,
						(18*telem.SecondTS + 1).Range(30*telem.SecondTS),
					)).To(Succeed())
					Expect(db.Close(ctx)).To(Succeed())
					expectReads(ctx, slices.Concat(first, third))
				},
				Entry("of the index", false),
				Entry("of the index and of its channels", true),
			)

			DescribeTable(
				"Should fail for the index alone, so that the samples of its "+
					"channels come back",
				func(ctx SpecContext, ofClock bool, tr telem.TimeRange) {
					create(ctx, false, first, second, third)
					if ofClock {
						loseStart(clock, 1)
					}
					loseStart(ints, 1)
					loseStart(texts, 1)
					stored := readIndex(clock)
					db := openUnread(ctx)
					only := []cesium.ChannelKey{clock}
					Expect(db.DeleteTimeRange(ctx, only, nil, tr)).To(SatisfyAll(
						MatchError(ContainSubstring(fmt.Sprintf("channel <%d>", ints))),
						MatchError(ContainSubstring(
							"cannot delete the timestamps of the domain",
						)),
					))
					Expect(db.Close(ctx)).To(Succeed())
					Expect(readIndex(clock)).To(Equal(stored))

					expectReads(ctx, all)
					db, errs := openReporting(ctx, disk)
					Expect(db.DeleteTimeRange(ctx, only, nil, tr)).
						To(MatchError(ContainSubstring("depends on the index")))
					Expect(db.Close(ctx)).To(Succeed())
					Expect(errs).ToNot(Receive())
				},
				Entry("over a part of the samples", false, part),
				Entry("over all of the samples", false,
					(18*telem.SecondTS+1).Range(30*telem.SecondTS)),
				Entry("over all of the samples, while the index did not read", true,
					(18*telem.SecondTS+1).Range(30*telem.SecondTS)),
			)

			It("Should delete from a healthy channel, but not together with the "+
				"channel of the domain", func(ctx SpecContext) {
				healthy := clock
				clock = GenerateChannelKey()
				create(ctx, false, first, second, third)
				db := openDBOnFS(ctx, disk)
				Expect(db.CreateChannel(ctx, cesium.Channel{
					Key:      healthy,
					IsIndex:  true,
					DataType: telem.TimestampT,
				})).To(Succeed())
				Expect(write(ctx, db, all[0]*telem.SecondTS, telem.UnaryFrame(
					healthy,
					telem.NewSeriesSecondsTSV(slices.Clone(all)...),
				))).To(Succeed())
				Expect(db.Close(ctx)).To(Succeed())
				loseStart(clock, 1)

				db = openUnread(ctx)
				Expect(db.DeleteTimeRange(
					ctx,
					[]cesium.ChannelKey{healthy, ints, texts, clock},
					nil,
					part,
				)).To(refuse())
				Expect(read(ctx, db, healthy)).To(Equal(all))
				Expect(
					db.DeleteTimeRange(ctx, []cesium.ChannelKey{healthy}, nil, part),
				).
					To(Succeed())
				Expect(read(ctx, db, healthy)).
					To(Equal(slices.Concat(first, second[:4], third)))
				Expect(db.Close(ctx)).To(Succeed())
			})
		})
	})
})
