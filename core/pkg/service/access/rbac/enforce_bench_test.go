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
	"fmt"
	"strconv"
	"testing"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

// benchUser opens the RBAC service on an in-memory database and creates a user that
// holds a role with no policies.
func benchUser(
	b *testing.B,
) (*gorp.DB, *rbactestutil.Services, *user.Service, user.User) {
	b.Helper()
	ctx := b.Context()
	db := gorp.Wrap(memkv.New())
	stop := testutil.GoRun(ctx, db.Run)
	closer := io.MultiCloser{}
	b.Cleanup(func() {
		if err := errors.Join(closer.Close(), stop(), db.Close()); err != nil {
			b.Error(err)
		}
	})
	open := func(c interface{ Close() error }, err error) {
		if err != nil {
			b.Fatal(err)
		}
		closer = append(closer, c)
	}
	open(label.OpenService(ctx, label.ServiceConfig{DB: db}))
	statusSvc, err := status.OpenService(ctx, status.ServiceConfig{DB: db})
	open(statusSvc, err)
	userSvc, err := user.OpenService(ctx, user.ServiceConfig{DB: db})
	open(userSvc, err)
	svc, err := rbactestutil.Open(ctx, rbactestutil.Config{
		DB:     db,
		User:   userSvc,
		Status: statusSvc,
	})
	open(svc, err)
	u, err := rbactestutil.CreateUser(ctx, db, svc.RBAC, userSvc, user.User{
		Name: "bench",
	})
	if err != nil {
		b.Fatal(err)
	}
	return db, svc, userSvc, u
}

// channels returns the resource IDs of n channels.
func channels(n int) []resource.ID {
	ids := make([]resource.ID, n)
	for i := range ids {
		ids[i] = resource.ID{Type: resource.TypeChannel, Key: strconv.Itoa(i)}
	}
	return ids
}

// BenchmarkEnforce measures the access check of one request, which reads the policies
// of the subject's role.
func BenchmarkEnforce(b *testing.B) {
	ctx := b.Context()
	db, svc, userSvc, u := benchUser(b)
	if _, err := rbactestutil.Grant(
		ctx,
		db,
		svc.RBAC,
		userSvc,
		u.Key,
		[]access.Action{access.ActionRetrieve},
		resource.ID{Type: resource.TypeChannel},
	); err != nil {
		b.Fatal(err)
	}
	req := access.Request{
		Subject: user.ResourceID(u.Key),
		Action:  access.ActionRetrieve,
		Objects: []resource.ID{{Type: resource.TypeChannel, Key: "1"}},
	}
	b.ReportAllocs()
	for b.Loop() {
		if err := svc.RBAC.NewEnforcer(db).Enforce(ctx, req); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkEnforceObjects measures the access check of a request for n objects, which
// a policy names one by one.
func BenchmarkEnforceObjects(b *testing.B) {
	for _, n := range []int{10, 1000, 10000} {
		b.Run("objects="+strconv.Itoa(n), func(b *testing.B) {
			ctx := b.Context()
			db, svc, userSvc, u := benchUser(b)
			objects := channels(n)
			if _, err := rbactestutil.Grant(
				ctx,
				db,
				svc.RBAC,
				userSvc,
				u.Key,
				[]access.Action{access.ActionRetrieve},
				objects...,
			); err != nil {
				b.Fatal(err)
			}
			req := access.Request{
				Subject: user.ResourceID(u.Key),
				Action:  access.ActionRetrieve,
				Objects: objects,
			}
			b.ReportAllocs()
			for b.Loop() {
				if err := svc.RBAC.NewEnforcer(db).Enforce(ctx, req); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkEnforcePolicies measures the access check of a request against a role of n
// policies that each name one record. The request names one of the records, or all.
func BenchmarkEnforcePolicies(b *testing.B) {
	for _, n := range []int{10, 100, 1000} {
		ctx := b.Context()
		db, svc, _, u := benchUser(b)
		objects := channels(n)
		policies := make([]policy.Policy, n)
		for i, object := range objects {
			policies[i] = policy.Policy{
				Role:    u.Role,
				Name:    "channel " + object.Key,
				Objects: []resource.ID{object},
				Actions: []access.Action{access.ActionRetrieve},
			}
		}
		if err := db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.RBAC.Policy.NewWriter(tx, false).CreateMany(ctx, &policies)
		}); err != nil {
			b.Fatal(err)
		}
		run := func(name string, objects []resource.ID) {
			b.Run(fmt.Sprintf("policies=%d/objects=%s", n, name), func(b *testing.B) {
				req := access.Request{
					Subject: user.ResourceID(u.Key),
					Action:  access.ActionRetrieve,
					Objects: objects,
				}
				b.ReportAllocs()
				for b.Loop() {
					err := svc.RBAC.NewEnforcer(db).Enforce(b.Context(), req)
					if err != nil {
						b.Fatal(err)
					}
				}
			})
		}
		run("1", objects[n-1:])
		run("all", objects)
	}
}

// BenchmarkAllowed measures the check of each row of a read: Allowed runs once, and its
// function runs on each of n rows.
func BenchmarkAllowed(b *testing.B) {
	run := func(b *testing.B, objects, rows []resource.ID) {
		b.Helper()
		ctx := b.Context()
		db, svc, userSvc, u := benchUser(b)
		if _, err := rbactestutil.Grant(
			ctx,
			db,
			svc.RBAC,
			userSvc,
			u.Key,
			[]access.Action{access.ActionRetrieve},
			objects...,
		); err != nil {
			b.Fatal(err)
		}
		rights, err := svc.RBAC.NewEnforcer(db).Rights(ctx, user.ResourceID(u.Key))
		if err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		for b.Loop() {
			allowed := rights.Allowed(access.ActionRetrieve)
			for _, row := range rows {
				if !allowed(row) {
					b.Fatal("denied")
				}
			}
		}
	}
	b.Run("type", func(b *testing.B) {
		run(b, []resource.ID{{Type: resource.TypeChannel}}, channels(1))
	})
	for _, n := range []int{1, 16, 20, 1000, 10000} {
		b.Run("ids="+strconv.Itoa(n), func(b *testing.B) {
			ids := channels(n)
			run(b, ids, ids)
		})
	}
}
