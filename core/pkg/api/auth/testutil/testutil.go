// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil opens the services that the auth API specs run on.
package testutil

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/gorp"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/testutil"
)

// Services holds the services that [Open] opens.
type Services struct {
	DB       *gorp.DB
	Password *password.Service
	User     *user.Service
	APIKey   *apikey.Service
	Access   *rbactestutil.Services
	// Root is the root user, who holds the owner role.
	Root user.User
}

// Open opens the password, user, API key, and access services on a new test node, and
// provisions a root user with creds. The services close when the spec or suite ends.
func Open(ctx context.Context, creds auth.Credentials) Services {
	ginkgo.GinkgoHelper()
	db := disttestutil.NewNode(ctx).DB
	s := Services{
		DB: db,
		Password: testutil.MustOpen(password.OpenService(ctx, password.ServiceConfig{
			DB:         db,
			WeakHashes: new(true),
		})),
		User: testutil.MustOpen(user.OpenService(ctx, user.ServiceConfig{DB: db})),
		APIKey: testutil.MustOpen(
			apikey.OpenService(ctx, apikey.ServiceConfig{DB: db}),
		),
	}
	s.Access = testutil.MustOpen(rbactestutil.Open(ctx, rbactestutil.Config{
		DB:   db,
		User: s.User,
		Status: testutil.MustOpen(
			status.OpenService(ctx, status.ServiceConfig{DB: db}),
		),
	}))
	s.Root, _ = testutil.MustSucceed2(user.ProvisionRoot(
		ctx,
		s.User,
		s.Password,
		creds,
		s.Access.RBAC.Builtin.OwnerKey,
	))
	return s
}
