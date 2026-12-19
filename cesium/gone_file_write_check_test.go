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
	"encoding/binary"
	"io/fs"
	"path"
	"slices"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

// A crash can lose the data file of one domain. The other domains and the new samples
// must not pay for it when a change writes the whole index, also in a channel where a
// delete of v0.62.0 stored a start of 0 or an end of 1 ns.
var _ = Describe("Check: a channel with a data file that is gone", func() {
	const (
		pointerSize = 26
		sec         = telem.SecondTS
	)
	type change struct {
		// start and end are the bounds that the index gets for the second domain, in
		// seconds. An end of 1 stands for 1 ns.
		start, end telem.TimeStamp
		// deleted is a range that a person deletes after the open.
		deleted telem.TimeRange
		// backfill is the first second of a write before every domain.
		backfill int64
		// ofClock is true when the file that is gone and the bounds are of the clock.
		ofClock bool
	}
	DescribeTable("Should store new samples, and read every domain with a file",
		func(ctx SpecContext, c change) {
			disk := xfs.NewMem()
			clock, value := GenerateChannelKey(), GenerateChannelKey()
			keys := []cesium.ChannelKey{clock, value}
			// Each session fills its own file.
			opt := cesium.WithFileSizeCap(24)
			frame := func(from int64) telem.Frame[cesium.ChannelKey] {
				return telem.MultiFrame(keys, []telem.Series{
					telem.NewSeriesSecondsTSV(
						telem.TimeStamp(from),
						telem.TimeStamp(from+1),
						telem.TimeStamp(from+2),
					),
					telem.NewSeriesV(from, from+1, from+2),
				})
			}
			store := func(ctx context.Context, db *cesium.DB, from int64) error {
				return write(ctx, db, telem.TimeStamp(from)*sec, frame(from))
			}
			db := openDBOnFS(ctx, disk, opt)
			createWithIndex(ctx, db, clock, value, telem.Int64T)
			for _, from := range []int64{10, 20, 30} {
				Expect(store(ctx, db, from)).To(Succeed())
			}
			Expect(db.Close(ctx)).To(Succeed())

			key := value
			if c.ofClock {
				key = clock
			}
			index := path.Join(channelKeyToPath(key), "index.domain")
			b := MustSucceed(xfs.ReadFile(disk, index))
			Expect(b).To(HaveLen(3 * pointerSize))
			binary.LittleEndian.PutUint64(b[pointerSize:], uint64(c.start*sec))
			if c.end == 1 {
				// An open finds a lost end only of a domain with one sample.
				binary.LittleEndian.PutUint64(b[pointerSize+8:], 1)
				binary.LittleEndian.PutUint32(b[pointerSize+22:], 8)
			}
			Expect(xfs.WriteFile(disk, index, b)).To(Succeed())
			gone := int(binary.LittleEndian.Uint16(b[16:]))
			Expect(binary.LittleEndian.Uint16(b[pointerSize+16:])).
				ToNot(BeEquivalentTo(gone))
			Expect(disk.Remove(path.Join(
				channelKeyToPath(key), strconv.Itoa(gone)+".domain",
			))).To(Succeed())

			read := func(db *cesium.DB, from, to telem.TimeStamp) []int64 {
				GinkgoHelper()
				found := make([]int64, 0, 9)
				for _, s := range MustSucceed(db.Read(
					ctx, (from * sec).Range(to*sec), value,
				)).Get(value).Series {
					found = append(found, s.Unmarshal[int64]()...)
				}
				return found
			}
			db, errs := openReporting(ctx, disk, opt)
			// expectReport expects one report of the file that is gone since the open.
			expectReport := func() {
				GinkgoHelper()
				var err error
				Expect(errs).To(Receive(&err))
				Expect(err).To(beMarked(cesium.ErrFileMissing))
				Expect(
					MustBeOk(errors.AsType[cesium.ChannelError](err)).Key,
				).To(Equal(key))
				Expect(errs).ToNot(Receive())
			}
			// An open that finds a lost bound writes the whole index.
			placed := c.start == 0 || c.end == 1
			if placed {
				expectReport()
			}
			// kept holds the samples of each domain with a file and no lost bound.
			kept := []int64{30, 31, 32}
			if !c.deleted.IsZero() {
				of := []cesium.ChannelKey{value}
				if c.ofClock {
					of = keys
				}
				Expect(db.DeleteTimeRange(ctx, of, nil, c.deleted)).To(Succeed())
				kept = kept[1:]
			}
			if c.backfill > 0 {
				Expect(store(ctx, db, c.backfill)).To(Succeed())
				Expect(read(db, 1, 8)).To(Equal([]int64{2, 3, 4}))
			}
			changed := c.backfill > 0 || !c.deleted.IsZero()
			if changed {
				expectReport()
			}
			if c.backfill > 0 {
				// The next write of the whole index does not report the file again.
				Expect(store(ctx, db, c.backfill+4)).To(Succeed())
				Expect(read(db, 1, 10)).To(Equal([]int64{2, 3, 4, 6, 7, 8}))
			}
			for _, from := range []int64{40, 50} {
				Expect(store(ctx, db, from)).To(Succeed())
			}
			if placed || changed {
				Expect(errs).ToNot(Receive())
			}
			want := slices.Concat(kept, []int64{40, 41, 42, 50, 51, 52})
			Expect(read(db, 28, 60)).To(Equal(want))
			Expect(db.Close(ctx)).To(Succeed())
			db, _ = openReporting(ctx, disk, opt)
			Expect(read(db, 28, 60)).To(Equal(want))
			Expect(db.Close(ctx)).To(Succeed())
		},
		Entry("after an append", change{start: 20}),
		Entry("after a delete", change{start: 20, deleted: (30 * sec).Range(31 * sec)}),
		Entry("after a backfill", change{start: 20, backfill: 2}),
		Entry("after a delete, with the file of the clock gone", change{
			start: 20, deleted: (30 * sec).Range(31 * sec), ofClock: true,
		}),
		Entry("after an open that finds a lost start of the data", change{}),
		Entry(
			"after an open that finds a lost end of the data",
			change{start: 20, end: 1},
		),
		Entry(
			"after an open that finds a lost start of the clock",
			change{ofClock: true},
		),
	)

	DescribeTable("Should delete whole text samples whose file is gone, and no part",
		func(ctx SpecContext, from, to int, whole bool) {
			disk := xfs.NewMem()
			clock, text := GenerateChannelKey(), GenerateChannelKey()
			opt := cesium.WithFileSizeCap(telem.Byte)
			db := openDBOnFS(ctx, disk, opt)
			createWithIndex(ctx, db, clock, text, telem.StringT)
			for _, s := range []telem.TimeStamp{10, 20, 30} {
				Expect(write(ctx, db, s*sec, telem.MultiFrame(
					[]cesium.ChannelKey{clock, text},
					[]telem.Series{
						telem.NewSeriesSecondsTSV(s, s+1, s+2),
						telem.NewSeriesV("a", "bb", "ccc"),
					},
				))).To(Succeed())
			}
			Expect(db.Close(ctx)).To(Succeed())
			index := path.Join(channelKeyToPath(text), "index.domain")
			b := MustSucceed(xfs.ReadFile(disk, index))
			Expect(b).To(HaveLen(3 * pointerSize))
			Expect(disk.Remove(path.Join(
				channelKeyToPath(text),
				strconv.Itoa(int(binary.LittleEndian.Uint16(b[pointerSize+16:])))+
					".domain",
			))).To(Succeed())

			db, errs := openReporting(ctx, disk, opt)
			tr := (telem.TimeStamp(from) * sec).Range(telem.TimeStamp(to) * sec)
			if !whole {
				Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{text}, nil, tr)).
					To(MatchError(fs.ErrNotExist))
				Expect(db.Close(ctx)).To(Succeed())
				Expect(xfs.ReadFile(disk, index)).To(Equal(b))
				return
			}
			Expect(
				db.DeleteTimeRange(ctx, []cesium.ChannelKey{text}, nil, tr),
			).To(Succeed())
			Expect(db.Close(ctx)).To(Succeed())
			Expect(errs).ToNot(Receive())
			db, errs = openReporting(ctx, disk, opt)
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, text))
			Expect(fr.Count()).To(Equal(2))
			for _, series := range fr.Get(text).Series {
				Expect(series).To(MatchSeriesDataV("a", "bb", "ccc"))
			}
			Expect(db.Close(ctx)).To(Succeed())
			Expect(errs).ToNot(Receive())
		},
		Entry("from its start to its end", 20, 23, true),
		Entry("from before it to after it", 15, 25, true),
		Entry("from its start into it", 20, 21, false),
		Entry("from inside it", 21, 25, false),
	)
})
