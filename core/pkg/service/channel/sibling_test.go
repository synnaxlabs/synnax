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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// where returns the end of the error for a name that is taken in the folder g.
func where(g *group.Key) string {
	if g == nil {
		return ""
	}
	return " in the same group"
}

var _ = Describe("Siblings", Ordered, ContinueOnFailure, func() {
	var x fixture
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		x = openFixture(ctx)
	})
	// tryFolder creates a folder named name in parent and returns the stored folder.
	tryFolder := func(
		ctx SpecContext,
		name string,
		parent *group.Key,
	) (group.Group, error) {
		g := group.Group{Name: name, Scope: resource.TypeChannel}
		if parent != nil {
			g.Parent = new(group.ResourceID(*parent))
		}
		if err := x.writeGroups(ctx, func(w group.Writer) error {
			return w.Create(ctx, &g)
		}); err != nil {
			return group.Group{}, err
		}
		return g, nil
	}
	// place returns a new folder, or nil for the top level.
	place := func(ctx SpecContext, inFolder bool) *group.Key {
		GinkgoHelper()
		if !inFolder {
			return nil
		}
		return x.folder(ctx, UniqueChannelName(), nil)
	}
	renameTo := func(name string) channel.Action {
		return channel.NewRenameAction(channel.RenamePayload{Name: name})
	}
	moveTo := func(g *group.Key) channel.Action {
		return channel.NewSetAction(channel.SetPayload{
			Path:  []string{"group"},
			Value: g,
		})
	}

	Describe("Folders", func() {
		DescribeTable("Should refuse a folder onto the name of a channel", func(
			ctx SpecContext,
			inFolder bool,
		) {
			name, parent := UniqueChannelName(), place(ctx, inFolder)
			x.createIn(ctx, name, parent)
			refused := MatchError(HaveSuffix(
				"a channel named " + name + " already exists" + where(parent),
			))
			Expect(tryFolder(ctx, name, parent)).Error().To(refused)
			renamed := x.folder(ctx, UniqueChannelName(), parent)
			Expect(x.writeGroups(ctx, func(w group.Writer) error {
				return w.Rename(ctx, *renamed, name)
			})).To(refused)
			moved := x.folder(ctx, name, x.folder(ctx, UniqueChannelName(), nil))
			var to *resource.ID
			if parent != nil {
				to = new(group.ResourceID(*parent))
			}
			Expect(x.writeGroups(ctx, func(w group.Writer) error {
				return w.SetParent(ctx, to, *moved)
			})).To(refused)
		},
			Entry("at the top level", false),
			Entry("in a folder", true),
		)

		It("Should refuse two folders with one name in one parent only", func(
			ctx SpecContext,
		) {
			name := UniqueChannelName()
			parent, other := place(ctx, true), place(ctx, true)
			x.folder(ctx, name, parent)
			Expect(tryFolder(ctx, name, parent)).Error().To(MatchError(HaveSuffix(
				"a group named " + name + " already exists in the same group",
			)))
			x.folder(ctx, name, other)
		})

		It("Should check a folder name against the name rule", func(ctx SpecContext) {
			Expect(tryFolder(ctx, "stand.a", nil)).Error().
				To(MatchError(ContainSubstring("no '.' or invisible character")))
			name := UniqueChannelName()
			g := MustSucceed(tryFolder(ctx, name+"A\u030A", nil))
			Expect(g.Name).To(Equal(name + "\u00C5"))
		})

		It("Should leave the names of other scopes alone", func(ctx SpecContext) {
			g := group.Group{Name: "plots.v2", Scope: resource.TypeSchematicSymbol}
			Expect(x.writeGroups(ctx, func(w group.Writer) error {
				return w.Create(ctx, &g)
			})).To(Succeed())
		})
	})

	Describe("Channels", func() {
		It("Should name the position of a new channel with the name of a folder", func(
			ctx SpecContext,
		) {
			taken := UniqueChannelName()
			x.folder(ctx, taken, nil)
			channels := []channel.Channel{
				virtualIn(UniqueChannelName(), nil),
				virtualIn(UniqueChannelName(), nil),
				virtualIn(taken, nil),
			}
			Expect(x.write(ctx, func(w channel.Writer) error {
				return w.CreateMany(ctx, &channels)
			})).To(refusedAt(2))
		})

		It("Should name the position of a rename onto the name of a folder", func(
			ctx SpecContext,
		) {
			parent, taken := place(ctx, true), UniqueChannelName()
			x.folder(ctx, taken, parent)
			a := x.createIn(ctx, UniqueChannelName(), nil)
			b := x.createIn(ctx, UniqueChannelName(), parent)
			Expect(x.renameMany(
				ctx,
				[]channel.Key{a.Key(), b.Key()},
				UniqueChannelName(), taken,
			)).To(refusedAt(1))
		})

		It("Should compare the name of a folder in NFC", func(ctx SpecContext) {
			name := UniqueChannelName()
			x.folder(ctx, name+"\u00C5", nil)
			taken := MatchError(ContainSubstring(
				"a group named " + name + "\u00C5 already exists",
			))
			ch := x.createIn(ctx, UniqueChannelName(), nil)
			Expect(x.rename(ctx, ch.Key(), name+"A\u030A")).To(taken)
			decomposed := virtualIn(name+"A\u030A", nil)
			Expect(x.create(ctx, &decomposed)).To(taken)
		})

		DescribeTable("Should take a name that is free in the new folder", func(
			ctx SpecContext,
			actions func(name string, to *group.Key) []channel.Action,
		) {
			// A folder holds the name at the place that the channel leaves.
			name, to := UniqueChannelName(), place(ctx, true)
			x.folder(ctx, name, nil)
			ch := x.createIn(ctx, UniqueChannelName(), nil)
			Expect(x.apply(ctx, ch.Key(), actions(name, to)...)).To(Succeed())
			stored := x.stored(ctx, ch.Key())
			Expect(stored.Name).To(Equal(name))
			Expect(stored.Group).To(Equal(to))
		},
			Entry("a move, then a rename", func(
				name string, to *group.Key,
			) []channel.Action {
				return []channel.Action{moveTo(to), renameTo(name)}
			}),
			Entry("a rename, then a move", func(
				name string, to *group.Key,
			) []channel.Action {
				return []channel.Action{renameTo(name), moveTo(to)}
			}),
			Entry("a rename before and after the move", func(
				name string, to *group.Key,
			) []channel.Action {
				return []channel.Action{
					renameTo(name + "b"), moveTo(to), renameTo(name),
				}
			}),
		)

		It("Should keep the name when a rename and a move are refused", func(
			ctx SpecContext,
		) {
			to, taken := place(ctx, true), UniqueChannelName()
			x.folder(ctx, taken, to)
			ch := virtualIn(UniqueChannelName(), nil)
			ch.Virtual = false
			Expect(x.create(ctx, &ch)).To(Succeed())
			Expect(x.apply(ctx, ch.Key(), renameTo(taken), moveTo(to))).
				To(MatchError(ContainSubstring("already exists in the same group")))
			Expect(x.stored(ctx, ch.Key()).Name).To(Equal(ch.Name))
		})

		It("Should free the name in a folder that the channel leaves", func(
			ctx SpecContext,
		) {
			parent := place(ctx, true)
			ch := x.createIn(ctx, UniqueChannelName(), parent)
			Expect(x.apply(ctx, ch.Key(), moveTo(nil))).To(Succeed())
			x.folder(ctx, ch.Name, parent)
		})
	})

	Describe("One transaction", func() {
		It("Should refuse a channel and a folder of one name", func(ctx SpecContext) {
			ch := virtualIn(UniqueChannelName(), nil)
			g := group.Group{Name: ch.Name, Scope: resource.TypeChannel}
			Expect(x.db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := x.groups.NewWriter(tx).Create(ctx, &g); err != nil {
					return err
				}
				return x.svc.NewWriter(tx).Create(ctx, &ch)
			})).To(MatchError(HaveSuffix("already exists")))
			ch = virtualIn(UniqueChannelName(), nil)
			g = group.Group{Name: ch.Name, Scope: resource.TypeChannel}
			Expect(x.db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := x.svc.NewWriter(tx).Create(ctx, &ch); err != nil {
					return err
				}
				return x.groups.NewWriter(tx).Create(ctx, &g)
			})).To(MatchError(HaveSuffix("already exists")))
		})

		It("Should swap the names of a folder and a channel", func(ctx SpecContext) {
			parent := place(ctx, true)
			a, b := UniqueChannelName(), UniqueChannelName()
			f, ch := x.folder(ctx, a, parent), x.createIn(ctx, b, parent)
			Expect(x.db.WithTx(ctx, func(tx gorp.Tx) error {
				w, gw := x.svc.NewWriter(tx), x.groups.NewWriter(tx)
				if err := gw.Rename(ctx, *f, UniqueChannelName()); err != nil {
					return err
				}
				if err := w.Rename(ctx, ch.Key(), a, false); err != nil {
					return err
				}
				return gw.Rename(ctx, *f, b)
			})).To(Succeed())
		})

		It("Should give a channel the name of a deleted folder", func(ctx SpecContext) {
			ch := virtualIn(UniqueChannelName(), nil)
			f := x.folder(ctx, ch.Name, nil)
			Expect(x.db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := x.groups.NewWriter(tx).Delete(ctx, *f); err != nil {
					return err
				}
				return x.svc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
		})

		It("Should refuse a rename and a move beside a folder of the new name", func(
			ctx SpecContext,
		) {
			name := UniqueChannelName()
			x.folder(ctx, name, nil)
			ch := x.createIn(ctx, UniqueChannelName(), place(ctx, true))
			Expect(x.write(ctx, func(w channel.Writer) error {
				if err := w.Rename(ctx, ch.Key(), name, false); err != nil {
					return err
				}
				return w.SetGroup(ctx, nil, ch.Key())
			})).To(MatchError(ContainSubstring(
				"a group named " + name + " already exists",
			)))
		})
	})

	Describe("CheckMove", func() {
		check := func(ctx SpecContext, to *group.Key, keys ...channel.Key) error {
			return x.svc.CheckMove(ctx, x.db, keys, to, nil)
		}

		DescribeTable("Should return the error of the move for a taken name", func(
			ctx SpecContext,
			inFolder bool,
			holder string,
			hold func(ctx SpecContext, name string, to *group.Key),
		) {
			to, name := place(ctx, inFolder), UniqueChannelName()
			hold(ctx, name, to)
			live := x.createIn(ctx, name, place(ctx, true))
			taken := " named " + name + " already exists" + where(to)
			refused := MatchError("0.name: a " + holder + taken)
			Expect(check(ctx, to, live.Key())).To(refused)
			Expect(x.move(ctx, to, live.Key())).To(refused)
		},
			Entry("a channel in a folder", true, "channel", func(
				ctx SpecContext, name string, to *group.Key,
			) {
				x.createIn(ctx, name, to)
			}),
			Entry("a folder in a folder", true, "group", func(
				ctx SpecContext, name string, to *group.Key,
			) {
				x.folder(ctx, name, to)
			}),
			Entry("a folder at the top level", false, "group", func(
				ctx SpecContext, name string, to *group.Key,
			) {
				x.folder(ctx, name, to)
			}),
		)

		It("Should refuse two channels of one name", func(ctx SpecContext) {
			to, name := place(ctx, true), UniqueChannelName()
			a, b := x.createIn(ctx, name, nil), x.createIn(ctx, name, place(ctx, true))
			refused := MatchError(
				"0.name: a channel named " + name + " already exists in the same group",
			)
			Expect(check(ctx, to, a.Key(), b.Key())).To(refused)
			Expect(x.move(ctx, to, a.Key(), b.Key())).To(refused)
		})

		It("Should accept a free name, and a channel that is in the folder", func(
			ctx SpecContext,
		) {
			to := place(ctx, true)
			there := x.createIn(ctx, UniqueChannelName(), to)
			live := x.createIn(ctx, UniqueChannelName(), nil)
			Expect(check(ctx, to, there.Key(), live.Key())).To(Succeed())
			Expect(x.move(ctx, to, there.Key(), live.Key())).To(Succeed())
		})

		It("Should ask allowed for the holder, and pass over a hidden one", func(
			ctx SpecContext,
		) {
			to, name := place(ctx, true), UniqueChannelName()
			holder, live := x.createIn(ctx, name, to), x.createIn(ctx, name, nil)
			var asked []resource.ID
			Expect(x.svc.CheckMove(ctx, x.db, []channel.Key{live.Key()}, to, func(
				id resource.ID,
			) (bool, error) {
				asked = append(asked, id)
				return false, nil
			})).To(Succeed())
			Expect(asked).To(Equal([]resource.ID{channel.ResourceID(holder.Key())}))
		})

		It("Should return the error of allowed", func(ctx SpecContext) {
			to, name := place(ctx, true), UniqueChannelName()
			x.createIn(ctx, name, to)
			live := x.createIn(ctx, name, nil)
			failed := errors.New("access check failed")
			Expect(x.svc.CheckMove(ctx, x.db, []channel.Key{live.Key()}, to, func(
				resource.ID,
			) (bool, error) {
				return false, failed
			})).To(MatchError(failed))
		})

		It("Should fail for a channel that does not exist", func(ctx SpecContext) {
			Expect(check(ctx, place(ctx, true), distchannel.NewKey(1, 987654))).
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Arrivals", func() {
		It("Should list each channel at the folder that it moves to", func(
			ctx SpecContext,
		) {
			to := place(ctx, true)
			in := x.createIn(ctx, UniqueChannelName(), nil)
			out := x.createIn(ctx, UniqueChannelName(), place(ctx, true))
			arrival := func(ch channel.Channel, parent group.Key) group.Arrival {
				return group.Arrival{
					Record: gorp.NewTarget("channel", ch.Key()),
					Scope:  resource.TypeChannel,
					Place:  group.Sibling{Parent: parent, Name: ch.Name},
				}
			}
			Expect(x.svc.Arrivals(
				ctx,
				x.db,
				map[channel.Key]*group.Key{in.Key(): to, out.Key(): nil},
			)).To(ConsistOf(arrival(in, *to), arrival(out, group.Key{})))
		})

		It("Should fail for a channel that does not exist", func(ctx SpecContext) {
			Expect(x.svc.Arrivals(
				ctx,
				x.db,
				map[channel.Key]*group.Key{distchannel.NewKey(1, 987654): nil},
			)).Error().To(MatchError(query.ErrNotFound))
		})
	})
})

