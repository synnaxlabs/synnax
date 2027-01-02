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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Project of a text style", func() {
	var (
		projects *project.Service
		svc      *text.Service
		tx       gorp.Tx
		w        text.Writer
		proj     project.Project
		banner   text.Style
	)
	BeforeEach(func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		projects = MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: db}))
		svc = MustOpen(text.OpenService(ctx, text.ServiceConfig{DB: db}))
		tx = DeferClose(db.OpenTx())
		proj = project.Project{Name: uuid.New().String()}
		Expect(projects.NewWriter(tx).Create(ctx, &proj)).To(Succeed())
		w = svc.NewWriter(tx)
		banner = text.Style{Name: "Banner", Size: 16, Weight: 600, Project: &proj.Key}
		Expect(createOne(ctx, w, &banner)).To(Succeed())
	})
	projectOf := func(ctx SpecContext, key text.Key) *project.Key {
		GinkgoHelper()
		var s text.Style
		Expect(svc.NewRetrieve().
			Where(text.MatchKeys(key)).
			Entry(&s).
			Exec(ctx, tx)).To(Succeed())
		return s.Project
	}
	setProject := func(p project.Key) text.Action {
		return text.NewSetAction(
			text.SetPayload{Path: []string{"project"}, Value: p},
		)
	}

	It("Should create a text style in a project", func(ctx SpecContext) {
		Expect(projectOf(ctx, banner.Key)).To(Equal(&proj.Key))
	})

	It("Should retrieve the text styles of a project", func(ctx SpecContext) {
		wide := text.Style{Name: "Caption", Size: 16, Weight: 600}
		Expect(createOne(ctx, w, &wide)).To(Succeed())
		var res []text.Style
		Expect(svc.NewRetrieve().
			Where(text.MatchProjects(proj.Key)).
			Entries(&res).
			Exec(ctx, tx)).To(Succeed())
		Expect(res).To(HaveExactElements(HaveField("Key", banner.Key)))
	})

	It("Should make a text style Core-wide and move it back", func(ctx SpecContext) {
		Expect(w.Apply(ctx, banner.Key, text.NewRemoveAction(
			text.RemovePayload{Key: "project"},
		))).To(Succeed())
		Expect(projectOf(ctx, banner.Key)).To(BeNil())
		Expect(w.Apply(ctx, banner.Key, setProject(proj.Key))).To(Succeed())
		Expect(projectOf(ctx, banner.Key)).To(Equal(&proj.Key))
	})

	It("Should refuse a project that does not exist", func(ctx SpecContext) {
		missing := uuid.New()
		Expect(w.Apply(ctx, banner.Key, setProject(missing))).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("%s does not exist", missing)),
		))
	})

	It("Should delete a text style with its project", func(ctx SpecContext) {
		Expect(projects.NewWriter(tx).Delete(ctx, proj.Key)).To(Succeed())
		Expect(svc.NewRetrieve().
			Where(text.MatchKeys(banner.Key)).
			Exists(ctx, tx)).To(BeFalse())
	})
})
