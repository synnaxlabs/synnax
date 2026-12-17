// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package password_test

import (
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	apipassword "github.com/synnaxlabs/synnax/pkg/api/auth/password"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	taskconfig "github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestPassword(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API Auth Password Suite", SuiteConfig())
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
	apiSvc      *apipassword.Service
	// These handlers run their routes as the API layer binds them.
	setPassword freighter.UnaryHandler[
		apipassword.SetRequest,
		apipassword.SetResponse,
	]
	createPassword    freighter.UnaryHandler[apipassword.CreateRequest, struct{}]
	dispatchPassword  freighter.UnaryHandler[apipassword.DispatchRequest, apipassword.DispatchResponse]
	retrievePasswords freighter.UnaryHandler[
		apipassword.RetrieveRequest,
		apipassword.RetrieveResponse,
	]
	root  user.User
	creds = auth.Credentials{Username: "api-password-suite-root", Password: "p"}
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
	rbacSvc = fixture.RBAC
	authSvc = MustOpen(auth.OpenService(ctx, auth.ServiceConfig{
		DB: db,
		Authenticators: auth.Authenticators{
			Password: passwordSvc,
			APIKey:   apiKeySvc,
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
	setPassword = bind.WritePrepared(binder, apiSvc.PrepareSet, apiSvc.Set)
	createPassword = bind.WritePrepared(binder, apiSvc.PrepareCreate, apiSvc.Create)
	dispatchPassword = bind.Write(binder, apiSvc.Dispatch)
	retrievePasswords = bind.Read(binder, func(
		ctx context.Context,
		snap bind.Snapshot,
		req apipassword.RetrieveRequest,
	) (apipassword.RetrieveResponse, error) {
		return apiSvc.Retrieve(ctx, snap, snap.Allowed, req)
	})
})

// configuredRoot is the root username of the test Core, which no user holds.
const configuredRoot = "configured-root"

func newService(svc *auth.Service) *apipassword.Service {
	GinkgoHelper()
	return MustSucceed(apipassword.NewService(apipassword.ServiceConfig{
		DB:           db,
		Auth:         svc,
		Password:     passwordSvc,
		User:         userSvc,
		RBAC:         rbacSvc,
		RootUsername: configuredRoot,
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

func createUser(ctx context.Context, username, pwd string) user.User {
	GinkgoHelper()
	u := MustSucceed(
		rbactestutil.CreateUser(ctx, db, rbacSvc, userSvc, user.User{Name: username}),
	)
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return passwordSvc.NewWriter(tx).Set(
			ctx,
			u.ResourceID(),
			username,
			MustSucceed(passwordSvc.Hash(pwd)),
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

// grant grants the action on the object to the subject.
func grant(
	ctx context.Context,
	subject user.Key,
	action access.Action,
	object resource.ID,
) {
	GinkgoHelper()
	actions := []access.Action{action}
	MustSucceed(rbactestutil.Grant(ctx, db, rbacSvc, userSvc, subject, actions, object))
}
