// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	"context"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

// healHolder holds a channel through a weak link that a heal can retarget.
type healHolder struct {
	Key     string
	Channel channel.Key
}

func (h healHolder) GorpKey() string { return h.Key }

// bindingHolder is healHolder in a table of its own, since a table's key prefix comes
// from its entry type.
type bindingHolder healHolder

func (h bindingHolder) GorpKey() string { return h.Key }

// holderRef returns the weak, retargetable link of an E to the channel that ch points
// at.
func holderRef[E gorp.Entry[string]](
	ch func(*E) *channel.Key,
) *gorp.KeyReference[string, E, channel.Key] {
	type config = gorp.KeyReferenceConfig[string, E, channel.Key]
	return gorp.NewKeyReference(config{
		Name:     "channel",
		Table:    "channel",
		OnDelete: gorp.Weak,
		Kind:     gorp.Use,
		Targets:  func(h *E) []channel.Key { return []channel.Key{*ch(h)} },
		Retarget: func(
			_ context.Context,
			_ gorp.Tx,
			h *E,
			to map[channel.Key]channel.Key,
		) error {
			if t, ok := to[*ch(h)]; ok {
				*ch(h) = t
			}
			return nil
		},
	})
}

var _ = Describe("Heal", func() {
	var (
		db       *gorp.DB
		svc      *channel.Service
		groupSvc *group.Service
		// displays retarget in a heal, and bindings keep the deleted key.
		displays *gorp.Table[string, *healHolder]
		bindings *gorp.Table[string, *bindingHolder]
	)
	BeforeEach(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		// The holders have no generated codec, so the store encodes with msgpack.
		db = DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
		StartRun(db.Run)
		var cfg channel.ServiceConfig
		cfg, groupSvc = serviceConfig(ctx, testutil.NewNode(ctx), db)
		cfg.Retargets = func(id gorp.ReferenceID) bool { return id.Table == "display" }
		svc = MustOpen(channel.OpenService(ctx, cfg))
		displays = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *healHolder]{
			DB:   db,
			Name: "display",
			References: []gorp.Reference[string, *healHolder]{
				holderRef(func(h *healHolder) *channel.Key { return &h.Channel }),
			},
		}))
		bindings = MustOpen(
			gorp.OpenTable(ctx, gorp.TableConfig[string, *bindingHolder]{
				DB:   db,
				Name: "binding",
				References: []gorp.Reference[string, *bindingHolder]{
					holderRef(
						func(h *bindingHolder) *channel.Key { return &h.Channel },
					),
				},
			}),
		)
	})

	createFolder := func(ctx SpecContext) group.Group {
		GinkgoHelper()
		g := group.Group{Name: UniqueChannelName(), Scope: resource.TypeChannel}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return groupSvc.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		return g
	}
	create := func(ctx SpecContext, name string, g group.Group) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     name,
			Group:    &g.Key,
			DataType: telem.Float32T,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	hold := func(ctx SpecContext, k channel.Key) string {
		GinkgoHelper()
		key := UniqueChannelName()
		Expect(displays.NewCreate().
			Entry(&healHolder{Key: key, Channel: k}).
			Exec(ctx, db)).To(Succeed())
		return key
	}
	held := func(ctx SpecContext, key string) channel.Key {
		GinkgoHelper()
		var h healHolder
		Expect(gorp.BindValue(displays.NewRetrieve().
			Where(gorp.MatchKeys[string, *healHolder](key)), &h).
			Exec(ctx, db)).To(Succeed())
		return h.Channel
	}
	del := func(ctx SpecContext, k channel.Key) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Delete(ctx, k, false)
		})).To(Succeed())
	}
	tombstoneKeys := func(ctx SpecContext) []channel.Key {
		GinkgoHelper()
		var ts []channel.Tombstone
		Expect(
			gorp.BindValues(gorp.NewRetrieve[channel.Key, *channel.Tombstone](), &ts).
				Exec(ctx, db),
		).To(Succeed())
		keys := make([]channel.Key, len(ts))
		for i, t := range ts {
			keys[i] = t.Key
		}
		slices.Sort(keys)
		return keys
	}
	// moveAndHeal moves the channel with key k into g with a plain move, then heals it
	// with Writer.Heal, in one transaction.
	moveAndHeal := func(ctx SpecContext, g group.Group, k channel.Key) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := svc.NewWriter(tx)
			if err := w.SetGroup(ctx, &g.Key, k); err != nil {
				return err
			}
			return w.Heal(ctx, nil, k)
		})).To(Succeed())
	}
	createCalculated := func(ctx SpecContext, name string) channel.Channel {
		GinkgoHelper()
		calc := channel.Channel{
			Name:        name,
			DataType:    telem.Float32T,
			Virtual:     true,
			Leaseholder: node.KeyFree,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &calc, channel.FreeIndex())
		})).To(Succeed())
		return calc
	}
	nameOf := func(ctx SpecContext, k channel.Key) string {
		GinkgoHelper()
		var ch channel.Channel
		Expect(svc.NewRetrieve().
			Where(channel.MatchKeys(k)).
			Entry(&ch).
			Exec(ctx, db)).To(Succeed())
		return ch.Name
	}

	It("Should list no heal before Heal runs", func(ctx SpecContext) {
		g := createFolder(ctx)
		dead := create(ctx, UniqueChannelName(), g)
		hold(ctx, dead.Key())
		del(ctx, dead.Key())
		live := create(ctx, dead.Name, createFolder(ctx))
		moves := map[channel.Key]*group.Key{live.Key(): &g.Key}
		Expect(svc.Heals(ctx, db, moves, nil)).To(BeEmpty())
	})

	It("Should heal nothing on Writer.Heal before Heal runs", func(ctx SpecContext) {
		g := createFolder(ctx)
		dead := create(ctx, UniqueChannelName(), g)
		display := hold(ctx, dead.Key())
		del(ctx, dead.Key())
		live := create(ctx, dead.Name, createFolder(ctx))
		moveAndHeal(ctx, g, live.Key())
		Expect(held(ctx, display)).To(Equal(dead.Key()))
		Expect(tombstoneKeys(ctx)).To(ContainElement(dead.Key()))
	})

	DescribeTable(
		"Should heal a built-in channel at a tombstone path when Heal runs",
		func(ctx SpecContext, leaseholder node.Key) {
			dead := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &dead)
			})).To(Succeed())
			display := hold(ctx, dead.Key())
			del(ctx, dead.Key())
			builtin := channel.Channel{
				Name:        dead.Name,
				DataType:    telem.Float32T,
				Virtual:     true,
				Leaseholder: leaseholder,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Declare(ctx, &builtin)
			})).To(Succeed())
			Expect(builtin.Key().Free()).To(Equal(leaseholder == node.KeyFree))
			Expect(held(ctx, display)).To(Equal(dead.Key()))
			Expect(svc.Heal(ctx)).To(Succeed())
			Expect(held(ctx, display)).To(Equal(builtin.Key()))
			Expect(tombstoneKeys(ctx)).ToNot(ContainElement(dead.Key()))
		},
		Entry("leased to the host", node.Key(0)),
		Entry("free, as the signal channels are", node.KeyFree),
	)

	createFree := func(ctx SpecContext, name string, g group.Group) channel.Channel {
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
			return svc.NewWriter(tx).Create(ctx, &free)
		})).To(Succeed())
		return free
	}
	exists := func(ctx SpecContext, k channel.Key) bool {
		GinkgoHelper()
		return MustSucceed(
			svc.NewRetrieve().Where(channel.MatchKeys(k)).Exists(ctx, db),
		)
	}
	groupOf := func(ctx SpecContext, k channel.Key) *group.Key {
		GinkgoHelper()
		var ch channel.Channel
		Expect(svc.NewRetrieve().
			Where(channel.MatchKeys(k)).
			Entry(&ch).
			Exec(ctx, db)).To(Succeed())
		return ch.Group
	}
	setGroup := func(ctx SpecContext, g group.Group, keys ...channel.Key) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).SetGroup(ctx, &g.Key, keys...)
		})
	}

	Describe("Displaced", func() {
		It("Should return the free index at the new path of a moved calculated "+
			"channel's index", func(ctx SpecContext) {
			g := createFolder(ctx)
			name := UniqueChannelName()
			free := createFree(ctx, name+"_time", g)
			calc := createCalculated(ctx, name)
			Expect(svc.Displaced(ctx, db, map[channel.Key]*group.Key{
				calc.Key(): &g.Key,
			})).To(Equal(channel.Keys{free.Key()}))
		})

		It("Should return no free index that a record holds", func(ctx SpecContext) {
			g := createFolder(ctx)
			name := UniqueChannelName()
			free := createFree(ctx, name+"_time", g)
			hold(ctx, free.Key())
			calc := createCalculated(ctx, name)
			Expect(svc.Displaced(ctx, db, map[channel.Key]*group.Key{
				calc.Key(): &g.Key,
			})).To(BeEmpty())
		})

		It("Should return no free index that is a key of the moves", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx)
			name := UniqueChannelName()
			free := createFree(ctx, name+"_time", g)
			calc := createCalculated(ctx, name)
			Expect(svc.Displaced(ctx, db, map[channel.Key]*group.Key{
				calc.Key(): &g.Key,
				free.Key(): &g.Key,
			})).To(BeEmpty())
		})

		It("Should return none for a calculated channel that keeps its folder", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx)
			name := UniqueChannelName()
			createFree(ctx, name+"_time", g)
			calc := createCalculated(ctx, name)
			Expect(svc.Displaced(ctx, db, map[channel.Key]*group.Key{
				calc.Key(): nil,
			})).To(BeEmpty())
		})

		It("Should let Writer.SetGroup delete the free index when the index moves "+
			"before its calculated channel", func(ctx SpecContext) {
			g := createFolder(ctx)
			name := UniqueChannelName()
			free := createFree(ctx, name+"_time", g)
			calc := createCalculated(ctx, name)
			Expect(setGroup(ctx, g, calc.Index(), calc.Key())).To(Succeed())
			Expect(exists(ctx, free.Key())).To(BeFalse())
			Expect(groupOf(ctx, calc.Index())).To(Equal(&g.Key))
		})

		It("Should let Writer.SetGroup keep a free index that the same move takes to "+
			"the path", func(ctx SpecContext) {
			g := createFolder(ctx)
			name := UniqueChannelName()
			free := createFree(ctx, name+"_time", createFolder(ctx))
			calc := createCalculated(ctx, name)
			Expect(setGroup(ctx, g, free.Key(), calc.Key())).
				To(MatchError(ContainSubstring(free.Name)))
			Expect(exists(ctx, free.Key())).To(BeTrue())
		})

		It("Should let Writer.Apply delete the free index at the new path of a moved "+
			"calculated channel's index", func(ctx SpecContext) {
			g := createFolder(ctx)
			name := UniqueChannelName()
			free := createFree(ctx, name+"_time", g)
			calc := createCalculated(ctx, name)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.NewWriter(tx).Apply(
					ctx,
					calc.Key(),
					channel.NewSetAction(channel.SetPayload{
						Path:  []string{"group"},
						Value: &g.Key,
					}),
				)
				return err
			})).To(Succeed())
			Expect(exists(ctx, free.Key())).To(BeFalse())
			Expect(groupOf(ctx, calc.Index())).To(Equal(&g.Key))
		})
	})

	Describe("Once Heal runs", func() {
		BeforeEach(func(ctx SpecContext) { Expect(svc.Heal(ctx)).To(Succeed()) })

		It("Should move the links that Retargets accepts onto a new channel", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx)
			dead := create(ctx, UniqueChannelName(), g)
			display := hold(ctx, dead.Key())
			binding := bindingHolder{Key: UniqueChannelName(), Channel: dead.Key()}
			Expect(bindings.NewCreate().Entry(&binding).Exec(ctx, db)).To(Succeed())
			del(ctx, dead.Key())
			live := create(ctx, dead.Name, g)
			Expect(held(ctx, display)).To(Equal(live.Key()))
			Expect(gorp.BindValue(bindings.NewRetrieve().
				Where(gorp.MatchKeys[string, *bindingHolder](binding.Key)), &binding).
				Exec(ctx, db)).To(Succeed())
			Expect(binding.Channel).To(Equal(dead.Key()))
			Expect(tombstoneKeys(ctx)).ToNot(ContainElement(dead.Key()))
		})

		It("Should leave the holders that keep accepts on Writer.Heal", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx)
			dead := create(ctx, UniqueChannelName(), g)
			kept := hold(ctx, dead.Key())
			moved := hold(ctx, dead.Key())
			del(ctx, dead.Key())
			live := create(ctx, dead.Name, createFolder(ctx))
			target := gorp.Target{Table: "display", Key: kept}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				w := svc.NewWriter(tx)
				if err := w.SetGroup(ctx, &g.Key, live.Key()); err != nil {
					return err
				}
				return w.Heal(
					ctx,
					func(h gorp.Target) bool { return h == target },
					live.Key(),
				)
			})).To(Succeed())
			Expect(held(ctx, kept)).To(Equal(dead.Key()))
			Expect(held(ctx, moved)).To(Equal(live.Key()))
			Expect(tombstoneKeys(ctx)).ToNot(ContainElement(dead.Key()))
		})

		Describe("Heals", func() {
			It("Should list the heal that a move onto a tombstone path makes", func(
				ctx SpecContext,
			) {
				g := createFolder(ctx)
				dead := create(ctx, UniqueChannelName(), g)
				display := hold(ctx, dead.Key())
				binding := bindingHolder{Key: UniqueChannelName(), Channel: dead.Key()}
				Expect(bindings.NewCreate().Entry(&binding).Exec(ctx, db)).To(Succeed())
				del(ctx, dead.Key())
				live := create(ctx, dead.Name, createFolder(ctx))
				moves := map[channel.Key]*group.Key{live.Key(): &g.Key}
				heals := MustSucceed(svc.Heals(ctx, db, moves, nil))
				Expect(heals).To(HaveLen(1))
				Expect(heals[0].Channel).To(Equal(live.Key()))
				Expect(heals[0].Tombstone.Key).To(Equal(dead.Key()))
				Expect(heals[0].Holders).To(Equal(
					[]gorp.Target{{Table: "display", Key: display}},
				))
				Expect(heals[0].Kept).To(Equal(
					[]gorp.Target{{Table: "binding", Key: binding.Key}},
				))
				moveAndHeal(ctx, g, live.Key())
				Expect(held(ctx, display)).To(Equal(live.Key()))
			})

			It("Should list no heal for a move onto a free path", func(
				ctx SpecContext,
			) {
				live := create(ctx, UniqueChannelName(), createFolder(ctx))
				moves := map[channel.Key]*group.Key{
					live.Key(): new(createFolder(ctx).Key),
				}
				Expect(svc.Heals(ctx, db, moves, nil)).To(BeEmpty())
			})

			It("Should list no heal for a channel that keeps its path", func(
				ctx SpecContext,
			) {
				g := createFolder(ctx)
				dead := create(ctx, UniqueChannelName(), g)
				hold(ctx, dead.Key())
				del(ctx, dead.Key())
				live := create(ctx, UniqueChannelName(), g)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Rename(ctx, live.Key(), dead.Name, false)
				})).To(Succeed())
				moves := map[channel.Key]*group.Key{live.Key(): &g.Key}
				Expect(svc.Heals(ctx, db, moves, nil)).To(BeEmpty())
			})

			It("Should list the heal that a rename onto a tombstone path makes", func(
				ctx SpecContext,
			) {
				g := createFolder(ctx)
				dead := create(ctx, UniqueChannelName(), g)
				display := hold(ctx, dead.Key())
				del(ctx, dead.Key())
				live := create(ctx, UniqueChannelName(), g)
				renames := map[channel.Key]string{live.Key(): dead.Name}
				heals := MustSucceed(svc.Heals(ctx, db, nil, renames))
				Expect(heals).To(HaveLen(1))
				Expect(heals[0].Channel).To(Equal(live.Key()))
				Expect(heals[0].Tombstone.Key).To(Equal(dead.Key()))
				Expect(heals[0].Holders).To(Equal(
					[]gorp.Target{{Table: "display", Key: display}},
				))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					w := svc.NewWriter(tx)
					if err := w.Rename(ctx, live.Key(), dead.Name, false); err != nil {
						return err
					}
					return w.Heal(ctx, nil, live.Key())
				})).To(Succeed())
				Expect(held(ctx, display)).To(Equal(live.Key()))
			})

			It("Should list no heal for a rename onto a free path", func(
				ctx SpecContext,
			) {
				live := create(ctx, UniqueChannelName(), createFolder(ctx))
				renames := map[channel.Key]string{live.Key(): UniqueChannelName()}
				Expect(svc.Heals(ctx, db, nil, renames)).To(BeEmpty())
			})

			It("Should take both the new name and the new folder of a channel", func(
				ctx SpecContext,
			) {
				g := createFolder(ctx)
				dead := create(ctx, UniqueChannelName(), g)
				hold(ctx, dead.Key())
				del(ctx, dead.Key())
				live := create(ctx, UniqueChannelName(), createFolder(ctx))
				moves := map[channel.Key]*group.Key{live.Key(): &g.Key}
				renames := map[channel.Key]string{live.Key(): dead.Name}
				Expect(svc.Heals(ctx, db, moves, nil)).To(BeEmpty())
				Expect(svc.Heals(ctx, db, nil, renames)).To(BeEmpty())
				heals := MustSucceed(svc.Heals(ctx, db, moves, renames))
				Expect(heals).To(HaveLen(1))
				Expect(heals[0].Tombstone.Key).To(Equal(dead.Key()))
			})

			It(
				"Should list the heal of the index that a calculated channel takes along",
				func(ctx SpecContext) {
					g := createFolder(ctx)
					name := UniqueChannelName()
					dead := create(ctx, name+"_time", g)
					display := hold(ctx, dead.Key())
					del(ctx, dead.Key())
					calc := createCalculated(ctx, name)
					Expect(nameOf(ctx, calc.Index())).To(Equal(dead.Name))
					moves := map[channel.Key]*group.Key{calc.Key(): &g.Key}
					heals := MustSucceed(svc.Heals(ctx, db, moves, nil))
					Expect(heals).To(HaveLen(1))
					Expect(heals[0].Channel).To(Equal(calc.Index()))
					Expect(heals[0].Tombstone.Key).To(Equal(dead.Key()))
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						w := svc.NewWriter(tx)
						if err := w.SetGroup(ctx, &g.Key, calc.Key()); err != nil {
							return err
						}
						return w.Heal(ctx, nil, calc.Key(), calc.Index())
					})).To(Succeed())
					Expect(held(ctx, display)).To(Equal(calc.Index()))
				},
			)
		})

		It("Should leave the tombstone of another folder's path", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx)
			other := createFolder(ctx)
			dead := create(ctx, UniqueChannelName(), g)
			display := hold(ctx, dead.Key())
			del(ctx, dead.Key())
			create(ctx, dead.Name, other)
			Expect(held(ctx, display)).To(Equal(dead.Key()))
			Expect(tombstoneKeys(ctx)).To(ContainElement(dead.Key()))
		})

		It("Should leave a tombstone that a plain rename puts a channel on", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx)
			dead := create(ctx, UniqueChannelName(), g)
			display := hold(ctx, dead.Key())
			del(ctx, dead.Key())
			live := create(ctx, UniqueChannelName(), g)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Rename(ctx, live.Key(), dead.Name, false)
			})).To(Succeed())
			Expect(held(ctx, display)).To(Equal(dead.Key()))
			Expect(tombstoneKeys(ctx)).To(ContainElement(dead.Key()))
		})

		It("Should heal a moved channel at a tombstone path on Writer.Heal", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx)
			dead := create(ctx, UniqueChannelName(), g)
			display := hold(ctx, dead.Key())
			del(ctx, dead.Key())
			live := create(ctx, dead.Name, createFolder(ctx))
			moveAndHeal(ctx, g, live.Key())
			Expect(held(ctx, display)).To(Equal(live.Key()))
			Expect(tombstoneKeys(ctx)).ToNot(ContainElement(dead.Key()))
		})

		It("Should refuse a move of a calculated channel's index onto a held free "+
			"index", func(ctx SpecContext) {
			g := createFolder(ctx)
			name := UniqueChannelName()
			free := createFree(ctx, name+"_time", g)
			display := hold(ctx, free.Key())
			calc := createCalculated(ctx, name)
			Expect(nameOf(ctx, calc.Index())).To(Equal(free.Name))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).SetGroup(ctx, &g.Key, calc.Key())
			})).To(MatchError(ContainSubstring(free.Name)))
			Expect(held(ctx, display)).To(Equal(free.Key()))
			Expect(nameOf(ctx, free.Key())).To(Equal(free.Name))
		})

		It(
			"Should not heal a create that retrieves a channel at a tombstone path",
			func(ctx SpecContext) {
				g := createFolder(ctx)
				dead := create(ctx, UniqueChannelName(), g)
				display := hold(ctx, dead.Key())
				del(ctx, dead.Key())
				live := create(ctx, UniqueChannelName(), g)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Rename(ctx, live.Key(), dead.Name, false)
				})).To(Succeed())
				again := channel.Channel{
					Name:     dead.Name,
					Group:    &g.Key,
					DataType: telem.Float32T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).
						Create(ctx, &again, channel.RetrieveIfNameExists())
				})).To(Succeed())
				Expect(again.Key()).To(Equal(live.Key()))
				Expect(held(ctx, display)).To(Equal(dead.Key()))
				Expect(tombstoneKeys(ctx)).To(ContainElement(dead.Key()))
			},
		)
	})
})

