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
	"slices"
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

// view stands in for a record whose name is unique in its folder, or in its unit when
// it has no folder. A draft shares its name.
type view struct {
	Key     string    `json:"key"     msgpack:"key"`
	Name    string    `json:"name"    msgpack:"name"`
	Group   group.Key `json:"group"   msgpack:"group"`
	Project uuid.UUID `json:"project" msgpack:"project"`
	Draft   bool      `json:"draft"   msgpack:"draft"`
}

func (v view) GorpKey() string { return v.Key }

func (v view) EncodeOrc(w *orc.Writer) error {
	w.String(v.Key)
	w.String(v.Name)
	w.Write(v.Group[:])
	w.Write(v.Project[:])
	w.Bool(v.Draft)
	return nil
}

func (v *view) DecodeOrc(r *orc.Reader) error {
	var err error
	if v.Key, err = r.String(); err != nil {
		return err
	}
	if v.Name, err = r.String(); err != nil {
		return err
	}
	if _, err = r.Read(v.Group[:]); err != nil {
		return err
	}
	if _, err = r.Read(v.Project[:]); err != nil {
		return err
	}
	v.Draft, err = r.Bool()
	return err
}

// gauge stands in for a record that shares its names with the views.
type gauge struct{ view }

// placeOfView returns the place of v: its folder, or its unit with no folder.
func placeOfView(v *view) (group.Sibling, bool) {
	s := group.Sibling{Parent: v.Group, Name: v.Name}
	if v.Group == uuid.Nil() {
		s.Project = v.Project
	}
	return s, !v.Draft
}

