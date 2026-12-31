// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package copy_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apicopy "github.com/synnaxlabs/synnax/pkg/api/link/copy"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	linkcopy "github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	var (
		tasks = resource.ID{Type: resource.TypeTask}
		u     user.User
		req   apicopy.PlanRequest
	)
	BeforeEach(func(ctx SpecContext) {
		u = CreateUser(ctx, db, svc)
		req = apicopy.PlanRequest{Config: linkcopy.Config{
			Link: uuid.New(),
			Sources: []linkcopy.Source{
				{Every: 1, Aggregation: telem.AggregationDecimate},
			},
		}}
	})

	It("Should refuse a config with no database, factory, or access service", func() {
		Expect(apicopy.NewService()).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("db")),
			MatchError(ContainSubstring("copy")),
			MatchError(ContainSubstring("rbac")),
		))
	})

	It("Should plan for a caller that may create tasks and see the link", func(
		ctx SpecContext,
	) {
		Grant(ctx, db, svc, u, []access.Action{access.ActionCreate}, tasks)
		Grant(ctx, db, svc, u, []access.Action{access.ActionRetrieve},
			link.ResourceID(req.Config.Link))
		// The link does not exist, which only the plan itself finds out.
		Expect(apiSvc.Plan(AuthedCtx(ctx, u), req)).Error().
			To(MatchError(query.ErrNotFound))
	})

	It("Should deny a caller that may not create tasks", func(ctx SpecContext) {
		Grant(ctx, db, svc, u, []access.Action{access.ActionRetrieve},
			tasks, link.ResourceID(req.Config.Link))
		Expect(apiSvc.Plan(AuthedCtx(ctx, u), req)).Error().
			To(Denied(u, access.ActionCreate, tasks))
	})

	It("Should deny a caller that may not see the link", func(ctx SpecContext) {
		Grant(ctx, db, svc, u, []access.Action{access.ActionCreate}, tasks)
		Expect(apiSvc.Plan(AuthedCtx(ctx, u), req)).Error().
			To(Denied(u, access.ActionRetrieve, link.ResourceID(req.Config.Link)))
	})
})
