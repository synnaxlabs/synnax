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
	"os"
	"path"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Repair of a damaged tail over parts", func() {
	DescribeTable("Should cut the samples of each key that parts hold",
		func(ctx SpecContext, writes []telem.Series, kept int64) {
			// Files of 4096 bytes hold 512 stamps. A commit after a full file starts a
			// segment in a new file.
			db := openSizedPartedDB(ctx, true, 4096*telem.Byte)
			keys := []cesium.ChannelKey{clock1, data1}
			chs := append(
				withIndex(clock1, data1, writes[0].DataType),
				testutil.Channel{
					Key:      clock2,
					IsIndex:  true,
					DataType: telem.TimestampT,
				},
			)
			stamp := telem.SecondTS
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Start:    stamp,
				Channels: keys,
				Clock:    clock1,
				Types:    testutil.Types(chs...),
			}))
			// The writer stays open until the crash, so the switches keep the
			// segments that it holds open.
			DeferCleanup(func(ctx SpecContext) { Expect(w.Close(ctx)).To(Succeed()) })
			for _, data := range writes {
				stamps := make([]telem.TimeStamp, data.Len())
				for i := range stamps {
					stamps[i] = stamp
					stamp += telem.MillisecondTS
				}
				MustSucceed2(w.Write(ctx, telem.MultiFrame(
					keys,
					[]telem.Series{telem.NewSeries(stamps), data},
				), nil))
				MustSucceed2(w.Commit(ctx, nil))
			}
			Expect(w.Sync(ctx)).To(Succeed())
			db.catchUp()
			// Writes of another channel give the switches their log entries, and the
			// parts then hold the sealed segments of keys.
			for i := range 2 {
				db.switchHead()
				Expect(write(ctx, db.DB, slot(i+1), telem.UnaryFrame(
					clock2,
					telem.NewSeriesV(slot(i+1)),
				), chs...)).To(Succeed())
			}
			db.switchHead()
			// The database can remove a file that the copy listed, so a copy that fails
			// starts again.
			var crash xfs.FS
			Eventually(func() error {
				crash = xfs.NewMem()
				return xfs.CopyDir(db.fs, crash, "")
			}).Should(Succeed())
			// The open segment of the clock is shorter than a block, so a crash that
			// loses its file loses all of its samples.
			dir := channelKeyToPath(clock1)
			var segs []string
			for _, info := range MustSucceed(crash.List(dir)) {
				if strings.HasSuffix(info.Name(), ".seg") {
					segs = append(segs, info.Name())
				}
			}
			slices.Sort(segs)
			f := MustSucceed(crash.Open(path.Join(dir, segs[len(segs)-1]), os.O_RDWR))
			Expect(MustSucceed(f.Stat()).Size()).To(BeNumerically("<", 4096))
			Expect(f.Truncate(0)).To(Succeed())
			Expect(f.Close()).To(Succeed())
			var reported []error
			re := mustOpenDBOnFS(
				ctx,
				crash,
				cesium.WithPointerLog(),
				cesium.WithFileSizeCap(4096*telem.Byte),
				cesium.WithPartSize(telem.Byte),
				cesium.WithErrorHandler(func(err error) {
					reported = append(reported, err)
				}),
			)
			Expect(reported).To(ConsistOf(SatisfyAll(
				MatchError(place.ErrCorrupt),
				MatchError(ContainSubstring("dropped the samples of key %d", data1)),
				MatchError(ContainSubstring("dropped the samples of key %d", clock1)),
			)), "%v", reported)
			for _, key := range keys {
				fr := MustSucceed(re.Read(ctx, telem.TimeRangeMax, key))
				Expect(fr.Get(key).Len()).To(Equal(kept))
			}
		},
		// The cut starts at the open segment of the clock, inside the one segment of
		// data1, so its left cut takes the last stamp of the segment before.
		Entry("when the stamp before the cut is in a part",
			[]telem.Series{
				telem.NewSeries(make([]uint8, 512)),
				telem.NewSeries(make([]uint8, 88)),
			},
			int64(512)),
		// Each sample fills a file, so the parts hold each sealed segment of data1.
		Entry(
			"when the samples to cut are in parts",
			slices.Repeat(
				[]telem.Series{telem.NewSeriesV(strings.Repeat("x", 5000))},
				10,
			),
			int64(0),
		),
	)
})
