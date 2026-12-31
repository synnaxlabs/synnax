// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package credentials_test

import (
	"context"
	"testing"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth/credentials"
	authtestutil "github.com/synnaxlabs/synnax/pkg/api/auth/testutil"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc/invite"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestCredentials(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API Auth Credentials Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	services  authtestutil.Services
	db        *gorp.DB
	authSvc   *auth.Service
	oidcSvc   *oidc.Service
	inviteSvc *invite.Service
	provider  *testutil.Provider
	apiSvc    *credentials.Service
	// reset runs the route as the API layer binds it.
	reset freighter.UnaryHandler[credentials.ResetRequest, struct{}]
	creds = auth.Credentials{
		Username: "api-credentials-suite-root",
		Password: "synnax-password",
	}
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	services = authtestutil.Open(ctx, creds)
	db = services.DB
	provider = testutil.NewProvider()
	DeferCleanup(provider.Close)
	inviteSvc = MustOpen(invite.OpenService(ctx, invite.ServiceConfig{DB: db}))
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
	apiSvc = MustSucceed(credentials.NewService(credentials.ServiceConfig{
		DB:       db,
		Auth:     authSvc,
		Password: services.Password,
		APIKey:   services.APIKey,
		OIDC:     oidcSvc,
		Invite:   inviteSvc,
		User:     services.User,
		RBAC:     services.RBAC,
	}))
	reset = bind.WritePrepared(services.NewBinder(), apiSvc.PrepareReset, apiSvc.Reset)
})

func passwordProof(username, pwd string) auth.Proof {
	return auth.Proof{Variant: auth.PasswordProof{
		Username: username, Password: pwd,
	}}
}

func keyProof(key string) auth.Proof {
	return auth.Proof{Variant: auth.APIKeyProof{
		APIKeyCredentials: auth.APIKeyCredentials{Key: key},
	}}
}

// openSession logs in with proof from no known origin.
func openSession(ctx context.Context, proof auth.Proof) (auth.Session, string, error) {
	return authSvc.LogIn(ctx, proof, auth.Origin{})
}

// as returns a request context that u opened with a new API key.
func as(ctx context.Context, u user.User) freighter.Context {
	GinkgoHelper()
	_, token := MustSucceed2(
		openSession(ctx, keyProof(services.CreateKey(ctx, u.ResourceID()))),
	)
	return authtestutil.Authed(ctx, authSvc, token)
}

// account is a provider account that proves itself with a new code each time.
type account string

func (a account) proof() auth.OIDCCredentials {
	code := uuid.New().String()
	const redirect = "https://core.example.com/callback"
	provider.Grant(
		code,
		testutil.Grant{Subject: string(a), Verifier: "v", RedirectURI: redirect},
	)
	return auth.OIDCCredentials{
		Provider: "idp", Code: code, Verifier: "v", RedirectURI: redirect,
	}
}
