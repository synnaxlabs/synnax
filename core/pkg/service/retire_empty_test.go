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
	"context"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Index channels of v0.62 with no samples and no data channel", func() {
	// upgrade writes a store of v0.62 with index and with an index that has a sample,
	// and with a log that shows both when logged is true. It starts a Core of this
	// version on the store, and returns the Core with the key of index.
	upgrade := func(
		ctx context.Context,
		index channel.Channel,
		logged bool,
	) (*service.Layer, testutil.Node, channel.Key) {
		GinkgoHelper()
		s := sourceStore{
			disk: fs.NewMem(),
			kv:   vfs.NewCrashableMem(),
			times: []channel.Channel{
				index,
				{Name: "marks", DataType: telem.TimestampT, IsIndex: true},
			},
		}
		first := testutil.NewNode(ctx, distribution.LayerConfig{
			Storage: DeferClose(storagetestutil.OpenLayer(
				GinkgoT().Context(), storage.LayerConfig{KVFS: s.kv},
			)).Layer,
		})
		old := MustSucceed(layer.Open(ctx, first))
		Expect(first.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := old.Channel.NewWriter(tx).CreateMany(ctx, &s.times); err != nil {
				return err
			}
			if !logged {
				return nil
			}
			return s.createLog(ctx, old, tx)
		})).To(Succeed())
		Expect(old.Close(ctx)).To(Succeed())
		forgetRetirement(ctx, first.Storage)
		index = s.times[0]
		// v0.62 makes the directory of a stored channel at its create.
		dirs := []oldlayout.Key{oldDirectory(
			s.times[1], s.times[1].Key(), []telem.TimeStamp{telem.SecondTS},
		)}
		if !index.Virtual {
			// A channel with no samples has no data file, and its counter is empty.
			dir := oldDirectory(index, index.Key(), nil)
			dir.Counter, dir.Files = 0, nil
			dirs = append(dirs, dir)
		}
		Expect(oldlayout.Write(
			MustSucceed(s.disk.Sub("cesium")), dirs...,
		)).To(Succeed())
		l, n := s.open(ctx)
		return l, n, index.Key()
	}
	retrieve := func(
		ctx context.Context,
		l *service.Layer,
		n testutil.Node,
		key channel.Key,
	) error {
		var ch channel.Channel
		return l.Channel.NewRetrieve().
			Where(channel.MatchKeys(key)).
			Entry(&ch).
			Exec(ctx, n.DB)
	}
	storedKeys := func(n testutil.Node) []cesium.ChannelKey {
		GinkgoHelper()
		return lo.Map(
			MustSucceed(n.Storage.TS.Keys()),
			func(k cesium.StoredKey, _ int) cesium.ChannelKey { return k.Key },
		)
	}

	stored := channel.Channel{
		Name: "lonely_time", DataType: telem.TimestampT, IsIndex: true,
	}

	It("Should delete a stored one with its directory", func(ctx SpecContext) {
		l, n, key := upgrade(ctx, stored, false)
		Expect(retrieve(ctx, l, n, key)).To(MatchError(query.ErrNotFound))
		Eventually(func() []cesium.ChannelKey { return storedKeys(n) }).
			ShouldNot(ContainElement(cesium.ChannelKey(key)))
	})
	It("Should delete a free virtual one", func(ctx SpecContext) {
		l, n, key := upgrade(ctx, channel.Channel{
			Name:        "free_time",
			DataType:    telem.TimestampT,
			IsIndex:     true,
			Virtual:     true,
			Leaseholder: node.KeyFree,
		}, false)
		Expect(retrieve(ctx, l, n, key)).To(MatchError(query.ErrNotFound))
	})
	It("Should keep a stored one that a log shows", func(ctx SpecContext) {
		l, n, key := upgrade(ctx, stored, true)
		Expect(retrieve(ctx, l, n, key)).To(Succeed())
		Expect(storedKeys(n)).To(ContainElement(cesium.ChannelKey(key)))
	})
})
