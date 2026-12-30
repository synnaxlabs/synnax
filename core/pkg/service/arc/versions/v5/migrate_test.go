// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v5_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	v4 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v4"
	v5 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v5"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Migration", func() {
	It("Should lift each Arc with no channel lists and the rest unchanged", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v4.Key, *v4.Arc]{DB: db}))
		dir := uuid.New()
		textSource := func(raw string) v4.Source {
			return v4.Source{
				Variant: v4.TextSource{Text: text.Text{Doc: text.Create(raw)}},
			}
		}
		automation := v4.Base{
			Key:       uuid.New(),
			Name:      "automation",
			Directory: &dir,
			Source:    textSource("a -> b"),
		}
		module := v4.Base{
			Key:    uuid.New(),
			Name:   "module",
			Source: textSource("func f() {}"),
		}
		arcs := []v4.Arc{
			{Variant: v4.AutomationArc{Base: automation}},
			{Variant: v4.ModuleArc{Base: module}},
		}
		Expect(
			gorp.NewCreate[v4.Key, *v4.Arc]().Entries(new(lo.ToSlicePtr(arcs))).
				Exec(ctx, db),
		).
			To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "Arc",
			Migrations: []gorp.Migration{v5.Migration},
		})).To(Succeed())
		var out []v5.Arc
		Expect(
			gorp.BindValues(gorp.NewRetrieve[v5.Key, *v5.Arc](), &out).Exec(ctx, db),
		).
			To(Succeed())
		Expect(out).To(HaveLen(2))
		for _, a := range out {
			b := a.Base()
			Expect(b.Reads).To(BeEmpty())
			Expect(b.Writes).To(BeEmpty())
			src, ok := b.Source.Variant.(v5.TextSource)
			Expect(ok).To(BeTrue())
			raw := src.Text.Materialize().Raw
			switch b.Key {
			case automation.Key:
				Expect(a.Variant).To(BeAssignableToTypeOf(v5.AutomationArc{}))
				Expect(b.Name).To(Equal("automation"))
				Expect(b.Directory).To(Equal(&dir))
				Expect(raw).To(Equal("a -> b"))
			case module.Key:
				Expect(a.Variant).To(BeAssignableToTypeOf(v5.ModuleArc{}))
				Expect(b.Name).To(Equal("module"))
				Expect(raw).To(Equal("func f() {}"))
			default:
				Fail("unexpected Arc " + b.Key.String())
			}
		}
	})
})

var _ = Describe("NewNameMigration", func() {
	key := uuid.MustParse("1a2b3c4d-0000-4000-8000-000000000000")
	owner := resource.ID{Type: resource.TypeArc, Key: key.String()}
	var (
		db       *gorp.DB
		statuses *status.Service
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		statuses = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
	})
	// run stores a module named name, runs the migration, and returns the stored Arc.
	run := func(ctx SpecContext, name string) v5.Arc {
		GinkgoHelper()
		in := v5.Arc{Variant: v5.ModuleArc{Base: v5.Base{
			Key: key, Name: name, Source: v5.Source{Variant: v4.TextSource{}},
		}}}
		Expect(gorp.NewCreate[v5.Key, *v5.Arc]().Entry(&in).Exec(ctx, db)).
			To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "Arc",
			Migrations: []gorp.Migration{v5.NewNameMigration(statuses)},
		})).To(Succeed())
		var out v5.Arc
		Expect(gorp.BindValue(gorp.NewRetrieve[v5.Key, *v5.Arc]().
			Where(gorp.MatchKeys[v5.Key, *v5.Arc](key)),
			&out).Exec(ctx, db)).To(Succeed())
		return out
	}

	DescribeTable("Should correct the name of an Arc with no status", func(
		ctx SpecContext, name, expected string,
	) {
		out := run(ctx, name)
		Expect(out.Base().Name).To(Equal(expected))
		Expect(out.Variant).To(BeAssignableToTypeOf(v5.ModuleArc{}))
	},
		Entry("a clean name", "Pump  control", "Pump  control"),
		Entry("spaces at the ends", " Pump control ", "Pump control"),
		Entry("only spaces", "  ", "Arc 1a2b3c4d"),
	)

	It("Should give the corrected name to the status of a module", func(
		ctx SpecContext,
	) {
		// The owner table is not open, so the status skips reference checks.
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return statuses.NewMigrationWriter(tx).Set(ctx, &status.Status[any]{
				Key:     "stored",
				Owner:   &owner,
				Name:    " Pump ",
				Variant: status.VariantSuccess,
				Message: "Compiled",
				Time:    telem.Now(),
			})
		})).To(Succeed())
		Expect(run(ctx, " Pump ").Base().Name).To(Equal("Pump"))
		var got status.Status[any]
		Expect(statuses.NewRetrieve[any]().
			Where(status.MatchOwners[any](owner)).
			Entry(&got).
			Exec(ctx, db)).To(Succeed())
		Expect(got.Name).To(Equal("Pump"))
		Expect(got.Message).To(Equal("Compiled"))
	})
})