var _ = Describe("Siblings in a stored DB", func() {
	It("Should keep a stored channel and folder of one name writable", func(
		ctx SpecContext,
	) {
		fresh := testutil.NewNode(ctx)
		cfg, groupSvc := serviceConfig(ctx, fresh, fresh.DB)
		f := group.Group{Name: "pt_dup", Scope: resource.TypeChannel}
		Expect(fresh.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return groupSvc.NewWriter(tx).Create(ctx, &f)
		})).To(Succeed())
		stored := channel.Channel{
			Name:     "pt_dup",
			RawKey:   distchannel.NewKey(node.KeyFree, 7),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		createStored(ctx, fresh.DB, stored)
		svc := MustOpen(channel.OpenService(ctx, cfg))
		key := stored.Key()
		Expect(fresh.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Rename(ctx, key, "pt_dup", false)
		})).To(Succeed())
		Expect(fresh.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return groupSvc.NewWriter(tx).Rename(ctx, f.Key, "pt_dup")
		})).To(Succeed())
		again := group.Group{Name: "pt_dup", Scope: resource.TypeChannel}
		Expect(fresh.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return groupSvc.NewWriter(tx).Create(ctx, &again)
		})).To(MatchError(MatchRegexp("a (group|channel) named .* already exists")))
	})

	It("Should refuse a root folder beside a stored root folder of its name in NFD",
		func(ctx SpecContext) {
			fresh := testutil.NewNode(ctx)
			cfg, groupSvc := serviceConfig(ctx, fresh, fresh.DB)
			// A v0.62 Core stored a folder name as sent, and the upgrade stores it in
			// NFC.
			stored := group.Group{
				Key:   uuid.New(),
				Name:  "Stand A\u030A brk3",
				Scope: resource.TypeChannel,
			}
			Expect(
				gorp.WrapWriter[group.Key, *group.Group](fresh.DB).Set(ctx, &stored),
			).
				To(Succeed())
			createV062(ctx, fresh.DB)
			MustOpen(channel.OpenService(ctx, cfg))
			var upgraded group.Group
			Expect(groupSvc.NewRetrieve().
				Where(group.MatchKeys(stored.Key)).
				Entry(&upgraded).
				Exec(ctx, fresh.DB)).To(Succeed())
			Expect(upgraded.Name).To(Equal("Stand \u00C5 brk3"))
			again := group.Group{Name: "Stand \u00C5 brk3", Scope: resource.TypeChannel}
			Expect(fresh.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return groupSvc.NewWriter(tx).Create(ctx, &again)
			})).To(MatchError(HaveSuffix("already exists")))
		})

	It("Should refuse a folder beside a stored channel of its name in another normal "+
		"form", func(ctx SpecContext) {
		fresh := testutil.NewNode(ctx)
		cfg, groupSvc := serviceConfig(ctx, fresh, fresh.DB)
		// A v0.62 Core stored a name as sent, and the upgrade stores it in NFC.
		stored := v1.Channel{
			Name:        "Stand A\u030A brk2",
			Leaseholder: node.KeyFree,
			LocalKey:    7,
			DataType:    telem.Float32T,
			Virtual:     true,
		}
		createV062(ctx, fresh.DB, stored)
		svc := MustOpen(channel.OpenService(ctx, cfg))
		var upgraded channel.Channel
		Expect(svc.NewRetrieve().
			Where(channel.MatchKeys(stored.Key())).
			Entry(&upgraded).
			Exec(ctx, fresh.DB)).To(Succeed())
		Expect(upgraded.Name).To(Equal("Stand \u00C5 brk2"))
		ch := channel.Channel{
			Name:     "Stand \u00C5 brk2",
			DataType: telem.Float32T,
			Virtual:  true,
		}
		Expect(fresh.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &ch)
		})).To(MatchError(ContainSubstring("a channel named")))
		f := group.Group{Name: "Stand \u00C5 brk2", Scope: resource.TypeChannel}
		Expect(fresh.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return groupSvc.NewWriter(tx).Create(ctx, &f)
		})).To(MatchError(HaveSuffix("already exists")))
	})
})
