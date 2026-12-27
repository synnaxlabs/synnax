// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package impact_test

import (
	"encoding/json/v2"
	"fmt"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apiimpact "github.com/synnaxlabs/synnax/pkg/api/impact"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	policyversions "github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy/versions"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	logversions "github.com/synnaxlabs/synnax/pkg/service/log/versions"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/defaults"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Units", func() {
	const (
		folder = "projects/stand"
		hash   = "1111111111111111111111111111111111111111"
	)
	var (
		layer  *service.Layer
		db     *gorp.DB
		svc    *apiimpact.Service
		binder *bind.Service
		proj   project.Project
	)
	BeforeEach(func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svclayer.Open(ctx, node))
		svc, binder = openRoutes(db, layer)
		proj = project.Project{Name: "Stand"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Project.NewWriter(tx).Create(ctx, &proj)
		})).To(Succeed())
	})
	createUser := func(ctx SpecContext) user.User {
		GinkgoHelper()
		return MustSucceed(rbactestutil.CreateUser(
			ctx, db, layer.RBAC, layer.User, user.User{Name: uuid.New().String()},
		))
	}
	grant := func(ctx SpecContext, u user.User, a access.Action, objects ...resource.ID) {
		GinkgoHelper()
		MustSucceed(rbactestutil.Grant(
			ctx,
			db,
			layer.RBAC,
			layer.User,
			u.Key,
			[]access.Action{a},
			objects...,
		))
	}
	// files holds the project with one log.
	files := func() apiimpact.UnitFiles {
		return apiimpact.UnitFiles{
			"files/" + folder + "/project.json": []byte(
				`{"type":"project","version":4,"name":"Stand"}`,
			),
			"files/" + folder + "/logs/pressures.json": fmt.Appendf(nil,
				`{"type":"log","version":%d,"name":"Pressures","channels":[]}`,
				logversions.Latest,
			),
		}
	}
	params := func() apiimpact.UnitPlanParams {
		return apiimpact.UnitPlanParams{
			Path: folder, Project: &proj.Key, Commit: hash,
		}
	}
	plan := func(
		ctx freighter.Context,
		body apiimpact.UnitFiles,
		p apiimpact.UnitPlanParams,
	) (impact.UnitPlan, error) {
		GinkgoHelper()
		body["params.json"] = MustSucceed(json.Marshal(p))
		return svc.UnitPlanHandler(binder)(ctx, body)
	}
	apply := func(
		ctx freighter.Context,
		body apiimpact.UnitFiles,
		p apiimpact.UnitApplyParams,
	) (impact.UnitPlan, error) {
		GinkgoHelper()
		body["params.json"] = MustSucceed(json.Marshal(p))
		return svc.UnitApplyHandler(binder)(ctx, body)
	}
	logs := func(ctx SpecContext) []log.Log {
		GinkgoHelper()
		var all []log.Log
		Expect(layer.Log.NewRetrieve().Entries(&all).Exec(ctx, db)).To(Succeed())
		return all
	}

	It("Should plan with only the right to read, and refuse the apply", func(
		ctx SpecContext,
	) {
		u := createUser(ctx)
		grant(ctx, u, access.ActionRetrieve, proj.ResourceID())
		p := MustSucceed(plan(AuthedCtx(ctx, u), files(), params()))
		Expect(p.Lines).To(HaveLen(1))
		Expect(p.Lines[0].Path).To(Equal("logs/pressures.json"))
		Expect(p.Lines[0].Change).To(Equal(impact.UnitChangeCreate))
		Expect(apply(AuthedCtx(ctx, u), files(), apiimpact.UnitApplyParams{
			UnitPlanParams: params(), Token: p.Token,
		})).Error().To(MatchError(access.ErrDenied))
		Expect(logs(ctx)).To(BeEmpty())
	})

	It("Should apply the files as the user who sent them", func(ctx SpecContext) {
		u := createUser(ctx)
		grant(ctx, u, access.ActionRetrieve, proj.ResourceID())
		grant(ctx, u, access.ActionUpdate, proj.ResourceID())
		grant(
			ctx,
			u,
			access.ActionCreate,
			resource.ID{Type: resource.TypeLog},
			resource.ID{Type: resource.TypeCommit},
		)
		MustSucceed(apply(AuthedCtx(ctx, u), files(), apiimpact.UnitApplyParams{
			UnitPlanParams: params(),
		}))
		Expect(logs(ctx)).To(ConsistOf(SatisfyAll(
			HaveField("Name", "Pressures"),
			HaveField("Project", HaveValue(Equal(proj.Key))),
		)))
		var last commit.Commit
		Expect(layer.Commit.NewRetrieve().
			Where(commit.MatchUnit(&proj.Key)).
			Entry(&last).
			Exec(ctx, db)).To(Succeed())
		Expect(last.Hash).To(Equal(hash))
		Expect(last.User).To(HaveValue(Equal(u.Key)))
	})

	DescribeTable("Should refuse a policy file until the user can", func(
		ctx SpecContext,
		held, missing access.Action,
	) {
		lead := role.Role{Name: "Shift lead"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.RBAC.Role.NewWriter(tx, false).Create(ctx, &lead)
		})).To(Succeed())
		objects := map[access.Action]resource.ID{
			access.ActionCreate: {Type: resource.TypePolicy},
			access.ActionUpdate: role.ResourceID(lead.Key),
		}
		u := createUser(ctx)
		grant(ctx, u, access.ActionRetrieve, lo.Map([]resource.Type{
			resource.TypeColor,
			resource.TypeEnumeration,
			resource.TypeGroup,
			resource.TypeLog,
			resource.TypePolicy,
			resource.TypeRole,
		}, func(t resource.Type, _ int) resource.ID {
			return resource.ID{Type: t}
		})...)
		grant(ctx, u, access.ActionCreate, resource.ID{Type: resource.TypeCommit})
		grant(ctx, u, held, objects[held])
		body := func() apiimpact.UnitFiles {
			return apiimpact.UnitFiles{"files/policies/read logs.json": fmt.Appendf(nil,
				`{"type":"policy","version":%d,"name":"Read logs","role":"Shift lead",`+
					`"objects":[{"type":"log","key":""}],"actions":["retrieve"]}`,
				policyversions.Latest,
			)}
		}
		req := apiimpact.UnitApplyParams{
			UnitPlanParams: apiimpact.UnitPlanParams{Commit: hash},
		}
		stored := func() []policy.Policy {
			GinkgoHelper()
			var all []policy.Policy
			Expect(layer.RBAC.Policy.NewRetrieve().
				Where(policy.MatchNames("Read logs")).
				Entries(&all).
				Exec(ctx, db)).To(Succeed())
			return all
		}
		Expect(apply(AuthedCtx(ctx, u), body(), req)).
			Error().To(MatchError(access.ErrDenied))
		Expect(stored()).To(BeEmpty())
		grant(ctx, u, missing, objects[missing])
		MustSucceed(apply(AuthedCtx(ctx, u), body(), req))
		Expect(stored()).To(HaveLen(1))
	},
		Entry("create policies", access.ActionUpdate, access.ActionCreate),
		Entry("update the role", access.ActionCreate, access.ActionUpdate),
	)

	It("Should refuse a plan of a project that the subject cannot read", func(
		ctx SpecContext,
	) {
		Expect(plan(AuthedCtx(ctx, createUser(ctx)), files(), params())).
			Error().To(MatchError(access.ErrDenied))
	})

	It("Should name no record that the subject cannot read", func(ctx SpecContext) {
		hidden := defaults.Fill(log.Log{Name: "Hidden", Project: &proj.Key})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Log.NewWriter(tx).Create(ctx, &hidden)
		})).To(Succeed())
		u := createUser(ctx)
		grant(ctx, u, access.ActionRetrieve, proj.ResourceID())
		Expect(plan(AuthedCtx(ctx, u), files(), params())).Error().To(SatisfyAll(
			MatchError(access.ErrDenied),
			Not(MatchError(ContainSubstring(hidden.Key.String()))),
		))
	})

	It("Should find the project of a folder among those that the subject reads", func(
		ctx SpecContext,
	) {
		find := bind.Read(binder, svc.FindUnit)
		u := createUser(ctx)
		req := apiimpact.UnitFindRequest{
			Path: folder, Projects: map[string]string{folder: "Stand"},
		}
		Expect(MustSucceed(find(AuthedCtx(ctx, u), req)).Project).To(BeNil())
		grant(ctx, u, access.ActionRetrieve, proj.ResourceID())
		Expect(MustSucceed(find(AuthedCtx(ctx, u), req))).To(Equal(
			apiimpact.UnitFindResponse{Project: &proj.Key},
		))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Commit.NewWriter(tx).Set(ctx, &commit.Commit{
				Project: &proj.Key, Hash: hash, Path: folder,
			})
		})).To(Succeed())
		res := MustSucceed(find(AuthedCtx(ctx, u), req))
		Expect(res.Commit).To(HaveValue(Equal(hash)))
		Expect(res.CommitPath).To(HaveValue(Equal(folder)))
	})

	It("Should refuse a body with no params", func(ctx SpecContext) {
		Expect(svc.UnitPlanHandler(binder)(AuthedCtx(ctx, createUser(ctx)), files())).
			Error().To(MatchError(ContainSubstring("params")))
	})

	DescribeTable("Should refuse a body with a file outside its two folders", func(
		ctx SpecContext,
		name string,
	) {
		body := files()
		body[name] = []byte("{}")
		u := createUser(ctx)
		Expect(plan(AuthedCtx(ctx, u), body, params())).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation), MatchError(ContainSubstring(name)),
		))
	},
		Entry("at the root", "project.json"),
		Entry("in another folder", "other/project.json"),
		Entry("in base with no base commit", "base/projects/stand/project.json"),
	)
})
