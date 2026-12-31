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
	"path"
	"strconv"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Index channels of v0.62 with no samples or empty data", func() {
	// upgrade writes a store of v0.62 with index and with an index that has a sample,
	// and with a log that shows both when logged is true. A stored index has a sample
	// at each of stamps, and damage, which may be nil, changes its directory. upgrade
	// starts a Core of this version on the store, and returns the Core with the key of
	// index.
	upgrade := func(
		ctx context.Context,
		index channel.Channel,
		logged bool,
		stamps []telem.TimeStamp,
		damage func(fs.FS) error,
	) (*service.Layer, testutil.Node, channel.Key) {
		GinkgoHelper()
		s := sourceStore{
			disk: fs.NewMem(),
			kv:   vfs.NewCrashableMem(),
			times: []channel.Channel{
				index,
				{Handle: "marks", DataType: telem.TimestampT},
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
			for _, ch := range s.times {
				channeltestutil.StageIndexFacts(ctx, tx, ch.Key())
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
			dirs = append(dirs, oldDirectory(index, index.Key(), stamps))
		}
		Expect(oldlayout.Write(
			MustSucceed(s.disk.Sub("cesium")), dirs...,
		)).To(Succeed())
		if damage != nil {
			Expect(damage(MustSucceed(s.disk.Sub(
				path.Join("cesium", strconv.FormatUint(uint64(index.Key()), 10)),
			)))).To(Succeed())
		}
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

	stored := channel.Channel{Handle: "lonely_time", DataType: telem.TimestampT}

	It("Should delete a stored one with its directory", func(ctx SpecContext) {
		l, n, key := upgrade(ctx, stored, false, nil, nil)
		Expect(retrieve(ctx, l, n, key)).To(MatchError(query.ErrNotFound))
		// The storage delete waits for the channel service to run.
		StartRun(l.Channel.Run)
		Eventually(func() []cesium.ChannelKey { return storedKeys(n) }).
			ShouldNot(ContainElement(cesium.ChannelKey(key)))
	})
	It("Should delete a free virtual one", func(ctx SpecContext) {
		l, n, key := upgrade(ctx, channel.Channel{
			Handle:     "free_time",
			RawKey:   channel.FreeKey,
			DataType: telem.TimestampT,
			Virtual:  true,
		}, false, nil, nil)
		Expect(retrieve(ctx, l, n, key)).To(MatchError(query.ErrNotFound))
	})
	It("Should keep a stored one that a log shows", func(ctx SpecContext) {
		l, n, key := upgrade(ctx, stored, true, nil, nil)
		Expect(retrieve(ctx, l, n, key)).To(Succeed())
		Expect(storedKeys(n)).To(ContainElement(cesium.ChannelKey(key)))
	})
	DescribeTable("Should keep one whose damaged directory shows that it had samples",
		func(ctx SpecContext, damage func(fs.FS) error) {
			l, n, key := upgrade(
				ctx, stored, false, []telem.TimeStamp{telem.SecondTS}, damage,
			)
			Expect(retrieve(ctx, l, n, key)).To(Succeed())
			Expect(storedKeys(n)).To(ContainElement(cesium.ChannelKey(key)))
		},
		Entry("with an empty index.domain", func(dir fs.FS) error {
			return fs.WriteFile(dir, "index.domain", nil)
		}),
		Entry("with no index.domain", func(dir fs.FS) error {
			return dir.Remove("index.domain")
		}),
		Entry("with an empty data file", func(dir fs.FS) error {
			return fs.WriteFile(dir, "1.domain", nil)
		}),
		Entry("with no data file", func(dir fs.FS) error {
			return dir.Remove("1.domain")
		}),
		Entry("with a meta.json that does not decode", func(dir fs.FS) error {
			return fs.WriteFile(dir, "meta.json", []byte("{"))
		}),
	)

	It("Should keep one with samples whose data channel has none", func(
		ctx SpecContext,
	) {
		s := writeSourceStore(ctx, false, []telem.TimeStamp{telem.SecondTS})
		index, data := s.times[0], s.datas[0]
		disk := MustSucceed(s.disk.Sub("cesium"))
		Expect(disk.Remove(strconv.FormatUint(uint64(data.Key()), 10))).To(Succeed())
		Expect(oldlayout.Write(disk, oldDirectory(data, index.Key(), nil))).
			To(Succeed())
		l, n := s.open(ctx)
		Expect(retrieve(ctx, l, n, index.Key())).To(Succeed())
		Expect(storedKeys(n)).To(ContainElement(cesium.ChannelKey(index.Key())))
	})
})
