// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package rbac_test

import (
	"context"
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/builtin"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	policyversions "github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy/versions"
	policyv1 "github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	roleversions "github.com/synnaxlabs/synnax/pkg/service/access/rbac/role/versions"
	rolev0 "github.com/synnaxlabs/synnax/pkg/service/access/rbac/role/versions/v0"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	ontologyv0 "github.com/synnaxlabs/synnax/pkg/service/ontology/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	rackversions "github.com/synnaxlabs/synnax/pkg/service/rack/versions"
	rackv3 "github.com/synnaxlabs/synnax/pkg/service/rack/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	userversions "github.com/synnaxlabs/synnax/pkg/service/user/versions"
	userv1 "github.com/synnaxlabs/synnax/pkg/service/user/versions/v1"
	"github.com/synnaxlabs/x/handle"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/types"
)

// markApplied records each migration in chain as applied in namespace without running
// it, unless its key is in pending, as on a store from before the pending migrations.
func markApplied(
	ctx context.Context,
	db *gorp.DB,
	namespace string,
	chain []gorp.Migration,
	pending ...string,
) {
	GinkgoHelper()
	noop := func(context.Context, gorp.Tx, alamos.Instrumentation) error { return nil }
	var applied []gorp.Migration
	for _, m := range chain {
		if !slices.Contains(pending, m.Key()) {
			applied = append(applied, migrate.New(m.Key(), noop))
		}
	}
	Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
		DB:         db,
		Namespace:  namespace,
		Migrations: applied,
	})).To(Succeed())
}

func parentOf(from, to resource.ID) ontologyv0.Relationship {
	return ontologyv0.Relationship{
		From: from,
		To:   to,
		Type: ontologyv0.RelationshipTypeParentOf,
	}
}

