// Copyright 2026 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/encoding/orc"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

// rack stands in for a rack: a group can sit under one, and one can sit in a group.
type rack struct {
	Key   string     `json:"key"`
	Group *group.Key `json:"group"`
}

func (r rack) GorpKey() string { return r.Key }

func (r rack) EncodeOrc(w *orc.Writer) error {
	w.String(r.Key)
	w.Bool(r.Group != nil)
	if r.Group != nil {
		w.Write(r.Group[:])
	}
	return nil
}

func (r *rack) DecodeOrc(rd *orc.Reader) error {
	var err error
	if r.Key, err = rd.String(); err != nil {
		return err
	}
	grouped, err := rd.Bool()
	if err != nil || !grouped {
		return err
	}
	r.Group = new(group.Key)
	_, err = rd.Read(r.Group[:])
	return err
}

// project stands in for a project, which a group can sit under.
type project struct {
	Key string `json:"key"`
}

func (p project) GorpKey() string { return p.Key }

func (p project) EncodeOrc(w *orc.Writer) error {
	w.String(p.Key)
	return nil
}

func (p *project) DecodeOrc(r *orc.Reader) (err error) {
	p.Key, err = r.String()
	return err
}

func rackID(key string) resource.ID {
	return resource.ID{Type: resource.TypeRack, Key: key}
}

