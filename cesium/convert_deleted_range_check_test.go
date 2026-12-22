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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// deleted-range is a root that Cesium at core/v0.62.0 wrote with a file size cap of
// 48 bytes: an index (1) and an int64 key (2) timed by it, written in two commits of
// the seconds 1 to 8 and 20 to 22, with the value of each sample equal to its second.
// A delete of [3 s, 21 s) on key 2 then cut its pointers. The data files of key 2
// still hold the deleted bytes, because the old GC did not run. A read at v0.62.0
// gives key 2 the values 1, 2, 21, and 22.
var _ = Describe("Check: the conversion of a time range that v0.62.0 deleted", func() {
	It("Should read only the samples that v0.62.0 kept, not the deleted bytes that "+
		"its data files still hold", func(ctx SpecContext) {
		root := oldRootOf("deleted-range")
		Expect(root).To(HaveLen(2))
		data := root[1]
		Expect(data.Channel.Key).To(Equal(cesium.ChannelKey(2)))
		Expect(data.Files[1]).To(HaveLen(8 * 8))
		Expect(data.Files[2]).To(HaveLen(3 * 8))
		fs := xfs.NewMem()
		Expect(oldlayout.Write(fs, root...)).To(Succeed())
		db, _ := openConverted(ctx, fs)
		read := func(tr telem.TimeRange) map[cesium.ChannelKey][]byte {
			GinkgoHelper()
			fr := MustSucceed(db.Read(ctx, tr, 1, 2))
			out := map[cesium.ChannelKey][]byte{1: {}, 2: {}}
			for k := range out {
				for _, s := range fr.Get(k).Series {
					out[k] = append(out[k], s.Data...)
				}
			}
			return out
		}
		Expect(read(telem.TimeRangeMax)).To(Equal(map[cesium.ChannelKey][]byte{
			1: telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5, 6, 7, 8, 20, 21, 22).Data,
			2: telem.NewSeriesV[int64](1, 2, 21, 22).Data,
		}))
		Expect(read((3 * telem.SecondTS).Range(21 * telem.SecondTS))).
			To(HaveKeyWithValue(cesium.ChannelKey(2), BeEmpty()))
		Expect(read((21 * telem.SecondTS).Range(23 * telem.SecondTS))).
			To(HaveKeyWithValue(
				cesium.ChannelKey(2),
				telem.NewSeriesV[int64](21, 22).Data,
			))
	})
})
