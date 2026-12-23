// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// An Arc of v0.62 names its channels in its text alone. One that waits for its trigger
// has written no sample yet, so the time channel that it writes is empty.
var _ = Describe("Check: the Arcs of an empty time channel", func() {
	DescribeTable("Should keep the channel", func(ctx SpecContext, raw string) {
		s := sourceStore{disk: fs.NewMem(), kv: vfs.NewCrashableMem()}
		first := testutil.NewNode(ctx, distribution.LayerConfig{
			Storage: DeferClose(storagetestutil.OpenLayer(
				GinkgoT().Context(), storage.LayerConfig{KVFS: s.kv},
			)).Layer,
		})
		storeV062(ctx, first, []string{"trig", "stamp_in"}, func(
			cs []channelv1.Channel,
		) {
			cs[1].DataType = telem.TimestampT
		})
		key := MustSucceed(first.Channel.Allocate(
			ctx, []distchannel.Channel{{Name: "abort_time"}},
		))[0]
		Expect(gorp.WrapWriter[channelv1.Key, *channelv1.Channel](first.DB).Set(
			ctx,
			&channelv1.Channel{
				Name:        "abort_time",
				Leaseholder: key.Leaseholder,
				LocalKey:    key.LocalKey,
				LocalIndex:  key.LocalKey,
				DataType:    telem.TimestampT,
				IsIndex:     true,
			},
		)).To(Succeed())
		arcKey := storeArcV062(ctx, first, raw)
		Expect(first.Storage.KV.Delete(ctx, []byte("cesium.identity"))).To(Succeed())
		index := channel.Channel{
			Name:        "abort_time",
			Leaseholder: key.Leaseholder,
			LocalKey:    key.LocalKey,
			LocalIndex:  key.LocalKey,
			DataType:    telem.TimestampT,
			IsIndex:     true,
		}
		// v0.62 makes the directory of a stored channel at its create.
		Expect(oldlayout.Write(
			MustSucceed(s.disk.Sub("cesium")), oldDirectory(index, index.Key(), nil),
		)).To(Succeed())
		l, n := s.open(ctx)
		Expect(sourceOf(ctx, n, arcKey)).To(Equal(raw))
		expectSame(ctx, n, l, arcKey)
	},
		Entry("that an Arc writes", "stamp_in -> abort_time"),
		Entry("that an Arc reads", "abort_time -> stamp_in"),
	)
})