var _ = Describe("Member", func() {
	var (
		db  *gorp.DB
		svc *group.Service
	)
	p1 := resource.ID{Type: resource.TypeProject, Key: "p1"}

	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		svc = MustOpen(group.OpenService(ctx, group.ServiceConfig{
			NameRules: nameRules,
			DB:        db,
		}))
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *rack]{
			DB:   db,
			Name: "rack",
			References: []gorp.Reference[string, *rack]{
				gorp.NewKeyReference(gorp.KeyReferenceConfig[string, *rack, group.Key]{
					Name:     "group",
					Table:    "group",
					OnDelete: gorp.Detach,
					Kind:     gorp.Place,
					Targets: func(r *rack) []group.Key {
						if r.Group == nil {
							return nil
						}
						return []group.Key{*r.Group}
					},
					Detach: func(r *rack, _ group.Key) { r.Group = nil },
				}),
			},
		}))
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *project]{
			DB:   db,
			Name: "project",
		}))
		Expect(gorp.NewCreate[string, *rack]().
			Entries(&[]*rack{{Key: "r1"}, {Key: "r2"}}).
			Exec(ctx, db)).To(Succeed())
		Expect(gorp.NewCreate[string, *project]().
			Entry(&project{Key: "p1"}).
			Exec(ctx, db)).To(Succeed())
	})

	create := func(
		ctx context.Context,
		scope resource.Type,
		parent *resource.ID,
	) group.Group {
		GinkgoHelper()
		g := group.Group{Name: uuid.New().String(), Scope: scope, Parent: parent}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		return g
	}

	place := func(ctx context.Context, key string, g group.Group) {
		GinkgoHelper()
		Expect(gorp.NewCreate[string, *rack]().
			Entry(&rack{Key: key, Group: &g.Key}).
			Exec(ctx, db)).To(Succeed())
	}

	Describe("Tiered", func() {
		DescribeTable(
			"Should report a type whose groups sit at the top or under a project",
			func(t resource.Type, tiered bool) {
				Expect(group.Tiered(t)).To(Equal(tiered))
			},
			Entry("a color", resource.TypeColor, true),
			Entry("a symbol", resource.TypeSchematicSymbol, true),
			Entry("a schematic", resource.TypeSchematic, false),
			Entry("a rack", resource.TypeRack, false),
			Entry("a type that sits in no group", resource.TypeProject, false),
		)
	})

	Describe("InProject", func() {
		DescribeTable(
			"Should report a type whose records each belong to one project",
			func(t resource.Type, inProject bool) {
				Expect(group.InProject(t)).To(Equal(inProject))
			},
			Entry("a schematic", resource.TypeSchematic, true),
			Entry("a log", resource.TypeLog, true),
			Entry("a color", resource.TypeColor, false),
			Entry("a rack", resource.TypeRack, false),
			Entry("a type that sits in no group", resource.TypeArc, false),
		)
	})

	Describe("KeptOnMove", func() {
		a := resource.ID{Type: resource.TypeRack, Key: "1"}
		b := resource.ID{Type: resource.TypeRack, Key: "2"}
		g, h := uuid.New(), uuid.New()
		DescribeTable(
			"Should report a device that keeps its group across a move",
			func(prevHolder, nextHolder resource.ID, prev, next *group.Key, kept bool) {
				Expect(group.KeptOnMove(prevHolder, nextHolder, prev, next)).
					To(Equal(kept))
			},
			Entry("another holder, same group", a, b, &g, &g, true),
			Entry("the same holder", a, a, &g, &g, false),
			Entry("another holder, a new group", a, b, &g, &h, false),
			Entry("another holder, no group before", a, b, nil, &g, false),
			Entry("another holder, no group after", a, b, &g, nil, false),
		)
	})

	Describe("CheckMember", func() {
		It("Should allow a record in no group", func(ctx SpecContext) {
			Expect(group.CheckMember(ctx, db, nil, resource.TypeUser, nil)).
				To(Succeed())
		})

		It("Should allow a channel in a nested channel group", func(ctx SpecContext) {
			top := create(ctx, resource.TypeChannel, nil)
			nested := create(ctx, resource.TypeChannel, new(top.ResourceID()))
			Expect(group.CheckMember(
				ctx, db, &nested.Key, resource.TypeChannel, nil,
			)).To(Succeed())
		})

		It("Should reject a type that cannot sit in a group", func(ctx SpecContext) {
			g := create(ctx, resource.TypeChannel, nil)
			Expect(group.CheckMember(ctx, db, &g.Key, resource.TypeUser, nil)).
				To(MatchError("group: a user cannot sit in a group: validation error"))
		})

		It("Should reject a group that does not exist", func(ctx SpecContext) {
			key := uuid.New()
			Expect(group.CheckMember(ctx, db, &key, resource.TypeChannel, nil)).
				To(MatchError(
					"group: group " + key.String() + " does not exist: validation error",
				))
		})

		It("Should reject a group of another scope", func(ctx SpecContext) {
			g := create(ctx, resource.TypeDevice, nil)
			Expect(group.CheckMember(ctx, db, &g.Key, resource.TypeChannel, nil)).
				To(MatchError(
					"group: a channel cannot sit in a device group: validation error",
				))
		})

		It("Should allow a device in a group under its rack", func(ctx SpecContext) {
			top := create(ctx, resource.TypeDevice, new(rackID("r1")))
			nested := create(ctx, resource.TypeDevice, new(top.ResourceID()))
			Expect(group.CheckMember(
				ctx, db, &nested.Key, resource.TypeOPCUAServer, new(rackID("r1")),
			)).To(Succeed())
		})

		It("Should reject a legacy device", func(ctx SpecContext) {
			g := create(ctx, resource.TypeDevice, new(rackID("r1")))
			Expect(group.CheckMember(
				ctx, db, &g.Key, resource.TypeDevice, new(rackID("r1")),
			)).To(MatchError("group: a device cannot sit in a group: validation error"))
		})

		It(
			"Should reject a device in a group under another rack",
			func(ctx SpecContext) {
				g := create(ctx, resource.TypeDevice, new(rackID("r1")))
				Expect(group.CheckMember(
					ctx, db, &g.Key, resource.TypeOPCUAServer, new(rackID("r2")),
				)).To(MatchError(
					"group: group " + g.Name + " does not sit under rack r2: " +
						"validation error",
				))
			},
		)

		It("Should reject a device held by a device", func(ctx SpecContext) {
			g := create(ctx, resource.TypeDevice, new(rackID("r1")))
			holder := resource.ID{Type: resource.TypeDevice, Key: "chassis"}
			Expect(group.CheckMember(
				ctx, db, &g.Key, resource.TypeDevice, &holder,
			)).To(MatchError(
				"group: a device held by device chassis cannot sit in a group: " +
					"validation error",
			))
		})

		It("Should reject a slave held by a master", func(ctx SpecContext) {
			g := create(ctx, resource.TypeDevice, new(rackID("r1")))
			holder := resource.ID{Type: resource.TypeEtherCATMaster, Key: "m1"}
			Expect(group.CheckMember(
				ctx, db, &g.Key, resource.TypeEtherCATSlave, &holder,
			)).To(MatchError(
				"group: a ethercat_slave held by ethercat_master m1 cannot sit in a " +
					"group: validation error",
			))
		})

		It("Should allow a rack in a top-level device group", func(ctx SpecContext) {
			g := create(ctx, resource.TypeDevice, nil)
			Expect(group.CheckMember(ctx, db, &g.Key, resource.TypeRack, nil)).
				To(Succeed())
		})

		It("Should reject a rack in a group under a rack", func(ctx SpecContext) {
			g := create(ctx, resource.TypeDevice, new(rackID("r1")))
			Expect(group.CheckMember(ctx, db, &g.Key, resource.TypeRack, nil)).
				To(MatchError(
					"group: a rack cannot sit in a group under rack r1: " +
						"validation error",
				))
		})
	})

	Describe("Create", func() {
		It("Should give a group under a rack the device scope", func(ctx SpecContext) {
			g := group.Group{Name: "under rack", Parent: new(rackID("r1"))}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &g)
			})).To(Succeed())
			Expect(g.Scope).To(Equal(resource.TypeDevice))
		})

		It(
			"Should give a group under a project the project scope",
			func(ctx SpecContext) {
				g := group.Group{
					Name:   "under project",
					Parent: &resource.ID{Type: resource.TypeProject, Key: "p1"},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &g)
				})).To(Succeed())
				Expect(g.Scope).To(Equal(resource.TypeProject))
			},
		)

		DescribeTable(
			"Should keep the scope of a tiered group under a project",
			func(ctx SpecContext, scope resource.Type) {
				g := create(ctx, scope, &p1)
				Expect(g.Scope).To(Equal(scope))
				Expect(create(ctx, "", new(g.ResourceID())).Scope).To(Equal(scope))
			},
			Entry("a palette", resource.TypeColor),
			Entry("a symbol group", resource.TypeSchematicSymbol),
		)

		It("Should refuse a rack group under a project", func(ctx SpecContext) {
			g := group.Group{Name: "Bench", Scope: resource.TypeDevice, Parent: &p1}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &g)
			})).To(MatchError(validate.ErrValidation))
		})
	})

	Describe("SetParent", func() {
		It(
			"Should move a tiered group under a project and back to the top",
			func(ctx SpecContext) {
				g := create(ctx, resource.TypeColor, nil)
				move := func(parent *resource.ID) group.Group {
					GinkgoHelper()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).SetParent(ctx, parent, g.Key)
					})).To(Succeed())
					var moved group.Group
					Expect(svc.NewRetrieve().
						Where(group.MatchKeys(g.Key)).
						Entry(&moved).
						Exec(ctx, db)).To(Succeed())
					return moved
				}
				Expect(move(&p1)).To(SatisfyAll(
					HaveField("Parent", &p1),
					HaveField("Scope", resource.TypeColor),
				))
				Expect(move(nil)).To(SatisfyAll(
					HaveField("Parent", BeNil()),
					HaveField("Scope", resource.TypeColor),
				))
			},
		)

		It(
			"Should refuse to move a group that holds a rack under a new top parent",
			func(ctx SpecContext) {
				g := create(ctx, resource.TypeDevice, nil)
				nested := create(ctx, resource.TypeDevice, new(g.ResourceID()))
				place(ctx, "r3", nested)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).SetParent(ctx, new(rackID("r1")), g.Key)
				})).To(MatchError(
					"parent: cannot move group " + g.Name + " under a new top " +
						"parent because it holds rack r3: validation error",
				))
			},
		)

		It(
			"Should move a group that holds a rack under the same top parent",
			func(ctx SpecContext) {
				g := create(ctx, resource.TypeDevice, nil)
				dest := create(ctx, resource.TypeDevice, nil)
				place(ctx, "r3", g)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).
						SetParent(ctx, new(dest.ResourceID()), g.Key)
				})).To(Succeed())
			},
		)

		It(
			"Should move a group that holds no rack under a new top parent",
			func(ctx SpecContext) {
				g := create(ctx, resource.TypeDevice, nil)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).SetParent(ctx, new(rackID("r1")), g.Key)
				})).To(Succeed())
			},
		)
	})
})
