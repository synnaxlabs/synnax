// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package gorp_test

import (
	"context"
	"slices"
	"strconv"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

type ownProject struct{ Key string }

func (p ownProject) GorpKey() string { return p.Key }

type ownChannel struct{ Key, Project string }

func (c ownChannel) GorpKey() string { return c.Key }

type ownTask struct{ Key, Project string }

func (t ownTask) GorpKey() string { return t.Key }

// ownLinked has the key of the ownMigrating that owns it.
type ownLinked struct{ Key, Channel string }

func (l ownLinked) GorpKey() string { return l.Key }

// ownMigrating is an entry of a table that opens with a migration.
type ownMigrating struct{ Key, Project string }

func (m ownMigrating) GorpKey() string { return m.Key }

// ownConfig has the key of the task that owns it.
type ownConfig struct{ Key, Channel string }

func (c ownConfig) GorpKey() string { return c.Key }

type ownView struct {
	Key, Project string
	// Channels are weak links.
	Channels []string
	Config   string
}

func (v ownView) GorpKey() string { return v.Key }

// ownLoop has the key of the entry of the table "owned" that owns it.
type ownLoop struct{ Key, Owned string }

func (l ownLoop) GorpKey() string { return l.Key }

// ownRange holds channels of any owner.
type ownRange struct{ Key, Channel string }

func (r ownRange) GorpKey() string { return r.Key }

// ownedBy returns the Owner reference named name, to the entry of table that owner
// returns the key of.
func ownedBy[E gorp.Entry[string]](
	name, table string,
	owner func(E) string,
) *gorp.KeyReference[string, E, string] {
	return placedIn(name, table, true, owner)
}

// placedIn returns the Place reference named name, to the entry of table that target
// returns the key of.
func placedIn[E gorp.Entry[string]](
	name, table string,
	owner bool,
	target func(E) string,
) *gorp.KeyReference[string, E, string] {
	return gorp.NewKeyReference(gorp.KeyReferenceConfig[string, E, string]{
		Name:     name,
		Table:    table,
		OnDelete: gorp.Cascade,
		Kind:     gorp.Place,
		Owner:    owner,
		Targets:  func(e E) []string { return present(target(e)) },
	})
}

// using returns the Use reference named name, to the entry of table that target returns
// the key of.
func using[E gorp.Entry[string]](
	name, table string,
	target func(E) string,
) *gorp.KeyReference[string, E, string] {
	return gorp.NewKeyReference(gorp.KeyReferenceConfig[string, E, string]{
		Name:     name,
		Table:    table,
		OnDelete: gorp.Restrict,
		Kind:     gorp.Use,
		Targets:  func(e E) []string { return present(target(e)) },
	})
}

// present returns the key k alone, or nil when k is empty.
func present(k string) []string {
	if k == "" {
		return nil
	}
	return []string{k}
}

var _ = Describe("Owner", func() {
	var (
		db       *gorp.DB
		projects *gorp.Table[string, *ownProject]
		channels *gorp.Table[string, *ownChannel]
		tasks    *gorp.Table[string, *ownTask]
		configs  *gorp.Table[string, *ownConfig]
		views    *gorp.Table[string, *ownView]
		ranges   *gorp.Table[string, *ownRange]
	)
	// openDB wraps store as db and starts its Run.
	openDB := func(store kv.DB) {
		GinkgoHelper()
		db = DeferClose(gorp.Wrap(store, gorp.WithCodec(msgpack.Codec)))
		StartRun(db.Run)
	}
	// openTables opens each table on db and stores two projects, with channels and
	// tasks in and out of them.
	openTables := func(ctx context.Context) {
		GinkgoHelper()
		projects = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *ownProject]{
			DB:   db,
			Name: "project",
		}))
		channels = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *ownChannel]{
			DB:   db,
			Name: "channel",
			References: []gorp.Reference[string, *ownChannel]{ownedBy(
				"project", "project", func(c *ownChannel) string { return c.Project },
			)},
			Issued: func(string) bool { return true },
		}))
		tasks = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *ownTask]{
			DB:   db,
			Name: "task",
			References: []gorp.Reference[string, *ownTask]{ownedBy(
				"project", "project", func(t *ownTask) string { return t.Project },
			)},
		}))
		configs = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *ownConfig]{
			DB:   db,
			Name: "config",
			References: []gorp.Reference[string, *ownConfig]{
				ownedBy("key", "task", func(c *ownConfig) string { return c.Key }),
				using("channel", "channel", func(c *ownConfig) string {
					return c.Channel
				}),
			},
		}))
		views = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *ownView]{
			DB:   db,
			Name: "view",
			References: []gorp.Reference[string, *ownView]{
				ownedBy("project", "project", func(v *ownView) string {
					return v.Project
				}),
				gorp.NewKeyReference(
					gorp.KeyReferenceConfig[string, *ownView, string]{
						Name:     "channels",
						Table:    "channel",
						OnDelete: gorp.Weak,
						Kind:     gorp.Use,
						Targets:  func(v *ownView) []string { return v.Channels },
						Locate: func(v *ownView, target string) []string {
							for i, c := range v.Channels {
								if c == target {
									return []string{"channels", strconv.Itoa(i)}
								}
							}
							return nil
						},
					},
				),
				using("config", "config", func(v *ownView) string { return v.Config }),
			},
		}))
		ranges = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *ownRange]{
			DB:            db,
			Name:          "range",
			LinksAnyOwner: true,
			References: []gorp.Reference[string, *ownRange]{
				using("channel", "channel", func(r *ownRange) string {
					return r.Channel
				}),
			},
		}))
		Expect(projects.NewCreate().Entries(&[]*ownProject{
			{Key: "stand_3"}, {Key: "stand_4"},
		}).Exec(ctx, db)).To(Succeed())
		Expect(channels.NewCreate().Entries(&[]*ownChannel{
			{Key: "pt_3", Project: "stand_3"},
			{Key: "pt_4", Project: "stand_4"},
			{Key: "ambient"},
		}).Exec(ctx, db)).To(Succeed())
		Expect(tasks.NewCreate().Entries(&[]*ownTask{
			{Key: "read_3", Project: "stand_3"}, {Key: "read"},
		}).Exec(ctx, db)).To(Succeed())
	}
	BeforeEach(func(ctx SpecContext) {
		openDB(memkv.New())
		openTables(ctx)
	})
	createView := func(ctx context.Context, tx gorp.Tx, v ownView) error {
		return views.NewCreate().Entry(&v).Exec(ctx, tx)
	}
	createConfig := func(ctx context.Context, tx gorp.Tx, c ownConfig) error {
		return configs.NewCreate().Entry(&c).Exec(ctx, tx)
	}
	moveChannel := func(ctx context.Context, tx gorp.Tx, key, project string) error {
		c := ownChannel{Key: key, Project: project}
		return channels.NewCreate().Entry(&c).Exec(ctx, tx)
	}
	moveTask := func(ctx context.Context, tx gorp.Tx, key, project string) error {
		t := ownTask{Key: key, Project: project}
		return tasks.NewCreate().Entry(&t).Exec(ctx, tx)
	}
	// crosses matches a validation error that lists exactly links.
	crosses := func(links ...gorp.CrossedLink) OmegaMatcher {
		return SatisfyAll(
			MatchError(validate.ErrValidation),
			WithTransform(func(err error) []gorp.CrossedLink {
				owner, ok := errors.AsType[gorp.OwnerError](err)
				if !ok {
					return nil
				}
				return owner.Links
			}, ConsistOf(links)),
		)
	}
	target := func(table, key string) gorp.Target {
		return gorp.Target{Table: table, Key: key}
	}
	stand3, stand4 := target("project", "stand_3"), target("project", "stand_4")

	Describe("A write that adds a link", func() {
		DescribeTable("Should accept it",
			func(ctx SpecContext, v ownView) {
				Expect(createView(ctx, db, v)).To(Succeed())
			},
			Entry("to an entry of the same owner",
				ownView{Key: "v", Project: "stand_3", Channels: []string{"pt_3"}}),
			Entry("from an owned entry to one with no owner",
				ownView{Key: "v", Project: "stand_3", Channels: []string{"ambient"}}),
			Entry("between two entries with no owner",
				ownView{Key: "v", Channels: []string{"ambient"}}),
			Entry("to an entry that is gone",
				ownView{Key: "v", Project: "stand_3", Channels: []string{"gone"}}),
		)

		DescribeTable("Should refuse it",
			func(ctx SpecContext, v ownView, holderOwner gorp.Target, path string) {
				err := createView(ctx, db, v)
				Expect(err).To(crosses(gorp.CrossedLink{
					Holder:      target("view", "v"),
					HolderOwner: holderOwner,
					Target:      target("channel", "pt_4"),
					TargetOwner: stand4,
					Reference:   "channels",
				}))
				Expect(err).To(MatchError(HavePrefix(path + ": view v ")))
			},
			Entry("to an entry of another owner",
				ownView{
					Key: "v", Project: "stand_3", Channels: []string{"pt_3", "pt_4"},
				}, stand3, "channels.1"),
			Entry("from an entry with no owner to an owned one",
				ownView{Key: "v", Channels: []string{"pt_4"}},
				gorp.Target{}, "channels.0"),
		)

		It("Should name both owners in the error", func(ctx SpecContext) {
			Expect(createView(
				ctx,
				db,
				ownView{Key: "v", Project: "stand_3", Channels: []string{"pt_4"}},
			)).To(MatchError(ContainSubstring(
				"view v belongs to project stand_3 and cannot reference channel pt_4 " +
					"of project stand_4 through channels",
			)))
			Expect(createView(
				ctx, db, ownView{Key: "v", Channels: []string{"pt_4"}},
			)).To(MatchError(ContainSubstring(
				"view v has no owner and cannot reference channel pt_4 of project " +
					"stand_4 through channels",
			)))
		})

		It("Should follow the owner of an owner", func(ctx SpecContext) {
			Expect(createConfig(ctx, db, ownConfig{Key: "read_3", Channel: "pt_3"})).
				To(Succeed())
			Expect(createConfig(ctx, db, ownConfig{Key: "read", Channel: "ambient"})).
				To(Succeed())
			link := gorp.CrossedLink{
				Holder:      target("config", "read_3"),
				HolderOwner: stand3,
				Target:      target("channel", "pt_4"),
				TargetOwner: stand4,
				Reference:   "channel",
			}
			Expect(createConfig(ctx, db, ownConfig{Key: "read_3", Channel: "pt_4"})).
				To(crosses(link))
			link.Holder, link.HolderOwner = target("config", "read"), gorp.Target{}
			Expect(createConfig(ctx, db, ownConfig{Key: "read", Channel: "pt_4"})).
				To(crosses(link))
			Expect(createView(
				ctx, db, ownView{Key: "v", Project: "stand_4", Config: "read_3"},
			)).To(crosses(gorp.CrossedLink{
				Holder:      target("view", "v"),
				HolderOwner: stand4,
				Target:      target("config", "read_3"),
				TargetOwner: stand3,
				Reference:   "config",
			}))
		})

		It("Should accept any owner from a table with LinksAnyOwner", func(
			ctx SpecContext,
		) {
			for _, c := range []string{"pt_3", "pt_4", "ambient"} {
				Expect(ranges.NewCreate().Entry(&ownRange{Key: c, Channel: c}).
					Exec(ctx, db)).To(Succeed())
			}
			Expect(moveChannel(ctx, db, "pt_3", "stand_4")).To(Succeed())
		})
	})

	Describe("A stored link that crosses", func() {
		// An unchecked write stores the link, as a release without the check did.
		BeforeEach(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return views.NewUncheckedWriter(tx).Set(ctx, &ownView{
					Key: "v", Project: "stand_3", Channels: []string{"pt_4"},
				})
			})).To(Succeed())
		})

		It("Should stay through a write that adds another link", func(
			ctx SpecContext,
		) {
			Expect(createView(ctx, db, ownView{
				Key: "v", Project: "stand_3", Channels: []string{"pt_3", "pt_4"},
			})).To(Succeed())
		})

		It("Should stay through a write while the index loads", func(ctx SpecContext) {
			gated := &gatedKV{
				DB:      memkv.New(),
				match:   []byte("ownView"),
				held:    make(chan struct{}),
				release: make(chan struct{}),
			}
			release := sync.OnceFunc(func() { close(gated.release) })
			openDB(gated)
			crossing := ownView{
				Key: "v", Project: "stand_3", Channels: []string{"pt_4"},
			}
			Expect(gorp.WrapWriter[string, *ownView](db).Set(ctx, &crossing)).
				To(Succeed())
			openTables(ctx)
			DeferCleanup(release)
			Eventually(gated.held).Should(BeClosed())
			written := make(chan error, 1)
			go func() { written <- createView(ctx, db, crossing) }()
			Consistently(written).ShouldNot(Receive())
			release()
			Eventually(written).Should(Receive(BeNil()))
		})

		It("Should be refused when a write adds it again", func(ctx SpecContext) {
			Expect(createView(ctx, db, ownView{Key: "v", Project: "stand_3"})).
				To(Succeed())
			Expect(createView(ctx, db, ownView{
				Key: "v", Project: "stand_3", Channels: []string{"pt_4"},
			})).To(MatchError(validate.ErrValidation))
		})
	})

	Describe("A write that changes an owner", func() {
		viewLink := gorp.CrossedLink{
			Holder:      gorp.Target{Table: "view", Key: "v"},
			HolderOwner: gorp.Target{Table: "project", Key: "stand_3"},
			Target:      gorp.Target{Table: "channel", Key: "pt_3"},
			TargetOwner: gorp.Target{Table: "project", Key: "stand_4"},
			Reference:   "channels",
		}

		It("Should refuse to move an entry away from one that it holds", func(
			ctx SpecContext,
		) {
			v := ownView{Key: "v", Project: "stand_3", Channels: []string{"pt_3"}}
			Expect(createView(ctx, db, v)).To(Succeed())
			moved := viewLink
			moved.HolderOwner, moved.TargetOwner = stand4, stand3
			v.Project = "stand_4"
			Expect(createView(ctx, db, v)).To(crosses(moved))
			moved.HolderOwner = gorp.Target{}
			v.Project = ""
			Expect(createView(ctx, db, v)).To(crosses(moved))
		})

		It("Should refuse to move an entry away from one that holds it", func(
			ctx SpecContext,
		) {
			Expect(createView(ctx, db, ownView{
				Key: "v", Project: "stand_3", Channels: []string{"pt_3"},
			})).To(Succeed())
			Expect(moveChannel(ctx, db, "pt_3", "stand_4")).To(crosses(viewLink))
			c := &ownChannel{}
			Expect(channels.NewRetrieve().
				Where(gorp.MatchKeys[string, *ownChannel]("pt_3")).
				Entry(&c).
				Exec(ctx, db)).To(Succeed())
			Expect(c.Project).To(Equal("stand_3"))
		})

		It("Should let an entry with no owner take one that only its owner uses", func(
			ctx SpecContext,
		) {
			Expect(createView(ctx, db, ownView{
				Key: "v", Project: "stand_3", Channels: []string{"ambient"},
			})).To(Succeed())
			Expect(moveChannel(ctx, db, "ambient", "stand_3")).To(Succeed())
			Expect(moveChannel(ctx, db, "ambient", "")).To(Succeed())
			Expect(createView(ctx, db, ownView{
				Key: "w", Channels: []string{"ambient"},
			})).To(Succeed())
			Expect(moveChannel(ctx, db, "ambient", "stand_3")).To(crosses(
				gorp.CrossedLink{
					Holder:      target("view", "w"),
					Target:      target("channel", "ambient"),
					TargetOwner: stand3,
					Reference:   "channels",
				},
			))
		})

		DescribeTable("Should check a move of both ends in one transaction once",
			func(ctx SpecContext, holderFirst bool) {
				v := ownView{Key: "v", Project: "stand_3", Channels: []string{"pt_3"}}
				Expect(createView(ctx, db, v)).To(Succeed())
				v.Project = "stand_4"
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if holderFirst {
						if err := createView(ctx, tx, v); err != nil {
							return err
						}
						return moveChannel(ctx, tx, "pt_3", "stand_4")
					}
					if err := moveChannel(ctx, tx, "pt_3", "stand_4"); err != nil {
						return err
					}
					return createView(ctx, tx, v)
				})).To(Succeed())
			},
			Entry("the holder first", true),
			Entry("the target first", false),
		)

		It("Should check the entries that the moved one owns", func(ctx SpecContext) {
			Expect(createConfig(ctx, db, ownConfig{Key: "read_3", Channel: "pt_3"})).
				To(Succeed())
			Expect(createView(
				ctx, db, ownView{Key: "v", Project: "stand_3", Config: "read_3"},
			)).To(Succeed())
			Expect(moveTask(ctx, db, "read_3", "stand_4")).To(crosses(
				gorp.CrossedLink{
					Holder:      target("config", "read_3"),
					HolderOwner: stand4,
					Target:      target("channel", "pt_3"),
					TargetOwner: stand3,
					Reference:   "channel",
				},
				gorp.CrossedLink{
					Holder:      target("view", "v"),
					HolderOwner: stand3,
					Target:      target("config", "read_3"),
					TargetOwner: stand4,
					Reference:   "config",
				},
			))
		})

		It("Should list at most ten links", func(ctx SpecContext) {
			for i := range 12 {
				Expect(createView(ctx, db, ownView{
					Key:      "v" + strconv.Itoa(i),
					Project:  "stand_3",
					Channels: []string{"pt_3"},
				})).To(Succeed())
			}
			Expect(MustBeOK(errors.AsType[gorp.OwnerError](
				moveChannel(ctx, db, "pt_3", "stand_4"),
			)).Links).To(HaveLen(10))
		})

		It("Should accept a move of an entry that the transaction deletes", func(
			ctx SpecContext,
		) {
			Expect(createView(ctx, db, ownView{
				Key: "v", Project: "stand_3", Channels: []string{"pt_3"},
			})).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := moveChannel(ctx, tx, "pt_3", "stand_4"); err != nil {
					return err
				}
				return channels.NewDelete().
					Where(gorp.MatchKeys[string, *ownChannel]("pt_3")).
					Exec(ctx, tx)
			})).To(Succeed())
		})
	})

	Describe("The commit of a refused move", func() {
		It("Should run no work of BeforeCommit", func(ctx SpecContext) {
			Expect(createView(ctx, db, ownView{
				Key: "v", Project: "stand_3", Channels: []string{"pt_3"},
			})).To(Succeed())
			var ran bool
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				gorp.BeforeCommit(tx, func(context.Context) error {
					ran = true
					return nil
				})
				return moveChannel(ctx, tx, "pt_3", "stand_4")
			})).To(MatchError(validate.ErrValidation))
			Expect(ran).To(BeFalse())
		})

		It("Should check a move by the work of BeforeCommit", func(ctx SpecContext) {
			Expect(createView(ctx, db, ownView{
				Key: "v", Project: "stand_3", Channels: []string{"pt_3"},
			})).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				gorp.BeforeCommit(tx, func(ctx context.Context) error {
					return moveChannel(ctx, tx, "pt_3", "stand_4")
				})
				return nil
			})).To(MatchError(validate.ErrValidation))
		})
	})

	DescribeTable(
		"Should let a migration link an entry that the migrating table owns to",
		func(ctx SpecContext, channel string) {
			linked := MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *ownLinked]{
				DB:   db,
				Name: "linked",
				References: []gorp.Reference[string, *ownLinked]{
					ownedBy("key", "migrating", func(c *ownLinked) string {
						return c.Key
					}),
					using("channel", "channel", func(c *ownLinked) string {
						return c.Channel
					}),
				},
			}))
			owner := ownMigrating{Key: "read", Project: "stand_3"}
			Expect(gorp.WrapWriter[string, *ownMigrating](db).Set(ctx, &owner)).
				To(Succeed())
			MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *ownMigrating]{
				DB:   db,
				Name: "migrating",
				References: []gorp.Reference[string, *ownMigrating]{ownedBy(
					"project", "project",
					func(m *ownMigrating) string { return m.Project },
				)},
				Migrations: []gorp.Migration{migrate.New("link", func(
					ctx context.Context,
					tx gorp.Tx,
					_ alamos.Instrumentation,
				) error {
					return linked.NewCreate().
						Entry(&ownLinked{Key: owner.Key, Channel: channel}).
						Exec(ctx, tx)
				})},
			}))
			var stored []*ownLinked
			Expect(linked.NewRetrieve().Entries(&stored).Exec(ctx, db)).To(Succeed())
			Expect(stored).To(ConsistOf(&ownLinked{Key: owner.Key, Channel: channel}))
		},
		Entry("an entry of its owner", "pt_3", SpecTimeout(5*time.Second)),
		Entry("an entry of another owner", "pt_4", SpecTimeout(5*time.Second)),
	)

	Describe("CheckOwners", func() {
		check := func(
			ctx context.Context,
			v ownView,
			targets ...gorp.Target,
		) error {
			return db.WithTx(ctx, func(tx gorp.Tx) error {
				return views.CheckOwners(ctx, tx, &v, "tabs", targets...)
			})
		}

		DescribeTable("Should accept",
			func(ctx SpecContext, v ownView, targets ...gorp.Target) {
				Expect(createConfig(ctx, db, ownConfig{Key: "read_3"})).To(Succeed())
				Expect(check(ctx, v, targets...)).To(Succeed())
			},
			Entry("no target", ownView{Key: "v", Project: "stand_3"}),
			Entry("targets of the owner of the entry",
				ownView{Key: "v", Project: "stand_3"},
				gorp.Target{Table: "channel", Key: "pt_3"},
				gorp.Target{Table: "config", Key: "read_3"}),
			Entry("a target with no owner, one that is gone, and an owner",
				ownView{Key: "v", Project: "stand_3"},
				gorp.Target{Table: "channel", Key: "ambient"},
				gorp.Target{Table: "channel", Key: "gone"},
				gorp.Target{Table: "project", Key: "stand_4"}),
			Entry("a target of a table that is not open",
				ownView{Key: "v"}, gorp.Target{Table: "nothing", Key: "a"}),
		)

		It("Should list each link to another owner", func(ctx SpecContext) {
			link := gorp.CrossedLink{
				Holder:      target("view", "v"),
				HolderOwner: stand4,
				Target:      target("channel", "pt_3"),
				TargetOwner: stand3,
				Reference:   "tabs",
			}
			second := link
			second.Target = target("task", "read_3")
			Expect(check(
				ctx,
				ownView{Key: "v", Project: "stand_4"},
				link.Target,
				target("channel", "pt_4"),
				second.Target,
			)).To(crosses(link, second))
			link.HolderOwner = gorp.Target{}
			Expect(check(ctx, ownView{Key: "v"}, link.Target)).To(crosses(link))
		})

		It("Should list at most ten links", func(ctx SpecContext) {
			Expect(MustBeOK(errors.AsType[gorp.OwnerError](check(
				ctx,
				ownView{Key: "v"},
				slices.Repeat([]gorp.Target{target("channel", "pt_3")}, 12)...,
			))).Links).To(HaveLen(10))
		})

		It("Should see the writes of the transaction", func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := moveChannel(ctx, tx, "ambient", "stand_4"); err != nil {
					return err
				}
				return views.CheckOwners(
					ctx,
					tx,
					&ownView{Key: "v", Project: "stand_3"},
					"tabs",
					target("channel", "ambient"),
				)
			})).To(MatchError(validate.ErrValidation))
		})

		It("Should accept any target from a table with LinksAnyOwner", func(
			ctx SpecContext,
		) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return ranges.CheckOwners(
					ctx, tx, &ownRange{Key: "r"}, "tabs", target("channel", "pt_3"),
				)
			})).To(Succeed())
		})
	})

	It("Should mark the owner in the list of references", func() {
		Expect(db.References("project")).To(ContainElement(gorp.ReferenceInfo{
			ID:       gorp.ReferenceID{Table: "channel", Name: "project"},
			OnDelete: gorp.Cascade,
			Kind:     gorp.Place,
			Owner:    true,
		}))
	})

	Describe("The config", func() {
		open := func(
			ctx context.Context,
			refs ...gorp.Reference[string, *refProject],
		) (*gorp.Table[string, *refProject], error) {
			return gorp.OpenTable(ctx, gorp.TableConfig[string, *refProject]{
				DB: db, Name: "owned", References: refs,
			})
		}
		none := func(*refProject) string { return "" }

		It("Should refuse an Owner reference of kind Use", func(ctx SpecContext) {
			Expect(open(ctx, gorp.NewKeyReference(
				gorp.KeyReferenceConfig[string, *refProject, string]{
					Name:     "project",
					Table:    "project",
					OnDelete: gorp.Cascade,
					Kind:     gorp.Use,
					Owner:    true,
					Targets:  func(*refProject) []string { return nil },
				},
			))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("requires kind Place")),
			))
		})

		It("Should refuse an Owner reference to its own table", func(ctx SpecContext) {
			Expect(open(ctx, ownedBy("parent", "owned", none))).Error().
				To(MatchError(ContainSubstring("cannot point at its own table")))
		})

		It("Should refuse an Owner reference that closes a loop of owners", func(
			ctx SpecContext,
		) {
			MustOpen(open(ctx, ownedBy("loop", "loop", none)))
			Expect(gorp.OpenTable(ctx, gorp.TableConfig[string, *ownLoop]{
				DB:   db,
				Name: "loop",
				References: []gorp.Reference[string, *ownLoop]{ownedBy(
					"owned", "owned", func(l *ownLoop) string { return l.Owned },
				)},
			})).Error().To(MatchError(
				`[gorp] - owner reference owned of table "loop" closes a loop of ` +
					`owners through table "owned"`,
			))
		})

		It("Should refuse a second Owner reference", func(ctx SpecContext) {
			Expect(open(
				ctx,
				ownedBy("project", "project", none),
				ownedBy("task", "task", none),
			)).Error().To(MatchError(ContainSubstring(
				"owned.references.1.owner: is the second Owner reference of the table",
			)))
		})
	})
})
