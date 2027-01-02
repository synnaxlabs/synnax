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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/metrics"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Folder after a user change", func() {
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
	folder := func(ctx context.Context) group.Group {
		GinkgoHelper()
		var members []channel.Channel
		Expect(channels.NewRetrieve().
			Where(channel.MatchHandles("sy_node_1_metrics_cpu_percentage")).
			Entries(&members).
			Exec(ctx, db)).To(Succeed())
		Expect(members).To(HaveLen(1))
		Expect(members[0].Group).ToNot(BeNil())
		var g group.Group
		Expect(groups.NewRetrieve().
			Where(group.MatchKeys(*members[0].Group)).
			Entry(&g).
			Exec(ctx, db)).To(Succeed())
		return g
	}
	rootChannel := func(ctx context.Context, tx gorp.Tx, name string) error {
		ch := channel.Channel{Handle: name, DataType: telem.Float32T, Virtual: true}
		return channels.NewWriter(tx).Create(ctx, &ch)
	}

	It(
		"Should open after a user deletes the folder and gives a root channel the handle metrics",
		func(ctx SpecContext) {
			f := folder(ctx)
			var members []channel.Channel
			Expect(channels.NewRetrieve().
				Where(channel.MatchGroups(f.Key)).
				Entries(&members).
				Exec(ctx, db)).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				keys := channel.KeysFromChannels(members)
				w := channels.NewWriter(tx)
				if err := w.SetGroup(ctx, nil, keys...); err != nil {
					return err
				}
				if err := groups.NewWriter(tx).Delete(ctx, f.Key); err != nil {
					return err
				}
				return rootChannel(ctx, tx, "metrics")
			})).To(Succeed())
			Expect(MustSucceed(metrics.OpenService(ctx, cfg)).Close()).To(Succeed())
		},
	)

	It("Should open a v0.62 store whose Metrics folder has another handle and a root "+
		"channel holds the handle metrics", func(ctx SpecContext) {
		f := folder(ctx)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			gw := groups.NewWriter(tx)
			if err := gw.ChangeHandle(ctx, f.Key, "host_metrics"); err != nil {
				return err
			}
			return rootChannel(ctx, tx, "metrics")
		})).To(Succeed())
		Expect(MustSucceed(metrics.OpenService(ctx, cfg)).Close()).To(Succeed())
	})

	topLevel := func(ctx context.Context) []group.Group {
		GinkgoHelper()
		var roots []group.Group
		Expect(groups.NewRetrieve().
			Where(group.MatchHandles("metrics")).
			Where(group.MatchHasParent(false)).
			Entries(&roots).
			Exec(ctx, db)).To(Succeed())
		return roots
	}

	It("Should make a top-level folder and its channels after a user moves the folder "+
		"under another", func(ctx SpecContext) {
		f := folder(ctx)
		parent := MustSucceed(
			groups.CreateOrRetrieve(ctx, "Plant", resource.TypeChannel),
		)
		id := parent.ResourceID()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return groups.NewWriter(tx).SetParent(ctx, &id, f.Key)
		})).To(Succeed())
		Expect(MustSucceed(metrics.OpenService(ctx, cfg)).Close()).To(Succeed())
		roots := topLevel(ctx)
		Expect(roots).To(HaveLen(1))
		Expect(roots[0].Key).ToNot(Equal(f.Key))
		var cpus []channel.Channel
		Expect(channels.NewRetrieve().
			Where(channel.MatchHandles("sy_node_1_metrics_cpu_percentage")).
			Entries(&cpus).
			Exec(ctx, db)).To(Succeed())
		Expect(cpus).To(ConsistOf(
			HaveField("Group", HaveValue(Equal(f.Key))),
			HaveField("Group", HaveValue(Equal(roots[0].Key))),
		))
	})

	It(
		"Should make a folder named Metrics after a user changes the handle of the folder",
		func(
			ctx SpecContext,
		) {
			f := folder(ctx)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groups.NewWriter(tx).ChangeHandle(ctx, f.Key, "host_metrics")
			})).To(Succeed())
			Expect(MustSucceed(metrics.OpenService(ctx, cfg)).Close()).To(Succeed())
			roots := topLevel(ctx)
			Expect(roots).To(HaveLen(1))
			Expect(roots[0].Key).ToNot(Equal(f.Key))
		},
	)

	It(
		"Should change the handle of a top-level channel metrics and warn at the next start",
		func(ctx SpecContext) {
			f := folder(ctx)
			var members []channel.Channel
			Expect(channels.NewRetrieve().
				Where(channel.MatchGroups(f.Key)).
				Entries(&members).
				Exec(ctx, db)).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				keys := channel.KeysFromChannels(members)
				if err := channels.NewWriter(tx).
					SetGroup(ctx, nil, keys...); err != nil {
					return err
				}
				if err := groups.NewWriter(tx).Delete(ctx, f.Key); err != nil {
					return err
				}
				return rootChannel(ctx, tx, "metrics")
			})).To(Succeed())
			named := func(name string) []channel.Channel {
				GinkgoHelper()
				var chs []channel.Channel
				Expect(channels.NewRetrieve().
					Where(channel.MatchPaths(name)).
					Entries(&chs).
					Exec(ctx, db)).To(Succeed())
				return chs
			}
			for range 2 {
				Expect(MustSucceed(metrics.OpenService(ctx, cfg)).Close()).
					To(Succeed())
				Expect(named("metrics")).To(BeEmpty())
				Expect(named("metrics_2")).To(HaveLen(1))
				Expect(named("metrics_3")).To(BeEmpty())
				Expect(topLevel(ctx)).To(HaveLen(1))
			}
			var warnings []status.Status[any]
			Expect(gorp.BindValues(gorp.NewRetrieve[status.Key, *status.Status[any]]().
				Where(gorp.Match(func(_ gorp.Context, s *status.Status[any]) (bool, error) {
					return s.Name == "metrics_2", nil
				})),
				&warnings).
				Exec(ctx, db)).To(Succeed())
			Expect(warnings).To(ConsistOf(SatisfyAll(
				HaveField("Variant", status.VariantWarning),
				HaveField("Message", "Changed handle of channel"),
				HaveField(
					"Description",
					ContainSubstring("The Core needs the handle metrics for its "+
						"metrics folder, so the handle of the channel is now metrics_2."),
				),
			)))
		},
	)

	It("Should open when projects made after a change of the folder hold the handle "+
		"metrics", func(ctx SpecContext) {
		f := folder(ctx)
		MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: db}))
		stand3 := project.Project{Key: uuid.New(), Name: "Stand 3"}
		stand4 := project.Project{Key: uuid.New(), Name: "Stand 4"}
		held := group.Group{
			Name:   "Metrics",
			Scope:  resource.TypeChannel,
			Parent: new(stand3.ResourceID()),
		}
		ch := channel.Channel{
			Handle:   "metrics",
			DataType: telem.Float32T,
			Virtual:  true,
			Project:  &stand4.Key,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := gorp.WrapWriter[project.Key, *project.Project](tx)
			if err := w.Set(ctx, &stand3, &stand4); err != nil {
				return err
			}
			gw := groups.NewWriter(tx)
			if err := gw.ChangeHandle(ctx, f.Key, "host_metrics"); err != nil {
				return err
			}
			if err := gw.Create(ctx, &held); err != nil {
				return err
			}
			return channels.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		Expect(MustSucceed(metrics.OpenService(ctx, cfg)).Close()).To(Succeed())
		Expect(topLevel(ctx)).To(HaveLen(1))
		var g group.Group
		Expect(groups.NewRetrieve().
			Where(group.MatchKeys(held.Key)).
			Entry(&g).
			Exec(ctx, db)).To(Succeed())
		Expect(g.Handle).To(Equal("metrics_2"))
		Expect(g.Parent).To(HaveValue(Equal(stand3.ResourceID())))
		Expect(channels.NewRetrieve().
			Where(channel.MatchKeys(ch.Key())).
			Entry(&ch).
			Exec(ctx, db)).To(Succeed())
		Expect(ch.Handle).To(Equal("metrics_2"))
		Expect(ch.Project).To(HaveValue(Equal(stand4.Key)))
	})

	It("Should store no key of the folder", func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, closer, err := tx.Get([]byte("sy_metrics_folder"))
			if err == nil {
				return closer.Close()
			}
			return err
		})).To(MatchError(query.ErrNotFound))
	})

	It("Should take a user's root folder named Metrics after the stored one is gone",
		func(ctx SpecContext) {
			f := folder(ctx)
			var members []channel.Channel
			Expect(channels.NewRetrieve().
				Where(channel.MatchGroups(f.Key)).
				Entries(&members).
				Exec(ctx, db)).To(Succeed())
			var mine group.Group
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				keys := channel.KeysFromChannels(members)
				w := channels.NewWriter(tx)
				if err := w.SetGroup(ctx, nil, keys...); err != nil {
					return err
				}
				if err := groups.NewWriter(tx).Delete(ctx, f.Key); err != nil {
					return err
				}
				mine = group.Group{Name: "Metrics", Scope: resource.TypeChannel}
				return groups.NewWriter(tx).Create(ctx, &mine)
			})).To(Succeed())
			Expect(MustSucceed(metrics.OpenService(ctx, cfg)).Close()).To(Succeed())
			Expect(MustSucceed(metrics.OpenService(ctx, cfg)).Close()).To(Succeed())
		},
	)
})