var _ = Describe("Heals with name validation off", func() {
	It("Should match a renamed path in its normal form", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
		StartRun(db.Run)
		cfg, _ := serviceConfig(ctx, testutil.NewNode(ctx), db)
		cfg.Retargets = func(id gorp.ReferenceID) bool { return id.Table == "display" }
		cfg.ValidateNames = new(false)
		svc := MustOpen(channel.OpenService(ctx, cfg))
		displays := MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *healHolder]{
			DB:   db,
			Name: "display",
			References: []gorp.Reference[string, *healHolder]{
				holderRef(func(h *healHolder) *channel.Key { return &h.Channel }),
			},
		}))
		Expect(svc.Heal(ctx)).To(Succeed())
		create := func(name string) channel.Channel {
			GinkgoHelper()
			ch := channel.Channel{Name: name, DataType: telem.Float32T, Virtual: true}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			return ch
		}
		base := UniqueChannelName()
		dead := create(base + "_caf\u00e9")
		Expect(displays.NewCreate().
			Entry(&healHolder{Key: UniqueChannelName(), Channel: dead.Key()}).
			Exec(ctx, db)).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Delete(ctx, dead.Key(), false)
		})).To(Succeed())
		live := create(UniqueChannelName())
		renames := map[channel.Key]string{live.Key(): base + "_cafe\u0301"}
		heals := MustSucceed(svc.Heals(ctx, db, nil, renames))
		Expect(heals).To(HaveLen(1))
		Expect(heals[0].Tombstone.Key).To(Equal(dead.Key()))
	})
})

