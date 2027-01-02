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
	"maps"
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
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

// toFolder moves a channel to the folder g.
func toFolder(g *group.Key) func(channel.Channel) channel.Channel {
	return func(c channel.Channel) channel.Channel {
		c.Group = g
		return c
	}
}

// toName renames a channel to name.
func toName(name string) func(channel.Channel) channel.Channel {
	return func(c channel.Channel) channel.Channel {
		c.Name = name
		return c
	}
}

// openDisplays opens the display table of holders of channels.
func openDisplays(ctx context.Context, db *gorp.DB) *gorp.Table[string, *healHolder] {
	GinkgoHelper()
	return MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *healHolder]{
		DB:   db,
		Name: "display",
		// The specs hold channels of several projects.
		LinksAnyOwner: true,
		References: []gorp.Reference[string, *healHolder]{
			holderRef(func(h *healHolder) *channel.Key { return &h.Channel }),
		},
	}))
}

// openBindings opens the binding table of holders of channels.
func openBindings(
	ctx context.Context,
	db *gorp.DB,
) *gorp.Table[string, *bindingHolder] {
	GinkgoHelper()
	return MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *bindingHolder]{
		DB:   db,
		Name: "binding",
		References: []gorp.Reference[string, *bindingHolder]{
			holderRef(func(h *bindingHolder) *channel.Key { return &h.Channel }),
		},
	}))
}

