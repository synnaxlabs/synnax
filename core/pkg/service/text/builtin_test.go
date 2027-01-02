// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text_test

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Built-in text styles", func() {
	var db *gorp.DB
	BeforeEach(func() {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
	})
	open := func(ctx SpecContext) *text.Service {
		GinkgoHelper()
		return MustOpen(text.OpenService(ctx, text.ServiceConfig{DB: db}))
	}
	stored := func(ctx SpecContext, svc *text.Service) []text.Style {
		GinkgoHelper()
		var res []text.Style
		Expect(svc.NewRetrieve().Entries(&res).Exec(ctx, db)).To(Succeed())
		return res
	}
	byName := func(styles []text.Style, name string) text.Style {
		GinkgoHelper()
		return MustBeOK(
			lo.Find(styles, func(s text.Style) bool { return s.Name == name }),
		)
	}
	set := func(ctx SpecContext, svc *text.Service, key text.Key, field string, v any) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Apply(ctx, key, text.NewSetAction(
				text.SetPayload{Path: []string{field}, Value: v},
			))
		})).To(Succeed())
	}

	It("Should list the values that a new Core stores", func(ctx SpecContext) {
		all := stored(ctx, open(ctx))
		for i := range all {
			Expect(all[i].Handle).To(Equal(strings.ToLower(all[i].Name)))
			all[i].Handle = ""
		}
		Expect(text.Builtins()).To(ConsistOf(all))
	})

	It("Should give the resource ID of each one", func() {
		Expect(text.BuiltinIDs()).To(HaveExactElements(
			lo.Map(text.Builtins(), func(s text.Style, _ int) resource.ID {
				return s.ResourceID()
			}),
		))
	})

	It("Should not let a change to one list reach the next", func() {
		first := text.Builtins()
		first[0].Name = "Changed"
		Expect(text.Builtins()[0].Name).To(Equal("Title"))
	})

	DescribeTable(
		"Should ship each text style for every project, with no color",
		func(ctx SpecContext, name string, size, weight int) {
			Expect(byName(stored(ctx, open(ctx)), name)).To(SatisfyAll(
				HaveField("Size", BeEquivalentTo(size)),
				HaveField("Weight", BeEquivalentTo(weight)),
				HaveField("Color", BeNil()),
				HaveField("Project", BeNil()),
			))
		},
		Entry("Title", "Title", 27, 600),
		Entry("Heading", "Heading", 16, 600),
		Entry("Label", "Label", 14, 400),
		Entry("Readout", "Readout", 16, 500),
		Entry("Note", "Note", 12, 400),
	)

	It("Should keep an edited built-in when the Core opens again", func(
		ctx SpecContext,
	) {
		svc := open(ctx)
		set(ctx, svc, byName(stored(ctx, svc), "Title").Key, "size", 40)
		Expect(svc.Close()).To(Succeed())
		all := stored(ctx, open(ctx))
		Expect(all).To(HaveLen(5))
		Expect(byName(all, "Title").Size).To(BeEquivalentTo(40))
	})

	It("Should create only the missing built-ins", func(ctx SpecContext) {
		svc := open(ctx)
		all := stored(ctx, svc)
		title, note := byName(all, "Title"), byName(all, "Note")
		set(ctx, svc, title.Key, "name", "Banner")
		// A release that adds a built-in finds it missing, as here.
		Expect(gorp.NewDelete[text.Key, *text.Style]().
			Where(gorp.MatchKeys[text.Key, *text.Style](note.Key)).
			Exec(ctx, db)).To(Succeed())
		Expect(svc.Close()).To(Succeed())
		all = stored(ctx, open(ctx))
		Expect(all).To(HaveLen(5))
		Expect(byName(all, "Note")).To(Equal(note))
		Expect(byName(all, "Banner").Key).To(Equal(title.Key))
	})

	It("Should number a missing built-in whose name is taken", func(ctx SpecContext) {
		svc := open(ctx)
		note := byName(stored(ctx, svc), "Note")
		Expect(gorp.NewDelete[text.Key, *text.Style]().
			Where(gorp.MatchKeys[text.Key, *text.Style](note.Key)).
			Exec(ctx, db)).To(Succeed())
		mine := text.Style{Name: "Note", Size: 9, Weight: 300}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return createOne(ctx, svc.NewWriter(tx), &mine)
		})).To(Succeed())
		Expect(svc.Close()).To(Succeed())
		all := stored(ctx, open(ctx))
		Expect(byName(all, "Note")).To(Equal(mine))
		Expect(byName(all, "Note (1)").Key).To(Equal(note.Key))
	})

	It("Should refuse to delete a built-in", func(ctx SpecContext) {
		svc := open(ctx)
		title := byName(stored(ctx, svc), "Title")
		tx := DeferClose(db.OpenTx())
		w := svc.NewWriter(tx)
		mine := text.Style{Name: "Banner", Size: 33, Weight: 600}
		Expect(createOne(ctx, w, &mine)).To(Succeed())
		Expect(w.Delete(ctx, mine.Key, title.Key)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("cannot delete built-in text style Title")),
		))
		Expect(svc.NewRetrieve().
			Where(text.MatchKeys(mine.Key)).
			Exists(ctx, tx)).To(BeTrue())
	})

	It("Should refuse to move a built-in into a project", func(ctx SpecContext) {
		projects := MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: db}))
		svc := open(ctx)
		title := byName(stored(ctx, svc), "Title")
		tx := DeferClose(db.OpenTx())
		proj := project.Project{Name: "Stand 3"}
		Expect(projects.NewWriter(tx).Create(ctx, &proj)).To(Succeed())
		Expect(svc.NewWriter(tx).Apply(ctx, title.Key, text.NewSetAction(
			text.SetPayload{Path: []string{"project"}, Value: proj.Key},
		))).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"cannot move built-in text style Title into a project",
			)),
		))
	})
})
