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
	var (
		db        *gorp.DB
		svc       *channel.Service
		statusSvc *status.Service
		groupSvc  *group.Service
	)
	BeforeEach(func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		db = node.DB
		var cfg channel.ServiceConfig
		cfg, groupSvc = serviceConfig(ctx, node, db)
		statusSvc = cfg.Status
		svc = MustOpen(channel.OpenService(ctx, cfg))
	})

	declare := func(ctx SpecContext, ch *channel.Channel) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Declare(ctx, ch)
		})
	}

	create := func(ctx SpecContext, ch *channel.Channel) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, ch)
		})).To(Succeed())
	}

	createFolder := func(ctx SpecContext, g *group.Group) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return groupSvc.NewWriter(tx).Create(ctx, g)
		})).To(Succeed())
	}

	retrieve := func(ctx SpecContext, name string) []channel.Channel {
		GinkgoHelper()
		var res []channel.Channel
		Expect(svc.NewRetrieve().
			Where(channel.MatchNames(name)).
			Entries(&res).
			Exec(ctx, db)).To(Succeed())
		return res
	}

	command := func() channel.Channel {
		return channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.JSONT,
			Virtual:  true,
		}
	}

	freeCommand := func() channel.Channel {
		ch := command()
		ch.RawKey = channel.FreeKey
		return ch
	}

	It("Should create a channel when no channel holds the name", func(ctx SpecContext) {
		ch := command()
		Expect(declare(ctx, &ch)).To(Succeed())
		Expect(ch.Key()).ToNot(BeZero())
		Expect(svc.IsBuiltin(ch.Key())).To(BeTrue())
		Expect(retrieve(ctx, ch.Name)).To(HaveLen(1))
	})

	It("Should tell built-in keys from the free and leased keys around them", func(
		ctx SpecContext,
	) {
		stored := func() channel.Channel {
			return channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float64T,
			}
		}
		before, beforeStored := freeCommand(), stored()
		create(ctx, &before)
		create(ctx, &beforeStored)
		free, leased := freeCommand(), stored()
		Expect(declare(ctx, &free)).To(Succeed())
		Expect(declare(ctx, &leased)).To(Succeed())
		after, afterStored := freeCommand(), stored()
		create(ctx, &after)
		create(ctx, &afterStored)
		Expect(free.Free()).To(BeTrue())
		Expect(leased.Free()).To(BeFalse())
		for _, ch := range []channel.Channel{free, leased} {
			Expect(svc.IsBuiltin(ch.Key())).To(BeTrue())
		}
		for _, ch := range []channel.Channel{before, beforeStored, after, afterStored} {
			Expect(svc.IsBuiltin(ch.Key())).To(BeFalse())
		}
	})

	It("Should adopt a channel of the same data type and virtual flag", func(
		ctx SpecContext,
	) {
		held := command()
		create(ctx, &held)
		ch := command()
		ch.Name = held.Name
		Expect(declare(ctx, &ch)).To(Succeed())
		Expect(ch.Key()).To(Equal(held.Key()))
		Expect(svc.IsBuiltin(held.Key())).To(BeTrue())
	})

	It("Should take an adopted channel out of the license count", func(
		ctx SpecContext,
	) {
		held := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float64T,
		}
		create(ctx, &held)
		base := svc.CountLimited()
		ch := channel.Channel{
			Name:     held.Name,
			DataType: telem.Float64T,
		}
		Expect(declare(ctx, &ch)).To(Succeed())
		Expect(svc.CountLimited()).To(Equal(base - 1))
	})

	It("Should rename a channel of another shape with the first free suffix", func(
		ctx SpecContext,
	) {
		held := command()
		held.DataType = telem.Float32T
		create(ctx, &held)
		taken := command()
		taken.Name = held.Name + "_2"
		create(ctx, &taken)
		ch := command()
		ch.Name = held.Name
		Expect(declare(ctx, &ch)).To(Succeed())
		Expect(ch.Key()).ToNot(Equal(held.Key()))
		renamed := retrieve(ctx, held.Name+"_3")
		Expect(renamed).To(HaveLen(1))
		Expect(renamed[0].Key()).To(Equal(held.Key()))
		var warnings []status.Status[any]
		Expect(statusSvc.NewRetrieve[any]().
			Where(status.MatchNames[any](held.Name+"_3")).
			Entries(&warnings).
			Exec(ctx, db)).To(Succeed())
		Expect(warnings).To(HaveLen(1))
		Expect(warnings[0].Variant).To(Equal(status.VariantWarning))
		Expect(warnings[0].Message).To(Equal("Renamed channel"))
		Expect(warnings[0].Description).To(Equal(
			"The Core needs the name " + held.Name + " for a built-in channel, so " +
				"the channel " + held.Name + " is now " + held.Name + "_3. Update " +
				"each calculation, Arc program, and script that names " +
				held.Name + ".",
		))
	})

	It("Should rename every other holder of the name when it adopts one", func(
		ctx SpecContext,
	) {
		// Create refuses a held name, so only a store from before has two holders.
		fresh := testutil.NewNode(ctx)
		name := UniqueChannelName()
		other := channel.Channel{
			Name:     name,
			RawKey:   distchannel.NewKey(node.KeyFree, 7),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		held := channel.Channel{
			Name:     name,
			RawKey:   distchannel.NewKey(node.KeyFree, 8),
			DataType: telem.JSONT,
			Virtual:  true,
		}
		createStored(ctx, fresh.DB, other, held)
		freshSvc := openService(ctx, fresh)
		ch := channel.Channel{Name: name, DataType: telem.JSONT, Virtual: true}
		Expect(fresh.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return freshSvc.NewWriter(tx).Declare(ctx, &ch)
		})).To(Succeed())
		Expect(ch.Key()).To(Equal(held.Key()))
		var renamed []channel.Channel
		Expect(freshSvc.NewRetrieve().
			Where(channel.MatchNames(name+"_2")).
			Entries(&renamed).
			Exec(ctx, fresh.DB)).To(Succeed())
		Expect(renamed).To(HaveLen(1))
		Expect(renamed[0].Key()).To(Equal(other.Key()))
	})

	It(
		"Should create at the top level and leave a folder channel of the name",
		func(ctx SpecContext) {
			g := group.Group{Name: "folder", Scope: resource.TypeChannel}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groupSvc.NewWriter(tx).Create(ctx, &g)
			})).To(Succeed())
			held := command()
			held.Group = &g.Key
			create(ctx, &held)
			ch := command()
			ch.Name = held.Name
			Expect(declare(ctx, &ch)).To(Succeed())
			Expect(ch.Key()).ToNot(Equal(held.Key()))
			Expect(ch.Group).To(BeNil())
			Expect(channel.KeysFromChannels(retrieve(ctx, held.Name))).
				To(ConsistOf(held.Key(), ch.Key()))
			// The user can still empty the folder and delete it.
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := svc.NewWriter(tx).Delete(ctx, held.Key(), false); err != nil {
					return err
				}
				return groupSvc.NewWriter(tx).Delete(ctx, g.Key)
			})).To(Succeed())
		},
	)

	It("Should skip a suffix that a folder beside the renamed channel holds", func(
		ctx SpecContext,
	) {
		held := command()
		held.DataType = telem.Float32T
		create(ctx, &held)
		createFolder(
			ctx,
			&group.Group{Name: held.Name + "_2", Scope: resource.TypeChannel},
		)
		// A folder in another folder holds no name at the top level.
		parent := group.Group{Name: "folder", Scope: resource.TypeChannel}
		createFolder(ctx, &parent)
		nested := group.Group{Name: held.Name + "_3", Scope: resource.TypeChannel}
		nested.Parent = new(group.ResourceID(parent.Key))
		createFolder(ctx, &nested)
		ch := command()
		ch.Name = held.Name
		Expect(declare(ctx, &ch)).To(Succeed())
		renamed := retrieve(ctx, held.Name+"_3")
		Expect(renamed).To(HaveLen(1))
		Expect(renamed[0].Key()).To(Equal(held.Key()))
	})

	Describe("A folder that holds the name", func() {
		retrieveFolder := func(ctx SpecContext, key group.Key) group.Group {
			GinkgoHelper()
			var g group.Group
			Expect(groupSvc.NewRetrieve().
				Where(group.MatchKeys(key)).
				Entry(&g).
				Exec(ctx, db)).To(Succeed())
			return g
		}

		DescribeTable("Should rename a folder at the root with the first free suffix",
			func(ctx SpecContext, take func(SpecContext, string), suffix string) {
				ch := command()
				held := group.Group{Name: ch.Name, Scope: resource.TypeChannel}
				createFolder(ctx, &held)
				member := command()
				member.Group = &held.Key
				create(ctx, &member)
				take(ctx, ch.Name+"_2")
				Expect(declare(ctx, &ch)).To(Succeed())
				Expect(svc.IsBuiltin(ch.Key())).To(BeTrue())
				Expect(ch.Group).To(BeNil())
				Expect(retrieveFolder(ctx, held.Key).Name).To(Equal(ch.Name + suffix))
				members := retrieve(ctx, member.Name)
				Expect(members).To(HaveLen(1))
				Expect(members[0].Group).To(HaveValue(Equal(held.Key)))
				var warnings []status.Status[any]
				Expect(statusSvc.NewRetrieve[any]().
					Where(status.MatchNames[any](ch.Name+suffix)).
					Entries(&warnings).
					Exec(ctx, db)).To(Succeed())
				Expect(warnings).To(HaveLen(1))
				Expect(warnings[0].Variant).To(Equal(status.VariantWarning))
				Expect(warnings[0].Message).To(Equal("Renamed folder"))
				Expect(warnings[0].Description).To(Equal(
					"The Core needs the name " + ch.Name + " for a built-in " +
						"channel, so the folder " + ch.Name + " is now " + ch.Name +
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
					taken := command()
					taken.Name = name
					create(ctx, &taken)
				},
				"_3",
			),
			Entry(
				"past a folder at the root that holds the first suffix",
				func(ctx SpecContext, name string) {
					GinkgoHelper()
					createFolder(
						ctx,
						&group.Group{Name: name, Scope: resource.TypeChannel},
					)
				},
				"_3",
			),
		)

		It("Should rename a folder of the name at the top of each project", func(
			ctx SpecContext,
		) {
			ch := command()
			// The projects do not exist, so the spec stores each folder with no check.
			store := func(p uuid.UUID, name string) group.Key {
				GinkgoHelper()
				g := group.Group{
					Key:   uuid.New(),
					Name:  name,
					Scope: resource.TypeChannel,
					Parent: &resource.ID{
						Type: resource.TypeProject, Key: p.String(),
					},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return gorp.WrapWriter[group.Key, *group.Group](tx).Set(ctx, &g)
				})).To(Succeed())
				return g.Key
			}
			stand3, stand4 := uuid.New(), uuid.New()
			first, second := store(stand3, ch.Name), store(stand4, ch.Name)
			store(stand4, ch.Name+"_2")
			Expect(declare(ctx, &ch)).To(Succeed())
			Expect(svc.IsBuiltin(ch.Key())).To(BeTrue())
			Expect(retrieveFolder(ctx, first).Name).To(Equal(ch.Name + "_2"))
			Expect(retrieveFolder(ctx, second).Name).To(Equal(ch.Name + "_3"))
			var warnings []status.Status[any]
			Expect(statusSvc.NewRetrieve[any]().
				Where(status.MatchNames[any](ch.Name+"_2", ch.Name+"_3")).
				Entries(&warnings).
				Exec(ctx, db)).To(Succeed())
			Expect(warnings).To(ConsistOf(
				HaveField("Name", ch.Name+"_2"),
				HaveField("Name", ch.Name+"_3"),
			))
		})

		It("Should leave a folder of the name inside another folder", func(
			ctx SpecContext,
		) {
			ch := command()
			parent := group.Group{Name: "folder", Scope: resource.TypeChannel}
			createFolder(ctx, &parent)
			inner := group.Group{Name: ch.Name, Scope: resource.TypeChannel}
			inner.Parent = new(group.ResourceID(parent.Key))
			createFolder(ctx, &inner)
			Expect(declare(ctx, &ch)).To(Succeed())
			Expect(svc.IsBuiltin(ch.Key())).To(BeTrue())
			Expect(retrieveFolder(ctx, inner.Key).Name).To(Equal(ch.Name))
		})
	})

	Describe("A name that a project holds", func() {
		var stand3, stand4 project.Project
		BeforeEach(func(ctx SpecContext) {
			stand3 = project.Project{Key: uuid.New(), Name: UniqueChannelName()}
			stand4 = project.Project{Key: uuid.New(), Name: UniqueChannelName()}
			MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: db}))
			for _, p := range []*project.Project{&stand3, &stand4} {
				Expect(gorp.WrapWriter[project.Key, *project.Project](db).Set(ctx, p)).
					To(Succeed())
			}
		})
		// hold creates a channel named name at the top of stand3, a folder of that name
		// at the top of stand4, and a channel of the first suffix in stand4.
		hold := func(ctx SpecContext, name string) (channel.Channel, group.Group) {
			GinkgoHelper()
			ch := command()
			ch.Name, ch.Project = name, &stand3.Key
			create(ctx, &ch)
			g := group.Group{
				Name:   name,
				Scope:  resource.TypeChannel,
				Parent: new(stand4.ResourceID()),
			}
			createFolder(ctx, &g)
			taken := command()
			taken.Name, taken.Project = name+"_2", &stand4.Key
			create(ctx, &taken)
			return ch, g
		}
		expectRenamed := func(
			ctx SpecContext,
			ch channel.Channel,
			g group.Group,
			need string,
		) {
			GinkgoHelper()
			var moved channel.Channel
			Expect(svc.NewRetrieve().
				Where(channel.MatchKeys(ch.Key())).
				Entry(&moved).
				Exec(ctx, db)).To(Succeed())
			Expect(moved.Name).To(Equal(ch.Name + "_2"))
			Expect(moved.Project).To(HaveValue(Equal(stand3.Key)))
			var folder group.Group
			Expect(groupSvc.NewRetrieve().
				Where(group.MatchKeys(g.Key)).
				Entry(&folder).
				Exec(ctx, db)).To(Succeed())
			Expect(folder.Name).To(Equal(g.Name + "_3"))
			Expect(folder.Parent).To(HaveValue(Equal(stand4.ResourceID())))
			var warnings []status.Status[any]
			Expect(statusSvc.NewRetrieve[any]().
				Where(status.MatchNames[any](ch.Name+"_2", ch.Name+"_3")).
				Entries(&warnings).
				Exec(ctx, db)).To(Succeed())
			because := ContainSubstring(
				"The Core needs the name " + ch.Name + " for " + need + ",",
			)
			Expect(warnings).To(ConsistOf(
				And(
					HaveField("Name", ch.Name+"_2"),
					HaveField("Message", "Renamed channel"),
					HaveField("Description", because),
				),
				And(
					HaveField("Name", ch.Name+"_3"),
					HaveField("Message", "Renamed folder"),
					HaveField("Description", because),
				),
			))
		}

		It("Should give a new built-in channel the name and rename each holder in its "+
			"project", func(ctx SpecContext) {
			ch := command()
			held, folder := hold(ctx, ch.Name)
			Expect(declare(ctx, &ch)).To(Succeed())
			Expect(ch.Key()).ToNot(Equal(held.Key()))
			Expect(ch.Project).To(BeNil())
			expectRenamed(ctx, held, folder, "a built-in channel")
		})

		It("Should free the name for another need", func(ctx SpecContext) {
			name := UniqueChannelName()
			held, folder := hold(ctx, name)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Vacate(ctx, name, "its metrics folder")
			})).To(Succeed())
			expectRenamed(ctx, held, folder, "its metrics folder")
			createFolder(ctx, &group.Group{Name: name, Scope: resource.TypeChannel})
		})
	})

	It("Should refuse to free a name that a built-in channel holds", func(
		ctx SpecContext,
	) {
		ch := command()
		Expect(declare(ctx, &ch)).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Vacate(ctx, ch.Name, "its metrics folder")
		})).To(MatchError(`built-in channel "` + ch.Name + `" holds the name`))
		Expect(retrieve(ctx, ch.Name)).To(HaveLen(1))
	})

	It("Should let a renamed user channel be deleted", func(ctx SpecContext) {
		held := command()
		held.DataType = telem.Float32T
		create(ctx, &held)
		ch := command()
		ch.Name = held.Name
		Expect(declare(ctx, &ch)).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Delete(ctx, held.Key(), false)
		})).To(Succeed())
	})

	It("Should refuse a name that a built-in of another shape holds", func(
		ctx SpecContext,
	) {
		first := command()
		Expect(declare(ctx, &first)).To(Succeed())
		second := command()
		second.Name = first.Name
		second.DataType = telem.Float32T
		Expect(declare(ctx, &second)).To(MatchError(
			ContainSubstring(
				`built-in channel "` + first.Name +
					`" has another data type or virtual flag`,
			),
		))
	})

	Describe("Rolled back Declare", func() {
		// rollBack declares ch in a transaction that end then rolls back.
		rollBack := func(
			ctx SpecContext,
			ch *channel.Channel,
			end func(gorp.Tx) error,
		) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := svc.NewWriter(tx).Declare(ctx, ch); err != nil {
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
					create(ctx, &held)
				}
				rollBack(ctx, &ch, end)
				Expect(svc.IsBuiltin(ch.Key())).To(BeFalse())
			},
			Entry(
				"a new channel whose transaction returns an error",
				command,
				false,
				bodyFails,
			),
			Entry(
				"a new channel whose commit a later hook fails",
				command,
				false,
				laterHookFails,
			),
			Entry(
				"an adopted leased channel whose commit a later hook fails",
				command,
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
			ch := command()
			Expect(declare(ctx, &ch)).To(Succeed())
			again := command()
			again.Name = ch.Name
			rollBack(ctx, &again, laterHookFails)
			Expect(again.Key()).To(Equal(ch.Key()))
			Expect(svc.IsBuiltin(ch.Key())).To(BeTrue())
		})
	})

	Describe("Guards", func() {
		guardError := func(verb, name string) OmegaMatcher {
			return SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"can't "+verb+" built-in channel \""+name+"\"",
				)),
			)
		}
		var ch channel.Channel
		BeforeEach(func(ctx SpecContext) {
			ch = command()
			Expect(declare(ctx, &ch)).To(Succeed())
		})

		It("Should refuse to delete a built-in channel", func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, ch.Key(), false)
			})).To(guardError("delete", ch.Name))
		})

		It("Should refuse to rename a built-in channel", func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Rename(ctx, ch.Key(), "renamed", false)
			})).To(guardError("rename", ch.Name))
		})

		It("Should refuse to move a built-in channel", func(ctx SpecContext) {
			g := group.Group{Name: "folder", Scope: resource.TypeChannel}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groupSvc.NewWriter(tx).Create(ctx, &g)
			})).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).SetGroup(ctx, &g.Key, ch.Key())
			})).To(guardError("move", ch.Name))
		})
	})

	Describe("RenameBuiltin", func() {
		renameBuiltin := func(ctx SpecContext, from, next string) error {
			return db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).RenameBuiltin(ctx, from, next)
			})
		}

		It("Should rename a built-in so that Declare keeps its key", func(
			ctx SpecContext,
		) {
			old := command()
			Expect(declare(ctx, &old)).To(Succeed())
			next := UniqueChannelName()
			Expect(renameBuiltin(ctx, old.Name, next)).To(Succeed())
			Expect(retrieve(ctx, old.Name)).To(BeEmpty())
			ch := command()
			ch.Name = next
			Expect(declare(ctx, &ch)).To(Succeed())
			Expect(ch.Key()).To(Equal(old.Key()))
		})

		It("Should do nothing when no virtual channel holds the old name", func(
			ctx SpecContext,
		) {
			held := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.TimestampT,
			}
			create(ctx, &held)
			next := UniqueChannelName()
			Expect(renameBuiltin(ctx, held.Name, next)).To(Succeed())
			Expect(renameBuiltin(ctx, UniqueChannelName(), next)).To(Succeed())
			Expect(retrieve(ctx, held.Name)).To(HaveLen(1))
			Expect(retrieve(ctx, next)).To(BeEmpty())
		})

		It("Should rename a channel that holds the new name with a free suffix", func(
			ctx SpecContext,
		) {
			old := command()
			Expect(declare(ctx, &old)).To(Succeed())
			user := command()
			create(ctx, &user)
			Expect(renameBuiltin(ctx, old.Name, user.Name)).To(Succeed())
			held := retrieve(ctx, user.Name)
			Expect(held).To(HaveLen(1))
			Expect(held[0].Key()).To(Equal(old.Key()))
			moved := retrieve(ctx, user.Name+"_2")
			Expect(moved).To(HaveLen(1))
			Expect(moved[0].Key()).To(Equal(user.Key()))
		})

		It("Should rename a folder that holds the new name with a free suffix", func(
			ctx SpecContext,
		) {
			old := command()
			Expect(declare(ctx, &old)).To(Succeed())
			held := group.Group{Name: UniqueChannelName(), Scope: resource.TypeChannel}
			createFolder(ctx, &held)
			next := held.Name
			Expect(renameBuiltin(ctx, old.Name, next)).To(Succeed())
			renamed := retrieve(ctx, next)
			Expect(renamed).To(HaveLen(1))
			Expect(renamed[0].Key()).To(Equal(old.Key()))
			var folder group.Group
			Expect(groupSvc.NewRetrieve().
				Where(group.MatchKeys(held.Key)).
				Entry(&folder).
				Exec(ctx, db)).To(Succeed())
			Expect(folder.Name).To(Equal(next + "_2"))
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
				DB:        node.DB,
				NameRules: NameRules(),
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
				Name:     "sy_restart",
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
