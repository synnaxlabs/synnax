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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

var _ = Describe("Clock", func() {
	It("Should hold no time from the clock for a writer that opens with no start", func(
		ctx SpecContext,
	) {
		clock := timetestutil.NewClock(time.Unix(500, 0))
		db := DeferCloseContext(MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(xfs.NewMem()),
			cesium.WithClock(clock),
		)))
		StartRun(db.Run)
		idx := GenerateChannelKey()
		types := testutil.Types(testutil.Channel{
			Key: idx, IsIndex: true, DataType: telem.TimestampT,
		})
		keys := []cesium.ChannelKey{idx}
		live := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Types:    types,
			Clock:    idx,
		}))
		fill := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Types:    types,
			Clock:    idx,
			Start:    400 * telem.SecondTS,
			Bounded:  true,
		}))
		mustWrite(ctx, fill, telem.UnaryFrame(idx, telem.NewSeriesSecondsTSV(400, 550)))
		Expect(mustCommit(ctx, fill)).To(Equal(550*telem.SecondTS + 1))
		Expect(fill.Close(ctx)).To(Succeed())
		Expect(live.Close(ctx)).To(Succeed())
	})
})
