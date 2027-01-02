// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package group_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/encoding/orc"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// pin is a record whose group reference detaches, as the group of a visualization does.
type pin struct {
	Key   string    `json:"key"`
	Group group.Key `json:"group"`
}

func (p pin) GorpKey() string { return p.Key }

func (p pin) EncodeOrc(w *orc.Writer) error {
	w.String(p.Key)
	w.Write(p.Group[:])
	return nil
}

func (p *pin) DecodeOrc(r *orc.Reader) error {
	var err error
	if p.Key, err = r.String(); err != nil {
		return err
	}
	_, err = r.Read(p.Group[:])
	return err
}

// pinReference places each pin in its group, and detaches it when the group goes.
func pinReference() *gorp.KeyReference[string, *pin, group.Key] {
	return gorp.NewKeyReference(gorp.KeyReferenceConfig[string, *pin, group.Key]{
		Name:     "group",
		Table:    string(resource.TypeGroup),
		OnDelete: gorp.Detach,
		Kind:     gorp.Place,
		Targets: func(p *pin) []group.Key {
			if p.Group == uuid.Nil() {
				return nil
			}
			return []group.Key{p.Group}
		},
		Detach: func(p *pin, _ group.Key) { p.Group = uuid.Nil() },
	})
}

var _ = Describe("Project groups", func() {
	var (
		db  *gorp.DB
		svc *group.Service
	)
	p1 := resource.ID{Type: resource.TypeProject, Key: uuid.New().String()}
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		svc = MustOpen(group.OpenService(ctx, group.ServiceConfig{
			DB:        db,
			NameRules: nameRules,
		}))
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *project]{
			DB:   db,
			Name: "project",
		}))
		Expect(gorp.NewCreate[string, *project]().
			Entry(&project{Key: p1.Key}).
			Exec(ctx, db)).To(Succeed())
	})
	create := func(ctx context.Context, g *group.Group) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, g)
		})
	}

	Describe("Writer", func() {
		It("Should create a project group with no parent", func(ctx SpecContext) {
			g := group.Group{Name: "Folder", Scope: resource.TypeProject}
			Expect(create(ctx, &g)).To(Succeed())
			Expect(svc.CreateOrRetrieve(ctx, "Folder", resource.TypeProject)).
				To(HaveField("Key", g.Key))
		})

		It("Should move a project group to the top level and back", func(
			ctx SpecContext,
		) {
			g := group.Group{Name: "Plots", Parent: &p1}
			Expect(create(ctx, &g)).To(Succeed())
			for _, parent := range []*resource.ID{nil, &p1} {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).SetParent(ctx, parent, g.Key)
				})).To(Succeed())
				var stored group.Group
				Expect(svc.NewRetrieve().
					Where(group.MatchKeys(g.Key)).
					Entry(&stored).
					Exec(ctx, db)).To(Succeed())
				Expect(stored.Parent).To(Equal(parent))
				Expect(stored.Scope).To(Equal(resource.TypeProject))
			}
		})

		It("Should refuse a global folder with the name of one in a project", func(
			ctx SpecContext,
		) {
			Expect(create(ctx, &group.Group{Name: "Plots", Parent: &p1})).
				To(Succeed())
			Expect(create(
				ctx, &group.Group{Name: "Plots", Scope: resource.TypeProject},
			)).To(MatchError(ContainSubstring(
				"name: a folder named Plots already exists in a project",
			)))
		})

		It("Should create and move groups under a project", func(ctx SpecContext) {
			outer := group.Group{Name: "Plots", Parent: &p1}
			Expect(create(ctx, &outer)).To(Succeed())
			Expect(outer.Scope).To(Equal(resource.TypeProject))
			inner := group.Group{Name: "Valves", Parent: new(outer.ResourceID())}
			Expect(create(ctx, &inner)).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).SetParent(ctx, &p1, inner.Key)
			})).To(Succeed())
		})
	})

	Describe("ProjectFolderDeleteMigration", func() {
		// store writes the groups as a v0.62 Core stored them, past the rules of the
		// writer.
		store := func(ctx context.Context, groups ...group.Group) {
			GinkgoHelper()
			Expect(gorp.WrapWriter[group.Key, *group.Group](db).
				Set(ctx, lo.ToSlicePtr(groups)...)).To(Succeed())
		}
		projectGroup := func(name string, parent *resource.ID) group.Group {
			return group.Group{
				Key:    uuid.New(),
				Name:   name,
				Scope:  resource.TypeProject,
				Parent: parent,
			}
		}
		// migrate runs the migration and returns the name of each folder it logged.
		migrate := func(ctx context.Context) []any {
			GinkgoHelper()
			ins, logs := ObservedInstrumentation(zapcore.WarnLevel)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.ProjectFolderDeleteMigration().Run(ctx, tx, ins)
			})).To(Succeed())
			deleted := logs.FilterMessage("deleted a project folder").All()
			Expect(deleted).To(HaveLen(logs.Len()))
			return lo.Map(deleted, func(e observer.LoggedEntry, _ int) any {
				return e.ContextMap()["name"]
			})
		}
		remaining := func(ctx context.Context) []group.Key {
			GinkgoHelper()
			var groups []group.Group
			Expect(svc.NewRetrieve().Entries(&groups).Exec(ctx, db)).To(Succeed())
			return lo.Map(groups, func(g group.Group, _ int) group.Key { return g.Key })
		}

		It("Should delete each project folder and keep every other group", func(
			ctx SpecContext,
		) {
			top := projectGroup("Rigs", nil)
			nested := projectGroup("Old rigs", new(top.ResourceID()))
			plots := projectGroup("Plots", &p1)
			valves := projectGroup("Valves", new(plots.ResourceID()))
			channels := group.Group{
				Key:   uuid.New(),
				Name:  "Sensors",
				Scope: resource.TypeChannel,
			}
			devices := group.Group{
				Key:   uuid.New(),
				Name:  "Bench",
				Scope: resource.TypeDevice,
			}
			store(ctx, top, nested, plots, valves, channels, devices)
			Expect(migrate(ctx)).To(ConsistOf("Rigs", "Old rigs"))
			Expect(remaining(ctx)).To(ConsistOf(
				plots.Key, valves.Key, channels.Key, devices.Key,
			))
		})

		It("Should delete the groups of a stored cycle", func(ctx SpecContext) {
			a, b := projectGroup("A", nil), projectGroup("B", nil)
			a.Parent, b.Parent = new(b.ResourceID()), new(a.ResourceID())
			store(ctx, a, b)
			Expect(migrate(ctx)).To(ConsistOf("A", "B"))
			Expect(remaining(ctx)).To(BeEmpty())
		})

		It("Should delete a project group whose parent is missing", func(
			ctx SpecContext,
		) {
			orphan := projectGroup(
				"Orphan",
				&resource.ID{Type: resource.TypeGroup, Key: uuid.New().String()},
			)
			store(ctx, orphan)
			Expect(migrate(ctx)).To(ConsistOf("Orphan"))
			Expect(remaining(ctx)).To(BeEmpty())
		})

		It("Should take a record out of a deleted folder and keep the record", func(
			ctx SpecContext,
		) {
			pins := MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *pin]{
				DB:         db,
				Name:       "pin",
				References: []gorp.Reference[string, *pin]{pinReference()},
			}))
			top := projectGroup("Rigs", nil)
			store(ctx, top)
			Expect(pins.NewCreate().
				Entry(&pin{Key: "held", Group: top.Key}).
				Exec(ctx, db)).To(Succeed())
			Expect(migrate(ctx)).To(ConsistOf("Rigs"))
			var held pin
			Expect(gorp.BindValue(
				pins.NewRetrieve().Where(gorp.MatchKeys[string, *pin]("held")),
				&held,
			).Exec(ctx, db)).To(Succeed())
			Expect(held.Group).To(Equal(uuid.Nil()))
		})

		It("Should delete and log nothing on a store with no project folder", func(
			ctx SpecContext,
		) {
			plots := projectGroup("Plots", &p1)
			store(ctx, plots)
			Expect(migrate(ctx)).To(BeEmpty())
			Expect(remaining(ctx)).To(Equal([]group.Key{plots.Key}))
		})
	})
})
