// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package enumeration_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Project of an enumeration", func() {
	var (
		projects *project.Service
		svc      *enumeration.Service
		tx       gorp.Tx
		w        enumeration.Writer
		proj     project.Project
		relief   enumeration.Enumeration
	)
	BeforeEach(func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		projects = MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: db}))
		svc = MustOpen(enumeration.OpenService(ctx, enumeration.ServiceConfig{DB: db}))
		tx = DeferClose(db.OpenTx())
		proj = project.Project{Name: uuid.New().String()}
		Expect(projects.NewWriter(tx).Create(ctx, &proj)).To(Succeed())
		w = svc.NewWriter(tx)
		relief = enumeration.Enumeration{Name: "Relief valve", Project: &proj.Key}
		Expect(createOne(ctx, w, &relief)).To(Succeed())
	})
	projectOf := func(ctx SpecContext, key enumeration.Key) *project.Key {
		GinkgoHelper()
		var e enumeration.Enumeration
		Expect(svc.NewRetrieve().
			Where(enumeration.MatchKeys(key)).
			Entry(&e).
			Exec(ctx, tx)).To(Succeed())
		return e.Project
	}
	setProject := func(p project.Key) enumeration.Action {
		return enumeration.NewSetAction(
			enumeration.SetPayload{Path: []string{"project"}, Value: p},
		)
	}

	It("Should create an enumeration in a project", func(ctx SpecContext) {
		Expect(projectOf(ctx, relief.Key)).To(Equal(&proj.Key))
	})

	It("Should retrieve the enumerations of a project", func(ctx SpecContext) {
		wide := enumeration.Enumeration{Name: "Breaker"}
		Expect(createOne(ctx, w, &wide)).To(Succeed())
		var res []enumeration.Enumeration
		Expect(svc.NewRetrieve().
			Where(enumeration.MatchProjects(proj.Key)).
			Entries(&res).
			Exec(ctx, tx)).To(Succeed())
		Expect(res).To(HaveExactElements(HaveField("Key", relief.Key)))
	})

	It("Should make an enumeration Core-wide and move it back", func(ctx SpecContext) {
		Expect(w.Apply(ctx, relief.Key, enumeration.NewRemoveAction(
			enumeration.RemovePayload{Key: "project"},
		))).To(Succeed())
		Expect(projectOf(ctx, relief.Key)).To(BeNil())
		Expect(w.Apply(ctx, relief.Key, setProject(proj.Key))).To(Succeed())
		Expect(projectOf(ctx, relief.Key)).To(Equal(&proj.Key))
	})

	It("Should refuse a project that does not exist", func(ctx SpecContext) {
		missing := uuid.New()
		Expect(w.Apply(ctx, relief.Key, setProject(missing))).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("%s does not exist", missing)),
		))
	})

	It("Should refuse to move a built-in into a project", func(ctx SpecContext) {
		Expect(w.Apply(ctx, enumeration.LineContentsKey, setProject(proj.Key))).
			To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"cannot move built-in enumeration Line contents into a project",
				)),
			))
		Expect(projectOf(ctx, enumeration.LineContentsKey)).To(BeNil())
	})

	It("Should delete an enumeration with its project", func(ctx SpecContext) {
		Expect(projects.NewWriter(tx).Delete(ctx, proj.Key)).To(Succeed())
		Expect(svc.NewRetrieve().
			Where(enumeration.MatchKeys(relief.Key)).
			Exists(ctx, tx)).To(BeFalse())
		Expect(svc.NewRetrieve().
			Where(enumeration.MatchKeys(enumeration.LineContentsKey)).
			Exists(ctx, tx)).To(BeTrue())
	})
})
