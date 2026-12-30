// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package metrics_test

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	framertestutil "github.com/synnaxlabs/synnax/pkg/service/framer/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/metrics"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Folder", func() {
	var (
		cfg      metrics.ServiceConfig
		groups   *group.Service
		channels *channel.Service
		db       *gorp.DB
	)
	BeforeEach(func(ctx SpecContext) {
		cfg = openFolder(ctx)
		groups, channels, db = cfg.Group, cfg.Channel, cfg.DB
	})

	It("Should know its metrics also in a folder that a user renamed", func(
		ctx SpecContext,
	) {
		folder := MustSucceed(
			groups.CreateOrRetrieve(ctx, "Metrics", resource.TypeChannel),
		)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return groups.NewWriter(tx).Rename(ctx, folder.Key, "Host metrics")
		})).To(Succeed())
		svc := MustOpen(metrics.OpenService(ctx, cfg))
		Expect(svc.Folder()).ToNot(Equal(folder.Key))
		for _, in := range []group.Key{folder.Key, svc.Folder()} {
			var held []channel.Channel
			Expect(channels.NewRetrieve().
				Where(channel.MatchGroups(in)).
				Entries(&held).
				Exec(ctx, db)).To(Succeed())
			Expect(held).ToNot(BeEmpty())
			Expect(held).To(HaveEach(Satisfy(svc.IsMetric)))
		}
		Expect(svc.IsMetric(channel.Channel{Name: "sy_node_metrics"})).To(BeFalse())
	})

	It("Should open after a user renames the folder and names a root channel Metrics",
		func(ctx SpecContext) {
			folder := MustSucceed(
				groups.CreateOrRetrieve(ctx, "Metrics", resource.TypeChannel),
			)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := groups.NewWriter(tx).
					Rename(ctx, folder.Key, "Host metrics"); err != nil {
					return err
				}
				ch := channel.Channel{
					Name:     "Metrics",
					DataType: telem.Float32T,
					Virtual:  true,
				}
				return channels.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			Expect(MustSucceed(metrics.OpenService(ctx, cfg)).Close()).To(Succeed())
		},
	)

	It("Should rename a root channel named Metrics past a name another channel holds",
		func(ctx SpecContext) {
			folder := MustSucceed(
				groups.CreateOrRetrieve(ctx, "Metrics", resource.TypeChannel),
			)
			chs := []channel.Channel{
				{Name: "Metrics", DataType: telem.Float32T, Virtual: true},
				{Name: "Metrics_2", DataType: telem.Float32T, Virtual: true},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := groups.NewWriter(tx).
					Rename(ctx, folder.Key, "Host metrics"); err != nil {
					return err
				}
				return channels.NewWriter(tx).CreateMany(ctx, &chs)
			})).To(Succeed())
			Expect(MustSucceed(metrics.OpenService(ctx, cfg)).Close()).To(Succeed())
			var renamed []channel.Channel
			Expect(channels.NewRetrieve().
				Where(channel.MatchKeys(channel.KeysFromChannels(chs)...)).
				Entries(&renamed).
				Exec(ctx, db)).To(Succeed())
			names := make(map[channel.Key]string, len(renamed))
			for _, ch := range renamed {
				names[ch.Key()] = ch.Name
			}
			Expect(names).To(Equal(map[channel.Key]string{
				chs[0].Key(): "Metrics_3",
				chs[1].Key(): "Metrics_2",
			}))
		},
	)

	It("Should make a new folder when a user deletes the stored one", func(
		ctx SpecContext,
	) {
		folder := MustSucceed(
			groups.CreateOrRetrieve(ctx, "Metrics", resource.TypeChannel),
		)
		var members []channel.Channel
		Expect(channels.NewRetrieve().
			Where(channel.MatchGroups(folder.Key)).
			Entries(&members).
			Exec(ctx, db)).To(Succeed())
		Expect(members).ToNot(BeEmpty())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			keys := channel.KeysFromChannels(members)
			if err := channels.NewWriter(tx).SetGroup(ctx, nil, keys...); err != nil {
				return err
			}
			return groups.NewWriter(tx).Delete(ctx, folder.Key)
		})).To(Succeed())
		Expect(MustSucceed(metrics.OpenService(ctx, cfg)).Close()).To(Succeed())
		var again group.Group
		Expect(groups.NewRetrieve().
			Where(group.MatchNames("Metrics")).
			Where(group.MatchHasParent(false)).
			Entry(&again).
			Exec(ctx, db)).To(Succeed())
		Expect(again.Key).ToNot(Equal(folder.Key))
	})
})

// openFolder opens a node with the services that the metrics service needs, and opens
// and closes the service once so that it creates its folder. It returns the config of
// the service.
func openFolder(ctx context.Context) metrics.ServiceConfig {
	GinkgoHelper()
	cfg := openConfig(ctx)
	Expect(MustSucceed(metrics.OpenService(ctx, cfg)).Close()).To(Succeed())
	return cfg
}

// openConfig opens a node with the services that the metrics service needs, and returns
// the config of the service.
func openConfig(ctx context.Context) metrics.ServiceConfig {
	GinkgoHelper()
	node := testutil.NewNode(ctx)
	svcs := framertestutil.OpenServices(ctx, node)
	return metrics.ServiceConfig{
		Status:             svcs.Status,
		Channel:            svcs.Channel,
		Calculation:        svcs.Calculation,
		Group:              svcs.Group,
		Framer:             svcs.OpenFramer(ctx, node),
		DB:                 node.DB,
		HostKey:            node.Identity.HostKey,
		Storage:            node.Storage,
		CollectionInterval: 5 * time.Second,
	}
}