var _ = Describe("Migration chain", func() {
	It("Should move every role edge into a reference in the open order of a Core", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		a := rolev0.Role{Key: uuid.New(), Name: "a"}
		b := rolev0.Role{Key: uuid.New(), Name: "b"}
		Expect(gorp.WrapWriter[rolev0.Key, *rolev0.Role](db).Set(ctx, &a, &b)).
			To(Succeed())
		u := userv1.User{Key: uuid.New(), Name: "u"}
		Expect(gorp.WrapWriter[userv1.Key, *userv1.User](db).Set(ctx, &u)).
			To(Succeed())
		rck := rackv3.Rack{Key: rack.NewKey(1, 10), Name: "r"}
		Expect(gorp.WrapWriter[rackv3.Key, *rackv3.Rack](db).Set(ctx, &rck)).
			To(Succeed())
		newPolicy := func(name string) policyv1.Policy {
			return policyv1.Policy{
				Key:     uuid.New(),
				Name:    name,
				Objects: []resource.ID{{Type: resource.TypeChannel}},
				Actions: []access.Action{access.ActionRetrieve},
			}
		}
		shared, orphan := newPolicy("shared"), newPolicy("orphan")
		Expect(gorp.WrapWriter[policyv1.Key, *policyv1.Policy](db).
			Set(ctx, &shared, &orphan)).To(Succeed())
		roleID := func(r rolev0.Role) resource.ID { return role.ResourceID(r.Key) }
		Expect(gorp.WrapWriter[string, *ontologyv0.Relationship](db).Set(
			ctx,
			new(parentOf(roleID(a), u.ResourceID())),
			new(parentOf(roleID(a), policy.ResourceID(shared.Key))),
			new(parentOf(roleID(b), policy.ResourceID(shared.Key))),
		)).To(Succeed())
		markApplied(
			ctx,
			db,
			types.Name[role.Role](),
			roleversions.Migrations,
			"v63_add_handle",
		)
		markApplied(
			ctx,
			db,
			types.Name[policy.Policy](),
			policyversions.Migrations,
			"v61_add_role",
			"v61_policy_role",
			"v63_add_handle",
		)
		markApplied(
			ctx,
			db,
			types.Name[user.User](),
			userversions.Migrations,
			"user_disabled",
		)
		markApplied(
			ctx,
			db,
			types.Name[rack.Rack](),
			rackversions.NewMigrations(rackversions.MigrationsConfig{}),
		)
		markApplied(
			ctx,
			db,
			"RBAC",
			[]gorp.Migration{migrate.New("v0.permission_assignment", nil)},
		)

		roles := MustOpen(rbac.OpenRoles(ctx, rbac.RolesConfig{DB: db}))
		users := MustOpen(user.OpenService(ctx, user.ServiceConfig{
			DB: db,
		}))
		statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{
			DB: db,
		}))
		racks := MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:         db,
			HostKey:    1,
			Status:     statuses,
			DriverRole: roles.Builtin.DriverKey,
		}))
		svc := MustSucceed(rbac.NewService(ctx, rbac.ServiceConfig{
			DB:    db,
			Roles: roles,
			User:  users,
			Rack:  racks,
		}))

		Expect(svc.RolesOf(ctx, db, u.ResourceID())).To(Equal([]role.Key{a.Key}))
		Expect(svc.RolesOf(ctx, db, rck.ResourceID())).
			To(Equal([]role.Key{svc.Builtin.DriverKey}))
		var policies []policy.Policy
		Expect(svc.Policy.NewRetrieve().
			Where(policy.MatchNames("shared", "orphan")).
			Entries(&policies).
			Exec(ctx, db)).To(Succeed())
		Expect(
			lo.Map(policies, func(p policy.Policy, _ int) role.Key { return p.Role }),
		).
			To(ConsistOf(a.Key, b.Key))
		Expect(svc.Policy.NewRetrieve().
			Where(policy.MatchRoles(svc.Builtin.OwnerKey)).
			Exists(ctx, db)).To(BeTrue())
		edges := MustSucceed(ontologyv0.RetrieveRelationships(
			ctx,
			db,
			func(rel ontologyv0.Relationship) bool {
				return rel.From.Type == resource.TypeRole
			},
		))
		Expect(edges).To(BeEmpty())
		req := access.Request{
			Subject: rbactestutil.Subject(u.ResourceID()),
			Action:  access.ActionRetrieve,
			Objects: []resource.ID{{Type: resource.TypeChannel, Key: "1"}},
		}
		Expect(svc.NewEnforcer(db).Enforce(ctx, req)).To(Succeed())
		req.Subject = rbactestutil.Subject(rck.ResourceID())
		Expect(svc.NewEnforcer(db).Enforce(ctx, req)).To(Succeed())
	})
})

