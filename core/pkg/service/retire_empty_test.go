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
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Index channels of v0.62 with no samples", func() {
	DescribeTable("Should delete one that times no channel and that no record holds",
		func(ctx SpecContext, virtual bool) {
			s := sourceStore{disk: fs.NewMem(), kv: vfs.NewCrashableMem()}
			first := testutil.NewNode(ctx, distribution.LayerConfig{
				Storage: DeferClose(storagetestutil.OpenLayer(
					GinkgoT().Context(), storage.LayerConfig{KVFS: s.kv},
				)).Layer,
			})
			old := MustSucceed(layer.Open(ctx, first))
			index := channel.Channel{
				Name:     "lonely_time",
				DataType: telem.TimestampT,
				IsIndex:  true,
				Virtual:  virtual,
			}
			Expect(first.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return old.Channel.NewWriter(tx).Create(ctx, &index)
			})).To(Succeed())
			Expect(old.Close(ctx)).To(Succeed())
			forgetRetirement(ctx, first.Storage)
			Expect(oldlayout.Write(
				MustSucceed(s.disk.Sub("cesium")),
				oldlayout.Key{Channel: oldlayout.Channel{
					Name:     index.Name,
					DataType: index.DataType,
					Key:      uint32(index.Key()),
					Index:    uint32(index.Key()),
					IsIndex:  true,
					Virtual:  virtual,
					Version:  3,
				}},
			)).To(Succeed())
			l, _ := s.open(ctx)
			var ch channel.Channel
			Expect(l.Channel.NewRetrieve().
				Where(channel.MatchKeys(index.Key())).
				Entry(&ch).
				Exec(ctx, nil)).To(MatchError(query.ErrNotFound))
		},
		Entry("that storage holds", false),
		Entry("that is virtual, whose old directory is still there", true),
	)
})
