// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package graph_test

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	graph "github.com/synnaxlabs/synnax/pkg/service/calculation/graph"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a folder change under a calculation that reads a path",
	Ordered, ContinueOnFailure, func() {
		var (
			db        *gorp.DB
			svc       *channel.Service
			groups    *group.Service
			statusSvc *status.Service
			calcs     calctestutil.Creator
		)
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			node := testutil.NewNode(ctx)
			db = node.DB
			groups = MustOpen(group.OpenService(ctx, group.ServiceConfig{
				DB: db,
				NameRules: map[resource.Type]group.NameRule{
					resource.TypeChannel: channel.CheckFolderName,
				},
			}))
			MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
			statusSvc = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
			svc = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
				Channel: node.Channel,
				Framer:  node.Framer,
				TS:      node.Storage.TS,
				DB:      db,
				HostKey: node.Identity.HostKey,
				Status:  statusSvc,
				Group:   groups,
			}))
			calcs = calctestutil.Creator{
				DB:      db,
				Channel: svc,
				Calculation: MustOpen(calculation.OpenService(
					ctx,
					calculation.ServiceConfig{
						DB:      db,
						Channel: svc,
						Framer:  node.Framer,
						Status:  statusSvc,
					},
				)),
			}
			MustOpen(graph.Open(ctx, graph.Config{
				DB:          db,
				Channel:     svc,
				Calculation: calcs.Calculation,
				Status:      statusSvc,
				Group:       groups,
			}))
		})
		folder := func(ctx SpecContext, name string) group.Group {
			GinkgoHelper()
			g := group.Group{Name: name, Scope: resource.TypeChannel}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groups.NewWriter(tx).Create(ctx, &g)
			})).To(Succeed())
			return g
		}
		renameFolder := func(ctx SpecContext, key group.Key, name string) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groups.NewWriter(tx).Rename(ctx, key, name)
			})).To(Succeed())
		}
		create := func(ctx SpecContext, name string, g *group.Key) channel.Channel {
			GinkgoHelper()
			ch := channel.Channel{
				Name:     name,
				DataType: telem.Int64T,
				Virtual:  true,
				Group:    g,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			return ch
		}
		calc := func(ctx SpecContext, name, expression string) channel.Channel {
			GinkgoHelper()
			return MustSucceed(calcs.Create(
				ctx,
				calctestutil.Calculation{
					Name:       name,
					DataType:   telem.Int64T,
					Expression: expression,
				},
			))
		}
		hasStatus := func(ctx SpecContext, key channel.Key) func() bool {
			return func() bool {
				c := MustSucceed(calcs.CalculationOf(ctx, key))
				var statuses []calculation.Status
				Expect(statusSvc.NewRetrieve[struct{}]().
					Where(status.MatchOwners[struct{}](calculation.ResourceID(c.Key))).
					Entries(&statuses).
					Exec(ctx, db)).To(Succeed())
				return len(statuses) > 0
			}
		}

		It("Should mark a calculation that reads a renamed channel by name, as "+
			"main does", func(ctx SpecContext) {
			read := create(ctx, "ren_x", nil)
			c := calc(ctx, "ren_x_calc", "return ren_x + 1")
			Consistently(hasStatus(ctx, c.Key()), 200*time.Millisecond).
				Should(BeFalse())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Rename(ctx, read.Key(), "ren_x2", false)
			})).To(Succeed())
			Eventually(hasStatus(ctx, c.Key()), 2*time.Second, 10*time.Millisecond).
				Should(BeTrue(), "no status after the rename of the channel it reads")
		})

		It("Should mark a calculation that reads a path through a renamed folder",
			func(ctx SpecContext) {
				g := folder(ctx, "ren_stand")
				create(ctx, "ren_y", &g.Key)
				c := calc(ctx, "ren_y_calc", "return ren_stand.ren_y + 1")
				Consistently(hasStatus(ctx, c.Key()), 200*time.Millisecond).
					Should(BeFalse())
				renameFolder(ctx, g.Key, "ren_stand2")
				Eventually(hasStatus(ctx, c.Key()), 2*time.Second, 10*time.Millisecond).
					Should(
						BeTrue(),
						"no status after the rename of the folder on its path",
					)
			})

		It("Should mark a calculation that reads a path through a moved folder",
			func(ctx SpecContext) {
				rig := folder(ctx, "mv_rig")
				g := folder(ctx, "mv_stand")
				create(ctx, "mv_y", &g.Key)
				c := calc(ctx, "mv_y_calc", "return mv_stand.mv_y + 1")
				Consistently(hasStatus(ctx, c.Key()), 200*time.Millisecond).
					Should(BeFalse())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return groups.NewWriter(tx).
						SetParent(ctx, new(rig.ResourceID()), g.Key)
				})).To(Succeed())
				Eventually(hasStatus(ctx, c.Key()), 2*time.Second, 10*time.Millisecond).
					Should(
						BeTrue(),
						"no status after the move of the folder on its path",
					)
			})

		It("Should mark a calculation that reads a path through a folder under a "+
			"renamed folder", func(ctx SpecContext) {
			outer := folder(ctx, "nest_outer")
			inner := folder(ctx, "nest_inner")
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groups.NewWriter(tx).
					SetParent(ctx, new(outer.ResourceID()), inner.Key)
			})).To(Succeed())
			create(ctx, "nest_y", &inner.Key)
			c := calc(ctx, "nest_y_calc", "return nest_outer.nest_inner.nest_y + 1")
			Consistently(hasStatus(ctx, c.Key()), 200*time.Millisecond).
				Should(BeFalse())
			renameFolder(ctx, outer.Key, "nest_outer2")
			Eventually(hasStatus(ctx, c.Key()), 2*time.Second, 10*time.Millisecond).
				Should(
					BeTrue(),
					"no status after the rename of a folder above its folder",
				)
		})

		It("Should heal a calculation when a folder rename makes its path name a "+
			"channel", func(ctx SpecContext) {
			p := folder(ctx, "heal_p")
			q := folder(ctx, "heal_q")
			z := create(ctx, "heal_z", &p.Key)
			c := calc(ctx, "heal_z_calc", "return heal_p.heal_z + 1")
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).SetGroup(ctx, &q.Key, z.Key())
			})).To(Succeed())
			Eventually(hasStatus(ctx, c.Key()), 2*time.Second, 10*time.Millisecond).
				Should(BeTrue(), "no status after its channel moved off the path")
			renameFolder(ctx, p.Key, "heal_old")
			renameFolder(ctx, q.Key, "heal_p")
			Eventually(hasStatus(ctx, c.Key()), 2*time.Second, 10*time.Millisecond).
				Should(
					BeFalse(),
					"a status after a folder rename put the channel back at its path",
				)
		})
	})
