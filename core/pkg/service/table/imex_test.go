// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package table_test

import (
	"fmt"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	"github.com/synnaxlabs/synnax/pkg/service/table/versions"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	texttestutil "github.com/synnaxlabs/synnax/pkg/service/text/testutil"
	xcolor "github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ImEx", func() {
	DescribeTable("Match",
		func(body map[string]any, expected bool) {
			Expect(svc.Match(body)).To(Equal(expected))
		},
		Entry("layout and cells", map[string]any{"layout": nil, "cells": nil}, true),
		Entry("layout without cells", map[string]any{"layout": nil}, false),
		Entry("cells without layout", map[string]any{"cells": nil}, false),
		Entry("empty body", map[string]any{}, false),
		Entry("log markers", map[string]any{"channels": []any{}}, false),
	)

	It("Should not require its channel links", func() {
		Expect(svc.RequiresLinks()).To(BeFalse())
	})

	Describe("Export", func() {
		It("Should export a table as a versioned envelope", func(ctx SpecContext) {
			t := defaults.Fill(table.Table{Project: &proj.Key, Name: "exported"})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			env := MustSucceed(svc.Export(ctx, db, table.ResourceID(t.Key)))
			Expect(env.Version).To(Equal(versions.Latest))
			Expect(env.Type).To(Equal("table"))
			Expect(env.Name).To(Equal("exported"))

			wire := WireRoundTrip(env)
			decoded := MustSucceed(wire.Decode[table.Table]())
			Expect(decoded.Name).To(Equal("exported"))
		})

		It("Should return not found for a missing key", func(ctx SpecContext) {
			id := resource.ID{
				Type: resource.TypeTable,
				Key:  uuid.New().String(),
			}
			Expect(svc.Export(ctx, db, id)).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should error on an invalid UUID key", func(ctx SpecContext) {
			id := resource.ID{Type: resource.TypeTable, Key: "not-a-uuid"}
			Expect(
				svc.Export(ctx, db, id),
			).Error().
				To(MatchError(ContainSubstring("uuid")))
		})
	})

	Describe("Import", func() {
		importAndRetrieve := func(
			ctx SpecContext, path string, opts imex.ImportOptions,
		) table.Table {
			GinkgoHelper()
			var id resource.ID
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				id, err = imexSvc.Import(ctx, tx, LoadEnvelope(path), opts)
				return err
			})).To(Succeed())
			Expect(id.Type).To(Equal(resource.TypeTable))
			key := MustSucceed(uuid.Parse(id.Key))
			var res table.Table
			Expect(svc.NewRetrieve().
				Where(table.MatchKeys(key)).
				Entry(&res).
				Exec(ctx, db)).To(Succeed())
			return res
		}

		It("Should import a current snake_case envelope", func(ctx SpecContext) {
			res := importAndRetrieve(
				ctx,
				"versions/testdata/import_v1.json",
				imex.ImportOptions{Parent: proj.ResourceID()},
			)
			Expect(res.Name).To(Equal("Server Typed"))
			Expect(res.Rows).To(HaveLen(1))
			Expect(keysOf(res.Rows[0])).To(Equal([]string{"c1"}))
			Expect(res.Columns).To(Equal([]table.Column{{Key: "col-0", Size: 100}}))
			Expect(asText(configOf(res, "c1")).Value).To(Equal("hi"))
		})

		It(
			"Should import a v1 Console typed export carrying camelCase keys",
			func(ctx SpecContext) {
				res := importAndRetrieve(
					ctx,
					"versions/testdata/import_typed_console.json",
					imex.ImportOptions{Parent: proj.ResourceID()},
				)
				Expect(res.Name).To(Equal("Console Typed"))
				Expect(res.Rows).To(HaveLen(1))
				Expect(asText(configOf(res, "c1")).TextStyle).
					To(Equal(texttestutil.Fixed(14, 700)))
			},
		)

		It(
			"Should import a v0 Console state through the legacy chain",
			func(ctx SpecContext) {
				res := importAndRetrieve(
					ctx,
					"versions/testdata/import_v0_state.json",
					imex.ImportOptions{
						Filename: "Legacy Table.json",
						Parent:   proj.ResourceID(),
					},
				)
				Expect(res.Name).To(Equal("Legacy Table"))
				Expect(res.Rows).To(HaveLen(1))
				Expect(keysOf(res.Rows[0])).To(Equal([]string{"c1", "c2"}))
				Expect(res.Columns).To(Equal([]table.Column{
					{Key: "col-0", Size: 100},
					{Key: "col-1", Size: 120},
				}))
				Expect(configOf(res, "c2").Variant).
					To(BeAssignableToTypeOf(table.ReadoutCellConfig{}))
				Expect(asText(configOf(res, "c1")).TextStyle).
					To(Equal(texttestutil.Fixed(14, 700)))
			},
		)

		It("Should reject a file of no tree with no project", func(ctx SpecContext) {
			env := LoadEnvelope("versions/testdata/import_v1.json")
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := imexSvc.Import(ctx, tx, env, imex.ImportOptions{})
				return err
			})).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("parent: must be a project")),
			))
		})

		It(
			"Should refuse a group that is not in the parent project",
			func(ctx SpecContext) {
				g := svctestutil.CreateGroupInNewProject(ctx, db, projectSvc, groupSvc)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := imexSvc.Import(
						ctx,
						tx,
						LoadEnvelope("versions/testdata/import_v1.json"),
						imex.ImportOptions{Parent: proj.ResourceID(), Group: &g.Key},
					)
					return err
				})).To(SatisfyAll(
					MatchError(ContainSubstring(fmt.Sprintf(
						"group: group %s is not in project %s", g.Key, proj.Key,
					))),
					MatchError(ContainSubstring("validation error")),
				))
				Expect(svc.NewRetrieve().
					Where(table.MatchGroups(g.Key)).
					Count(ctx, db)).To(BeZero())
			},
		)

		ItImports(func() Imports {
			return Imports{
				DB:      db,
				Service: imexSvc,
				Type:    "table",
				Path:    "versions/testdata/import_v1.json",
				Parent:  proj.ResourceID(),
			}
		})
	})

	Describe("Round trip", func() {
		It(
			"Should preserve table content through export then import",
			func(ctx SpecContext) {
				original := defaults.Fill(table.Table{
					Project: &proj.Key,
					Name:    "round-trip",
					Rows:    []table.Row{row("r0", 42, textCfg("hi"), "c1")},
					Columns: []table.Column{{Key: "c0", Size: 77}},
				})
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &original)
				})).To(Succeed())
				env := MustSucceed(svc.Export(ctx, db, table.ResourceID(original.Key)))
				var id resource.ID
				Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
					id, err = imexSvc.Import(ctx, tx, WireRoundTrip(env),
						imex.ImportOptions{
							Parent:        proj.ResourceID(),
							RenameIfTaken: true,
						})
					return err
				})).To(Succeed())
				key := MustSucceed(uuid.Parse(id.Key))
				Expect(key).ToNot(Equal(original.Key))
				var res table.Table
				Expect(svc.NewRetrieve().
					Where(table.MatchKeys(key)).
					Entry(&res).
					Exec(ctx, db)).To(Succeed())
				Expect(res.Name).To(Equal("round-trip (1)"))
				Expect(res.Rows).To(Equal(original.Rows))
				Expect(res.Columns).To(Equal(original.Columns))
			},
		)

		DescribeTable(
			"Should keep a cell's named color only when the Core holds it",
			func(ctx SpecContext, held bool) {
				named := color.Named{
					Name:    "Custom",
					Project: &proj.Key,
					Light:   MustSucceed(xcolor.Parse("#123456")),
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return colorSvc.NewWriter(tx).Create(ctx, &named)
				})).To(Succeed())
				ref := &color.Ref{Variant: color.NamedRef{Key: named.Key}}
				colored := cell("c1", textCfg(""))
				colored.FillColor = ref
				original := defaults.Fill(table.Table{
					Project: &proj.Key,
					Name:    "colored",
					Rows: []table.Row{
						{Key: "r0", Size: 30, Cells: []table.Cell{colored}},
					},
					Columns: []table.Column{{Key: "c0", Size: 80}},
				})
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &original)
				})).To(Succeed())
				env := MustSucceed(svc.Export(ctx, db, table.ResourceID(original.Key)))
				if !held {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return colorSvc.NewWriter(tx).Delete(ctx, named.Key)
					})).To(Succeed())
				}
				var id resource.ID
				Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
					id, err = imexSvc.Import(ctx, tx, WireRoundTrip(env),
						imex.ImportOptions{
							Parent:        proj.ResourceID(),
							RenameIfTaken: true,
						})
					return err
				})).To(Succeed())
				var res table.Table
				Expect(svc.NewRetrieve().
					Where(table.MatchKeys(MustSucceed(uuid.Parse(id.Key)))).
					Entry(&res).
					Exec(ctx, db)).To(Succeed())
				fill := cellOf(res, "c1").FillColor
				if held {
					Expect(fill).To(Equal(ref))
				} else {
					Expect(fill).To(BeNil())
				}
			},
			Entry("held", true),
			Entry("missing", false),
		)

		It(
			"Should give text whose style is missing the default of its cell",
			func(ctx SpecContext) {
				style := texttestutil.Create(ctx, db, textSvc, text.Style{
					Name: "Alarm", Size: 20, Weight: 700, Project: &proj.Key,
				})
				ref := texttestutil.Ref(style)
				original := defaults.Fill(table.Table{
					Project: &proj.Key,
					Name:    "styled",
					Rows: []table.Row{{Key: "r0", Size: 30, Cells: []table.Cell{
						cell("text", defaults.Fill(table.CellConfig{
							Variant: table.TextCellConfig{TextStyle: ref},
						})),
						cell("readout", defaults.Fill(table.CellConfig{
							Variant: table.ReadoutCellConfig{TextStyle: ref},
						})),
					}}},
					Columns: []table.Column{
						{Key: "c0", Size: 80},
						{Key: "c1", Size: 80},
					},
				})
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, &original)
				})).To(Succeed())
				env := MustSucceed(svc.Export(ctx, db, table.ResourceID(original.Key)))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return textSvc.NewWriter(tx).Delete(ctx, style.Key)
				})).To(Succeed())
				var id resource.ID
				Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
					id, err = imexSvc.Import(ctx, tx, WireRoundTrip(env),
						imex.ImportOptions{
							Parent:        proj.ResourceID(),
							RenameIfTaken: true,
						})
					return err
				})).To(Succeed())
				var res table.Table
				Expect(svc.NewRetrieve().
					Where(table.MatchKeys(MustSucceed(uuid.Parse(id.Key)))).
					Entry(&res).
					Exec(ctx, db)).To(Succeed())
				Expect(asText(configOf(res, "text")).TextStyle).
					To(Equal(texttestutil.Builtin("Label")))
				Expect(configOf(res, "readout").Variant).
					To(HaveField("TextStyle", Equal(texttestutil.Builtin("Readout"))))
			},
		)
	})
})
