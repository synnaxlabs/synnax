// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package table_test

import (
	"context"
	"fmt"
	"math"
	"runtime"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/io"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/union"
)

func setCell(key, value string) table.Action {
	return table.NewSetCellAction(
		table.SetCellPayload{Cell: cell(key, textCfg(value))},
	)
}

// wideTable returns a table with 10 rows that hold n cells in all, and one set_cell
// action for each cell.
func wideTable(n int) (table.Table, []table.Action) {
	const rows = 10
	t := table.Table{Name: "wide"}
	acts := make([]table.Action, 0, n)
	for c := range n / rows {
		t.Columns = append(
			t.Columns,
			table.Column{Key: fmt.Sprintf("c%d", c), Size: 80},
		)
	}
	for r := range rows {
		keys := make([]string, n/rows)
		for c := range keys {
			keys[c] = fmt.Sprintf("r%dc%d", r, c)
			acts = append(acts, setCell(keys[c], "new"))
		}
		t.Rows = append(t.Rows, row(fmt.Sprintf("r%d", r), 36, textCfg(""), keys...))
	}
	return defaults.Fill(t), acts
}

var _ = Describe("Batches", func() {
	create := func(ctx SpecContext, t table.Table) table.Table {
		GinkgoHelper()
		t.Project = &proj.Key
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &t)
		})).To(Succeed())
		return t
	}
	retrieve := func(ctx SpecContext, key table.Key) table.Table {
		GinkgoHelper()
		var res table.Table
		Expect(
			svc.NewRetrieve().Where(table.MatchKeys(key)).Entry(&res).Exec(ctx, db),
		).To(Succeed())
		return res
	}
	apply := func(ctx context.Context, key table.Key, acts ...table.Action) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := svc.NewWriter(tx).Apply(ctx, key, acts...)
			return err
		})
	}

	DescribeTable("Should store what the same actions give one at a time",
		func(ctx SpecContext, between ...table.Action) {
			t := create(ctx, create3x3())
			keys := []string{"a", "e", "i", "x", "ghost"}
			acts := make([]table.Action, 0, 2*len(keys)+len(between))
			for _, k := range keys {
				acts = append(acts, setCell(k, "before "+k))
			}
			acts = append(acts, between...)
			for _, k := range keys {
				acts = append(acts, setCell(k, "after "+k))
			}
			expected := retrieve(ctx, t.Key)
			for _, a := range acts {
				expected = MustSucceed(table.Reduce(expected, a))
			}
			Expect(apply(ctx, t.Key, acts...)).To(Succeed())
			Expect(retrieve(ctx, t.Key)).To(Equal(expected))
		},
		Entry("with nothing between"),
		Entry("around an added row", table.NewAddRowAction(table.AddRowPayload{
			Index: 0, Key: "r3", Size: 36, CellTemplate: cell("t", textCfg("")),
			Cells: map[string]table.Cell{"c1": cell("x", textCfg("X"))},
		})),
		Entry("around a removed row",
			table.NewRemoveRowAction(table.RemoveRowPayload{Key: "r0"})),
		Entry("around an added column", table.NewAddColAction(table.AddColPayload{
			Index: 0, Key: "c3", Size: 80, CellTemplate: cell("t", textCfg("")),
			Cells: map[string]table.Cell{"r1": cell("x", textCfg("X"))},
		})),
		Entry("around a removed column",
			table.NewRemoveColAction(table.RemoveColPayload{Key: "c1"})),
		Entry("around a moved row",
			table.NewMoveRowAction(table.MoveRowPayload{Key: "r0", To: 2})),
		Entry("around a moved column",
			table.NewMoveColAction(table.MoveColPayload{Key: "c0", To: 2})),
		Entry("around a resized row and column",
			table.NewResizeRowAction(table.ResizeRowPayload{Key: "r0", Size: 90}),
			table.NewResizeColAction(table.ResizeColPayload{Key: "c0", Size: 90})),
		Entry("around an erase that removes a row and a column",
			table.NewEraseCellsAction(table.EraseCellsPayload{
				Cells:    []string{"a", "b", "c", "d", "g", "i"},
				Template: textCfg("erased"),
			})),
		Entry("around a path edit of a cell",
			table.NewSetAction(table.SetPayload{
				Path:  []string{"rows", "r1", "cells", "e", "config", "value"},
				Value: "path",
			})),
		Entry("around a row that holds a key twice for a moment",
			table.NewAddRowAction(table.AddRowPayload{
				Index: 3, Key: "r3", Size: 36, CellTemplate: cell("t", textCfg("")),
				Cells: map[string]table.Cell{"c0": cell("a", textCfg(""))},
			}),
			setCell("a", "copy"),
			table.NewRemoveRowAction(table.RemoveRowPayload{Key: "r3"})),
	)

	DescribeTable("Should store nothing when a later action fails",
		func(ctx SpecContext, bad table.Action, err error) {
			t := create(ctx, create3x3())
			before := retrieve(ctx, t.Key)
			Expect(apply(ctx, t.Key, setCell("a", "new"), bad, setCell("b", "new"))).
				To(MatchError(err))
			Expect(retrieve(ctx, t.Key)).To(Equal(before))
		},
		Entry("with no payload",
			table.Action{Type: table.ActionTypeSetCell},
			union.ErrMissingPayload),
		Entry("with an unknown type",
			table.Action{Type: "ghost"}, union.ErrUnknownVariant),
	)

	It("Should allocate in proportion to the size of a batch", func(ctx SpecContext) {
		allocated := func(n int) uint64 {
			GinkgoHelper()
			t, acts := wideTable(n)
			t.Name = fmt.Sprintf("wide %d", n)
			t = create(ctx, t)
			least := uint64(math.MaxUint64)
			for range 3 {
				var before, after runtime.MemStats
				runtime.ReadMemStats(&before)
				Expect(apply(ctx, t.Key, acts...)).To(Succeed())
				runtime.ReadMemStats(&after)
				least = min(least, after.TotalAlloc-before.TotalAlloc)
			}
			return least
		}
		small, large := allocated(500), allocated(2000)
		GinkgoWriter.Printf("500 cells: %d bytes, 2000 cells: %d bytes\n", small, large)
		Expect(float64(large) / float64(small)).To(BeNumerically("<", 6))
	})
})

// BenchmarkApplySetCell applies one set_cell action for each cell of a table.
func BenchmarkApplySetCell(b *testing.B) {
	RegisterTestingT(b)
	ctx := b.Context()
	db := gorp.Wrap(memkv.New())
	stop := GoRun(ctx, db.Run)
	projects := MustSucceed(project.OpenService(ctx, project.ServiceConfig{DB: db}))
	styles := MustSucceed(text.OpenService(ctx, text.ServiceConfig{DB: db}))
	tables := MustSucceed(table.OpenService(ctx, table.ServiceConfig{
		DB: db, ImEx: imex.NewService(), Channel: new(channel.Service),
	}))
	defer func() {
		Expect(stop()).To(Succeed())
		Expect(io.MultiCloser{tables, styles, projects, db}.Close()).To(Succeed())
	}()
	p := project.Project{Name: "bench"}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return projects.NewWriter(tx).Create(ctx, &p)
	})).To(Succeed())
	for _, n := range []int{10, 100, 1_000, 10_000} {
		t, acts := wideTable(n)
		t.Name, t.Project = fmt.Sprintf("wide %d", n), &p.Key
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return tables.NewWriter(tx).Create(ctx, &t)
		})).To(Succeed())
		b.Run(fmt.Sprintf("cells=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if err := db.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := tables.NewWriter(tx).Apply(ctx, t.Key, acts...)
					return err
				}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
