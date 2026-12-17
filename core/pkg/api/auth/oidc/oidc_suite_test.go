// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package oidc_test

import (
	"context"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	apioidc "github.com/synnaxlabs/synnax/pkg/api/auth/oidc"
	"github.com/synnaxlabs/synnax/pkg/api/auth/session"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc/invite"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	taskconfig "github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

func TestOIDC(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API Auth OIDC Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db          *gorp.DB
	node        disttestutil.Node
	authSvc     *auth.Service
	passwordSvc *password.Service
	apiKeySvc   *apikey.Service
	rbacSvc     *rbac.Service
	userSvc     *user.Service
	rackSvc     *rack.Service
	oidcSvc     *oidc.Service
	inviteSvc   *invite.Service
	clock       *timetestutil.Clock
	provider    *testutil.Provider
	apiSvc      *apioidc.Service
	// These handlers run their routes as the API layer binds them.
	linkOIDC          freighter.UnaryHandler[apioidc.LinkRequest, apioidc.LinkResponse]
	retrieveOIDCLinks freighter.UnaryHandler[
		apioidc.RetrieveRequest,
		apioidc.RetrieveResponse,
	]
	unlinkOIDC   freighter.UnaryHandler[apioidc.UnlinkRequest, struct{}]
	createInvite freighter.UnaryHandler[
		apioidc.CreateInviteRequest,
		apioidc.CreateInviteResponse,
	]
	retrieveInvites freighter.UnaryHandler[
		apioidc.RetrieveInvitesRequest,
		apioidc.RetrieveInvitesResponse,
	]
	deleteInvites freighter.UnaryHandler[apioidc.DeleteInvitesRequest, struct{}]
	root          user.User
	creds         = auth.Credentials{Username: "api-oidc-suite-root", Password: "p"}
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
	userSvc = MustOpen(user.OpenService(ctx, user.ServiceConfig{
		DB: db,
	}))
	apiKeySvc = MustOpen(apikey.OpenService(ctx, apikey.ServiceConfig{DB: db}))
	statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{
		DB: db,
	}))
	fixture := MustOpen(rbactestutil.Open(ctx, rbactestutil.Config{
		DB:     db,
		User:   userSvc,
		Status: statusSvc,
	}))
	root, _ = MustSucceed2(user.ProvisionRoot(
		ctx,
		userSvc,
		passwordSvc,
		creds,
		fixture.RBAC.Builtin.OwnerKey,
	))
	rbacSvc, rackSvc = fixture.RBAC, fixture.Rack
	provider = testutil.NewProvider()
	DeferCleanup(provider.Close)
	clock = timetestutil.NewClock(time.Unix(1_700_000_000, 0))
	inviteSvc = MustOpen(invite.OpenService(ctx, invite.ServiceConfig{
		DB:    db,
		Clock: clock,
	}))
	oidcSvc = MustOpen(oidc.OpenService(ctx, oidc.ServiceConfig{
		DB:          db,
		User:        userSvc,
		NewUserRole: rbacSvc.Builtin.ViewerKey,
		Providers: []oidc.Provider{
			{Name: "idp", Issuer: provider.Issuer(), ClientID: testutil.ClientID},
			{
				Name:                 "closed",
				Issuer:               provider.Issuer(),
				ClientID:             testutil.ClientID,
				UserCreationDisabled: true,
			},
		},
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
	apiSvc = newService(authSvc)
	binder := MustSucceed(bind.NewService(bind.ServiceConfig{
		IdempotencySecret: []byte("secret"),
		Holders:           taskconfig.NewHolders(),
		DB:                db,
		RBAC:              rbacSvc,
		Held:              apiauth.HeldTables(),
	}))
	linkOIDC = bind.WritePrepared(binder, apiSvc.PrepareLink, apiSvc.Link)
	retrieveOIDCLinks = bind.Read(binder, func(
		ctx context.Context,
		snap bind.Snapshot,
		req apioidc.RetrieveRequest,
	) (apioidc.RetrieveResponse, error) {
		return apiSvc.Retrieve(ctx, snap, req)
	})
	unlinkOIDC = bind.Write(binder, apiSvc.Unlink)
	createInvite = bind.Write(binder, apiSvc.CreateInvite)
	retrieveInvites = bind.Read(binder, func(
		ctx context.Context,
		snap bind.Snapshot,
		req apioidc.RetrieveInvitesRequest,
	) (apioidc.RetrieveInvitesResponse, error) {
		return apiSvc.RetrieveInvites(ctx, snap, req)
	})
	deleteInvites = bind.Write(binder, apiSvc.DeleteInvites)
})

// configuredRoot is the root username of the test Core, which no user holds.
const configuredRoot = "configured-root"

func newService(svc *auth.Service) *apioidc.Service {
	GinkgoHelper()
	return MustSucceed(apioidc.NewService(apioidc.ServiceConfig{
		Auth:         svc,
		OIDC:         oidcSvc,
		Invite:       inviteSvc,
		Password:     passwordSvc,
		RootUsername: configuredRoot,
		Session: MustSucceed(session.NewService(session.ServiceConfig{
			DB:       db,
			Auth:     svc,
			Password: passwordSvc,
			User:     userSvc,
		})),
	}))
}

func logIn(ctx context.Context, proof auth.Proof) string {
	GinkgoHelper()
	_, token := MustSucceed2(authSvc.LogIn(ctx, proof))
	return token
}

func requestCtx(ctx context.Context) freighter.Context {
	return freighter.Context{Context: ctx, Params: freighter.Params{}}
}

func authed(ctx context.Context, token string) freighter.Context {
	GinkgoHelper()
	fctx := requestCtx(ctx)
	fctx.Variant = freighter.VariantUnary
	fctx.Set("Authorization", "Bearer "+token)
	var seen freighter.Context
	MustSucceed(apiauth.Middleware(authSvc).Exec(fctx, freighter.FinalizerFunc(
		func(c freighter.Context) (freighter.Context, error) {
			seen = c
			return c, nil
		},
	)))
	return seen
}

func createUser(ctx context.Context, username string) user.User {
	GinkgoHelper()
	u := MustSucceed(
		rbactestutil.CreateUser(ctx, db, rbacSvc, userSvc, user.User{Name: username}),
	)
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return passwordSvc.NewWriter(tx).Set(
			ctx,
			u.ResourceID(),
			username,
			MustSucceed(passwordSvc.Hash("p")),
		)
	})).To(Succeed())
	return u
}

// createKey creates an API key for subject and returns its token.
func createKey(ctx context.Context, subject resource.ID) string {
	GinkgoHelper()
	var token string
	Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
		_, token, err = apiKeySvc.NewWriter(tx).Create(ctx, subject, "spec", 0)
		return err
	})).To(Succeed())
	return token
}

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