// holderRef returns the weak, retargetable link of an E to the channel that ch points
// at.
func holderRef[E gorp.Entry[string]](
	ch func(E) *channel.Key,
) *gorp.KeyReference[string, E, channel.Key] {
	type config = gorp.KeyReferenceConfig[string, E, channel.Key]
	return gorp.NewKeyReference(config{
		Name:     "channel",
		Table:    "channel",
		OnDelete: gorp.Weak,
		Kind:     gorp.Use,
		Targets:  func(h E) []channel.Key { return []channel.Key{*ch(h)} },
		Retarget: func(
			_ context.Context,
			_ gorp.Tx,
			h E,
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
		// onLabels gets the labels that the UnitsChanged hook of svc gets.
		onLabels func(
			context.Context,
			gorp.Tx,
			map[channel.Key]channel.UnitChange,
			func(gorp.Target) bool,
		) error
		// moved is the moves that the UnitsChanged hook of svc got.
		moved []channel.UnitChange
	)
	BeforeEach(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		// The holders have no generated codec, so the store encodes with msgpack.
		db = DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
		StartRun(db.Run)
		var cfg channel.ServiceConfig
		cfg, groupSvc = serviceConfig(ctx, testutil.NewNode(ctx), db)
		cfg.Retargets = func(id gorp.ReferenceID) bool { return id.Table == "display" }
		onLabels = nil
		moved = nil
		cfg.UnitsChanged = func(
			ctx context.Context,
			tx gorp.Tx,
			changes map[channel.Key]channel.UnitChange,
			keep func(gorp.Target) bool,
		) error {
			labels := maps.Clone(changes)
			for key, change := range changes {
				if change.Moved {
					moved = append(moved, change)
					delete(labels, key)
				}
			}
			if onLabels == nil || len(labels) == 0 {
				return nil
			}
			return onLabels(ctx, tx, labels, keep)
		}
		svc = MustOpen(channel.OpenService(ctx, cfg))
		displays = openDisplays(ctx, db)
		bindings = openBindings(ctx, db)
	})

	createFolder := func(ctx SpecContext) group.Group {
		GinkgoHelper()
		return CreateFolder(ctx, db, groupSvc, UniqueChannelName())
	}
	create := func(ctx SpecContext, name string, g group.Group) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     name,
			Group:    &g.Key,
			DataType: telem.Float32T,
			Virtual:  true,
		}
		Create(ctx, db, svc, &ch)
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

	It("Should list no heal before Heal runs", func(ctx SpecContext) {
		g := createFolder(ctx)
		dead := create(ctx, UniqueChannelName(), g)
		hold(ctx, dead.Key())
		del(ctx, dead.Key())
		live := create(ctx, dead.Name, createFolder(ctx))
		keys := []channel.Key{live.Key()}
		Expect(svc.Heals(ctx, db, keys, toFolder(&g.Key))).To(BeEmpty())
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
		func(ctx SpecContext, key channel.Key) {
			dead := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Create(ctx, db, svc, &dead)
			display := hold(ctx, dead.Key())
			del(ctx, dead.Key())
			builtin := channel.Channel{
				Name:     dead.Name,
				DataType: telem.Float32T,
				Virtual:  true,
				RawKey:   key,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Declare(ctx, &builtin)
			})).To(Succeed())
			Expect(builtin.Key().Free()).To(Equal(key == channel.FreeKey))
			Expect(held(ctx, display)).To(Equal(dead.Key()))
			Expect(svc.Heal(ctx)).To(Succeed())
			Expect(held(ctx, display)).To(Equal(builtin.Key()))
			Expect(tombstoneKeys(ctx)).ToNot(ContainElement(dead.Key()))
		},
		Entry("leased to the host", channel.Key(0)),
		Entry("free, as the signal channels are", channel.FreeKey),
	)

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

		Describe("The first unit of a deleted channel", func() {
			type (
				units  = map[channel.UnitKey]string
				labels = map[channel.Key]channel.UnitChange
				healed = map[channel.UnitKey]channel.UnitKey
			)
			const (
				laterPSI = channel.UnitKey(33329)
				ignored  = channel.UnitKey(telem.UnknownUnit)
			)
			var (
				seen []labels
				kept []gorp.Target
				g    group.Group
			)
			BeforeEach(func(ctx SpecContext) {
				seen, kept = nil, nil
				g = createFolder(ctx)
				onLabels = func(
					ctx context.Context,
					tx gorp.Tx,
					given labels,
					keep func(gorp.Target) bool,
				) error {
					GinkgoHelper()
					seen = append(seen, given)
					var using []healHolder
					if err := gorp.BindValues(displays.NewRetrieve(), &using).
						Exec(ctx, tx); err != nil {
						return err
					}
					for _, h := range using {
						// The links move after the hook.
						Expect(given).To(HaveKey(h.Channel))
						target := gorp.Target{Table: "display", Key: h.Key}
						if keep != nil && keep(target) {
							kept = append(kept, target)
						}
					}
					return nil
				}
			})
			createWith := func(
				ctx context.Context,
				name string,
				in group.Group,
				has units,
			) (channel.Channel, error) {
				ch := channel.Channel{
					Name:     name,
					Group:    &in.Key,
					DataType: telem.Float32T,
					Virtual:  true,
					Units:    has,
				}
				if err := db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &ch)
				}); err != nil {
					return channel.Channel{}, err
				}
				return ch, nil
			}
			// deleteHeld returns a deleted channel with units, and the display that
			// holds it.
			deleteHeld := func(ctx SpecContext, has units) (channel.Channel, string) {
				GinkgoHelper()
				dead := MustSucceed(createWith(ctx, UniqueChannelName(), g, has))
				display := hold(ctx, dead.Key())
				del(ctx, dead.Key())
				return dead, display
			}

			DescribeTable("Should come from the new channel at its path", func(
				ctx SpecContext,
				before units,
			) {
				dead, display := deleteHeld(ctx, before)
				live := MustSucceed(createWith(ctx, dead.Name, g, units{0: "psi"}))
				Expect(seen).To(Equal([]labels{{dead.Key(): {New: "psi"}}}))
				Expect(held(ctx, display)).To(Equal(live.Key()))
			},
				Entry("when the deleted channel never had a unit", nil),
				Entry("when nobody knows the unit that it had", units{0: ""}),
			)

			DescribeTable("Should stay out of the hook", func(
				ctx SpecContext,
				before, after units,
			) {
				dead, display := deleteHeld(ctx, before)
				live := MustSucceed(createWith(ctx, dead.Name, g, after))
				Expect(seen).To(BeEmpty())
				Expect(held(ctx, display)).To(Equal(live.Key()))
			},
				Entry("when the deleted channel had a unit",
					units{0: "psi"}, units{0: "bar"}),
				Entry("when the new channel has none", nil, nil),
			)

			DescribeTable("Should name the units of the new channel at its path", func(
				ctx SpecContext,
				before, after, stored units,
				move channel.UnitChange,
			) {
				dead, _ := deleteHeld(ctx, before)
				live := MustSucceed(createWith(ctx, dead.Name, g, after))
				Expect(moved).To(Equal([]channel.UnitChange{move}))
				Expect(live.Units).To(Equal(stored))
				Expect(svc.NewRetrieve().
					Where(channel.MatchKeys(live.Key())).
					Entry(&live).
					Exec(ctx, db)).To(Succeed())
				Expect(live.Unit).To(BeZero())
				Expect(live.Units).To(Equal(stored))
			},
				Entry(
					"when it is in the same unit",
					units{0: "psi"},
					units{0: "psi"},
					units{0: "psi"},
					channel.UnitChange{
						Moved:  true,
						Old:    "psi",
						New:    "psi",
						Healed: healed{0: 0},
					},
				),
				Entry("when it is in another unit",
					units{0: "psi"}, units{0: "bar"}, units{0: "bar", laterPSI: "psi"},
					channel.UnitChange{
						Moved: true, Key: laterPSI,
						Old:    "psi",
						New:    "bar",
						Healed: healed{0: laterPSI},
					}),
				Entry("when nobody knows its unit", units{0: "psi"}, nil, nil,
					channel.UnitChange{Moved: true, Healed: healed{0: ignored}}),
				Entry("when samples of the deleted one had a unit that nobody knows",
					units{0: "bar", 7: "", 8: "psi"},
					units{0: "bar"},
					units{0: "bar", laterPSI: "psi"},
					channel.UnitChange{
						Moved: true, Old: "bar", New: "bar",
						Healed: healed{0: 0, 7: ignored, 8: laterPSI},
					}),
			)

			It("Should leave the holders that keep accepts", func(ctx SpecContext) {
				dead, display := deleteHeld(ctx, nil)
				live := MustSucceed(
					createWith(ctx, dead.Name, createFolder(ctx), units{0: "psi"}),
				)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					w := svc.NewWriter(tx)
					if err := w.SetGroup(ctx, &g.Key, live.Key()); err != nil {
						return err
					}
					return w.Heal(
						ctx, func(gorp.Target) bool { return true }, live.Key(),
					)
				})).To(Succeed())
				Expect(seen).To(Equal([]labels{{dead.Key(): {New: "psi"}}}))
				Expect(kept).To(Equal(
					[]gorp.Target{{Table: "display", Key: display}},
				))
				Expect(held(ctx, display)).To(Equal(dead.Key()))
			})

			It("Should fail the create when the hook fails", func(ctx SpecContext) {
				dead, display := deleteHeld(ctx, nil)
				onLabels = func(
					context.Context, gorp.Tx, labels, func(gorp.Target) bool,
				) error {
					return errors.New("hook failed")
				}
				Expect(createWith(ctx, dead.Name, g, units{0: "psi"})).Error().
					To(MatchError("hook failed"))
				Expect(held(ctx, display)).To(Equal(dead.Key()))
				Expect(tombstoneKeys(ctx)).To(ContainElement(dead.Key()))
			})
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
				keys := []channel.Key{live.Key()}
				heals := MustSucceed(svc.Heals(ctx, db, keys, toFolder(&g.Key)))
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
				keys, to := []channel.Key{live.Key()}, createFolder(ctx)
				Expect(svc.Heals(ctx, db, keys, toFolder(&to.Key))).To(BeEmpty())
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
				keys := []channel.Key{live.Key()}
				Expect(svc.Heals(ctx, db, keys, toFolder(&g.Key))).To(BeEmpty())
			})

			It("Should list the heal that a rename onto a tombstone path makes", func(
				ctx SpecContext,
			) {
				g := createFolder(ctx)
				dead := create(ctx, UniqueChannelName(), g)
				display := hold(ctx, dead.Key())
				del(ctx, dead.Key())
				live := create(ctx, UniqueChannelName(), g)
				keys := []channel.Key{live.Key()}
				heals := MustSucceed(svc.Heals(ctx, db, keys, toName(dead.Name)))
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

			It("Should list the heal that a move to the top of a tier makes", func(
				ctx SpecContext,
			) {
				tier := uuid.New()
				toTop := func(p *project.Key) func(channel.Channel) channel.Channel {
					return func(c channel.Channel) channel.Channel {
						c.Group, c.Project = nil, p
						return c
					}
				}
				dead := create(ctx, UniqueChannelName(), createFolder(ctx))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).MoveToTop(ctx, nil, dead.Key())
				})).To(Succeed())
				hold(ctx, dead.Key())
				del(ctx, dead.Key())
				keys := []channel.Key{create(ctx, dead.Name, createFolder(ctx)).Key()}
				Expect(svc.Heals(ctx, db, keys, toTop(&tier))).To(BeEmpty())
				heals := MustSucceed(svc.Heals(ctx, db, keys, toTop(nil)))
				Expect(heals).To(HaveLen(1))
				Expect(heals[0].Tombstone.Key).To(Equal(dead.Key()))
			})

			It("Should list no heal for a rename onto a free path", func(
				ctx SpecContext,
			) {
				live := create(ctx, UniqueChannelName(), createFolder(ctx))
				keys := []channel.Key{live.Key()}
				Expect(svc.Heals(ctx, db, keys, toName(UniqueChannelName()))).
					To(BeEmpty())
			})

			It("Should take both the new name and the new folder of a channel", func(
				ctx SpecContext,
			) {
				g := createFolder(ctx)
				dead := create(ctx, UniqueChannelName(), g)
				hold(ctx, dead.Key())
				del(ctx, dead.Key())
				live := create(ctx, UniqueChannelName(), createFolder(ctx))
				keys := []channel.Key{live.Key()}
				moved, named := toFolder(&g.Key), toName(dead.Name)
				Expect(svc.Heals(ctx, db, keys, moved)).To(BeEmpty())
				Expect(svc.Heals(ctx, db, keys, named)).To(BeEmpty())
				heals := MustSucceed(svc.Heals(
					ctx,
					db,
					keys,
					func(c channel.Channel) channel.Channel { return moved(named(c)) },
				))
				Expect(heals).To(HaveLen(1))
				Expect(heals[0].Tombstone.Key).To(Equal(dead.Key()))
			})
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

		It("Should leave the tombstone of a path in a project", func(ctx SpecContext) {
			projects := MustOpen(project.OpenService(
				ctx, project.ServiceConfig{DB: db},
			))
			stand3 := project.Project{Name: "stand_3"}
			g := group.Group{Name: UniqueChannelName(), Scope: resource.TypeChannel}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := projects.NewWriter(tx).Create(ctx, &stand3); err != nil {
					return err
				}
				g.Parent = new(project.ResourceID(stand3.Key))
				return groupSvc.NewWriter(tx).Create(ctx, &g)
			})).To(Succeed())
			dead := create(ctx, UniqueChannelName(), g)
			display := hold(ctx, dead.Key())
			del(ctx, dead.Key())
			live := channel.Channel{
				Name: dead.Name, DataType: telem.Float32T, Virtual: true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				w := svc.NewWriter(tx)
				if err := w.MoveTombstones(
					ctx, map[group.Key]*group.Key{g.Key: nil},
				); err != nil {
					return err
				}
				return w.Create(ctx, &live)
			})).To(Succeed())
			Expect(held(ctx, display)).To(Equal(dead.Key()))
			Expect(tombstoneKeys(ctx)).To(ContainElement(dead.Key()))
		})

		It("Should heal a path at the top of a project in that project only", func(
			ctx SpecContext,
		) {
			projects := MustOpen(project.OpenService(
				ctx, project.ServiceConfig{DB: db},
			))
			stand3 := project.Project{Name: "stand_3"}
			stand4 := project.Project{Name: "stand_4"}
			name := UniqueChannelName()
			in := func(p project.Project) channel.Channel {
				return channel.Channel{
					Name:     name,
					DataType: telem.Float32T,
					Virtual:  true,
					Project:  &p.Key,
				}
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				w := projects.NewWriter(tx)
				if err := w.Create(ctx, &stand3); err != nil {
					return err
				}
				return w.Create(ctx, &stand4)
			})).To(Succeed())
			dead := in(stand3)
			add := func(ch *channel.Channel) error {
				return db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, ch)
				})
			}
			Expect(add(&dead)).To(Succeed())
			display := hold(ctx, dead.Key())
			del(ctx, dead.Key())
			other := in(stand4)
			Expect(add(&other)).To(Succeed())
			Expect(held(ctx, display)).To(Equal(dead.Key()))
			live := in(stand3)
			Expect(add(&live)).To(Succeed())
			Expect(held(ctx, display)).To(Equal(live.Key()))
			Expect(tombstoneKeys(ctx)).ToNot(ContainElement(dead.Key()))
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
		svc := MustOpen(channel.OpenService(ctx, cfg))
		displays := openDisplays(ctx, db)
		Expect(svc.Heal(ctx)).To(Succeed())
		create := func(name string) channel.Channel {
			GinkgoHelper()
			ch := channel.Channel{Name: name, DataType: telem.Float32T, Virtual: true}
			Create(ctx, db, svc, &ch)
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
		keys := []channel.Key{live.Key()}
		heals := MustSucceed(svc.Heals(ctx, db, keys, toName(base+"_cafe\u0301")))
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
		displays := openDisplays(ctx, db)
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
