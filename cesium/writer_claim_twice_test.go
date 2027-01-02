// Copyright 2027 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("A write that claims a channel back with two series of it", func() {
	It("Should free the channel for the next writer at close", func(ctx SpecContext) {
		idx, src := GenerateChannelKey(), GenerateChannelKey()
		types := testutil.Types(
			testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: src, DataType: telem.Int64T},
		)
		db := mustOpenDBOnFS(
			ctx,
			xfs.NewMem(),
			cesium.WithClockKeys((&clockLease{}).take),
		)
		db.SetRecordedClocks([]cesium.ChannelKey{idx})
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    types,
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx, src},
			Start:    10,
		}))
		other := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:      types,
			Groups:     []cesium.Group{{Keys: []cesium.ChannelKey{src}}},
			Start:      20,
			Inheriting: true,
		}))
		Expect(db.Takeover(ctx, w, other, src)).To(Succeed())
		Expect(other.Close(ctx)).To(Succeed())
		Expect(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{idx, src, src},
			[]telem.Series{
				telem.NewSeriesV[telem.TimeStamp](30, 31),
				telem.NewSeriesV[int64](1, 2),
				telem.NewSeriesV[int64](3, 4),
			},
		), nil)).Error().To(MatchError(ContainSubstring("exactly one series")))
		Expect(w.Close(ctx)).To(MatchError(ContainSubstring("exactly one series")))
		next := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    types,
			Clock:    idx,
			Channels: []cesium.ChannelKey{idx, src},
			Start:    100,
		}))
		Expect(next.Close(ctx)).To(Succeed())
	})
})
