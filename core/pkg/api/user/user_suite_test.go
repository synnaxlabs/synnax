// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package user_test

import (
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	apiuser "github.com/synnaxlabs/synnax/pkg/api/user"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	taskconfig "github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

func TestAPIUser(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API User Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db          *gorp.DB
	passwordSvc *password.Service
	apiKeySvc   *apikey.Service
	authSvc     *auth.Service
	userSvc     *user.Service
	apiSvc      *apiuser.Service
	rbacSvc     *rbac.Service
	root        user.User
	// The handlers below run their routes as the API layer binds them.
	create   freighter.UnaryHandler[apiuser.CreateRequest, apiuser.CreateResponse]
	del      freighter.UnaryHandler[apiuser.DeleteRequest, struct{}]
	dispatch freighter.UnaryHandler[apiuser.DispatchRequest, apiuser.DispatchResponse]
	retrieve freighter.UnaryHandler[
		apiuser.RetrieveRequest,
		apiuser.RetrieveResponse,
	]
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	db = DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
	passwordSvc = MustOpen(password.OpenService(ctx, password.ServiceConfig{
		Cipher:     secrettestutil.NewCipher(),
		DB:         db,
		WeakHashes: new(true),
	}))
	userSvc = MustOpen(user.OpenService(ctx, user.ServiceConfig{
		DB: db,
	}))
	apiKeySvc = MustOpen(apikey.OpenService(ctx, apikey.ServiceConfig{DB: db}))
	authSvc = MustOpen(auth.OpenService(ctx, auth.ServiceConfig{
		DB:             db,
		Authenticators: auth.Authenticators{Password: passwordSvc, APIKey: apiKeySvc},
		Disabled:       userSvc.Disabled,
	}))
	statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{
		DB: db,
	}))
	rbacSvc = MustOpen(rbactestutil.Open(ctx, rbactestutil.Config{
		DB:     db,
		User:   userSvc,
		Status: statusSvc,
	})).RBAC
	MustSucceed2(
		user.ProvisionRoot(
			ctx,
			userSvc,
			passwordSvc,
			auth.Credentials{
				Username: "api-user-suite-root",
				Password: "synnax-password",
			},
			rbacSvc.Builtin.OwnerKey,
		),
	)
	apiSvc = MustSucceed(apiuser.NewService(apiuser.ServiceConfig{
		DB:   db,
		RBAC: rbacSvc,
		User: userSvc,
		Auth: authSvc,
	}))
	root = findRoot(ctx, userSvc)
	binder := MustSucceed(bind.NewService(bind.ServiceConfig{
		IdempotencySecret: []byte("secret"),
		Holders:           taskconfig.NewHolders(),
		DB:                db,
		RBAC:              rbacSvc,
		Held:              apiauth.HeldTables(),
	}))
	create = apitestutil.BindCreate(binder, apiSvc.Create, apiSvc.Replay())
	del = bind.Write(binder, apiSvc.Delete)
	dispatch = bind.Write(binder, apiSvc.Dispatch)
	retrieve = bind.Read(binder, apiSvc.Retrieve)
})

func logIn(ctx context.Context, username, pwd string) (auth.Identity, error) {
	return passwordSvc.Authenticate(ctx, auth.Proof{
		Variant: auth.PasswordProof{
			Credentials: auth.Credentials{Username: username, Password: pwd},
		},
	})
}

func findRoot(ctx SpecContext, svc *user.Service) user.User {
	GinkgoHelper()
	var u user.User
	Expect(
		svc.NewRetrieve().Where(user.MatchRootUser(true)).Entry(&u).Exec(ctx, db),
	).To(Succeed())
	return u
}

// rootCtx returns a freighter.Context with the suite-level root user installed as the
// request subject. The root user holds the Owner role, so every RBAC enforcement call
// passes.
func rootCtx(ctx SpecContext) freighter.Context {
	fctx := freighter.Context{Context: ctx, Params: freighter.Params{}}
	fctx.Set("Session", auth.Session{Subject: root.ResourceID()})
	return fctx
}

// hash hashes plaintext with svc.
func hash(
	ctx context.Context,
	svc *password.Service,
	plaintext string,
) password.Hash {
	GinkgoHelper()
	return MustSucceed(svc.Hash(ctx, plaintext))
}
