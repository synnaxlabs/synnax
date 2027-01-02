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
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel/tree"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// panel holds channels through a link that a heal moves.
type panel struct {
	Key      string
	Channels []channel.Key
}

func (p panel) GorpKey() string { return p.Key }

// binding holds a channel through a link that a heal leaves.
type binding struct {
	Key     string
	Channel channel.Key
}

func (b binding) GorpKey() string { return b.Key }

func channelReference[E gorp.Entry[string]](
	channels func(E) []*channel.Key,
) *gorp.KeyReference[string, E, channel.Key] {
	return gorp.NewKeyReference(gorp.KeyReferenceConfig[string, E, channel.Key]{
		Name:     "channel",
		Table:    "channel",
		OnDelete: gorp.Weak,
		Kind:     gorp.Use,
		Targets: func(e E) []channel.Key {
			held := channels(e)
			keys := make([]channel.Key, len(held))
			for i, k := range held {
				keys[i] = *k
			}
			return keys
		},
		Retarget: func(
			_ context.Context,
			_ gorp.Tx,
			e E,
			to map[channel.Key]channel.Key,
		) error {
			for _, k := range channels(e) {
				if t, ok := to[*k]; ok {
					*k = t
				}
			}
			return nil
		},
	})
}

var _ = Describe("Move", func() {
	var (
		e        env
		panels   *gorp.Table[string, *panel]
		bindings *gorp.Table[string, *binding]
	)
	BeforeEach(func(ctx SpecContext) {
		e = openEnv(ctx, channel.ServiceConfig{
			Retargets: func(id gorp.ReferenceID) bool { return id.Table == "panel" },
		})
		panels = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *panel]{
			DB:   e.db,
			Name: "panel",
			References: []gorp.Reference[string, *panel]{
				channelReference(func(p *panel) []*channel.Key {
					keys := make([]*channel.Key, len(p.Channels))
					for i := range p.Channels {
						keys[i] = &p.Channels[i]
					}
					return keys
				}),
			},
		}))
		bindings = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *binding]{
			DB:   e.db,
			Name: "binding",
			References: []gorp.Reference[string, *binding]{
				channelReference(func(b *binding) []*channel.Key {
					return []*channel.Key{&b.Channel}
				}),
			},
		}))
		Expect(e.channels.Heal(ctx)).To(Succeed())
	})

	show := func(ctx SpecContext, keys ...channel.Key) string {
		GinkgoHelper()
		key := UniqueChannelName()
		Expect(panels.NewCreate().
			Entry(&panel{Key: key, Channels: keys}).
			Exec(ctx, e.db)).To(Succeed())
		return key
	}
	shown := func(ctx SpecContext, key string) []channel.Key {
		GinkgoHelper()
		var p panel
		Expect(gorp.BindValue(panels.NewRetrieve().
			Where(gorp.MatchKeys[string, *panel](key)), &p).
			Exec(ctx, e.db)).To(Succeed())
		return p.Channels
	}
	bind := func(ctx SpecContext, k channel.Key) string {
		GinkgoHelper()
		key := UniqueChannelName()
		Expect(bindings.NewCreate().
			Entry(&binding{Key: key, Channel: k}).
			Exec(ctx, e.db)).To(Succeed())
		return key
	}
	del := func(ctx SpecContext, k channel.Key) {
		GinkgoHelper()
		Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
			return e.channels.NewWriter(tx).Delete(ctx, k, false)
		})).To(Succeed())
	}
	tombstoneExists := func(ctx SpecContext, k channel.Key) bool {
		GinkgoHelper()
		return MustSucceed(gorp.NewRetrieve[channel.Key, *channel.Tombstone]().
			Where(gorp.MatchKeys[channel.Key, *channel.Tombstone](k)).
			Exists(ctx, e.db))
	}
	groupOf := func(ctx SpecContext, k channel.Key) *group.Key {
		GinkgoHelper()
		var ch channel.Channel
		Expect(e.channels.NewRetrieve().
			Where(channel.MatchKeys(k)).
			Entry(&ch).
			Exec(ctx, e.db)).To(Succeed())
		return ch.Group
	}
	panelID := func(key string) resource.ID {
		return resource.ID{Type: "panel", Key: key}
	}
	retargetOf := func(key string, effect impact.Effect) impact.Entry {
		return impact.Entry{
			Record:  panelID(key),
			Effect:  effect,
			Choices: []impact.Effect{impact.EffectRetarget, impact.EffectKeep},
			Default: new(impact.EffectRetarget),
		}
	}
	deleteOf := func(ch channel.Channel, path string) impact.Entry {
		return impact.Entry{
			Record: channel.ResourceID(ch.Key()),
			Effect: impact.EffectDelete,
			Path:   new(path),
		}
	}
	moveTo := func(keys []channel.Key, to *group.Group) tree.Edit {
		if to == nil {
			return e.svc.Move(keys, nil)
		}
		return e.svc.Move(keys, &to.Key)
	}
	plan := func(
		ctx SpecContext,
		keys []channel.Key,
		to *group.Group,
		opts impact.PlanOptions,
	) impact.Plan {
		GinkgoHelper()
		return MustSucceed(e.plan(ctx, moveTo(keys, to), opts))
	}
	move := func(
		ctx SpecContext,
		keys []channel.Key,
		to *group.Group,
		opts impact.ApplyOptions,
	) (impact.Plan, error) {
		return e.apply(ctx, moveTo(keys, to), opts)
	}
	// deletedAt creates a channel in g that a panel shows and a binding holds, and
	// deletes it, so a tombstone keeps its path. It returns the channel and the keys of
	// the panel and the binding.
	deletedAt := func(
		ctx SpecContext,
		g *group.Group,
	) (channel.Channel, string, string) {
		GinkgoHelper()
		dead := e.createChannel(ctx, UniqueChannelName(), g)
		p, b := show(ctx, dead.Key()), bind(ctx, dead.Key())
		del(ctx, dead.Key())
		return dead, p, b
	}

	// allowing returns an Allowed that accepts each record that keep accepts.
	allowing := func(keep func(resource.ID) bool) func(resource.ID) (bool, error) {
		return func(id resource.ID) (bool, error) { return keep(id), nil }
	}
	// panelsOnly is an Allowed that hides each record that is not a panel.
	panelsOnly := allowing(func(id resource.ID) bool { return id.Type == "panel" })
	// everyRecord is an Allowed that accepts each record.
	everyRecord := allowing(func(resource.ID) bool { return true })

	Describe("Plan of Move", func() {
		It("Should not count a kept holder that the caller cannot retrieve", func(
			ctx SpecContext,
		) {
			g := e.createFolder(ctx, nil)
			dead, _, _ := deletedAt(ctx, &g)
			live := e.createChannel(ctx, dead.Handle, nil)
			planned := plan(
				ctx,
				[]channel.Key{live.Key()},
				&g,
				impact.PlanOptions{Allowed: panelsOnly},
			)
			Expect(planned.Kept).To(BeZero())
			applied := MustSucceed(move(
				ctx,
				[]channel.Key{live.Key()},
				&g,
				impact.ApplyOptions{Token: planned.Token, Allowed: panelsOnly},
			))
			Expect(applied.Kept).To(BeZero())
		})

		It("Should count a kept holder that the caller can retrieve", func(
			ctx SpecContext,
		) {
			g := e.createFolder(ctx, nil)
			dead, _, _ := deletedAt(ctx, &g)
			live := e.createChannel(ctx, dead.Handle, nil)
			planned := plan(
				ctx,
				[]channel.Key{live.Key()},
				&g,
				impact.PlanOptions{Allowed: everyRecord},
			)
			Expect(planned.Kept).To(BeEquivalentTo(1))
		})

		It("Should fail with the error of Allowed", func(ctx SpecContext) {
			g := e.createFolder(ctx, nil)
			dead, _, _ := deletedAt(ctx, &g)
			live := e.createChannel(ctx, dead.Handle, nil)
			failed := errors.New("cannot check")
			Expect(
				e.plan(
					ctx,
					e.svc.Move([]channel.Key{live.Key()}, &g.Key),
					impact.PlanOptions{
						Allowed: func(resource.ID) (bool, error) { return false, failed },
					},
				),
			).Error().
				To(MatchError(failed))
		})

		It("Should list each holder that a heal moves and the healed tombstone", func(
			ctx SpecContext,
		) {
			g := e.createFolder(ctx, nil)
			dead, p, _ := deletedAt(ctx, &g)
			live := e.createChannel(ctx, dead.Handle, nil)
			planned := plan(ctx, []channel.Key{live.Key()}, &g, impact.PlanOptions{})
			Expect(planned.Entries).To(Equal([]impact.Entry{
				deleteOf(dead, g.Name+"."+dead.Handle),
				retargetOf(p, impact.EffectRetarget),
			}))
			Expect(planned.Kept).To(BeEquivalentTo(1))
			Expect(planned.Records).To(Equal([]resource.ID{
				channel.ResourceID(live.Key()),
				g.ResourceID(),
			}))
			Expect(planned.Token).ToNot(BeEmpty())
		})

		It("Should list one entry for a record that holds two healed tombstones", func(
			ctx SpecContext,
		) {
			g := e.createFolder(ctx, nil)
			a := e.createChannel(ctx, UniqueChannelName(), &g)
			b := e.createChannel(ctx, UniqueChannelName(), &g)
			p := show(ctx, a.Key(), b.Key())
			del(ctx, a.Key())
			del(ctx, b.Key())
			liveA := e.createChannel(ctx, a.Handle, nil)
			liveB := e.createChannel(ctx, b.Handle, nil)
			planned := plan(
				ctx,
				[]channel.Key{liveA.Key(), liveB.Key()},
				&g,
				impact.PlanOptions{},
			)
			Expect(planned.Entries).To(Equal([]impact.Entry{
				deleteOf(a, g.Name+"."+a.Handle),
				deleteOf(b, g.Name+"."+b.Handle),
				retargetOf(p, impact.EffectRetarget),
			}))
			Expect(planned.Kept).To(BeZero())
		})

		It("Should give a picked keep to its entry and a token of its own", func(
			ctx SpecContext,
		) {
			g := e.createFolder(ctx, nil)
			dead, p, _ := deletedAt(ctx, &g)
			live := e.createChannel(ctx, dead.Handle, nil)
			keys := []channel.Key{live.Key()}
			byDefault := plan(ctx, keys, &g, impact.PlanOptions{})
			kept := plan(ctx, keys, &g, impact.PlanOptions{
				Picks: map[resource.ID]impact.Effect{panelID(p): impact.EffectKeep},
			})
			Expect(kept.Entries).To(ContainElement(retargetOf(p, impact.EffectKeep)))
			Expect(kept.Token).ToNot(Equal(byDefault.Token))
		})

		DescribeTable(
			"Should refuse a pick that an entry does not offer",
			func(ctx SpecContext, pick impact.Effect, message string) {
				g := e.createFolder(ctx, nil)
				dead, p, _ := deletedAt(ctx, &g)
				live := e.createChannel(ctx, dead.Handle, nil)
				Expect(
					e.plan(
						ctx,
						e.svc.Move([]channel.Key{live.Key()}, &g.Key),
						impact.PlanOptions{
							Picks: map[resource.ID]impact.Effect{panelID(p): pick},
						},
					),
				).Error().
					To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(message)),
					))
			},
			Entry(
				"a choice of another kind",
				impact.EffectDelete,
				"cannot take delete",
			),
			Entry(
				"no choice at all",
				impact.EffectRestrict,
				"\"restrict\" is not a choice",
			),
		)

		It("Should refuse a pick of the healed tombstone, which offers no choice", func(
			ctx SpecContext,
		) {
			g := e.createFolder(ctx, nil)
			dead, _, _ := deletedAt(ctx, &g)
			live := e.createChannel(ctx, dead.Handle, nil)
			tombstone := channel.ResourceID(dead.Key())
			Expect(
				e.plan(
					ctx,
					e.svc.Move([]channel.Key{live.Key()}, &g.Key),
					impact.PlanOptions{
						Picks: map[resource.ID]impact.Effect{
							tombstone: impact.EffectKeep,
						},
					},
				),
			).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"entry "+tombstone.String()+" cannot take keep",
					)),
				))
		})

		It("Should list no entries for a move onto a free path", func(
			ctx SpecContext,
		) {
			g := e.createFolder(ctx, nil)
			live := e.createChannel(ctx, UniqueChannelName(), nil)
			planned := plan(ctx, []channel.Key{live.Key()}, &g, impact.PlanOptions{})
			Expect(planned.Entries).To(BeEmpty())
			Expect(planned.Kept).To(BeZero())
		})

		It("Should list the heal of a move out of any folder", func(ctx SpecContext) {
			dead, p, _ := deletedAt(ctx, nil)
			live := e.createChannel(ctx, dead.Handle, new(e.createFolder(ctx, nil)))
			planned := plan(ctx, []channel.Key{live.Key()}, nil, impact.PlanOptions{})
			Expect(planned.Entries).To(Equal([]impact.Entry{
				deleteOf(dead, dead.Handle),
				retargetOf(p, impact.EffectRetarget),
			}))
			Expect(planned.Records).To(Equal([]resource.ID{
				channel.ResourceID(live.Key()),
			}))
		})
	})

	Describe("Apply of Move", func() {
		It("Should move the channels and heal as the plan lists", func(
			ctx SpecContext,
		) {
			g := e.createFolder(ctx, nil)
			dead, p, b := deletedAt(ctx, &g)
			live := e.createChannel(ctx, dead.Handle, nil)
			keys := []channel.Key{live.Key()}
			planned := plan(ctx, keys, &g, impact.PlanOptions{})
			applied := MustSucceed(move(ctx, keys, &g, impact.ApplyOptions{
				Token: planned.Token,
			}))
			Expect(applied).To(Equal(planned))
			Expect(groupOf(ctx, live.Key())).To(Equal(&g.Key))
			Expect(shown(ctx, p)).To(Equal([]channel.Key{live.Key()}))
			var held binding
			Expect(gorp.BindValue(bindings.NewRetrieve().
				Where(gorp.MatchKeys[string, *binding](b)), &held).
				Exec(ctx, e.db)).To(Succeed())
			Expect(held.Channel).To(Equal(dead.Key()))
			Expect(tombstoneExists(ctx, dead.Key())).To(BeFalse())
		})

		It("Should leave a holder that the caller picks to keep", func(
			ctx SpecContext,
		) {
			g := e.createFolder(ctx, nil)
			dead, p, _ := deletedAt(ctx, &g)
			other := e.createChannel(ctx, UniqueChannelName(), &g)
			q := show(ctx, other.Key())
			del(ctx, other.Key())
			live := e.createChannel(ctx, dead.Handle, nil)
			liveOther := e.createChannel(ctx, other.Handle, nil)
			keys := []channel.Key{live.Key(), liveOther.Key()}
			picks := map[resource.ID]impact.Effect{panelID(p): impact.EffectKeep}
			planned := plan(ctx, keys, &g, impact.PlanOptions{Picks: picks})
			MustSucceed(move(ctx, keys, &g, impact.ApplyOptions{
				Token: planned.Token,
				Picks: picks,
			}))
			Expect(shown(ctx, p)).To(Equal([]channel.Key{dead.Key()}))
			Expect(shown(ctx, q)).To(Equal([]channel.Key{liveOther.Key()}))
			Expect(tombstoneExists(ctx, dead.Key())).To(BeFalse())
			Expect(tombstoneExists(ctx, other.Key())).To(BeFalse())
		})

		It("Should fail with the new plan when the token names another one", func(
			ctx SpecContext,
		) {
			g := e.createFolder(ctx, nil)
			dead, _, _ := deletedAt(ctx, &g)
			live := e.createChannel(ctx, dead.Handle, nil)
			keys := []channel.Key{live.Key()}
			planned := plan(ctx, keys, &g, impact.PlanOptions{})
			later := show(ctx, dead.Key())
			_, err := move(ctx, keys, &g, impact.ApplyOptions{Token: planned.Token})
			changed := MustBeOK(errors.AsType[impact.PlanChangedError](err))
			Expect(changed.Plan.Entries).To(ContainElement(
				retargetOf(later, impact.EffectRetarget),
			))
			Expect(changed.Plan.Token).ToNot(Equal(planned.Token))
			Expect(groupOf(ctx, live.Key())).To(BeNil())
			Expect(tombstoneExists(ctx, dead.Key())).To(BeTrue())
		})

		It("Should keep the token when no path changes before the apply", func(
			ctx SpecContext,
		) {
			to := e.createFolder(ctx, nil)
			ch := e.createChannel(ctx, UniqueChannelName(), nil)
			keys := []channel.Key{ch.Key()}
			planned := plan(ctx, keys, &to, impact.PlanOptions{})
			Expect(plan(ctx, keys, &to, impact.PlanOptions{}).Token).
				To(Equal(planned.Token))
			MustSucceed(move(ctx, keys, &to, impact.ApplyOptions{Token: planned.Token}))
			Expect(groupOf(ctx, ch.Key())).To(Equal(&to.Key))
		})

		It("Should return only the records when the token is empty", func(
			ctx SpecContext,
		) {
			g := e.createFolder(ctx, nil)
			dead, p, _ := deletedAt(ctx, &g)
			live := e.createChannel(ctx, dead.Handle, nil)
			applied := MustSucceed(move(
				ctx,
				[]channel.Key{live.Key()},
				&g,
				impact.ApplyOptions{},
			))
			Expect(applied).To(Equal(impact.Plan{Records: []resource.ID{
				channel.ResourceID(live.Key()),
				g.ResourceID(),
			}}))
			Expect(shown(ctx, p)).To(Equal([]channel.Key{live.Key()}))
		})

		It("Should return the entries that it applied for picks with no token", func(
			ctx SpecContext,
		) {
			g := e.createFolder(ctx, nil)
			dead, p, _ := deletedAt(ctx, &g)
			live := e.createChannel(ctx, dead.Handle, nil)
			keys := []channel.Key{live.Key()}
			picks := map[resource.ID]impact.Effect{panelID(p): impact.EffectKeep}
			planned := plan(ctx, keys, &g, impact.PlanOptions{Picks: picks})
			planned.Token = ""
			applied := MustSucceed(move(
				ctx,
				keys,
				&g,
				impact.ApplyOptions{Picks: picks},
			))
			Expect(applied).To(Equal(planned))
			Expect(applied.Entries).To(ContainElement(retargetOf(p, impact.EffectKeep)))
			Expect(shown(ctx, p)).To(Equal([]channel.Key{dead.Key()}))
		})

		It("Should refuse a folder that does not exist", func(ctx SpecContext) {
			live := e.createChannel(ctx, UniqueChannelName(), nil)
			missing := group.Group{Key: uuid.New()}
			Expect(move(
				ctx,
				[]channel.Key{live.Key()},
				&missing,
				impact.ApplyOptions{},
			)).Error().To(MatchError(query.ErrNotFound))
			Expect(groupOf(ctx, live.Key())).To(BeNil())
		})
	})

	Describe("Plan of Rename", func() {
		It("Should not count a kept holder that the caller cannot retrieve", func(
			ctx SpecContext,
		) {
			g := e.createFolder(ctx, nil)
			dead, _, _ := deletedAt(ctx, &g)
			live := e.createChannel(ctx, UniqueChannelName(), &g)
			planned := MustSucceed(
				e.plan(
					ctx,
					e.svc.ChangeHandle(live.Key(), dead.Handle),
					impact.PlanOptions{Allowed: panelsOnly},
				),
			)
			Expect(planned.Kept).To(BeZero())
			applied := MustSucceed(e.apply(
				ctx,
				e.svc.ChangeHandle(live.Key(), dead.Handle),
				impact.ApplyOptions{Token: planned.Token, Allowed: panelsOnly},
			))
			Expect(applied.Kept).To(BeZero())
		})

		It("Should list each holder that a heal moves and the healed tombstone", func(
			ctx SpecContext,
		) {
			g := e.createFolder(ctx, nil)
			dead, p, _ := deletedAt(ctx, &g)
			live := e.createChannel(ctx, UniqueChannelName(), &g)
			planned := MustSucceed(
				e.plan(
					ctx,
					e.svc.ChangeHandle(live.Key(), dead.Handle),
					impact.PlanOptions{},
				),
			)
			Expect(planned.Entries).To(Equal([]impact.Entry{
				deleteOf(dead, g.Name+"."+dead.Handle),
				retargetOf(p, impact.EffectRetarget),
			}))
			Expect(planned.Kept).To(BeEquivalentTo(1))
			Expect(planned.Records).To(Equal([]resource.ID{
				channel.ResourceID(live.Key()),
			}))
			Expect(planned.Token).ToNot(BeEmpty())
		})

		It("Should list no entries for a rename onto a free path", func(
			ctx SpecContext,
		) {
			live := e.createChannel(ctx, UniqueChannelName(), nil)
			planned := MustSucceed(
				e.plan(
					ctx,
					e.svc.ChangeHandle(live.Key(), UniqueChannelName()),
					impact.PlanOptions{},
				),
			)
			Expect(planned.Entries).To(BeEmpty())
			Expect(planned.Kept).To(BeZero())
		})

		It("Should give each name a token of its own", func(ctx SpecContext) {
			live := e.createChannel(ctx, UniqueChannelName(), nil)
			tokenOf := func(name string) string {
				GinkgoHelper()
				return MustSucceed(
					e.plan(
						ctx,
						e.svc.ChangeHandle(live.Key(), name),
						impact.PlanOptions{},
					),
				).Token
			}
			first, second := UniqueChannelName(), UniqueChannelName()
			Expect(tokenOf(first)).ToNot(Equal(tokenOf(second)))
		})

		It("Should refuse a pick that an entry does not offer", func(ctx SpecContext) {
			g := e.createFolder(ctx, nil)
			dead, p, _ := deletedAt(ctx, &g)
			live := e.createChannel(ctx, UniqueChannelName(), &g)
			Expect(
				e.plan(
					ctx,
					e.svc.ChangeHandle(live.Key(), dead.Handle),
					impact.PlanOptions{
						Picks: map[resource.ID]impact.Effect{
							panelID(p): impact.EffectDelete,
						},
					},
				),
			).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("cannot take delete")),
				))
		})
	})

	Describe("Apply of Rename", func() {
		rename := func(
			ctx SpecContext,
			k channel.Key,
			name string,
			opts impact.ApplyOptions,
		) (impact.Plan, error) {
			return e.apply(ctx, e.svc.ChangeHandle(k, name), opts)
		}
		nameOf := func(ctx SpecContext, k channel.Key) string {
			GinkgoHelper()
			var ch channel.Channel
			Expect(e.channels.NewRetrieve().
				Where(channel.MatchKeys(k)).
				Entry(&ch).
				Exec(ctx, e.db)).To(Succeed())
			return ch.Handle
		}

		It("Should rename the channel and heal as the plan lists", func(
			ctx SpecContext,
		) {
			g := e.createFolder(ctx, nil)
			dead, p, _ := deletedAt(ctx, &g)
			live := e.createChannel(ctx, UniqueChannelName(), &g)
			planned := MustSucceed(
				e.plan(
					ctx,
					e.svc.ChangeHandle(live.Key(), dead.Handle),
					impact.PlanOptions{},
				),
			)
			applied := MustSucceed(
				rename(ctx, live.Key(), dead.Handle, impact.ApplyOptions{
					Token: planned.Token,
				}),
			)
			Expect(applied).To(Equal(planned))
			Expect(nameOf(ctx, live.Key())).To(Equal(dead.Handle))
			Expect(shown(ctx, p)).To(Equal([]channel.Key{live.Key()}))
			Expect(tombstoneExists(ctx, dead.Key())).To(BeFalse())
		})

		It("Should leave a holder that the caller picks to keep", func(
			ctx SpecContext,
		) {
			g := e.createFolder(ctx, nil)
			dead, p, _ := deletedAt(ctx, &g)
			live := e.createChannel(ctx, UniqueChannelName(), &g)
			picks := map[resource.ID]impact.Effect{panelID(p): impact.EffectKeep}
			planned := MustSucceed(
				e.plan(
					ctx,
					e.svc.ChangeHandle(live.Key(), dead.Handle),
					impact.PlanOptions{Picks: picks},
				),
			)
			MustSucceed(rename(ctx, live.Key(), dead.Handle, impact.ApplyOptions{
				Token: planned.Token,
				Picks: picks,
			}))
			Expect(shown(ctx, p)).To(Equal([]channel.Key{dead.Key()}))
			Expect(tombstoneExists(ctx, dead.Key())).To(BeFalse())
		})

		It("Should return only the records when the token is empty", func(
			ctx SpecContext,
		) {
			g := e.createFolder(ctx, nil)
			dead, p, _ := deletedAt(ctx, &g)
			live := e.createChannel(ctx, UniqueChannelName(), &g)
			applied := MustSucceed(
				rename(ctx, live.Key(), dead.Handle, impact.ApplyOptions{}),
			)
			Expect(applied).To(Equal(impact.Plan{Records: []resource.ID{
				channel.ResourceID(live.Key()),
			}}))
			Expect(shown(ctx, p)).To(Equal([]channel.Key{live.Key()}))
		})

		It("Should return the entries that it applied for picks with no token", func(
			ctx SpecContext,
		) {
			g := e.createFolder(ctx, nil)
			dead, p, _ := deletedAt(ctx, &g)
			live := e.createChannel(ctx, UniqueChannelName(), &g)
			picks := map[resource.ID]impact.Effect{panelID(p): impact.EffectKeep}
			planned := MustSucceed(
				e.plan(
					ctx,
					e.svc.ChangeHandle(live.Key(), dead.Handle),
					impact.PlanOptions{Picks: picks},
				),
			)
			planned.Token = ""
			applied := MustSucceed(rename(
				ctx,
				live.Key(),
				dead.Handle,
				impact.ApplyOptions{Picks: picks},
			))
			Expect(applied).To(Equal(planned))
			Expect(applied.Entries).To(ContainElement(retargetOf(p, impact.EffectKeep)))
			Expect(shown(ctx, p)).To(Equal([]channel.Key{dead.Key()}))
		})

		Describe("Edits", func() {
			var (
				folder group.Group
				live   channel.Channel
			)
			edits := []channel.Action{
				channel.NewSetAction(channel.SetPayload{
					Path:  []string{"name"},
					Value: "Inlet pressure",
				}),
				channel.NewSetAction(channel.SetPayload{
					Path:  []string{"data_type"},
					Value: telem.Float64T,
				}),
			}
			renameAndEdit := func(
				ctx SpecContext,
				name string,
				acts ...channel.Action,
			) error {
				_, err := e.apply(
					ctx,
					e.svc.ChangeHandle(live.Key(), name, acts...),
					impact.ApplyOptions{},
				)
				return err
			}
			read := func(ctx SpecContext) channel.Channel {
				GinkgoHelper()
				var ch channel.Channel
				Expect(e.channels.NewRetrieve().
					Where(channel.MatchKeys(live.Key())).
					Entry(&ch).
					Exec(ctx, e.db)).To(Succeed())
				return ch
			}
			BeforeEach(func(ctx SpecContext) {
				folder = e.createFolder(ctx, nil)
				live = e.createChannel(ctx, UniqueChannelName(), &folder)
				live = read(ctx)
				Expect(live.DataType).ToNot(Equal(telem.Float64T))
			})

			It("Should apply the edits with the rename", func(ctx SpecContext) {
				name := UniqueChannelName()
				Expect(renameAndEdit(ctx, name, edits...)).To(Succeed())
				want := live
				want.Handle = name
				want.Name = "Inlet pressure"
				want.DataType = telem.Float64T
				Expect(read(ctx)).To(Equal(want))
			})

			It("Should keep every value when the data type is refused", func(
				ctx SpecContext,
			) {
				Expect(renameAndEdit(
					ctx,
					UniqueChannelName(),
					edits[0],
					channel.NewSetAction(channel.SetPayload{
						Path:  []string{"data_type"},
						Value: telem.DataType("nope"),
					}),
				)).To(MatchError(ContainSubstring("unknown data type")))
				Expect(read(ctx)).To(Equal(live))
			})

			It("Should keep every value when the name is refused", func(
				ctx SpecContext,
			) {
				taken := e.createChannel(ctx, UniqueChannelName(), &folder)
				Expect(renameAndEdit(ctx, taken.Handle, edits...)).
					To(MatchError(validate.ErrValidation))
				Expect(read(ctx)).To(Equal(live))
			})
		})

		It("Should refuse a new handle for a built-in channel", func(ctx SpecContext) {
			builtin := channel.Channel{
				Handle:   UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
				return e.channels.NewWriter(tx).Declare(ctx, &builtin)
			})).To(Succeed())
			Expect(rename(
				ctx,
				builtin.Key(),
				UniqueChannelName(),
				impact.ApplyOptions{},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(
					ContainSubstring("cannot change the handle of built-in channel"),
				),
			))
			Expect(nameOf(ctx, builtin.Key())).To(Equal(builtin.Handle))
		})

		It("Should refuse a name that another channel holds", func(ctx SpecContext) {
			other := e.createChannel(ctx, UniqueChannelName(), nil)
			live := e.createChannel(ctx, UniqueChannelName(), nil)
			Expect(rename(
				ctx,
				live.Key(),
				other.Handle,
				impact.ApplyOptions{},
			)).Error().To(MatchError(validate.ErrValidation))
			Expect(nameOf(ctx, live.Key())).To(Equal(live.Handle))
		})

		Describe("The plan of a refused name", func() {
			planRename := func(
				ctx SpecContext,
				key channel.Key,
				name string,
			) (impact.Plan, error) {
				return e.plan(ctx, e.svc.ChangeHandle(key, name), impact.PlanOptions{})
			}

			It("Should refuse a name that another channel holds", func(
				ctx SpecContext,
			) {
				other := e.createChannel(ctx, UniqueChannelName(), nil)
				live := e.createChannel(ctx, UniqueChannelName(), nil)
				Expect(planRename(ctx, live.Key(), other.Handle)).Error().To(
					MatchError(
						"0.handle: a channel with the handle " + other.Handle + " already exists",
					),
				)
			})

			It("Should refuse a name that a folder beside the channel holds", func(
				ctx SpecContext,
			) {
				parent := e.createFolder(ctx, nil)
				holder := e.createFolder(ctx, &parent)
				live := e.createChannel(ctx, UniqueChannelName(), &parent)
				Expect(planRename(ctx, live.Key(), holder.Name)).Error().To(
					MatchError(
						"0.handle: a group with the handle " + holder.Name +
							" already exists in the same group",
					),
				)
			})

			It("Should refuse an empty name", func(ctx SpecContext) {
				live := e.createChannel(ctx, UniqueChannelName(), nil)
				Expect(planRename(ctx, live.Key(), "")).Error().
					To(MatchError(validate.ErrValidation))
			})

			It("Should plan the name that the channel holds", func(ctx SpecContext) {
				live := e.createChannel(ctx, UniqueChannelName(), nil)
				MustSucceed(planRename(ctx, live.Key(), live.Handle))
			})

			It("Should plan a name that a channel in another folder holds", func(
				ctx SpecContext,
			) {
				g := e.createFolder(ctx, nil)
				other := e.createChannel(ctx, UniqueChannelName(), &g)
				live := e.createChannel(ctx, UniqueChannelName(), nil)
				MustSucceed(planRename(ctx, live.Key(), other.Handle))
			})
		})
	})

	Describe("Dispatch", func() {
		dispatch := func(ctx SpecContext, key channel.Key, acts ...channel.Action) {
			GinkgoHelper()
			Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := e.svc.Dispatch(ctx, tx, "", key, nil, acts...)
				return err
			})).To(Succeed())
		}
		setGroup := func(g group.Group) channel.Action {
			return channel.NewSetAction(channel.SetPayload{
				Path:  []string{"group"},
				Value: &g.Key,
			})
		}

		It("Should heal the tombstone that a dispatched move lands on", func(
			ctx SpecContext,
		) {
			g := e.createFolder(ctx, nil)
			dead, p, _ := deletedAt(ctx, &g)
			live := e.createChannel(ctx, dead.Handle, nil)
			dispatch(ctx, live.Key(), setGroup(g))
			Expect(groupOf(ctx, live.Key())).To(Equal(&g.Key))
			Expect(shown(ctx, p)).To(Equal([]channel.Key{live.Key()}))
			Expect(tombstoneExists(ctx, dead.Key())).To(BeFalse())
		})

		It("Should heal the tombstone that a dispatched rename lands on", func(
			ctx SpecContext,
		) {
			g := e.createFolder(ctx, nil)
			dead, p, _ := deletedAt(ctx, &g)
			live := e.createChannel(ctx, UniqueChannelName(), &g)
			dispatch(
				ctx,
				live.Key(),
				channel.NewSetAction(
					channel.SetPayload{Path: []string{"handle"}, Value: dead.Handle},
				),
			)
			Expect(shown(ctx, p)).To(Equal([]channel.Key{live.Key()}))
			Expect(tombstoneExists(ctx, dead.Key())).To(BeFalse())
		})

		It("Should leave a waiting tombstone when the path does not change", func(
			ctx SpecContext,
		) {
			g := e.createFolder(ctx, nil)
			dead, p, _ := deletedAt(ctx, &g)
			live := e.createChannel(ctx, UniqueChannelName(), &g)
			e.renameChannel(ctx, live.Key(), dead.Handle)
			dispatch(ctx, live.Key(), setGroup(g))
			Expect(shown(ctx, p)).To(Equal([]channel.Key{dead.Key()}))
			Expect(tombstoneExists(ctx, dead.Key())).To(BeTrue())
		})
	})

	Describe("Place", func() {
		place := func(
			ctx SpecContext,
			places map[channel.Key]tree.Placement,
		) map[channel.Key]error {
			GinkgoHelper()
			tx := e.db.OpenTx()
			defer func() { Expect(tx.Close()).To(Succeed()) }()
			refused := MustSucceed(e.svc.Place(ctx, tx, places))
			if len(refused) == 0 {
				Expect(tx.Commit(ctx)).To(Succeed())
			}
			return refused
		}
		handleOf := func(ctx SpecContext, k channel.Key) string {
			GinkgoHelper()
			var ch channel.Channel
			Expect(e.channels.NewRetrieve().
				Where(channel.MatchKeys(k)).
				Entry(&ch).
				Exec(ctx, e.db)).To(Succeed())
			return ch.Handle
		}

		It("Should give each channel its folder and its handle", func(ctx SpecContext) {
			from, to := e.createFolder(ctx, nil), e.createFolder(ctx, nil)
			moved := e.createChannel(ctx, UniqueChannelName(), &from)
			top := e.createChannel(ctx, UniqueChannelName(), &from)
			handles := []string{UniqueChannelName(), UniqueChannelName()}
			Expect(place(ctx, map[channel.Key]tree.Placement{
				moved.Key(): {Group: &to.Key, Handle: handles[0]},
				top.Key():   {Handle: handles[1]},
			})).To(BeEmpty())
			Expect(groupOf(ctx, moved.Key())).To(Equal(&to.Key))
			Expect(handleOf(ctx, moved.Key())).To(Equal(handles[0]))
			Expect(groupOf(ctx, top.Key())).To(BeNil())
			Expect(handleOf(ctx, top.Key())).To(Equal(handles[1]))
		})

		It("Should heal the tombstone at a new place", func(ctx SpecContext) {
			g := e.createFolder(ctx, nil)
			dead, p, _ := deletedAt(ctx, &g)
			live := e.createChannel(ctx, UniqueChannelName(), nil)
			Expect(place(ctx, map[channel.Key]tree.Placement{
				live.Key(): {Group: &g.Key, Handle: dead.Handle},
			})).To(BeEmpty())
			Expect(shown(ctx, p)).To(Equal([]channel.Key{live.Key()}))
			Expect(tombstoneExists(ctx, dead.Key())).To(BeFalse())
		})

		It("Should name each channel that cannot take its place", func(
			ctx SpecContext,
		) {
			g := e.createFolder(ctx, nil)
			holder := e.createChannel(ctx, UniqueChannelName(), &g)
			free := e.createChannel(ctx, UniqueChannelName(), &g)
			taken := e.createChannel(ctx, UniqueChannelName(), &g)
			lost := e.createChannel(ctx, UniqueChannelName(), &g)
			gone := e.createFolder(ctx, nil)
			Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
				return e.groups.NewWriter(tx).Delete(ctx, gone.Key)
			})).To(Succeed())
			Expect(place(ctx, map[channel.Key]tree.Placement{
				free.Key():  {Group: &g.Key, Handle: UniqueChannelName()},
				taken.Key(): {Group: &g.Key, Handle: holder.Handle},
				lost.Key():  {Group: &gone.Key, Handle: lost.Handle},
			})).To(SatisfyAll(
				HaveLen(2),
				HaveKeyWithValue(taken.Key(), MatchError(validate.ErrValidation)),
				HaveKeyWithValue(lost.Key(), MatchError(validate.ErrValidation)),
			))
			Expect(handleOf(ctx, free.Key())).To(Equal(free.Handle))
		})

		It("Should fail for a channel that does not exist", func(ctx SpecContext) {
			tx := e.db.OpenTx()
			defer func() { Expect(tx.Close()).To(Succeed()) }()
			Expect(e.svc.Place(ctx, tx, map[channel.Key]tree.Placement{
				distchannel.NewKey(1, 9999): {Handle: "gone"},
			})).Error().To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Ungroup", func() {
		It("Should not count a kept holder that the caller cannot retrieve", func(
			ctx SpecContext,
		) {
			parent := e.createFolder(ctx, nil)
			f := e.createFolder(ctx, &parent)
			dead, _, _ := deletedAt(ctx, &parent)
			e.createChannel(ctx, dead.Handle, &f)
			keys := []group.Key{f.Key}
			planned := MustSucceed(e.svc.PlanUngroup(ctx, e.db, keys, nil, panelsOnly))
			Expect(planned.Kept).To(BeZero())
			var applied impact.Plan
			Expect(e.db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				applied, err = e.svc.ApplyUngroup(
					ctx,
					tx,
					keys,
					nil,
					panelsOnly,
					planned.Token,
				)
				return err
			})).To(Succeed())
			Expect(applied.Kept).To(BeZero())
		})

		It("Should list and apply the heals of the members, with no choices", func(
			ctx SpecContext,
		) {
			parent := e.createFolder(ctx, nil)
			f := e.createFolder(ctx, &parent)
			dead, p, _ := deletedAt(ctx, &parent)
			live := e.createChannel(ctx, dead.Handle, &f)
			planned := MustSucceed(
				e.svc.PlanUngroup(ctx, e.db, []group.Key{f.Key}, nil, nil),
			)
			Expect(planned.Entries).To(Equal([]impact.Entry{
				deleteOf(dead, parent.Name+"."+dead.Handle),
				{Record: panelID(p), Effect: impact.EffectRetarget},
			}))
			Expect(planned.Kept).To(BeEquivalentTo(1))
			Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := e.svc.ApplyUngroup(
					ctx,
					tx,
					[]group.Key{f.Key},
					nil,
					nil,
					planned.Token,
				)
				return err
			})).To(Succeed())
			Expect(groupOf(ctx, live.Key())).To(Equal(&parent.Key))
			Expect(shown(ctx, p)).To(Equal([]channel.Key{live.Key()}))
			Expect(tombstoneExists(ctx, dead.Key())).To(BeFalse())
		})
	})
})
