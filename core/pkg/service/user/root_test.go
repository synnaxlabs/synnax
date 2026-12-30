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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

func provision(ctx context.Context, username, pwd string) user.User {
	GinkgoHelper()
	root, _ := MustSucceed2(user.ProvisionRoot(
		ctx,
		svc,
		passwordSvc,
		auth.Credentials{Username: username, Password: pwd},
		owner,
	))
	return root
}

func storedHash(ctx context.Context, username string) []byte {
	GinkgoHelper()
	var p password.Password
	Expect(passwordSvc.NewRetrieve().
		Where(password.MatchUsernames(username)).
		Entry(&p).
		Exec(ctx, db)).To(Succeed())
	return p.Hash
}

func logIn(ctx context.Context, username, pwd string) (auth.Identity, error) {
	return passwordSvc.Authenticate(ctx, auth.Proof{
		Variant: auth.PasswordProof{
			Credentials: auth.Credentials{Username: username, Password: pwd},
		},
	})
}

// createUser creates a user with the password "synnax-password". It writes root records
// raw, because [user.Writer.Create] rejects them.
func createUser(ctx context.Context, username string, root bool) user.User {
	GinkgoHelper()
	var u user.User
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		if root {
			u = user.User{Key: uuid.New(), Name: username, RootUser: true, Role: owner}
			if err := gorp.WrapWriter[user.Key, *user.User](
				tx,
			).Set(ctx, &u); err != nil {
				return err
			}
		} else {
			var err error
			if u, err = svc.NewWriter(tx).Create(ctx, user.User{
				Name: username,
				Role: member,
			}); err != nil {
				return err
			}
		}
		return passwordSvc.NewWriter(tx).
			Set(
				ctx,
				u.ResourceID(),
				username,
				hash(ctx, passwordSvc, "synnax-password"),
			)
	})).To(Succeed())
	return u
}

// findUser returns the user whose password holds username.
func findUser(ctx context.Context, username string) user.User {
	GinkgoHelper()
	var p password.Password
	Expect(passwordSvc.NewRetrieve().
		Where(password.MatchUsernames(username)).
		Entry(&p).
		Exec(ctx, db)).To(Succeed())
	key := MustSucceed(user.KeyFromResourceID(p.Subject))
	var u user.User
	Expect(svc.NewRetrieve().Where(user.MatchKeys(key)).Entry(&u).
		Exec(ctx, db)).To(Succeed())
	return u
}

func rootUsers(ctx context.Context) []user.User {
	GinkgoHelper()
	var roots []user.User
	Expect(svc.NewRetrieve().
		Where(user.MatchRootUser(true)).
		Entries(&roots).
		Exec(ctx, db)).To(Succeed())
	return roots
}

// purgeUsers deletes raw, because [user.Writer.Delete] rejects root users. A raw delete
// follows no cascade, so it deletes the passwords too.
func purgeUsers(ctx context.Context) {
	GinkgoHelper()
	var users []user.User
	Expect(svc.NewRetrieve().Entries(&users).Exec(ctx, db)).To(Succeed())
	keys := make([]user.Key, len(users))
	for i, u := range users {
		keys[i] = u.Key
	}
	Expect(gorp.WrapWriter[user.Key, *user.User](db).Delete(ctx, keys...)).
		To(Succeed())
	var passwords []password.Password
	Expect(passwordSvc.NewRetrieve().Entries(&passwords).Exec(ctx, db)).To(Succeed())
	pwKeys := make([]password.Key, len(passwords))
	for i, p := range passwords {
		pwKeys[i] = p.Key
	}
	Expect(
		gorp.WrapWriter[password.Key, *password.Password](db).Delete(ctx, pwKeys...),
	).
		To(Succeed())
}

