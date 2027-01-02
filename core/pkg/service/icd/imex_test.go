// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package icd_test

import (
	"encoding/json/v2"
	"fmt"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	enumerationversions "github.com/synnaxlabs/synnax/pkg/service/enumeration/versions"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/versions"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	xcolor "github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ImEx", func() {
	It("Should never match a legacy file", func() {
		Expect(svc.Match(map[string]any{"messages": []any{}})).To(BeFalse())
	})

	It("Should not require its channel links", func() {
		Expect(svc.RequiresLinks()).To(BeFalse())
	})

	It("Should round trip an ICD through export and import", func(ctx SpecContext) {
		ic := icd.ICD{
			Name: "Exported",
			Messages: []icd.Message{
				canMessage("Status", 0x100, binaryField("rpm", 0, 16)),
			},
		}
		// Export reads only committed ICDs, and the suite's open transaction holds the
		// write lock of its DB, so the spec commits to a DB of its own.
		exportDB := openDB()
		registry := imex.NewService()
		exportSvc, _ := openService(ctx, exportDB, registry)
		Expect(exportDB.WithTx(ctx, func(tx gorp.Tx) error {
			return exportSvc.NewWriter(tx).Create(ctx, &ic)
		})).To(Succeed())
		env := MustSucceed(exportSvc.Export(ctx, exportDB, icd.ResourceID(ic.Key)))
		Expect(env.Version).To(Equal(versions.Latest))
		Expect(env.Type).To(Equal("icd"))
		Expect(env.Name).To(Equal("Exported"))
		var id resource.ID
		Expect(exportDB.WithTx(ctx, func(tx gorp.Tx) (err error) {
			id, err = registry.Import(ctx, tx, WireRoundTrip(env), imex.ImportOptions{
				RenameIfTaken: true,
			})
			return err
		})).To(Succeed())
		Expect(id.Type).To(Equal(resource.TypeICD))
		key := MustSucceed(uuid.Parse(id.Key))
		Expect(key).ToNot(Equal(ic.Key))
		res := retrieveICD(ctx, exportSvc, exportDB, key)
		Expect(res.Name).To(Equal("Exported (1)"))
		Expect(res.Messages).To(HaveExactElements(SatisfyAll(
			HaveField("Key", ic.Messages[0].Key),
			HaveField("Name", "Status"),
		)))
	})

	It(
		"Should return not found when exporting a missing ICD",
		func(ctx SpecContext) {
			Expect(svc.Export(ctx, db, icd.ResourceID(uuid.New()))).
				Error().To(MatchError(query.ErrNotFound))
		},
	)

	It("Should replace the ICD that the options name", func(ctx SpecContext) {
		env := LoadEnvelope("testdata/released/v0.62.0/can.json")
		id := MustSucceed(MustSucceed(svc.Decode(ctx, env))(
			ctx, tx, imex.ImportOptions{},
		))
		key := MustSucceed(uuid.Parse(id.Key))
		env.Name = "Replaced"
		Expect(MustSucceed(svc.Decode(ctx, env))(
			ctx, tx, imex.ImportOptions{Record: &id},
		)).To(Equal(id))
		res := retrieveICD(ctx, svc, tx, key)
		Expect(res.Name).To(Equal("Replaced"))
		Expect(canIdentifiers(res.Messages)).To(Equal(releasedCANIdentifiers))
	})

	It("Should return not found for an ICD to replace that does not exist", func(
		ctx SpecContext,
	) {
		write := MustSucceed(svc.Decode(
			ctx, LoadEnvelope("testdata/released/v0.62.0/can.json"),
		))
		Expect(write(
			ctx, tx, imex.ImportOptions{Record: new(icd.ResourceID(uuid.New()))},
		)).Error().To(MatchError(query.ErrNotFound))
	})

	It("Should report the form of the files that an export writes", func() {
		Expect(svc.Format("icd")).To(Equal(imex.Format{
			Type:       resource.TypeICD,
			Version:    versions.Latest,
			Definition: "icd.ICD",
			Links: []imex.Link{{
				Path: "messages.*.payload.fields.*.states.enumeration",
				Type: resource.TypeEnumeration,
			}},
			Carried: []string{"enumeration_version", "enumerations"},
		}))
	})

	It(
		"Should give the CAN messages of a file that 0.62.0 exported the frame transport",
		func(ctx SpecContext) {
			write := MustSucceed(svc.Decode(
				ctx,
				LoadEnvelope("testdata/released/v0.62.0/can.json"),
			))
			id := MustSucceed(write(ctx, tx, imex.ImportOptions{}))
			ic := retrieveICD(ctx, svc, tx, MustSucceed(uuid.Parse(id.Key)))
			Expect(canIdentifiers(ic.Messages)).To(Equal(releasedCANIdentifiers))
		},
	)

	Describe("Enumerations", func() {
		// carried is the part of an ICD file that holds its enumerations.
		type carried struct {
			EnumerationVersion imex.Version              `json:"enumeration_version"`
			Enumerations       []enumeration.Enumeration `json:"enumerations"`
		}
		var (
			exportDB    *gorp.DB
			registry    *imex.Service
			exportSvc   *icd.Service
			exportEnums *enumeration.Service
			breaker     enumeration.Enumeration
			plant       icd.ICD
		)
		// commit runs f in a transaction of exportDB and commits it.
		commit := func(ctx SpecContext, f func(gorp.Tx) error) {
			GinkgoHelper()
			Expect(exportDB.WithTx(ctx, f)).To(Succeed())
		}
		// field returns a float field named name that links the enumeration with key,
		// with a word for each of entries.
		field := func(name string, key enumeration.Key, entries ...string) icd.JSONField {
			words := make([]icd.Word, len(entries))
			for i, e := range entries {
				words[i] = icd.Word{Text: "W" + e, Entry: e}
			}
			return icd.JSONField{Variant: icd.FloatJSONField{
				JSONBaseField: icd.JSONBaseField{
					Name:    name,
					Scale:   1,
					Pointer: "/" + name,
				},
				States: &icd.States{Enumeration: key, Words: words},
			}}
		}
		// statesOf returns the states of float field i of the first message of ic.
		statesOf := func(ic icd.ICD, i int) icd.States {
			GinkgoHelper()
			jp, ok := ic.Messages[0].Payload.Variant.(icd.JSONPayload)
			Expect(ok).To(BeTrue())
			f, ok := jp.Fields[i].Variant.(icd.FloatJSONField)
			Expect(ok).To(BeTrue())
			return *f.States
		}
		// create commits each enumeration and ICD to exportDB, giving each one a key.
		create := func(
			ctx SpecContext,
			enumerations []*enumeration.Enumeration,
			ics ...*icd.ICD,
		) {
			GinkgoHelper()
			commit(ctx, func(tx gorp.Tx) error {
				for _, en := range enumerations {
					created := []enumeration.Enumeration{*en}
					if err := exportEnums.NewWriter(tx).
						CreateMany(ctx, created); err != nil {
						return err
					}
					*en = created[0]
				}
				for _, ic := range ics {
					if err := exportSvc.NewWriter(tx).Create(ctx, ic); err != nil {
						return err
					}
				}
				return nil
			})
		}
		// export returns the file of ic from exportDB, read back from the wire.
		export := func(ctx SpecContext, ic icd.ICD) imex.Envelope {
			GinkgoHelper()
			return WireRoundTrip(
				MustSucceed(exportSvc.Export(ctx, exportDB, icd.ResourceID(ic.Key))),
			)
		}
		// importFile imports env into exportDB with opts and returns the ICD it makes.
		importFile := func(
			ctx SpecContext,
			env imex.Envelope,
			opts imex.ImportOptions,
		) icd.ICD {
			GinkgoHelper()
			opts.RenameIfTaken = true
			var id resource.ID
			commit(ctx, func(tx gorp.Tx) (err error) {
				id, err = registry.Import(ctx, tx, env, opts)
				return err
			})
			return retrieveICD(
				ctx,
				exportSvc,
				exportDB,
				MustSucceed(uuid.Parse(id.Key)),
			)
		}
		// retrieveEnumeration returns the enumeration with key in exportDB.
		retrieveEnumeration := func(
			ctx SpecContext,
			key enumeration.Key,
		) enumeration.Enumeration {
			GinkgoHelper()
			var en enumeration.Enumeration
			Expect(exportEnums.NewRetrieve().
				Where(enumeration.MatchKeys(key)).
				Entry(&en).
				Exec(ctx, exportDB)).To(Succeed())
			return en
		}
		// count returns the number of enumerations in exportDB.
		count := func(ctx SpecContext) int {
			GinkgoHelper()
			return MustSucceed(exportEnums.NewRetrieve().Count(ctx, exportDB))
		}
		// rewrite returns env with the carried part of its body changed by edit.
		rewrite := func(env imex.Envelope, edit func(*carried)) imex.Envelope {
			GinkgoHelper()
			body := MustSucceed(env.Decode[map[string]any]())
			c := MustSucceed(env.Decode[carried]())
			edit(&c)
			body["enumeration_version"] = c.EnumerationVersion
			body["enumerations"] = c.Enumerations
			var out imex.Envelope
			Expect(json.Unmarshal(MustSucceed(json.Marshal(body)), &out)).To(Succeed())
			return out
		}
		// createLine commits Pump and an ICD whose fields a and c link Pump and whose
		// field b links breaker.
		createLine := func(ctx SpecContext) (enumeration.Enumeration, icd.ICD) {
			GinkgoHelper()
			pump := enumeration.Enumeration{
				Name:    "Fan",
				Entries: []enumeration.Entry{{Key: "off", Value: 0, Name: "Off"}},
			}
			create(ctx, []*enumeration.Enumeration{&pump})
			line := icd.ICD{Name: "Line", Messages: []icd.Message{jsonMessage(
				field("a", pump.Key, "off"),
				field("b", breaker.Key, "open"),
				field("c", pump.Key),
			)}}
			create(ctx, nil, &line)
			return pump, line
		}
		// retrievable allows only the enumeration that plant links.
		retrievable := func(id resource.ID) bool {
			return id == enumeration.ResourceID(breaker.Key)
		}
		// apply returns a change that applies acts to breaker.
		apply := func(acts ...enumeration.Action) func(SpecContext, gorp.Tx) error {
			return func(ctx SpecContext, tx gorp.Tx) error {
				return exportEnums.NewWriter(tx).Apply(ctx, breaker.Key, acts...)
			}
		}
		// set returns an action that sets the value at path.
		set := func(value any, path ...string) enumeration.Action {
			return enumeration.NewSetAction(
				enumeration.SetPayload{Path: path, Value: value},
			)
		}
		// remove returns an action that removes the entry with key.
		remove := func(key string) enumeration.Action {
			return enumeration.NewRemoveAction(
				enumeration.RemovePayload{Path: []string{"entries"}, Key: key},
			)
		}

		BeforeEach(func(ctx SpecContext) {
			exportDB = openDB()
			registry = imex.NewService()
			exportSvc, exportEnums = openService(ctx, exportDB, registry)
			breaker = enumeration.Enumeration{
				Name: "Breaker",
				Entries: []enumeration.Entry{
					{Key: "open", Value: 0, Name: "Open"},
					{Key: "closed", Value: 1, Name: "Closed"},
					{Key: "tripped", Value: 2, Name: "Tripped"},
				},
			}
			create(ctx, []*enumeration.Enumeration{&breaker})
			plant = icd.ICD{
				Name: "Plant",
				Messages: []icd.Message{
					jsonMessage(field("main", breaker.Key, "open", "closed")),
				},
			}
			create(ctx, nil, &plant)
		})

		It(
			"Should export each linked enumeration once, in field order",
			func(ctx SpecContext) {
				pump, line := createLine(ctx)
				env := export(ctx, line)
				c := MustSucceed(env.Decode[carried]())
				Expect(c.EnumerationVersion).To(Equal(enumerationversions.Latest))
				pump.Handle, breaker.Handle = "", ""
				Expect(
					c.Enumerations,
				).To(Equal([]enumeration.Enumeration{pump, breaker}))
			},
		)

		It(
			"Should link the stored enumeration when the importer can retrieve it",
			func(ctx SpecContext) {
				before := count(ctx)
				ic := importFile(
					ctx,
					export(ctx, plant),
					imex.ImportOptions{Retrievable: retrievable},
				)
				Expect(statesOf(ic, 0)).To(Equal(statesOf(plant, 0)))
				Expect(count(ctx)).To(Equal(before))
			},
		)

		DescribeTable(
			"Should link the stored enumeration when only unused parts differ",
			func(ctx SpecContext, change func(SpecContext, gorp.Tx) error) {
				env := export(ctx, plant)
				commit(ctx, func(tx gorp.Tx) error { return change(ctx, tx) })
				before := count(ctx)
				ic := importFile(ctx, env, imex.ImportOptions{Retrievable: retrievable})
				Expect(statesOf(ic, 0)).To(Equal(statesOf(plant, 0)))
				Expect(count(ctx)).To(Equal(before))
			},
			Entry("names", apply(
				set("Main breaker", "name"),
				set("Opened", "entries", "open", "name"),
			)),
			Entry("colors", apply(set(
				color.Ref{Variant: color.FixedRef{Value: xcolor.Color{R: 255, A: 255}}},
				"entries", "open", "color",
			))),
			Entry("unused entries", apply(remove("tripped"))),
		)

		DescribeTable(
			"Should copy the carried enumeration",
			func(
				ctx SpecContext,
				allowed func(resource.ID) bool,
				change func(SpecContext, gorp.Tx) error,
			) {
				env := export(ctx, plant)
				if change != nil {
					commit(ctx, func(tx gorp.Tx) error { return change(ctx, tx) })
				}
				before := count(ctx)
				ic := importFile(ctx, env, imex.ImportOptions{Retrievable: allowed})
				states := statesOf(ic, 0)
				Expect(states.Enumeration).ToNot(Equal(breaker.Key))
				Expect(states.Words).To(Equal(statesOf(plant, 0).Words))
				Expect(count(ctx)).To(Equal(before + 1))
				copied := retrieveEnumeration(ctx, states.Enumeration)
				Expect(copied.Name).To(Equal("Breaker (1)"))
				Expect(copied.Handle).To(Equal("breaker_2"))
				Expect(copied.Entries).To(Equal(breaker.Entries))
			},
			Entry("when the importer can retrieve no record", nil, nil),
			Entry(
				"when the importer cannot retrieve the enumeration",
				func(resource.ID) bool { return false },
				nil,
			),
			Entry(
				"when a used entry has another value",
				retrievable,
				apply(set(5, "entries", "open", "value")),
			),
			Entry(
				"when a used entry is removed",
				retrievable,
				apply(remove("closed")),
			),
		)

		It("Should copy an enumeration that no record holds under its key", func(
			ctx SpecContext,
		) {
			env := export(ctx, plant)
			commit(ctx, func(tx gorp.Tx) error {
				if err := exportSvc.NewWriter(tx).Delete(ctx, plant.Key); err != nil {
					return err
				}
				return exportEnums.NewWriter(tx).Delete(ctx, breaker.Key)
			})
			before := count(ctx)
			opts := imex.ImportOptions{Retrievable: retrievable}
			first := statesOf(importFile(ctx, env, opts), 0)
			Expect(first.Enumeration).To(Equal(breaker.Key))
			Expect(retrieveEnumeration(ctx, breaker.Key).Entries).To(
				Equal(breaker.Entries),
			)
			second := statesOf(importFile(ctx, env, opts), 0)
			Expect(second.Enumeration).To(Equal(breaker.Key))
			Expect(count(ctx)).To(Equal(before + 1))
		})

		DescribeTable("Should clean the name of a carried enumeration",
			func(ctx SpecContext, name, expected string) {
				env := rewrite(export(ctx, plant), func(c *carried) {
					c.Enumerations[0].Name = name
				})
				made := statesOf(importFile(ctx, env, imex.ImportOptions{}), 0)
				Expect(retrieveEnumeration(ctx, made.Enumeration).Name).
					To(Equal(expected))
			},
			Entry("whitespace at the ends", " Vent mode\t", "Vent mode"),
			Entry("only whitespace", "  ", "Enumeration"),
		)

		// intoProject moves plant and breaker into a new project and returns its key.
		intoProject := func(ctx SpecContext) project.Key {
			GinkgoHelper()
			projects := MustOpen(
				project.OpenService(ctx, project.ServiceConfig{DB: exportDB}),
			)
			proj := project.Project{Name: uuid.New().String()}
			commit(ctx, func(tx gorp.Tx) error {
				return projects.NewWriter(tx).Create(ctx, &proj)
			})
			commit(ctx, func(tx gorp.Tx) error {
				if err := apply(set(proj.Key, "project"))(ctx, tx); err != nil {
					return err
				}
				return exportSvc.NewWriter(tx).Apply(ctx, plant.Key, icd.NewSetAction(
					icd.SetPayload{Path: []string{"project"}, Value: proj.Key},
				))
			})
			Expect(retrieveICD(ctx, exportSvc, exportDB, plant.Key).Project).
				To(Equal(&proj.Key))
			return proj.Key
		}

		DescribeTable(
			"Should keep the enumeration that the replaced ICD links",
			func(ctx SpecContext, inProject bool, allowed func(resource.ID) bool) {
				if inProject {
					intoProject(ctx)
				}
				env := export(ctx, plant)
				before := count(ctx)
				opts := imex.ImportOptions{
					Record: new(icd.ResourceID(plant.Key)), Retrievable: allowed,
				}
				for range 2 {
					ic := importFile(ctx, env, opts)
					Expect(ic.Key).To(Equal(plant.Key))
					Expect(statesOf(ic, 0)).To(Equal(statesOf(plant, 0)))
				}
				Expect(count(ctx)).To(Equal(before))
			},
			Entry("in the project of the ICD", true, retrievable),
			Entry("in the project of the ICD, with no right to read it", true, nil),
			Entry("with no project, with no right to read it", false, nil),
		)

		It("Should copy an enumeration that the replaced ICD does not link", func(
			ctx SpecContext,
		) {
			pump, line := createLine(ctx)
			env := export(ctx, line)
			env.Name = plant.Name
			before := count(ctx)
			ic := importFile(
				ctx, env, imex.ImportOptions{Record: new(icd.ResourceID(plant.Key))},
			)
			Expect(statesOf(ic, 0).Enumeration).ToNot(Equal(pump.Key))
			Expect(statesOf(ic, 1).Enumeration).To(Equal(breaker.Key))
			Expect(count(ctx)).To(Equal(before + 1))
		})

		It("Should import the ICD and enumeration of a project as global", func(
			ctx SpecContext,
		) {
			projectKey := intoProject(ctx)
			env := export(ctx, plant)
			c := MustSucceed(env.Decode[struct {
				carried
				Project *project.Key `json:"project"`
			}]())
			Expect(c.Project).To(BeNil())
			Expect(c.Enumerations).To(HaveExactElements(HaveField("Project", BeNil())))
			ic := importFile(ctx, env, imex.ImportOptions{Retrievable: retrievable})
			Expect(ic.Project).To(BeNil())
			copied := statesOf(ic, 0).Enumeration
			Expect(copied).ToNot(Equal(breaker.Key))
			Expect(retrieveEnumeration(ctx, copied).Project).To(BeNil())
			Expect(retrieveEnumeration(ctx, breaker.Key).Project).
				To(Equal(&projectKey))
		})

		It("Should put the ICD of a tree file in its project", func(ctx SpecContext) {
			projectKey := intoProject(ctx)
			ic := importFile(ctx, export(ctx, plant), imex.ImportOptions{
				Tree: true, Parent: project.ResourceID(projectKey),
			})
			Expect(ic.Project).To(Equal(&projectKey))
		})

		It("Should give each field the copy or stored record of its enumeration", func(
			ctx SpecContext,
		) {
			pump, line := createLine(ctx)
			before := count(ctx)
			ic := importFile(
				ctx,
				export(ctx, line),
				imex.ImportOptions{Retrievable: retrievable},
			)
			copied := statesOf(ic, 0).Enumeration
			Expect(copied).ToNot(Equal(pump.Key))
			Expect(retrieveEnumeration(ctx, copied).Name).To(Equal("Fan (1)"))
			Expect(statesOf(ic, 1).Enumeration).To(Equal(breaker.Key))
			Expect(statesOf(ic, 2).Enumeration).To(Equal(copied))
			Expect(count(ctx)).To(Equal(before + 1))
		})

		It("Should refuse a field whose enumeration the file does not carry", func(
			ctx SpecContext,
		) {
			env := rewrite(export(ctx, plant), func(c *carried) {
				c.Enumerations = nil
			})
			Expect(svc.Decode(ctx, env)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(`messages.0.payload.fields.0.states.enumeration: the file `+
					`carries no enumeration `+breaker.Key.String()+`: validation error`),
			))
		})

		Describe("A file with no list of enumerations", func() {
			var env imex.Envelope
			BeforeEach(func(ctx SpecContext) {
				full := export(ctx, plant)
				env = MustSucceed(full.WithoutFields(svc.Format("").Carried...))
			})

			It("Should link the stored enumerations in a file of a tree", func(
				ctx SpecContext,
			) {
				projects := MustOpen(
					project.OpenService(ctx, project.ServiceConfig{DB: exportDB}),
				)
				proj := project.Project{Name: "Fridge"}
				commit(ctx, func(tx gorp.Tx) error {
					return projects.NewWriter(tx).Create(ctx, &proj)
				})
				before := count(ctx)
				ic := importFile(ctx, env, imex.ImportOptions{
					Tree: true, Parent: proj.ResourceID(), RenameIfTaken: true,
				})
				Expect(ic.Project).To(Equal(&proj.Key))
				Expect(statesOf(ic, 0)).To(SatisfyAll(
					HaveField("Enumeration", breaker.Key),
					HaveField("Words", HaveLen(2)),
				))
				Expect(count(ctx)).To(Equal(before))
			})

			It("Should lift to the same file, apart from the list", func(
				ctx SpecContext,
			) {
				text := func(e imex.Envelope) string {
					GinkgoHelper()
					frozen := MustSucceed(e.Freeze())
					return string(MustSucceed(json.Marshal(MustSucceed(
						frozen.WithoutFields(svc.Format("").Carried...),
					))))
				}
				exported := MustSucceed(
					exportSvc.Export(ctx, exportDB, icd.ResourceID(plant.Key)),
				)
				Expect(text(MustSucceed(exportSvc.Lift(ctx, env)))).
					To(Equal(text(exported)))
			})

			It("Should refuse a file of no tree", func(ctx SpecContext) {
				write := MustSucceed(exportSvc.Decode(ctx, env))
				Expect(write(ctx, exportDB, imex.ImportOptions{})).Error().
					To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(
							"messages.0.payload.fields.0.states.enumeration: "+
								"the file carries no enumeration",
						)),
					))
			})
		})

		It("Should refuse two carried enumerations with one key", func(
			ctx SpecContext,
		) {
			env := rewrite(export(ctx, plant), func(c *carried) {
				c.Enumerations = append(c.Enumerations, c.Enumerations[0])
			})
			Expect(svc.Decode(ctx, env)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(`enumerations.1.key: another enumeration has the key `+
					breaker.Key.String()+`: validation error`),
			))
		})

		It("Should refuse a copy whose entries share a value", func(ctx SpecContext) {
			env := rewrite(export(ctx, plant), func(c *carried) {
				c.Enumerations[0].Entries[1].Value = 0
			})
			write := MustSucceed(svc.Decode(ctx, env))
			Expect(write(ctx, tx, imex.ImportOptions{})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(`enumerations.0.entries.1.value: another entry has the `+
					`value 0: validation error`),
			))
		})

		It("Should refuse a carried enumeration newer than the Core supports", func(
			ctx SpecContext,
		) {
			newer := enumerationversions.Latest + 1
			env := rewrite(export(ctx, plant), func(c *carried) {
				c.EnumerationVersion = newer
			})
			Expect(svc.Decode(ctx, env)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(fmt.Sprintf(
					"enumeration_version: this Core supports enumerations up to "+
						"version %d, and the file has version %d: validation error",
					enumerationversions.Latest,
					newer,
				)),
			))
		})

		It("Should import a file that carries no enumeration at any version", func(
			ctx SpecContext,
		) {
			bare := icd.ICD{Name: "Bare", Messages: []icd.Message{jsonMessage(
				icd.JSONField{Variant: icd.FloatJSONField{
					JSONBaseField: icd.JSONBaseField{
						Name:    "flow",
						Scale:   1,
						Pointer: "/flow",
					},
				}},
			)}}
			create(ctx, nil, &bare)
			env := rewrite(export(ctx, bare), func(c *carried) {
				c.EnumerationVersion = enumerationversions.Latest + 1
			})
			Expect(
				importFile(ctx, env, imex.ImportOptions{}).Name,
			).To(Equal("Bare (1)"))
		})

		It("Should refuse a word whose entry the carried enumeration lacks", func(
			ctx SpecContext,
		) {
			env := rewrite(export(ctx, plant), func(c *carried) {
				c.Enumerations[0].Entries = c.Enumerations[0].Entries[:1]
			})
			write := MustSucceed(exportSvc.Decode(ctx, env))
			importTx := DeferClose(exportDB.OpenTx())
			Expect(write(
				ctx,
				importTx,
				imex.ImportOptions{Retrievable: retrievable},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(`messages.0.payload.fields.0.states.words.1.entry: `+
					`enumeration "Breaker (1)" has no entry "closed": validation error`),
			))
		})

		It("Should copy an enumeration without a named color the Core lacks", func(
			ctx SpecContext,
		) {
			groups := MustOpen(
				group.OpenService(ctx, group.ServiceConfig{
					DB:        exportDB,
					NameRules: channeltestutil.NameRules(),
				}),
			)
			colors := MustOpen(color.OpenService(
				ctx, color.ServiceConfig{DB: exportDB, Group: groups},
			))
			trip := color.Named{Name: "Trip", Light: xcolor.Color{R: 255, A: 255}}
			fixed := color.Ref{
				Variant: color.FixedRef{Value: xcolor.Color{G: 255, A: 255}},
			}
			commit(ctx, func(tx gorp.Tx) error {
				if err := colors.NewWriter(tx).Create(ctx, &trip); err != nil {
					return err
				}
				return exportEnums.NewWriter(tx).Apply(
					ctx,
					breaker.Key,
					set(color.Ref{Variant: color.NamedRef{Key: trip.Key}},
						"entries", "tripped", "color"),
					set(fixed, "entries", "open", "color"),
				)
			})
			env := export(ctx, plant)
			otherDB := openDB()
			otherGroups := MustOpen(
				group.OpenService(ctx, group.ServiceConfig{
					DB:        otherDB,
					NameRules: channeltestutil.NameRules(),
				}),
			)
			MustOpen(color.OpenService(
				ctx, color.ServiceConfig{DB: otherDB, Group: otherGroups},
			))
			otherSvc, otherEnums := openService(ctx, otherDB, imex.NewService())
			otherTx := DeferClose(otherDB.OpenTx())
			write := MustSucceed(otherSvc.Decode(ctx, env))
			id := MustSucceed(write(ctx, otherTx, imex.ImportOptions{}))
			ic := retrieveICD(ctx, otherSvc, otherTx, MustSucceed(uuid.Parse(id.Key)))
			var copied enumeration.Enumeration
			Expect(otherEnums.NewRetrieve().
				Where(enumeration.MatchKeys(statesOf(ic, 0).Enumeration)).
				Entry(&copied).
				Exec(ctx, otherTx)).To(Succeed())
			Expect(copied.Entries[0].Color).To(Equal(&fixed))
			Expect(copied.Entries[2].Color).To(BeNil())
		})

		It("Should import a v1 file as a copy of its carried enumeration", func(
			ctx SpecContext,
		) {
			write := MustSucceed(svc.Decode(ctx, LoadEnvelope(
				"versions/testdata/import_v1.json",
			)))
			id := MustSucceed(write(ctx, tx, imex.ImportOptions{}))
			ic := retrieveICD(ctx, svc, tx, MustSucceed(uuid.Parse(id.Key)))
			Expect(ic.Name).To(Equal("Plant"))
			states := statesOf(ic, 0)
			carried := uuid.MustParse("00000000-0000-4000-8000-0000000000e1")
			Expect(states.Enumeration).To(Equal(carried))
			Expect(states.Words).To(Equal([]icd.Word{
				{Text: "OPEN", Entry: "open"},
				{Text: "SHUT", Entry: "closed"},
			}))
			var copied enumeration.Enumeration
			Expect(enums.NewRetrieve().
				Where(enumeration.MatchKeys(states.Enumeration)).
				Entry(&copied).
				Exec(ctx, tx)).To(Succeed())
			Expect(copied.Name).To(Equal("Breaker"))
			Expect(copied.Entries).To(Equal([]enumeration.Entry{
				{Key: "open", Value: 0, Name: "Open"},
				{Key: "closed", Value: 1, Name: "Closed", Abnormal: true},
			}))
		})

		It("Should give the enum values of a file that 0.62.0 exported enumerations",
			func(ctx SpecContext) {
				write := MustSucceed(svc.Decode(ctx, LoadEnvelope(
					"testdata/released/v0.62.0/plant_a.json",
				)))
				id := MustSucceed(write(ctx, tx, imex.ImportOptions{}))
				ic := retrieveICD(ctx, svc, tx, MustSucceed(uuid.Parse(id.Key)))
				Expect(ic.Name).To(Equal("Plant A"))
				jp, ok := ic.Messages[0].Payload.Variant.(icd.JSONPayload)
				Expect(ok).To(BeTrue())
				temp, ok := jp.Fields[0].Variant.(icd.FloatJSONField)
				Expect(ok).To(BeTrue())
				var made enumeration.Enumeration
				Expect(enums.NewRetrieve().
					Where(enumeration.MatchKeys(temp.States.Enumeration)).
					Entry(&made).
					Exec(ctx, tx)).To(Succeed())
				Expect(made.Name).To(Equal("Plant A: temp"))
				Expect(made.Entries).To(HaveExactElements(
					SatisfyAll(HaveField("Value", 1.5), HaveField("Name", "LOW")),
					SatisfyAll(HaveField("Value", 2.5), HaveField("Name", "HIGH")),
				))
				low, high := made.Entries[0].Key, made.Entries[1].Key
				Expect(temp.States.Words).To(Equal([]icd.Word{
					{Text: "LOW", Entry: low},
					{Text: "HIGH", Entry: high},
					{Text: "LO", Entry: low},
				}))
				count, ok := jp.Fields[4].Variant.(icd.IntegerJSONField)
				Expect(ok).To(BeTrue())
				Expect(count.Default).To(Equal(new(payload.Integer(7))))
				state, ok := jp.Fields[8].Variant.(icd.StringJSONField)
				Expect(ok).To(BeTrue())
				Expect(state.EnumValues).To(HaveLen(2))
			},
		)

		It("Should make no enumeration for a v0 file with no enum values",
			func(ctx SpecContext) {
				var before []enumeration.Enumeration
				Expect(enums.NewRetrieve().Entries(&before).Exec(ctx, tx)).
					To(Succeed())
				write := MustSucceed(svc.Decode(ctx, LoadEnvelope(
					"versions/testdata/import_v0.json",
				)))
				id := MustSucceed(write(ctx, tx, imex.ImportOptions{}))
				Expect(retrieveICD(ctx, svc, tx, MustSucceed(uuid.Parse(id.Key))).Name).
					To(Equal("Engine"))
				var after []enumeration.Enumeration
				Expect(enums.NewRetrieve().Entries(&after).Exec(ctx, tx)).
					To(Succeed())
				Expect(after).To(HaveLen(len(before)))
			},
		)
	})
})
