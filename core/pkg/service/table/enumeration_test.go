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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	"github.com/synnaxlabs/x/defaults"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Enumeration references", func() {
	var (
		used, other enumeration.Enumeration
		t           table.Table
	)
	createEnumeration := func(ctx SpecContext, name string) enumeration.Enumeration {
		GinkgoHelper()
		created := []enumeration.Enumeration{{Name: name, Project: &proj.Key}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return enumSvc.NewWriter(tx).CreateMany(ctx, created)
		})).To(Succeed())
		return created[0]
	}
	retrieve := func(ctx SpecContext, key table.Key) *enumeration.Key {
		GinkgoHelper()
		var res table.Table
		Expect(svc.NewRetrieve().
			Where(table.MatchKeys(key)).
			Entry(&res).
			Exec(ctx, db)).To(Succeed())
		readout, ok := configOf(res, "a").Variant.(table.ReadoutCellConfig)
		return MustBeOK(readout, ok).Enumeration
	}
	BeforeEach(func(ctx SpecContext) {
		used = createEnumeration(ctx, "Breaker")
		other = createEnumeration(ctx, "Vent")
		t = defaults.Fill(table.Table{
			Project: &proj.Key,
			Name:    "names",
			Rows: []table.Row{row("r0", 30, defaults.Fill(table.CellConfig{
				Variant: table.ReadoutCellConfig{Enumeration: &used.Key},
			}), "a")},
			Columns: []table.Column{{Key: "c0", Size: 80}},
		})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &t)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := svc.NewWriter(tx).Delete(ctx, t.Key); err != nil {
					return err
				}
				return enumSvc.NewWriter(tx).Delete(ctx, used.Key, other.Key)
			})).To(Succeed())
		})
	})

	It("Should list a table whose readout uses the enumeration", func(
		ctx SpecContext,
	) {
		Expect(enumSvc.Uses(ctx, db, used.Key)).
			To(Equal([]resource.ID{table.ResourceID(t.Key)}))
		Expect(enumSvc.Uses(ctx, db, other.Key)).To(BeEmpty())
	})

	It("Should refuse the delete of an enumeration that a readout uses", func(
		ctx SpecContext,
	) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return enumSvc.NewWriter(tx).Delete(ctx, used.Key)
		})).To(MatchError(gorp.RestrictError{
			Target:    gorp.NewTarget("enumeration", used.Key),
			Holder:    gorp.NewTarget("table", t.Key),
			Reference: "rows.cells.config.enumeration",
		}))
	})

	DescribeTable("Should list and hold the enumeration of a control", func(
		ctx SpecContext, config func(*enumeration.Key) table.CellConfigVariant,
	) {
		commands := defaults.Fill(table.Table{
			Project: &proj.Key,
			Name:    "commands",
			Rows: []table.Row{row("r0", 30, defaults.Fill(table.CellConfig{
				Variant: config(&other.Key),
			}), "a")},
			Columns: []table.Column{{Key: "c0", Size: 80}},
		})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &commands)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, commands.Key)
			})).To(Succeed())
		})
		Expect(enumSvc.Uses(ctx, db, other.Key)).
			To(Equal([]resource.ID{table.ResourceID(commands.Key)}))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return enumSvc.NewWriter(tx).Delete(ctx, other.Key)
		})).To(MatchError(gorp.RestrictError{
			Target:    gorp.NewTarget("enumeration", other.Key),
			Holder:    gorp.NewTarget("table", commands.Key),
			Reference: "rows.cells.config.enumeration",
		}))
	},
		Entry("a button", func(k *enumeration.Key) table.CellConfigVariant {
			return table.ButtonCellConfig{Enumeration: k}
		}),
		Entry("a select", func(k *enumeration.Key) table.CellConfigVariant {
			return table.SelectCellConfig{Enumeration: k}
		}),
	)

	It("Should move a readout to the replacing enumeration", func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return enumSvc.NewWriter(tx).Replace(ctx, used.Key, other.Key)
		})).To(Succeed())
		Expect(retrieve(ctx, t.Key)).To(Equal(&other.Key))
	})

	DescribeTable(
		"Should keep the enumeration of an import only when the Core holds it",
		func(ctx SpecContext, held bool) {
			named := createEnumeration(ctx, "Exported")
			exported := t
			exported.Key, exported.Handle = uuid.Nil(), ""
			exported.Name = uuid.New().String()
			exported.Rows = []table.Row{row("r0", 30, defaults.Fill(table.CellConfig{
				Variant: table.ReadoutCellConfig{Enumeration: &named.Key},
			}), "a")}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &exported)
			})).To(Succeed())
			env := MustSucceed(svc.Export(ctx, db, table.ResourceID(exported.Key)))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := svc.NewWriter(tx).Delete(ctx, exported.Key); err != nil {
					return err
				}
				if held {
					return nil
				}
				return enumSvc.NewWriter(tx).Delete(ctx, named.Key)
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
			key := MustSucceed(uuid.Parse(id.Key))
			var want *enumeration.Key
			if held {
				want = &named.Key
			}
			Expect(retrieve(ctx, key)).To(Equal(want))
		},
		Entry("held", true),
		Entry("missing", false),
	)
})
