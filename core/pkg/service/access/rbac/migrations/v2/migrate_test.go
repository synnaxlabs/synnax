// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v2_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/builtin"
	v2 "github.com/synnaxlabs/synnax/pkg/service/access/rbac/migrations/v2"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/hookkv"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Built-in key migration", func() {
	var (
		db       *gorp.DB
		kv       *hookkv.DB
		roles    *role.Service
		policies *policy.Service
	)
	BeforeEach(func(ctx SpecContext) {
		kv = hookkv.Wrap(memkv.New())
		db = DeferClose(gorp.Wrap(kv))
		StartRun(db.Run)
		roles = MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: db}))
		policies = MustOpen(policy.OpenService(ctx, policy.ServiceConfig{
			DB:   db,
			Role: roles,
		}))
	})
	run := func(ctx SpecContext) error {
		return gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:        db,
			Namespace: "RBAC",
			Migrations: []gorp.Migration{
				v2.NewMigration(v2.MigrationConfig{Role: roles, Policy: policies}),
			},
		})
	}
	migrate := func(ctx SpecContext) {
		GinkgoHelper()
		MustSucceed(builtin.Provision(ctx, db, policies, roles))
		Expect(run(ctx)).To(Succeed())
	}
	store := func(ctx SpecContext, r role.Role, ps ...policy.Policy) {
		GinkgoHelper()
		Expect(gorp.WrapWriter[role.Key, *role.Role](db).Set(ctx, &r)).To(Succeed())
		Expect(
			gorp.WrapWriter[policy.Key, *policy.Policy](
				db,
			).Set(ctx, lo.ToSlicePtr(ps)...),
		).
			To(Succeed())
	}
	fixed := func(name string) builtin.Role {
		GinkgoHelper()
		b, ok := lo.Find(builtin.Roles(), func(b builtin.Role) bool {
			return b.Role.Name == name
		})
		Expect(ok).To(BeTrue())
		return b
	}
	exists := func(ctx SpecContext, key role.Key) bool {
		GinkgoHelper()
		return MustSucceed(
			roles.NewRetrieve().Where(role.MatchKeys(key)).Exists(ctx, db),
		)
	}
	retrievePolicy := func(ctx SpecContext, key policy.Key) policy.Policy {
		GinkgoHelper()
		var p policy.Policy
		Expect(policies.NewRetrieve().
			Where(policy.MatchKeys(key)).
			Entry(&p).
			Exec(ctx, db)).To(Succeed())
		return p
	}

	It("Should replace a stored Host role with the Driver role", func(ctx SpecContext) {
		host := role.Role{Key: uuid.New(), Name: "Host", Internal: true}
		hostPolicy := policy.Policy{
			Key:      uuid.New(),
			Name:     "Host Edit Access",
			Role:     host.Key,
			Objects:  []resource.ID{{Type: resource.TypeTask}},
			Actions:  []access.Action{access.ActionRetrieve},
			Internal: true,
		}
		added := policy.Policy{
			Key:  uuid.New(),
			Name: "added",
			Role: host.Key,
			Objects: []resource.ID{
				role.ResourceID(host.Key),
				{Type: resource.TypeLabel},
			},
			Actions: []access.Action{access.ActionRetrieve},
		}
		store(ctx, host, hostPolicy, added)
		migrate(ctx)
		Expect(exists(ctx, host.Key)).To(BeFalse())
		Expect(policies.NewRetrieve().
			Where(policy.MatchKeys(hostPolicy.Key)).
			Exists(ctx, db)).To(BeFalse())
		driver := fixed("Driver").Role.Key
		moved := retrievePolicy(ctx, added.Key)
		Expect(moved.Role).To(Equal(driver))
		Expect(moved.Objects).To(Equal([]resource.ID{
			role.ResourceID(driver),
			{Type: resource.TypeLabel},
		}))
	})

	It("Should point an object that names a deleted policy at its fixed policy", func(
		ctx SpecContext,
	) {
		owner := role.Role{Key: uuid.New(), Name: "Owner", Internal: true}
		ownerPolicy := policy.Policy{
			Key:      uuid.New(),
			Name:     "Owner",
			Role:     owner.Key,
			Objects:  []resource.ID{{Type: resource.TypeChannel}},
			Actions:  []access.Action{access.ActionRetrieve},
			Internal: true,
		}
		host := role.Role{Key: uuid.New(), Name: "Host", Internal: true}
		hostPolicy := policy.Policy{
			Key:      uuid.New(),
			Name:     "Host Edit Access",
			Role:     host.Key,
			Objects:  []resource.ID{{Type: resource.TypeTask}},
			Actions:  []access.Action{access.ActionRetrieve},
			Internal: true,
		}
		gone := policy.Policy{
			Key:      uuid.New(),
			Name:     "Host Removed Access",
			Role:     host.Key,
			Objects:  []resource.ID{{Type: resource.TypeRack}},
			Actions:  []access.Action{access.ActionRetrieve},
			Internal: true,
		}
		custom := role.Role{Key: uuid.New(), Name: "custom"}
		grant := policy.Policy{
			Key:  uuid.New(),
			Name: "grant",
			Role: custom.Key,
			Objects: []resource.ID{
				policy.ResourceID(ownerPolicy.Key),
				policy.ResourceID(hostPolicy.Key),
				policy.ResourceID(gone.Key),
			},
			Actions: []access.Action{access.ActionRetrieve},
		}
		store(ctx, owner, ownerPolicy)
		store(ctx, host, hostPolicy, gone)
		store(ctx, custom, grant)
		migrate(ctx)
		Expect(retrievePolicy(ctx, grant.Key).Objects).To(Equal([]resource.ID{
			policy.ResourceID(fixed("Owner").Policies[0].Key),
			policy.ResourceID(fixed("Driver").Policies[0].Key),
			policy.ResourceID(gone.Key),
		}))
	})

	It("Should fail when a built-in role is missing", func(ctx SpecContext) {
		host := role.Role{Key: uuid.New(), Name: "Host", Internal: true}
		store(ctx, host)
		Expect(run(ctx)).To(MatchError(query.ErrNotFound))
		Expect(exists(ctx, host.Key)).To(BeTrue())
	})

	It("Should fail on a policy object that it cannot rewrite", func(ctx SpecContext) {
		host := role.Role{Key: uuid.New(), Name: "Host", Internal: true}
		custom := role.Role{Key: uuid.New(), Name: "custom"}
		unnamed := policy.Policy{
			Key:     uuid.New(),
			Role:    custom.Key,
			Objects: []resource.ID{role.ResourceID(host.Key)},
			Actions: []access.Action{access.ActionRetrieve},
		}
		store(ctx, host)
		store(ctx, custom, unnamed)
		MustSucceed(builtin.Provision(ctx, db, policies, roles))
		Expect(run(ctx)).To(MatchError(validate.ErrValidation))
		Expect(exists(ctx, host.Key)).To(BeTrue())
	})

	DescribeTable(
		"Should fail when the store fails",
		func(ctx SpecContext, op hookkv.Op, table string) {
			host := role.Role{Key: uuid.New(), Name: "Host", Internal: true}
			hostPolicy := policy.Policy{
				Key:      uuid.New(),
				Name:     "Host Edit Access",
				Role:     host.Key,
				Objects:  []resource.ID{{Type: resource.TypeTask}},
				Actions:  []access.Action{access.ActionRetrieve},
				Internal: true,
			}
			store(ctx, host, hostPolicy)
			MustSucceed(builtin.Provision(ctx, db, policies, roles))
			failed := errors.New("store failed")
			kv.FailOp(op, []byte("gorp."+table), failed)
			Expect(run(ctx)).To(MatchError(failed))
		},
		Entry("a role read", hookkv.OpGet, types.Name[role.Role]()),
		Entry("a policy read", hookkv.OpGet, types.Name[policy.Policy]()),
		Entry("a policy delete", hookkv.OpDelete, types.Name[policy.Policy]()),
		Entry("a policy scan", hookkv.OpIterate, types.Name[policy.Policy]()),
	)

	It("Should leave a role that is not internal", func(ctx SpecContext) {
		custom := role.Role{Key: uuid.New(), Name: "Owner"}
		p := policy.Policy{
			Key:     uuid.New(),
			Name:    "custom",
			Role:    custom.Key,
			Objects: []resource.ID{role.ResourceID(custom.Key)},
			Actions: []access.Action{access.ActionRetrieve},
		}
		store(ctx, custom, p)
		migrate(ctx)
		Expect(exists(ctx, custom.Key)).To(BeTrue())
		Expect(retrievePolicy(ctx, p.Key)).To(Equal(p))
	})

	It(
		"Should change nothing on a store with only the fixed keys",
		func(ctx SpecContext) {
			migrate(ctx)
			for _, b := range builtin.Roles() {
				Expect(exists(ctx, b.Role.Key)).To(BeTrue())
				for _, p := range b.Policies {
					Expect(retrievePolicy(ctx, p.Key)).To(Equal(p))
				}
			}
		},
	)
})
