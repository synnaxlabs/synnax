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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apipassword "github.com/synnaxlabs/synnax/pkg/api/auth/password"
	authtestutil "github.com/synnaxlabs/synnax/pkg/api/auth/testutil"
	"github.com/synnaxlabs/synnax/pkg/api/auth/throttle"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

func TestPassword(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API Auth Password Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db          *gorp.DB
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
	createUser func(context.Context, string, string) user.User
	createKey  func(context.Context, resource.ID) string
	grant      func(context.Context, user.Key, access.Action, resource.ID)
	root       user.User
	creds      = auth.Credentials{
		Username: "api-password-suite-root",
		Password: "synnax-password",
	}
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	services := authtestutil.Open(ctx, creds)
	db, root = services.DB, services.Root
	passwordSvc, userSvc = services.Password, services.User
	apiKeySvc, rbacSvc = services.APIKey, services.RBAC
	authSvc = services.OpenAuth(ctx, nil)
	createUser, createKey, grant = services.CreateUser, services.CreateKey, services.Grant
	apiSvc = newService(authSvc, newClock())
	binder := services.NewBinder()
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

// newClock returns a clock that stands still.
func newClock() *timetestutil.Clock {
	return timetestutil.NewClock(time.Unix(1_700_000_000, 0))
}

func newService(svc *auth.Service, clock xtime.Clock) *apipassword.Service {
	GinkgoHelper()
	return MustSucceed(apipassword.NewService(apipassword.ServiceConfig{
		DB:           db,
		Auth:         svc,
		Password:     passwordSvc,
		User:         userSvc,
		RBAC:         rbacSvc,
		Throttle:     MustSucceed(throttle.New(throttle.Config{Clock: clock})),
		RootUsername: configuredRoot,
	}))
}

func logIn(ctx context.Context, proof auth.Proof) string {
	GinkgoHelper()
	_, token := MustSucceed2(authSvc.LogIn(ctx, proof, auth.Origin{}))
	return token
}

func requestCtx(ctx context.Context) freighter.Context {
	return freighter.Context{Context: ctx, Params: freighter.Params{}}
}

func authed(ctx context.Context, token string) freighter.Context {
	GinkgoHelper()
	return authtestutil.Authed(ctx, authSvc, token)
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
