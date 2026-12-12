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
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Reused iterator seek", func() {
	const (
		idx  cesium.ChannelKey = 931
		data cesium.ChannelKey = 932
	)
	It("Should read after a SeekGE past the data as a fresh iterator does when reused",
		func(ctx SpecContext) {
			db := mustOpenDBOnFS(ctx, xfs.NewMem())
			createWithIndex(ctx, db, idx, data, telem.Int64T)
			Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
				[]cesium.ChannelKey{idx, data},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(10, 11, 12, 13, 14, 15),
					telem.NewSeriesV[int64](0, 1, 2, 3, 4, 5),
				},
			))).To(Succeed())
			span := telem.TimeSpan(1e6) * telem.Second
			type result struct {
				moved  bool
				series int
			}
			read := func(reused bool) result {
				GinkgoHelper()
				iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
					Channels: []cesium.ChannelKey{data},
					Bounds:   telem.TimeRangeMax,
				}))
				if reused {
					Expect(iter.SeekFirst()).To(BeTrue())
					Expect(iter.Next(span)).To(BeTrue())
				}
				Expect(iter.SeekGE(25 * telem.SecondTS)).To(BeFalse())
				r := result{moved: iter.Prev(span)}
				r.series = len(iter.Value().Get(data).Series)
				Expect(iter.Close()).To(Succeed())
				return r
			}
			fresh := read(false)
			Expect(read(true)).To(Equal(fresh))
		})
})
