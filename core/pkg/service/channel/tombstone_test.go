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
	"bytes"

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
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

// displayHolder holds a channel through a weak link, as a schematic symbol does.
type displayHolder struct {
	Key     string
	Channel channel.Key
}

func (h displayHolder) GorpKey() string { return h.Key }

var _ = Describe("Tombstone", Ordered, func() {
	var (
		db       *gorp.DB
		svc      *channel.Service
		groupSvc *group.Service
		holders  *gorp.Table[string, *displayHolder]
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		// The holder has no generated codec, so the store encodes with msgpack.
		db = DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
		StartRun(db.Run)
		var cfg channel.ServiceConfig
		cfg, groupSvc = serviceConfig(ctx, testutil.NewNode(ctx), db)
		svc = MustOpen(channel.OpenService(ctx, cfg))
		holders = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *displayHolder]{
			DB:   db,
			Name: "display_holder",
			// The specs hold channels of several projects.
			LinksAnyOwner: true,
			References: []gorp.Reference[string, *displayHolder]{
				gorp.NewKeyReference(
					gorp.KeyReferenceConfig[string, *displayHolder, channel.Key]{
						Name:     "channel",
						Table:    "channel",
						OnDelete: gorp.Weak,
						Kind:     gorp.Use,
						Targets: func(h *displayHolder) []channel.Key {
							return []channel.Key{h.Channel}
						},
					},
				),
			},
		}))
	})

	createFolder := func(ctx SpecContext) group.Group {
		GinkgoHelper()
		return CreateFolder(ctx, db, groupSvc, UniqueChannelName())
	}
	create := func(ctx SpecContext, ch channel.Channel) channel.Channel {
		GinkgoHelper()
		if ch.Handle == "" {
			ch.Handle = UniqueChannelName()
		}
		ch.DataType, ch.Virtual = telem.Float32T, true
		Create(ctx, db, svc, &ch)
		return ch
	}
	hold := func(ctx SpecContext, k channel.Key) {
		GinkgoHelper()
		Expect(holders.NewCreate().
			Entry(&displayHolder{Key: UniqueChannelName(), Channel: k}).
			Exec(ctx, db)).To(Succeed())
	}
	del := func(ctx SpecContext, k channel.Key) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Delete(ctx, k, false)
		})).To(Succeed())
	}
	tombstoneOf := func(ctx SpecContext, k channel.Key) (channel.Tombstone, bool) {
		GinkgoHelper()
		var tombstones []channel.Tombstone
		Expect(
			gorp.BindValues(gorp.NewRetrieve[channel.Key, *channel.Tombstone](), &tombstones).
				Exec(ctx, db),
		).To(Succeed())
		for _, t := range tombstones {
			if t.Key == k {
				return t, true
			}
		}
		return channel.Tombstone{}, false
	}
	// deleteHeld creates ch, holds it in a display, deletes it, and returns it.
	deleteHeld := func(ctx SpecContext, ch channel.Channel) channel.Channel {
		GinkgoHelper()
		ch = create(ctx, ch)
		hold(ctx, ch.Key())
		del(ctx, ch.Key())
		return ch
	}

	It("Should keep the path of a deleted channel that a display holds", func(
		ctx SpecContext,
	) {
		g := createFolder(ctx)
		ch := deleteHeld(ctx, channel.Channel{Group: &g.Key})
		t := MustBeOK(tombstoneOf(ctx, ch.Key()))
		Expect(t.Handle).To(Equal(ch.Handle))
		Expect(t.Group).To(Equal(&g.Key))
	})

	DescribeTable("Should keep whether the deleted channel had a unit", func(
		ctx SpecContext,
		ch channel.Channel,
		expected bool,
	) {
		ch = deleteHeld(ctx, ch)
		Expect(MustBeOK(tombstoneOf(ctx, ch.Key())).Labeled).To(Equal(expected))
	},
		Entry("for no unit", channel.Channel{}, false),
		Entry("for a unit", channel.Channel{
			Units: map[channel.UnitKey]string{0: "psi"},
		}, true),
		Entry("for a unit, then none", channel.Channel{
			Unit: 1, Units: map[channel.UnitKey]string{0: "psi", 1: ""},
		}, true),
		Entry("for a unit that nobody knows", channel.Channel{
			Units: map[channel.UnitKey]string{0: ""},
		}, false),
	)

	It("Should keep no path of a deleted channel that nothing holds", func(
		ctx SpecContext,
	) {
		ch := create(ctx, channel.Channel{})
		del(ctx, ch.Key())
		_, ok := tombstoneOf(ctx, ch.Key())
		Expect(ok).To(BeFalse())
	})

	Describe("A channel that takes the path of a tombstone", func() {
		It("Should leave the tombstone waiting on a create", func(ctx SpecContext) {
			g := createFolder(ctx)
			dead := deleteHeld(ctx, channel.Channel{Group: &g.Key})
			create(ctx, channel.Channel{Handle: dead.Handle, Group: &g.Key})
			MustBeOK(tombstoneOf(ctx, dead.Key()))
		})

		It("Should leave the tombstone waiting on a rename", func(ctx SpecContext) {
			dead := deleteHeld(ctx, channel.Channel{})
			ch := create(ctx, channel.Channel{})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).ChangeHandle(ctx, ch.Key(), dead.Handle, false)
			})).To(Succeed())
			MustBeOK(tombstoneOf(ctx, dead.Key()))
		})

		It("Should leave the tombstone waiting on a move", func(ctx SpecContext) {
			g := createFolder(ctx)
			dead := deleteHeld(ctx, channel.Channel{Group: &g.Key})
			ch := create(ctx, channel.Channel{Handle: dead.Handle})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).SetGroup(ctx, &g.Key, ch.Key())
			})).To(Succeed())
			MustBeOK(tombstoneOf(ctx, dead.Key()))
		})

		It(
			"Should replace the waiting tombstone when a display holds the channel",
			func(
				ctx SpecContext,
			) {
				g := createFolder(ctx)
				dead := deleteHeld(ctx, channel.Channel{Group: &g.Key})
				live := deleteHeld(
					ctx,
					channel.Channel{Handle: dead.Handle, Group: &g.Key},
				)
				_, ok := tombstoneOf(ctx, dead.Key())
				Expect(ok).To(BeFalse())
				t := MustBeOK(tombstoneOf(ctx, live.Key()))
				Expect(t.Handle).To(Equal(dead.Handle))
				Expect(t.Group).To(Equal(&g.Key))
			},
		)

		It("Should leave the waiting tombstone when nothing holds the channel", func(
			ctx SpecContext,
		) {
			dead := deleteHeld(ctx, channel.Channel{})
			live := create(ctx, channel.Channel{Handle: dead.Handle})
			del(ctx, live.Key())
			MustBeOK(tombstoneOf(ctx, dead.Key()))
			_, ok := tombstoneOf(ctx, live.Key())
			Expect(ok).To(BeFalse())
		})
	})

	Describe("DeleteTombstones", func() {
		It("Should delete the tombstones of a folder so the folder can go", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx)
			other := createFolder(ctx)
			dead := deleteHeld(ctx, channel.Channel{Group: &g.Key})
			kept := deleteHeld(ctx, channel.Channel{Group: &other.Key})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groupSvc.NewWriter(tx).Delete(ctx, g.Key)
			})).To(MatchError(validate.ErrValidation))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := svc.NewWriter(tx).DeleteTombstones(ctx, g.Key); err != nil {
					return err
				}
				return groupSvc.NewWriter(tx).Delete(ctx, g.Key)
			})).To(Succeed())
			_, ok := tombstoneOf(ctx, dead.Key())
			Expect(ok).To(BeFalse())
			MustBeOK(tombstoneOf(ctx, kept.Key()))
		})
	})

	Describe("WithoutTombstones", func() {
		It("Should split the effects of a delete from those on tombstones", func() {
			dead := channel.Key(65543)
			effect := func(table, key string) gorp.DeleteEffect {
				return gorp.DeleteEffect{Holder: gorp.Target{Table: table, Key: key}}
			}
			folder := effect("group", "pressure")
			live := effect("channel", dead.String())
			rest, keys := MustSucceed2(channel.WithoutTombstones([]gorp.DeleteEffect{
				folder, effect("channel_tombstone", dead.String()), live,
			}))
			Expect(rest).To(Equal([]gorp.DeleteEffect{folder, live}))
			Expect(keys).To(ConsistOf(dead))
		})

		It("Should fail on a tombstone with a key that is not a channel key", func() {
			rest, keys, err := channel.WithoutTombstones([]gorp.DeleteEffect{{
				Holder: gorp.Target{Table: "channel_tombstone", Key: "pressure"},
			}})
			Expect(err).To(MatchError(ContainSubstring("pressure")))
			Expect(rest).To(BeNil())
			Expect(keys).To(BeNil())
		})
	})

	Describe("Tombstones", func() {
		It("Should return the tombstones of the named folders only", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx)
			other := createFolder(ctx)
			dead := deleteHeld(ctx, channel.Channel{Group: &g.Key})
			deleteHeld(ctx, channel.Channel{Group: &other.Key})
			Expect(MustSucceed(svc.Tombstones(ctx, db, g.Key))).To(ConsistOf(
				HaveField("Key", dead.Key()),
			))
		})
	})

	Describe("TombstonesOf", func() {
		It("Should return the tombstones of the named deleted channels only", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx)
			dead := deleteHeld(ctx, channel.Channel{Group: &g.Key})
			deleteHeld(ctx, channel.Channel{Group: &g.Key})
			Expect(MustSucceed(svc.TombstonesOf(ctx, db, dead.Key()))).To(ConsistOf(
				SatisfyAll(HaveField("Key", dead.Key()), HaveField("Group", &g.Key)),
			))
		})

		It("Should fail with not found for a channel with no tombstone", func(
			ctx SpecContext,
		) {
			live := create(ctx, channel.Channel{})
			Expect(svc.TombstonesOf(ctx, db, live.Key())).Error().
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("MoveTombstones", func() {
		keysOf := func(ts []channel.Tombstone) channel.Keys {
			keys := make(channel.Keys, len(ts))
			for i, t := range ts {
				keys[i] = t.Key
			}
			return keys
		}
		move := func(ctx SpecContext, moves map[group.Key]*group.Key) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).MoveTombstones(ctx, moves)
			})).To(Succeed())
		}

		It("Should move tombstones and drop the ones whose new paths are taken", func(
			ctx SpecContext,
		) {
			from, to := createFolder(ctx), createFolder(ctx)
			moved := deleteHeld(ctx, channel.Channel{Group: &from.Key})
			byChannel := deleteHeld(ctx, channel.Channel{Group: &from.Key})
			create(ctx, channel.Channel{Handle: byChannel.Handle, Group: &to.Key})
			name := UniqueChannelName()
			kept := deleteHeld(ctx, channel.Channel{Handle: name, Group: &to.Key})
			byTombstone := deleteHeld(
				ctx,
				channel.Channel{Handle: name, Group: &from.Key},
			)
			moves := map[group.Key]*group.Key{from.Key: &to.Key}
			Expect(keysOf(MustSucceed(svc.DroppedTombstones(ctx, db, moves)))).
				To(ConsistOf(byChannel.Key(), byTombstone.Key()))
			move(ctx, moves)
			Expect(MustBeOK(tombstoneOf(ctx, moved.Key())).Group).To(Equal(&to.Key))
			Expect(MustBeOK(tombstoneOf(ctx, kept.Key())).Group).To(Equal(&to.Key))
			_, ok := tombstoneOf(ctx, byChannel.Key())
			Expect(ok).To(BeFalse())
			_, ok = tombstoneOf(ctx, byTombstone.Key())
			Expect(ok).To(BeFalse())
		})

		It("Should move a tombstone out of any folder for nil", func(ctx SpecContext) {
			from := createFolder(ctx)
			dead := deleteHeld(ctx, channel.Channel{Group: &from.Key})
			move(ctx, map[group.Key]*group.Key{from.Key: nil})
			Expect(MustBeOK(tombstoneOf(ctx, dead.Key())).Group).To(BeNil())
		})

		Context("Folders in a project", func() {
			var projects *project.Service
			BeforeAll(func(ctx SpecContext) {
				ShouldNotLeakGoroutines()
				projects = MustOpen(project.OpenService(
					ctx, project.ServiceConfig{DB: db},
				))
			})
			createProject := func(ctx SpecContext) project.Key {
				GinkgoHelper()
				p := project.Project{Name: UniqueChannelName()}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return projects.NewWriter(tx).Create(ctx, &p)
				})).To(Succeed())
				return p.Key
			}
			// deleteIn deletes a held channel named name in a new folder at the top of
			// a project, or in one below it when nested.
			deleteIn := func(
				ctx SpecContext,
				p project.Key,
				name string,
				nested bool,
			) (group.Key, channel.Key) {
				GinkgoHelper()
				g := group.Group{
					Name:   UniqueChannelName(),
					Scope:  resource.TypeChannel,
					Parent: new(project.ResourceID(p)),
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					w := groupSvc.NewWriter(tx)
					if err := w.Create(ctx, &g); err != nil || !nested {
						return err
					}
					g = group.Group{
						Name:   UniqueChannelName(),
						Scope:  resource.TypeChannel,
						Parent: new(g.ResourceID()),
					}
					return w.Create(ctx, &g)
				})).To(Succeed())
				dead := deleteHeld(ctx, channel.Channel{Handle: name, Group: &g.Key})
				return g.Key, dead.Key()
			}

			DescribeTable("Should move a tombstone to the top of its project for nil",
				func(ctx SpecContext, nested bool) {
					stand3 := createProject(ctx)
					name := UniqueChannelName()
					from, dead := deleteIn(ctx, stand3, name, nested)
					move(ctx, map[group.Key]*group.Key{from: nil})
					Expect(MustBeOK(tombstoneOf(ctx, dead))).To(Equal(channel.Tombstone{
						Key: dead, Handle: name, Project: &stand3,
					}))
				},
				Entry("out of a folder at the top of the project", false),
				Entry("out of a folder in another folder", true),
			)

			It("Should keep one tombstone of a name at the top of each tier", func(
				ctx SpecContext,
			) {
				stand3, stand4 := createProject(ctx), createProject(ctx)
				name := UniqueChannelName()
				first, firstDead := deleteIn(ctx, stand3, name, false)
				second, secondDead := deleteIn(ctx, stand4, name, false)
				inGlobal := deleteHeld(ctx, channel.Channel{Handle: name})
				moves := map[group.Key]*group.Key{first: nil, second: nil}
				Expect(svc.DroppedTombstones(ctx, db, moves)).To(BeEmpty())
				move(ctx, moves)
				Expect(MustBeOK(tombstoneOf(ctx, firstDead)).Project).
					To(HaveValue(Equal(stand3)))
				Expect(MustBeOK(tombstoneOf(ctx, secondDead)).Project).
					To(HaveValue(Equal(stand4)))
				Expect(MustBeOK(tombstoneOf(ctx, inGlobal.Key())).Project).To(BeNil())
				third, thirdDead := deleteIn(ctx, stand3, name, false)
				Expect(keysOf(MustSucceed(svc.DroppedTombstones(
					ctx, db, map[group.Key]*group.Key{third: nil},
				)))).To(ConsistOf(thirdDead))
			})

			It("Should keep the project of a channel deleted from its top", func(
				ctx SpecContext,
			) {
				stand3 := createProject(ctx)
				name := UniqueChannelName()
				dead := deleteHeld(ctx, channel.Channel{Handle: name, Project: &stand3})
				inGlobal := deleteHeld(ctx, channel.Channel{Handle: name})
				Expect(MustBeOK(tombstoneOf(ctx, dead.Key()))).
					To(Equal(channel.Tombstone{
						Key: dead.Key(), Handle: name, Project: &stand3,
					}))
				Expect(MustBeOK(tombstoneOf(ctx, inGlobal.Key())).Project).To(BeNil())
				again := deleteHeld(
					ctx,
					channel.Channel{Handle: name, Project: &stand3},
				)
				MustBeOK(tombstoneOf(ctx, again.Key()))
				_, ok := tombstoneOf(ctx, dead.Key())
				Expect(ok).To(BeFalse())
				MustBeOK(tombstoneOf(ctx, inGlobal.Key()))
			})

			It("Should name only the folder of a channel deleted from one", func(
				ctx SpecContext,
			) {
				stand3 := createProject(ctx)
				from, dead := deleteIn(ctx, stand3, UniqueChannelName(), false)
				stone := MustBeOK(tombstoneOf(ctx, dead))
				Expect(stone.Group).To(HaveValue(Equal(from)))
				Expect(stone.Project).To(BeNil())
			})

			It("Should delete the tombstones at the top of a project with it", func(
				ctx SpecContext,
			) {
				stand3 := createProject(ctx)
				name := UniqueChannelName()
				from, dead := deleteIn(ctx, stand3, name, false)
				kept := deleteHeld(ctx, channel.Channel{Handle: name})
				move(ctx, map[group.Key]*group.Key{from: nil})
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return projects.NewWriter(tx).Delete(ctx, stand3)
				})).To(Succeed())
				_, ok := tombstoneOf(ctx, dead)
				Expect(ok).To(BeFalse())
				MustBeOK(tombstoneOf(ctx, kept.Key()))
			})
		})

		It("Should count a channel in a moved folder at the folder it moves to", func(
			ctx SpecContext,
		) {
			a, b, to := createFolder(ctx), createFolder(ctx), createFolder(ctx)
			dead := deleteHeld(ctx, channel.Channel{Group: &b.Key})
			create(ctx, channel.Channel{Handle: dead.Handle, Group: &a.Key})
			moves := map[group.Key]*group.Key{a.Key: &to.Key, b.Key: &to.Key}
			Expect(keysOf(MustSucceed(svc.DroppedTombstones(ctx, db, moves)))).
				To(ConsistOf(dead.Key()))
		})

		It("Should drop the later folder's tombstone when two take one path", func(
			ctx SpecContext,
		) {
			a, b, to := createFolder(ctx), createFolder(ctx), createFolder(ctx)
			name := UniqueChannelName()
			earlier := deleteHeld(ctx, channel.Channel{Handle: name, Group: &a.Key})
			later := deleteHeld(ctx, channel.Channel{Handle: name, Group: &b.Key})
			if bytes.Compare(b.Key[:], a.Key[:]) < 0 {
				earlier, later = later, earlier
			}
			moves := map[group.Key]*group.Key{a.Key: &to.Key, b.Key: &to.Key}
			Expect(keysOf(MustSucceed(svc.DroppedTombstones(ctx, db, moves)))).
				To(ConsistOf(later.Key()))
			move(ctx, moves)
			Expect(MustBeOK(tombstoneOf(ctx, earlier.Key())).Group).To(Equal(&to.Key))
			_, ok := tombstoneOf(ctx, later.Key())
			Expect(ok).To(BeFalse())
		})
	})

	Describe("Replaced", func() {
		// replaced plans the delete of a channel at the path of a tombstone and returns
		// the tombstones that the delete replaces.
		replaced := func(ctx SpecContext, live channel.Channel) []channel.Tombstone {
			GinkgoHelper()
			_, effects := MustSucceed2(
				svc.PlanDelete(ctx, db, channel.Keys{live.Key()}),
			)
			return MustSucceed(svc.Replaced(
				ctx,
				db,
				[]channel.Channel{live},
				effects.Weak,
			))
		}

		It("Should return the tombstone at the path of a held channel that it deletes",
			func(ctx SpecContext) {
				g := createFolder(ctx)
				dead := deleteHeld(ctx, channel.Channel{Group: &g.Key})
				live := create(ctx, channel.Channel{Handle: dead.Handle, Group: &g.Key})
				hold(ctx, live.Key())
				Expect(replaced(ctx, live)).To(ConsistOf(HaveField("Key", dead.Key())))
			})

		It("Should return none when nothing holds the deleted channel", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx)
			dead := deleteHeld(ctx, channel.Channel{Group: &g.Key})
			live := create(ctx, channel.Channel{Handle: dead.Handle, Group: &g.Key})
			Expect(replaced(ctx, live)).To(BeEmpty())
		})
	})

	Describe("MirrorTables", func() {
		It("Should name each table that a delete writes beside the channel", func(
			ctx SpecContext,
		) {
			ch := create(ctx, channel.Channel{})
			hold(ctx, ch.Key())
			var tables []string
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := svc.NewWriter(tx).Delete(ctx, ch.Key(), false); err != nil {
					return err
				}
				for _, c := range gorp.ChangesOf(tx) {
					if c.Record.Table != "channel" {
						tables = append(tables, c.Record.Table)
					}
				}
				return nil
			})).To(Succeed())
			Expect(tables).ToNot(BeEmpty())
			Expect(channel.MirrorTables()).To(ContainElements(tables))
		})
	})

	Describe("Declare", func() {
		It("Should skip a tombstone path when it picks a suffix for a built-in", func(
			ctx SpecContext,
		) {
			name := UniqueChannelName()
			dead := deleteHeld(ctx, channel.Channel{Handle: name + "_2"})
			user := create(ctx, channel.Channel{Handle: name})
			builtin := channel.Channel{
				Handle:   name,
				DataType: telem.JSONT,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Declare(ctx, &builtin)
			})).To(Succeed())
			renamed := retrieveChannel(ctx, svc, db, user.Key())
			Expect(renamed.Handle).To(Equal(name + "_3"))
			MustBeOK(tombstoneOf(ctx, dead.Key()))
		})

		It("Should skip only the channels and tombstone paths of the channel's folder",
			func(ctx SpecContext) {
				live, dead := createFolder(ctx), createFolder(ctx)
				name := UniqueChannelName()
				create(ctx, channel.Channel{Handle: name + "_2", Group: &live.Key})
				deleteHeld(ctx, channel.Channel{Handle: name + "_2", Group: &dead.Key})
				user := create(ctx, channel.Channel{Handle: name})
				builtin := channel.Channel{
					Handle:   name,
					DataType: telem.JSONT,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Declare(ctx, &builtin)
				})).To(Succeed())
				renamed := retrieveChannel(ctx, svc, db, user.Key())
				Expect(renamed.Handle).To(Equal(name + "_2"))
			},
		)
	})
})
