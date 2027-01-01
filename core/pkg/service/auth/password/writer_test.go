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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/union"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Writer", func() {
	var (
		svc   *password.Service
		alice resource.ID
		name  string
	)
	BeforeEach(func(ctx SpecContext) {
		svc = MustOpen(password.OpenService(ctx, password.ServiceConfig{
			Cipher:     aead,
			DB:         db,
			WeakHashes: new(true),
		}))
		alice = subject()
		name = uuid.New().String()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).
				Set(ctx, alice, name, hash(ctx, svc, "synnax-password"))
		})).
			To(Succeed())
	})
	retrieve := func(ctx SpecContext, subject resource.ID) password.Password {
		GinkgoHelper()
		var p password.Password
		Expect(svc.NewRetrieve().Where(password.MatchSubjects(subject)).Entry(&p).
			Exec(ctx, db)).To(Succeed())
		return p
	}
	setHash := func(ctx SpecContext, subject resource.ID, h password.Hash) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).SetHash(ctx, subject, h)
		})
	}
	apply := func(ctx SpecContext, key password.Key, acts ...password.Action) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Apply(ctx, key, acts...)
		})
	}
	setUsername := func(username string) password.Action {
		return password.NewSetUsernameAction(
			password.SetUsernamePayload{Username: username},
		)
	}
	Describe("Set", func() {
		It("Should store one password per subject", func(ctx SpecContext) {
			p := retrieve(ctx, alice)
			Expect(p.Username).To(Equal(name))
			Expect(p.Created).ToNot(BeZero())
			Expect(open(p)).To(HavePrefix("$pbkdf2-sha512$"))
		})
		It(
			"Should replace the subject's password and keep its key",
			func(ctx SpecContext) {
				before := retrieve(ctx, alice)
				renamed := uuid.New().String()
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).
						Set(ctx, alice, renamed, hash(ctx, svc, "changed-password"))
				})).
					To(Succeed())
				after := retrieve(ctx, alice)
				Expect(after.Key).To(Equal(before.Key))
				Expect(after.Username).To(Equal(renamed))
				Expect(after.Hash).ToNot(Equal(before.Hash))
				Expect(svc.NewRetrieve().Where(password.MatchSubjects(alice)).
					Count(ctx, db)).To(Equal(1))
				MustSucceed(svc.Authenticate(ctx, proof(renamed, "changed-password")))
				Expect(svc.Authenticate(ctx, proof(name, "synnax-password"))).Error().
					To(MatchError(auth.ErrInvalidCredentials))
			},
		)
		It("Should reject a username another subject holds", func(ctx SpecContext) {
			other := subject()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).
					Set(ctx, other, name, hash(ctx, svc, "synnax-password"))
			})).
				To(MatchError(auth.ErrRepeatedUsername))
		})
		It("Should give a new username to one of two concurrent sets", func(
			ctx SpecContext,
		) {
			claimed := uuid.New().String()
			h := hash(ctx, svc, "synnax-password")
			type result struct{ err error }
			results := make(chan result, 2)
			for range 2 {
				s := subject()
				go func() {
					results <- result{db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).Set(ctx, s, claimed, h)
					})}
				}()
			}
			errs := make([]error, 2)
			for i := range errs {
				var r result
				Eventually(results).Should(Receive(&r))
				errs[i] = r.err
			}
			Expect(errs).To(ConsistOf(
				BeNil(),
				MatchError(auth.ErrRepeatedUsername),
			))
			Expect(svc.NewRetrieve().Where(password.MatchUsernames(claimed)).
				Count(ctx, db)).To(Equal(1))
		})
		It("Should reject an empty username", func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).
					Set(ctx, alice, "", hash(ctx, svc, "synnax-password"))
			})).
				To(MatchError(ContainSubstring("username: required")))
		})
		It("Should refuse a hash proven against a password that changed", func(
			ctx SpecContext,
		) {
			stale := MustSucceed(svc.HashProven(
				ctx,
				auth.PasswordProof{Username: name, Password: "synnax-password"},
				"the-new-password",
			))
			Expect(
				setHash(ctx, alice, hash(ctx, svc, "changed-password")),
			).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Set(ctx, alice, name, stale)
			})).
				To(MatchError(auth.ErrInvalidCredentials))
			MustSucceed(svc.Authenticate(ctx, proof(name, "changed-password")))
		})
	})
	Describe("SetHash", func() {
		It("Should replace the hash and keep the username", func(ctx SpecContext) {
			before := retrieve(ctx, alice)
			Expect(
				setHash(ctx, alice, hash(ctx, svc, "changed-password")),
			).To(Succeed())
			after := retrieve(ctx, alice)
			Expect(after.Key).To(Equal(before.Key))
			Expect(after.Username).To(Equal(name))
			Expect(after.Hash).ToNot(Equal(before.Hash))
			MustSucceed(svc.Authenticate(ctx, proof(name, "changed-password")))
			Expect(svc.Authenticate(ctx, proof(name, "synnax-password"))).Error().
				To(MatchError(auth.ErrInvalidCredentials))
		})
		It("Should refuse a hash proven against a password that changed", func(
			ctx SpecContext,
		) {
			stale := MustSucceed(svc.HashProven(
				ctx,
				auth.PasswordProof{Username: name, Password: "synnax-password"},
				"the-new-password",
			))
			Expect(
				setHash(ctx, alice, hash(ctx, svc, "changed-password")),
			).To(Succeed())
			Expect(setHash(ctx, alice, stale)).
				To(MatchError(auth.ErrInvalidCredentials))
			MustSucceed(svc.Authenticate(ctx, proof(name, "changed-password")))
		})
		It(
			"Should return not found for a subject without a password",
			func(ctx SpecContext) {
				Expect(setHash(ctx, subject(), hash(ctx, svc, "changed-password"))).
					To(MatchError(query.ErrNotFound))
			},
		)
	})
	Describe("ClearHashes", func() {
		clearHashes := func(ctx SpecContext) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).ClearHashes(ctx)
			})).To(Succeed())
		}
		It("Should clear the hash and keep the record", func(ctx SpecContext) {
			before := retrieve(ctx, alice)
			clearHashes(ctx)
			after := retrieve(ctx, alice)
			Expect(after.Hash).To(BeEmpty())
			Expect(after.Key).To(Equal(before.Key))
			Expect(after.Subject).To(Equal(alice))
			Expect(after.Username).To(Equal(name))
			Expect(after.Created).To(BeNumerically(">", before.Created))
		})
		It("Should stop the old password from logging in", func(ctx SpecContext) {
			clearHashes(ctx)
			Expect(svc.Authenticate(ctx, proof(name, "synnax-password"))).Error().
				To(MatchError(auth.ErrInvalidCredentials))
		})
		It("Should log in once the password is set again", func(ctx SpecContext) {
			clearHashes(ctx)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).
					Set(ctx, alice, name, hash(ctx, svc, "changed-password"))
			})).To(Succeed())
			Expect(svc.Authenticate(ctx, proof(name, "changed-password"))).Error().
				ToNot(HaveOccurred())
		})
	})
	Describe("Apply", func() {
		It("Should change the username and keep the hash", func(ctx SpecContext) {
			before := retrieve(ctx, alice)
			renamed := uuid.New().String()
			Expect(apply(ctx, before.Key, setUsername(renamed))).To(Succeed())
			after := retrieve(ctx, alice)
			Expect(after.Username).To(Equal(renamed))
			Expect(after.Hash).To(Equal(before.Hash))
			Expect(after.Created).To(Equal(before.Created))
			MustSucceed(svc.Authenticate(ctx, proof(renamed, "synnax-password")))
			Expect(svc.Authenticate(ctx, proof(name, "synnax-password"))).Error().
				To(MatchError(auth.ErrInvalidCredentials))
		})
		It("Should apply the actions in order", func(ctx SpecContext) {
			key := retrieve(ctx, alice).Key
			last := uuid.New().String()
			Expect(apply(
				ctx,
				key,
				setUsername(uuid.New().String()),
				setUsername(last),
			)).To(Succeed())
			Expect(retrieve(ctx, alice).Username).To(Equal(last))
		})
		It("Should allow the username the password holds", func(ctx SpecContext) {
			Expect(apply(ctx, retrieve(ctx, alice).Key, setUsername(name))).
				To(Succeed())
		})
		It("Should reject an empty username", func(ctx SpecContext) {
			Expect(apply(ctx, retrieve(ctx, alice).Key, setUsername(""))).
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("username: required")),
				))
			Expect(retrieve(ctx, alice).Username).To(Equal(name))
		})
		It("Should reject a username another subject holds", func(ctx SpecContext) {
			bob := subject()
			taken := uuid.New().String()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).
					Set(ctx, bob, taken, hash(ctx, svc, "synnax-password"))
			})).
				To(Succeed())
			Expect(apply(ctx, retrieve(ctx, alice).Key, setUsername(taken))).
				To(MatchError(auth.ErrRepeatedUsername))
			Expect(retrieve(ctx, alice).Username).To(Equal(name))
		})
		It("Should reject an unknown action", func(ctx SpecContext) {
			Expect(apply(
				ctx,
				retrieve(ctx, alice).Key,
				password.Action{Type: "unknown"},
			)).To(MatchError(union.ErrUnknownVariant))
		})
		It("Should return not found for a key without a password", func(
			ctx SpecContext,
		) {
			Expect(apply(ctx, uuid.New(), setUsername(uuid.New().String()))).
				To(MatchError(query.ErrNotFound))
		})
	})
	Describe("Set", func() {
		It("Should refuse a subject that does not exist", func(ctx SpecContext) {
			missing := resource.ID{Type: resource.TypeUser, Key: uuid.New().String()}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).
					Set(
						ctx,
						missing,
						uuid.New().String(),
						hash(ctx, svc, "synnax-password"),
					)
			})).To(
				MatchError(
					ContainSubstring(
						"subject: user " + missing.Key + " does not exist",
					),
				),
			)
		})
	})
})
