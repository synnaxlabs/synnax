// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package scale_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Project of a scale", func() {
	var (
		projects *project.Service
		svc      *scale.Service
		tx       gorp.Tx
		w        scale.Writer
		proj     project.Project
		pt104    scale.Scale
	)
	BeforeEach(func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		projects = MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: db}))
		svc = MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db}))
		tx = DeferClose(db.OpenTx())
		proj = project.Project{Name: uuid.New().String()}
		Expect(projects.NewWriter(tx).Create(ctx, &proj)).To(Succeed())
		w = svc.NewWriter(tx)
		pt104 = scale.Scale{Name: "PT-104", Curve: line, Project: &proj.Key}
		Expect(createOne(ctx, w, &pt104)).To(Succeed())
	})
	projectOf := func(ctx SpecContext, key scale.Key) *project.Key {
		GinkgoHelper()
		var s scale.Scale
		Expect(svc.NewRetrieve().
			Where(scale.MatchKeys(key)).
			Entry(&s).
			Exec(ctx, tx)).To(Succeed())
		return s.Project
	}
	setProject := func(p project.Key) scale.Action {
		return scale.NewSetAction(
			scale.SetPayload{Path: []string{"project"}, Value: p},
		)
	}

	It("Should create a scale in a project", func(ctx SpecContext) {
		Expect(projectOf(ctx, pt104.Key)).To(Equal(&proj.Key))
	})

	It("Should retrieve the scales of a project", func(ctx SpecContext) {
		wide := scale.Scale{Name: "TC-12", Curve: line}
		Expect(createOne(ctx, w, &wide)).To(Succeed())
		var res []scale.Scale
		Expect(svc.NewRetrieve().
			Where(scale.MatchProjects(proj.Key)).
			Entries(&res).
			Exec(ctx, tx)).To(Succeed())
		Expect(res).To(HaveExactElements(HaveField("Key", pt104.Key)))
	})

	It("Should make a scale Core-wide and move it back", func(ctx SpecContext) {
		Expect(w.Apply(ctx, pt104.Key, scale.NewRemoveAction(
			scale.RemovePayload{Key: "project"},
		))).To(Succeed())
		Expect(projectOf(ctx, pt104.Key)).To(BeNil())
		Expect(w.Apply(ctx, pt104.Key, setProject(proj.Key))).To(Succeed())
		Expect(projectOf(ctx, pt104.Key)).To(Equal(&proj.Key))
	})

	It("Should refuse a project that does not exist", func(ctx SpecContext) {
		missing := uuid.New()
		Expect(w.Apply(ctx, pt104.Key, setProject(missing))).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("%s does not exist", missing)),
		))
	})

	It("Should delete a scale with its project", func(ctx SpecContext) {
		Expect(projects.NewWriter(tx).Delete(ctx, proj.Key)).To(Succeed())
		Expect(svc.NewRetrieve().
			Where(scale.MatchKeys(pt104.Key)).
			Exists(ctx, tx)).To(BeFalse())
	})
})