var _ = Describe("Built-in role keys", func() {
	It("Should move each built-in role of a v0.62.0 store to its key", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		names := []string{"Owner", "Engineer", "Operator", "Host", "Viewer"}
		stored := map[string]role.Role{}
		storedPolicies := make([]policy.Policy, 0, len(names))
		for _, name := range names {
			r := role.Role{Key: uuid.New(), Name: name, Internal: true}
			stored[name] = r
			storedPolicies = append(storedPolicies, policy.Policy{
				Key:      uuid.New(),
				Name:     name,
				Role:     r.Key,
				Objects:  []resource.ID{{Type: resource.TypeChannel}},
				Actions:  []access.Action{access.ActionRetrieve},
				Internal: true,
			})
		}
		custom := role.Role{Key: uuid.New(), Name: "Owner"}
		customPolicy := policy.Policy{
			Key:     uuid.New(),
			Name:    "custom",
			Role:    custom.Key,
			Objects: []resource.ID{{Type: resource.TypeLabel}},
			Actions: []access.Action{access.ActionRetrieve},
		}
		added := policy.Policy{
			Key:  uuid.New(),
			Name: "added",
			Role: stored["Engineer"].Key,
			Objects: []resource.ID{
				role.ResourceID(stored["Owner"].Key),
				role.ResourceID(custom.Key),
			},
			Actions: []access.Action{access.ActionRetrieve},
		}
		Expect(gorp.WrapWriter[role.Key, *role.Role](db).
			Set(ctx, lo.ToSlicePtr(append(lo.Values(stored), custom))...)).To(Succeed())
		Expect(gorp.WrapWriter[policy.Key, *policy.Policy](db).
			Set(ctx, lo.ToSlicePtr(append(storedPolicies, customPolicy, added))...),
		).To(Succeed())
		owner := user.User{Key: uuid.New(), Name: "owner", Role: stored["Owner"].Key}
		other := user.User{Key: uuid.New(), Name: "other", Role: custom.Key}
		engineer := user.User{
			Key: uuid.New(), Name: "engineer", Role: stored["Engineer"].Key,
		}
		operator := user.User{
			Key: uuid.New(), Name: "operator", Role: stored["Operator"].Key,
		}
		Expect(gorp.WrapWriter[user.Key, *user.User](db).
			Set(ctx, &owner, &other, &engineer, &operator)).To(Succeed())
		rck := rack.Rack{Key: rack.NewKey(1, 10), Name: "r", Role: stored["Host"].Key}
		Expect(gorp.WrapWriter[rack.Key, *rack.Rack](db).Set(ctx, &rck)).To(Succeed())
		markApplied(ctx, db, types.Name[role.Role](), roleversions.Migrations)
		markApplied(ctx, db, types.Name[policy.Policy](), policyversions.Migrations)
		markApplied(ctx, db, types.Name[user.User](), userversions.Migrations)
		markApplied(
			ctx,
			db,
			types.Name[rack.Rack](),
			rackversions.NewMigrations(rackversions.MigrationsConfig{}),
		)
		markApplied(ctx, db, "RBAC", []gorp.Migration{
			migrate.New("v0.permission_assignment", nil),
			migrate.New("v1.user_role", nil),
		})

		roles := MustOpen(rbac.OpenRoles(ctx, rbac.RolesConfig{DB: db}))
		users := MustOpen(user.OpenService(ctx, user.ServiceConfig{DB: db}))
		statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		racks := MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:         db,
			HostKey:    1,
			Status:     statuses,
			DriverRole: roles.Builtin.DriverKey,
		}))
		svc := MustSucceed(rbac.NewService(ctx, rbac.ServiceConfig{
			DB:    db,
			Roles: roles,
			User:  users,
			Rack:  racks,
		}))

		Expect(svc.RolesOf(ctx, db, owner.ResourceID())).
			To(Equal([]role.Key{roles.Builtin.OwnerKey}))
		Expect(svc.RolesOf(ctx, db, other.ResourceID())).
			To(Equal([]role.Key{custom.Key}))
		Expect(svc.RolesOf(ctx, db, rck.ResourceID())).
			To(Equal([]role.Key{roles.Builtin.DriverKey}))
		var internal []role.Role
		Expect(svc.Role.NewRetrieve().
			Where(role.MatchInternal(true)).
			Entries(&internal).
			Exec(ctx, db)).To(Succeed())
		Expect(lo.Map(internal, func(r role.Role, _ int) role.Key { return r.Key })).
			To(ConsistOf(
				roles.Builtin.OwnerKey,
				roles.Builtin.EngineerKey,
				roles.Builtin.ManagingCoreKey,
				roles.Builtin.OperatorKey,
				roles.Builtin.DriverKey,
				roles.Builtin.ViewerKey,
			))
		Expect(svc.Policy.NewRetrieve().
			Where(policy.MatchKeys(lo.Map(
				storedPolicies,
				func(p policy.Policy, _ int) policy.Key { return p.Key },
			)...)).
			Exists(ctx, db)).To(BeFalse())
		var kept role.Role
		Expect(svc.Role.NewRetrieve().
			Where(role.MatchKeys(custom.Key)).
			Entry(&kept).
			Exec(ctx, db)).To(Succeed())
		Expect(kept).To(Equal(custom))
		var policies []policy.Policy
		Expect(svc.Policy.NewRetrieve().
			Where(policy.MatchKeys(customPolicy.Key, added.Key)).
			Entries(&policies).
			Exec(ctx, db)).To(Succeed())
		Expect(policies).To(ConsistOf(customPolicy, policy.Policy{
			Key:  added.Key,
			Name: added.Name,
			Role: roles.Builtin.EngineerKey,
			Objects: []resource.ID{
				role.ResourceID(roles.Builtin.OwnerKey),
				role.ResourceID(custom.Key),
			},
			Actions: added.Actions,
		}))
		var driver []policy.Policy
		Expect(svc.Policy.NewRetrieve().
			Where(policy.MatchRoles(roles.Builtin.DriverKey)).
			Entries(&driver).
			Exec(ctx, db)).To(Succeed())
		shipped, _ := lo.Find(builtin.Roles(), func(b builtin.Role) bool {
			return b.Role.Key == roles.Builtin.DriverKey
		})
		Expect(driver).To(ConsistOf(lo.Map(
			shipped.Policies,
			func(p policy.Policy, _ int) any {
				p.Handle = handle.From(p.Name, "")
				return Equal(p)
			},
		)...))

		By("giving each role its access to the types that are new since v0.62")
		create := access.Request{
			Subject: rbactestutil.Subject(engineer.ResourceID()),
			Action:  access.ActionCreate,
			Objects: []resource.ID{{Type: resource.TypeRetentionRule}},
		}
		Expect(svc.NewEnforcer(db).Enforce(ctx, create)).To(Succeed())
		create.Subject = rbactestutil.Subject(operator.ResourceID())
		Expect(svc.NewEnforcer(db).Enforce(ctx, create)).
			To(MatchError(access.ErrDenied))
	})
})

