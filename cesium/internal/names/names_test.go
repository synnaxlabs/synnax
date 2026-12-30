// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package names_test

import (
	"math"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/names"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Names", func() {
	DescribeTable("ParseDir should read each name that Dir makes",
		func(key channel.Key, name string) {
			Expect(names.Dir(key)).To(Equal(name))
			Expect(MustBeOK(names.ParseDir(name))).To(Equal(key))
		},
		Entry("zero", channel.Key(0), "0"),
		Entry("a small key", channel.Key(7), "7"),
		Entry("the highest key", channel.Key(math.MaxUint32), "4294967295"),
	)
	DescribeTable("ParseDir should refuse a name that Dir does not make",
		func(name string) {
			_, ok := names.ParseDir(name)
			Expect(ok).To(BeFalse())
		},
		Entry("a leading zero", "07"),
		Entry("a sign", "+7"),
		Entry("a key past 32 bits", "4294967296"),
		Entry("a directory that an old delete renamed", "7-DELETE-1"),
		Entry("no name", ""),
	)

	It("ListDirs should list the channel directories in rising order", func() {
		fs := xfs.NewMem()
		for _, dir := range []string{"10", "9", "07", "7-DELETE-1", "other"} {
			MustSucceed(fs.Sub(dir))
		}
		file := MustSucceed(fs.Open("8", os.O_CREATE|os.O_WRONLY))
		Expect(file.Close()).To(Succeed())
		Expect(names.ListDirs(fs)).To(Equal([]channel.Key{9, 10}))
	})

	It("ListDirs should return the error of the listing", func() {
		root := xfs.NewMem()
		fs := MustSucceed(root.Sub("gone"))
		Expect(root.Remove("gone")).To(Succeed())
		Expect(names.ListDirs(fs)).Error().To(MatchError(os.ErrNotExist))
	})

	DescribeTable(
		"Should make the path of each file of a segment",
		func(got, want string) { Expect(got).To(Equal(want)) },
		Entry("Segment", names.Segment(7, 0xab), "7/00000000000000ab.seg"),
		Entry("Check", names.Check(7, 0xab), "7/00000000000000ab.chk"),
		Entry("Data of an old data file", names.Data(7, 0xab, 3), "7/3.domain"),
		Entry(
			"Data of a segment file",
			names.Data(7, 0xab, 0),
			"7/00000000000000ab.seg",
		),
	)

	DescribeTable("ParseNumber should read 16 hex digits and the suffix alone",
		func(name, suffix string, want uint64, ok bool) {
			got, isNumber := names.ParseNumber(name, suffix)
			Expect(isNumber).To(Equal(ok))
			Expect(got).To(Equal(want))
		},
		Entry("a segment", "00000000000000ab.seg", ".seg", uint64(0xab), true),
		Entry("the highest", "ffffffffffffffff.log", ".log",
			uint64(math.MaxUint64), true),
		Entry("digits alone", "00000000000000ab", "", uint64(0xab), true),
		Entry("another suffix", "00000000000000ab.seg", ".log", uint64(0), false),
		Entry("too few digits", "ab.seg", ".seg", uint64(0), false),
		Entry("too many digits", "000000000000000ab.seg", ".seg", uint64(0), false),
		Entry("no hex digits", "000000000000000g.seg", ".seg", uint64(0), false),
		Entry("a file set aside", "00000000000000ab.seg.unrecovered", ".seg",
			uint64(0), false),
	)

	DescribeTable("ParseOldData should read the number of an old data file alone",
		func(name string, want uint16, ok bool) {
			got, isOld := names.ParseOldData(name)
			Expect(isOld).To(Equal(ok))
			Expect(got).To(Equal(want))
		},
		Entry("a file", "7.domain", uint16(7), true),
		Entry("the highest", "65535.domain", uint16(math.MaxUint16), true),
		Entry("above the highest", "65536.domain", uint16(0), false),
		Entry("zero", "0.domain", uint16(0), false),
		Entry("a leading zero", "07.domain", uint16(0), false),
		Entry("the index", "index.domain", uint16(0), false),
		Entry("no suffix", "7", uint16(0), false),
		Entry("a segment", "00000000000000ab.seg", uint16(0), false),
	)

	DescribeTable("Should tell the kinds of files apart",
		func(name string, segment, undone, unrecovered bool) {
			Expect(names.IsSegmentOrCheck(name)).To(Equal(segment))
			Expect(names.IsUndone(name)).To(Equal(undone))
			Expect(names.IsUnrecovered(name)).To(Equal(unrecovered))
		},
		Entry("a segment", "00000000000000ab.seg", true, false, false),
		Entry("a check file", "00000000000000ab.chk", true, false, false),
		Entry("a file that an undo renamed",
			"00000000000000ab.seg.0000000000000001.undone", false, true, false),
		Entry("a segment set aside",
			"00000000000000ab.seg.unrecovered", false, false, true),
		Entry("a second one set aside",
			"00000000000000ab.seg.unrecovered.2", false, false, true),
		Entry("one set aside that an undo renamed",
			"00000000000000ab.seg.unrecovered.0000000000000001.undone",
			false, true, true),
		Entry("the channel file", names.Channel, false, false, false),
		Entry("the mark of a dropped key", names.Dropped, false, false, false),
		Entry("an old data file", "3.domain", false, false, false),
	)
})