var _ = Describe("ProvisionRoot", Serial, func() {
	BeforeEach(func(ctx SpecContext) { purgeUsers(ctx) })
	It("Should reject incomplete credentials", func(ctx SpecContext) {
		Expect(user.ProvisionRoot(ctx, svc, passwordSvc, auth.Credentials{}, owner)).
			Error().
			To(MatchError(ContainSubstring("username: required")))
	})
	It("Should create a root user on a fresh Core", func(ctx SpecContext) {
		root := provision(ctx, "alpha", "first-password-1")
		Expect(root.RootUser).To(BeTrue())
		Expect(root.Name).To(Equal("alpha"))
		Expect(root.Role).To(Equal(owner))
		Expect(findUser(ctx, "alpha")).To(Equal(root))
		Expect(MustSucceed(logIn(ctx, "alpha", "first-password-1")).Subject).
			To(Equal(root.ResourceID()))
	})
	It("Should keep a root user whose username matches", func(ctx SpecContext) {
		before := provision(ctx, "alpha", "first-password-1")
		after := provision(ctx, "alpha", "first-password-1")
		Expect(after.Key).To(Equal(before.Key))
		Expect(rootUsers(ctx)).To(HaveLen(1))
	})
	It("Should set the root password from the settings", func(ctx SpecContext) {
		provision(ctx, "alpha", "first-password-1")
		_, changed := MustSucceed2(user.ProvisionRoot(
			ctx,
			svc,
			passwordSvc,
			auth.Credentials{Username: "alpha", Password: "second-password-2"},
			owner,
		))
		Expect(changed).To(BeTrue())
		MustSucceed(logIn(ctx, "alpha", "second-password-2"))
		Expect(logIn(ctx, "alpha", "first-password-1")).Error().
			To(MatchError(auth.ErrInvalidCredentials))
	})
	It("Should keep the stored password when none is given", func(ctx SpecContext) {
		before := provision(ctx, "beta", "first-password-1")
		hash := storedHash(ctx, "beta")
		after, changed := MustSucceed2(user.ProvisionRoot(
			ctx,
			svc,
			passwordSvc,
			auth.Credentials{Username: "beta"},
			owner,
		))
		Expect(changed).To(BeFalse())
		Expect(after.Key).To(Equal(before.Key))
		Expect(storedHash(ctx, "beta")).To(Equal(hash))
		MustSucceed(logIn(ctx, "beta", "first-password-1"))
	})
	It("Should reject no password when the username holds none", func(
		ctx SpecContext,
	) {
		Expect(user.ProvisionRoot(
			ctx,
			svc,
			passwordSvc,
			auth.Credentials{Username: "alpha"},
			owner,
		)).Error().To(MatchError(query.ErrNotFound))
		Expect(rootUsers(ctx)).To(BeEmpty())
	})
	It("Should not report a rotation when it creates the password", func(
		ctx SpecContext,
	) {
		_, rotated := MustSucceed2(user.ProvisionRoot(
			ctx,
			svc,
			passwordSvc,
			auth.Credentials{Username: "alpha", Password: "first-password-1"},
			owner,
		))
		Expect(rotated).To(BeFalse())
		MustSucceed(logIn(ctx, "alpha", "first-password-1"))
	})
	It("Should return the error of a stored hash it cannot check", func(
		ctx SpecContext,
	) {
		provision(ctx, "alpha", "first-password-1")
		var p password.Password
		Expect(passwordSvc.NewRetrieve().
			Where(password.MatchUsernames("alpha")).
			Entry(&p).
			Exec(ctx, db)).To(Succeed())
		p.Hash = []byte("corrupt")
		Expect(gorp.NewCreate[password.Key, *password.Password]().
			Entry(&p).
			Exec(ctx, db)).To(Succeed())
		Expect(user.ProvisionRoot(
			ctx,
			svc,
			passwordSvc,
			auth.Credentials{Username: "alpha", Password: "second-password-2"},
			owner,
		)).Error().To(SatisfyAll(
			MatchError(ContainSubstring("decrypt the stored hash")),
			Not(MatchError(auth.ErrInvalidCredentials)),
		))
	})
	It("Should refuse a short password on a fresh Core and create no user", func(
		ctx SpecContext,
	) {
		Expect(user.ProvisionRoot(
			ctx,
			svc,
			passwordSvc,
			auth.Credentials{Username: "alpha", Password: "short"},
			owner,
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"set the password of the root user: "+
					"password: must be at least 15 characters",
			)),
		))
		Expect(rootUsers(ctx)).To(BeEmpty())
	})
	It("Should refuse a common password on a fresh Core and create no user", func(
		ctx SpecContext,
	) {
		Expect(user.ProvisionRoot(
			ctx,
			svc,
			passwordSvc,
			auth.Credentials{Username: "alpha", Password: "manchesterunited"},
			owner,
		)).Error().To(MatchError(ContainSubstring(
			"set the password of the root user: password: is too common",
		)))
		Expect(rootUsers(ctx)).To(BeEmpty())
	})
	It("Should refuse to change the password to a short one", func(ctx SpecContext) {
		provision(ctx, "alpha", "first-password-1")
		Expect(user.ProvisionRoot(
			ctx,
			svc,
			passwordSvc,
			auth.Credentials{Username: "alpha", Password: "short"},
			owner,
		)).Error().To(MatchError(ContainSubstring("must be at least 15 characters")))
		MustSucceed(logIn(ctx, "alpha", "first-password-1"))
	})
	It("Should keep the stored hash when the password matches", func(ctx SpecContext) {
		provision(ctx, "alpha", "first-password-1")
		before := storedHash(ctx, "alpha")
		_, changed := MustSucceed2(user.ProvisionRoot(
			ctx,
			svc,
			passwordSvc,
			auth.Credentials{Username: "alpha", Password: "first-password-1"},
			owner,
		))
		Expect(changed).To(BeFalse())
		Expect(storedHash(ctx, "alpha")).To(Equal(before))
	})
	It("Should keep the stored password of a username in another case", func(
		ctx SpecContext,
	) {
		before := provision(ctx, "Alpha", "first-password-1")
		hash := storedHash(ctx, "Alpha")
		after, changed := MustSucceed2(user.ProvisionRoot(
			ctx,
			svc,
			passwordSvc,
			auth.Credentials{Username: "alpha"},
			owner,
		))
		Expect(changed).To(BeFalse())
		Expect(after.Key).To(Equal(before.Key))
		Expect(storedHash(ctx, "Alpha")).To(Equal(hash))
		MustSucceed(logIn(ctx, "alpha", "first-password-1"))
	})
	It("Should keep the stored hash when the password matches in another case", func(
		ctx SpecContext,
	) {
		provision(ctx, "Alpha", "first-password-1")
		before := storedHash(ctx, "Alpha")
		_, changed := MustSucceed2(user.ProvisionRoot(
			ctx,
			svc,
			passwordSvc,
			auth.Credentials{Username: "alpha", Password: "first-password-1"},
			owner,
		))
		Expect(changed).To(BeFalse())
		Expect(storedHash(ctx, "Alpha")).To(Equal(before))
	})
	It("Should report a rotation of a password held in another case", func(
		ctx SpecContext,
	) {
		provision(ctx, "Alpha", "first-password-1")
		_, rotated := MustSucceed2(user.ProvisionRoot(
			ctx,
			svc,
			passwordSvc,
			auth.Credentials{Username: "alpha", Password: "second-password-2"},
			owner,
		))
		Expect(rotated).To(BeTrue())
		MustSucceed(logIn(ctx, "alpha", "second-password-2"))
	})
	It(
		"Should demote the previous root when the username changes",
		func(ctx SpecContext) {
			provision(ctx, "alpha", "first-password-1")
			provision(ctx, "beta", "second-password-2")
			Expect(findUser(ctx, "alpha").RootUser).To(BeFalse())
			Expect(findUser(ctx, "alpha").Role).To(Equal(owner))
			Expect(findUser(ctx, "beta").RootUser).To(BeTrue())
			Expect(rootUsers(ctx)).To(HaveLen(1))
			MustSucceed(logIn(ctx, "alpha", "first-password-1"))
			MustSucceed(logIn(ctx, "beta", "second-password-2"))
		},
	)
	It("Should promote a user that holds the username", func(ctx SpecContext) {
		provision(ctx, "old-root", "synnax-password")
		before := createUser(ctx, "gamma", false)
		after := provision(ctx, "gamma", "third-password-3")
		Expect(after.Key).To(Equal(before.Key))
		Expect(after.RootUser).To(BeTrue())
		Expect(after.Role).To(Equal(owner))
		Expect(findUser(ctx, "gamma").Role).To(Equal(owner))
		Expect(findUser(ctx, "old-root").RootUser).To(BeFalse())
		Expect(rootUsers(ctx)).To(HaveLen(1))
		MustSucceed(logIn(ctx, "gamma", "third-password-3"))
		Expect(logIn(ctx, "gamma", "synnax-password")).Error().
			To(MatchError(auth.ErrInvalidCredentials))
	})
	It("Should promote a user that holds the username in another case", func(
		ctx SpecContext,
	) {
		before := createUser(ctx, "Delta", false)
		after := provision(ctx, "delta", "first-password-1")
		Expect(after.Key).To(Equal(before.Key))
		Expect(after.RootUser).To(BeTrue())
		Expect(rootUsers(ctx)).To(HaveLen(1))
		MustSucceed(logIn(ctx, "delta", "first-password-1"))
	})
	It("Should enable a disabled user that it promotes", func(ctx SpecContext) {
		u := createUser(ctx, "epsilon", false)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Apply(ctx, u.Key, user.NewSetAction(
				user.SetPayload{Path: []string{"disabled"}, Value: true},
			))
		})).To(Succeed())
		Expect(provision(ctx, "epsilon", "first-password-1").Disabled).To(BeFalse())
		Expect(findUser(ctx, "epsilon").Disabled).To(BeFalse())
	})
	It("Should broadcast the promotion and the demotion", func(ctx SpecContext) {
		prev := provision(ctx, "old-root", "synnax-password")
		next := createUser(ctx, "gamma", false)
		rec := &Recorder[user.Key, user.Action]{}
		DeferCleanup(svc.Actions().OnChange(rec.Record))
		provision(ctx, "gamma", "third-password-3")
		set := func(path string, value any) user.Action {
			return user.NewSetAction(
				user.SetPayload{Path: []string{path}, Value: value},
			)
		}
		Expect(rec.Snapshot()).To(ConsistOf(
			SatisfyAll(
				HaveField("Key", next.Key),
				HaveField("Actions", Equal([]user.Action{
					set("root_user", true),
					set("role", owner),
					set("disabled", false),
				})),
			),
			SatisfyAll(
				HaveField("Key", prev.Key),
				HaveField("Actions", Equal([]user.Action{set("root_user", false)})),
			),
		))
	})
	It("Should demote every stale root", func(ctx SpecContext) {
		provision(ctx, "root-bootstrap", "synnax-password")
		createUser(ctx, "stale1", true)
		createUser(ctx, "stale2", true)
		Expect(rootUsers(ctx)).To(HaveLen(3))
		provision(ctx, "fresh", "fourth-password-4")
		Expect(findUser(ctx, "stale1").RootUser).To(BeFalse())
		Expect(findUser(ctx, "stale2").RootUser).To(BeFalse())
		Expect(findUser(ctx, "fresh").RootUser).To(BeTrue())
		Expect(rootUsers(ctx)).To(HaveLen(1))
	})
	It("Should promote the owner of the password, not a user with the name", func(
		ctx SpecContext,
	) {
		provision(ctx, "old-root", "synnax-password")
		var decoy, owner user.User
		Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			decoy, err = svc.NewWriter(tx).
				Create(ctx, user.User{Name: "delta", Role: member})
			return err
		})).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			owner, err = svc.NewWriter(tx).
				Create(ctx, user.User{Name: "owner", Role: member})
			return err
		})).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return passwordSvc.NewWriter(tx).
				Set(
					ctx,
					owner.ResourceID(),
					"delta",
					hash(ctx, passwordSvc, "first-password-1"),
				)
		})).To(Succeed())
		root := provision(ctx, "delta", "first-password-1")
		Expect(root.Key).To(Equal(owner.Key))
		Expect(root.Key).ToNot(Equal(decoy.Key))
	})
	It("Should create a root user when no password holds the username", func(
		ctx SpecContext,
	) {
		var other user.User
		Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			other, err = svc.NewWriter(tx).
				Create(ctx, user.User{Name: "orphan", Role: member})
			return err
		})).To(Succeed())
		root := provision(ctx, "orphan", "synnax-password")
		Expect(root.Key).ToNot(Equal(other.Key))
		Expect(MustSucceed(logIn(ctx, "orphan", "synnax-password")).Subject).
			To(Equal(root.ResourceID()))
	})
})
