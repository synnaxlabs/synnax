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
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a frame with an empty series of the clock", func() {
	It("Should not commit the samples that a writer of data wrote before it", func(
		ctx SpecContext,
	) {
		db := mustOpenDBOnFS(ctx, fs.NewMem(), cesium.WithPointerLog())
		index, data := GenerateChannelKey(), GenerateChannelKey()
		createWithIndex(ctx, db, index, data, telem.Int64T)
		open := func(key cesium.ChannelKey) *cesium.Writer {
			GinkgoHelper()
			return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Groups: []cesium.Group{{
					Index: index,
					Keys:  []cesium.ChannelKey{key},
				}},
				Start: 10 * telem.SecondTS,
			}))
		}
		stored := func() int64 {
			GinkgoHelper()
			return MustSucceed(db.Read(ctx, telem.TimeRangeMax, data)).Get(data).Len()
		}
		clock := open(index)
		mustWrite(ctx, clock, telem.UnaryFrame(index, telem.NewSeriesSecondsTSV(10)))
		MustSucceed2(clock.Commit(ctx, nil))
		Expect(clock.Close(ctx)).To(Succeed())

		w := open(data)
		mustWrite(ctx, w, telem.UnaryFrame(data, telem.NewSeriesV[int64](1)))
		Expect(stored()).To(BeZero())
		mustWrite(ctx, w, telem.MultiFrame(
			[]cesium.ChannelKey{index, data},
			[]telem.Series{telem.NewSeriesSecondsTSV(), telem.NewSeriesV[int64]()},
		))
		Expect(stored()).To(BeZero(), "no Commit asked to store the sample")
		Expect(w.Close(ctx)).To(Succeed())
		Expect(stored()).To(BeZero(), "no Commit asked to store the sample")
	})
})