var _ = Describe("Heal across starts", func() {
	It("Should heal a built-in that a failed start declared at a tombstone path", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
		StartRun(db.Run)
		cfg, _ := serviceConfig(ctx, testutil.NewNode(ctx), db)
		cfg.Retargets = func(id gorp.ReferenceID) bool { return id.Table == "display" }
		first := MustSucceed(channel.OpenService(ctx, cfg))
		firstOpen := true
		DeferCleanup(func() {
			if firstOpen {
				Expect(first.Close()).To(Succeed())
			}
		})
		displays := MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *healHolder]{
			DB:   db,
			Name: "display",
			References: []gorp.Reference[string, *healHolder]{
				holderRef(func(h *healHolder) *channel.Key { return &h.Channel }),
			},
		}))
		declare := func(svc *channel.Service) channel.Channel {
			GinkgoHelper()
			ch := channel.Channel{
				Name:     "sy_heal_restart",
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Declare(ctx, &ch)
			})).To(Succeed())
			return ch
		}
		dead := channel.Channel{
			Name:     "sy_heal_restart",
			DataType: telem.Float32T,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return first.NewWriter(tx).Create(ctx, &dead)
		})).To(Succeed())
		display := healHolder{Key: "display", Channel: dead.Key()}
		Expect(displays.NewCreate().Entry(&display).Exec(ctx, db)).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return first.NewWriter(tx).Delete(ctx, dead.Key(), false)
		})).To(Succeed())
		builtin := declare(first)
		// The start fails before Heal runs.
		firstOpen = false
		Expect(first.Close()).To(Succeed())
		second := MustOpen(channel.OpenService(ctx, cfg))
		Expect(declare(second).Key()).To(Equal(builtin.Key()))
		Expect(second.Heal(ctx)).To(Succeed())
		Expect(gorp.BindValue(displays.NewRetrieve().
			Where(gorp.MatchKeys[string, *healHolder](display.Key)), &display).
			Exec(ctx, db)).To(Succeed())
		Expect(display.Channel).To(Equal(builtin.Key()))
	})
})
