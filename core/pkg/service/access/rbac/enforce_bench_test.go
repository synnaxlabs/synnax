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
	"testing"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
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

// BenchmarkEnforce measures the access check of one request, which reads the policies
// of the subject's role.
func BenchmarkEnforce(b *testing.B) {
	ctx := b.Context()
	db := gorp.Wrap(memkv.New())
	stop := testutil.GoRun(ctx, db.Run)
	closer := io.MultiCloser{}
	defer func() {
		if err := errors.Join(closer.Close(), stop(), db.Close()); err != nil {
			b.Error(err)
		}
	}()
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
	if _, err = rbactestutil.Grant(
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
		if err = svc.RBAC.NewEnforcer(db).Enforce(ctx, req); err != nil {
			b.Fatal(err)
		}
	}
}
