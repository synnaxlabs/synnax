// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	groupv2 "github.com/synnaxlabs/synnax/pkg/service/group/versions/v2"
	resource "github.com/synnaxlabs/synnax/pkg/service/resource/versions/v0"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("NewFolderHandleMigration", func() {
	const (
		host    node.Key = 1
		metrics          = v1.MetricsHandle
	)
	var (
		db     *gorp.DB
		first  = uuid.MustParse("00000000-0000-4000-8000-000000000001")
		second = uuid.MustParse("00000000-0000-4000-8000-000000000002")
		third  = uuid.MustParse("00000000-0000-4000-8000-000000000003")
	)
	BeforeEach(func() { db = DeferClose(gorp.Wrap(memkv.New())) })
	channel := func(local v1.LocalKey, name string, folder *uuid.UUID) v1.Channel {
		return v1.Channel{
			Name:        name,
			Leaseholder: node.KeyFree,
			LocalKey:    local,
			LocalIndex:  local,
			IsIndex:     true,
			Virtual:     true,
			Group:       folder,
		}
	}
	folder := func(key uuid.UUID, name string, parent *uuid.UUID) groupv2.Group {
		f := groupv2.Group{Key: key, Name: name, Scope: resource.TypeChannel}
		if parent != nil {
			f.Parent = &resource.ID{Type: resource.TypeGroup, Key: parent.String()}
		}
		return f
	}
	// migrate stores channels and folders, runs the passes, and returns the handle of
	// each channel by local key and of each folder by key.
	migrate := func(
		ctx context.Context,
		channels []v1.Channel,
		folders ...groupv2.Group,
	) (map[v1.LocalKey]string, map[uuid.UUID]string) {
		GinkgoHelper()
		Expect(
			gorp.WrapWriter[v1.Key, *v1.Channel](
				db,
			).Set(ctx, lo.ToSlicePtr(channels)...),
		).
			To(Succeed())
		Expect(
			gorp.WrapWriter[groupv2.Key, *groupv2.Group](
				db,
			).Set(ctx, lo.ToSlicePtr(folders)...),
		).
			To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:        db,
			Namespace: "channel",
			Migrations: []gorp.Migration{
				v1.HandleMigration,
				v1.NewFolderHandleMigration(host),
			},
		})).To(Succeed())
		var storedChannels []v1.Channel
		Expect(
			gorp.BindValues(gorp.NewRetrieve[v1.Key, *v1.Channel](), &storedChannels).
				Exec(ctx, db),
		).To(Succeed())
		channelHandles := make(map[v1.LocalKey]string, len(storedChannels))
		for _, c := range storedChannels {
			channelHandles[c.LocalKey] = c.Name
		}
		var storedFolders []groupv2.Group
		Expect(
			gorp.BindValues(gorp.NewRetrieve[groupv2.Key, *groupv2.Group](), &storedFolders).
				Exec(ctx, db),
		).To(Succeed())
		folderHandles := make(map[uuid.UUID]string, len(storedFolders))
		for _, f := range storedFolders {
			folderHandles[f.Key] = f.Handle
		}
		return channelHandles, folderHandles
	}
	DescribeTable("Should make the handle of a folder from its name, which it keeps",
		func(ctx SpecContext, name, expected string) {
			_, folders := migrate(ctx, nil, folder(first, name, nil))
			Expect(folders[first]).To(Equal(expected))
			var stored groupv2.Group
			Expect(gorp.BindValue(gorp.NewRetrieve[groupv2.Key, *groupv2.Group]().
				Where(gorp.MatchKeys[groupv2.Key, *groupv2.Group](first)), &stored).
				Exec(ctx, db)).To(Succeed())
			Expect(stored.Name).To(Equal(name))
			Expect(MustSucceed(v1.StagedRenames(db))).To(BeEmpty())
		},
		Entry("with capitals and a space", "Stand A", "stand_a"),
		Entry("with a dot", "Stand.A", "stand_a"),
		Entry("with an accent", "Café", "cafe"),
		Entry("that is empty", "", "group"),
		Entry("in another script", "压力", "group"),
	)

	It("Should repeat a handle only in other parents", func(ctx SpecContext) {
		_, folders := migrate(
			ctx,
			nil,
			folder(first, "Stand A", nil),
			folder(second, "Stand A", &third),
			folder(third, "stand_a", nil),
		)
		Expect(folders).To(Equal(map[uuid.UUID]string{
			first:  "stand_a",
			second: "stand_a",
			third:  "stand_a_2",
		}))
	})

	It("Should give a folder a suffix when a channel beside it holds the handle",
		func(ctx SpecContext) {
			channels, folders := migrate(
				ctx,
				[]v1.Channel{
					channel(1, "rigs", nil),
					channel(2, "pt", &first),
					channel(3, "a.b", nil),
				},
				folder(first, "Rigs", nil),
				folder(second, "pt", &first),
				folder(third, "a b", nil),
			)
			Expect(channels).To(Equal(map[v1.LocalKey]string{
				1: "rigs",
				2: "pt",
				3: "a_b",
			}))
			Expect(folders).To(Equal(map[uuid.UUID]string{
				first:  "rigs_2",
				second: "pt_2",
				third:  "a_b_2",
			}))
		})

	It("Should leave a channel and a folder with one handle in two folders",
		func(ctx SpecContext) {
			channels, folders := migrate(
				ctx,
				[]v1.Channel{channel(1, "pt", &first)},
				folder(first, "Rigs", nil),
				folder(second, "pt", nil),
			)
			Expect(channels[1]).To(Equal("pt"))
			Expect(folders[second]).To(Equal("pt"))
		})

	It("Should leave a folder of another scope alone", func(ctx SpecContext) {
		devices := folder(first, "Stand A", nil)
		devices.Scope = resource.TypeDevice
		_, folders := migrate(ctx, nil, devices, folder(second, "Stand A", nil))
		Expect(folders).To(Equal(map[uuid.UUID]string{first: "", second: "stand_a"}))
	})

	It("Should move a top-level channel off the handle of the metrics folder",
		func(ctx SpecContext) {
			ch := channel(1, metrics, nil)
			channels, folders := migrate(
				ctx,
				[]v1.Channel{ch, channel(2, metrics+"_2", &second)},
				folder(first, "Metrics", nil),
				folder(second, "Rigs", nil),
			)
			Expect(channels).To(Equal(map[v1.LocalKey]string{
				1: metrics + "_3",
				2: metrics + "_2",
			}))
			Expect(folders[first]).To(Equal(metrics))
			Expect(MustSucceed(v1.StagedRenames(db))).To(Equal([]v1.StagedRename{
				{ID: ch.ResourceID(), From: metrics, Reason: v1.ReasonMetricsFolder},
			}))
		})

	It("Should move that channel when no folder gives the handle",
		func(ctx SpecContext) {
			channels, _ := migrate(ctx, []v1.Channel{channel(1, metrics, nil)})
			Expect(channels[1]).To(Equal(metrics + "_2"))
		})

	It("Should move a top-level channel whose handle differs only in case, and keep "+
		"one in a folder", func(ctx SpecContext) {
		channels, _ := migrate(
			ctx,
			[]v1.Channel{channel(1, "Metrics", nil), channel(2, metrics, &first)},
			folder(first, "Rigs", nil),
		)
		Expect(channels).To(Equal(map[v1.LocalKey]string{1: "Metrics_2", 2: metrics}))
	})

	It("Should give the handle to the metrics folder that holds the metrics index of "+
		"the host", func(ctx SpecContext) {
		index := channel(1, "sy_node_1_metrics_time", &second)
		index.Internal = true
		_, folders := migrate(
			ctx,
			[]v1.Channel{index},
			folder(first, "Metrics", nil),
			folder(second, "Metrics", nil),
		)
		Expect(folders).To(Equal(map[uuid.UUID]string{
			first:  metrics + "_2",
			second: metrics,
		}))
	})

	It("Should give the handle to the first metrics folder when none holds the index",
		func(ctx SpecContext) {
			index := channel(1, "sy_node_2_metrics_time", &second)
			index.Internal = true
			_, folders := migrate(
				ctx,
				[]v1.Channel{index},
				folder(second, "Metrics", nil),
				folder(first, "Metrics", nil),
			)
			Expect(folders).To(Equal(map[uuid.UUID]string{
				first:  metrics,
				second: metrics + "_2",
			}))
		})
})
