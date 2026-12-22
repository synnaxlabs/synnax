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
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Durable create", func() {
	DescribeTable("Should keep each key of a write that Sync returned, after a crash",
		func(ctx SpecContext, ch testutil.Channel) {
			disk := MustSucceed(fault.New(fault.Config{}))
			db, closeDB := MustSucceed2(openLog(ctx, disk))
			idx := testutil.Channel{Key: 1, IsIndex: true, DataType: telem.TimestampT}
			types := testutil.Types(idx, ch)
			groups := [][]cesium.ChannelKey{{idx.Key, ch.Key}}
			if ch.IsIndex {
				groups = [][]cesium.ChannelKey{{idx.Key}, {ch.Key}}
			}
			for _, keys := range groups {
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Clock:    keys[0],
					Start:    telem.SecondTS,
					Types:    types,
				}))
				series := []telem.Series{telem.NewSeriesSecondsTSV(1)}
				if len(keys) > 1 {
					series = append(series, telem.NewSeriesV[float64](1))
				}
				MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, series), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Sync(ctx)).To(Succeed())
				Expect(w.Close(ctx)).To(Succeed())
			}
			image := MustSucceed(disk.Crash(fault.CrashConfig{}))
			Expect(closeDB()).To(Succeed())
			db, closeImage := MustSucceed2(openLog(ctx, image))
			Expect(db.Keys()).To(ContainElements(
				HaveField("Key", idx.Key),
				HaveField("Key", ch.Key),
			))
			for _, key := range []cesium.ChannelKey{idx.Key, ch.Key} {
				Expect(MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Len()).
					To(BeEquivalentTo(1), "key %d", key)
			}
			Expect(closeImage()).To(Succeed())
		},
		Entry("a data channel", testutil.Channel{
			Key: 2, Index: 1, DataType: telem.Float64T,
		}),
		Entry("a second index", testutil.Channel{
			Key: 2, IsIndex: true, DataType: telem.TimestampT,
		}),
	)
})
