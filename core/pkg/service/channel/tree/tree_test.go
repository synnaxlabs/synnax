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
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/gorp"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel/tree"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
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
		e        env
		displays *gorp.Table[string, *display]
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		e = openEnv(ctx)
		displays = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *display]{
			DB:   e.db,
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
	})

	// create creates a channel named name in folder g, and a display that shows it.
	create := func(ctx SpecContext, name string, g group.Group) channel.Channel {
		GinkgoHelper()
		ch := e.createChannel(ctx, name, &g)
		Expect(displays.NewCreate().
			Entry(&display{Key: UniqueChannelName(), Channel: ch.Key()}).
			Exec(ctx, e.db)).To(Succeed())
		return ch
	}
	// deleteNamed creates a channel named name that a display shows in folder g and
	// deletes it, so a tombstone keeps its path.
	deleteNamed := func(ctx SpecContext, name string, g group.Group) channel.Channel {
		GinkgoHelper()
		ch := create(ctx, name, g)
		Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
			return e.channels.NewWriter(tx).Delete(ctx, ch.Key(), false)
		})).To(Succeed())
		return ch
	}
	deleteShown := func(ctx SpecContext, g group.Group) channel.Channel {
		GinkgoHelper()
		return deleteNamed(ctx, UniqueChannelName(), g)
	}
	entryOf := func(ch channel.Channel, path string) impact.Entry {
		return impact.Entry{
			Record: channel.ResourceID(ch.Key()),
			Effect: impact.EffectDelete,
			Path:   new(path),
		}
	}
	createRule := func(ctx SpecContext, g group.Group) impact.Entry {
		GinkgoHelper()
		r := retention.Rule{Target: new(g.ResourceID()), Keep: new(telem.Hour)}
		Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
			return e.rules.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		return impact.Entry{
			Record: retention.ResourceID(r.Key),
			Effect: impact.EffectDelete,
		}
	}
	createCopyRule := func(ctx SpecContext, g group.Group) impact.Entry {
		GinkgoHelper()
		l := link.Link{
			Key:  uuid.New(),
			Name: "Plant Core",
			Route: link.Route{Variant: link.DialRoute{
				Address: net.Address{Host: "127.0.0.1"},
			}},
		}
		r := replication.Rule{
			Target:  new(g.ResourceID()),
			Samples: replication.Samples{Variant: replication.AllSamples{}},
		}
		Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := gorp.WrapWriter[link.Key, *link.Link](tx).
				Set(ctx, &l); err != nil {
				return err
			}
			r.Link = l.Key
			return e.copies.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		return impact.Entry{
			Record: replication.ResourceID(r.Key), Effect: impact.EffectDelete,
		}
	}
	ruleExists := func(ctx SpecContext, g group.Group) bool {
		GinkgoHelper()
		return MustSucceed(e.rules.NewRetrieve().
			Where(retention.MatchTargets(g.ResourceID())).
			Exists(ctx, e.db))
	}
	folderExists := func(ctx SpecContext, g group.Group) bool {
		GinkgoHelper()
		return MustSucceed(e.groups.NewRetrieve().
			Where(group.MatchKeys(g.Key)).
			Exists(ctx, e.db))
	}

	Describe("OpenService", func() {
		It("Should refuse a config with no services or record lookup", func(
			ctx SpecContext,
		) {
			Expect(tree.OpenService(ctx)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("channel")),
				MatchError(ContainSubstring("group")),
				MatchError(ContainSubstring("retention")),
				MatchError(ContainSubstring("replication")),
				MatchError(ContainSubstring("record_of")),
			))
		})
	})

	Describe("Prepare of Rename", func() {
		var (
			errRead = errors.New("read failed")
			id      = resource.ID{Type: "holder", Key: "a"}
		)
		DescribeTable("Should return no pass when it fails to read a holder", func(
			ctx SpecContext,
			fail func(h *tree.TextHolder),
		) {
			ch := e.createChannel(ctx, UniqueChannelName(), nil)
			scope := symbol.NewRoot(nil, []*symbol.Symbol{{
				Name: ch.Name,
				Kind: symbol.KindChannel,
				ID:   int(ch.Key()),
			}})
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
					return resolver.Text{Source: "x := " + ch.Name}, true, nil
				},
				Analyze: func(
					context.Context,
					gorp.Snapshot,
					*resolver.Lookups,
					resource.ID,
					string,
				) (func(line, column int) *symbol.Symbol, bool, error) {
					return func(int, int) *symbol.Symbol { return scope }, true, nil
				},
			}
			holders := map[resource.Type]tree.TextHolder{id.Type: holder}
			svc := MustSucceed(tree.OpenService(ctx, tree.ServiceConfig{
				Channel:     e.channels,
				Group:       e.groups,
				Retention:   e.rules,
				Replication: e.copies,
				RecordOf:    recordOf,
				DB:          e.db,
				TextHolders: holders,
			}))
			fail(&holder)
			holders[id.Type] = holder
			Expect(svc.Prepare(ctx, svc.Rename(ch.Key(), UniqueChannelName()))).
				Error().To(MatchError(errRead))
		},
			Entry("its text", func(h *tree.TextHolder) {
				h.Read = func(
					context.Context,
					gorp.Snapshot,
					resource.ID,
				) (resolver.Text, bool, error) {
					return resolver.Text{}, false, errRead
				}
			}),
			Entry("the channels of its last compile", func(h *tree.TextHolder) {
				h.Kept = func(
					context.Context,
					gorp.Snapshot,
					resource.ID,
				) ([]channel.Key, error) {
					return nil, errRead
				}
			}),
		)
	})

	Describe("PlanDelete", func() {
		It("Should list each tombstone of the folders with its path", func(
			ctx SpecContext,
		) {
			g := e.createFolder(ctx, nil)
			dead := deleteShown(ctx, g)
			p := MustSucceed(e.svc.PlanDelete(ctx, e.db, []group.Key{g.Key}))
			Expect(p.Records).To(Equal([]resource.ID{g.ResourceID()}))
			Expect(p.Entries).To(Equal([]impact.Entry{
				entryOf(dead, g.Name+"."+dead.Name),
			}))
			Expect(p.Token).ToNot(BeEmpty())
		})

		It("Should list the retention rule of each folder", func(ctx SpecContext) {
			g, other := e.createFolder(ctx, nil), e.createFolder(ctx, nil)
			dead := deleteShown(ctx, g)
			rule := createRule(ctx, g)
			createRule(ctx, other)
			p := MustSucceed(e.svc.PlanDelete(ctx, e.db, []group.Key{g.Key}))
			Expect(p.Entries).To(Equal([]impact.Entry{
				entryOf(dead, g.Name+"."+dead.Name),
				rule,
			}))
		})

		It("Should list the replication rule of each folder", func(ctx SpecContext) {
			g, other := e.createFolder(ctx, nil), e.createFolder(ctx, nil)
			rule := createCopyRule(ctx, g)
			createCopyRule(ctx, other)
			p := MustSucceed(e.svc.PlanDelete(ctx, e.db, []group.Key{g.Key}))
			Expect(p.Entries).To(Equal([]impact.Entry{rule}))
		})

		It("Should end the path of a tombstone in a stored folder cycle", func(
			ctx SpecContext,
		) {
			top := e.createFolder(ctx, nil)
			dead := deleteShown(ctx, top)
			below := e.createFolder(ctx, &top)
			// A v0.62 Core moved a folder with no check of its own chain, so an
			// upgraded store can hold a chain that comes back to a folder it passed.
			top.Parent = new(below.ResourceID())
			Expect(gorp.WrapWriter[group.Key, *group.Group](e.db).Set(ctx, &top)).
				To(Succeed())
			done := make(chan impact.Plan, 1)
			go func() {
				defer GinkgoRecover()
				done <- MustSucceed(e.svc.PlanDelete(ctx, e.db, []group.Key{top.Key}))
			}()
			var p impact.Plan
			Eventually(done).WithTimeout(time.Second).Should(Receive(&p))
			Expect(p.Entries).To(Equal([]impact.Entry{
				entryOf(dead, below.Name+"."+top.Name+"."+dead.Name),
			}))
		})
	})

	Describe("ApplyDelete", func() {
		It("Should delete the folders, their tombstones, and their rules", func(
			ctx SpecContext,
		) {
			g := e.createFolder(ctx, nil)
			deleteShown(ctx, g)
			createRule(ctx, g)
			planned := MustSucceed(e.svc.PlanDelete(ctx, e.db, []group.Key{g.Key}))
			var applied impact.Plan
			Expect(e.db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				applied, err = e.svc.ApplyDelete(
					ctx,
					tx,
					[]group.Key{g.Key},
					planned.Token,
				)
				return err
			})).To(Succeed())
			Expect(applied).To(Equal(planned))
			Expect(folderExists(ctx, g)).To(BeFalse())
			Expect(MustSucceed(e.channels.Tombstones(ctx, e.db, g.Key))).To(BeEmpty())
			Expect(ruleExists(ctx, g)).To(BeFalse())
		})

		It("Should fail with the new plan when the token names another one", func(
			ctx SpecContext,
		) {
			g := e.createFolder(ctx, nil)
			deleteShown(ctx, g)
			planned := MustSucceed(e.svc.PlanDelete(ctx, e.db, []group.Key{g.Key}))
			later := deleteShown(ctx, g)
			err := e.db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := e.svc.ApplyDelete(ctx, tx, []group.Key{g.Key}, planned.Token)
				return err
			})
			changed := MustBeOK(errors.AsType[impact.PlanChangedError](err))
			Expect(changed.Plan.Entries).To(ContainElement(
				entryOf(later, g.Name+"."+later.Name),
			))
			Expect(changed.Plan.Token).ToNot(Equal(planned.Token))
			Expect(folderExists(ctx, g)).To(BeTrue())
		})

		It("Should return only the records when the token is empty", func(
			ctx SpecContext,
		) {
			g := e.createFolder(ctx, nil)
			deleteShown(ctx, g)
			var applied impact.Plan
			Expect(e.db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				applied, err = e.svc.ApplyDelete(ctx, tx, []group.Key{g.Key}, "")
				return err
			})).To(Succeed())
			Expect(applied).To(Equal(impact.Plan{
				Records: []resource.ID{g.ResourceID()},
			}))
			Expect(folderExists(ctx, g)).To(BeFalse())
		})

		It("Should refuse a folder that still holds a channel", func(ctx SpecContext) {
			g := e.createFolder(ctx, nil)
			dead := deleteShown(ctx, g)
			create(ctx, UniqueChannelName(), g)
			planned := MustSucceed(e.svc.PlanDelete(ctx, e.db, []group.Key{g.Key}))
			Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := e.svc.ApplyDelete(ctx, tx, []group.Key{g.Key}, planned.Token)
				return err
			})).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"cannot delete group "+g.Name+" because it is not empty",
				)),
			))
			Expect(folderExists(ctx, g)).To(BeTrue())
			Expect(MustSucceed(e.channels.Tombstones(ctx, e.db, g.Key))).To(
				HaveExactElements(HaveField("Key", dead.Key())),
			)
		})

		It("Should refuse a folder that holds a folder the delete does not name", func(
			ctx SpecContext,
		) {
			parent := e.createFolder(ctx, nil)
			e.createFolder(ctx, &parent)
			Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := e.svc.ApplyDelete(ctx, tx, []group.Key{parent.Key}, "")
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
				e.channels.PlanDelete(ctx, e.db, channel.Keys{live.Key()}),
			)
			return dead, live, effects
		}

		It("Should list the tombstone that the delete replaces, with its path", func(
			ctx SpecContext,
		) {
			g := e.createFolder(ctx, nil)
			dead, live, effects := replaceShown(ctx, g)
			Expect(e.svc.DeleteEntries(
				ctx,
				e.db,
				[]resource.ID{channel.ResourceID(live.Key())},
				effects,
			)).To(Equal([]impact.Entry{entryOf(dead, g.Name+"."+dead.Name)}))
		})
	})

	Describe("TombstoneEntries", func() {
		It("Should list each tombstone with its path", func(ctx SpecContext) {
			outer := e.createFolder(ctx, nil)
			inner := e.createFolder(ctx, &outer)
			dead := deleteShown(ctx, inner)
			Expect(e.svc.TombstoneEntries(ctx, e.db, dead.Key())).
				To(Equal([]impact.Entry{
					entryOf(dead, outer.Name+"."+inner.Name+"."+dead.Name),
				}))
		})

		It("Should list nothing for no keys", func(ctx SpecContext) {
			Expect(e.svc.TombstoneEntries(ctx, e.db)).To(BeEmpty())
		})

		It("Should fail for a channel with no tombstone", func(ctx SpecContext) {
			live := create(ctx, UniqueChannelName(), e.createFolder(ctx, nil))
			Expect(e.svc.TombstoneEntries(ctx, e.db, live.Key())).Error().
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Ungroup", func() {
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
			err := e.db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				applied, err = e.svc.ApplyUngroup(ctx, tx, keys, nil, nil, token)
				return err
			})
			return applied, err
		}
		retrieveChannel := func(ctx SpecContext, k channel.Key) channel.Channel {
			GinkgoHelper()
			var ch channel.Channel
			Expect(e.channels.NewRetrieve().
				Where(channel.MatchKeys(k)).
				Entry(&ch).
				Exec(ctx, e.db)).To(Succeed())
			return ch
		}
		retrieveGroup := func(ctx SpecContext, k group.Key) group.Group {
			GinkgoHelper()
			var g group.Group
			Expect(e.groups.NewRetrieve().
				Where(group.MatchKeys(k)).
				Entry(&g).
				Exec(ctx, e.db)).To(Succeed())
			return g
		}
		parentOf := func(ctx SpecContext, g group.Group) *resource.ID {
			GinkgoHelper()
			return retrieveGroup(ctx, g.Key).Parent
		}
		tombstoneKeys := func(ctx SpecContext, g group.Group) []channel.Key {
			GinkgoHelper()
			ts := MustSucceed(e.channels.Tombstones(ctx, e.db, g.Key))
			keys := make([]channel.Key, len(ts))
			for i, t := range ts {
				keys[i] = t.Key
			}
			return keys
		}

		Describe("The retention rule of a folder", func() {
			It("Should be in the plan and go with the folder", func(ctx SpecContext) {
				p := e.createFolder(ctx, nil)
				g := e.createFolder(ctx, &p)
				createRule(ctx, p)
				rule := createRule(ctx, g)
				planned := MustSucceed(
					e.svc.PlanUngroup(ctx, e.db, []group.Key{g.Key}, nil, nil),
				)
				Expect(planned.Entries).To(Equal([]impact.Entry{rule}))
				Expect(ungroup(ctx, planned.Token, g.Key)).To(Equal(planned))
				Expect(ruleExists(ctx, g)).To(BeFalse())
				Expect(ruleExists(ctx, p)).To(BeTrue())
			})
		})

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
				return e.svc.PlanUngroup(ctx, e.db, keys, nil, allowed)
			}

			It("Should refuse a child folder whose name the parent holds", func(
				ctx SpecContext,
			) {
				p := e.createFolder(ctx, nil)
				f := e.createFolder(ctx, &p)
				name := UniqueChannelName()
				e.createNamedFolder(ctx, name, &f)
				create(ctx, name, p)
				Expect(planUngroup(ctx, nil, f)).Error().To(MatchError(
					"name: a channel named " + name +
						" already exists in the same group",
				))
			})

			It("Should refuse a channel whose name the parent holds", func(
				ctx SpecContext,
			) {
				p := e.createFolder(ctx, nil)
				f := e.createFolder(ctx, &p)
				held := create(ctx, UniqueChannelName(), p)
				create(ctx, held.Name, f)
				Expect(planUngroup(ctx, nil, f)).Error().To(MatchError(
					"name: a channel named " + held.Name +
						" already exists in the same group",
				))
			})

			It("Should refuse a channel and a folder of one name from two folders",
				func(ctx SpecContext) {
					p := e.createFolder(ctx, nil)
					f, g := e.createFolder(ctx, &p), e.createFolder(ctx, &p)
					name := UniqueChannelName()
					create(ctx, name, f)
					e.createNamedFolder(ctx, name, &g)
					Expect(planUngroup(ctx, nil, f, g)).Error().To(MatchError(
						"name: a group named " + name +
							" already exists in the same group",
					))
				},
			)

			It("Should plan a member named like a folder that the ungroup deletes",
				func(ctx SpecContext) {
					p := e.createFolder(ctx, nil)
					f := e.createFolder(ctx, &p)
					create(ctx, f.Name, f)
					MustSucceed(planUngroup(ctx, nil, f))
				},
			)

			It("Should plan an ungrouped folder inside another with a taken name",
				func(ctx SpecContext) {
					p := e.createFolder(ctx, nil)
					f := e.createFolder(ctx, &p)
					name := UniqueChannelName()
					create(ctx, name, p)
					inner := e.createNamedFolder(ctx, name, &f)
					MustSucceed(planUngroup(ctx, nil, f, inner))
				},
			)

			It("Should refuse the apply of a name that is taken after the plan", func(
				ctx SpecContext,
			) {
				p := e.createFolder(ctx, nil)
				f := e.createFolder(ctx, &p)
				held := create(ctx, UniqueChannelName(), p)
				ch := create(ctx, UniqueChannelName(), f)
				plan := MustSucceed(planUngroup(ctx, nil, f))
				e.renameChannel(ctx, held.Key(), ch.Name)
				Expect(ungroup(ctx, plan.Token, f.Key)).Error().To(MatchError(
					"0.name: a channel named " + ch.Name +
						" already exists in the same group",
				))
				Expect(retrieveChannel(ctx, ch.Key()).Group).To(Equal(&f.Key))
			})

			It("Should plan a name whose holder is hidden, and refuse the apply", func(
				ctx SpecContext,
			) {
				p := e.createFolder(ctx, nil)
				f := e.createFolder(ctx, &p)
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
				p := e.createFolder(ctx, nil)
				g := e.createFolder(ctx, &p)
				dead := deleteNamed(ctx, UniqueChannelName(), g)
				create(ctx, dead.Name, p)
				deleteShown(ctx, g)
				plan := MustSucceed(
					e.svc.PlanUngroup(ctx, e.db, []group.Key{g.Key}, nil, nil),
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
				p := e.createFolder(ctx, nil)
				g := e.createFolder(ctx, &p)
				name := UniqueChannelName()
				deleteNamed(ctx, name, p)
				dead := deleteNamed(ctx, name, g)
				plan := MustSucceed(
					e.svc.PlanUngroup(ctx, e.db, []group.Key{g.Key}, nil, nil),
				)
				Expect(plan.Entries).To(Equal([]impact.Entry{
					dropOf(dead, p.Name+"."+g.Name+"."+name),
				}))
			})

			It("Should drop a tombstone whose path a moved channel takes",
				func(ctx SpecContext) {
					p := e.createFolder(ctx, nil)
					g := e.createFolder(ctx, &p)
					dead := deleteNamed(ctx, UniqueChannelName(), g)
					create(ctx, dead.Name, g)
					plan := MustSucceed(
						e.svc.PlanUngroup(ctx, e.db, []group.Key{g.Key}, nil, nil),
					)
					Expect(plan.Entries).To(Equal([]impact.Entry{
						dropOf(dead, p.Name+"."+g.Name+"."+dead.Name),
					}))
				},
			)

			It("Should drop the later folder's tombstone on a shared path",
				func(ctx SpecContext) {
					p := e.createFolder(ctx, nil)
					f := e.createFolder(ctx, &p)
					g := e.createFolder(ctx, &f)
					name := UniqueChannelName()
					inF := deleteNamed(ctx, name, f)
					inG := deleteNamed(ctx, name, g)
					later := dropOf(inG, p.Name+"."+f.Name+"."+g.Name+"."+name)
					if bytes.Compare(g.Key[:], f.Key[:]) < 0 {
						later = dropOf(inF, p.Name+"."+f.Name+"."+name)
					}
					plan := MustSucceed(
						e.svc.PlanUngroup(
							ctx,
							e.db,
							[]group.Key{f.Key, g.Key},
							nil,
							nil,
						),
					)
					Expect(plan.Entries).To(Equal([]impact.Entry{later}))
				},
			)

			It("Should move the members of a stored folder cycle to the top", func(
				ctx SpecContext,
			) {
				// A v0.62 Core moved a folder with no check of its own chain.
				first, second := e.createFolder(ctx, nil), e.createFolder(ctx, nil)
				first.Parent = new(second.ResourceID())
				second.Parent = new(first.ResourceID())
				w := gorp.WrapWriter[group.Key, *group.Group](e.db)
				Expect(w.Set(ctx, &first, &second)).To(Succeed())
				DeferCleanup(func(ctx SpecContext) {
					Expect(w.Delete(ctx, first.Key, second.Key)).To(Succeed())
				})
				done := make(chan error, 1)
				go func() {
					_, err := e.svc.PlanUngroup(
						ctx,
						e.db,
						[]group.Key{first.Key, second.Key},
						nil,
						nil,
					)
					done <- err
				}()
				Eventually(done).WithTimeout(time.Second).Should(Receive(Succeed()))
			})
		})

		Describe("ApplyUngroup", func() {
			It("Should move the members of a folder to its parent and delete it", func(
				ctx SpecContext,
			) {
				p := e.createFolder(ctx, nil)
				g := e.createFolder(ctx, &p)
				ch := create(ctx, UniqueChannelName(), g)
				h := e.createFolder(ctx, &g)
				dead := deleteShown(ctx, g)
				planned := MustSucceed(
					e.svc.PlanUngroup(ctx, e.db, []group.Key{g.Key}, nil, nil),
				)
				Expect(ungroup(ctx, planned.Token, g.Key)).To(Equal(planned))
				Expect(retrieveChannel(ctx, ch.Key()).Group).To(Equal(&p.Key))
				Expect(parentOf(ctx, h)).To(Equal(new(p.ResourceID())))
				Expect(tombstoneKeys(ctx, p)).To(ContainElement(dead.Key()))
				Expect(folderExists(ctx, g)).To(BeFalse())
			})

			It("Should ungroup a folder whose kept name breaks the name rule", func(
				ctx SpecContext,
			) {
				p := e.createFolder(ctx, nil)
				g := group.Group{
					Key:    uuid.New(),
					Name:   "Stand\tA",
					Scope:  resource.TypeChannel,
					Parent: new(p.ResourceID()),
				}
				Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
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
				p := e.createFolder(ctx, nil)
				g := e.createFolder(ctx, &p)
				create(ctx, g.Name, g)
				rec := &Recorder[group.Key, group.Action]{}
				DeferCleanup(e.groups.Actions().OnChange(rec.Record))
				MustSucceed(ungroup(ctx, "", g.Key))
				Expect(folderExists(ctx, g)).To(BeFalse())
				Expect(rec.Snapshot()).ToNot(ContainElement(HaveField("Key", g.Key)))
			})

			It("Should take the channels out of any folder at the top", func(
				ctx SpecContext,
			) {
				g := e.createFolder(ctx, nil)
				ch := create(ctx, UniqueChannelName(), g)
				MustSucceed(ungroup(ctx, "", g.Key))
				Expect(retrieveChannel(ctx, ch.Key()).Group).To(BeNil())
				Expect(folderExists(ctx, g)).To(BeFalse())
			})

			It("Should delete each tombstone that drops", func(ctx SpecContext) {
				p := e.createFolder(ctx, nil)
				g := e.createFolder(ctx, &p)
				dead := deleteNamed(ctx, UniqueChannelName(), g)
				live := create(ctx, dead.Name, p)
				MustSucceed(ungroup(ctx, "", g.Key))
				Expect(tombstoneKeys(ctx, p)).ToNot(ContainElement(dead.Key()))
				Expect(retrieveChannel(ctx, live.Key()).Group).To(Equal(&p.Key))
			})

			It("Should move nested folders' members to the outermost parent", func(
				ctx SpecContext,
			) {
				p := e.createFolder(ctx, nil)
				f := e.createFolder(ctx, &p)
				g := e.createFolder(ctx, &f)
				ch := create(ctx, UniqueChannelName(), g)
				MustSucceed(ungroup(ctx, "", f.Key, g.Key))
				Expect(retrieveChannel(ctx, ch.Key()).Group).To(Equal(&p.Key))
				Expect(folderExists(ctx, f)).To(BeFalse())
				Expect(folderExists(ctx, g)).To(BeFalse())
			})

			It("Should ungroup a folder that holds a folder of its own name", func(
				ctx SpecContext,
			) {
				p := e.createFolder(ctx, nil)
				f := e.createFolder(ctx, &p)
				namesake := e.createNamedFolder(ctx, f.Name, &f)
				MustSucceed(ungroup(ctx, "", f.Key))
				Expect(parentOf(ctx, namesake)).To(Equal(new(p.ResourceID())))
			})

			It("Should rename a folder aside past a member named like the first name",
				func(ctx SpecContext) {
					p := e.createFolder(ctx, nil)
					f := e.createFolder(ctx, &p)
					namesake := e.createNamedFolder(ctx, f.Name, &f)
					aside := e.createNamedFolder(
						ctx,
						f.Key.String()+" (ungrouping)",
						&f,
					)
					MustSucceed(ungroup(ctx, "", f.Key))
					for _, moved := range []group.Group{namesake, aside} {
						Expect(parentOf(ctx, moved)).To(Equal(new(p.ResourceID())))
					}
				},
			)

			DescribeTable(
				"Should move a member named like the aside name of another folder "+
					"that the ungroup names",
				func(ctx SpecContext, nested bool) {
					p := e.createFolder(ctx, nil)
					f := e.createFolder(ctx, &p)
					parent := p
					if nested {
						parent = f
					}
					other := e.createFolder(ctx, &parent)
					member := e.createNamedFolder(
						ctx,
						f.Key.String()+" (ungrouping)",
						&other,
					)
					MustSucceed(ungroup(ctx, "", f.Key, other.Key))
					Expect(parentOf(ctx, member)).To(Equal(new(p.ResourceID())))
					Expect(folderExists(ctx, f)).To(BeFalse())
				},
				Entry("in a sibling folder", false),
				Entry("in a folder inside it", true),
			)

			It("Should leave a folder as it was when a move fails", func(
				ctx SpecContext,
			) {
				p := e.createFolder(ctx, nil)
				f := e.createFolder(ctx, &p)
				name := UniqueChannelName()
				child := e.createNamedFolder(ctx, name, &f)
				e.createNamedFolder(ctx, name, &p)
				ch := create(ctx, UniqueChannelName(), f)
				Expect(ungroup(ctx, "", f.Key)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"named "+name+" already exists in the same group",
					)),
				))
				Expect(retrieveGroup(ctx, f.Key).Name).To(Equal(f.Name))
				Expect(parentOf(ctx, child)).To(Equal(new(f.ResourceID())))
				Expect(retrieveChannel(ctx, ch.Key()).Group).To(Equal(&f.Key))
			})

			It("Should fail with the new plan when the token names another one", func(
				ctx SpecContext,
			) {
				p := e.createFolder(ctx, nil)
				g := e.createFolder(ctx, &p)
				planned := MustSucceed(
					e.svc.PlanUngroup(ctx, e.db, []group.Key{g.Key}, nil, nil),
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

			It("Should return only the records when the token is empty", func(
				ctx SpecContext,
			) {
				p := e.createFolder(ctx, nil)
				g := e.createFolder(ctx, &p)
				dead := deleteNamed(ctx, UniqueChannelName(), g)
				create(ctx, dead.Name, p)
				Expect(ungroup(ctx, "", g.Key)).To(
					Equal(impact.Plan{Records: []resource.ID{g.ResourceID()}}),
				)
			})
		})
	})
})
