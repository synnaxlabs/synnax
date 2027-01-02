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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	v5 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v5"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

const (
	sharedText = "stage hold() { 1 -> a, f()\n    - 1 -> b }"
	linesText  = "stage hold() {\n    1 -> a\n    (f() -\n    1) -> b\n}"
)

var _ = Describe("LineArc", func() {
	It("Should rewrite the document of a stored Arc", func() {
		stored := text.Text{Doc: text.Create(sharedText)}
		got := textOf(v5.LineArc(textArc(stored)).Base())
		Expect(got.Raw).To(BeEmpty())
		Expect(got.Materialize().Raw).To(Equal(linesText))
	})

	It("Should keep the document of a stored Arc that needs no change", func() {
		stored := text.Text{Doc: text.Create(linesText)}
		got := textOf(v5.LineArc(textArc(stored)).Base())
		Expect(got.Doc).To(Equal(stored.Doc))
	})

	It("Should keep a name with a dash whole", func() {
		a := textArc(text.Text{Raw: "fill-tank := stage { 1 -> a, 0 -> b }"})
		Expect(textOf(v5.LineArc(a).Base()).Raw).
			To(Equal("fill-tank := stage {\n    1 -> a\n    0 -> b\n}"))
	})

	It("Should leave a text that does not parse", func() {
		const broken = "stage hold() { 1 -> , }"
		Expect(textOf(v5.LineArc(textArc(text.Text{Raw: broken})).Base()).Raw).
			To(Equal(broken))
	})

	It("Should rewrite each function body of a graph and keep the given Arc", func() {
		old := graphArc("{ x := 1 return x }")
		Expect(bodyOf(v5.LineArc(old))).To(Equal("{\n    x := 1\n    return x\n}"))
		Expect(bodyOf(old)).To(Equal("{ x := 1 return x }"))
	})
})

var _ = Describe("LineMigration", func() {
	It("Should rewrite the lines of each stored Arc", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		table := MustSucceed(gorp.OpenTable(ctx, gorp.TableConfig[v5.Key, *v5.Arc]{
			DB: db,
		}))
		old := textArc(text.Text{Doc: text.Create(sharedText)})
		Expect(table.NewCreate().Entry(&old).Exec(ctx, db)).To(Succeed())
		Expect(table.Close()).To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "Arc",
			Migrations: []gorp.Migration{v5.LineMigration},
		})).To(Succeed())
		var a v5.Arc
		Expect(gorp.BindValue(
			gorp.NewRetrieve[v5.Key, *v5.Arc]().
				Where(gorp.MatchKeys[v5.Key, *v5.Arc](old.Base().Key)),
			&a,
		).Exec(ctx, db)).To(Succeed())
		Expect(textOf(a.Base()).Materialize().Raw).To(Equal(linesText))
	})
})
