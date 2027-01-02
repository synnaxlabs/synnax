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
	authtestutil "github.com/synnaxlabs/synnax/pkg/api/auth/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc/invite"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/synnax/pkg/service/avatar"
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
	services    authtestutil.Services
	db          *gorp.DB
	authSvc     *auth.Service
	passwordSvc *password.Service
	apiKeySvc   *apikey.Service
	oidcSvc     *oidc.Service
	inviteSvc   *invite.Service
	avatarSvc   *avatar.Service
	provider    *testutil.Provider
	apiSvc      *apiauth.Service
	root        user.User
	creds       = auth.Credentials{
		Username: "api-auth-suite-root",
		Password: "synnax-password",
	}
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	services = authtestutil.Open(ctx, creds)
	db, root = services.DB, services.Root
	passwordSvc, apiKeySvc = services.Password, services.APIKey
	provider = testutil.NewProvider()
	DeferCleanup(provider.Close)
	inviteSvc = MustOpen(invite.OpenService(ctx, invite.ServiceConfig{DB: db}))
	avatarSvc = MustOpen(avatar.OpenService(ctx, avatar.ServiceConfig{DB: db}))
	oidcSvc = MustOpen(oidc.OpenService(ctx, oidc.ServiceConfig{
		DB:          db,
		User:        services.User,
		NewUserRole: services.RBAC.Builtin.ViewerKey,
		Providers: []oidc.Provider{{
			Name:                "idp",
			Issuer:              provider.Issuer(),
			ClientID:            testutil.ClientID,
			UserCreationEnabled: true,
		}},
	}))
	StartRun(oidcSvc.Run)
	authSvc = services.OpenAuth(ctx, oidcSvc)
	apiSvc = MustSucceed(apiauth.NewService(apiauth.ServiceConfig{
		Auth:   authSvc,
		OIDC:   oidcSvc,
		APIKey: apiKeySvc,
	}))
})
