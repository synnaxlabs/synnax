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
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Durable create", func() {
	DescribeTable("Should keep a channel that CreateChannel returned, after a crash",
		func(ctx SpecContext, ch cesium.Channel) {
			disk := MustSucceed(fault.New(fault.Config{}))
			db, closeDB := MustSucceed2(openLog(ctx, disk))
			Expect(db.CreateChannel(ctx, cesium.Channel{
				Key: 1, IsIndex: true, DataType: telem.TimestampT,
			})).To(Succeed())
			Expect(db.CreateChannel(ctx, ch)).To(Succeed())
			image := MustSucceed(disk.Crash(fault.CrashConfig{}))
			Expect(closeDB()).To(Succeed())
			db, closeImage := MustSucceed2(openLog(ctx, image))
			Expect(MustSucceed(db.RetrieveChannel(ctx, 1)).Key).
				To(Equal(cesium.ChannelKey(1)))
			Expect(MustSucceed(db.RetrieveChannel(ctx, ch.Key)).Key).To(Equal(ch.Key))
			Expect(closeImage()).To(Succeed())
		},
		Entry("a data channel", cesium.Channel{
			Key: 2, Index: 1, DataType: telem.Float64T,
		}),
		Entry("a second index", cesium.Channel{
			Key: 2, IsIndex: true, DataType: telem.TimestampT,
		}),
	)
})
