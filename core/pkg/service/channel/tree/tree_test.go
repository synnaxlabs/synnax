// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package tree_test

import (
	"bytes"
	"context"
	"sync/atomic"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel/tree"
	"github.com/synnaxlabs/synnax/pkg/service/cleanup"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

// display holds a channel through a weak link, so a delete of the channel keeps a
// tombstone of its path.
type display struct {
	Key     string
	Channel channel.Key
}

func (d display) GorpKey() string { return d.Key }

// recordOf returns the record that holder stands for: the entry itself.
func recordOf(holder gorp.Target) resource.ID {
	return resource.ID{Type: resource.Type(holder.Table), Key: holder.Key}
}

var _ = Describe("Service", Ordered, func() {
	var (
		db       *gorp.DB
		channels *channel.Service
		groups   *group.Service
		rules    *cleanup.Service
		svc      *tree.Service
		displays *gorp.Table[string, *display]
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		// display has no generated codec, so the store encodes with msgpack.
		db = DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
		StartRun(db.Run)
		groups = MustOpen(group.OpenService(ctx, group.ServiceConfig{
			DB:        db,
			NameRules: NameRules(),
			// channels and rules open after groups, so the hook reads them when it
			// runs.
			DeleteMembers: map[resource.Type]group.DeleteMembers{
				resource.TypeChannel: func(
					ctx context.Context,
					tx gorp.Tx,
					folders []group.Key,
				) error {
					if err := rules.NewWriter(tx).
						DeleteGroups(ctx, folders...); err != nil {
						return err
					}
					return channels.NewWriter(tx).DeleteTombstones(ctx, folders...)
				},
			},
		}))
		channels = openChannels(ctx, node, db, groups)
		displays = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *display]{
			DB:   db,
			Name: "display",
			References: []gorp.Reference[string, *display]{
				gorp.NewKeyReference(
					gorp.KeyReferenceConfig[string, *display, channel.Key]{
						Name:     "channel",
						Table:    "channel",
						OnDelete: gorp.Weak,
						Kind:     gorp.Use,
						Targets: func(d *display) []channel.Key {
							return []channel.Key{d.Channel}
						},
					},
				),
			},
		}))
		rules = MustOpen(cleanup.OpenService(ctx, cleanup.ServiceConfig{DB: db}))
		svc = MustSucceed(tree.OpenService(ctx, tree.ServiceConfig{
			Channel:     channels,
			Group:       groups,
			Cleanup:     rules,
			RecordOf:    recordOf,
			DB:          db,
			TextHolders: map[resource.Type]tree.TextHolder{},
		}))
	})

	createFolder := func(ctx SpecContext, parent *group.Group) group.Group {
		GinkgoHelper()
		g := group.Group{Name: UniqueChannelName(), Scope: resource.TypeChannel}
		if parent != nil {
			g.Parent = new(parent.ResourceID())
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return groups.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		return g
	}
	create := func(ctx SpecContext, name string, g group.Group) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     name,
			DataType: telem.Float32T,
			Virtual:  true,
			Group:    &g.Key,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		Expect(displays.NewCreate().
			Entry(&display{Key: UniqueChannelName(), Channel: ch.Key()}).
			Exec(ctx, db)).To(Succeed())
		return ch
	}
	renameFolder := func(ctx SpecContext, k group.Key) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return groups.NewWriter(tx).Rename(ctx, k, UniqueChannelName())
		})).To(Succeed())
	}
	// deleteShown creates a channel that a display shows in folder g and deletes it, so
	// a tombstone keeps its path.
	deleteShown := func(ctx SpecContext, g group.Group) channel.Channel {
		GinkgoHelper()
		ch := create(ctx, UniqueChannelName(), g)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Delete(ctx, ch.Key(), false)
		})).To(Succeed())
		return ch
	}
	entryOf := func(ch channel.Channel, path string) impact.Entry {
		return impact.Entry{
			Record: channel.ResourceID(ch.Key()),
			Effect: impact.EffectDelete,
			Path:   new(path),
		}
	}
	folderExists := func(ctx SpecContext, g group.Group) bool {
		GinkgoHelper()
		return MustSucceed(groups.NewRetrieve().
			Where(group.MatchKeys(g.Key)).
			Exists(ctx, db))
	}

	Describe("OpenService", func() {
		It("Should refuse a config with no services or record lookup", func(
			ctx SpecContext,
		) {
			Expect(tree.OpenService(ctx)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("channel")),
				MatchError(ContainSubstring("group")),
				MatchError(ContainSubstring("cleanup")),
				MatchError(ContainSubstring("record_of")),
			))
		})
	})

	Describe("Prepare of Rename", func() {
		It("Should return no pass when it fails to read the text of a holder", func(
			ctx SpecContext,
		) {
			ch := create(ctx, UniqueChannelName(), createFolder(ctx, nil))
			var (
				errRead = errors.New("read failed")
				failing atomic.Bool
				id      = resource.ID{Type: "holder", Key: "a"}
			)
			holder := tree.TextHolder{
				Written: func(
					_ context.Context,
					_ gorp.Snapshot,
					since uint64,
				) ([]resource.ID, uint64, error) {
					if since == 0 {
						return []resource.ID{id}, 1, nil
					}
					return nil, 1, nil
				},
				Read: func(
					context.Context,
					gorp.Snapshot,
					resource.ID,
				) (resolver.Text, bool, error) {
					if failing.Load() {
						return resolver.Text{}, false, errRead
					}
					return resolver.Text{Source: "x := " + ch.Name}, true, nil
				},
			}
			failingSvc := MustSucceed(tree.OpenService(ctx, tree.ServiceConfig{
				Channel:     channels,
				Group:       groups,
				Cleanup:     rules,
				RecordOf:    recordOf,
				DB:          db,
				TextHolders: map[resource.Type]tree.TextHolder{id.Type: holder},
			}))
			failing.Store(true)
			Expect(failingSvc.Prepare(
				ctx, failingSvc.Rename(ch.Key(), UniqueChannelName()),
			)).
				Error().To(MatchError(errRead))
		})
	})

	createRule := func(ctx SpecContext, g group.Group) impact.Entry {
		GinkgoHelper()
		r := cleanup.Rule{Target: new(g.ResourceID()), Keep: new(telem.Hour)}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rules.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		return impact.Entry{
			Record: cleanup.ResourceID(r.Key),
			Effect: impact.EffectDelete,
		}
	}

	ruleExists := func(ctx SpecContext, g group.Group) bool {
		GinkgoHelper()
		return MustSucceed(rules.NewRetrieve().
			Where(cleanup.MatchTargets(g.ResourceID())).
			Exists(ctx, db))
	}

	Describe("PlanDelete", func() {
		It("Should list each tombstone of the folders with its path", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			dead := deleteShown(ctx, g)
			p := MustSucceed(svc.PlanDelete(ctx, db, []group.Key{g.Key}))
			Expect(p.Records).To(Equal([]resource.ID{g.ResourceID()}))
			Expect(p.Entries).To(Equal([]impact.Entry{
				entryOf(dead, g.Name+"."+dead.Name),
			}))
			Expect(p.Token).ToNot(BeEmpty())
		})

		It("Should list the cleanup rule of each folder", func(ctx SpecContext) {
			g, other := createFolder(ctx, nil), createFolder(ctx, nil)
			dead := deleteShown(ctx, g)
			rule := createRule(ctx, g)
			createRule(ctx, other)
			p := MustSucceed(svc.PlanDelete(ctx, db, []group.Key{g.Key}))
			Expect(p.Entries).To(Equal([]impact.Entry{
				entryOf(dead, g.Name+"."+dead.Name),
				rule,
			}))
		})

		It("Should end the path of a tombstone in a stored folder cycle", func(
			ctx SpecContext,
		) {
			top := createFolder(ctx, nil)
			dead := deleteShown(ctx, top)
			below := createFolder(ctx, &top)
			// A v0.62 Core moved a folder with no check of its own chain, so an
			// upgraded store can hold a chain that comes back to a folder it passed.
			top.Parent = new(below.ResourceID())
			Expect(gorp.WrapWriter[group.Key, *group.Group](db).Set(ctx, &top)).
				To(Succeed())
			done := make(chan impact.Plan, 1)
			go func() {
				defer GinkgoRecover()
				done <- MustSucceed(svc.PlanDelete(ctx, db, []group.Key{top.Key}))
			}()
			var p impact.Plan
			Eventually(done).WithTimeout(time.Second).Should(Receive(&p))
			Expect(p.Entries).To(Equal([]impact.Entry{
				entryOf(dead, below.Name+"."+top.Name+"."+dead.Name),
			}))
		})

		It("Should refuse a group that is not a channel folder", func(ctx SpecContext) {
			g := group.Group{Name: UniqueChannelName(), Scope: resource.TypeSchematic}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groups.NewWriter(tx).Create(ctx, &g)
			})).To(Succeed())
			Expect(
				svc.PlanDelete(ctx, db, []group.Key{g.Key}),
			).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					g.ResourceID().String()+" is not a channel folder",
				)),
			))
		})
	})

	Describe("ApplyDelete", func() {
		It("Should delete the folders, their tombstones, and their rules", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			deleteShown(ctx, g)
			createRule(ctx, g)
			planned := MustSucceed(svc.PlanDelete(ctx, db, []group.Key{g.Key}))
			var applied impact.Plan
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				applied, err = svc.ApplyDelete(
					ctx,
					tx,
					[]group.Key{g.Key},
					planned.Token,
				)
				return err
			})).To(Succeed())
			Expect(applied).To(Equal(planned))
			Expect(folderExists(ctx, g)).To(BeFalse())
			Expect(MustSucceed(channels.Tombstones(ctx, db, g.Key))).To(BeEmpty())
			Expect(ruleExists(ctx, g)).To(BeFalse())
		})

		It("Should fail with the new plan when the token names another one", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			deleteShown(ctx, g)
			planned := MustSucceed(svc.PlanDelete(ctx, db, []group.Key{g.Key}))
			later := deleteShown(ctx, g)
			err := db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.ApplyDelete(ctx, tx, []group.Key{g.Key}, planned.Token)
				return err
			})
			changed := MustBeOK(errors.AsType[impact.PlanChangedError](err))
			Expect(changed.Plan.Entries).To(ContainElement(
				entryOf(later, g.Name+"."+later.Name),
			))
			Expect(changed.Plan.Token).ToNot(Equal(planned.Token))
			Expect(folderExists(ctx, g)).To(BeTrue())
		})

		DescribeTable(
			"Should fail with the plan as it is now when another viewer changes its path",
			func(ctx SpecContext, renamed func(g, parent group.Group) group.Key) {
				parent := createFolder(ctx, nil)
				g := createFolder(ctx, &parent)
				keys := []group.Key{g.Key}
				planned := MustSucceed(svc.PlanDelete(ctx, db, keys))
				renameFolder(ctx, renamed(g, parent))
				err := db.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := svc.ApplyDelete(ctx, tx, keys, planned.Token)
					return err
				})
				changed := MustBeOK(errors.AsType[impact.PlanChangedError](err))
				Expect(changed.Plan.Token).ToNot(Equal(planned.Token))
				Expect(
					changed.Plan,
				).To(Equal(MustSucceed(svc.PlanDelete(ctx, db, keys))))
				Expect(folderExists(ctx, g)).To(BeTrue())
			},
			Entry("a rename of the folder", func(g, _ group.Group) group.Key {
				return g.Key
			}),
			Entry("a rename of its parent", func(_, parent group.Group) group.Key {
				return parent.Key
			}),
		)

		It("Should return only the records when the token is empty", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			deleteShown(ctx, g)
			var applied impact.Plan
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				applied, err = svc.ApplyDelete(ctx, tx, []group.Key{g.Key}, "")
				return err
			})).To(Succeed())
			Expect(
				applied,
			).To(Equal(impact.Plan{Records: []resource.ID{g.ResourceID()}}))
			Expect(folderExists(ctx, g)).To(BeFalse())
		})

		It("Should refuse a folder that still holds a channel", func(ctx SpecContext) {
			g := createFolder(ctx, nil)
			dead := deleteShown(ctx, g)
			create(ctx, UniqueChannelName(), g)
			planned := MustSucceed(svc.PlanDelete(ctx, db, []group.Key{g.Key}))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.ApplyDelete(ctx, tx, []group.Key{g.Key}, planned.Token)
				return err
			})).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"cannot delete group "+g.Name+" because it is not empty",
				)),
			))
			Expect(folderExists(ctx, g)).To(BeTrue())
			Expect(MustSucceed(channels.Tombstones(ctx, db, g.Key))).To(
				HaveExactElements(HaveField("Key", dead.Key())),
			)
		})

		It("Should refuse a folder that holds a folder the delete does not name", func(
			ctx SpecContext,
		) {
			parent := createFolder(ctx, nil)
			createFolder(ctx, &parent)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.ApplyDelete(ctx, tx, []group.Key{parent.Key}, "")
				return err
			})).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"cannot delete group "+parent.Name+" because it is not empty",
				)),
			))
			Expect(folderExists(ctx, parent)).To(BeTrue())
		})
	})

	Describe("DeleteEntries", func() {
		// replaceShown deletes a shown channel in g, then plans the delete of a shown
		// channel at the same path, whose tombstone replaces the first one's.
		replaceShown := func(
			ctx SpecContext,
			g group.Group,
		) (dead, live channel.Channel, effects gorp.DeleteEffects) {
			GinkgoHelper()
			dead = deleteShown(ctx, g)
			live = create(ctx, dead.Name, g)
			_, effects = MustSucceed2(
				channels.PlanDelete(ctx, db, channel.Keys{live.Key()}),
			)
			return dead, live, effects
		}

		It("Should list the tombstone that the delete replaces, with its path", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			dead, live, effects := replaceShown(ctx, g)
			Expect(svc.DeleteEntries(
				ctx,
				db,
				[]resource.ID{channel.ResourceID(live.Key())},
				effects,
			)).To(Equal([]impact.Entry{entryOf(dead, g.Name+"."+dead.Name)}))
		})
	})

	Describe("TombstoneEntries", func() {
		It("Should list each tombstone with its path", func(ctx SpecContext) {
			outer := createFolder(ctx, nil)
			inner := createFolder(ctx, &outer)
			dead := create(ctx, UniqueChannelName(), inner)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).Delete(ctx, dead.Key(), false)
			})).To(Succeed())
			Expect(svc.TombstoneEntries(ctx, db, dead.Key())).
				To(Equal([]impact.Entry{{
					Record: dead.ResourceID(),
					Effect: impact.EffectDelete,
					Path:   new(outer.Name + "." + inner.Name + "." + dead.Name),
				}}))
		})

		It("Should list nothing for no keys", func(ctx SpecContext) {
			Expect(svc.TombstoneEntries(ctx, db)).To(BeEmpty())
		})

		It("Should fail for a channel with no tombstone", func(ctx SpecContext) {
			live := create(ctx, UniqueChannelName(), createFolder(ctx, nil))
			Expect(svc.TombstoneEntries(ctx, db, live.Key())).Error().
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Ungroup", func() {
		createNamedFolder := func(
			ctx SpecContext,
			name string,
			parent group.Group,
		) group.Group {
			GinkgoHelper()
			g := group.Group{
				Name:   name,
				Scope:  resource.TypeChannel,
				Parent: new(parent.ResourceID()),
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groups.NewWriter(tx).Create(ctx, &g)
			})).To(Succeed())
			return g
		}
		// deleteNamed creates a channel named name that a display shows in folder g and
		// deletes it, so a tombstone keeps its path.
		deleteNamed := func(ctx SpecContext, name string, g group.Group) channel.Channel {
			GinkgoHelper()
			ch := create(ctx, name, g)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).Delete(ctx, ch.Key(), false)
			})).To(Succeed())
			return ch
		}
		dropOf := func(ch channel.Channel, path string) impact.Entry {
			return impact.Entry{
				Record: channel.ResourceID(ch.Key()),
				Effect: impact.EffectDrop,
				Path:   new(path),
			}
		}
		ungroup := func(
			ctx SpecContext,
			token string,
			keys ...group.Key,
		) (impact.Plan, error) {
			var applied impact.Plan
			err := db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				applied, err = svc.ApplyUngroup(ctx, tx, keys, nil, nil, token)
				return err
			})
			return applied, err
		}
		retrieveChannel := func(ctx SpecContext, k channel.Key) channel.Channel {
			GinkgoHelper()
			var ch channel.Channel
			Expect(channels.NewRetrieve().
				Where(channel.MatchKeys(k)).
				Entry(&ch).
				Exec(ctx, db)).To(Succeed())
			return ch
		}
		retrieveGroup := func(ctx SpecContext, k group.Key) group.Group {
			GinkgoHelper()
			var g group.Group
			Expect(groups.NewRetrieve().
				Where(group.MatchKeys(k)).
				Entry(&g).
				Exec(ctx, db)).To(Succeed())
			return g
		}
		tombstoneKeys := func(ctx SpecContext, g group.Group) []channel.Key {
			GinkgoHelper()
			ts := MustSucceed(channels.Tombstones(ctx, db, g.Key))
			keys := make([]channel.Key, len(ts))
			for i, t := range ts {
				keys[i] = t.Key
			}
			return keys
		}

		Describe("The plan of a taken name", func() {
			planUngroup := func(
				ctx SpecContext,
				allowed func(resource.ID) (bool, error),
				folders ...group.Group,
			) (impact.Plan, error) {
				keys := make([]group.Key, len(folders))
				for i, f := range folders {
					keys[i] = f.Key
				}
				return svc.PlanUngroup(ctx, db, keys, nil, allowed)
			}

			It("Should refuse a child folder whose name the parent holds", func(
				ctx SpecContext,
			) {
				p := createFolder(ctx, nil)
				f := createFolder(ctx, &p)
				name := UniqueChannelName()
				createNamedFolder(ctx, name, f)
				create(ctx, name, p)
				Expect(planUngroup(ctx, nil, f)).Error().To(MatchError(
					"name: a channel named " + name +
						" already exists in the same group",
				))
			})

			It("Should refuse a channel whose name the parent holds", func(
				ctx SpecContext,
			) {
				p := createFolder(ctx, nil)
				f := createFolder(ctx, &p)
				held := create(ctx, UniqueChannelName(), p)
				create(ctx, held.Name, f)
				Expect(planUngroup(ctx, nil, f)).Error().To(MatchError(
					"name: a channel named " + held.Name +
						" already exists in the same group",
				))
			})

			It("Should refuse a channel and a folder of one name from two folders",
				func(ctx SpecContext) {
					p := createFolder(ctx, nil)
					f, g := createFolder(ctx, &p), createFolder(ctx, &p)
					name := UniqueChannelName()
					create(ctx, name, f)
					createNamedFolder(ctx, name, g)
					Expect(planUngroup(ctx, nil, f, g)).Error().To(MatchError(
						"name: a group named " + name +
							" already exists in the same group",
					))
				},
			)

			It("Should plan a member named like a folder that the ungroup deletes",
				func(ctx SpecContext) {
					p := createFolder(ctx, nil)
					f := createFolder(ctx, &p)
					create(ctx, f.Name, f)
					MustSucceed(planUngroup(ctx, nil, f))
				},
			)

			It("Should plan an ungrouped folder inside another with a taken name",
				func(ctx SpecContext) {
					p := createFolder(ctx, nil)
					f := createFolder(ctx, &p)
					name := UniqueChannelName()
					create(ctx, name, p)
					inner := createNamedFolder(ctx, name, f)
					MustSucceed(planUngroup(ctx, nil, f, inner))
				},
			)

			It("Should refuse the apply of a name that is taken after the plan", func(
				ctx SpecContext,
			) {
				p := createFolder(ctx, nil)
				f := createFolder(ctx, &p)
				held := create(ctx, UniqueChannelName(), p)
				ch := create(ctx, UniqueChannelName(), f)
				plan := MustSucceed(planUngroup(ctx, nil, f))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channels.NewWriter(tx).
						Rename(ctx, held.Key(), ch.Name, false)
				})).To(Succeed())
				Expect(ungroup(ctx, plan.Token, f.Key)).Error().To(MatchError(
					"0.name: a channel named " + ch.Name +
						" already exists in the same group",
				))
				Expect(retrieveChannel(ctx, ch.Key()).Group).To(Equal(&f.Key))
			})

			It("Should plan a name whose holder is hidden, and refuse the apply", func(
				ctx SpecContext,
			) {
				p := createFolder(ctx, nil)
				f := createFolder(ctx, &p)
				held := create(ctx, UniqueChannelName(), p)
				ch := create(ctx, held.Name, f)
				plan := MustSucceed(planUngroup(ctx, func(
					id resource.ID,
				) (bool, error) {
					return id != channel.ResourceID(held.Key()), nil
				}, f))
				Expect(ungroup(ctx, plan.Token, f.Key)).Error().
					To(MatchError(validate.ErrValidation))
				Expect(retrieveChannel(ctx, ch.Key()).Group).To(Equal(&f.Key))
			})
		})

		Describe("PlanUngroup", func() {
			It("Should list each tombstone that drops, with its current path", func(
				ctx SpecContext,
			) {
				p := createFolder(ctx, nil)
				g := createFolder(ctx, &p)
				dead := deleteNamed(ctx, UniqueChannelName(), g)
				create(ctx, dead.Name, p)
				deleteShown(ctx, g)
				plan := MustSucceed(
					svc.PlanUngroup(ctx, db, []group.Key{g.Key}, nil, nil),
				)
				Expect(plan.Entries).To(Equal([]impact.Entry{
					dropOf(dead, p.Name+"."+g.Name+"."+dead.Name),
				}))
				Expect(plan.Records).To(Equal([]resource.ID{g.ResourceID()}))
				Expect(plan.Token).ToNot(BeEmpty())
			})

			It("Should drop a tombstone whose new path holds a tombstone", func(
				ctx SpecContext,
			) {
				p := createFolder(ctx, nil)
				g := createFolder(ctx, &p)
				name := UniqueChannelName()
				deleteNamed(ctx, name, p)
				dead := deleteNamed(ctx, name, g)
				plan := MustSucceed(
					svc.PlanUngroup(ctx, db, []group.Key{g.Key}, nil, nil),
				)
				Expect(plan.Entries).To(Equal([]impact.Entry{
					dropOf(dead, p.Name+"."+g.Name+"."+name),
				}))
			})

			It("Should drop a tombstone whose path a moved channel takes",
				func(ctx SpecContext) {
					p := createFolder(ctx, nil)
					g := createFolder(ctx, &p)
					dead := deleteNamed(ctx, UniqueChannelName(), g)
					create(ctx, dead.Name, g)
					plan := MustSucceed(
						svc.PlanUngroup(ctx, db, []group.Key{g.Key}, nil, nil),
					)
					Expect(plan.Entries).To(Equal([]impact.Entry{
						dropOf(dead, p.Name+"."+g.Name+"."+dead.Name),
					}))
				},
			)

			It("Should drop the later folder's tombstone on a shared path",
				func(ctx SpecContext) {
					p := createFolder(ctx, nil)
					f := createFolder(ctx, &p)
					g := createFolder(ctx, &f)
					name := UniqueChannelName()
					inF := deleteNamed(ctx, name, f)
					inG := deleteNamed(ctx, name, g)
					later := dropOf(inG, p.Name+"."+f.Name+"."+g.Name+"."+name)
					if bytes.Compare(g.Key[:], f.Key[:]) < 0 {
						later = dropOf(inF, p.Name+"."+f.Name+"."+name)
					}
					plan := MustSucceed(
						svc.PlanUngroup(ctx, db, []group.Key{f.Key, g.Key}, nil, nil),
					)
					Expect(plan.Entries).To(Equal([]impact.Entry{later}))
				},
			)

			It("Should refuse a group that is not a channel folder", func(
				ctx SpecContext,
			) {
				g := group.Group{
					Name:  UniqueChannelName(),
					Scope: resource.TypeSchematic,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return groups.NewWriter(tx).Create(ctx, &g)
				})).To(Succeed())
				Expect(
					svc.PlanUngroup(ctx, db, []group.Key{g.Key}, nil, nil),
				).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						g.ResourceID().String()+" is not a channel folder",
					)),
				))
			})

			It("Should give an ungroup a token apart from a delete of the same folders",
				func(ctx SpecContext) {
					g := createFolder(ctx, nil)
					keys := []group.Key{g.Key}
					ungrouped := MustSucceed(svc.PlanUngroup(ctx, db, keys, nil, nil))
					deleted := MustSucceed(svc.PlanDelete(ctx, db, keys))
					Expect(ungrouped.Token).ToNot(Equal(deleted.Token))
				},
			)

			It("Should move the members of a stored folder cycle to the top", func(
				ctx SpecContext,
			) {
				// A v0.62 Core moved a folder with no check of its own chain.
				first, second := createFolder(ctx, nil), createFolder(ctx, nil)
				first.Parent = new(second.ResourceID())
				second.Parent = new(first.ResourceID())
				w := gorp.WrapWriter[group.Key, *group.Group](db)
				Expect(w.Set(ctx, &first, &second)).To(Succeed())
				DeferCleanup(func(ctx SpecContext) {
					Expect(w.Delete(ctx, first.Key, second.Key)).To(Succeed())
				})
				done := make(chan error, 1)
				go func() {
					_, err := svc.PlanUngroup(
						ctx,
						db,
						[]group.Key{first.Key, second.Key},
						nil,
						nil,
					)
					done <- err
				}()
				Eventually(done).WithTimeout(time.Second).Should(Receive(Succeed()))
			})
		})

		Describe("The cleanup rule of a folder", func() {
			It("Should be in the plan and go with the folder", func(ctx SpecContext) {
				p := createFolder(ctx, nil)
				g := createFolder(ctx, &p)
				createRule(ctx, p)
				rule := createRule(ctx, g)
				planned := MustSucceed(
					svc.PlanUngroup(ctx, db, []group.Key{g.Key}, nil, nil),
				)
				Expect(planned.Entries).To(Equal([]impact.Entry{rule}))
				Expect(ungroup(ctx, planned.Token, g.Key)).To(Equal(planned))
				Expect(ruleExists(ctx, g)).To(BeFalse())
				Expect(ruleExists(ctx, p)).To(BeTrue())
			})
		})

		Describe("ApplyUngroup", func() {
			It("Should move the members of a folder to its parent and delete it", func(
				ctx SpecContext,
			) {
				p := createFolder(ctx, nil)
				g := createFolder(ctx, &p)
				ch := create(ctx, UniqueChannelName(), g)
				h := createFolder(ctx, &g)
				dead := deleteShown(ctx, g)
				planned := MustSucceed(
					svc.PlanUngroup(ctx, db, []group.Key{g.Key}, nil, nil),
				)
				Expect(ungroup(ctx, planned.Token, g.Key)).To(Equal(planned))
				Expect(retrieveChannel(ctx, ch.Key()).Group).To(Equal(&p.Key))
				Expect(
					retrieveGroup(ctx, h.Key).Parent,
				).To(Equal(new(p.ResourceID())))
				Expect(tombstoneKeys(ctx, p)).To(ContainElement(dead.Key()))
				Expect(folderExists(ctx, g)).To(BeFalse())
			})

			It("Should ungroup a folder whose kept name breaks the name rule", func(
				ctx SpecContext,
			) {
				p := createFolder(ctx, nil)
				g := group.Group{
					Key:    uuid.New(),
					Name:   "Stand\tA",
					Scope:  resource.TypeChannel,
					Parent: new(p.ResourceID()),
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return gorp.WrapWriter[group.Key, *group.Group](tx).Set(ctx, &g)
				})).To(Succeed())
				ch := create(ctx, UniqueChannelName(), g)
				MustSucceed(ungroup(ctx, "", g.Key))
				Expect(retrieveChannel(ctx, ch.Key()).Group).To(Equal(&p.Key))
				Expect(folderExists(ctx, g)).To(BeFalse())
			})

			It("Should broadcast no action on a folder that it deletes", func(
				ctx SpecContext,
			) {
				p := createFolder(ctx, nil)
				g := createFolder(ctx, &p)
				create(ctx, g.Name, g)
				rec := &Recorder[group.Key, group.Action]{}
				DeferCleanup(groups.Actions().OnChange(rec.Record))
				MustSucceed(ungroup(ctx, "", g.Key))
				Expect(folderExists(ctx, g)).To(BeFalse())
				Expect(rec.Snapshot()).ToNot(ContainElement(HaveField("Key", g.Key)))
			})

			It("Should take the channels out of any folder at the top", func(
				ctx SpecContext,
			) {
				g := createFolder(ctx, nil)
				ch := create(ctx, UniqueChannelName(), g)
				MustSucceed(ungroup(ctx, "", g.Key))
				Expect(retrieveChannel(ctx, ch.Key()).Group).To(BeNil())
				Expect(folderExists(ctx, g)).To(BeFalse())
			})

			It("Should delete each tombstone that drops", func(ctx SpecContext) {
				p := createFolder(ctx, nil)
				g := createFolder(ctx, &p)
				dead := deleteNamed(ctx, UniqueChannelName(), g)
				live := create(ctx, dead.Name, p)
				MustSucceed(ungroup(ctx, "", g.Key))
				Expect(tombstoneKeys(ctx, p)).ToNot(ContainElement(dead.Key()))
				Expect(retrieveChannel(ctx, live.Key()).Group).To(Equal(&p.Key))
			})

			It("Should move nested folders' members to the outermost parent", func(
				ctx SpecContext,
			) {
				p := createFolder(ctx, nil)
				f := createFolder(ctx, &p)
				g := createFolder(ctx, &f)
				ch := create(ctx, UniqueChannelName(), g)
				MustSucceed(ungroup(ctx, "", f.Key, g.Key))
				Expect(retrieveChannel(ctx, ch.Key()).Group).To(Equal(&p.Key))
				Expect(folderExists(ctx, f)).To(BeFalse())
				Expect(folderExists(ctx, g)).To(BeFalse())
			})

			It("Should ungroup a folder that holds a folder of its own name", func(
				ctx SpecContext,
			) {
				p := createFolder(ctx, nil)
				f := createFolder(ctx, &p)
				namesake := createNamedFolder(ctx, f.Name, f)
				MustSucceed(ungroup(ctx, "", f.Key))
				Expect(
					retrieveGroup(ctx, namesake.Key).Parent,
				).To(Equal(new(p.ResourceID())))
			})

			It("Should rename a folder aside past a member named like the first name",
				func(ctx SpecContext) {
					p := createFolder(ctx, nil)
					f := createFolder(ctx, &p)
					namesake := createNamedFolder(ctx, f.Name, f)
					aside := createNamedFolder(ctx, f.Key.String()+" (ungrouping)", f)
					MustSucceed(ungroup(ctx, "", f.Key))
					for _, moved := range []group.Group{namesake, aside} {
						Expect(
							retrieveGroup(ctx, moved.Key).Parent,
						).To(Equal(new(p.ResourceID())))
					}
				},
			)

			DescribeTable(
				"Should move a member named like the aside name of another folder "+
					"that the ungroup names",
				func(ctx SpecContext, nested bool) {
					p := createFolder(ctx, nil)
					f := createFolder(ctx, &p)
					parent := p
					if nested {
						parent = f
					}
					other := createFolder(ctx, &parent)
					member := createNamedFolder(
						ctx,
						f.Key.String()+" (ungrouping)",
						other,
					)
					MustSucceed(ungroup(ctx, "", f.Key, other.Key))
					Expect(
						retrieveGroup(ctx, member.Key).Parent,
					).To(Equal(new(p.ResourceID())))
					Expect(folderExists(ctx, f)).To(BeFalse())
				},
				Entry("in a sibling folder", false),
				Entry("in a folder inside it", true),
			)

			It("Should leave a folder as it was when a move fails", func(
				ctx SpecContext,
			) {
				p := createFolder(ctx, nil)
				f := createFolder(ctx, &p)
				name := UniqueChannelName()
				child := createNamedFolder(ctx, name, f)
				createNamedFolder(ctx, name, p)
				ch := create(ctx, UniqueChannelName(), f)
				Expect(ungroup(ctx, "", f.Key)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"named "+name+" already exists in the same group",
					)),
				))
				Expect(retrieveGroup(ctx, f.Key).Name).To(Equal(f.Name))
				Expect(
					retrieveGroup(ctx, child.Key).Parent,
				).To(Equal(new(f.ResourceID())))
				Expect(retrieveChannel(ctx, ch.Key()).Group).To(Equal(&f.Key))
			})

			It("Should fail with the new plan when the token names another one", func(
				ctx SpecContext,
			) {
				p := createFolder(ctx, nil)
				g := createFolder(ctx, &p)
				planned := MustSucceed(
					svc.PlanUngroup(ctx, db, []group.Key{g.Key}, nil, nil),
				)
				dead := deleteNamed(ctx, UniqueChannelName(), g)
				create(ctx, dead.Name, p)
				_, err := ungroup(ctx, planned.Token, g.Key)
				changed := MustBeOK(errors.AsType[impact.PlanChangedError](err))
				Expect(changed.Plan.Entries).To(Equal([]impact.Entry{
					dropOf(dead, p.Name+"."+g.Name+"."+dead.Name),
				}))
				Expect(changed.Plan.Token).ToNot(Equal(planned.Token))
				Expect(folderExists(ctx, g)).To(BeTrue())
			})

			DescribeTable(
				"Should fail with the plan as it is now when another viewer changes its "+
					"path",
				func(ctx SpecContext, renamed func(g, parent group.Group) group.Key) {
					parent := createFolder(ctx, nil)
					g := createFolder(ctx, &parent)
					keys := []group.Key{g.Key}
					planned := MustSucceed(svc.PlanUngroup(ctx, db, keys, nil, nil))
					renameFolder(ctx, renamed(g, parent))
					_, err := ungroup(ctx, planned.Token, g.Key)
					changed := MustBeOK(errors.AsType[impact.PlanChangedError](err))
					Expect(changed.Plan.Token).ToNot(Equal(planned.Token))
					Expect(
						changed.Plan,
					).To(Equal(MustSucceed(svc.PlanUngroup(ctx, db, keys, nil, nil))))
					Expect(folderExists(ctx, g)).To(BeTrue())
				},
				Entry("a rename of the folder", func(g, _ group.Group) group.Key {
					return g.Key
				}),
				Entry("a rename of its parent", func(_, parent group.Group) group.Key {
					return parent.Key
				}),
			)

			It("Should return only the records when the token is empty", func(
				ctx SpecContext,
			) {
				g := createFolder(ctx, nil)
				Expect(ungroup(ctx, "", g.Key)).To(
					Equal(impact.Plan{Records: []resource.ID{g.ResourceID()}}),
				)
			})
		})
	})
})
