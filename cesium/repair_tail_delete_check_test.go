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
	"fmt"
	"os"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// tailFrames returns the offsets of the frames of the first log of fs.
func tailFrames(fs xfs.FS) []int64 {
	GinkgoHelper()
	b := MustSucceed(xfs.ReadFile(fs, log.Name(1)))
	db, ok := log.HeaderDB(b)
	Expect(ok).To(BeTrue())
	var out []int64
	for off := int64(log.FramesStart); off < int64(len(b)); {
		fr, err := log.DecodeFrame(b[off:], db, 1, uint64(off))
		if err != nil {
			next := (off + log.BlockSize) &^ (log.BlockSize - 1)
			if next >= int64(len(b)) {
				break
			}
			if _, ok := log.FrameSize(b[next:]); !ok {
				break
			}
			off = next
			continue
		}
		out = append(out, off)
		off += int64(fr.Size())
	}
	return out
}

var _ = Describe("Check: the repair of an open segment whose stamps fall", func() {
	const idx, data cesium.ChannelKey = 1, 2
	types := testutil.Types(
		testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
		testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
	)
	// The value of each data sample is the second of its stamp. The clock and the data
	// hold 10, 11, 98, and 99, and the clock also holds 200 and 201. The log then loses
	// two commits: the data at 200 and 201, and the clock at 100 and 101. The next
	// commit holds both channels at 102. No stamp of the clock from before the damage
	// lies between 99 and 102, so the repair can take the lost data for that of 100
	// and 101.
	DescribeTable("Should give no data sample the stamp of another one",
		func(ctx SpecContext, route string) {
			fs := xfs.NewMem()
			both := []cesium.ChannelKey{idx, data}
			open := func() (*cesium.DB, func()) {
				GinkgoHelper()
				db := MustSucceed(cesium.Open(
					ctx,
					"",
					cesium.WithFS(fs), heldIdentity(fs),
					cesium.WithLogFileSize(minLogFileSize),
				))
				return db, StartRun(db.Run)
			}
			db, stop := open()
			writer := func(
				start telem.TimeStamp,
				inheriting bool,
				keys ...cesium.ChannelKey,
			) *cesium.Writer {
				GinkgoHelper()
				return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels:   keys,
					Clock:      idx,
					Types:      types,
					Start:      start * telem.SecondTS,
					Inheriting: inheriting,
				}))
			}
			// step writes n samples of keys from second first, commits them, and syncs
			// them, all without the data channel when it is held.
			step := func(
				w *cesium.Writer,
				first int64,
				n int,
				held bool,
				keys ...cesium.ChannelKey,
			) {
				GinkgoHelper()
				stamps, values := make([]telem.TimeStamp, n), make([]int64, n)
				for i := range n {
					values[i] = first + int64(i)
					stamps[i] = telem.TimeStamp(values[i]) * telem.SecondTS
				}
				series := make([]telem.Series, len(keys))
				for i, key := range keys {
					if key == idx {
						series[i] = telem.NewSeries(stamps)
					} else {
						series[i] = telem.NewSeries(values)
					}
				}
				skip := func(key cesium.ChannelKey) bool { return held && key == data }
				_, skipped := MustSucceed2(
					w.Write(ctx, telem.MultiFrame(keys, series), skip),
				)
				Expect(skipped).To(Equal(held))
				MustSucceed2(w.Commit(ctx, skip))
				Expect(w.Sync(ctx)).To(Succeed())
			}
			whole := func(first int64, keys ...cesium.ChannelKey) {
				GinkgoHelper()
				w := writer(telem.TimeStamp(first), false, keys...)
				step(w, first, 2, false, keys...)
				Expect(w.Close(ctx)).To(Succeed())
			}
			// pairs returns the second of the stamp of each data sample, by its value.
			pairs := func() map[int64]int64 {
				GinkgoHelper()
				fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, both...))
				stamps := make(map[telem.Alignment]int64)
				for _, s := range fr.Get(idx).Series {
					for i, t := range s.Unmarshal[telem.TimeStamp]() {
						stamps[s.Alignment.AddSamples(uint32(i))] = int64(
							t / telem.SecondTS,
						)
					}
				}
				out := make(map[int64]int64)
				for _, s := range fr.Get(data).Series {
					for i, v := range s.Unmarshal[int64]() {
						out[v] = stamps[s.Alignment.AddSamples(uint32(i))]
					}
				}
				return out
			}

			whole(10, both...)
			whole(200, idx)
			whole(98, both...)
			holder := writer(200, false, data)
			waiting := writer(100, true, both...)
			before := len(tailFrames(fs))
			step(holder, 200, 2, false, data)
			step(waiting, 100, 2, true, both...)
			after := len(tailFrames(fs))
			switch route {
			case "close":
				Expect(holder.Close(ctx)).To(Succeed())
			case "handoff":
				Expect(db.Handoff(ctx, idx, holder, waiting, data)).To(Succeed())
				Expect(holder.Close(ctx)).To(Succeed())
			case "open":
				Expect(holder.Close(ctx)).To(Succeed())
				Expect(waiting.Close(ctx)).To(Succeed())
				waiting = writer(202, false, both...)
			}
			step(waiting, 102, 1, false, both...)
			step(waiting, 103, 1, false, both...)
			Expect(waiting.Close(ctx)).To(Succeed())
			stored := pairs()
			AddReportEntry("before the damage", fmt.Sprint(stored))
			Expect(stored).To(Equal(map[int64]int64{
				10: 10, 11: 11, 98: 98, 99: 99, 102: 102, 103: 103, 200: 200, 201: 201,
			}))
			stop()
			Expect(db.Close(ctx)).To(Succeed())

			offsets := tailFrames(fs)
			Expect(after).To(BeNumerically(">", before))
			Expect(len(offsets)).To(BeNumerically(">", after))
			f := MustSucceed(fs.Open(log.Name(1), os.O_RDWR))
			for _, off := range offsets[before:after] {
				at := off + log.FrameHeaderSize - 1
				b := make([]byte, 1)
				MustSucceed(f.ReadAt(b, at))
				b[0] ^= 0xFF
				MustSucceed(f.WriteAt(b, at))
			}
			Expect(f.Close()).To(Succeed())

			rep := MustSucceed(cesium.Repair(
				ctx,
				"",
				func(cesium.Report) bool { return true },
				cesium.WithFS(fs), heldIdentity(fs),
				cesium.WithLogFileSize(minLogFileSize),
			))
			AddReportEntry("rebuilt", fmt.Sprintf("%+v", rep.Rebuilt))
			AddReportEntry("unplaced", fmt.Sprintf("%+v", rep.Unplaced))
			Expect(rep.BadFrames).ToNot(BeEmpty())
			lost := SatisfyAll(
				HaveField("Key", data), HaveField("Samples", BeEquivalentTo(2)),
			)
			Expect(slices.Concat(rep.Rebuilt, rep.Unplaced)).To(ContainElement(lost))
			db, stop = open()
			left := pairs()
			AddReportEntry("after the repair", fmt.Sprint(left))
			Expect(left).To(And(HaveKey(int64(99)), HaveKey(int64(102))))
			for value, second := range left {
				Expect(second).To(Equal(value), "the stamp of the sample of %d", value)
			}
			stop()
			Expect(db.Close(ctx)).To(Succeed())
		},
		Entry("after the writer of later data closed", "close"),
		Entry("after a handoff of the data", "handoff"),
		Entry("after an open past the data and a first write before its start", "open"),
	)
})
