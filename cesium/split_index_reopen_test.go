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
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Data written over an index written in two writes", func() {
	It("Should read every sample of the data after an auto commit and a reopen",
		func(ctx SpecContext) {
			memFS := xfs.NewMem()
			idx, data := GenerateChannelKey(), GenerateChannelKey()
			db := openDBOnFS(ctx, memFS)
			stop := GoRun(ctx, db.Run)
			Expect(db.CreateChannel(
				ctx,
				cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
			)).To(Succeed())
			autoWrite := func(
				key cesium.ChannelKey,
				start telem.TimeStamp,
				s telem.Series,
			) {
				GinkgoHelper()
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels:         []cesium.ChannelKey{key},
					Clock:            idx,
					Start:            start,
					EnableAutoCommit: new(true),
				}))
				MustSucceed2(w.Write(ctx, telem.UnaryFrame(key, s), nil))
				Expect(w.Close(ctx)).To(Succeed())
			}
			autoWrite(idx, telem.SecondTS, telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5))
			autoWrite(idx, 6*telem.SecondTS, telem.NewSeriesSecondsTSV(6, 7, 8, 9, 10))
			autoWrite(
				data,
				telem.SecondTS,
				telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6, 7, 8, 9, 10),
			)
			Expect(errors.Join(stop(), db.Close(ctx))).To(Succeed())
			db = mustOpenDBOnFS(ctx, memFS)
			read := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Get(data)
			values := make([]int64, 0, read.Len())
			for _, s := range read.Series {
				values = append(values, s.Unmarshal[int64]()...)
			}
			Expect(values).To(Equal([]int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}))
		})
})
