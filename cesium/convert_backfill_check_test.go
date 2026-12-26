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
	"cmp"
	"encoding/binary"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// rolled is the start of an oldPtr that a roll to a new file made: v0.62 starts its
// time range at the end of the pointer before it.
const rolled telem.TimeStamp = -1

// oldPtr is a pointer of an old root of index key 1 and int64 key 2, which key 1 times:
// the stamps that it holds in data file file, and the start of its time range, all in
// seconds, or rolled. Each data sample holds its stamp.
type oldPtr struct {
	file   uint16
	start  telem.TimeStamp
	stamps []telem.TimeStamp
}

// oldRoot returns the old root that ptrs make. The bytes of each pointer follow those
// of the pointers before it in its file, in the order given, and its time range ends
// just after its last stamp. A rolled pointer starts at the end of the pointer before
// it in the order given. index.domain holds the pointers in time order, as v0.62
// keeps them. Both keys hold the same pointers.
func oldRoot(ptrs ...oldPtr) []oldlayout.Key {
	var (
		pointers = make([]oldlayout.Pointer, 0, len(ptrs))
		files    = map[uint16][]byte{}
		counter  uint16
	)
	for _, ptr := range ptrs {
		start := ptr.start * telem.SecondTS
		if ptr.start == rolled {
			start = pointers[len(pointers)-1].End
		}
		pointers = append(pointers, oldlayout.Pointer{
			Start:  start,
			End:    ptr.stamps[len(ptr.stamps)-1]*telem.SecondTS + 1,
			File:   ptr.file,
			Offset: uint32(len(files[ptr.file])),
			Size:   uint32(8 * len(ptr.stamps)),
		})
		for _, s := range ptr.stamps {
			files[ptr.file] = binary.LittleEndian.AppendUint64(
				files[ptr.file],
				uint64(s*telem.SecondTS),
			)
		}
		counter = max(counter, ptr.file)
	}
	slices.SortFunc(pointers, func(a, b oldlayout.Pointer) int {
		return cmp.Compare(a.Start, b.Start)
	})
	key := func(ch oldlayout.Channel) oldlayout.Key {
		ch.Version = 3
		return oldlayout.Key{
			Channel:  ch,
			Counter:  uint32(counter),
			Pointers: pointers,
			Files:    files,
		}
	}
	return []oldlayout.Key{
		key(oldlayout.Channel{Key: 1, DataType: telem.TimestampT, IsIndex: true}),
		key(oldlayout.Channel{Key: 2, DataType: telem.Int64T, Index: 1}),
	}
}

// readBoth returns the stamps of key 1 and the samples of key 2 that db reads in tr.
func readBoth(
	ctx SpecContext,
	db *cesium.DB,
	tr telem.TimeRange,
) ([]telem.TimeStamp, []telem.TimeStamp) {
	GinkgoHelper()
	fr := MustSucceed(db.Read(ctx, tr, 1, 2))
	stamps := make([]telem.TimeStamp, 0, fr.Get(1).Len())
	values := make([]telem.TimeStamp, 0, fr.Get(2).Len())
	for _, s := range fr.Get(1).Series {
		stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
	}
	for _, s := range fr.Get(2).Series {
		values = append(values, s.Unmarshal[telem.TimeStamp]()...)
	}
	return stamps, values
}

// expectOldReads expects the converted root of ptrs to read what expectRootReads
// expects of that root.
func expectOldReads(ctx SpecContext, ptrs ...oldPtr) {
	GinkgoHelper()
	root := oldRoot(ptrs...)
	expectRootReads(ctx, root, root)
}

// oldStamps returns the stamps that the pointers of k hold in the bytes of its files,
// in the order of the pointers, as the old layout reads them.
func oldStamps(k oldlayout.Key) []telem.TimeStamp {
	var out []telem.TimeStamp
	for _, p := range k.Pointers {
		b := k.Files[p.File][p.Offset : p.Offset+p.Size]
		for ; len(b) > 0; b = b[8:] {
			out = append(out, telem.TimeStamp(binary.LittleEndian.Uint64(b)))
		}
	}
	return out
}

// expectRootReads expects the converted root got to read each stamp that the old
// layout reads of root want over all time and that rises above every stamp it reads
// before, over all time and over the time range of each pointer of want, and each data
// sample to hold its stamp. The old layout reads a stamp that a writer wrote again as
// many times as it was written, and the conversion cuts a stamp at or below a stamp
// before it.
func expectRootReads(ctx SpecContext, want, got []oldlayout.Key) {
	GinkgoHelper()
	fs := xfs.NewMem()
	Expect(oldlayout.Write(fs, got...)).To(Succeed())
	var written []telem.TimeStamp
	for _, s := range oldStamps(want[0]) {
		if len(written) == 0 || s > written[len(written)-1] {
			written = append(written, s)
		}
	}
	Expect(written).ToNot(BeEmpty())
	db := openDBOnFS(ctx, fs)
	stop := StartRun(db.Run)
	ranges := make([]telem.TimeRange, 0, 1+len(want[0].Pointers))
	ranges = append(ranges, telem.TimeRangeMax)
	for _, p := range want[0].Pointers {
		ranges = append(ranges, p.TimeRange)
	}
	for _, tr := range ranges {
		in := slices.DeleteFunc(slices.Clone(written), func(s telem.TimeStamp) bool {
			return !tr.ContainsStamp(s)
		})
		stamps, values := readBoth(ctx, db, tr)
		Expect(stamps).To(Equal(in), "stamps in %s", tr)
		Expect(values).To(Equal(stamps), "samples in %s", tr)
	}
	stop()
	Expect(db.Close(ctx)).To(Succeed())
}

var _ = Describe("Check: the conversion of an old file that a backfill wrote", func() {
	DescribeTable("Should read each stamp that the old layout reads, in order",
		expectOldReads,
		Entry("of an earlier session after a later one",
			oldPtr{1, 30, []telem.TimeStamp{30, 35}},
			oldPtr{1, 10, []telem.TimeStamp{10, 15}},
		),
		Entry("of three sessions out of time order",
			oldPtr{1, 50, []telem.TimeStamp{50, 51, 52}},
			oldPtr{1, 10, []telem.TimeStamp{10, 11}},
			oldPtr{1, 30, []telem.TimeStamp{30, 31, 32, 33}},
		),
		Entry("of an earlier session between two later ones",
			oldPtr{1, 30, []telem.TimeStamp{30, 31}},
			oldPtr{1, 10, []telem.TimeStamp{10, 11, 12}},
			oldPtr{1, 40, []telem.TimeStamp{40, 41}},
		),
	)
})
