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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

var _ = Describe("Check: salvage of a bad part after a delete", func() {
	const (
		// channels is the count of data channels. Their records fill four chunks of the
		// part, and the records of their index come first.
		channels = 3000
		idx      = cesium.ChannelKey(1)
		// bad is the chunk of pointer records that the damage fails.
		bad = 2
	)
	It("Should bring back no deleted sample, and list no deleted record as unread",
		func(ctx SpecContext) {
			fs := xfs.NewMem()
			clock := timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
			opts := []cesium.Option{
				cesium.WithFS(fs),
				heldIdentity(fs),
				cesium.WithPointerLog(),
				cesium.WithClock(clock),
				cesium.WithLogFileSize(minLogFileSize),
				cesium.WithPartSize(telem.Byte),
			}
			watch, taken := watchHeads()
			db := MustSucceed(cesium.Open(ctx, "", append(opts, watch)...))
			stop := StartRun(db.Run)
			chs := make([]cesium.Channel, 0, 1+channels)
			chs = append(
				chs,
				cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			)
			series := make([]telem.Series, 0, 1+channels)
			series = append(series, telem.NewSeriesSecondsTSV(10, 11, 12))
			keys := make([]cesium.ChannelKey, channels)
			for i := range keys {
				keys[i] = cesium.ChannelKey(i + 2)
				chs = append(chs, cesium.Channel{
					Key: keys[i], Index: idx, DataType: telem.Int64T,
				})
				series = append(series, telem.NewSeries([]int64{10, 11, 12}))
			}
			Expect(db.CreateChannel(ctx, chs...)).To(Succeed())
			Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
				append([]cesium.ChannelKey{idx}, keys...),
				series,
			))).To(Succeed())
			switchTwice(clock, taken)
			// The part holds every record. A delete of every second data channel then
			// kills its record, with no switch after it.
			deleted := make(set.Set[cesium.ChannelKey], channels/2)
			gone := make([]cesium.ChannelKey, 0, channels/2)
			for i, key := range keys {
				if i%2 == 0 {
					deleted.Add(key)
					gone = append(gone, key)
				}
			}
			Expect(db.DeleteTimeRange(
				ctx,
				gone,
				nil,
				(10 * telem.SecondTS).Range(13*telem.SecondTS),
			)).To(Succeed())
			stop()
			Expect(db.Close(ctx)).To(Succeed())

			b := MustSucceed(xfs.ReadFile(fs, partFile))
			table := binary.LittleEndian.Uint64(b[72:])
			segs := binary.LittleEndian.Uint64(b[table+24+8:])
			ptrs := binary.LittleEndian.Uint64(b[table+48+8:])
			b[bodyStart+bad*chunkSize+100] ^= 0xFF
			Expect(xfs.WriteFile(fs, partFile, b)).To(Succeed())
			touches := func(lo, hi uint64) bool {
				return (lo-bodyStart)/chunkSize <= bad &&
					bad <= (hi-1-bodyStart)/chunkSize
			}
			// Segment record j reads when its bytes, the bytes of the record after it,
			// and the bytes of its one pointer miss the bad chunk.
			reads := func(j uint64) bool {
				end := segs + 32*(j+1)
				if j < channels {
					end += 32
				}
				return !touches(segs+32*j, end) && !touches(ptrs+36*j, ptrs+36*(j+1))
			}
			var kept, unreadKeys []cesium.ChannelKey
			lostDeleted := 0
			for j, key := range keys {
				switch {
				case reads(uint64(j + 1)):
					if !deleted.Contains(key) {
						kept = append(kept, key)
					}
				case deleted.Contains(key):
					lostDeleted++
				default:
					unreadKeys = append(unreadKeys, key)
				}
			}
			Expect(kept).ToNot(BeEmpty())
			Expect(unreadKeys).ToNot(BeEmpty())
			Expect(lostDeleted).To(BeNumerically(">", 0))

			rep := MustSucceed(cesium.Repair(
				ctx, "", func(cesium.Report) bool { return true }, opts...,
			))
			Expect(rep.Repaired).To(BeTrue())
			Expect(rep.BadParts).To(HaveLen(1))
			listed := make([]cesium.ChannelKey, 0, len(rep.Unread))
			for _, u := range rep.Unread {
				listed = append(listed, u.Key)
			}
			GinkgoWriter.Printf(
				"RESULT unread listed %d, want %d; deleted records in the bad chunk %d\n",
				len(listed),
				len(unreadKeys),
				lostDeleted,
			)

			By("Reading each live record outside the damage, and no deleted sample")
			db = MustSucceed(cesium.Open(ctx, "", opts...))
			stop = StartRun(db.Run)
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, keys...))
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			var stored []cesium.ChannelKey
			for _, key := range keys {
				var values []int64
				for _, s := range fr.Get(key).Series {
					values = append(values, s.Unmarshal[int64]()...)
				}
				if len(values) > 0 {
					Expect(values).To(Equal([]int64{10, 11, 12}))
					stored = append(stored, key)
				}
			}
			Expect(stored).To(Equal(kept))

			By("Listing as unread only the live records that do not read")
			Expect(listed).To(Equal(unreadKeys))
		},
	)
})