var _ = Describe("NamedTable", func() {
	var (
		db    *gorp.DB
		views group.NamedTable[string, *view]
	)
	// open opens the views of db.
	open := func(ctx context.Context) {
		GinkgoHelper()
		index := group.NewNameIndex("view", placeOfView)
		views = group.NamedTable[string, *view]{
			Type: resource.TypeSchematic,
			Table: MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *view]{
				DB:      db,
				Name:    "schematic",
				Indexes: []gorp.Index[string, *view]{index},
			})),
			Index:     index,
			SiblingOf: placeOfView,
			SetName:   func(v *view, name string) { v.Name = name },
		}
	}
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
	})
	create := func(ctx context.Context, renameIfTaken bool, v view) (string, error) {
		named := views
		named.RenameIfTaken = renameIfTaken
		if err := db.WithTx(ctx, func(tx gorp.Tx) error {
			return named.Create(ctx, tx, &v)
		}); err != nil {
			return "", err
		}
		return v.Name, nil
	}
	folder, stand3, stand4 := uuid.New(), uuid.New(), uuid.New()

	Describe("Create", func() {
		BeforeEach(func(ctx SpecContext) {
			StartRun(db.Run)
			open(ctx)
		})

		DescribeTable("Should refuse a name that a record holds at the place",
			func(ctx SpecContext, held, v view, message string) {
				held.Key, held.Name, v.Key, v.Name = "1", "Overview", "2", "Overview"
				MustSucceed(create(ctx, false, held))
				Expect(create(ctx, false, v)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
			},
			Entry("in one folder", view{Group: folder}, view{Group: folder},
				"name: a schematic named Overview already exists in the same folder"),
			Entry(
				"in one folder, whatever the projects",
				view{
					Group:   folder,
					Project: stand3,
				},
				view{Group: folder, Project: stand4},
				"name: a schematic named Overview already exists in the same folder",
			),
			Entry("in one project", view{Project: stand3}, view{Project: stand3},
				"name: a schematic named Overview already exists"),
			Entry("in Global", view{}, view{},
				"name: a schematic named Overview already exists"),
			Entry(
				"in a project, held in Global",
				view{},
				view{Project: stand3},
				"name: a schematic named Overview already exists in Global",
			),
			Entry("in Global, held in a project",
				view{Project: stand3}, view{},
				"name: a schematic named Overview already exists in a project"),
		)

		DescribeTable("Should take a name that a record holds at another place",
			func(ctx SpecContext, held, v view) {
				held.Key, held.Name, v.Key, v.Name = "1", "Overview", "2", "Overview"
				MustSucceed(create(ctx, false, held))
				Expect(create(ctx, false, v)).To(Equal("Overview"))
			},
			Entry("in two folders", view{Group: folder}, view{Group: uuid.New()}),
			Entry("in two projects", view{Project: stand3}, view{Project: stand4}),
			Entry("in a folder and at the top of its project",
				view{Group: folder, Project: stand3}, view{Project: stand3}),
			Entry("for a draft", view{}, view{Draft: true}),
		)

		It("Should give a taken name the first free number when it can rename", func(
			ctx SpecContext,
		) {
			Expect(create(ctx, true, view{Key: "1", Name: "Overview"})).
				To(Equal("Overview"))
			Expect(create(ctx, true, view{Key: "2", Name: "Overview"})).
				To(Equal("Overview (1)"))
			Expect(
				create(ctx, true, view{Key: "3", Name: "Overview", Project: stand3}),
			).
				To(Equal("Overview (2)"))
			Expect(create(ctx, true, view{Key: "4", Name: "Overview", Group: folder})).
				To(Equal("Overview"))
		})

		It("Should number the records that one transaction creates", func(
			ctx SpecContext,
		) {
			named := views
			named.RenameIfTaken = true
			a, b := view{Key: "1", Name: "Pumps"}, view{Key: "2", Name: "Pumps"}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := named.Create(ctx, tx, &a); err != nil {
					return err
				}
				return named.Create(ctx, tx, &b)
			})).To(Succeed())
			Expect([]string{a.Name, b.Name}).To(Equal([]string{"Pumps", "Pumps (1)"}))
		})

		It("Should keep the name of a draft", func(ctx SpecContext) {
			MustSucceed(create(ctx, true, view{Key: "1", Name: "Overview"}))
			Expect(create(ctx, true, view{Key: "2", Name: "Overview", Draft: true})).
				To(Equal("Overview"))
		})

		It("Should refuse the key of a stored record", func(ctx SpecContext) {
			MustSucceed(create(ctx, true, view{Key: "1", Name: "Overview"}))
			Expect(create(ctx, true, view{Key: "1", Name: "Pumps"})).Error().
				To(MatchError(validate.ErrValidation))
		})
	})

	Describe("TakeFreeName", func() {
		DescribeTable("Should give an entry the name that Create stores", func(
			ctx SpecContext,
			renameIfTaken bool,
			v view,
			name string,
		) {
			StartRun(db.Run)
			open(ctx)
			MustSucceed(create(ctx, false, view{Key: "1", Name: "Overview"}))
			named := views
			named.RenameIfTaken = renameIfTaken
			tx := DeferClose(db.OpenTx())
			v.Key, v.Name = "2", "Overview"
			Expect(named.TakeFreeName(ctx, tx, &v)).To(Succeed())
			Expect(v.Name).To(Equal(name))
		},
			Entry("a taken name", true, view{}, "Overview (1)"),
			Entry("a taken name with no RenameIfTaken", false, view{}, "Overview"),
			Entry("a name that is free in its folder", true, view{Group: folder},
				"Overview"),
			Entry("a draft", true, view{Draft: true}, "Overview"),
		)
	})

	Describe("FreeName", func() {
		It("Should skip each name that a record holds", func(ctx SpecContext) {
			StartRun(db.Run)
			open(ctx)
			MustSucceed(create(ctx, false, view{Key: "1", Name: "Overview"}))
			MustSucceed(create(ctx, false, view{Key: "2", Name: "Overview (1)"}))
			tx := DeferClose(db.OpenTx())
			Expect(views.FreeName(ctx, tx, "3", group.Sibling{Name: "Overview"})).
				To(Equal("Overview (2)"))
			Expect(views.FreeName(ctx, tx, "3", group.Sibling{Name: "Pumps"})).
				To(Equal("Pumps"))
		})
		It("Should not skip a name that the record with the key holds", func(
			ctx SpecContext,
		) {
			StartRun(db.Run)
			open(ctx)
			MustSucceed(create(ctx, false, view{Key: "1", Name: "Overview"}))
			MustSucceed(create(ctx, false, view{Key: "2", Name: "Overview (1)"}))
			tx := DeferClose(db.OpenTx())
			Expect(views.FreeName(ctx, tx, "2", group.Sibling{Name: "Overview"})).
				To(Equal("Overview (1)"))
			Expect(views.FreeName(ctx, tx, "1", group.Sibling{Name: "Overview"})).
				To(Equal("Overview"))
		})
	})

	Describe("NumberDuplicates", func() {
		// number stores entries as an older release did, with no check, and returns the
		// renames and the names stored after them, by key.
		number := func(
			ctx context.Context,
			entries []*view,
			builtins ...string,
		) ([]group.Rename, map[string]string) {
			GinkgoHelper()
			Expect(
				gorp.WrapWriter[string, *view](db).Set(ctx, entries...),
			).To(Succeed())
			StartRun(db.Run)
			open(ctx)
			var renames []group.Rename
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				var err error
				renames, err = views.NumberDuplicates(ctx, tx, builtins...)
				return err
			})).To(Succeed())
			var stored []view
			Expect(
				gorp.BindValues(views.Table.NewRetrieve(), &stored).Exec(ctx, db),
			).To(Succeed())
			names := make(map[string]string, len(stored))
			for _, v := range stored {
				names[v.Key] = v.Name
			}
			return renames, names
		}
		rename := func(key, from, to string) group.Rename {
			return group.Rename{
				ID:   resource.ID{Type: resource.TypeSchematic, Key: key},
				From: from,
				To:   to,
			}
		}

		It(
			"Should number each record after the first at a place",
			func(ctx SpecContext) {
				renames, names := number(ctx, []*view{
					{Key: "1", Name: "Overview", Group: folder},
					{Key: "2", Name: "Overview", Group: folder},
					{Key: "3", Name: "Overview", Group: folder},
					{Key: "4", Name: "Overview", Project: stand3},
				})
				Expect(renames).To(Equal([]group.Rename{
					rename("2", "Overview", "Overview (1)"),
					rename("3", "Overview", "Overview (2)"),
				}))
				Expect(names).To(Equal(map[string]string{
					"1": "Overview",
					"2": "Overview (1)",
					"3": "Overview (2)",
					"4": "Overview",
				}))
			},
		)

		It("Should keep the name of a global record over one in a project", func(
			ctx SpecContext,
		) {
			_, names := number(ctx, []*view{
				{Key: "1", Name: "Overview", Project: stand3},
				{Key: "2", Name: "Overview", Project: stand4},
				{Key: "3", Name: "Overview"},
			})
			Expect(names).To(Equal(map[string]string{
				"1": "Overview (1)", "2": "Overview (1)", "3": "Overview",
			}))
		})

		It("Should keep the name of a built-in over any other record", func(
			ctx SpecContext,
		) {
			_, names := number(ctx, []*view{
				{Key: "1", Name: "Valve"},
				{Key: "2", Name: "Valve", Project: stand3},
				{Key: "3", Name: "Valve"},
			}, "3")
			Expect(names).To(Equal(map[string]string{
				"1": "Valve (1)", "2": "Valve (2)", "3": "Valve",
			}))
		})

		It(
			"Should give no record a number that another one holds",
			func(ctx SpecContext) {
				_, names := number(ctx, []*view{
					{Key: "1", Name: "Overview"},
					{Key: "2", Name: "Overview"},
					{Key: "3", Name: "Overview (1)"},
				})
				Expect(names).To(Equal(map[string]string{
					"1": "Overview", "2": "Overview (2)", "3": "Overview (1)",
				}))
			},
		)

		It("Should leave unique names and drafts as they are", func(ctx SpecContext) {
			renames, names := number(ctx, []*view{
				{Key: "1", Name: "Overview"},
				{Key: "2", Name: "Overview", Draft: true},
				{Key: "3", Name: "Pumps", Project: stand3},
				{Key: "4", Name: "Pumps", Project: stand4},
			})
			Expect(renames).To(BeEmpty())
			Expect(names).To(Equal(map[string]string{
				"1": "Overview", "2": "Overview", "3": "Pumps", "4": "Pumps",
			}))
		})

		// numberShared stores views and gauges, which share their names, as an older
		// release did. It numbers the views, then the gauges, and returns the renames.
		numberShared := func(
			ctx context.Context,
			storedViews []*view,
			storedGauges []*gauge,
		) []group.Rename {
			GinkgoHelper()
			Expect(gorp.WrapWriter[string, *view](db).Set(ctx, storedViews...)).
				To(Succeed())
			Expect(gorp.WrapWriter[string, *gauge](db).Set(ctx, storedGauges...)).
				To(Succeed())
			StartRun(db.Run)
			open(ctx)
			placeOfGauge := func(g *gauge) (group.Sibling, bool) {
				return placeOfView(&g.view)
			}
			index := group.NewNameIndex("view", placeOfGauge)
			gauges := group.NamedTable[string, *gauge]{
				Type: resource.TypeSchematicSymbol,
				Table: MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *gauge]{
					DB:      db,
					Name:    string(resource.TypeSchematicSymbol),
					Indexes: []gorp.Index[string, *gauge]{index},
				})),
				Index:     index,
				SiblingOf: placeOfGauge,
				SetName:   func(g *gauge, name string) { g.Name = name },
			}
			var renames []group.Rename
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				renamedViews, err := views.NumberDuplicates(ctx, tx)
				if err != nil {
					return err
				}
				renamedGauges, err := gauges.NumberDuplicates(ctx, tx)
				renames = slices.Concat(renamedViews, renamedGauges)
				return err
			})).To(Succeed())
			return renames
		}

		It("Should keep a name in the last of the tables that share a space", func(
			ctx SpecContext,
		) {
			Expect(numberShared(ctx,
				[]*view{
					{Key: "1", Name: "Overview", Project: stand3},
					{Key: "2", Name: "Overview", Project: stand4},
					{Key: "3", Name: "Pumps"},
				},
				[]*gauge{
					{view{Key: "1", Name: "Overview", Project: stand3}},
					{view{Key: "2", Name: "Pumps", Project: stand4}},
				},
			)).To(Equal([]group.Rename{
				rename("3", "Pumps", "Pumps (1)"),
				rename("1", "Overview", "Overview (1)"),
			}))
		})

		It("Should give no number that a record of another table holds", func(
			ctx SpecContext,
		) {
			Expect(numberShared(ctx,
				[]*view{{Key: "1", Name: "Overview"}, {Key: "2", Name: "Overview"}},
				[]*gauge{{view{Key: "1", Name: "Overview (1)"}}},
			)).To(Equal([]group.Rename{rename("2", "Overview", "Overview (2)")}))
		})
	})

	Describe("SiblingError", func() {
		DescribeTable("Should name the kind of the holder with its article", func(
			t resource.Type,
			kind string,
		) {
			sibling := group.Sibling{Name: "PLC"}
			Expect(group.SiblingError(gorp.UniqueError{
				Holder: gorp.NewTarget(string(t), "1"),
				Value:  sibling,
				Held:   sibling,
			})).To(MatchError("name: " + kind + " named PLC already exists"))
		},
			Entry("CAN bus", resource.TypeCANBus, "a CAN bus"),
			Entry("EtherCAT master", resource.TypeEtherCATMaster, "an EtherCAT master"),
			Entry("EtherCAT slave", resource.TypeEtherCATSlave, "an EtherCAT slave"),
			Entry("HTTP server", resource.TypeHTTPServer, "an HTTP server"),
			Entry("MQTT broker", resource.TypeMqttBroker, "an MQTT broker"),
			Entry("NI chassis", resource.TypeNIChassis, "an NI chassis"),
			Entry("NI device", resource.TypeNIDevice, "an NI device"),
			Entry("OPC UA server", resource.TypeOPCUAServer, "an OPC UA server"),
			Entry("RTSP camera", resource.TypeRTSPCamera, "an RTSP camera"),
		)
	})

	Describe("Rename", func() {
		DescribeTable("Should name the kind of the record and both names", func(
			t resource.Type,
			text string,
		) {
			Expect(group.Rename{
				ID: resource.ID{Type: t, Key: "1"}, From: "PLC", To: "PLC (1)",
			}.String()).To(Equal(text))
		},
			Entry("a schematic", resource.TypeSchematic,
				"schematic `PLC` is now `PLC (1)`"),
			Entry("an NI device", resource.TypeNIDevice,
				"NI device `PLC` is now `PLC (1)`"),
			Entry("a Modbus server", resource.TypeModbusServer,
				"Modbus server `PLC` is now `PLC (1)`"),
		)
	})
})