var _ = Describe("Access to links", func() {
	DescribeTable("Should reach each built-in role of a v0.62.1 store",
		func(ctx SpecContext, name string, allowed []access.Action) {
			db := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(db.Run)
			r := role.Role{Key: uuid.New(), Name: name, Internal: true}
			Expect(gorp.WrapWriter[role.Key, *role.Role](db).Set(ctx, &r)).
				To(Succeed())
			Expect(gorp.WrapWriter[policy.Key, *policy.Policy](db).Set(
				ctx,
				&policy.Policy{
					Key:      uuid.New(),
					Name:     name,
					Role:     r.Key,
					Objects:  []resource.ID{{Type: resource.TypeChannel}},
					Actions:  []access.Action{access.ActionRetrieve},
					Internal: true,
				},
			)).To(Succeed())
			u := user.User{Key: uuid.New(), Name: "u", Role: r.Key}
			Expect(gorp.WrapWriter[user.Key, *user.User](db).Set(ctx, &u)).
				To(Succeed())
			markApplied(ctx, db, types.Name[role.Role](), roleversions.Migrations)
			markApplied(ctx, db, types.Name[policy.Policy](), policyversions.Migrations)
			markApplied(ctx, db, types.Name[user.User](), userversions.Migrations)
			markApplied(ctx, db, "RBAC", []gorp.Migration{
				migrate.New("v0.permission_assignment", nil),
				migrate.New("v1.user_role", nil),
			})

			svc := MustOpen(rbactestutil.Open(ctx, rbactestutil.Config{
				DB:     db,
				User:   MustOpen(user.OpenService(ctx, user.ServiceConfig{DB: db})),
				Status: MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db})),
			})).RBAC

			Expect(lo.Filter(access.AllActions, func(a access.Action, _ int) bool {
				err := svc.NewEnforcer(db).Enforce(ctx, access.Request{
					Subject: rbactestutil.Subject(u.ResourceID()),
					Action:  a,
					Objects: []resource.ID{{Type: resource.TypeCoreLink, Key: "1"}},
				})
				Expect(err).To(Or(Succeed(), MatchError(access.ErrDenied)))
				return err == nil
			})).To(ConsistOf(allowed))
		},
		Entry("Owner", "Owner", access.AllActions),
		Entry("Engineer", "Engineer", []access.Action{access.ActionRetrieve}),
		Entry("Operator", "Operator", []access.Action{access.ActionRetrieve}),
		Entry("Viewer", "Viewer", []access.Action{access.ActionRetrieve}),
		Entry("Driver", "Driver", nil),
	)
})
