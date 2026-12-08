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
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Metrics", Ordered, func() {
	for fsName, openFS := range FileSystems {
		Context("FS: "+fsName, Ordered, func() {
			var fs fs.FS
			BeforeAll(func() {
				ShouldNotLeakGoroutines()
				fs = openFS()
			})

			Describe("Metrics", func() {
				It(
					"Should return zero metrics for an empty database",
					func(ctx SpecContext) {
						sub := MustSucceed(fs.Sub("empty-metrics"))
						emptyDB := openDBOnFS(ctx, sub)
						defer func() { Expect(emptyDB.Close()).To(Succeed()) }()

						m := emptyDB.Metrics()
						Expect(m.DiskSize).To(Equal(telem.Size(0)))
					},
				)

				It(
					"Should return correct disk size after writing data",
					func(ctx SpecContext) {
						sub := MustSucceed(fs.Sub("size-metrics"))
						subDB := openDBOnFS(ctx, sub)
						defer func() { Expect(subDB.Close()).To(Succeed()) }()

						indexKey := GenerateChannelKey()
						dataKey := GenerateChannelKey()

						Expect(subDB.CreateChannel(ctx, cesium.Channel{
							Key:      indexKey,
							IsIndex:  true,
							DataType: telem.TimestampT,
						})).To(Succeed())

						Expect(subDB.CreateChannel(ctx, cesium.Channel{
							Key:      dataKey,
							Index:    indexKey,
							DataType: telem.Int64T,
						})).To(Succeed())

						m := subDB.Metrics()
						Expect(m.DiskSize).To(Equal(telem.Size(0)))

						Expect(write(ctx, subDB, 1*telem.SecondTS, telem.MultiFrame(
							[]cesium.ChannelKey{indexKey, dataKey},
							[]telem.Series{
								telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5),
								telem.NewSeriesV[int64](10, 20, 30, 40, 50),
							},
						))).To(Succeed())

						m = subDB.Metrics()
						// 5 timestamps (8 bytes each) + 5 int64s (8 bytes each) = 80
						// bytes
						Expect(m.DiskSize).To(Equal(telem.Size(80)))
					},
				)
			})
		})
	}
})

var _ = Describe("Metrics on the pointer log", func() {
	It("Should return the size of the committed samples", func(ctx SpecContext) {
		db := mustOpenDBOnFS(ctx, fs.NewMem(), cesium.WithPointerLog())
		Expect(db.Metrics().DiskSize).To(Equal(telem.Size(0)))
		indexKey, dataKey := GenerateChannelKey(), GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: indexKey, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: dataKey, Index: indexKey, DataType: telem.Int64T},
		)).To(Succeed())
		Expect(write(ctx, db, 1*telem.SecondTS, telem.MultiFrame(
			[]cesium.ChannelKey{indexKey, dataKey},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5),
				telem.NewSeriesV[int64](10, 20, 30, 40, 50),
			},
		))).To(Succeed())
		Expect(db.Metrics().DiskSize).To(Equal(telem.Size(80)))
	})
})
