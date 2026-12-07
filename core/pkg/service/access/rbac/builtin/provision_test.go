// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package builtin_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/builtin"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Provision", func() {
	var (
		db        *gorp.DB
		policySvc *policy.Service
		roleSvc   *role.Service
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		roleSvc = MustOpen(role.OpenService(ctx, role.ServiceConfig{
			DB: db,
		}))
		policySvc = MustOpen(policy.OpenService(ctx, policy.ServiceConfig{
			DB:   db,
			Role: roleSvc,
		}))
	})
	provision := func(ctx context.Context) builtin.ProvisionResult {
		GinkgoHelper()
		return MustSucceed(builtin.Provision(ctx, db, policySvc, roleSvc))
	}
	retrieveRole := func(ctx context.Context, key role.Key) role.Role {
		GinkgoHelper()
		var r role.Role
		Expect(roleSvc.NewRetrieve().
			Where(role.MatchKeys(key)).
			Entry(&r).
			Exec(ctx, db)).To(Succeed())
		return r
	}

	It("Should provision the Driver role", func(ctx SpecContext) {
		r := retrieveRole(ctx, provision(ctx).DriverKey)
		Expect(r.Name).To(Equal("Driver"))
		Expect(r.Internal).To(BeTrue())
	})

	DescribeTable(
		"Should grant each built-in policy its objects and actions",
		func(
			ctx SpecContext,
			name string,
			typ resource.Type,
			actions []access.Action,
		) {
			provision(ctx)
			var p policy.Policy
			Expect(policySvc.NewRetrieve().
				Where(policy.MatchNames(name)).
				Entry(&p).
				Exec(ctx, db)).To(Succeed())
			Expect(p.Objects).To(ContainElement(resource.ID{Type: typ}))
			Expect(p.Actions).To(Equal(actions))
		},
		Entry("Owner secrets", "Owner", resource.TypeSecret, access.AllActions),
		Entry(
			"Engineer certificates",
			"Engineer Edit Access",
			resource.TypeCertificate,
			access.AllActions,
		),
		Entry(
			"Operator secrets",
			"Operator View Access",
			resource.TypeSecret,
			[]access.Action{access.ActionRetrieve},
		),
		Entry(
			"Viewer certificates",
			"Viewer",
			resource.TypeCertificate,
			[]access.Action{access.ActionRetrieve},
		),
		Entry("Owner named colors", "Owner", resource.TypeColor, access.AllActions),
		Entry(
			"Engineer named colors",
			"Engineer Edit Access",
			resource.TypeColor,
			access.AllActions,
		),
		Entry(
			"Operator named colors",
			"Operator View Access",
			resource.TypeColor,
			[]access.Action{access.ActionRetrieve},
		),
		Entry(
			"Viewer named colors",
			"Viewer",
			resource.TypeColor,
			[]access.Action{access.ActionRetrieve},
		),
		Entry(
			"Owner enumerations",
			"Owner",
			resource.TypeEnumeration,
			access.AllActions,
		),
		Entry(
			"Engineer enumerations",
			"Engineer Edit Access",
			resource.TypeEnumeration,
			access.AllActions,
		),
		Entry(
			"Operator enumerations",
			"Operator View Access",
			resource.TypeEnumeration,
			[]access.Action{access.ActionRetrieve},
		),
		Entry(
			"Viewer enumerations",
			"Viewer",
			resource.TypeEnumeration,
			[]access.Action{access.ActionRetrieve},
		),
		Entry(
			"Driver ICDs",
			"Driver ICD View Access",
			resource.TypeICD,
			[]access.Action{access.ActionRetrieve},
		),
		Entry(
			"Driver secrets",
			"Driver Secret View Access",
			resource.TypeSecret,
			[]access.Action{access.ActionRetrieve},
		),
		Entry(
			"Driver certificates",
			"Driver Certificate Access",
			resource.TypeCertificate,
			[]access.Action{access.ActionCreate, access.ActionRetrieve},
		),
	)

	It("Should keep the same keys when it runs again", func(ctx SpecContext) {
		Expect(provision(ctx)).To(Equal(provision(ctx)))
	})

	It("Should give each built-in role its fixed key", func(ctx SpecContext) {
		Expect(provision(ctx)).To(Equal(builtin.ProvisionResult{
			OwnerKey:    builtin.OwnerKey,
			EngineerKey: builtin.EngineerKey,
			OperatorKey: builtin.OperatorKey,
			DriverKey:   builtin.DriverKey,
			ViewerKey:   builtin.ViewerKey,
		}))
		for _, b := range builtin.Roles() {
			Expect(retrieveRole(ctx, b.Role.Key)).To(Equal(b.Role))
			for _, p := range b.Policies {
				var stored policy.Policy
				Expect(policySvc.NewRetrieve().
					Where(policy.MatchKeys(p.Key)).
					Entry(&stored).
					Exec(ctx, db)).To(Succeed())
				Expect(stored).To(Equal(p))
			}
		}
	})

	It("Should not change an edited built-in role or policy", func(ctx SpecContext) {
		result := provision(ctx)
		var edit policy.Policy
		Expect(policySvc.NewRetrieve().
			Where(policy.MatchNames("Driver Edit Access")).
			Entry(&edit).
			Exec(ctx, db)).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := roleSvc.NewWriter(tx, true).Apply(
				ctx,
				result.DriverKey,
				role.NewSetAction(role.SetPayload{
					Path:  []string{"description"},
					Value: "edited",
				}),
			); err != nil {
				return err
			}
			return policySvc.NewWriter(tx, true).Apply(
				ctx,
				edit.Key,
				policy.NewSetAction(policy.SetPayload{
					Path:  []string{"actions"},
					Value: []access.Action{access.ActionRetrieve},
				}),
			)
		})).To(Succeed())
		provision(ctx)
		Expect(retrieveRole(ctx, result.DriverKey).Description).To(Equal("edited"))
		var stored policy.Policy
		Expect(policySvc.NewRetrieve().
			Where(policy.MatchKeys(edit.Key)).
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		Expect(stored.Actions).To(Equal([]access.Action{access.ActionRetrieve}))
	})

	It("Should create a missing built-in policy", func(ctx SpecContext) {
		provision(ctx)
		var edit policy.Policy
		Expect(policySvc.NewRetrieve().
			Where(policy.MatchNames("Driver Edit Access")).
			Entry(&edit).
			Exec(ctx, db)).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return policySvc.NewWriter(tx, true).Delete(ctx, edit.Key)
		})).To(Succeed())
		provision(ctx)
		var stored policy.Policy
		Expect(policySvc.NewRetrieve().
			Where(policy.MatchKeys(edit.Key)).
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		Expect(stored).To(Equal(edit))
	})

	It("Should leave a custom role named Driver alone", func(ctx SpecContext) {
		custom := role.Role{Name: "Driver", Description: "custom"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return roleSvc.NewWriter(tx, false).Create(ctx, &custom)
		})).To(Succeed())
		result := provision(ctx)
		Expect(result.DriverKey).ToNot(Equal(custom.Key))
		Expect(retrieveRole(ctx, custom.Key).Description).To(Equal("custom"))
	})
})
