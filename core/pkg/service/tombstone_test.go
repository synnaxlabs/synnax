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
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Channel tombstones", Ordered, func() {
	var (
		layer *service.Layer
		db    *gorp.DB
		proj  project.Project
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svctestutil.OpenLayer(ctx, node))
		proj = project.Project{Name: "Tombstones"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Project.NewWriter(tx).Create(ctx, &proj)
		})).To(Succeed())
	})

	createFolderIn := func(ctx SpecContext, parent *group.Group) group.Group {
		GinkgoHelper()
		g := group.Group{Name: UniqueChannelName(), Scope: resource.TypeChannel}
		if parent != nil {
			g.Parent = new(parent.ResourceID())
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Group.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		return g
	}
	createFolder := func(ctx SpecContext) group.Group {
		GinkgoHelper()
		return createFolderIn(ctx, nil)
	}

	// createShown creates a channel named name in folder g and shows it in a schematic.
	createShown := func(ctx SpecContext, g group.Group, name string) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     name,
			DataType: telem.Float32T,
			Virtual:  true,
			Group:    &g.Key,
		}
		var value schematic.ValueNodeConfig
		value.SetDefaults()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Channel.NewWriter(tx).Create(ctx, &ch); err != nil {
				return err
			}
			value.Channel = ch.Key()
			return layer.Schematic.NewWriter(tx).Create(ctx, &schematic.Schematic{
				Name:    "pid",
				Project: &proj.Key,
				Nodes: []schematic.Node{{
					Key:    "value",
					Config: schematic.NodeConfig{Variant: value},
				}},
			})
		})).To(Succeed())
		return ch
	}

	// deleteShown creates a channel in folder g, shows it in a schematic, and deletes
	// it.
	deleteShown := func(ctx SpecContext, g group.Group) channel.Channel {
		GinkgoHelper()
		ch := createShown(ctx, g, UniqueChannelName())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Delete(ctx, ch.Key(), false)
		})).To(Succeed())
		return ch
	}

	tombstones := func(ctx SpecContext) []channel.Tombstone {
		GinkgoHelper()
		var out []channel.Tombstone
		Expect(gorp.NewRetrieve[channel.Key, channel.Tombstone]().
			Entries(&out).
			Exec(ctx, db)).To(Succeed())
		return out
	}

	It(
		"Should delete a channel folder and its tombstones through the group writer",
		func(
			ctx SpecContext,
		) {
			g := createFolder(ctx)
			dead := deleteShown(ctx, g)
			Expect(tombstones(ctx)).To(ContainElement(
				HaveField("Key", dead.Key()),
			))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Group.NewWriter(tx).Delete(ctx, g.Key)
			})).To(Succeed())
			Expect(tombstones(ctx)).ToNot(ContainElement(
				HaveField("Key", dead.Key()),
			))
			Expect(MustSucceed(layer.Group.NewRetrieve().
				Where(group.MatchKeys(g.Key)).
				Exists(ctx, db))).To(BeFalse())
		},
	)

	It("Should keep the tombstones of the folders that the delete does not name", func(
		ctx SpecContext,
	) {
		g := createFolder(ctx)
		other := createFolder(ctx)
		kept := deleteShown(ctx, other)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Group.NewWriter(tx).Delete(ctx, g.Key)
		})).To(Succeed())
		Expect(tombstones(ctx)).To(ContainElement(HaveField("Key", kept.Key())))
	})

	Describe("A folder delete plan", func() {
		It("Should list each tombstone of the folder with its path", func(
			ctx SpecContext,
		) {
			parent := createFolder(ctx)
			g := createFolderIn(ctx, &parent)
			dead := deleteShown(ctx, g)
			plan := MustSucceed(layer.Tree.PlanDelete(ctx, db, []group.Key{g.Key}, nil))
			Expect(plan.Records).To(Equal([]resource.ID{g.ResourceID()}))
			Expect(plan.Entries).To(Equal([]impact.Entry{{
				Record: channel.ResourceID(dead.Key()),
				Effect: impact.EffectDelete,
				Path:   new(parent.Name + "." + g.Name + "." + dead.Name),
			}}))
			Expect(plan.Token).ToNot(BeEmpty())
		})

		It("Should count a tombstone whose channel the caller cannot see", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx)
			dead := deleteShown(ctx, g)
			hidden := channel.ResourceID(dead.Key())
			plan := MustSucceed(layer.Tree.PlanDelete(
				ctx,
				db,
				[]group.Key{g.Key},
				func(id resource.ID) bool { return id != hidden },
			))
			Expect(plan.Entries).To(BeEmpty())
			Expect(plan.Hidden.Delete).To(BeEquivalentTo(1))
		})

		It(
			"Should refuse a folder that is not a channel folder",
			func(ctx SpecContext) {
				g := group.Group{
					Name:  UniqueChannelName(),
					Scope: resource.TypeSchematic,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.Group.NewWriter(tx).Create(ctx, &g)
				})).To(Succeed())
				Expect(layer.Tree.PlanDelete(ctx, db, []group.Key{g.Key}, nil)).
					Error().To(MatchError(validate.ErrValidation))
			},
		)

		It("Should apply the delete with the token of its plan", func(ctx SpecContext) {
			g := createFolder(ctx)
			dead := deleteShown(ctx, g)
			plan := MustSucceed(layer.Tree.PlanDelete(ctx, db, []group.Key{g.Key}, nil))
			var applied impact.Plan
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				applied, err = layer.Tree.ApplyDelete(
					ctx,
					tx,
					[]group.Key{g.Key},
					plan.Token,
					nil,
				)
				return err
			})).To(Succeed())
			Expect(applied).To(Equal(plan))
			Expect(tombstones(ctx)).ToNot(ContainElement(HaveField("Key", dead.Key())))
			Expect(MustSucceed(layer.Group.NewRetrieve().
				Where(group.MatchKeys(g.Key)).
				Exists(ctx, db))).To(BeFalse())
		})

		It("Should fail with the new plan when a tombstone joins the folder", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx)
			plan := MustSucceed(layer.Tree.PlanDelete(ctx, db, []group.Key{g.Key}, nil))
			dead := deleteShown(ctx, g)
			err := db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := layer.Tree.ApplyDelete(
					ctx,
					tx,
					[]group.Key{g.Key},
					plan.Token,
					nil,
				)
				return err
			})
			changed := MustBeOk(errors.AsType[impact.PlanChangedError](err))
			Expect(changed.Plan.Entries).To(ConsistOf(
				HaveField("Record", channel.ResourceID(dead.Key())),
			))
			Expect(MustSucceed(layer.Group.NewRetrieve().
				Where(group.MatchKeys(g.Key)).
				Exists(ctx, db))).To(BeTrue())
		})
	})

	Describe("A channel delete plan", func() {
		// renameOnto puts ch at the path of name with a plain rename. A create there
		// would heal the tombstone at that path.
		renameOnto := func(ctx SpecContext, ch channel.Channel, name string) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Rename(ctx, ch.Key(), name, false)
			})).To(Succeed())
		}

		It("Should list the tombstone that the delete replaces", func(ctx SpecContext) {
			g := createFolder(ctx)
			dead := deleteShown(ctx, g)
			live := createShown(ctx, g, UniqueChannelName())
			renameOnto(ctx, live, dead.Name)
			plan := MustSucceed(layer.Impact.Plan(
				ctx,
				db,
				[]resource.ID{channel.ResourceID(live.Key())},
				impact.PlanOptions{},
			))
			Expect(plan.Entries).To(ContainElement(impact.Entry{
				Record: channel.ResourceID(dead.Key()),
				Effect: impact.EffectDelete,
				Path:   new(g.Name + "." + dead.Name),
			}))
		})

		It("Should list no tombstone when nothing shows the channel", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx)
			dead := deleteShown(ctx, g)
			live := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
				Group:    &g.Key,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Create(ctx, &live)
			})).To(Succeed())
			renameOnto(ctx, live, dead.Name)
			plan := MustSucceed(layer.Impact.Plan(
				ctx,
				db,
				[]resource.ID{channel.ResourceID(live.Key())},
				impact.PlanOptions{},
			))
			Expect(plan.Entries).To(BeEmpty())
		})
	})

	// deleteInSchematic creates a channel in folder g that a schematic shows and
	// deletes it, so a tombstone keeps its path.
	deleteInSchematic := func(
		ctx SpecContext,
		g group.Group,
	) (channel.Channel, schematic.Schematic) {
		GinkgoHelper()
		dead := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
			Group:    &g.Key,
		}
		var value schematic.ValueNodeConfig
		value.SetDefaults()
		sch := schematic.Schematic{Name: "pid", Project: &proj.Key}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Channel.NewWriter(tx).Create(ctx, &dead); err != nil {
				return err
			}
			value.Channel = dead.Key()
			sch.Nodes = []schematic.Node{{
				Key:    "value",
				Config: schematic.NodeConfig{Variant: value},
			}}
			return layer.Schematic.NewWriter(tx).Create(ctx, &sch)
		})).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Delete(ctx, dead.Key(), false)
		})).To(Succeed())
		return dead, sch
	}
	// expectShows checks that sch shows only the channel with key k.
	expectShows := func(ctx SpecContext, sch schematic.Schematic, k channel.Key) {
		GinkgoHelper()
		var stored schematic.Schematic
		Expect(layer.Schematic.NewRetrieve().
			Where(schematic.MatchKeys(sch.Key)).
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		Expect(stored.Nodes).To(HaveLen(1))
		Expect(stored.Nodes[0].Config.Variant).To(HaveField("Channel", k))
	}

	It("Should heal a schematic's link onto a channel made at a tombstone path", func(
		ctx SpecContext,
	) {
		g := createFolder(ctx)
		dead, sch := deleteInSchematic(ctx, g)
		live := channel.Channel{
			Name:     dead.Name,
			DataType: telem.Float32T,
			Virtual:  true,
			Group:    &g.Key,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Create(ctx, &live)
		})).To(Succeed())
		expectShows(ctx, sch, live.Key())
		Expect(tombstones(ctx)).ToNot(ContainElement(HaveField("Key", dead.Key())))
	})

	It("Should heal a schematic's link onto a channel that an ungroup moves", func(
		ctx SpecContext,
	) {
		p := createFolder(ctx)
		g := createFolderIn(ctx, &p)
		dead, sch := deleteInSchematic(ctx, p)
		live := channel.Channel{
			Name:     dead.Name,
			DataType: telem.Float32T,
			Virtual:  true,
			Group:    &g.Key,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Create(ctx, &live)
		})).To(Succeed())
		expectShows(ctx, sch, dead.Key())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := layer.Tree.ApplyUngroup(ctx, tx, []group.Key{g.Key}, "", nil)
			return err
		})).To(Succeed())
		expectShows(ctx, sch, live.Key())
		Expect(tombstones(ctx)).ToNot(ContainElement(HaveField("Key", dead.Key())))
	})

	Describe("Calculation heals", func() {
		createIn := func(
			ctx SpecContext,
			g group.Group,
			name string,
			dt telem.DataType,
		) channel.Channel {
			GinkgoHelper()
			ch := channel.Channel{
				Name:     name,
				DataType: dt,
				Virtual:  true,
				Group:    &g.Key,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			return ch
		}
		// pathIn returns the path of ch in the top-level folder g.
		pathIn := func(g group.Group, ch channel.Channel) string {
			return g.Name + "." + ch.Name
		}
		del := func(ctx SpecContext, key channel.Key) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Channel.NewWriter(tx).Delete(ctx, key, false)
			})).To(Succeed())
		}
		createOutput := func(
			ctx SpecContext,
			c *calculation.Calculation,
			name string,
			g *group.Key,
		) error {
			return db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := layer.Calculation.NewWriter(tx).CreateOutput(ctx, c, name, g)
				return err
			})
		}
		stored := func(ctx SpecContext, key calculation.Key) calculation.Calculation {
			GinkgoHelper()
			var c calculation.Calculation
			Expect(layer.Calculation.NewRetrieve().
				Where(calculation.MatchKeys(key)).
				Entry(&c).
				Exec(ctx, db)).To(Succeed())
			return c
		}
		resetOn := func(reset channel.Key) []calculation.Operation {
			return []calculation.Operation{{Variant: calculation.AvgOperation{
				Window: calculation.Window{Reset: &reset},
			}}}
		}

		It("Should keep a calculation valid when a heal moves its primary", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx)
			dead := createIn(ctx, g, UniqueChannelName(), telem.Float32T)
			c := calculation.Calculation{
				Expression: fmt.Sprintf("return %s * 2", pathIn(g, dead)),
				Primary:    new(dead.Key()),
			}
			Expect(createOutput(ctx, &c, UniqueChannelName(), nil)).To(Succeed())
			del(ctx, dead.Key())
			live := createIn(ctx, g, dead.Name, telem.Float32T)
			healed := stored(ctx, c.Key)
			Expect(healed.Primary).To(HaveValue(Equal(live.Key())))
			Expect(healed.Reads).To(Equal([]channel.Key{live.Key()}))
		})

		It(
			"Should move the reset of a calculation onto a channel made at its path",
			func(
				ctx SpecContext,
			) {
				g := createFolder(ctx)
				in := createIn(ctx, g, UniqueChannelName(), telem.Float32T)
				dead := createIn(ctx, g, UniqueChannelName(), telem.BooleanT)
				c := calculation.Calculation{
					Expression: fmt.Sprintf("return %s * 2", pathIn(g, in)),
					Operations: resetOn(dead.Key()),
				}
				Expect(createOutput(ctx, &c, UniqueChannelName(), nil)).To(Succeed())
				del(ctx, dead.Key())
				live := createIn(ctx, g, dead.Name, telem.BooleanT)
				Expect(stored(ctx, c.Key).Operations).To(Equal(resetOn(live.Key())))
			},
		)

		It(
			"Should count a calculation in a delete plan after a heal of its read",
			func(ctx SpecContext) {
				g := createFolder(ctx)
				dead := createIn(ctx, g, UniqueChannelName(), telem.Float32T)
				c := calculation.Calculation{
					Expression: fmt.Sprintf("return %s * 2", pathIn(g, dead)),
				}
				Expect(createOutput(ctx, &c, UniqueChannelName(), nil)).To(Succeed())
				del(ctx, dead.Key())
				live := createIn(ctx, g, dead.Name, telem.Float32T)
				Expect(stored(ctx, c.Key).Reads).To(Equal([]channel.Key{live.Key()}))
				plan := MustSucceed(layer.Impact.Plan(
					ctx,
					db,
					[]resource.ID{channel.ResourceID(live.Key())},
					impact.PlanOptions{},
				))
				Expect(plan.Entries).To(BeEmpty())
				Expect(plan.Kept).To(Equal(uint32(1)))
			},
		)

		// failure returns the description of the error status of the calculation with
		// key k, or "" when it has none.
		failure := func(ctx SpecContext, k calculation.Key) string {
			GinkgoHelper()
			var statuses []calculation.Status
			Expect(layer.Status.NewRetrieve[struct{}]().
				Where(status.MatchOwners[struct{}](calculation.ResourceID(k))).
				Entries(&statuses).
				Exec(ctx, db)).To(Succeed())
			for _, s := range statuses {
				if s.Variant == status.VariantError {
					return s.Description
				}
			}
			return ""
		}

		It("Should heal one of two deleted reads of a calculation", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx)
			a := createIn(ctx, g, UniqueChannelName(), telem.Float32T)
			b := createIn(ctx, g, UniqueChannelName(), telem.Float32T)
			c := calculation.Calculation{
				Expression: fmt.Sprintf("return %s + %s", pathIn(g, a), pathIn(g, b)),
			}
			Expect(createOutput(ctx, &c, UniqueChannelName(), nil)).To(Succeed())
			del(ctx, a.Key())
			del(ctx, b.Key())
			liveA := createIn(ctx, g, a.Name, telem.Float32T)
			Expect(stored(ctx, c.Key).Reads).To(ConsistOf(liveA.Key(), b.Key()))
			Eventually(func() string { return failure(ctx, c.Key) }).
				WithTimeout(2 * time.Second).
				Should(ContainSubstring(b.Name))
			liveB := createIn(ctx, g, b.Name, telem.Float32T)
			Expect(stored(ctx, c.Key).Reads).To(ConsistOf(liveA.Key(), liveB.Key()))
			Eventually(func() string { return failure(ctx, c.Key) }).
				WithTimeout(2 * time.Second).
				Should(BeEmpty())
		})

		It("Should move the primary of a calculation that does not compile", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx)
			a := createIn(ctx, g, UniqueChannelName(), telem.Float32T)
			b := createIn(ctx, g, UniqueChannelName(), telem.Float32T)
			c := calculation.Calculation{
				Expression: fmt.Sprintf("return %s + %s", pathIn(g, a), pathIn(g, b)),
				Primary:    new(a.Key()),
			}
			Expect(createOutput(ctx, &c, UniqueChannelName(), nil)).To(Succeed())
			del(ctx, a.Key())
			del(ctx, b.Key())
			liveA := createIn(ctx, g, a.Name, telem.Float32T)
			healed := stored(ctx, c.Key)
			Expect(healed.Primary).To(HaveValue(Equal(liveA.Key())))
			Expect(healed.Reads).To(ConsistOf(liveA.Key(), b.Key()))
		})

		It("Should heal a read onto a channel of a type the expression refuses", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx)
			dead := createIn(ctx, g, UniqueChannelName(), telem.Float32T)
			c := calculation.Calculation{
				Expression: fmt.Sprintf("return %s * 2", pathIn(g, dead)),
			}
			Expect(createOutput(ctx, &c, UniqueChannelName(), nil)).To(Succeed())
			del(ctx, dead.Key())
			live := createIn(ctx, g, dead.Name, telem.StringT)
			Expect(stored(ctx, c.Key).Reads).To(Equal([]channel.Key{live.Key()}))
			Eventually(func() string { return failure(ctx, c.Key) }).
				WithTimeout(2 * time.Second).
				Should(ContainSubstring("cannot use str"))
		})

		It("Should refuse an ungroup that heals a reset into a cycle while a read is "+
			"missing", func(ctx SpecContext) {
			p := createFolder(ctx)
			g := createFolderIn(ctx, &p)
			in := createIn(ctx, p, UniqueChannelName(), telem.Float32T)
			dead := createIn(ctx, p, UniqueChannelName(), telem.BooleanT)
			c := calculation.Calculation{
				Expression: fmt.Sprintf("return %s * 2", pathIn(p, in)),
				Operations: resetOn(dead.Key()),
			}
			outputName := UniqueChannelName()
			Expect(createOutput(ctx, &c, outputName, nil)).To(Succeed())
			del(ctx, in.Key())
			del(ctx, dead.Key())
			loop := calculation.Calculation{
				Expression: fmt.Sprintf("return %s > 3", outputName),
			}
			Expect(createOutput(ctx, &loop, dead.Name, &g.Key)).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := layer.Tree.ApplyUngroup(ctx, tx, []group.Key{g.Key}, "", nil)
				return err
			})).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("read each other")),
			))
			Expect(stored(ctx, c.Key).Operations).To(Equal(resetOn(dead.Key())))
			Expect(tombstones(ctx)).To(ContainElement(HaveField("Key", dead.Key())))
		})

		It(
			"Should refuse a channel at the path of a reset that would read itself",
			func(
				ctx SpecContext,
			) {
				g := createFolder(ctx)
				in := createIn(ctx, g, UniqueChannelName(), telem.Float32T)
				dead := createIn(ctx, g, UniqueChannelName(), telem.BooleanT)
				c := calculation.Calculation{
					Expression: fmt.Sprintf("return %s * 2", pathIn(g, in)),
					Operations: resetOn(dead.Key()),
				}
				outputName := UniqueChannelName()
				Expect(createOutput(ctx, &c, outputName, nil)).To(Succeed())
				del(ctx, dead.Key())
				loop := calculation.Calculation{
					Expression: fmt.Sprintf("return %s > 3", outputName),
				}
				Expect(createOutput(ctx, &loop, dead.Name, &g.Key)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("read each other")),
				))
				Expect(stored(ctx, c.Key).Operations).To(Equal(resetOn(dead.Key())))
				Expect(tombstones(ctx)).To(ContainElement(HaveField("Key", dead.Key())))
			},
		)
	})
})

