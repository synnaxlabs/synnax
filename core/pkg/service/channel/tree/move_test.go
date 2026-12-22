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
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel/tree"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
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
		db       *gorp.DB
		channels *channel.Service
		groups   *group.Service
		svc      *tree.Service
		panels   *gorp.Table[string, *panel]
		bindings *gorp.Table[string, *binding]
	)
	BeforeEach(func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		// The holders have no generated codec, so the store encodes with msgpack.
		db = DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
		StartRun(db.Run)
		groups = OpenGroups(ctx, db)
		statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		channels = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
			Channel:   node.Channel,
			Framer:    node.Framer,
			TS:        node.Storage.TS,
			DB:        db,
			HostKey:   node.Identity.HostKey,
			Status:    statuses,
			Group:     groups,
			Retargets: func(id gorp.ReferenceID) bool { return id.Table == "panel" },
		}))
		panels = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *panel]{
			DB:   db,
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
			DB:   db,
			Name: "binding",
			References: []gorp.Reference[string, *binding]{
				channelReference(func(b *binding) []*channel.Key {
					return []*channel.Key{&b.Channel}
				}),
			},
		}))
		Expect(channels.Heal(ctx)).To(Succeed())
		svc = MustSucceed(tree.OpenService(ctx, tree.ServiceConfig{
			Channel:     channels,
			Group:       groups,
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
	create := func(ctx SpecContext, name string, g *group.Group) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{Name: name, DataType: telem.Float32T, Virtual: true}
		if g != nil {
			ch.Group = &g.Key
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	createCalculated := func(
		ctx SpecContext,
		name string,
		g *group.Group,
	) channel.Channel {
		GinkgoHelper()
		calc := channel.Channel{
			Name:        name,
			DataType:    telem.Float32T,
			Virtual:     true,
			Leaseholder: node.KeyFree,
		}
		if g != nil {
			calc.Group = &g.Key
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Create(ctx, &calc, channel.FreeIndex())
		})).To(Succeed())
		return calc
	}
	// createFree creates a free index of name in g that no record holds, as an older
	// release left behind.
	createFree := func(ctx SpecContext, name string, g *group.Group) channel.Channel {
		GinkgoHelper()
		free := channel.Channel{
			Name:        name,
			Group:       &g.Key,
			DataType:    telem.TimestampT,
			IsIndex:     true,
			Virtual:     true,
			Leaseholder: node.KeyFree,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Create(ctx, &free)
		})).To(Succeed())
		return free
	}
	exists := func(ctx SpecContext, k channel.Key) bool {
		GinkgoHelper()
		return MustSucceed(channels.NewRetrieve().
			Where(channel.MatchKeys(k)).
			Exists(ctx, db))
	}
	show := func(ctx SpecContext, keys ...channel.Key) string {
		GinkgoHelper()
		key := UniqueChannelName()
		Expect(panels.NewCreate().
			Entry(&panel{Key: key, Channels: keys}).
			Exec(ctx, db)).To(Succeed())
		return key
	}
	shown := func(ctx SpecContext, key string) []channel.Key {
		GinkgoHelper()
		var p panel
		Expect(gorp.BindValue(panels.NewRetrieve().
			Where(gorp.MatchKeys[string, *panel](key)), &p).
			Exec(ctx, db)).To(Succeed())
		return p.Channels
	}
	bind := func(ctx SpecContext, k channel.Key) string {
		GinkgoHelper()
		key := UniqueChannelName()
		Expect(bindings.NewCreate().
			Entry(&binding{Key: key, Channel: k}).
			Exec(ctx, db)).To(Succeed())
		return key
	}
	del := func(ctx SpecContext, k channel.Key) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Delete(ctx, k, false)
		})).To(Succeed())
	}
	tombstoneExists := func(ctx SpecContext, k channel.Key) bool {
		GinkgoHelper()
		return MustSucceed(gorp.NewRetrieve[channel.Key, *channel.Tombstone]().
			Where(gorp.MatchKeys[channel.Key, *channel.Tombstone](k)).
			Exists(ctx, db))
	}
	groupOf := func(ctx SpecContext, k channel.Key) *group.Key {
		GinkgoHelper()
		var ch channel.Channel
		Expect(channels.NewRetrieve().
			Where(channel.MatchKeys(k)).
			Entry(&ch).
			Exec(ctx, db)).To(Succeed())
		return ch.Group
	}
	renameChannel := func(ctx SpecContext, k channel.Key) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Rename(ctx, k, UniqueChannelName(), false)
		})).To(Succeed())
	}
	renameFolder := func(ctx SpecContext, k group.Key) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return groups.NewWriter(tx).Rename(ctx, k, UniqueChannelName())
		})).To(Succeed())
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
	plan := func(
		ctx SpecContext,
		keys []channel.Key,
		to *group.Group,
		opts impact.PlanOptions,
	) impact.Plan {
		GinkgoHelper()
		var g *group.Key
		if to != nil {
			g = &to.Key
		}
		return MustSucceed(svc.PlanMove(ctx, db, keys, g, nil, opts))
	}
	move := func(
		ctx SpecContext,
		keys []channel.Key,
		to *group.Group,
		opts impact.ApplyOptions,
	) (impact.Plan, error) {
		var (
			g       *group.Key
			applied impact.Plan
		)
		if to != nil {
			g = &to.Key
		}
		err := db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			applied, err = svc.ApplyMove(ctx, tx, keys, g, nil, opts)
			return err
		})
		return applied, err
	}
	// deletedAt creates a channel in g that a panel shows and a binding holds, and
	// deletes it, so a tombstone keeps its path. It returns the channel and the keys of
	// the panel and the binding.
	deletedAt := func(
		ctx SpecContext,
		g *group.Group,
	) (channel.Channel, string, string) {
		GinkgoHelper()
		dead := create(ctx, UniqueChannelName(), g)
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

	Describe("PlanMove", func() {
		It("Should not count a kept holder that the caller cannot retrieve", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			dead, _, _ := deletedAt(ctx, &g)
			live := create(ctx, dead.Name, nil)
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
			g := createFolder(ctx, nil)
			dead, _, _ := deletedAt(ctx, &g)
			live := create(ctx, dead.Name, nil)
			planned := plan(
				ctx,
				[]channel.Key{live.Key()},
				&g,
				impact.PlanOptions{Allowed: everyRecord},
			)
			Expect(planned.Kept).To(BeEquivalentTo(1))
		})

		It("Should fail with the error of Allowed", func(ctx SpecContext) {
			g := createFolder(ctx, nil)
			dead, _, _ := deletedAt(ctx, &g)
			live := create(ctx, dead.Name, nil)
			failed := errors.New("cannot check")
			Expect(svc.PlanMove(
				ctx,
				db,
				[]channel.Key{live.Key()},
				&g.Key,
				nil,
				impact.PlanOptions{
					Allowed: func(resource.ID) (bool, error) { return false, failed },
				},
			)).Error().To(MatchError(failed))
		})

		It("Should list each holder that a heal moves and the healed tombstone", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			dead, p, _ := deletedAt(ctx, &g)
			live := create(ctx, dead.Name, nil)
			planned := plan(ctx, []channel.Key{live.Key()}, &g, impact.PlanOptions{})
			Expect(planned.Entries).To(Equal([]impact.Entry{
				deleteOf(dead, g.Name+"."+dead.Name),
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
			g := createFolder(ctx, nil)
			a := create(ctx, UniqueChannelName(), &g)
			b := create(ctx, UniqueChannelName(), &g)
			p := show(ctx, a.Key(), b.Key())
			del(ctx, a.Key())
			del(ctx, b.Key())
			liveA := create(ctx, a.Name, nil)
			liveB := create(ctx, b.Name, nil)
			planned := plan(
				ctx,
				[]channel.Key{liveA.Key(), liveB.Key()},
				&g,
				impact.PlanOptions{},
			)
			Expect(planned.Entries).To(Equal([]impact.Entry{
				deleteOf(a, g.Name+"."+a.Name),
				deleteOf(b, g.Name+"."+b.Name),
				retargetOf(p, impact.EffectRetarget),
			}))
			Expect(planned.Kept).To(BeZero())
		})

		It("Should give a picked keep to its entry and a token of its own", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			dead, p, _ := deletedAt(ctx, &g)
			live := create(ctx, dead.Name, nil)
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
				g := createFolder(ctx, nil)
				dead, p, _ := deletedAt(ctx, &g)
				live := create(ctx, dead.Name, nil)
				Expect(
					svc.PlanMove(
						ctx,
						db,
						[]channel.Key{live.Key()},
						&g.Key,
						nil,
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
				"restrict is not a choice",
			),
		)

		It("Should refuse a pick of the healed tombstone, which offers no choice", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			dead, _, _ := deletedAt(ctx, &g)
			live := create(ctx, dead.Name, nil)
			tombstone := channel.ResourceID(dead.Key())
			Expect(svc.PlanMove(
				ctx,
				db,
				[]channel.Key{live.Key()},
				&g.Key,
				nil,
				impact.PlanOptions{
					Picks: map[resource.ID]impact.Effect{tombstone: impact.EffectKeep},
				},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"entry "+tombstone.String()+" cannot take keep",
				)),
			))
		})

		It("Should list no entries for a move onto a free path", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			live := create(ctx, UniqueChannelName(), nil)
			planned := plan(ctx, []channel.Key{live.Key()}, &g, impact.PlanOptions{})
			Expect(planned.Entries).To(BeEmpty())
			Expect(planned.Kept).To(BeZero())
		})

		It("Should list the heal of a move out of any folder", func(ctx SpecContext) {
			dead, p, _ := deletedAt(ctx, nil)
			live := create(ctx, dead.Name, new(createFolder(ctx, nil)))
			planned := plan(ctx, []channel.Key{live.Key()}, nil, impact.PlanOptions{})
			Expect(planned.Entries).To(Equal([]impact.Entry{
				deleteOf(dead, dead.Name),
				retargetOf(p, impact.EffectRetarget),
			}))
			Expect(planned.Records).To(Equal([]resource.ID{
				channel.ResourceID(live.Key()),
			}))
		})

		It("Should list the delete of a free index that the index of a moved "+
			"calculated channel takes the path of", func(ctx SpecContext) {
			g := createFolder(ctx, nil)
			name := UniqueChannelName()
			free := createFree(ctx, name+"_time", &g)
			calc := createCalculated(ctx, name, nil)
			planned := plan(ctx, []channel.Key{calc.Key()}, &g, impact.PlanOptions{})
			Expect(planned.Entries).To(Equal([]impact.Entry{{
				Record: channel.ResourceID(free.Key()),
				Effect: impact.EffectDelete,
			}}))
		})

		It("Should refuse a move onto a name that the folder holds", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			held := create(ctx, UniqueChannelName(), &g)
			live := create(ctx, held.Name, nil)
			Expect(svc.PlanMove(
				ctx,
				db,
				[]channel.Key{live.Key()},
				&g.Key,
				nil,
				impact.PlanOptions{},
			)).Error().To(MatchError(
				"0.name: a channel named " + held.Name +
					" already exists in the same group",
			))
		})

		It("Should plan a move onto a name whose holder is hidden, and refuse the "+
			"apply", func(ctx SpecContext) {
			g := createFolder(ctx, nil)
			held := create(ctx, UniqueChannelName(), &g)
			live := create(ctx, held.Name, nil)
			keys := []channel.Key{live.Key()}
			planned := plan(ctx, keys, &g, impact.PlanOptions{
				Allowed: allowing(func(id resource.ID) bool {
					return id != channel.ResourceID(held.Key())
				}),
			})
			Expect(move(ctx, keys, &g, impact.ApplyOptions{Token: planned.Token})).
				Error().To(MatchError(validate.ErrValidation))
			Expect(groupOf(ctx, live.Key())).To(BeNil())
		})

		It("Should refuse the apply of a move onto a name that is taken after the "+
			"plan", func(ctx SpecContext) {
			g := createFolder(ctx, nil)
			held := create(ctx, UniqueChannelName(), &g)
			live := create(ctx, UniqueChannelName(), nil)
			keys := []channel.Key{live.Key()}
			planned := plan(ctx, keys, &g, impact.PlanOptions{})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).Rename(ctx, held.Key(), live.Name, false)
			})).To(Succeed())
			Expect(move(ctx, keys, &g, impact.ApplyOptions{Token: planned.Token})).
				Error().To(MatchError(
				"0.name: a channel named " + live.Name +
					" already exists in the same group",
			))
			Expect(groupOf(ctx, live.Key())).To(BeNil())
		})

		It("Should refuse a group that is not a channel folder", func(
			ctx SpecContext,
		) {
			g := group.Group{Name: UniqueChannelName(), Scope: resource.TypeRange}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groups.NewWriter(tx).Create(ctx, &g)
			})).To(Succeed())
			live := create(ctx, UniqueChannelName(), nil)
			Expect(
				svc.PlanMove(
					ctx,
					db,
					[]channel.Key{live.Key()},
					&g.Key,
					nil,
					impact.PlanOptions{},
				),
			).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("is not a channel folder")),
				))
		})
	})

	Describe("ApplyMove", func() {
		It("Should move the channels and heal as the plan lists", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			dead, p, b := deletedAt(ctx, &g)
			live := create(ctx, dead.Name, nil)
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
				Exec(ctx, db)).To(Succeed())
			Expect(held.Channel).To(Equal(dead.Key()))
			Expect(tombstoneExists(ctx, dead.Key())).To(BeFalse())
		})

		It("Should leave a holder that the caller picks to keep", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			dead, p, _ := deletedAt(ctx, &g)
			other := create(ctx, UniqueChannelName(), &g)
			q := show(ctx, other.Key())
			del(ctx, other.Key())
			live := create(ctx, dead.Name, nil)
			liveOther := create(ctx, other.Name, nil)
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
			g := createFolder(ctx, nil)
			dead, _, _ := deletedAt(ctx, &g)
			live := create(ctx, dead.Name, nil)
			keys := []channel.Key{live.Key()}
			planned := plan(ctx, keys, &g, impact.PlanOptions{})
			later := show(ctx, dead.Key())
			_, err := move(ctx, keys, &g, impact.ApplyOptions{Token: planned.Token})
			changed := MustBeOk(errors.AsType[impact.PlanChangedError](err))
			Expect(changed.Plan.Entries).To(ContainElement(
				retargetOf(later, impact.EffectRetarget),
			))
			Expect(changed.Plan.Token).ToNot(Equal(planned.Token))
			Expect(groupOf(ctx, live.Key())).To(BeNil())
			Expect(tombstoneExists(ctx, dead.Key())).To(BeTrue())
		})

		It("Should delete the free index that the plan lists", func(ctx SpecContext) {
			g := createFolder(ctx, nil)
			name := UniqueChannelName()
			free := createFree(ctx, name+"_time", &g)
			calc := createCalculated(ctx, name, nil)
			keys := []channel.Key{calc.Index(), calc.Key()}
			planned := plan(ctx, keys, &g, impact.PlanOptions{})
			applied := MustSucceed(move(ctx, keys, &g, impact.ApplyOptions{
				Token: planned.Token,
			}))
			Expect(applied).To(Equal(planned))
			Expect(applied.Entries).To(HaveLen(1))
			Expect(exists(ctx, free.Key())).To(BeFalse())
			Expect(groupOf(ctx, calc.Index())).To(Equal(&g.Key))
		})

		It("Should fail with the new plan when a record holds the free index after "+
			"the plan", func(ctx SpecContext) {
			g := createFolder(ctx, nil)
			name := UniqueChannelName()
			free := createFree(ctx, name+"_time", &g)
			calc := createCalculated(ctx, name, nil)
			keys := []channel.Key{calc.Key()}
			planned := plan(ctx, keys, &g, impact.PlanOptions{})
			show(ctx, free.Key())
			_, err := move(ctx, keys, &g, impact.ApplyOptions{Token: planned.Token})
			changed := MustBeOk(errors.AsType[impact.PlanChangedError](err))
			Expect(changed.Plan.Entries).To(BeEmpty())
			Expect(changed.Plan.Token).ToNot(Equal(planned.Token))
			Expect(exists(ctx, free.Key())).To(BeTrue())
			Expect(groupOf(ctx, calc.Key())).To(BeNil())
		})

		DescribeTable(
			"Should fail with the plan as it is now when another viewer changes a path",
			func(
				ctx SpecContext,
				change func(ctx SpecContext, ch channel.Channel, from, to group.Group),
			) {
				from := createFolder(ctx, nil)
				to := createFolder(ctx, nil)
				ch := create(ctx, UniqueChannelName(), &from)
				keys := []channel.Key{ch.Key()}
				planned := plan(ctx, keys, &to, impact.PlanOptions{})
				change(ctx, ch, from, to)
				_, err := move(
					ctx,
					keys,
					&to,
					impact.ApplyOptions{Token: planned.Token},
				)
				changed := MustBeOk(errors.AsType[impact.PlanChangedError](err))
				Expect(changed.Plan.Token).ToNot(Equal(planned.Token))
				Expect(
					changed.Plan,
				).To(Equal(plan(ctx, keys, &to, impact.PlanOptions{})))
				Expect(groupOf(ctx, ch.Key())).To(Equal(&from.Key))
			},
			Entry("a rename of the channel", func(
				ctx SpecContext,
				ch channel.Channel,
				_, _ group.Group,
			) {
				renameChannel(ctx, ch.Key())
			}),
			Entry("a rename of its folder", func(
				ctx SpecContext,
				_ channel.Channel,
				from, _ group.Group,
			) {
				renameFolder(ctx, from.Key)
			}),
			Entry("a rename of the folder that it moves to", func(
				ctx SpecContext,
				_ channel.Channel,
				_, to group.Group,
			) {
				renameFolder(ctx, to.Key)
			}),
		)

		It("Should keep the token when no path changes before the apply", func(
			ctx SpecContext,
		) {
			to := createFolder(ctx, nil)
			ch := create(ctx, UniqueChannelName(), nil)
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
			g := createFolder(ctx, nil)
			dead, p, _ := deletedAt(ctx, &g)
			live := create(ctx, dead.Name, nil)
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
			g := createFolder(ctx, nil)
			dead, p, _ := deletedAt(ctx, &g)
			live := create(ctx, dead.Name, nil)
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
			live := create(ctx, UniqueChannelName(), nil)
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

	Describe("PlanRename", func() {
		It("Should not count a kept holder that the caller cannot retrieve", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			dead, _, _ := deletedAt(ctx, &g)
			live := create(ctx, UniqueChannelName(), &g)
			planned := MustSucceed(svc.PlanRename(
				ctx,
				db,
				live.Key(),
				dead.Name,
				nil,
				impact.PlanOptions{Allowed: panelsOnly},
			))
			Expect(planned.Kept).To(BeZero())
			var applied impact.Plan
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				applied, err = svc.ApplyRename(
					ctx,
					tx,
					live.Key(),
					dead.Name,
					nil,
					impact.ApplyOptions{Token: planned.Token, Allowed: panelsOnly},
				)
				return err
			})).To(Succeed())
			Expect(applied.Kept).To(BeZero())
		})

		It("Should list each holder that a heal moves and the healed tombstone", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			dead, p, _ := deletedAt(ctx, &g)
			live := create(ctx, UniqueChannelName(), &g)
			planned := MustSucceed(
				svc.PlanRename(
					ctx,
					db,
					live.Key(),
					dead.Name,
					nil,
					impact.PlanOptions{},
				),
			)
			Expect(planned.Entries).To(Equal([]impact.Entry{
				deleteOf(dead, g.Name+"."+dead.Name),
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
			live := create(ctx, UniqueChannelName(), nil)
			planned := MustSucceed(
				svc.PlanRename(
					ctx,
					db,
					live.Key(),
					UniqueChannelName(),
					nil,
					impact.PlanOptions{},
				),
			)
			Expect(planned.Entries).To(BeEmpty())
			Expect(planned.Kept).To(BeZero())
		})

		It("Should give each name a token of its own", func(ctx SpecContext) {
			live := create(ctx, UniqueChannelName(), nil)
			tokenOf := func(name string) string {
				return MustSucceed(
					svc.PlanRename(
						ctx,
						db,
						live.Key(),
						name,
						nil,
						impact.PlanOptions{},
					),
				).Token
			}
			Expect(
				tokenOf(UniqueChannelName()),
			).ToNot(Equal(tokenOf(UniqueChannelName())))
		})

		It("Should refuse a pick that an entry does not offer", func(ctx SpecContext) {
			g := createFolder(ctx, nil)
			dead, p, _ := deletedAt(ctx, &g)
			live := create(ctx, UniqueChannelName(), &g)
			Expect(
				svc.PlanRename(ctx, db, live.Key(), dead.Name, nil, impact.PlanOptions{
					Picks: map[resource.ID]impact.Effect{
						panelID(p): impact.EffectDelete,
					},
				}),
			).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("cannot take delete")),
				))
		})

		It("Should list no heal for the index of a renamed calculated channel", func(
			ctx SpecContext,
		) {
			dead := create(ctx, UniqueChannelName(), nil)
			show(ctx, dead.Key())
			del(ctx, dead.Key())
			g := createFolder(ctx, nil)
			calc := channel.Channel{
				Name:        UniqueChannelName(),
				DataType:    telem.Float32T,
				Virtual:     true,
				Leaseholder: node.KeyFree,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				w := channels.NewWriter(tx)
				if err := w.Create(ctx, &calc, channel.FreeIndex()); err != nil {
					return err
				}
				if err := w.SetGroup(ctx, &g.Key, calc.Key()); err != nil {
					return err
				}
				return w.Rename(ctx, calc.Index(), dead.Name, false)
			})).To(Succeed())
			Expect(groupOf(ctx, calc.Index())).To(Equal(&g.Key))
			planned := MustSucceed(
				svc.PlanRename(
					ctx,
					db,
					calc.Key(),
					UniqueChannelName(),
					nil,
					impact.PlanOptions{},
				),
			)
			Expect(planned.Entries).To(BeEmpty())
		})
	})

	Describe("ApplyRename", func() {
		rename := func(
			ctx SpecContext,
			k channel.Key,
			name string,
			opts impact.ApplyOptions,
		) (impact.Plan, error) {
			var applied impact.Plan
			err := db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				applied, err = svc.ApplyRename(ctx, tx, k, name, nil, opts)
				return err
			})
			return applied, err
		}
		nameOf := func(ctx SpecContext, k channel.Key) string {
			GinkgoHelper()
			var ch channel.Channel
			Expect(channels.NewRetrieve().
				Where(channel.MatchKeys(k)).
				Entry(&ch).
				Exec(ctx, db)).To(Succeed())
			return ch.Name
		}

		It("Should rename the channel and heal as the plan lists", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			dead, p, _ := deletedAt(ctx, &g)
			live := create(ctx, UniqueChannelName(), &g)
			planned := MustSucceed(
				svc.PlanRename(
					ctx,
					db,
					live.Key(),
					dead.Name,
					nil,
					impact.PlanOptions{},
				),
			)
			applied := MustSucceed(
				rename(ctx, live.Key(), dead.Name, impact.ApplyOptions{
					Token: planned.Token,
				}),
			)
			Expect(applied).To(Equal(planned))
			Expect(nameOf(ctx, live.Key())).To(Equal(dead.Name))
			Expect(shown(ctx, p)).To(Equal([]channel.Key{live.Key()}))
			Expect(tombstoneExists(ctx, dead.Key())).To(BeFalse())
		})

		It("Should leave a holder that the caller picks to keep", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			dead, p, _ := deletedAt(ctx, &g)
			live := create(ctx, UniqueChannelName(), &g)
			picks := map[resource.ID]impact.Effect{panelID(p): impact.EffectKeep}
			planned := MustSucceed(
				svc.PlanRename(
					ctx,
					db,
					live.Key(),
					dead.Name,
					nil,
					impact.PlanOptions{Picks: picks},
				),
			)
			MustSucceed(rename(ctx, live.Key(), dead.Name, impact.ApplyOptions{
				Token: planned.Token,
				Picks: picks,
			}))
			Expect(shown(ctx, p)).To(Equal([]channel.Key{dead.Key()}))
			Expect(tombstoneExists(ctx, dead.Key())).To(BeFalse())
		})

		It("Should fail with the new plan when the token is of another name", func(
			ctx SpecContext,
		) {
			live := create(ctx, UniqueChannelName(), nil)
			planned := MustSucceed(
				svc.PlanRename(
					ctx,
					db,
					live.Key(),
					UniqueChannelName(),
					nil,
					impact.PlanOptions{},
				),
			)
			name := UniqueChannelName()
			_, err := rename(ctx, live.Key(), name, impact.ApplyOptions{
				Token: planned.Token,
			})
			changed := MustBeOk(errors.AsType[impact.PlanChangedError](err))
			Expect(changed.Plan.Token).ToNot(Equal(planned.Token))
			Expect(nameOf(ctx, live.Key())).To(Equal(live.Name))
		})

		DescribeTable(
			"Should fail with the plan as it is now when another viewer changes its path",
			func(
				ctx SpecContext,
				change func(ctx SpecContext, ch channel.Channel, g group.Group),
			) {
				g := createFolder(ctx, nil)
				live := create(ctx, UniqueChannelName(), &g)
				name := UniqueChannelName()
				planRename := func() impact.Plan {
					GinkgoHelper()
					return MustSucceed(svc.PlanRename(
						ctx,
						db,
						live.Key(),
						name,
						nil,
						impact.PlanOptions{},
					))
				}
				planned := planRename()
				change(ctx, live, g)
				_, err := rename(ctx, live.Key(), name, impact.ApplyOptions{
					Token: planned.Token,
				})
				changed := MustBeOk(errors.AsType[impact.PlanChangedError](err))
				Expect(changed.Plan.Token).ToNot(Equal(planned.Token))
				Expect(changed.Plan).To(Equal(planRename()))
				Expect(nameOf(ctx, live.Key())).ToNot(Equal(name))
			},
			Entry("a rename of the channel", func(
				ctx SpecContext,
				ch channel.Channel,
				_ group.Group,
			) {
				renameChannel(ctx, ch.Key())
			}),
			Entry("a rename of its folder", func(
				ctx SpecContext,
				_ channel.Channel,
				g group.Group,
			) {
				renameFolder(ctx, g.Key)
			}),
		)

		It("Should return only the records when the token is empty", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			dead, p, _ := deletedAt(ctx, &g)
			live := create(ctx, UniqueChannelName(), &g)
			applied := MustSucceed(
				rename(ctx, live.Key(), dead.Name, impact.ApplyOptions{}),
			)
			Expect(applied).To(Equal(impact.Plan{Records: []resource.ID{
				channel.ResourceID(live.Key()),
			}}))
			Expect(shown(ctx, p)).To(Equal([]channel.Key{live.Key()}))
		})

		It("Should return the entries that it applied for picks with no token", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			dead, p, _ := deletedAt(ctx, &g)
			live := create(ctx, UniqueChannelName(), &g)
			picks := map[resource.ID]impact.Effect{panelID(p): impact.EffectKeep}
			planned := MustSucceed(svc.PlanRename(
				ctx,
				db,
				live.Key(),
				dead.Name,
				nil,
				impact.PlanOptions{Picks: picks},
			))
			planned.Token = ""
			applied := MustSucceed(rename(
				ctx,
				live.Key(),
				dead.Name,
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
					Path:  []string{"description"},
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
				return db.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := svc.ApplyRename(
						ctx,
						tx,
						live.Key(),
						name,
						nil,
						impact.ApplyOptions{},
						acts...,
					)
					return err
				})
			}
			read := func(ctx SpecContext) channel.Channel {
				GinkgoHelper()
				var ch channel.Channel
				Expect(channels.NewRetrieve().
					Where(channel.MatchKeys(live.Key())).
					Entry(&ch).
					Exec(ctx, db)).To(Succeed())
				return ch
			}
			BeforeEach(func(ctx SpecContext) {
				folder = createFolder(ctx, nil)
				live = create(ctx, UniqueChannelName(), &folder)
				live = read(ctx)
				Expect(live.DataType).ToNot(Equal(telem.Float64T))
			})

			It("Should apply the edits with the rename", func(ctx SpecContext) {
				name := UniqueChannelName()
				Expect(renameAndEdit(ctx, name, edits...)).To(Succeed())
				want := live
				want.Name = name
				want.Description = "Inlet pressure"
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
				taken := create(ctx, UniqueChannelName(), &folder)
				Expect(renameAndEdit(ctx, taken.Name, edits...)).
					To(MatchError(validate.ErrValidation))
				Expect(read(ctx)).To(Equal(live))
			})
		})

		It("Should refuse the rename of a built-in channel", func(ctx SpecContext) {
			builtin := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).Declare(ctx, &builtin)
			})).To(Succeed())
			Expect(rename(
				ctx,
				builtin.Key(),
				UniqueChannelName(),
				impact.ApplyOptions{},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("can't rename built-in channel")),
			))
			Expect(nameOf(ctx, builtin.Key())).To(Equal(builtin.Name))
		})

		It("Should refuse a name that another channel holds", func(ctx SpecContext) {
			other := create(ctx, UniqueChannelName(), nil)
			live := create(ctx, UniqueChannelName(), nil)
			Expect(rename(
				ctx,
				live.Key(),
				other.Name,
				impact.ApplyOptions{},
			)).Error().To(MatchError(validate.ErrValidation))
			Expect(nameOf(ctx, live.Key())).To(Equal(live.Name))
		})

		Describe("The plan of a refused name", func() {
			planRename := func(
				ctx SpecContext,
				key channel.Key,
				name string,
				allowed func(resource.ID) (bool, error),
			) (impact.Plan, error) {
				return svc.PlanRename(
					ctx,
					db,
					key,
					name,
					nil,
					impact.PlanOptions{Allowed: allowed},
				)
			}

			It("Should refuse a name that another channel holds", func(
				ctx SpecContext,
			) {
				other := create(ctx, UniqueChannelName(), nil)
				live := create(ctx, UniqueChannelName(), nil)
				Expect(planRename(ctx, live.Key(), other.Name, nil)).Error().To(
					MatchError(
						"0.name: a channel named " + other.Name + " already exists",
					),
				)
			})

			It("Should refuse a name that a folder beside the channel holds", func(
				ctx SpecContext,
			) {
				parent := createFolder(ctx, nil)
				holder := createFolder(ctx, &parent)
				live := create(ctx, UniqueChannelName(), &parent)
				Expect(planRename(ctx, live.Key(), holder.Name, nil)).Error().To(
					MatchError(
						"0.name: a group named " + holder.Name +
							" already exists in the same group",
					),
				)
			})

			It("Should refuse an empty name", func(ctx SpecContext) {
				live := create(ctx, UniqueChannelName(), nil)
				Expect(planRename(ctx, live.Key(), "", nil)).Error().
					To(MatchError(validate.ErrValidation))
			})

			It("Should plan the name that the channel holds", func(ctx SpecContext) {
				live := create(ctx, UniqueChannelName(), nil)
				MustSucceed(planRename(ctx, live.Key(), live.Name, nil))
			})

			It("Should plan a name that a channel in another folder holds", func(
				ctx SpecContext,
			) {
				g := createFolder(ctx, nil)
				other := create(ctx, UniqueChannelName(), &g)
				live := create(ctx, UniqueChannelName(), nil)
				MustSucceed(planRename(ctx, live.Key(), other.Name, nil))
			})

			It("Should refuse the apply of a name that is taken after the plan", func(
				ctx SpecContext,
			) {
				other := create(ctx, UniqueChannelName(), nil)
				live := create(ctx, UniqueChannelName(), nil)
				name := UniqueChannelName()
				planned := MustSucceed(planRename(ctx, live.Key(), name, nil))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channels.NewWriter(tx).Rename(ctx, other.Key(), name, false)
				})).To(Succeed())
				Expect(rename(ctx, live.Key(), name, impact.ApplyOptions{
					Token: planned.Token,
				})).Error().To(MatchError(
					"0.name: a channel named " + name + " already exists",
				))
				Expect(nameOf(ctx, live.Key())).To(Equal(live.Name))
			})

			It("Should plan a name whose holder is hidden, and refuse the apply", func(
				ctx SpecContext,
			) {
				other := create(ctx, UniqueChannelName(), nil)
				live := create(ctx, UniqueChannelName(), nil)
				planned := MustSucceed(planRename(
					ctx,
					live.Key(),
					other.Name,
					func(id resource.ID) (bool, error) {
						return id != channel.ResourceID(other.Key()), nil
					},
				))
				Expect(rename(ctx, live.Key(), other.Name, impact.ApplyOptions{
					Token: planned.Token,
				})).Error().To(MatchError(validate.ErrValidation))
				Expect(nameOf(ctx, live.Key())).To(Equal(live.Name))
			})
		})
	})

	Describe("Dispatch", func() {
		dispatch := func(ctx SpecContext, key channel.Key, acts ...channel.Action) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.Dispatch(ctx, tx, "", key, nil, acts...)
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
			g := createFolder(ctx, nil)
			dead, p, _ := deletedAt(ctx, &g)
			live := create(ctx, dead.Name, nil)
			dispatch(ctx, live.Key(), setGroup(g))
			Expect(groupOf(ctx, live.Key())).To(Equal(&g.Key))
			Expect(shown(ctx, p)).To(Equal([]channel.Key{live.Key()}))
			Expect(tombstoneExists(ctx, dead.Key())).To(BeFalse())
		})

		It("Should heal the tombstone that a dispatched rename lands on", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			dead, p, _ := deletedAt(ctx, &g)
			live := create(ctx, UniqueChannelName(), &g)
			dispatch(ctx, live.Key(), channel.NewRenameAction(
				channel.RenamePayload{Name: dead.Name},
			))
			Expect(shown(ctx, p)).To(Equal([]channel.Key{live.Key()}))
			Expect(tombstoneExists(ctx, dead.Key())).To(BeFalse())
		})

		It("Should heal the tombstone that the index of a moved calculation lands on",
			func(ctx SpecContext) {
				g := createFolder(ctx, nil)
				name := UniqueChannelName()
				dead := create(ctx, name+"_time", &g)
				p := show(ctx, dead.Key())
				del(ctx, dead.Key())
				calc := createCalculated(ctx, name, nil)
				dispatch(ctx, calc.Key(), setGroup(g))
				Expect(groupOf(ctx, calc.Index())).To(Equal(&g.Key))
				Expect(shown(ctx, p)).To(Equal([]channel.Key{calc.Index()}))
				Expect(tombstoneExists(ctx, dead.Key())).To(BeFalse())
			},
		)

		It("Should leave a waiting tombstone when the path does not change", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			dead, p, _ := deletedAt(ctx, &g)
			live := create(ctx, UniqueChannelName(), &g)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).Rename(ctx, live.Key(), dead.Name, false)
			})).To(Succeed())
			dispatch(ctx, live.Key(), setGroup(g))
			Expect(shown(ctx, p)).To(Equal([]channel.Key{dead.Key()}))
			Expect(tombstoneExists(ctx, dead.Key())).To(BeTrue())
		})
	})

	Describe("Ungroup", func() {
		It("Should not count a kept holder that the caller cannot retrieve", func(
			ctx SpecContext,
		) {
			parent := createFolder(ctx, nil)
			f := createFolder(ctx, &parent)
			dead, _, _ := deletedAt(ctx, &parent)
			create(ctx, dead.Name, &f)
			keys := []group.Key{f.Key}
			planned := MustSucceed(svc.PlanUngroup(ctx, db, keys, nil, panelsOnly))
			Expect(planned.Kept).To(BeZero())
			var applied impact.Plan
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				applied, err = svc.ApplyUngroup(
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
			parent := createFolder(ctx, nil)
			f := createFolder(ctx, &parent)
			dead, p, _ := deletedAt(ctx, &parent)
			live := create(ctx, dead.Name, &f)
			planned := MustSucceed(
				svc.PlanUngroup(ctx, db, []group.Key{f.Key}, nil, nil),
			)
			Expect(planned.Entries).To(Equal([]impact.Entry{
				deleteOf(dead, parent.Name+"."+dead.Name),
				{Record: panelID(p), Effect: impact.EffectRetarget},
			}))
			Expect(planned.Kept).To(BeEquivalentTo(1))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.ApplyUngroup(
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

		ungroup := func(ctx SpecContext, groups []group.Key, token string) error {
			return db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.ApplyUngroup(ctx, tx, groups, nil, nil, token)
				return err
			})
		}

		It("Should list and apply the delete of a free index that the index of a "+
			"member takes the path of", func(ctx SpecContext) {
			parent := createFolder(ctx, nil)
			f := createFolder(ctx, &parent)
			name := UniqueChannelName()
			free := createFree(ctx, name+"_time", &parent)
			calc := createCalculated(ctx, name, &f)
			groups := []group.Key{f.Key}
			planned := MustSucceed(svc.PlanUngroup(ctx, db, groups, nil, nil))
			Expect(planned.Entries).To(Equal([]impact.Entry{{
				Record: channel.ResourceID(free.Key()),
				Effect: impact.EffectDelete,
			}}))
			Expect(ungroup(ctx, groups, planned.Token)).To(Succeed())
			Expect(exists(ctx, free.Key())).To(BeFalse())
			Expect(groupOf(ctx, calc.Key())).To(Equal(&parent.Key))
			Expect(groupOf(ctx, calc.Index())).To(Equal(&parent.Key))
		})

		It("Should keep a free index that the ungroup moves to the path of a "+
			"member's index", func(ctx SpecContext) {
			parent := createFolder(ctx, nil)
			outer := createFolder(ctx, &parent)
			inner := createFolder(ctx, &outer)
			name := UniqueChannelName()
			free := createFree(ctx, name+"_time", &outer)
			createCalculated(ctx, name, &inner)
			groups := []group.Key{outer.Key, inner.Key}
			taken := MatchError(ContainSubstring(
				"a channel named " + free.Name + " already exists in the same group",
			))
			Expect(svc.PlanUngroup(ctx, db, groups, nil, nil)).Error().To(taken)
			Expect(ungroup(ctx, groups, "")).To(taken)
			Expect(exists(ctx, free.Key())).To(BeTrue())
		})
	})
})
