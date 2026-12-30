// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package apikey_test

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiapikey "github.com/synnaxlabs/synnax/pkg/api/auth/apikey"
	authtestutil "github.com/synnaxlabs/synnax/pkg/api/auth/testutil"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

func TestAPIKey(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "API Auth API Key Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	// seal seals the tokens of keyed creates in specs.
	seal        cipher.AEAD
	db          *gorp.DB
	authSvc     *auth.Service
	passwordSvc *password.Service
	apiKeySvc   *apikey.Service
	rbacSvc     *rbac.Service
	userSvc     *user.Service
	rackSvc     *rack.Service
	apiSvc      *apiapikey.Service
	// These handlers run their routes as the API layer binds them.
	createKey freighter.UnaryHandler[
		apiapikey.CreateRequest,
		apiapikey.CreateResponse,
	]
	retrieveKeys freighter.UnaryHandler[
		apiapikey.RetrieveRequest,
		apiapikey.RetrieveResponse,
	]
	deleteKeys freighter.UnaryHandler[apiapikey.DeleteRequest, struct{}]
	rotateKey  freighter.UnaryHandler[apiapikey.RotateRequest, apiapikey.CreateResponse]
	createUser func(context.Context, string, string) user.User
	grant      func(context.Context, user.Key, access.Action, resource.ID)
	root       user.User
	creds      = auth.Credentials{
		Username: "api-apikey-suite-root",
		Password: "synnax-password",
	}
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	services := authtestutil.Open(ctx, creds)
	db, root = services.DB, services.Root
	passwordSvc, userSvc = services.Password, services.User
	apiKeySvc, rbacSvc, rackSvc = services.APIKey, services.RBAC, services.Rack
	authSvc = services.OpenAuth(ctx, nil)
	createUser, grant = services.CreateUser, services.Grant
	seal = MustSucceed(cipher.NewGCMWithRandomNonce(
		MustSucceed(aes.NewCipher(make([]byte, 32))),
	))
	apiSvc = newService(authSvc)
	binder := services.NewBinder()
	createKey = apitestutil.BindCreate(binder, apiSvc.Create, apiSvc.Replay())
	retrieveKeys = bind.Read(binder, func(
		ctx context.Context,
		snap bind.Snapshot,
		req apiapikey.RetrieveRequest,
	) (apiapikey.RetrieveResponse, error) {
		return apiSvc.Retrieve(ctx, snap, req)
	})
	deleteKeys = bind.Write(binder, apiSvc.Delete)
	rotateKey = bind.Write(binder, apiSvc.Rotate)
})

func newService(svc *auth.Service) *apiapikey.Service {
	GinkgoHelper()
	return MustSucceed(apiapikey.NewService(apiapikey.ServiceConfig{
		Auth:   svc,
		APIKey: apiKeySvc,
		Seal:   seal,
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
