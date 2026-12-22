// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Purge check", func() {
	nodeOn := func(ctx SpecContext) testutil.Node {
		GinkgoHelper()
		base := DeferClose(storagetestutil.OpenLayer(ctx))
		tsDB := DeferCloseContext(
			MustSucceed(cesium.Open(ctx, "", cesium.WithFS(xfs.NewMem()))),
		)
		StartRun(tsDB.Run)
		return testutil.NewNode(ctx, distribution.LayerConfig{
			Storage: &storage.Layer{
				KV:                base.KV,
				TS:                tsDB,
				Gorp:              base.Gorp,
				PointerLogEnabled: true,
			},
		})
	}
	// orphans writes samples to an index and a data channel of it, neither with a
	// record. The index has the higher key.
	orphans := func(ctx SpecContext, ts *cesium.DB) (idx, data cesium.ChannelKey) {
		GinkgoHelper()
		idx = uint32(distchannel.NewKey(1, 60_001))
		data = uint32(distchannel.NewKey(1, 60_000))
		Expect(ts.CreateChannel(
			ctx,
			cesium.Channel{
				Key: idx, IsIndex: true, DataType: telem.TimestampT,
			},
			cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
		Expect(commitFrame(ctx, ts, idx, 10*telem.SecondTS, telem.MultiFrame(
			[]cesium.ChannelKey{idx, data},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(10, 11, 12),
				telem.NewSeriesV[int64](1, 2, 3),
			},
		))).To(Succeed())
		return idx, data
	}

	It("Should give a new channel no key of a deleted index that kept data uses", func(
		ctx SpecContext,
	) {
		node := nodeOn(ctx)
		idx, _ := orphans(ctx, node.Storage.TS)
		// The data channel names idx, so Cesium keeps its files and lists it as
		// deleted.
		Expect(node.Storage.TS.Delete([]cesium.ChannelKey{idx})).To(Succeed())
		cfg, _ := serviceConfig(ctx, node, node.DB)
		svc := DeferClose(MustSucceed(channel.OpenService(ctx, cfg)))
		ch := channel.Channel{
			Name:        UniqueChannelName(),
			DataType:    telem.TimestampT,
			IsIndex:     true,
			Leaseholder: 1,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		Expect(uint32(ch.Key())).To(BeNumerically(">", idx))
	})
})
