// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package icd_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Project of an ICD", func() {
	var (
		projects *project.Service
		projSvc  *icd.Service
		projTx   gorp.Tx
		w        icd.Writer
		proj     project.Project
		bus      icd.ICD
	)
	BeforeEach(func(ctx SpecContext) {
		projDB := openDB()
		projects = MustOpen(
			project.OpenService(ctx, project.ServiceConfig{DB: projDB}),
		)
		projSvc, _ = openService(ctx, projDB, imex.NewService())
		projTx = DeferClose(projDB.OpenTx())
		proj = project.Project{Name: uuid.New().String()}
		Expect(projects.NewWriter(projTx).Create(ctx, &proj)).To(Succeed())
		w = projSvc.NewWriter(projTx)
		bus = icd.ICD{Name: "Bus", Project: &proj.Key}
		Expect(w.Create(ctx, &bus)).To(Succeed())
	})
	projectOf := func(ctx SpecContext) *project.Key {
		GinkgoHelper()
		return retrieveICD(ctx, projSvc, projTx, bus.Key).Project
	}
	setProject := func(p project.Key) icd.Action {
		return icd.NewSetAction(icd.SetPayload{Path: []string{"project"}, Value: p})
	}

	It("Should create an ICD in a project", func(ctx SpecContext) {
		Expect(projectOf(ctx)).To(Equal(&proj.Key))
	})

	It("Should retrieve the ICDs of a project", func(ctx SpecContext) {
		Expect(w.Create(ctx, &icd.ICD{Name: "Core-wide"})).To(Succeed())
		var res []icd.ICD
		Expect(projSvc.NewRetrieve().
			Where(icd.MatchProjects(proj.Key)).
			Entries(&res).
			Exec(ctx, projTx)).To(Succeed())
		Expect(res).To(HaveExactElements(HaveField("Key", bus.Key)))
	})

	It("Should make an ICD Core-wide and move it back", func(ctx SpecContext) {
		Expect(w.Apply(
			ctx,
			bus.Key,
			icd.NewRemoveAction(icd.RemovePayload{Key: "project"}),
		)).To(Succeed())
		Expect(projectOf(ctx)).To(BeNil())
		Expect(w.Apply(ctx, bus.Key, setProject(proj.Key))).To(Succeed())
		Expect(projectOf(ctx)).To(Equal(&proj.Key))
	})

	It("Should keep the project of an ICD that a file replaces", func(ctx SpecContext) {
		env := LoadEnvelope("testdata/released/v0.62.0/can.json")
		id := icd.ResourceID(bus.Key)
		Expect(MustSucceed(projSvc.Decode(ctx, env))(
			ctx, projTx, imex.ImportOptions{Record: &id},
		)).To(Equal(id))
		Expect(projectOf(ctx)).To(Equal(&proj.Key))
	})

	It("Should refuse a project that does not exist", func(ctx SpecContext) {
		missing := uuid.New()
		Expect(w.Apply(ctx, bus.Key, setProject(missing))).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("%s does not exist", missing)),
		))
	})

	It("Should delete an ICD with its project", func(ctx SpecContext) {
		Expect(projects.NewWriter(projTx).Delete(ctx, proj.Key)).To(Succeed())
		Expect(projSvc.NewRetrieve().
			Where(icd.MatchKeys(bus.Key)).
			Exists(ctx, projTx)).To(BeFalse())
	})
})
