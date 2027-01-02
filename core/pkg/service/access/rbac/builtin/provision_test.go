// Copyright 2027 Synnax Labs, Inc.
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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/builtin"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/handle"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/hookkv"
	"github.com/synnaxlabs/x/types"
)

var _ = Describe("Provision", func() {
	var (
		db        *gorp.DB
		store     *hookkv.DB
		policySvc *policy.Service
		roleSvc   *role.Service
	)
	BeforeEach(func(ctx SpecContext) {
		store = hookkv.New()
		db = DeferClose(gorp.Wrap(store))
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
		Entry("Owner scales", "Owner", resource.TypeScale, access.AllActions),
		Entry(
			"Engineer scales",
			"Engineer Edit Access",
			resource.TypeScale,
			access.AllActions,
		),
		Entry(
			"Operator scales",
			"Operator View Access",
			resource.TypeScale,
			[]access.Action{access.ActionRetrieve},
		),
		Entry(
			"Viewer scales",
			"Viewer",
			resource.TypeScale,
			[]access.Action{access.ActionRetrieve},
		),
		Entry("Owner text styles", "Owner", resource.TypeTextStyle, access.AllActions),
		Entry(
			"Engineer text styles",
			"Engineer Edit Access",
			resource.TypeTextStyle,
			access.AllActions,
		),
		Entry(
			"Operator text styles",
			"Operator View Access",
			resource.TypeTextStyle,
			[]access.Action{access.ActionRetrieve},
		),
		Entry(
			"Viewer text styles",
			"Viewer",
			resource.TypeTextStyle,
			[]access.Action{access.ActionRetrieve},
		),
		Entry("Owner commits", "Owner", resource.TypeCommit, access.AllActions),
		Entry(
			"Engineer commits",
			"Engineer Edit Access",
			resource.TypeCommit,
			access.AllActions,
		),
		Entry(
			"Viewer commits",
			"Viewer",
			resource.TypeCommit,
			[]access.Action{access.ActionRetrieve},
		),
		Entry("Owner Git remotes", "Owner", resource.TypeGitRemote, access.AllActions),
		Entry(
			"Engineer Git remotes",
			"Engineer Edit Access",
			resource.TypeGitRemote,
			access.AllActions,
		),
		Entry(
			"Viewer Git remotes",
			"Viewer",
			resource.TypeGitRemote,
			[]access.Action{access.ActionRetrieve},
		),
		Entry(
			"Owner retention rules",
			"Owner",
			resource.TypeRetentionRule,
			access.AllActions,
		),
		Entry(
			"Engineer retention rules",
			"Engineer Edit Access",
			resource.TypeRetentionRule,
			access.AllActions,
		),
		Entry(
			"Operator retention rules",
			"Operator View Access",
			resource.TypeRetentionRule,
			[]access.Action{access.ActionRetrieve},
		),
		Entry(
			"Viewer retention rules",
			"Viewer",
			resource.TypeRetentionRule,
			[]access.Action{access.ActionRetrieve},
		),
		Entry(
			"Owner replication rules",
			"Owner Link Access",
			resource.TypeReplicationRule,
			access.AllActions,
		),
		Entry(
			"Engineer replication rules",
			"Engineer Replication Access",
			resource.TypeReplicationRule,
			access.AllActions,
		),
		Entry(
			"Operator replication rules",
			"Operator Link View Access",
			resource.TypeReplicationRule,
			[]access.Action{access.ActionRetrieve},
		),
		Entry(
			"Viewer replication rules",
			"Viewer Link View Access",
			resource.TypeReplicationRule,
			[]access.Action{access.ActionRetrieve},
		),
		Entry(
			"Owner replication destinations",
			"Owner Link Access",
			resource.TypeReplicationDestination,
			access.AllActions,
		),
		Entry(
			"Engineer replication destinations",
			"Engineer Replication Access",
			resource.TypeReplicationDestination,
			access.AllActions,
		),
		Entry(
			"Operator replication destinations",
			"Operator Link View Access",
			resource.TypeReplicationDestination,
			[]access.Action{access.ActionRetrieve},
		),
		Entry(
			"Viewer replication destinations",
			"Viewer Link View Access",
			resource.TypeReplicationDestination,
			[]access.Action{access.ActionRetrieve},
		),
		Entry(
			"Owner replication policies",
			"Owner Link Access",
			resource.TypeReplicationPolicy,
			access.AllActions,
		),
		Entry(
			"Engineer replication policies",
			"Engineer Replication Access",
			resource.TypeReplicationPolicy,
			access.AllActions,
		),
		Entry(
			"Operator replication policies",
			"Operator Link View Access",
			resource.TypeReplicationPolicy,
			[]access.Action{access.ActionRetrieve},
		),
		Entry(
			"Viewer replication policies",
			"Viewer Link View Access",
			resource.TypeReplicationPolicy,
			[]access.Action{access.ActionRetrieve},
		),
		Entry(
			"Driver ICDs",
			"Driver ICD View Access",
			resource.TypeICD,
			[]access.Action{access.ActionRetrieve},
		),
		Entry(
			"Driver enumerations",
			"Driver Enumeration View Access",
			resource.TypeEnumeration,
			[]access.Action{access.ActionRetrieve},
		),
		Entry(
			"Driver scales",
			"Driver Scale View Access",
			resource.TypeScale,
			[]access.Action{access.ActionRetrieve},
		),
		Entry(
			"Driver secrets",
			"Driver Secret View Access",
			resource.TypeSecret,
			[]access.Action{access.ActionRetrieve},
		),
		Entry(
			"Driver calculations",
			"Driver Calculation View Access",
			resource.TypeCalculation,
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
			OwnerKey:    uuid.MustParse("541d8eee-3b70-4b3c-9189-5062523b2634"),
			EngineerKey: uuid.MustParse("4381e241-060d-4358-801e-3a3e27274e99"),
			OperatorKey: uuid.MustParse("59b561d4-0e9c-4d72-a03b-74a548ce8013"),
			DriverKey:   uuid.MustParse("09dc679b-8466-4e90-ad26-a3698e05cf97"),
			ViewerKey:   uuid.MustParse("9a658a70-f1d8-4316-be24-c8d3478d9bcc"),
		}))
		for _, b := range builtin.Roles() {
			b.Role.Handle = handle.From(b.Role.Name, "")
			Expect(retrieveRole(ctx, b.Role.Key)).To(Equal(b.Role))
			for _, p := range b.Policies {
				p.Handle = handle.From(p.Name, "")
				var stored policy.Policy
				Expect(policySvc.NewRetrieve().
					Where(policy.MatchKeys(p.Key)).
					Entry(&stored).
					Exec(ctx, db)).To(Succeed())
				Expect(stored).To(Equal(p))
			}
		}
	})

	DescribeTable(
		"Should give a role with backups its base and the right to make backups",
		func(name, base string) {
			roleOf := func(name string) builtin.Role {
				GinkgoHelper()
				return MustBeOK(lo.Find(builtin.Roles(), func(r builtin.Role) bool {
					return r.Role.Name == name
				}))
			}
			type right struct {
				Objects []resource.ID
				Actions []access.Action
			}
			rightsOf := func(r builtin.Role) []right {
				return lo.Map(r.Policies, func(p policy.Policy, _ int) right {
					return right{Objects: p.Objects, Actions: p.Actions}
				})
			}
			r := roleOf(name)
			Expect(rightsOf(r)).To(Equal(append(rightsOf(roleOf(base)), right{
				Objects: []resource.ID{{Type: resource.TypeBuiltin, Key: "backup"}},
				Actions: []access.Action{access.ActionCreate},
			})))
			Expect(r.Policies).To(HaveEach(HaveField("Role", r.Role.Key)))
		},
		Entry("that only views", "Viewer with backups", "Viewer"),
		Entry("that manages", "Managing Core with backups", "Engineer"),
	)

	It("Should give each policy a key of its own", func() {
		keys := lo.FlatMap(builtin.Roles(), func(r builtin.Role, _ int) []policy.Key {
			return lo.Map(r.Policies, func(p policy.Policy, _ int) policy.Key {
				return p.Key
			})
		})
		Expect(lo.Uniq(keys)).To(HaveLen(len(keys)))
	})

	It("Should not change an edited built-in role or policy", func(ctx SpecContext) {
		result := provision(ctx)
		var edit policy.Policy
		Expect(policySvc.NewRetrieve().
			Where(policy.MatchNames("Driver Edit Access")).
			Entry(&edit).
			Exec(ctx, db)).To(Succeed())
		driver := retrieveRole(ctx, result.DriverKey)
		driver.Description = "edited"
		Expect(
			gorp.WrapWriter[role.Key, *role.Role](db).Set(ctx, &driver),
		).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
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

	It("Should return no keys when the commit fails", func(ctx SpecContext) {
		failed := errors.New("commit failed")
		hooked := hookkv.WithHook(ctx, func(func() error) error { return failed })
		Expect(builtin.Provision(hooked, db, policySvc, roleSvc)).Error().
			To(MatchError(failed))
	})

	DescribeTable(
		"Should return no keys when the store fails",
		func(ctx SpecContext, op hookkv.Op, table string) {
			failed := errors.New("store failed")
			store.FailOp(op, []byte("gorp."+table), failed)
			Expect(builtin.Provision(ctx, db, policySvc, roleSvc)).Error().
				To(MatchError(failed))
		},
		Entry("a role read", hookkv.OpGet, types.Name[role.Role]()),
		Entry("a role write", hookkv.OpSet, types.Name[role.Role]()),
		Entry("a policy read", hookkv.OpGet, types.Name[policy.Policy]()),
		Entry("a policy write", hookkv.OpSet, types.Name[policy.Policy]()),
	)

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
