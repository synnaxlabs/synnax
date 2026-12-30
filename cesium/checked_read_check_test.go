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
	"math/rand/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Checked read check", func() {
	It("Should read every committed sample when the first read of each segment "+
		"block is bad", func(ctx SpecContext) {
		disk := fstestutil.Intercept(xfs.NewMem())
		db := MustOpenContext(cesium.Open(
			ctx,
			"",
			cesium.WithFS(disk),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithRandom(rand.NewPCG(1, 2)),
			cesium.WithReadsChecked(),
		))
		StartRun(db.Run)
		idx, data := GenerateChannelKey(), GenerateChannelKey()
		keys := []cesium.ChannelKey{idx, data}
		types := testutil.Types(
			testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)
		// 40,000 samples of 8 bytes fill four full blocks and a tail of each segment.
		const count = 40_000
		stamps := make([]telem.TimeStamp, count)
		values := make([]int64, count)
		for i := range count {
			stamps[i] = 10*telem.SecondTS + telem.TimeStamp(i)*telem.MillisecondTS
			values[i] = int64(i) * 7
		}
		fr := telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries(stamps),
			telem.NewSeries(values),
		})
		Expect(commitOn(ctx, db, idx, 10*telem.SecondTS, types, fr)).To(Succeed())
		// The second read of an offset is good.
		flipReads(disk, at(".seg", fstestutil.OpReadAt), 1)
		read := func(tr telem.TimeRange) []int64 {
			GinkgoHelper()
			fr := MustSucceed(db.Read(ctx, tr, data))
			var out []int64
			for _, s := range fr.Get(data).Series {
				for i := 0; i+8 <= len(s.Data); i += 8 {
					out = append(out, int64(binary.LittleEndian.Uint64(s.Data[i:])))
				}
			}
			return out
		}
		Expect(read(telem.TimeRangeMax)).To(Equal(values))
		// A bounded read looks up its stamps in the clock segment first. Its bounds lie
		// inside the full blocks 0 and 3, so it holds a full block with its trailer.
		Expect(read(telem.TimeRange{
			Start: stamps[5_000],
			End:   stamps[30_000],
		})).To(Equal(values[5_000:30_000]))
	})
})
