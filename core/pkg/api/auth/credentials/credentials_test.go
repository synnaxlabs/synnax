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
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth/credentials"
	authtestutil "github.com/synnaxlabs/synnax/pkg/api/auth/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	. "github.com/synnaxlabs/synnax/pkg/service/auth/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/hookkv"
	"github.com/synnaxlabs/x/validate"
)

const (
	oldPassword = "synnax-password"
	newPassword = "another-password"
)

var _ = Describe("NewService", func() {
	It("Should return an error when the config is invalid", func() {
		Expect(credentials.NewService(credentials.ServiceConfig{})).Error().
			To(MatchError(ContainSubstring("db: must be non-nil")))
	})
})

var _ = Describe("Reset", func() {
	var bob user.User
	BeforeEach(func(ctx SpecContext) {
		bob = services.CreateUser(ctx, "bob-"+uuid.New().String(), oldPassword)
	})
	// createSSOUser creates a user with no password.
	createSSOUser := func(ctx SpecContext) user.User {
		GinkgoHelper()
		return MustSucceed(rbactestutil.CreateUser(
			ctx,
			db,
			services.RBAC,
			services.User,
			user.User{Name: "sso-" + uuid.New().String()},
		))
	}
	resetBob := func(ctx SpecContext) {
		GinkgoHelper()
		MustSucceed(reset(as(ctx, services.Root), credentials.ResetRequest{
			User: bob.Key, Password: newPassword,
		}))
	}

	It("Should replace the password", func(ctx SpecContext) {
		_, token := MustSucceed2(
			openSession(ctx, passwordProof(bob.Name, oldPassword)),
		)
		resetBob(ctx)
		Expect(authSvc.Authenticate(ctx, token)).Error().
			To(HaveWireType("sy.auth.invalid_token.password_changed"))
		Expect(openSession(ctx, passwordProof(bob.Name, oldPassword))).Error().
			To(MatchError(auth.ErrInvalidCredentials))
		MustSucceed2(openSession(ctx, passwordProof(bob.Name, newPassword)))
	})
	It("Should delete the API keys", func(ctx SpecContext) {
		key := services.CreateKey(ctx, bob.ResourceID())
		_, token := MustSucceed2(openSession(ctx, keyProof(key)))
		resetBob(ctx)
		Expect(authSvc.Authenticate(ctx, token)).Error().
			To(HaveWireType("sy.auth.invalid_token.session_revoked"))
		Expect(openSession(ctx, keyProof(key))).Error().
			To(MatchError(auth.ErrInvalidCredentials))
	})
	It(
		"Should delete the provider links and create no second user",
		func(ctx SpecContext) {
			theirs := account(uuid.New().String())
			verified := MustSucceed(oidcSvc.Verify(ctx, theirs.proof()))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := oidcSvc.NewWriter(tx).Create(ctx, bob.Key, verified)
				return err
			})).To(Succeed())
			logIn := func() (auth.Session, string, error) {
				return openSession(ctx, auth.Proof{
					Variant: auth.OIDCProof{OIDCCredentials: theirs.proof()},
				})
			}
			_, token := MustSucceed2(logIn())
			resetBob(ctx)
			Expect(authSvc.Authenticate(ctx, token)).Error().
				To(HaveWireType("sy.auth.invalid_token.session_revoked"))
			Expect(logIn()).Error().To(MatchError(auth.ErrAccountUnlinked))
			Expect(oidcSvc.NewRetrieve().
				Where(oidc.MatchAccounts(verified.ID)).
				Exists(ctx, db)).To(BeFalse())
		},
	)
	It("Should delete the invite", func(ctx SpecContext) {
		var token string
		Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			_, token, err = inviteSvc.NewWriter(tx).Create(ctx, bob.Key)
			return err
		})).To(Succeed())
		Expect(inviteSvc.Check(ctx, token)).To(Succeed())
		resetBob(ctx)
		Expect(inviteSvc.Check(ctx, token)).To(MatchError(auth.ErrInvalidCredentials))
	})
	It("Should end the open streams", func(ctx SpecContext) {
		session, _ := MustSucceed2(
			openSession(ctx, passwordProof(bob.Name, oldPassword)),
		)
		ended, release := MustSucceed2(authSvc.Hold(ctx, session.Key))
		defer release()
		Expect(ended).ToNot(BeClosed())
		resetBob(ctx)
		Eventually(ended).Should(BeClosed())
	})
	It("Should leave the credentials of other users", func(ctx SpecContext) {
		alice := services.CreateUser(ctx, "alice-"+uuid.New().String(), oldPassword)
		key := services.CreateKey(ctx, alice.ResourceID())
		_, token := MustSucceed2(openSession(ctx, keyProof(key)))
		resetBob(ctx)
		MustSucceed(authSvc.Authenticate(ctx, token))
		MustSucceed2(openSession(ctx, keyProof(key)))
		MustSucceed2(openSession(ctx, passwordProof(alice.Name, oldPassword)))
	})
	It("Should reset a user with no password", func(ctx SpecContext) {
		bob = createSSOUser(ctx)
		key := services.CreateKey(ctx, bob.ResourceID())
		root := as(ctx, services.Root)
		Expect(reset(root, credentials.ResetRequest{
			User: bob.Key, Password: newPassword,
		})).Error().To(MatchError(ContainSubstring("has no password to replace")))
		MustSucceed(reset(root, credentials.ResetRequest{User: bob.Key}))
		Expect(openSession(ctx, keyProof(key))).Error().
			To(MatchError(auth.ErrInvalidCredentials))
		var passwords []password.Password
		Expect(services.Password.NewRetrieve().
			Where(password.MatchSubjects(bob.ResourceID())).
			Entries(&passwords).Exec(ctx, db)).To(Succeed())
		Expect(passwords).To(BeEmpty())
	})

	It("Should wait for a free hash slot", func(ctx SpecContext) {
		held := authtestutil.NewHeldAEAD()
		core := authtestutil.Open(ctx, creds, password.ServiceConfig{
			Cipher:              held,
			MaxConcurrentHashes: 1,
			HashWait:            time.Millisecond,
		})
		logins := core.OpenAuth(ctx, nil)
		svc := MustSucceed(credentials.NewService(credentials.ServiceConfig{
			DB:       core.DB,
			Auth:     logins,
			Password: core.Password,
			APIKey:   core.APIKey,
			OIDC:     oidcSvc,
			Invite:   inviteSvc,
			User:     core.User,
			RBAC:     core.RBAC,
		}))
		bob := core.CreateUser(ctx, "bob", oldPassword)
		_, token := MustSucceed2(logins.LogIn(
			ctx,
			keyProof(core.CreateKey(ctx, core.Root.ResourceID())),
			auth.Origin{},
		))
		root := authtestutil.Authed(ctx, logins, token)
		login, resets := make(chan error, 1), make(chan error, 1)
		go func() {
			defer GinkgoRecover()
			_, err := core.Password.Authenticate(
				ctx,
				passwordProof("bob", oldPassword),
			)
			login <- err
		}()
		Eventually(held.Entered).Should(BeClosed())
		go func() {
			defer GinkgoRecover()
			_, err := svc.PrepareReset(root, credentials.ResetRequest{
				User: bob.Key, Password: newPassword,
			})
			resets <- err
		}()
		Expect(core.Password.Hash(ctx, newPassword)).Error().
			To(MatchError(auth.ErrBusy))
		close(held.Release)
		Eventually(login).Should(Receive(MatchError(ContainSubstring("held"))))
		Eventually(resets).Should(Receive(BeNil()))
	})

	Describe("With a password that changes after the check", func() {
		prepared := func(ctx SpecContext, req credentials.ResetRequest) password.Hash {
			GinkgoHelper()
			return MustSucceed(apiSvc.PrepareReset(as(ctx, services.Root), req))
		}
		run := func(
			ctx SpecContext,
			req credentials.ResetRequest,
			hash password.Hash,
		) error {
			return db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := apiSvc.Reset(ctx, tx, req, hash)
				return err
			})
		}
		It("Should refuse a password for a user that is deleted", func(
			ctx SpecContext,
		) {
			req := credentials.ResetRequest{User: bob.Key, Password: newPassword}
			hash := prepared(ctx, req)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return services.User.NewWriter(tx).Delete(ctx, bob.Key)
			})).To(Succeed())
			Expect(run(ctx, req, hash)).
				To(MatchError(ContainSubstring("has no password to replace")))
		})
		It("Should ask for a password for a user that got one", func(ctx SpecContext) {
			bob = createSSOUser(ctx)
			req := credentials.ResetRequest{User: bob.Key}
			hash := prepared(ctx, req)
			theirs := MustSucceed(services.Password.Hash(ctx, oldPassword))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return services.Password.NewWriter(tx).
					Set(ctx, bob.ResourceID(), bob.Name, theirs)
			})).To(Succeed())
			Expect(run(ctx, req, hash)).
				To(MatchError(ContainSubstring("the user has a password")))
			MustSucceed2(openSession(ctx, passwordProof(bob.Name, oldPassword)))
		})
	})

	DescribeTable("Should change nothing when storage fails",
		func(ctx SpecContext, op hookkv.Op, table string, withPassword bool) {
			req := credentials.ResetRequest{User: bob.Key, Password: newPassword}
			theirs := account(uuid.New().String())
			verified := MustSucceed(oidcSvc.Verify(ctx, theirs.proof()))
			var inviteToken string
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				_, inviteToken, err = inviteSvc.NewWriter(tx).Create(ctx, bob.Key)
				if err != nil {
					return err
				}
				_, err = oidcSvc.NewWriter(tx).Create(ctx, bob.Key, verified)
				return err
			})).To(Succeed())
			key := services.CreateKey(ctx, bob.ResourceID())
			proof := keyProof(key)
			if withPassword {
				proof = passwordProof(bob.Name, oldPassword)
			}
			_, token := MustSucceed2(openSession(ctx, proof))
			hash := MustSucceed(apiSvc.PrepareReset(as(ctx, services.Root), req))
			failure := errors.New("disk failed")
			restore := services.Store.FailOp(op, []byte("gorp."+table), failure)
			DeferCleanup(restore)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := apiSvc.Reset(ctx, tx, req, hash)
				return err
			})).To(MatchError(failure))
			restore()
			MustSucceed(authSvc.Authenticate(ctx, token))
			MustSucceed2(openSession(ctx, keyProof(key)))
			MustSucceed2(openSession(ctx, passwordProof(bob.Name, oldPassword)))
			Expect(inviteSvc.Check(ctx, inviteToken)).To(Succeed())
			Expect(oidcSvc.NewRetrieve().
				Where(oidc.MatchAccounts(verified.ID)).
				Exists(ctx, db)).To(BeTrue())
		},
		Entry("on a read of the password", hookkv.OpGet, "Password", true),
		Entry("on the end of a password session", hookkv.OpSet, "EndedSession", true),
		Entry("on the write of the password", hookkv.OpSet, "Password", true),
		Entry("on a read of the sessions", hookkv.OpGet, "Session", false),
		Entry("on the end of an API key session", hookkv.OpSet, "EndedSession", false),
		Entry("on a read of the API keys", hookkv.OpGet, "APIKey", false),
		Entry("on a read of the provider links", hookkv.OpGet, "Link", false),
		Entry(
			"on the write of an unlinked account",
			hookkv.OpSet,
			"UnlinkedAccount",
			false,
		),
		Entry("on a read of the invites", hookkv.OpGet, "Invite", false),
	)
	DescribeTable("Should change nothing for a request that it refuses",
		func(
			ctx SpecContext,
			req func() credentials.ResetRequest,
			expected error,
			message string,
		) {
			key := services.CreateKey(ctx, bob.ResourceID())
			Expect(reset(as(ctx, services.Root), req())).Error().To(SatisfyAll(
				MatchError(expected),
				MatchError(ContainSubstring(message)),
			))
			MustSucceed2(openSession(ctx, keyProof(key)))
			MustSucceed2(openSession(ctx, passwordProof(bob.Name, oldPassword)))
		},
		Entry("with no new password", func() credentials.ResetRequest {
			return credentials.ResetRequest{User: bob.Key}
		}, validate.ErrValidation, "the user has a password"),
		Entry("with a short password", func() credentials.ResetRequest {
			return credentials.ResetRequest{User: bob.Key, Password: "short"}
		}, validate.ErrValidation, "password"),
		Entry("for the caller", func() credentials.ResetRequest {
			return credentials.ResetRequest{
				User: services.Root.Key, Password: newPassword,
			}
		}, validate.ErrValidation, "cannot reset your own credentials"),
		Entry("for a user that does not exist", func() credentials.ResetRequest {
			return credentials.ResetRequest{User: uuid.New(), Password: newPassword}
		}, query.ErrNotFound, "user"),
	)
	It("Should let a caller with update and delete reset every credential", func(
		ctx SpecContext,
	) {
		theirs := account(uuid.New().String())
		verified := MustSucceed(oidcSvc.Verify(ctx, theirs.proof()))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if _, _, err := inviteSvc.NewWriter(tx).Create(ctx, bob.Key); err != nil {
				return err
			}
			_, err := oidcSvc.NewWriter(tx).Create(ctx, bob.Key, verified)
			return err
		})).To(Succeed())
		key := services.CreateKey(ctx, bob.ResourceID())
		_, token := MustSucceed2(openSession(ctx, keyProof(key)))
		eve := services.CreateUser(ctx, "eve-"+uuid.New().String(), oldPassword)
		services.Grant(ctx, eve.Key, access.ActionUpdate, bob.ResourceID())
		services.Grant(ctx, eve.Key, access.ActionDelete, bob.ResourceID())
		MustSucceed(reset(as(ctx, eve), credentials.ResetRequest{
			User: bob.Key, Password: newPassword,
		}))
		Expect(authSvc.Authenticate(ctx, token)).Error().
			To(HaveWireType("sy.auth.invalid_token.session_revoked"))
		Expect(openSession(ctx, passwordProof(bob.Name, oldPassword))).Error().
			To(MatchError(auth.ErrInvalidCredentials))
		MustSucceed2(openSession(ctx, passwordProof(bob.Name, newPassword)))
	})
	DescribeTable("Should refuse a caller that holds only",
		func(ctx SpecContext, action access.Action) {
			eve := services.CreateUser(ctx, "eve-"+uuid.New().String(), oldPassword)
			services.Grant(ctx, eve.Key, action, bob.ResourceID())
			Expect(reset(as(ctx, eve), credentials.ResetRequest{
				User: bob.Key, Password: newPassword,
			})).Error().To(MatchError(access.ErrDenied))
			MustSucceed2(openSession(ctx, passwordProof(bob.Name, oldPassword)))
		},
		Entry("update on the user", access.ActionUpdate),
		Entry("delete on the user", access.ActionDelete),
	)
})
