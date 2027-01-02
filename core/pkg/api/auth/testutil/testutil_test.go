// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	. "github.com/synnaxlabs/synnax/pkg/api/auth/testutil"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// oidcAuthenticator accepts no OIDC proof. It lets a spec turn the OIDC method on.
type oidcAuthenticator struct{}

var _ auth.Authenticator = oidcAuthenticator{}

func (oidcAuthenticator) Authenticate(
	context.Context,
	auth.Proof,
) (auth.Identity, error) {
	return auth.Identity{}, auth.ErrInvalidCredentials
}

func (oidcAuthenticator) Version(
	context.Context,
	gorp.Snapshot,
	uuid.UUID,
) (telem.TimeStamp, error) {
	return 0, auth.ErrInvalidCredentials
}

var creds = auth.Credentials{
	Username: "api-auth-testutil-root",
	Password: "synnax-password",
}

func passwordProof(c auth.Credentials) auth.Proof {
	return auth.Proof{Variant: auth.PasswordProof{
		Username: c.Username,
		Password: c.Password,
	}}
}

var _ = Describe("HeldAEAD", func() {
	It("Should hold an open until the release, and then fail", func() {
		held := NewHeldAEAD()
		errs := make(chan error, 1)
		go func() {
			_, err := held.Open(nil, nil, nil, nil)
			errs <- err
		}()
		Eventually(held.Entered).Should(BeClosed())
		Expect(errs).ToNot(Receive())
		close(held.Release)
		Eventually(errs).Should(Receive(MatchError(ContainSubstring("held"))))
	})
})

var _ = Describe("Testutil", func() {
	var services Services
	BeforeEach(func(ctx SpecContext) { services = Open(ctx, creds) })

	Describe("Open", func() {
		It("Should give the root user the owner role", func(ctx SpecContext) {
			Expect(services.Root.Name).To(Equal(creds.Username))
			Expect(services.RBAC.RolesOf(ctx, services.DB, services.Root.ResourceID())).
				To(Equal([]role.Key{services.RBAC.Builtin.OwnerKey}))
		})

		It(
			"Should let the root user log in with the credentials",
			func(ctx SpecContext) {
				authSvc := services.OpenAuth(ctx, nil)
				session, _ := MustSucceed2(
					authSvc.LogIn(ctx, passwordProof(creds), auth.Origin{}),
				)
				Expect(session.Subject).To(Equal(services.Root.ResourceID()))
				wrong := creds
				wrong.Password = "wrong"
				Expect(authSvc.LogIn(ctx, passwordProof(wrong), auth.Origin{})).Error().
					To(MatchError(auth.ErrInvalidCredentials))
			},
		)
	})

	Describe("OpenAuth", func() {
		It(
			"Should not accept OIDC without an OIDC authenticator",
			func(ctx SpecContext) {
				authSvc := services.OpenAuth(ctx, nil)
				Expect(authSvc.Methods()).
					To(Equal([]auth.Method{auth.MethodAPIKey, auth.MethodPassword}))
				Expect(authSvc.Accepts(auth.MethodOIDC)).
					To(MatchError(validate.ErrValidation))
			},
		)

		It("Should accept OIDC with an OIDC authenticator", func(ctx SpecContext) {
			authSvc := services.OpenAuth(ctx, oidcAuthenticator{})
			Expect(authSvc.Methods()).To(Equal([]auth.Method{
				auth.MethodAPIKey,
				auth.MethodOIDC,
				auth.MethodPassword,
			}))
			Expect(authSvc.Accepts(auth.MethodOIDC)).To(Succeed())
		})
	})

	Describe("NewBinder", func() {
		It("Should run a write as the subject of the request", func(ctx SpecContext) {
			authSvc := services.OpenAuth(ctx, nil)
			_, token := MustSucceed2(
				authSvc.LogIn(ctx, passwordProof(creds), auth.Origin{}),
			)
			fctx := freighter.Context{
				Context: ctx,
				Params:  freighter.Params{},
				Variant: freighter.VariantUnary,
			}
			fctx.Set("Authorization", "Bearer "+token)
			var authed freighter.Context
			MustSucceed(apiauth.Middleware(authSvc).Exec(fctx, freighter.FinalizerFunc(
				func(c freighter.Context) (freighter.Context, error) {
					authed = c
					return c, nil
				},
			)))
			create := bind.Write(services.NewBinder(), func(
				ctx context.Context,
				tx gorp.Tx,
				_ struct{},
			) (apikey.APIKey, error) {
				key, _, err := services.APIKey.NewWriter(tx).
					Create(ctx, apiauth.GetSubject(ctx), "spec", apikey.Expiry{})
				return key, err
			})
			key := MustSucceed(create(authed, struct{}{}))
			Expect(key.Subject).To(Equal(services.Root.ResourceID()))
		})
	})

	Describe("CreateUser", func() {
		It(
			"Should create a user that logs in with the password",
			func(ctx SpecContext) {
				u := services.CreateUser(ctx, "alice", "synnax-password")
				Expect(u.Name).To(Equal("alice"))
				authSvc := services.OpenAuth(ctx, nil)
				c := auth.Credentials{
					Username: "alice",
					Password: "synnax-password",
				}
				session, _ := MustSucceed2(
					authSvc.LogIn(ctx, passwordProof(c), auth.Origin{}),
				)
				Expect(session.Subject).To(Equal(u.ResourceID()))
			},
		)
	})

	Describe("CreateKey", func() {
		It("Should return a token that logs in as the subject", func(ctx SpecContext) {
			u := services.CreateUser(ctx, "bob", "bob-synnax-password")
			token := services.CreateKey(ctx, u.ResourceID())
			authSvc := services.OpenAuth(ctx, nil)
			proof := auth.Proof{Variant: auth.APIKeyProof{
				APIKeyCredentials: auth.APIKeyCredentials{Key: token},
			}}
			session, _ := MustSucceed2(authSvc.LogIn(ctx, proof, auth.Origin{}))
			Expect(session.Subject).To(Equal(u.ResourceID()))
		})
	})

	Describe("Grant", func() {
		It("Should let the subject do the action on the object", func(ctx SpecContext) {
			u := services.CreateUser(ctx, "carol", "carol-synnax-password")
			req := access.Request{
				Subject: u.ResourceID(),
				Action:  access.ActionRetrieve,
				Objects: []resource.ID{services.Root.ResourceID()},
			}
			Expect(services.RBAC.NewEnforcer(services.DB).Enforce(ctx, req)).
				To(MatchError(access.ErrDenied))
			services.Grant(
				ctx,
				u.Key,
				access.ActionRetrieve,
				services.Root.ResourceID(),
			)
			Expect(services.RBAC.NewEnforcer(services.DB).Enforce(ctx, req)).
				To(Succeed())
		})
	})

	Describe("Authed", func() {
		It(
			"Should return a context whose subject owns the token",
			func(ctx SpecContext) {
				u := services.CreateUser(ctx, "dave", "synnax-password")
				authSvc := services.OpenAuth(ctx, nil)
				c := auth.Credentials{
					Username: "dave",
					Password: "synnax-password",
				}
				_, token := MustSucceed2(
					authSvc.LogIn(ctx, passwordProof(c), auth.Origin{}),
				)
				authed := Authed(ctx, authSvc, token)
				Expect(apiauth.GetSubject(authed)).To(Equal(u.ResourceID()))
			},
		)
	})
})
