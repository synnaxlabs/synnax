// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil opens the services that the specs of the API auth routes build on.
package testutil

import (
	"context"
	"crypto/cipher"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	taskconfig "github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/hookkv"
)

// HeldAEAD is a cipher whose Open blocks, so a login keeps its hash slot. Open closes
// Entered, waits until Release closes, and fails. It runs only once.
type HeldAEAD struct {
	cipher.AEAD
	Entered chan struct{}
	Release chan struct{}
}

// NewHeldAEAD returns a HeldAEAD that seals with a new key.
func NewHeldAEAD() HeldAEAD {
	return HeldAEAD{
		AEAD:    secrettestutil.NewCipher(),
		Entered: make(chan struct{}),
		Release: make(chan struct{}),
	}
}

// Open implements cipher.AEAD.
func (a HeldAEAD) Open([]byte, []byte, []byte, []byte) ([]byte, error) {
	close(a.Entered)
	<-a.Release
	return nil, errors.New("held")
}

// Services are the services of one test Core.
type Services struct {
	// Store holds DB, so a spec can fail the operations of a transaction.
	Store    *hookkv.DB
	DB       *gorp.DB
	Password *password.Service
	User     *user.Service
	APIKey   *apikey.Service
	RBAC     *rbac.Service
	Rack     *rack.Service
	// Root is the root user, whose credentials Open takes.
	Root user.User
}

// Open opens the Services of a new test Core, with a root user that logs in with
// creds. cfgs override the defaults of the password service. Each service closes at the
// end of the current Ginkgo scope.
func Open(
	ctx context.Context,
	creds auth.Credentials,
	cfgs ...password.ServiceConfig,
) Services {
	ginkgo.GinkgoHelper()
	store := hookkv.New()
	s := Services{Store: store, DB: testutil.DeferClose(gorp.Wrap(store))}
	testutil.StartRun(s.DB.Run)
	s.Password = testutil.MustOpen(password.OpenService(
		ctx,
		append([]password.ServiceConfig{{
			Cipher:     secrettestutil.NewCipher(),
			DB:         s.DB,
			WeakHashes: new(true),
		}}, cfgs...)...,
	))
	s.User = testutil.MustOpen(user.OpenService(ctx, user.ServiceConfig{DB: s.DB}))
	s.APIKey = testutil.MustOpen(
		apikey.OpenService(ctx, apikey.ServiceConfig{DB: s.DB}),
	)
	statusSvc := testutil.MustOpen(
		status.OpenService(ctx, status.ServiceConfig{DB: s.DB}),
	)
	access := testutil.MustOpen(rbactestutil.Open(ctx, rbactestutil.Config{
		DB:     s.DB,
		User:   s.User,
		Status: statusSvc,
	}))
	s.RBAC, s.Rack = access.RBAC, access.Rack
	s.Root, _ = testutil.MustSucceed2(user.ProvisionRoot(
		ctx,
		s.User,
		s.Password,
		creds,
		s.RBAC.Builtin.OwnerKey,
	))
	return s
}

// OpenAuth opens an auth service that accepts passwords and API keys, and OIDC tokens
// when oidc is not nil. cfgs override the defaults of the service. The service closes
// at the end of the current Ginkgo scope.
func (s Services) OpenAuth(
	ctx context.Context,
	oidc auth.Authenticator,
	cfgs ...auth.ServiceConfig,
) *auth.Service {
	ginkgo.GinkgoHelper()
	return testutil.MustOpen(auth.OpenService(
		ctx,
		append([]auth.ServiceConfig{{
			DB: s.DB,
			Authenticators: auth.Authenticators{
				Password: s.Password,
				APIKey:   s.APIKey,
				OIDC:     oidc,
			},
			Disabled: s.User.Disabled,
		}}, cfgs...)...,
	))
}

// NewBinder returns a binder that runs routes as the API layer binds the auth routes.
func (s Services) NewBinder() *bind.Service {
	ginkgo.GinkgoHelper()
	return testutil.MustSucceed(bind.NewService(bind.ServiceConfig{
		IdempotencySecret: []byte("secret"),
		Holders:           taskconfig.NewHolders(),
		DB:                s.DB,
		RBAC:              s.RBAC,
		Held:              apiauth.HeldTables(),
		Credentials:       apiauth.CredentialTables(),
		Mirrors:           apiauth.MirrorTables(),
	}))
}

// CreateUser creates a user that logs in with username and pwd.
func (s Services) CreateUser(ctx context.Context, username, pwd string) user.User {
	ginkgo.GinkgoHelper()
	u := testutil.MustSucceed(rbactestutil.CreateUser(
		ctx,
		s.DB,
		s.RBAC,
		s.User,
		user.User{Name: username},
	))
	gomega.Expect(s.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return s.Password.NewWriter(tx).Set(
			ctx,
			u.ResourceID(),
			username,
			testutil.MustSucceed(s.Password.Hash(ctx, pwd)),
		)
	})).To(gomega.Succeed())
	return u
}

// CreateKey creates an API key for subject and returns its token.
func (s Services) CreateKey(ctx context.Context, subject resource.ID) string {
	ginkgo.GinkgoHelper()
	var token string
	gomega.Expect(s.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
		_, token, err = s.APIKey.NewWriter(tx).
			Create(ctx, subject, "spec", apikey.Expiry{})
		return err
	})).To(gomega.Succeed())
	return token
}

// Grant grants the action on the object to the subject.
func (s Services) Grant(
	ctx context.Context,
	subject user.Key,
	action access.Action,
	object resource.ID,
) {
	ginkgo.GinkgoHelper()
	actions := []access.Action{action}
	testutil.MustSucceed(
		rbactestutil.Grant(ctx, s.DB, s.RBAC, s.User, subject, actions, object),
	)
}

// Authed returns the context that the auth middleware of svc passes to a unary route
// for a request that carries token.
func Authed(ctx context.Context, svc *auth.Service, token string) freighter.Context {
	ginkgo.GinkgoHelper()
	fctx := freighter.Context{Context: ctx, Params: freighter.Params{}}
	fctx.Variant = freighter.VariantUnary
	fctx.Set("Authorization", "Bearer "+token)
	var seen freighter.Context
	testutil.MustSucceed(apiauth.Middleware(svc).Exec(fctx, freighter.FinalizerFunc(
		func(c freighter.Context) (freighter.Context, error) {
			seen = c
			return c, nil
		},
	)))
	return seen
}
