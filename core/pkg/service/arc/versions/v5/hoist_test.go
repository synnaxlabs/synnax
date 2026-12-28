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
	graph "github.com/synnaxlabs/arc/graph/versions/v1"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	v5 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v5"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

const (
	lateText = "import time\n\nsequence main() {\n    stage a {\n" +
		"        true => next\n    }\n    t0 := time.now()\n    stage b {\n" +
		"        x := 1\n    }\n}"
	hoistedText = "import time\n\nsequence main() {\n    t0 := time.now()\n" +
		"    stage a {\n        true => next\n    }\n    stage b {\n" +
		"        x := 1\n    }\n}"
	lateStageText    = "stage hold() {\n    1 -> out\n    limit := 5\n}"
	hoistedStageText = "stage hold() {\n    limit := 5\n    1 -> out\n}"
)

var _ = Describe("HoistArc", func() {
	DescribeTable("Should move a variable below another line to the top",
		func(late, hoisted string) {
			got := textOf(v5.HoistArc(textArc(text.Text{Raw: late})).Base())
			Expect(got.Raw).To(Equal(hoisted))
			Expect(got.Doc.Inserts).To(BeEmpty())
		},
		Entry("a call of a module function in a sequence", lateText, hoistedText),
		Entry("a value in a stage", lateStageText, hoistedStageText),
		Entry("a stage with a line on its opening brace",
			"stage hold() { 1 -> out\n    limit := 5\n}",
			"stage hold() {\n    limit := 5\n1 -> out\n}"),
		Entry("a stage with the variable on its closing brace",
			"stage hold() {\n    1 -> out\n    limit := 5 }",
			"stage hold() {\n    limit := 5\n    1 -> out\n    }"),
	)

	It("Should rewrite the document of a stored Arc", func() {
		stored := text.Text{Doc: text.Create(lateText)}
		got := textOf(v5.HoistArc(textArc(stored)).Base())
		Expect(got.Raw).To(BeEmpty())
		Expect(got.Materialize().Raw).To(Equal(hoistedText))
	})

	It("Should keep the document of a stored Arc that needs no change", func() {
		stored := text.Text{Doc: text.Create(hoistedText)}
		got := textOf(v5.HoistArc(textArc(stored)).Base())
		Expect(got.Doc).To(Equal(stored.Doc))
	})

	It("Should leave a text that does not parse", func() {
		const broken = "sequence main() {\n    stage a {\n    x := \n}"
		got := textOf(v5.HoistArc(textArc(text.Text{Raw: broken})).Base())
		Expect(got.Raw).To(Equal(broken))
	})

	It("Should leave an Arc that holds a graph", func() {
		a := v5.Arc{Variant: v5.AutomationArc{Base: v5.Base{
			Key:    uuid.New(),
			Name:   "graph",
			Source: v5.Source{Variant: v5.GraphSource{Graph: graph.Graph{}}},
		}}}
		Expect(v5.HoistArc(a)).To(Equal(a))
	})

	It("Should move a variable of a text that writes names with a dash", func() {
		a := textArc(text.Text{
			Raw: "stage vent-hold() {\n    1 -> vent-cmd\n    top-limit := 5\n}",
		})
		Expect(textOf(v5.HoistArc(a).Base()).Raw).To(Equal(
			"stage vent-hold() {\n    top-limit := 5\n    1 -> vent-cmd\n}",
		))
	})

	It("Should move a variable of a text that writes a channel with a dash", func() {
		a := textArc(text.Text{
			Raw: "stage hold() {\n    1 -> out\n    vent-cmd = 1\n    limit := 5\n}",
		})
		Expect(textOf(v5.HoistArc(a).Base()).Raw).To(Equal(
			"stage hold() {\n    limit := 5\n    1 -> out\n    vent-cmd = 1\n}",
		))
	})
})

var _ = Describe("HoistMigration", func() {
	It("Should move each late variable of a stored Arc to the top", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		table := MustSucceed(gorp.OpenTable(ctx, gorp.TableConfig[v5.Key, *v5.Arc]{
			DB: db,
		}))
		old := textArc(text.Text{Doc: text.Create(lateText)})
		current := textArc(text.Text{Doc: text.Create(hoistedText)})
		for _, a := range []v5.Arc{old, current} {
			Expect(table.NewCreate().Entry(&a).Exec(ctx, db)).To(Succeed())
		}
		Expect(table.Close()).To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "Arc",
			Migrations: []gorp.Migration{v5.HoistMigration},
		})).To(Succeed())
		stored := func(key v5.Key) string {
			GinkgoHelper()
			var a v5.Arc
			Expect(gorp.BindValue(gorp.NewRetrieve[v5.Key, *v5.Arc]().
				Where(gorp.MatchKeys[v5.Key, *v5.Arc](key)), &a).
				Exec(ctx, db)).To(Succeed())
			return textOf(a.Base()).Materialize().Raw
		}
		Expect(stored(old.Base().Key)).To(Equal(hoistedText))
		Expect(stored(current.Base().Key)).To(Equal(hoistedText))
	})
})
