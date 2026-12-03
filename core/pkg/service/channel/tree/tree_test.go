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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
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
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

// display holds a channel through a weak link, so a delete of the channel keeps a
// tombstone of its path.
type display struct {
	Key     string
	Channel channel.Key
}

func (d display) GorpKey() string { return d.Key }

var _ = Describe("Service", Ordered, func() {
	var (
		db       *gorp.DB
		channels *channel.Service
		groups   *group.Service
		svc      *tree.Service
		displays *gorp.Table[string, display]
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		// display has no generated codec, so the store encodes with msgpack.
		db = DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
		StartRun(db.Run)
		groups = MustOpen(group.OpenService(ctx, group.ServiceConfig{
			DB:        db,
			NameRules: NameRules(),
			// channels opens after groups, so the hook reads it when it runs.
			DeleteMembers: map[resource.Type]group.DeleteMembers{
				resource.TypeChannel: func(
					ctx context.Context,
					tx gorp.Tx,
					folders []group.Key,
				) error {
					return channels.NewWriter(tx).DeleteTombstones(ctx, folders...)
				},
			},
		}))
		statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		channels = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
			Channel: node.Channel,
			Framer:  node.Framer,
			TS:      node.Storage.TS,
			DB:      db,
			HostKey: node.Identity.HostKey,
			Status:  statuses,
		}))
		displays = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, display]{
			DB:   db,
			Name: "display",
			References: []gorp.Reference[string, display]{
				gorp.NewKeyReference(
					gorp.KeyReferenceConfig[string, display, channel.Key]{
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
		svc = MustSucceed(tree.OpenService(tree.ServiceConfig{
			Channel: channels,
			Group:   groups,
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
	create := func(ctx SpecContext, name string, g group.Group) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     name,
			DataType: telem.Float32T,
			Virtual:  true,
			Group:    &g.Key,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		Expect(displays.NewCreate().
			Entry(&display{Key: UniqueChannelName(), Channel: ch.Key()}).
			Exec(ctx, db)).To(Succeed())
		return ch
	}
	// deleteShown creates a channel that a display shows in folder g and deletes it, so
	// a tombstone keeps its path.
	deleteShown := func(ctx SpecContext, g group.Group) channel.Channel {
		GinkgoHelper()
		ch := create(ctx, UniqueChannelName(), g)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Delete(ctx, ch.Key(), false)
		})).To(Succeed())
		return ch
	}
	entryOf := func(ch channel.Channel, path string) impact.Entry {
		return impact.Entry{
			Record: channel.ResourceID(ch.Key()),
			Effect: impact.EffectDelete,
			Path:   new(path),
		}
	}
	hiding := func(id resource.ID) func(resource.ID) bool {
		return func(other resource.ID) bool { return other != id }
	}
	folderExists := func(ctx SpecContext, g group.Group) bool {
		GinkgoHelper()
		return MustSucceed(groups.NewRetrieve().
			Where(group.MatchKeys(g.Key)).
			Exists(ctx, db))
	}

	Describe("OpenService", func() {
		It("Should refuse a config with no channel or group service", func() {
			Expect(tree.OpenService()).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("channel")),
				MatchError(ContainSubstring("group")),
			))
		})
	})

	Describe("PlanDelete", func() {
		It("Should list each tombstone of the folders with its path", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			dead := deleteShown(ctx, g)
			p := MustSucceed(svc.PlanDelete(ctx, db, []group.Key{g.Key}, nil))
			Expect(p.Records).To(Equal([]resource.ID{g.ResourceID()}))
			Expect(p.Entries).To(Equal([]impact.Entry{
				entryOf(dead, g.Name+"."+dead.Name),
			}))
			Expect(p.Token).ToNot(BeEmpty())
		})

		It("Should count a tombstone on a path through a folder the caller cannot see",
			func(ctx SpecContext) {
				parent := createFolder(ctx, nil)
				g := createFolder(ctx, &parent)
				deleteShown(ctx, g)
				p := MustSucceed(svc.PlanDelete(
					ctx,
					db,
					[]group.Key{g.Key},
					hiding(parent.ResourceID()),
				))
				Expect(p.Entries).To(BeEmpty())
				Expect(p.Hidden.Delete).To(BeEquivalentTo(1))
			})

		It("Should end the path of a tombstone in a stored folder cycle", func(
			ctx SpecContext,
		) {
			top := createFolder(ctx, nil)
			dead := deleteShown(ctx, top)
			below := createFolder(ctx, &top)
			// A v0.62 Core moved a folder with no check of its own chain, so an
			// upgraded store can hold a chain that comes back to a folder it passed.
			top.Parent = new(below.ResourceID())
			Expect(gorp.WrapWriter[group.Key, group.Group](db).Set(ctx, top)).
				To(Succeed())
			done := make(chan impact.Plan, 1)
			go func() {
				defer GinkgoRecover()
				done <- MustSucceed(svc.PlanDelete(ctx, db, []group.Key{top.Key}, nil))
			}()
			var p impact.Plan
			Eventually(done).WithTimeout(time.Second).Should(Receive(&p))
			Expect(p.Entries).To(Equal([]impact.Entry{
				entryOf(dead, below.Name+"."+top.Name+"."+dead.Name),
			}))
		})

		It("Should refuse a group that is not a channel folder", func(ctx SpecContext) {
			g := group.Group{Name: UniqueChannelName(), Scope: resource.TypeSchematic}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groups.NewWriter(tx).Create(ctx, &g)
			})).To(Succeed())
			Expect(
				svc.PlanDelete(ctx, db, []group.Key{g.Key}, nil),
			).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					g.ResourceID().String()+" is not a channel folder",
				)),
			))
		})
	})

	Describe("ApplyDelete", func() {
		It("Should delete the folders and their tombstones", func(ctx SpecContext) {
			g := createFolder(ctx, nil)
			deleteShown(ctx, g)
			planned := MustSucceed(svc.PlanDelete(ctx, db, []group.Key{g.Key}, nil))
			var applied impact.Plan
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				applied, err = svc.ApplyDelete(
					ctx,
					tx,
					[]group.Key{g.Key},
					planned.Token,
					nil,
				)
				return err
			})).To(Succeed())
			Expect(applied).To(Equal(planned))
			Expect(folderExists(ctx, g)).To(BeFalse())
			Expect(MustSucceed(channels.Tombstones(ctx, db, g.Key))).To(BeEmpty())
		})

		It("Should fail with the new plan when the token names another one", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			deleteShown(ctx, g)
			planned := MustSucceed(svc.PlanDelete(ctx, db, []group.Key{g.Key}, nil))
			later := deleteShown(ctx, g)
			err := db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.ApplyDelete(
					ctx,
					tx,
					[]group.Key{g.Key},
					planned.Token,
					nil,
				)
				return err
			})
			changed := MustBeOk(errors.AsType[impact.PlanChangedError](err))
			Expect(changed.Plan.Entries).To(ContainElement(
				entryOf(later, g.Name+"."+later.Name),
			))
			Expect(changed.Plan.Token).ToNot(Equal(planned.Token))
			Expect(folderExists(ctx, g)).To(BeTrue())
		})

		It("Should return only the records when the token is empty", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			deleteShown(ctx, g)
			var applied impact.Plan
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				applied, err = svc.ApplyDelete(ctx, tx, []group.Key{g.Key}, "", nil)
				return err
			})).To(Succeed())
			Expect(
				applied,
			).To(Equal(impact.Plan{Records: []resource.ID{g.ResourceID()}}))
			Expect(folderExists(ctx, g)).To(BeFalse())
		})

		It("Should refuse a folder that still holds a channel", func(ctx SpecContext) {
			g := createFolder(ctx, nil)
			dead := deleteShown(ctx, g)
			create(ctx, UniqueChannelName(), g)
			planned := MustSucceed(svc.PlanDelete(ctx, db, []group.Key{g.Key}, nil))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.ApplyDelete(
					ctx,
					tx,
					[]group.Key{g.Key},
					planned.Token,
					nil,
				)
				return err
			})).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"cannot delete group "+g.Name+" because it is not empty",
				)),
			))
			Expect(folderExists(ctx, g)).To(BeTrue())
			Expect(MustSucceed(channels.Tombstones(ctx, db, g.Key))).To(
				HaveExactElements(HaveField("Key", dead.Key())),
			)
		})

		It("Should refuse a folder that holds a folder the delete does not name", func(
			ctx SpecContext,
		) {
			parent := createFolder(ctx, nil)
			createFolder(ctx, &parent)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.ApplyDelete(ctx, tx, []group.Key{parent.Key}, "", nil)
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

	Describe("ReplacedEntries", func() {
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
				channels.PlanDelete(ctx, db, channel.Keys{live.Key()}),
			)
			return dead, live, effects
		}

		It("Should list the tombstone that the delete replaces, with its path", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			dead, live, effects := replaceShown(ctx, g)
			shown, hidden := MustSucceed2(svc.ReplacedEntries(
				ctx,
				db,
				[]resource.ID{channel.ResourceID(live.Key())},
				effects,
				nil,
			))
			Expect(shown).To(Equal([]impact.Entry{entryOf(dead, g.Name+"."+dead.Name)}))
			Expect(hidden).To(BeEmpty())
		})

		It("Should hide the tombstone whose folder the caller cannot see", func(
			ctx SpecContext,
		) {
			g := createFolder(ctx, nil)
			dead, live, effects := replaceShown(ctx, g)
			shown, hidden := MustSucceed2(svc.ReplacedEntries(
				ctx,
				db,
				[]resource.ID{channel.ResourceID(live.Key())},
				effects,
				hiding(g.ResourceID()),
			))
			Expect(shown).To(BeEmpty())
			Expect(
				hidden,
			).To(Equal([]impact.Entry{entryOf(dead, g.Name+"."+dead.Name)}))
		})
	})
})