var _ = Describe("Channel heals across starts", func() {
	It("Should heal a schematic's link onto a metrics channel that a start makes again",
		func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			first := MustSucceed(svctestutil.OpenLayer(ctx, n))
			firstOpen := true
			DeferCleanup(func(ctx SpecContext) {
				if firstOpen {
					Expect(first.Close(ctx)).To(Succeed())
				}
			})
			const metricName = "sy_node_1_metrics_cpu_percentage"
			var dead channel.Channel
			Expect(first.Channel.NewRetrieve().
				Where(channel.MatchNames(metricName)).
				Entry(&dead).
				Exec(ctx, n.DB)).To(Succeed())
			proj := project.Project{Name: "Metrics"}
			var value schematic.ValueNodeConfig
			value.SetDefaults()
			value.Channel = dead.Key()
			sch := schematic.Schematic{
				Name: "host",
				Nodes: []schematic.Node{{
					Key:    "value",
					Config: schematic.NodeConfig{Variant: value},
				}},
			}
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				if err := first.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
					return err
				}
				sch.Project = &proj.Key
				return first.Schematic.NewWriter(tx).Create(ctx, &sch)
			})).To(Succeed())
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return first.Channel.NewWriter(tx).Delete(ctx, dead.Key(), false)
			})).To(Succeed())
			firstOpen = false
			Expect(first.Close(ctx)).To(Succeed())
			second := MustOpenContext(svctestutil.OpenLayer(ctx, n))
			var live channel.Channel
			Expect(second.Channel.NewRetrieve().
				Where(channel.MatchNames(metricName)).
				Entry(&live).
				Exec(ctx, n.DB)).To(Succeed())
			Expect(live.Key()).ToNot(Equal(dead.Key()))
			var stored schematic.Schematic
			Expect(second.Schematic.NewRetrieve().
				Where(schematic.MatchKeys(sch.Key)).
				Entry(&stored).
				Exec(ctx, n.DB)).To(Succeed())
			Expect(stored.Nodes).To(HaveLen(1))
			Expect(stored.Nodes[0].Config.Variant).
				To(HaveField("Channel", live.Key()))
		})
})
