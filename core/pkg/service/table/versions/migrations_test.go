// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package versions_test

import (
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	ontology "github.com/synnaxlabs/synnax/pkg/service/ontology/versions/v0"
	projectv3 "github.com/synnaxlabs/synnax/pkg/service/project/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/table/versions"
	v2 "github.com/synnaxlabs/synnax/pkg/service/table/versions/v2"
	text "github.com/synnaxlabs/synnax/pkg/service/text/versions/v0"
	"github.com/synnaxlabs/x/defaults"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Migrations", func() {
	It(
		"Should key the rows and columns of a table stored by a v2 Core",
		func(ctx SpecContext) {
			db := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(db.Run)
			last := slices.IndexFunc(versions.Migrations, func(m gorp.Migration) bool {
				return m.Key() == v2.Migration.Key()
			})
			v2Chain := versions.Migrations[:last+1]
			MustSucceed(gorp.OpenTable(ctx, gorp.TableConfig[v2.Key, *v2.Table]{
				DB:         db,
				Migrations: v2Chain,
			}))
			stored := v2.Table{
				Key:  uuid.New(),
				Name: "t",
				Rows: []v2.Row{
					{Size: 36, Cells: []string{"a", "b"}},
					{Size: 40, Cells: []string{"c", "d"}},
				},
				Columns: []v2.Column{{Size: 72}, {Size: 100}},
				Cells: map[string]v2.CellConfig{
					"a": {Variant: v2.TextCellConfig{Value: "A"}},
				},
			}
			stored = defaults.Fill(stored)
			Expect(gorp.NewCreate[v2.Key, *v2.Table]().Entry(&stored).Exec(ctx, db)).
				To(Succeed())
			proj := projectv3.Project{Key: uuid.New(), Name: "Project"}
			Expect(gorp.NewCreate[projectv3.Key, *projectv3.Project]().
				Entry(&proj).
				Exec(ctx, db)).To(Succeed())
			owner := ontology.Relationship{
				From: resource.ID{Type: resource.TypeProject, Key: proj.Key.String()},
				Type: ontology.RelationshipTypeParentOf,
				To:   resource.ID{Type: resource.TypeTable, Key: stored.Key.String()},
			}
			Expect(gorp.NewCreate[string, *ontology.Relationship]().
				Entry(&owner).
				Exec(ctx, db)).To(Succeed())
			MustSucceed(
				gorp.OpenTable(ctx, gorp.TableConfig[versions.Key, *versions.Table]{
					DB:         db,
					Migrations: versions.Migrations,
				}),
			)
			var got versions.Table
			Expect(gorp.BindValue(gorp.NewRetrieve[versions.Key, *versions.Table]().
				Where(gorp.MatchKeys[versions.Key, *versions.Table](stored.Key)),
				&got).Exec(ctx, db)).To(Succeed())
			style := text.Ref{Variant: text.FixedRef{Size: 14, Weight: 400}}
			cell := func(key, value string) versions.Cell {
				c := versions.Cell{
					Key: key,
					Config: versions.CellConfig{
						Variant: versions.TextCellConfig{
							Value:     value,
							TextStyle: style,
						},
					},
				}
				c.Config = defaults.Fill(c.Config)
				return c
			}
			Expect(got.Rows).To(Equal([]versions.Row{
				{
					Key:   "row-0",
					Size:  36,
					Cells: []versions.Cell{cell("a", "A"), cell("b", "")},
				},
				{
					Key:   "row-1",
					Size:  40,
					Cells: []versions.Cell{cell("c", ""), cell("d", "")},
				},
			}))
			Expect(got.Columns).To(Equal([]versions.Column{
				{Key: "col-0", Size: 72},
				{Key: "col-1", Size: 100},
			}))
			Expect(got.Validate()).To(Succeed())
		},
	)

	// Applied migrations are tracked by key, so renaming or reordering an entry
	// re-runs or skips it on stores that already migrated. The chain is pinned
	// verbatim; extend it for a new version, never edit shipped entries.
	It("Should pin the migration chain keys in order", func() {
		Expect(lo.Map(
			versions.Migrations,
			func(m gorp.Migration, _ int) string { return m.Key() },
		)).To(Equal([]string{
			"normalize_keys",
			"msgpack_to_orc",
			"v55_lift_typed_table",
			"v2_typed_cell_configs",
			"v3_row_and_column_keys",
			"v61_add_group",
			"v61_table_group_membership",
			"v61_table_owner",
			"v62_table_delete_range_owned",
			"v62_table_drop_range",
			"v62_color_bytes_cells_in_rows",
			"v62_require_name",
			"v63_color_ref",
			"v63_trim_names",
		}))
	})
})
