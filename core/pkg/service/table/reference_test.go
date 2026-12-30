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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	colortestutil "github.com/synnaxlabs/synnax/pkg/service/color/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	texttestutil "github.com/synnaxlabs/synnax/pkg/service/text/testutil"
	"github.com/synnaxlabs/x/defaults"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Color references", func() {
	It(
		"Should inline a deleted named color into the cells that use it",
		func(ctx SpecContext) {
			gone := colortestutil.CreateNamed(ctx, db, colorSvc, "Fault", "#ff0000")
			kept := colortestutil.CreateNamed(ctx, db, colorSvc, "Nominal", "#00ff00")
			text := defaults.Fill(table.Cell{
				Key: "a",
				Config: table.CellConfig{Variant: table.TextCellConfig{
					TextColor: colortestutil.Ref(kept),
				}},
				FillColor: colortestutil.Ref(gone),
				Borders: table.Borders{
					Top:    &table.Line{Color: colortestutil.Ref(gone)},
					Right:  &table.Line{Color: colortestutil.Ref(kept)},
					Bottom: &table.Line{Color: colortestutil.Ref(gone)},
					Left:   &table.Line{},
				},
			})
			value := defaults.Fill(table.CellConfig{Variant: table.ReadoutCellConfig{
				TextColor: colortestutil.Ref(gone),
			}})
			t := defaults.Fill(table.Table{
				Project: &proj.Key,
				Name:    "colored",
				Rows: []table.Row{{
					Key:   "r",
					Size:  30,
					Cells: []table.Cell{text, cell("b", value)},
				}},
				Columns: []table.Column{{Key: "c0", Size: 80}, {Key: "c1", Size: 80}},
			})
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := svc.NewWriter(tx).Delete(ctx, t.Key); err != nil {
						return err
					}
					return colorSvc.NewWriter(tx).Delete(ctx, kept.Key)
				})).To(Succeed())
			})
			rec := &Recorder[table.Key, table.Action]{}
			DeferCleanup(svc.OnAction(rec.Record))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return colorSvc.NewWriter(tx).Delete(ctx, gone.Key)
			})).To(Succeed())
			var res table.Table
			Expect(svc.NewRetrieve().
				Where(table.MatchKeys(t.Key)).
				Entry(&res).
				Exec(ctx, db)).To(Succeed())
			fixed := &color.Ref{Variant: color.FixedRef{Value: gone.Light}}
			a := cellOf(res, "a")
			Expect(a.FillColor).To(Equal(fixed))
			Expect(a.Borders.Top.Color).To(Equal(fixed))
			Expect(a.Borders.Right.Color).To(Equal(colortestutil.Ref(kept)))
			Expect(a.Borders.Bottom.Color).To(Equal(fixed))
			Expect(a.Borders.Left.Color).To(BeNil())
			Expect(
				asText(configOf(res, "a")).TextColor,
			).To(Equal(colortestutil.Ref(kept)))
			v, ok := configOf(res, "b").Variant.(table.ReadoutCellConfig)
			Expect(MustBeOK(v, ok).TextColor).To(Equal(fixed))
			seen := rec.Snapshot()
			Expect(seen).To(HaveLen(1))
			Expect(seen[0].Key).To(Equal(t.Key))
			Expect(seen[0].Actions).To(HaveLen(1))
			Expect(seen[0].Actions[0].Create).ToNot(BeNil())
			Expect(seen[0].Actions[0].Create.Table).To(Equal(res))
		},
	)
})

var _ = Describe("Text style references", func() {
	styledTable := func(style text.Style) table.Table {
		ref := texttestutil.Ref(style)
		return defaults.Fill(table.Table{
			Project: &proj.Key,
			Name:    "styled",
			Rows: []table.Row{{Key: "r", Size: 30, Cells: []table.Cell{
				cell("text", defaults.Fill(table.CellConfig{
					Variant: table.TextCellConfig{TextStyle: ref},
				})),
				cell("readout", defaults.Fill(table.CellConfig{
					Variant: table.ReadoutCellConfig{TextStyle: ref},
				})),
				cell("other", textCfg("")),
			}}},
			Columns: []table.Column{
				{Key: "c0", Size: 80}, {Key: "c1", Size: 80}, {Key: "c2", Size: 80},
			},
		})
	}

	It(
		"Should inline a deleted text style into the cells that use it",
		func(ctx SpecContext) {
			gone := texttestutil.Create(ctx, db, textSvc, text.Style{
				Name: "Alarm", Size: 20, Weight: 700, Project: &proj.Key,
			})
			t := styledTable(gone)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			Expect(db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
				Expect(textSvc.Uses(ctx, snap, gone.Key)).
					To(Equal([]resource.ID{t.ResourceID()}))
				return nil
			})).To(Succeed())
			rec := &Recorder[table.Key, table.Action]{}
			DeferCleanup(svc.OnAction(rec.Record))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return textSvc.NewWriter(tx).Delete(ctx, gone.Key)
			})).To(Succeed())
			var res table.Table
			Expect(svc.NewRetrieve().
				Where(table.MatchKeys(t.Key)).
				Entry(&res).
				Exec(ctx, db)).To(Succeed())
			fixed := texttestutil.Fixed(20, 700)
			for _, key := range []string{"text", "readout"} {
				Expect(configOf(res, key).Variant).
					To(HaveField("TextStyle", Equal(fixed)))
			}
			Expect(asText(configOf(res, "other")).TextStyle).
				To(Equal(texttestutil.Builtin("Label")))
			seen := rec.Snapshot()
			Expect(seen).To(HaveLen(1))
			Expect(seen[0].Key).To(Equal(t.Key))
			Expect(seen[0].Actions).To(HaveLen(1))
			Expect(seen[0].Actions[0].Create).ToNot(BeNil())
			Expect(seen[0].Actions[0].Create.Table).To(Equal(res))
		},
	)

	It("Should refuse a text style of another project", func(ctx SpecContext) {
		other := project.Project{Name: "other text styles of tables"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return projectSvc.NewWriter(tx).Create(ctx, &other)
		})).To(Succeed())
		t := styledTable(texttestutil.Create(ctx, db, textSvc, text.Style{
			Name: "Alarm", Size: 20, Weight: 700, Project: &other.Key,
		}))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &t)
		})).To(MatchError(validate.ErrValidation))
	})
})
