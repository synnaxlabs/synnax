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
	"github.com/synnaxlabs/synnax/pkg/distribution"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Built-in channels", func() {
	var x fixture
	BeforeEach(func(ctx SpecContext) { x = openFixture(ctx) })

	declare := func(ctx SpecContext, ch *channel.Channel) error {
		return x.write(ctx, func(w channel.Writer) error { return w.Declare(ctx, ch) })
	}
	keysOf := func(ctx SpecContext, name string) []channel.Key {
		GinkgoHelper()
		return x.keysAt(ctx, x.db, channel.MatchHandles(name))
	}
	storedFolder := func(ctx SpecContext, k group.Key) group.Group {
		GinkgoHelper()
		var g group.Group
		Expect(x.groups.NewRetrieve().
			Where(group.MatchKeys(k)).
			Entry(&g).
			Exec(ctx, x.db)).To(Succeed())
		return g
	}
	// warnings returns the statuses with one of names.
	warnings := func(ctx SpecContext, names ...string) []status.Status[any] {
		GinkgoHelper()
		var found []status.Status[any]
		Expect(x.status.NewRetrieve[any]().
			Where(status.MatchNames[any](names...)).
			Entries(&found).
			Exec(ctx, x.db)).To(Succeed())
		return found
	}
	command := func(name string) channel.Channel {
		return channel.Channel{Handle: name, DataType: telem.JSONT, Virtual: true}
	}
	newCommand := func() channel.Channel { return command(UniqueChannelName()) }
	freeCommand := func() channel.Channel {
		ch := newCommand()
		ch.RawKey = channel.FreeKey
		return ch
	}

	It("Should create a channel when no channel holds the name", func(ctx SpecContext) {
		ch := newCommand()
		Expect(declare(ctx, &ch)).To(Succeed())
		Expect(ch.Key()).ToNot(BeZero())
		Expect(x.svc.IsBuiltin(ch.Key())).To(BeTrue())
		Expect(keysOf(ctx, ch.Handle)).To(ConsistOf(ch.Key()))
	})

	It("Should tell built-in keys from the free and leased keys around them", func(
		ctx SpecContext,
	) {
		leasedChannel := func() channel.Channel {
			return channel.Channel{
				Handle:   UniqueChannelName(),
				DataType: telem.Float64T,
			}
		}
		before, beforeStored := freeCommand(), leasedChannel()
		Expect(x.create(ctx, &before)).To(Succeed())
		Expect(x.create(ctx, &beforeStored)).To(Succeed())
		free, leased := freeCommand(), leasedChannel()
		Expect(declare(ctx, &free)).To(Succeed())
		Expect(declare(ctx, &leased)).To(Succeed())
		after, afterStored := freeCommand(), leasedChannel()
		Expect(x.create(ctx, &after)).To(Succeed())
		Expect(x.create(ctx, &afterStored)).To(Succeed())
		Expect(free.Free()).To(BeTrue())
		Expect(leased.Free()).To(BeFalse())
		for _, ch := range []channel.Channel{free, leased} {
			Expect(x.svc.IsBuiltin(ch.Key())).To(BeTrue())
		}
		for _, ch := range []channel.Channel{before, beforeStored, after, afterStored} {
			Expect(x.svc.IsBuiltin(ch.Key())).To(BeFalse())
		}
	})

	It("Should adopt a channel of the same data type and virtual flag", func(
		ctx SpecContext,
	) {
		held := newCommand()
		Expect(x.create(ctx, &held)).To(Succeed())
		ch := command(held.Handle)
		Expect(declare(ctx, &ch)).To(Succeed())
		Expect(ch.Key()).To(Equal(held.Key()))
		Expect(x.svc.IsBuiltin(held.Key())).To(BeTrue())
	})

	It("Should take an adopted channel out of the license count", func(
		ctx SpecContext,
	) {
		ch := channel.Channel{Handle: UniqueChannelName(), DataType: telem.Float64T}
		held := ch
		Expect(x.create(ctx, &held)).To(Succeed())
		base := x.svc.CountLimited()
		Expect(declare(ctx, &ch)).To(Succeed())
		Expect(x.svc.CountLimited()).To(Equal(base - 1))
	})

	It("Should rename a channel of another shape with the first free suffix", func(
		ctx SpecContext,
	) {
		held := x.createIn(ctx, UniqueChannelName(), nil)
		x.createIn(ctx, held.Handle+"_2", nil)
		ch := command(held.Handle)
		Expect(declare(ctx, &ch)).To(Succeed())
		Expect(ch.Key()).ToNot(Equal(held.Key()))
		Expect(keysOf(ctx, held.Handle+"_3")).To(ConsistOf(held.Key()))
		found := warnings(ctx, held.Handle+"_3")
		Expect(found).To(HaveLen(1))
		Expect(found[0].Variant).To(Equal(status.VariantWarning))
		Expect(found[0].Message).To(Equal("Changed handle of channel"))
		Expect(found[0].Description).To(Equal(
			"The Core needs the handle " + held.Handle + " for a built-in channel, so " +
				"the handle of the channel is now " + held.Handle + "_3. Update " +
				"each calculation, Arc program, and script that names " +
				held.Handle + ".",
		))
		// The renamed channel is an ordinary one, so a user can delete it.
		Expect(x.write(ctx, func(w channel.Writer) error {
			return w.Delete(ctx, held.Key(), false)
		})).To(Succeed())
	})

	It("Should rename every other holder of the name when it adopts one", func(
		ctx SpecContext,
	) {
		// Create refuses a held name, so only a store from before has two holders.
		fresh := testutil.NewNode(ctx)
		other := virtualIn(UniqueChannelName(), nil)
		other.RawKey = distchannel.NewKey(node.KeyFree, 7)
		held := command(other.Handle)
		held.RawKey = distchannel.NewKey(node.KeyFree, 8)
		createStored(ctx, fresh.DB, other, held)
		x := fixture{db: fresh.DB, svc: openService(ctx, fresh)}
		ch := command(other.Handle)
		Expect(x.write(ctx, func(w channel.Writer) error {
			return w.Declare(ctx, &ch)
		})).To(Succeed())
		Expect(ch.Key()).To(Equal(held.Key()))
		Expect(x.keysAt(ctx, x.db, channel.MatchHandles(other.Handle+"_2"))).
			To(ConsistOf(other.Key()))
	})

	It(
		"Should create at the top level and leave a folder channel of the name",
		func(ctx SpecContext) {
			folder := x.folder(ctx, "folder", nil)
			held := newCommand()
			held.Group = folder
			Expect(x.create(ctx, &held)).To(Succeed())
			ch := command(held.Handle)
			Expect(declare(ctx, &ch)).To(Succeed())
			Expect(ch.Key()).ToNot(Equal(held.Key()))
			Expect(ch.Group).To(BeNil())
			Expect(keysOf(ctx, held.Handle)).To(ConsistOf(held.Key(), ch.Key()))
			// The user can still empty the folder and delete it.
			Expect(x.db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := x.svc.NewWriter(tx).
					Delete(ctx, held.Key(), false); err != nil {
					return err
				}
				return x.groups.NewWriter(tx).Delete(ctx, *folder)
			})).To(Succeed())
		},
	)

	It("Should skip a suffix that a folder beside the renamed channel holds", func(
		ctx SpecContext,
	) {
		held := x.createIn(ctx, UniqueChannelName(), nil)
		x.folder(ctx, held.Handle+"_2", nil)
		// A folder in another folder holds no name at the top level.
		x.folder(ctx, held.Handle+"_3", x.folder(ctx, "folder", nil))
		ch := command(held.Handle)
		Expect(declare(ctx, &ch)).To(Succeed())
		Expect(keysOf(ctx, held.Handle+"_3")).To(ConsistOf(held.Key()))
	})

	Describe("A folder that holds the name", func() {
		DescribeTable("Should rename a folder at the root with the first free suffix",
			func(ctx SpecContext, take func(SpecContext, string), suffix string) {
				ch := newCommand()
				held := x.folder(ctx, ch.Handle, nil)
				member := x.createIn(ctx, UniqueChannelName(), held)
				take(ctx, ch.Handle+"_2")
				Expect(declare(ctx, &ch)).To(Succeed())
				Expect(x.svc.IsBuiltin(ch.Key())).To(BeTrue())
				Expect(ch.Group).To(BeNil())
				Expect(storedFolder(ctx, *held).Handle).To(Equal(ch.Handle + suffix))
				Expect(x.stored(ctx, member.Key()).Group).To(HaveValue(Equal(*held)))
				found := warnings(ctx, ch.Handle+suffix)
				Expect(found).To(HaveLen(1))
				Expect(found[0].Variant).To(Equal(status.VariantWarning))
				Expect(found[0].Message).To(Equal("Changed handle of folder"))
				Expect(found[0].Description).To(Equal(
					"The Core needs the handle " + ch.Handle + " for a built-in " +
						"channel, so the handle of the folder is now " + ch.Handle +
						suffix + ". Update each calculation, Arc program, and script " +
						"that names a channel in the folder by its path.",
				))
			},
			Entry(
				"when no record holds the first suffix",
				func(SpecContext, string) {},
				"_2",
			),
			Entry(
				"past a channel that holds the first suffix",
				func(ctx SpecContext, name string) {
					GinkgoHelper()
					x.createIn(ctx, name, nil)
				},
				"_3",
			),
			Entry(
				"past a folder at the root that holds the first suffix",
				func(ctx SpecContext, name string) {
					GinkgoHelper()
					x.folder(ctx, name, nil)
				},
				"_3",
			),
		)

		It("Should rename a folder of the name at the top of each project", func(
			ctx SpecContext,
		) {
			ch := newCommand()
			// The projects do not exist, so the spec stores each folder with no check.
			store := func(p uuid.UUID, name string) group.Key {
				GinkgoHelper()
				g := group.Group{
					Key:    uuid.New(),
					Name:   name,
					Handle: name,
					Scope:  resource.TypeChannel,
					Parent: &resource.ID{Type: resource.TypeProject, Key: p.String()},
				}
				Expect(gorp.WrapWriter[group.Key, *group.Group](x.db).Set(ctx, &g)).
					To(Succeed())
				return g.Key
			}
			stand3, stand4 := uuid.New(), uuid.New()
			first, second := store(stand3, ch.Handle), store(stand4, ch.Handle)
			store(stand4, ch.Handle+"_2")
			Expect(declare(ctx, &ch)).To(Succeed())
			Expect(x.svc.IsBuiltin(ch.Key())).To(BeTrue())
			Expect(storedFolder(ctx, first).Handle).To(Equal(ch.Handle + "_2"))
			Expect(storedFolder(ctx, second).Handle).To(Equal(ch.Handle + "_3"))
			Expect(warnings(ctx, ch.Handle+"_2", ch.Handle+"_3")).To(ConsistOf(
				HaveField("Name", ch.Handle+"_2"),
				HaveField("Name", ch.Handle+"_3"),
			))
		})

		It("Should leave a folder of the name inside another folder", func(
			ctx SpecContext,
		) {
			ch := newCommand()
			inner := x.folder(ctx, ch.Handle, x.folder(ctx, "folder", nil))
			Expect(declare(ctx, &ch)).To(Succeed())
			Expect(x.svc.IsBuiltin(ch.Key())).To(BeTrue())
			Expect(storedFolder(ctx, *inner).Handle).To(Equal(ch.Handle))
		})
	})

	Describe("A name that a project holds", func() {
		var stand3, stand4 project.Project
		BeforeEach(func(ctx SpecContext) {
			stand3 = project.Project{Key: uuid.New(), Name: UniqueChannelName()}
			stand4 = project.Project{Key: uuid.New(), Name: UniqueChannelName()}
			MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: x.db}))
			w := gorp.WrapWriter[project.Key, *project.Project](x.db)
			Expect(w.Set(ctx, &stand3)).To(Succeed())
			Expect(w.Set(ctx, &stand4)).To(Succeed())
		})
		// hold creates a channel named name at the top of stand3, a folder of that name
		// at the top of stand4, and a channel of the first suffix in stand4.
		hold := func(ctx SpecContext, name string) (channel.Channel, group.Group) {
			GinkgoHelper()
			ch := command(name)
			ch.Project = &stand3.Key
			Expect(x.create(ctx, &ch)).To(Succeed())
			g := group.Group{
				Name:   name,
				Scope:  resource.TypeChannel,
				Parent: new(stand4.ResourceID()),
			}
			Expect(x.writeGroups(ctx, func(w group.Writer) error {
				return w.Create(ctx, &g)
			})).To(Succeed())
			taken := command(name + "_2")
			taken.Project = &stand4.Key
			Expect(x.create(ctx, &taken)).To(Succeed())
			return ch, g
		}
		expectRenamed := func(
			ctx SpecContext,
			ch channel.Channel,
			g group.Group,
			need string,
		) {
			GinkgoHelper()
			moved := x.stored(ctx, ch.Key())
			Expect(moved.Handle).To(Equal(ch.Handle + "_2"))
			Expect(moved.Project).To(HaveValue(Equal(stand3.Key)))
			folder := storedFolder(ctx, g.Key)
			Expect(folder.Handle).To(Equal(g.Handle + "_3"))
			Expect(folder.Parent).To(HaveValue(Equal(stand4.ResourceID())))
			because := ContainSubstring(
				"The Core needs the handle " + ch.Handle + " for " + need + ",",
			)
			Expect(warnings(ctx, ch.Handle+"_2", ch.Handle+"_3")).To(ConsistOf(
				And(
					HaveField("Name", ch.Handle+"_2"),
					HaveField("Message", "Changed handle of channel"),
					HaveField("Description", because),
				),
				And(
					HaveField("Name", ch.Handle+"_3"),
					HaveField("Message", "Changed handle of folder"),
					HaveField("Description", because),
				),
			))
		}

		It("Should give a new built-in channel the name and rename each holder in its "+
			"project", func(ctx SpecContext) {
			ch := newCommand()
			held, folder := hold(ctx, ch.Handle)
			Expect(declare(ctx, &ch)).To(Succeed())
			Expect(ch.Key()).ToNot(Equal(held.Key()))
			Expect(ch.Project).To(BeNil())
			expectRenamed(ctx, held, folder, "a built-in channel")
		})

		It("Should free the name for another need", func(ctx SpecContext) {
			name := UniqueChannelName()
			held, folder := hold(ctx, name)
			Expect(x.write(ctx, func(w channel.Writer) error {
				return w.Vacate(ctx, name, "its metrics folder")
			})).To(Succeed())
			expectRenamed(ctx, held, folder, "its metrics folder")
			x.folder(ctx, name, nil)
		})

		It("Should give a renamed built-in channel the name", func(ctx SpecContext) {
			old, name := newCommand(), UniqueChannelName()
			Expect(declare(ctx, &old)).To(Succeed())
			held, folder := hold(ctx, name)
			Expect(x.write(ctx, func(w channel.Writer) error {
				return w.ChangeBuiltinHandle(ctx, old.Handle, name)
			})).To(Succeed())
			renamed := x.stored(ctx, old.Key())
			Expect(renamed.Handle).To(Equal(name))
			Expect(renamed.Project).To(BeNil())
			expectRenamed(ctx, held, folder, "a built-in channel")
		})
	})

	It("Should refuse to free a handle that a built-in channel holds", func(
		ctx SpecContext,
	) {
		ch := newCommand()
		Expect(declare(ctx, &ch)).To(Succeed())
		Expect(x.write(ctx, func(w channel.Writer) error {
			return w.Vacate(ctx, ch.Handle, "its metrics folder")
		})).To(MatchError(`built-in channel "` + ch.Handle + `" holds the handle`))
		Expect(keysOf(ctx, ch.Handle)).To(ConsistOf(ch.Key()))
	})

	It("Should refuse a name that a built-in of another shape holds", func(
		ctx SpecContext,
	) {
		first := newCommand()
		Expect(declare(ctx, &first)).To(Succeed())
		second := virtualIn(first.Handle, nil)
		Expect(declare(ctx, &second)).To(MatchError(ContainSubstring(
			`built-in channel "` + first.Handle +
				`" has another data type or virtual flag`,
		)))
	})

	Describe("Rolled back Declare", func() {
		// rollBack declares ch in a transaction that end then rolls back.
		rollBack := func(
			ctx SpecContext,
			ch *channel.Channel,
			end func(gorp.Tx) error,
		) {
			GinkgoHelper()
			Expect(x.db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := x.svc.NewWriter(tx).Declare(ctx, ch); err != nil {
					return err
				}
				return end(tx)
			})).To(MatchError(errRollback))
		}
		DescribeTable(
			"Should not mark a channel whose Declare rolls back",
			func(
				ctx SpecContext,
				newChannel func() channel.Channel,
				adopted bool,
				end func(gorp.Tx) error,
			) {
				ch := newChannel()
				if adopted {
					held := ch
					Expect(x.create(ctx, &held)).To(Succeed())
				}
				rollBack(ctx, &ch, end)
				Expect(x.svc.IsBuiltin(ch.Key())).To(BeFalse())
			},
			Entry(
				"a new channel whose transaction returns an error",
				newCommand,
				false,
				bodyFails,
			),
			Entry(
				"a new channel whose commit a later hook fails",
				newCommand,
				false,
				laterHookFails,
			),
			Entry(
				"an adopted leased channel whose commit a later hook fails",
				newCommand,
				true,
				laterHookFails,
			),
			Entry(
				"an adopted free channel whose commit a later hook fails",
				freeCommand,
				true,
				laterHookFails,
			),
		)
		It("Should keep the mark of a built-in whose second Declare rolls back", func(
			ctx SpecContext,
		) {
			ch := newCommand()
			Expect(declare(ctx, &ch)).To(Succeed())
			again := command(ch.Handle)
			rollBack(ctx, &again, laterHookFails)
			Expect(again.Key()).To(Equal(ch.Key()))
			Expect(x.svc.IsBuiltin(ch.Key())).To(BeTrue())
		})
	})

	DescribeTable("Should refuse to change a built-in channel",
		func(
			ctx SpecContext,
			refusal string,
			change func(SpecContext, channel.Key) error,
		) {
			ch := newCommand()
			Expect(declare(ctx, &ch)).To(Succeed())
			Expect(change(ctx, ch.Key())).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(refusal)),
				MatchError(ContainSubstring(ch.Handle)),
			))
		},
		Entry("a delete", "can't delete built-in channel", func(
			ctx SpecContext, k channel.Key,
		) error {
			return x.write(ctx, func(w channel.Writer) error {
				return w.Delete(ctx, k, false)
			})
		}),
		Entry("a new handle", "cannot change the handle of built-in channel", func(
			ctx SpecContext, k channel.Key,
		) error {
			return x.rename(ctx, k, "renamed")
		}),
		Entry("a move", "can't move built-in channel", func(
			ctx SpecContext, k channel.Key,
		) error {
			return x.move(ctx, x.folder(ctx, "folder", nil), k)
		}),
	)

	Describe("ChangeBuiltinHandle", func() {
		renameBuiltin := func(ctx SpecContext, from, next string) error {
			return x.write(ctx, func(w channel.Writer) error {
				return w.ChangeBuiltinHandle(ctx, from, next)
			})
		}

		It("Should rename a built-in so that Declare keeps its key", func(
			ctx SpecContext,
		) {
			old, ch := newCommand(), newCommand()
			Expect(declare(ctx, &old)).To(Succeed())
			Expect(renameBuiltin(ctx, old.Handle, ch.Handle)).To(Succeed())
			Expect(keysOf(ctx, old.Handle)).To(BeEmpty())
			Expect(declare(ctx, &ch)).To(Succeed())
			Expect(ch.Key()).To(Equal(old.Key()))
		})

		It("Should do nothing when no virtual channel holds the old name", func(
			ctx SpecContext,
		) {
			held := channel.Channel{
				Handle:   UniqueChannelName(),
				DataType: telem.TimestampT,
			}
			Expect(x.create(ctx, &held)).To(Succeed())
			next := UniqueChannelName()
			Expect(renameBuiltin(ctx, held.Handle, next)).To(Succeed())
			Expect(renameBuiltin(ctx, UniqueChannelName(), next)).To(Succeed())
			Expect(keysOf(ctx, held.Handle)).To(ConsistOf(held.Key()))
			Expect(keysOf(ctx, next)).To(BeEmpty())
		})

		It("Should rename a channel that holds the new name with a free suffix", func(
			ctx SpecContext,
		) {
			old, held := newCommand(), newCommand()
			Expect(declare(ctx, &old)).To(Succeed())
			Expect(x.create(ctx, &held)).To(Succeed())
			Expect(renameBuiltin(ctx, old.Handle, held.Handle)).To(Succeed())
			Expect(keysOf(ctx, held.Handle)).To(ConsistOf(old.Key()))
			Expect(keysOf(ctx, held.Handle+"_2")).To(ConsistOf(held.Key()))
		})

		It("Should rename a folder that holds the new name with a free suffix", func(
			ctx SpecContext,
		) {
			old, next := newCommand(), UniqueChannelName()
			Expect(declare(ctx, &old)).To(Succeed())
			held := x.folder(ctx, next, nil)
			Expect(renameBuiltin(ctx, old.Handle, next)).To(Succeed())
			Expect(keysOf(ctx, next)).To(ConsistOf(old.Key()))
			Expect(storedFolder(ctx, *held).Handle).To(Equal(next + "_2"))
		})
	})
})

