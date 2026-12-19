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
	"path"
	"slices"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// A delete of v0.62.0 stored a start of 0 or an end of 1 ns for a domain. While such a
// domain has no place, readers do not see it, and a delete over it must hold once a
// later Open places it.
var _ = Describe("Check: a delete over a domain with no place", func() {
	const pointerSize = 26
	var (
		disk         *FaultyFS
		clock, value cesium.ChannelKey
	)
	BeforeEach(func() {
		DeferCleanup(func() { disk = nil })
	})
	BeforeEach(func() {
		disk = WrapFaultyFS(xfs.NewMem())
		clock, value = GenerateChannelKey(), GenerateChannelKey()
	})
	indexFile := func(key cesium.ChannelKey) string {
		return path.Join(channelKeyToPath(key), "index.domain")
	}
	readIndex := func(key cesium.ChannelKey) []byte {
		GinkgoHelper()
		return MustSucceed(xfs.ReadFile(disk, indexFile(key)))
	}
	writeIndex := func(key cesium.ChannelKey, b []byte) {
		GinkgoHelper()
		Expect(xfs.WriteFile(disk, indexFile(key), b)).To(Succeed())
	}
	setRange := func(b []byte, i int, start, end telem.TimeStamp) {
		binary.LittleEndian.PutUint64(b[i*pointerSize:], uint64(start))
		binary.LittleEndian.PutUint64(b[i*pointerSize+8:], uint64(end))
	}
	// split splits entry i of b, a copy of an index file, after its first n samples.
	split := func(b []byte, i, n int) []byte {
		entry := b[i*pointerSize : (i+1)*pointerSize]
		left, right := slices.Clone(entry), slices.Clone(entry)
		offset := binary.LittleEndian.Uint32(entry[18:])
		size := binary.LittleEndian.Uint32(entry[22:])
		binary.LittleEndian.PutUint32(left[22:], uint32(8*n))
		binary.LittleEndian.PutUint32(right[18:], offset+uint32(8*n))
		binary.LittleEndian.PutUint32(right[22:], size-uint32(8*n))
		return slices.Concat(b[:i*pointerSize], left, right, b[(i+1)*pointerSize:])
	}
	// create writes a session on both channels at each of sessions, in seconds. The
	// sample of the data channel at a stamp is the stamp in seconds.
	create := func(ctx SpecContext, sessions ...[]telem.TimeStamp) {
		GinkgoHelper()
		db := openDBOnFS(ctx, disk)
		createWithIndex(ctx, db, clock, value, telem.Int64T)
		for _, stamps := range sessions {
			values := make([]int64, len(stamps))
			for i, s := range stamps {
				values[i] = int64(s)
			}
			Expect(write(ctx, db, stamps[0]*telem.SecondTS, telem.MultiFrame(
				[]cesium.ChannelKey{clock, value},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(slices.Clone(stamps)...),
					telem.NewSeriesV(values...),
				},
			))).To(Succeed())
		}
		Expect(db.Close(ctx)).To(Succeed())
	}
	// reopen opens the DB, runs change, and closes the DB.
	reopen := func(ctx SpecContext, change func(db *cesium.DB)) {
		GinkgoHelper()
		db, _ := openReporting(ctx, disk)
		change(db)
		Expect(db.Close(ctx)).To(Succeed())
	}
	remove := func(
		ctx SpecContext,
		start, end telem.TimeStamp,
		keys ...cesium.ChannelKey,
	) {
		GinkgoHelper()
		reopen(ctx, func(db *cesium.DB) {
			Expect(db.DeleteTimeRange(ctx, keys, start.Range(end))).To(Succeed())
		})
	}
	// samples returns the samples of key at each second from 1 to 49.
	samples := func(ctx SpecContext, key cesium.ChannelKey) []int64 {
		GinkgoHelper()
		var found []int64
		reopen(ctx, func(db *cesium.DB) {
			for s := telem.TimeStamp(1); s < 50; s++ {
				fr := MustSucceed(db.Read(
					ctx,
					(s * telem.SecondTS).SpanRange(telem.Nanosecond),
					key,
				))
				for _, series := range fr.Get(key).Series {
					for at := 0; at < len(series.Data); at += 8 {
						v := int64(binary.LittleEndian.Uint64(series.Data[at:]))
						if key == clock {
							v /= int64(telem.SecondTS)
						}
						found = append(found, v)
					}
				}
			}
		})
		return found
	}
	first := []telem.TimeStamp{12, 13, 14}
	second := []telem.TimeStamp{20, 21, 22, 23}
	third := []telem.TimeStamp{30, 31}
	const sec = telem.SecondTS
	kept := []int64{12, 13, 14, 30, 31}

	It("Should keep a sample with a lost end deleted when a later write covered it",
		func(ctx SpecContext) {
			create(
				ctx,
				first,
				[]telem.TimeStamp{18, 19, 20},
				third,
				[]telem.TimeStamp{40},
			)
			b := split(readIndex(value), 1, 2)
			setRange(b, 1, 18*sec, 19*sec+1)
			setRange(b, 2, 19*sec+1, 1)
			// v0.62.0 took a second write at 20 s, since the lost end left the stamp
			// free. Its sample is 40.
			setRange(b, 4, 20*sec, 20*sec+1)
			writeIndex(value, slices.Concat(
				b[:3*pointerSize], b[4*pointerSize:], b[3*pointerSize:4*pointerSize],
			))
			Expect(
				samples(ctx, value),
			).To(Equal([]int64{12, 13, 14, 18, 19, 40, 30, 31}))
			remove(ctx, 20*sec, 20*sec+1, value)
			Expect(samples(ctx, value)).To(Equal([]int64{12, 13, 14, 18, 19, 30, 31}))
		})

	DescribeTable(
		"Should keep the samples deleted when the clock gets its stamps again",
		func(ctx SpecContext, start, end telem.TimeStamp, left []int64) {
			create(ctx, first, second, third)
			stamps, b := readIndex(clock), readIndex(value)
			setRange(b, 1, 0, 23*sec+1)
			writeIndex(value, b)
			writeIndex(clock, slices.Concat(
				stamps[:pointerSize], stamps[2*pointerSize:],
			))
			Expect(samples(ctx, value)).To(Equal(kept))
			remove(ctx, start, end, value)
			writeIndex(clock, stamps)
			Expect(samples(ctx, value)).To(Equal(left))
		},
		Entry("after a delete of the gap alone", 14*sec+1, 30*sec, kept),
		Entry("after a delete that reaches into both neighbors",
			14*sec, 30*sec+1, []int64{12, 13, 31}),
	)

	DescribeTable("Should keep the samples deleted when a file reads again",
		func(ctx SpecContext, lostData, still bool) {
			create(ctx, first, second, third)
			stamps, b := readIndex(clock), readIndex(value)
			setRange(stamps, 1, 0, 23*sec+1)
			writeIndex(clock, stamps)
			if lostData {
				setRange(b, 1, 0, 23*sec+1)
				writeIndex(value, b)
			}
			disk.SetOptions(WithFailReadAt("1.domain"))
			db, errs := openReporting(ctx, disk)
			Expect(errs).To(Receive(MatchError(ErrFault)))
			if !still {
				disk.SetOptions()
			}
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{clock, value},
				(14*sec + 1).Range(30*sec),
			)).To(Succeed())
			disk.SetOptions()
			Expect(db.Close(ctx)).To(Succeed())
			Expect(samples(ctx, clock)).To(Equal(kept))
			Expect(samples(ctx, value)).To(Equal(kept))
		},
		Entry("of the clock alone", false, false),
		Entry("of the clock and its data channel", true, false),
		Entry("of the clock alone, after the delete", false, true),
		Entry("of the clock and its data channel, after the delete", true, true),
	)

	DescribeTable(
		"Should fail a delete of a part of a domain whose file can read again",
		func(ctx SpecContext, lostData, still bool, start, end telem.TimeStamp) {
			create(ctx, first, second, third)
			stamps, b := readIndex(clock), readIndex(value)
			setRange(stamps, 1, 0, 23*sec+1)
			writeIndex(clock, stamps)
			if lostData {
				setRange(b, 1, 0, 23*sec+1)
				writeIndex(value, b)
			}
			disk.SetOptions(WithFailReadAt("1.domain"))
			db, errs := openReporting(ctx, disk)
			Expect(errs).To(Receive(MatchError(ErrFault)))
			if !still {
				disk.SetOptions()
			}
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{value, clock},
				start.Range(end),
			)).To(MatchError(ContainSubstring("cannot delete a part of the domain")))
			disk.SetOptions()
			Expect(readIndex(clock)).To(Equal(stamps))
			Expect(readIndex(value)).To(Equal(b))
			Expect(db.Close(ctx)).To(Succeed())
			all := []int64{12, 13, 14, 20, 21, 22, 23, 30, 31}
			Expect(samples(ctx, clock)).To(Equal(all))
			Expect(samples(ctx, value)).To(Equal(all))
		},
		Entry("from the left, of the clock alone", false, false, 14*sec, 22*sec),
		Entry("from the left", true, false, 14*sec, 22*sec),
		Entry("from the right", true, false, 22*sec, 30*sec+1),
		Entry("inside", true, false, 21*sec, 22*sec),
		Entry("from the left, while it does not read", true, true, 14*sec+1, 22*sec),
		Entry("inside, while it does not read", true, true, 21*sec, 22*sec),
		Entry("inside, of the clock alone, while it does not read",
			false, true, 21*sec, 22*sec),
	)

	DescribeTable(
		"Should keep a domain that no Open can place after a delete of its part",
		func(ctx SpecContext, start, end telem.TimeStamp, now, later []int64) {
			create(ctx, first, second, third)
			stamps, b := readIndex(clock), readIndex(value)
			setRange(b, 1, 0, 23*sec+1)
			writeIndex(value, b)
			writeIndex(clock, slices.Concat(
				stamps[:pointerSize], stamps[2*pointerSize:],
			))
			remove(ctx, start, end, value)
			Expect(samples(ctx, value)).To(Equal(now))
			writeIndex(clock, stamps)
			Expect(samples(ctx, value)).To(Equal(later))
		},
		Entry("from the left", 14*sec, 22*sec,
			[]int64{12, 13, 30, 31}, []int64{12, 13, 20, 21, 22, 23, 30, 31}),
		Entry("from the right", 22*sec, 30*sec+1,
			[]int64{12, 13, 14, 31}, []int64{12, 13, 14, 20, 21, 22, 23, 31}),
	)

	DescribeTable(
		"Should refuse a delete of the clock alone under samples that can read again",
		// dataFirst is true when a delete of the data follows the refusal.
		func(ctx SpecContext, lostClock, dataFirst bool, start, end telem.TimeStamp) {
			create(ctx, first, second, third)
			stamps, b := readIndex(clock), readIndex(value)
			setRange(b, 1, 0, 23*sec+1)
			writeIndex(value, b)
			if lostClock {
				setRange(stamps, 1, 0, 23*sec+1)
				writeIndex(clock, stamps)
			}
			disk.SetOptions(WithFailReadAt("1.domain"))
			db, errs := openReporting(ctx, disk)
			Expect(errs).To(Receive(MatchError(ErrFault)))
			disk.SetOptions()
			removeClock := func() error {
				return db.DeleteTimeRange(
					ctx, []cesium.ChannelKey{clock}, start.Range(end),
				)
			}
			Expect(removeClock()).To(MatchError(ContainSubstring(
				"channel <%d>: cannot delete the timestamps of the domain", value,
			)))
			Expect(readIndex(clock)).To(Equal(stamps))
			Expect(readIndex(value)).To(Equal(b))
			if dataFirst {
				Expect(db.DeleteTimeRange(
					ctx, []cesium.ChannelKey{value}, (14*sec + 1).Range(30*sec),
				)).To(Succeed())
				Expect(removeClock()).To(Succeed())
			}
			Expect(db.Close(ctx)).To(Succeed())
			left := []int64{12, 13, 14, 20, 21, 22, 23, 30, 31}
			if dataFirst {
				left = kept
			}
			Expect(samples(ctx, clock)).To(Equal(left))
			Expect(samples(ctx, value)).To(Equal(left))
		},
		Entry("with the stamps in reads", false, false, 20*sec, 23*sec+1),
		Entry("with the stamps out of reads too", true, false, 14*sec+1, 30*sec),
		Entry("with the stamps in reads, until the data goes first",
			false, true, 20*sec, 23*sec+1),
		Entry("with the stamps out of reads too, until the data goes first",
			true, true, 14*sec+1, 30*sec),
	)

	It("Should delete the clock alone under samples whose file is gone", func(
		ctx SpecContext,
	) {
		create(ctx, first, second, third)
		b := readIndex(value)
		setRange(b, 1, 0, 23*sec+1)
		writeIndex(value, b)
		Expect(
			disk.Remove(path.Join(channelKeyToPath(value), "1.domain")),
		).To(Succeed())
		remove(ctx, 14*sec+1, 30*sec, clock)
		Expect(samples(ctx, clock)).To(Equal(kept))
		Expect(readIndex(value)).To(Equal(b))
	})

	// namedRange returns the range that text, a refusal, tells a person to delete. The
	// end leaves out the date and time parts that it shares with the start.
	namedRange := func(text string) telem.TimeRange {
		GinkgoHelper()
		const layout = "2006-01-02T15:04:05"
		_, rest, _ := strings.Cut(text, "delete all of ")
		start, rest, _ := strings.Cut(rest, "Z - ")
		end, _, found := strings.Cut(rest, " (")
		Expect(found).To(BeTrue(), text)
		whole, _, _ := strings.Cut(end, ".")
		end = start[:len(layout)-len(whole)] + end
		return telem.TimeRange{
			Start: telem.TimeStamp(MustSucceed(time.Parse(layout, start)).UnixNano()),
			End:   telem.TimeStamp(MustSucceed(time.Parse(layout, end)).UnixNano()),
		}
	}

	DescribeTable("Should name a range that a person can delete, to the nanosecond",
		func(ctx SpecContext, lostClock, still, clockAlone bool) {
			sessions := [][]telem.TimeStamp{
				{12*sec + 100_000_001, 14*sec + 123_456_789},
				{20*sec + 987_654_321, 21 * sec, 23*sec + 500_000_007},
				{30*sec + 250_000_003, 31 * sec},
			}
			db := openDBOnFS(ctx, disk)
			createWithIndex(ctx, db, clock, value, telem.Int64T)
			for _, stamps := range sessions {
				values := make([]int64, len(stamps))
				for i, s := range stamps {
					values[i] = int64(s)
				}
				Expect(write(ctx, db, stamps[0], telem.MultiFrame(
					[]cesium.ChannelKey{clock, value},
					[]telem.Series{telem.NewSeries(stamps), telem.NewSeries(values)},
				))).To(Succeed())
			}
			Expect(db.Close(ctx)).To(Succeed())
			lost := []cesium.ChannelKey{value}
			if lostClock {
				lost = append(lost, clock)
			}
			for _, key := range lost {
				b := readIndex(key)
				setRange(b, 1, 0, 23*sec+500_000_007+1)
				writeIndex(key, b)
			}
			disk.SetOptions(WithFailReadAt("1.domain"))
			db, errs := openReporting(ctx, disk)
			Expect(errs).To(Receive(MatchError(ErrFault)))
			if !still {
				disk.SetOptions()
			}

			both := []cesium.ChannelKey{value, clock}
			keys, tr := both, (15 * sec).Range(22*sec)
			if clockAlone {
				keys, tr = []cesium.ChannelKey{clock}, (15 * sec).Range(30*sec)
			}
			err := db.DeleteTimeRange(ctx, keys, tr)
			Expect(err).To(MatchError(ContainSubstring("delete all of ")))
			if clockAlone {
				Expect(db.DeleteTimeRange(
					ctx, []cesium.ChannelKey{value}, namedRange(err.Error()),
				)).To(Succeed())
				Expect(db.DeleteTimeRange(ctx, keys, tr)).To(Succeed())
			} else {
				named := namedRange(err.Error())
				err = db.DeleteTimeRange(ctx, keys, named)
				// A refusal names the place of one channel. When both channels have a
				// domain out of reads, the second one can need more.
				if lostClock && err != nil {
					next := namedRange(err.Error())
					Expect(next.ContainsRange(named)).To(BeTrue())
					err = db.DeleteTimeRange(ctx, keys, next)
				}
				Expect(err).ToNot(HaveOccurred())
			}
			disk.SetOptions()
			Expect(db.Close(ctx)).To(Succeed())

			reopen(ctx, func(db *cesium.DB) {
				for _, key := range both {
					var found []telem.TimeStamp
					for _, series := range MustSucceed(
						db.Read(ctx, telem.TimeRangeMax, key),
					).Get(key).Series {
						for at := 0; at < len(series.Data); at += 8 {
							found = append(found, telem.TimeStamp(
								binary.LittleEndian.Uint64(series.Data[at:]),
							))
						}
					}
					Expect(found).To(Equal(slices.Concat(sessions[0], sessions[2])))
				}
			})
		},
		Entry("after a refusal of a part, once the clock reads again",
			false, false, false),
		Entry("after a refusal of a part, while the clock does not read",
			false, true, false),
		Entry("after a refusal of a part, with the clock out of reads too",
			true, false, false),
		Entry("after a refusal of the clock alone", false, false, true),
		Entry("after a refusal of the clock alone, with the clock out of reads too",
			true, false, true),
	)
})
