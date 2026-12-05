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
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/encoding/msgpack"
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
		holders  *gorp.Table[string, displayHolder]
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		// The holder has no generated codec, so the store encodes with msgpack.
		db = DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
		StartRun(db.Run)
		var cfg channel.ServiceConfig
		cfg, groupSvc = serviceConfig(ctx, testutil.NewNode(ctx), db)
		svc = MustOpen(channel.OpenService(ctx, cfg))
		holders = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, displayHolder]{
			DB:   db,
			Name: "display_holder",
			References: []gorp.Reference[string, displayHolder]{
				gorp.NewKeyReference(
					gorp.KeyReferenceConfig[string, displayHolder, channel.Key]{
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
		g := group.Group{Name: UniqueChannelName(), Scope: resource.TypeChannel}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return groupSvc.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		return g
	}
	create := func(ctx SpecContext, ch channel.Channel) channel.Channel {
		GinkgoHelper()
		if ch.Name == "" {
			ch.Name = UniqueChannelName()
		}
		ch.DataType, ch.Virtual = telem.Float32T, true
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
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
		Expect(gorp.NewRetrieve[channel.Key, channel.Tombstone]().
			Entries(&tombstones).
			Exec(ctx, db)).To(Succeed())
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
		before := telem.Now()
		ch := deleteHeld(ctx, channel.Channel{Group: &g.Key})
		t := MustBeOk(tombstoneOf(ctx, ch.Key()))
		Expect(t.Name).To(Equal(ch.Name))
		Expect(t.Group).To(Equal(&g.Key))
		Expect(t.Rewires).To(HaveLen(1))
		Expect(t.Rewires[0].From).To(BeZero())
		Expect(t.Rewires[0].At).To(BeNumerically(">=", before))
	})

	It("Should keep no path of a deleted channel that nothing holds", func(
		ctx SpecContext,
	) {
		ch := create(ctx, channel.Channel{})
		del(ctx, ch.Key())
		_, ok := tombstoneOf(ctx, ch.Key())
		Expect(ok).To(BeFalse())
	})

	It("Should keep no path of a channel that only a rewires list holds", func(
		ctx SpecContext,
	) {
		past := create(ctx, channel.Channel{})
		create(ctx, channel.Channel{
			Rewires: []channel.Rewire{{From: past.Key(), At: telem.Now()}},
		})
		del(ctx, past.Key())
		_, ok := tombstoneOf(ctx, past.Key())
		Expect(ok).To(BeFalse())
	})

	It("Should end the list in one gap after a gap, later than the last one", func(
		ctx SpecContext,
	) {
		past := create(ctx, channel.Channel{})
		late := telem.Now() + telem.TimeStamp(telem.Hour)
		ch := deleteHeld(ctx, channel.Channel{Rewires: []channel.Rewire{
			{From: past.Key(), At: telem.Now()},
			{At: late},
		}})
		t := MustBeOk(tombstoneOf(ctx, ch.Key()))
		Expect(t.Rewires).To(HaveLen(2))
		Expect(t.Rewires[0].From).To(Equal(past.Key()))
		Expect(t.Rewires[1]).To(Equal(channel.Rewire{At: late + 1}))
	})

	Describe("A channel that takes the path of a tombstone", func() {
		It("Should leave the tombstone waiting on a create", func(ctx SpecContext) {
			g := createFolder(ctx)
			dead := deleteHeld(ctx, channel.Channel{Group: &g.Key})
			create(ctx, channel.Channel{Name: dead.Name, Group: &g.Key})
			MustBeOk(tombstoneOf(ctx, dead.Key()))
		})

		It("Should leave the tombstone waiting on a rename", func(ctx SpecContext) {
			dead := deleteHeld(ctx, channel.Channel{})
			ch := create(ctx, channel.Channel{})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Rename(ctx, ch.Key(), dead.Name, false)
			})).To(Succeed())
			MustBeOk(tombstoneOf(ctx, dead.Key()))
		})

		It("Should leave the tombstone waiting on a move", func(ctx SpecContext) {
			g := createFolder(ctx)
			dead := deleteHeld(ctx, channel.Channel{Group: &g.Key})
			ch := create(ctx, channel.Channel{Name: dead.Name})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).SetGroup(ctx, &g.Key, ch.Key())
			})).To(Succeed())
			MustBeOk(tombstoneOf(ctx, dead.Key()))
		})

		It(
			"Should replace the waiting tombstone when a display holds the channel",
			func(
				ctx SpecContext,
			) {
				g := createFolder(ctx)
				dead := deleteHeld(ctx, channel.Channel{Group: &g.Key})
				live := deleteHeld(ctx, channel.Channel{Name: dead.Name, Group: &g.Key})
				_, ok := tombstoneOf(ctx, dead.Key())
				Expect(ok).To(BeFalse())
				t := MustBeOk(tombstoneOf(ctx, live.Key()))
				Expect(t.Name).To(Equal(dead.Name))
				Expect(t.Group).To(Equal(&g.Key))
				Expect(t.Rewires).To(HaveLen(1))
				Expect(t.Rewires[0].From).To(BeZero())
			},
		)

		It("Should leave the waiting tombstone when nothing holds the channel", func(
			ctx SpecContext,
		) {
			dead := deleteHeld(ctx, channel.Channel{})
			live := create(ctx, channel.Channel{Name: dead.Name})
			del(ctx, live.Key())
			MustBeOk(tombstoneOf(ctx, dead.Key()))
			_, ok := tombstoneOf(ctx, live.Key())
			Expect(ok).To(BeFalse())
		})

		It("Should keep the entries of the waiting tombstone that end before", func(
			ctx SpecContext,
		) {
			past := create(ctx, channel.Channel{})
			at := telem.Now()
			dead := deleteHeld(ctx, channel.Channel{
				Rewires: []channel.Rewire{{From: past.Key(), At: at}},
			})
			live := deleteHeld(ctx, channel.Channel{Name: dead.Name})
			t := MustBeOk(tombstoneOf(ctx, live.Key()))
			Expect(t.Rewires).To(HaveLen(2))
			Expect(t.Rewires[0]).To(Equal(channel.Rewire{From: past.Key(), At: at}))
			Expect(t.Rewires[1].From).To(BeZero())
			Expect(t.Rewires[1].At).To(BeNumerically(">", at))
		})

		It("Should drop the entries of the waiting tombstone that end after", func(
			ctx SpecContext,
		) {
			past := create(ctx, channel.Channel{})
			late := telem.Now() + telem.TimeStamp(telem.Hour)
			dead := deleteHeld(ctx, channel.Channel{
				Rewires: []channel.Rewire{{From: past.Key(), At: late}},
			})
			before := telem.Now()
			live := deleteHeld(ctx, channel.Channel{Name: dead.Name})
			t := MustBeOk(tombstoneOf(ctx, live.Key()))
			Expect(t.Rewires).To(HaveLen(1))
			Expect(t.Rewires[0].From).To(BeZero())
			Expect(t.Rewires[0].At).To(BeNumerically(">=", before))
			Expect(t.Rewires[0].At).To(BeNumerically("<", late))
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
			MustBeOk(tombstoneOf(ctx, kept.Key()))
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
			create(ctx, channel.Channel{Name: byChannel.Name, Group: &to.Key})
			name := UniqueChannelName()
			kept := deleteHeld(ctx, channel.Channel{Name: name, Group: &to.Key})
			byTombstone := deleteHeld(
				ctx,
				channel.Channel{Name: name, Group: &from.Key},
			)
			moves := map[group.Key]*group.Key{from.Key: &to.Key}
			Expect(keysOf(MustSucceed(svc.DroppedTombstones(ctx, db, moves)))).
				To(ConsistOf(byChannel.Key(), byTombstone.Key()))
			move(ctx, moves)
			Expect(MustBeOk(tombstoneOf(ctx, moved.Key())).Group).To(Equal(&to.Key))
			Expect(MustBeOk(tombstoneOf(ctx, kept.Key())).Group).To(Equal(&to.Key))
			_, ok := tombstoneOf(ctx, byChannel.Key())
			Expect(ok).To(BeFalse())
			_, ok = tombstoneOf(ctx, byTombstone.Key())
			Expect(ok).To(BeFalse())
		})

		It("Should move a tombstone out of any folder for nil", func(ctx SpecContext) {
			from := createFolder(ctx)
			dead := deleteHeld(ctx, channel.Channel{Group: &from.Key})
			move(ctx, map[group.Key]*group.Key{from.Key: nil})
			Expect(MustBeOk(tombstoneOf(ctx, dead.Key())).Group).To(BeNil())
		})

		It("Should count a channel in a moved folder at the folder it moves to", func(
			ctx SpecContext,
		) {
			a, b, to := createFolder(ctx), createFolder(ctx), createFolder(ctx)
			dead := deleteHeld(ctx, channel.Channel{Group: &b.Key})
			create(ctx, channel.Channel{Name: dead.Name, Group: &a.Key})
			moves := map[group.Key]*group.Key{a.Key: &to.Key, b.Key: &to.Key}
			Expect(keysOf(MustSucceed(svc.DroppedTombstones(ctx, db, moves)))).
				To(ConsistOf(dead.Key()))
		})

		It("Should drop the later folder's tombstone when two take one path", func(
			ctx SpecContext,
		) {
			a, b, to := createFolder(ctx), createFolder(ctx), createFolder(ctx)
			name := UniqueChannelName()
			earlier := deleteHeld(ctx, channel.Channel{Name: name, Group: &a.Key})
			later := deleteHeld(ctx, channel.Channel{Name: name, Group: &b.Key})
			if bytes.Compare(b.Key[:], a.Key[:]) < 0 {
				earlier, later = later, earlier
			}
			moves := map[group.Key]*group.Key{a.Key: &to.Key, b.Key: &to.Key}
			Expect(keysOf(MustSucceed(svc.DroppedTombstones(ctx, db, moves)))).
				To(ConsistOf(later.Key()))
			move(ctx, moves)
			Expect(MustBeOk(tombstoneOf(ctx, earlier.Key())).Group).To(Equal(&to.Key))
			_, ok := tombstoneOf(ctx, later.Key())
			Expect(ok).To(BeFalse())
		})
	})

	Describe("Moving", func() {
		It("Should add the index that a moved calculated channel takes along", func(
			ctx SpecContext,
		) {
			f, g := createFolder(ctx), createFolder(ctx)
			idx := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			data := channel.Channel{Name: UniqueChannelName(), DataType: telem.Float32T}
			calc := channel.Channel{Name: UniqueChannelName()}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				w := svc.NewWriter(tx)
				if err := w.Create(ctx, &idx); err != nil {
					return err
				}
				data.LocalIndex = idx.LocalKey
				if err := w.Create(ctx, &data); err != nil {
					return err
				}
				calc.Expression = "return " + data.Name
				if err := w.Create(ctx, &calc); err != nil {
					return err
				}
				return w.SetGroup(ctx, &f.Key, calc.Key())
			})).To(Succeed())
			Expect(svc.Moving(ctx, db, map[channel.Key]*group.Key{calc.Key(): &g.Key})).
				To(Equal(map[channel.Key]*group.Key{
					calc.Key():   &g.Key,
					calc.Index(): &g.Key,
				}))
		})

		It("Should move a channel that is not calculated alone", func(ctx SpecContext) {
			g := createFolder(ctx)
			ch := create(ctx, channel.Channel{})
			Expect(svc.Moving(ctx, db, map[channel.Key]*group.Key{ch.Key(): &g.Key})).
				To(Equal(map[channel.Key]*group.Key{ch.Key(): &g.Key}))
		})
	})

	Describe("Replaced", func() {
		// replaced plans the delete of a channel at the path of a tombstone and returns
		// the tombstones that the delete replaces.
		replaced := func(ctx SpecContext, live channel.Channel) []channel.Tombstone {
			GinkgoHelper()
			keys := channel.Keys{live.Key()}
			_, effects := MustSucceed2(svc.PlanDelete(ctx, db, keys))
			return MustSucceed(svc.Replaced(ctx, db, keys, effects.Weak))
		}

		It("Should return the tombstone at the path of a held channel that it deletes",
			func(ctx SpecContext) {
				g := createFolder(ctx)
				dead := deleteHeld(ctx, channel.Channel{Group: &g.Key})
				live := create(ctx, channel.Channel{Name: dead.Name, Group: &g.Key})
				hold(ctx, live.Key())
				Expect(replaced(ctx, live)).To(ConsistOf(HaveField("Key", dead.Key())))
			})

		It("Should return none when nothing holds the deleted channel", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx)
			dead := deleteHeld(ctx, channel.Channel{Group: &g.Key})
			live := create(ctx, channel.Channel{Name: dead.Name, Group: &g.Key})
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
			dead := deleteHeld(ctx, channel.Channel{Name: name + "_2"})
			user := create(ctx, channel.Channel{Name: name})
			builtIn := channel.Channel{Name: name, DataType: telem.JSONT, Virtual: true}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Declare(ctx, &builtIn)
			})).To(Succeed())
			var renamed channel.Channel
			Expect(svc.NewRetrieve().
				Where(channel.MatchKeys(user.Key())).
				Entry(&renamed).
				Exec(ctx, db)).To(Succeed())
			Expect(renamed.Name).To(Equal(name + "_3"))
			MustBeOk(tombstoneOf(ctx, dead.Key()))
		})

		It("Should skip only the tombstone paths of the channel's folder", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx)
			name := UniqueChannelName()
			deleteHeld(ctx, channel.Channel{Name: name + "_2"})
			user := create(ctx, channel.Channel{Name: name, Group: &g.Key})
			builtIn := channel.Channel{Name: name, DataType: telem.JSONT, Virtual: true}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Declare(ctx, &builtIn)
			})).To(Succeed())
			var renamed channel.Channel
			Expect(svc.NewRetrieve().
				Where(channel.MatchKeys(user.Key())).
				Entry(&renamed).
				Exec(ctx, db)).To(Succeed())
			Expect(renamed.Name).To(Equal(name + "_2"))
		})
	})
})