var _ = Describe("Built-in channels across restarts", func() {
	It("Should keep the key of a built-in channel", func(ctx SpecContext) {
		store := DeferClose(storagetestutil.OpenLayer(ctx))
		declare := func() channel.Key {
			GinkgoHelper()
			node := testutil.OpenNode(
				ctx,
				distribution.LayerConfig{Storage: store.Layer},
			)
			defer func() { Expect(node.Close()).To(Succeed()) }()
			groupSvc := MustSucceed(group.OpenService(ctx, group.ServiceConfig{
				DB: node.DB,
			}))
			defer func() { Expect(groupSvc.Close()).To(Succeed()) }()
			statusSvc := MustSucceed(status.OpenService(ctx, status.ServiceConfig{
				DB: node.DB,
			}))
			defer func() { Expect(statusSvc.Close()).To(Succeed()) }()
			svc := MustSucceed(channel.OpenService(ctx, channel.ServiceConfig{
				Channel: node.Channel,
				TS:      node.Storage.TS,
				DB:      node.DB,
				Framer:  node.Framer,
				HostKey: node.Identity.HostKey,
				Status:  statusSvc,
				Group:   groupSvc,
			}))
			defer func() { Expect(svc.Close()).To(Succeed()) }()
			ch := channel.Channel{
				Handle:   "sy_restart",
				DataType: telem.JSONT,
				Virtual:  true,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Declare(ctx, &ch)
			})).To(Succeed())
			Expect(svc.IsBuiltin(ch.Key())).To(BeTrue())
			return ch.Key()
		}
		first := declare()
		Expect(declare()).To(Equal(first))
	})
})
