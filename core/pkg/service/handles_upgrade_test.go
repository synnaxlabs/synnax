// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/handle"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Handles of an older release", func() {
	const (
		namesStep   = "v63_number_duplicate_names"
		handlesStep = "v63_fill_handles"
	)
	var n testutil.Node
	// start starts the services, calls f, and stops them.
	start := func(ctx context.Context, f func(*service.Layer)) {
		GinkgoHelper()
		l := MustSucceed(layer.Open(ctx, n))
		defer func() { Expect(l.Close(ctx)).To(Succeed()) }()
		f(l)
	}
	BeforeEach(func(ctx SpecContext) {
		n = testutil.NewNode(ctx)
		start(ctx, func(*service.Layer) {})
		forgetApplied(ctx, n.DB, "Composition", namesStep)
		forgetApplied(ctx, n.DB, "Composition", handlesStep)
	})

	It("Should fill the handles after it numbers the names, once", func(
		ctx SpecContext,
	) {
		Expect(gorp.WrapWriter[project.Key, *project.Project](n.DB).Set(
			ctx,
			&project.Project{Key: uuid.New(), Name: "Fridge"},
			&project.Project{Key: uuid.New(), Name: "Fridge"},
		)).To(Succeed())
		filled := func(l *service.Layer) {
			GinkgoHelper()
			var stored []project.Project
			Expect(l.Project.NewRetrieve().Entries(&stored).Exec(ctx, n.DB)).
				To(Succeed())
			Expect(stored).To(ConsistOf(
				SatisfyAll(
					HaveField("Name", "Fridge"),
					HaveField("Handle", handle.Handle("fridge")),
				),
				SatisfyAll(
					HaveField("Name", "Fridge (1)"),
					HaveField("Handle", handle.Handle("fridge_1")),
				),
			))
		}
		start(ctx, filled)
		start(ctx, filled)
	})

	It("Should give a built-in role its handle before a role of a user", func(
		ctx SpecContext,
	) {
		// The first key in key order, so that only the built-in rule can put it last.
		mine := role.Role{
			Key:  uuid.MustParse("00000000-0000-4000-8000-000000000001"),
			Name: "owner",
		}
		roles := gorp.WrapWriter[role.Key, *role.Role](n.DB)
		var stored []role.Role
		start(ctx, func(l *service.Layer) {
			Expect(l.RBAC.Role.NewRetrieve().Entries(&stored).Exec(ctx, n.DB)).
				To(Succeed())
		})
		forgetApplied(ctx, n.DB, "Composition", handlesStep)
		for _, r := range stored {
			r.Handle = ""
			Expect(roles.Set(ctx, &r)).To(Succeed())
		}
		Expect(roles.Set(ctx, &mine)).To(Succeed())
		start(ctx, func(l *service.Layer) {
			var after []role.Role
			Expect(l.RBAC.Role.NewRetrieve().Entries(&after).Exec(ctx, n.DB)).
				To(Succeed())
			Expect(after).To(HaveLen(len(stored) + 1))
			Expect(after).To(ContainElements(
				SatisfyAll(
					HaveField("Internal", true),
					HaveField("Handle", handle.Handle("owner")),
				),
				SatisfyAll(
					HaveField("Key", mine.Key),
					HaveField("Handle", handle.Handle("owner_2")),
				),
			))
		})
	})
})
