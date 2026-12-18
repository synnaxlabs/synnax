// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package auth_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc/invite"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestAPIAuth(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API Auth Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db          *gorp.DB
	node        disttestutil.Node
	authSvc     *auth.Service
	passwordSvc *password.Service
	apiKeySvc   *apikey.Service
	oidcSvc     *oidc.Service
	inviteSvc   *invite.Service
	provider    *testutil.Provider
	apiSvc      *apiauth.Service
	root        user.User
	creds       = auth.Credentials{Username: "api-auth-suite-root", Password: "p"}
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node = disttestutil.NewNode(ctx)
	db = node.DB
	passwordSvc = MustOpen(password.OpenService(ctx, password.ServiceConfig{
		Cipher:     secrettestutil.NewCipher(),
		DB:         db,
		WeakHashes: new(true),
	}))
	userSvc := MustOpen(user.OpenService(ctx, user.ServiceConfig{
		DB: db,
	}))
	apiKeySvc = MustOpen(apikey.OpenService(ctx, apikey.ServiceConfig{DB: db}))
	statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{
		DB: db,
	}))
	access := MustOpen(rbactestutil.Open(ctx, rbactestutil.Config{
		DB:     db,
		User:   userSvc,
		Status: statusSvc,
	}))
	root, _ = MustSucceed2(user.ProvisionRoot(
		ctx,
		userSvc,
		passwordSvc,
		creds,
		access.RBAC.Builtin.OwnerKey,
	))
	provider = testutil.NewProvider()
	DeferCleanup(provider.Close)
	inviteSvc = MustOpen(invite.OpenService(ctx, invite.ServiceConfig{DB: db}))
	oidcSvc = MustOpen(oidc.OpenService(ctx, oidc.ServiceConfig{
		DB:          db,
		User:        userSvc,
		NewUserRole: access.RBAC.Builtin.ViewerKey,
		Providers: []oidc.Provider{{
			Name:     "idp",
			Issuer:   provider.Issuer(),
			ClientID: testutil.ClientID,
		}},
	}))
	StartRun(oidcSvc.Run)
	authSvc = MustOpen(auth.OpenService(ctx, auth.ServiceConfig{
		DB: db,
		Authenticators: auth.Authenticators{
			Password: passwordSvc,
			APIKey:   apiKeySvc,
			OIDC:     oidcSvc,
		},
	}))
	apiSvc = MustSucceed(apiauth.NewService(apiauth.ServiceConfig{
		Auth:   authSvc,
		OIDC:   oidcSvc,
		APIKey: apiKeySvc,
	}))
})
