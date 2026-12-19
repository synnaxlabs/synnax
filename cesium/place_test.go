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
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe(
	"Open of a v0.62.0 root whose delete lost a bound of a domain",
	func() {
		// The stamps of each domain, in seconds. The sample of a data channel at a
		// stamp is
		// the stamp in seconds: an integer, or that number of letters.
		type seconds = []telem.TimeStamp
		var (
			first  = seconds{12, 13, 14, 15, 16, 17, 18}
			second = seconds{20, 21, 22, 23, 24, 25, 26, 27}
			third  = seconds{30, 31, 32, 33}
			all    = slices.Concat(first, second, third)

			disk               fs.FS
			clock, ints, texts cesium.ChannelKey
			root               map[cesium.ChannelKey]*oldlayout.Key
		)
		// span is the range of the old pointer of the stamps d.
		span := func(d seconds) telem.TimeRange {
			return (d[0] * telem.SecondTS).Range(d[len(d)-1]*telem.SecondTS + 1)
		}
		// create builds, in root, the old layout of a clock and two data channels on
		// it, with one pointer for each domain. The clock has one pointer when whole is
		// true.
		create := func(whole bool, domains ...seconds) {
			key := func(ch oldlayout.Channel) *oldlayout.Key {
				ch.Version = 3
				return &oldlayout.Key{
					Channel: ch,
					Counter: 1,
					Files:   map[uint16][]byte{},
				}
			}
			root = map[cesium.ChannelKey]*oldlayout.Key{
				clock: key(oldlayout.Channel{
					Key:      clock,
					Index:    clock,
					IsIndex:  true,
					DataType: telem.TimestampT,
				}),
				ints: key(
					oldlayout.Channel{Key: ints, Index: clock, DataType: telem.Int64T},
				),
				texts: key(
					oldlayout.Channel{
						Key:      texts,
						Index:    clock,
						DataType: telem.StringT,
					},
				),
			}
			add := func(k cesium.ChannelKey, tr telem.TimeRange, b []byte) {
				r := root[k]
				r.Pointers = append(r.Pointers, oldlayout.Pointer{
					TimeRange: tr,
					File:      1,
					Offset:    uint32(len(r.Files[1])),
					Size:      uint32(len(b)),
				})
				r.Files[1] = append(r.Files[1], b...)
			}
			if whole {
				stamps := slices.Concat(domains...)
				add(clock, span(stamps), telem.NewSeriesSecondsTSV(stamps...).Data)
			}
			for _, d := range domains {
				if !whole {
					add(
						clock,
						span(d),
						telem.NewSeriesSecondsTSV(slices.Clone(d)...).Data,
					)
				}
				var numbers, words []byte
				for _, s := range d {
					numbers = binary.LittleEndian.AppendUint64(numbers, uint64(s))
					words = binary.LittleEndian.AppendUint32(words, uint32(s))
					words = append(words, strings.Repeat("a", int(s))...)
				}
				add(ints, span(d), numbers)
				add(texts, span(d), words)
			}
		}
		BeforeEach(func() {
			disk = fs.NewMem()
			clock, ints, texts = GenerateChannelKey(),
				GenerateChannelKey(),
				GenerateChannelKey()
		})
		// setRange stores tr as the range of domain i of the channel key.
		setRange := func(key cesium.ChannelKey, i int, tr telem.TimeRange) {
			root[key].Pointers[i].TimeRange = tr
		}
		loseStart := func(key cesium.ChannelKey, i int) {
			root[key].Pointers[i].TimeRange.Start = 0
		}
		// open writes root to disk and opens the DB on it, which converts it.
		open := func(ctx SpecContext) *cesium.DB {
			GinkgoHelper()
			Expect(oldlayout.Write(
				disk,
				*root[clock],
				*root[ints],
				*root[texts],
			)).To(Succeed())
			return mustOpenDBOnFS(ctx, disk)
		}
		// read returns the stamps that the channel key holds a sample at, in seconds,
		// and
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
					Expect(
						SeriesAt(fr, 0),
					).To(MatchSeriesData(telem.NewSeriesV(int64(s))))
				case texts:
					Expect(SeriesAt(fr, 0)).
						To(MatchSeriesData(telem.NewSeriesV(strings.Repeat("a", int(s)))))
				}
			}
			return found
		}
		// expectReads converts root and expects each channel to read want.
		expectReads := func(ctx SpecContext, want seconds) {
			GinkgoHelper()
			db := open(ctx)
			for _, key := range []cesium.ChannelKey{clock, ints, texts} {
				Expect(read(ctx, db, key)).To(Equal(want))
			}
		}

		DescribeTable(
			"Should read each sample at its own stamp after a lost start",
			func(ctx SpecContext, whole bool, ofClock, ofData []int) {
				create(whole, first, second, third)
				for _, i := range ofClock {
					loseStart(clock, i)
				}
				for _, i := range ofData {
					loseStart(ints, i)
					loseStart(texts, i)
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
				create(whole, first, seconds{20}, third)
				// The delete of v0.62.0 starts the domain 1 ns after the last stamp
				// that it
				// cut, and not at the sample.
				lost := (19*telem.SecondTS + 1).Range(1)
				if ofClock {
					setRange(clock, 1, lost)
				}
				if ofData {
					setRange(ints, 1, lost)
					setRange(texts, 1, lost)
				}
				expectReads(ctx, slices.Concat(first, seconds{20}, third))
			},
			Entry("of a data channel", true, false, true),
			Entry("of a clock", false, true, false),
		)

		It("Should not read a domain with a lost start past the end of its clock", func(
			ctx SpecContext,
		) {
			create(false, first, second, third)
			// The clock ends before the samples do.
			setRange(clock, 1, (20 * telem.SecondTS).Range(26*telem.SecondTS))
			loseStart(ints, 1)
			loseStart(texts, 1)
			db := open(ctx)
			rest := slices.Concat(first, third)
			Expect(read(ctx, db, ints)).To(Equal(rest))
			Expect(read(ctx, db, texts)).To(Equal(rest))
		})

		Describe("A start of 0 that is right", func() {
			zero := seconds{0, 1, 2, 3, 4, 5}
			It("Should read as stored", func(ctx SpecContext) {
				create(false, zero, second)
				expectReads(ctx, slices.Concat(zero, second))
			})

			It("Should read up to the end of a clock that a crash cut", func(
				ctx SpecContext,
			) {
				create(false, zero)
				setRange(clock, 0, telem.TimeStamp(0).Range(3*telem.SecondTS+1))
				root[clock].Pointers[0].Size = 4 * 8
				expectReads(ctx, zero[:4])
			})
		})

		It(
			"Should read each stamp of a clock domain whose range runs over the next one",
			func(ctx SpecContext) {
				create(false, first, second, third)
				// The stored range of the domain starts at 0 and ends inside the next
				// one.
				// Conversion places the domain by its own stamps.
				setRange(clock, 1, telem.TimeStamp(0).Range(30*telem.SecondTS+1))
				expectReads(ctx, all)
			},
		)
	},
)
