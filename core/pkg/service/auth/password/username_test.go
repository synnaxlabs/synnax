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
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Username", func() {
	var (
		svc *password.Service
		// id makes each username of a spec unique in the shared DB.
		id string
	)
	BeforeEach(func(ctx SpecContext) {
		svc = MustOpen(password.OpenService(ctx, password.ServiceConfig{
			Cipher:     aead,
			DB:         db,
			WeakHashes: new(true),
		}))
		id = uuid.New().String()
	})
	set := func(ctx SpecContext, subject resource.ID, username string) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).
				Set(ctx, subject, username, hash(ctx, svc, "synnax-password"))
		})
	}
	rename := func(ctx SpecContext, subject resource.ID, username string) error {
		GinkgoHelper()
		var p password.Password
		Expect(svc.NewRetrieve().Where(password.MatchSubjects(subject)).Entry(&p).
			Exec(ctx, db)).To(Succeed())
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Apply(ctx, p.Key, password.NewSetUsernameAction(
				password.SetUsernamePayload{Username: username},
			))
		})
	}
	stored := func(ctx SpecContext, subject resource.ID) string {
		GinkgoHelper()
		var p password.Password
		Expect(svc.NewRetrieve().Where(password.MatchSubjects(subject)).Entry(&p).
			Exec(ctx, db)).To(Succeed())
		return p.Username
	}
	DescribeTable(
		"Should refuse a username that breaks the rule",
		func(ctx SpecContext, username, msg string) {
			Expect(set(ctx, subject(), username)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("username: ")),
				MatchError(ContainSubstring(msg)),
			))
			alice := subject()
			Expect(set(ctx, alice, uuid.New().String())).To(Succeed())
			Expect(rename(ctx, alice, username)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("username: ")),
				MatchError(ContainSubstring(msg)),
			))
		},
		Entry("with a space", "ali ce", "must not contain spaces"),
		Entry("with a tab", "alice\t", "must not contain spaces"),
		Entry("with a control character", "ali\x07ce", "must not contain spaces"),
		Entry("with a zero-width space", "ali\u200bce", "must not contain spaces"),
		Entry("over 64 characters", strings.Repeat("é", 65), "at most 64 characters"),
		Entry(
			"over 64 characters as given",
			strings.Repeat("e\u0301", 33),
			"at most 64 characters",
		),
	)
	It("Should accept a username of 64 characters", func(ctx SpecContext) {
		username := strings.Repeat("é", 28) + id
		Expect(set(ctx, subject(), username)).To(Succeed())
	})
	It("Should accept 64 characters with one outside the BMP", func(ctx SpecContext) {
		username := "\U00020000" + strings.Repeat("a", 27) + id
		Expect(set(ctx, subject(), username)).To(Succeed())
	})
	It("Should refuse an empty username", func(ctx SpecContext) {
		Expect(set(ctx, subject(), "")).
			To(MatchError(ContainSubstring("username: required")))
	})
	It("Should store the username with its case", func(ctx SpecContext) {
		alice := subject()
		Expect(set(ctx, alice, "Alice-"+id)).To(Succeed())
		Expect(stored(ctx, alice)).To(Equal("Alice-" + id))
	})
	Describe("Case", func() {
		var alice resource.ID
		BeforeEach(func(ctx SpecContext) {
			alice = subject()
			Expect(set(ctx, alice, "Alice-"+id)).To(Succeed())
		})
		It("Should refuse a username that differs only in case", func(ctx SpecContext) {
			Expect(set(ctx, subject(), "alice-"+id)).
				To(MatchError(auth.ErrRepeatedUsername))
			bob := subject()
			Expect(set(ctx, bob, uuid.New().String())).To(Succeed())
			Expect(rename(ctx, bob, "ALICE-"+id)).
				To(MatchError(auth.ErrRepeatedUsername))
		})
		It("Should let a user change the case of their username", func(
			ctx SpecContext,
		) {
			Expect(rename(ctx, alice, "alice-"+id)).To(Succeed())
			Expect(stored(ctx, alice)).To(Equal("alice-" + id))
		})
		It("Should log in with a username in another case", func(ctx SpecContext) {
			identity := MustSucceed(
				svc.Authenticate(ctx, proof("ALICE-"+id, "synnax-password")),
			)
			Expect(identity.Subject).To(Equal(alice))
		})
	})
	DescribeTable(
		"SameUsername",
		func(a, b string, same bool) {
			Expect(password.SameUsername(a, b)).To(Equal(same))
		},
		Entry("equal", "alice", "alice", true),
		Entry("another case", "Alice", "ALICE", true),
		Entry("different", "alice", "bob", false),
		Entry("equal and refused by the rule", "al ice", "al ice", true),
		Entry("another case and refused by the rule", "al ice", "AL ICE", false),
	)
	DescribeTable(
		"FoldUsername",
		func(name, key string) {
			Expect(password.FoldUsername(name)).To(Equal(key))
		},
		Entry("another case", "ALICE", "alice"),
		Entry("full-width letters", "\uff21lice", "alice"),
		Entry("a decomposed accent", "Rene\u0301", "ren\u00e9"),
		Entry("empty for a name the rule refuses", "al ice", ""),
	)
	Describe("Find", func() {
		It("Should find a password by its exact username", func(ctx SpecContext) {
			alice := subject()
			Expect(set(ctx, alice, "Alice-"+id)).To(Succeed())
			Expect(MustSucceed(svc.Find(ctx, db, "Alice-"+id)).Subject).To(Equal(alice))
			Expect(MustSucceed(svc.Find(ctx, db, "aLICE-"+id)).Subject).To(Equal(alice))
		})
		It("Should return not found for an unknown username", func(ctx SpecContext) {
			Expect(svc.Find(ctx, db, "nobody-"+id)).Error().
				To(MatchError(query.ErrNotFound))
			Expect(svc.Find(ctx, db, "no body")).Error().
				To(MatchError(query.ErrNotFound))
		})
		It("Should return not found when two usernames match only in case", func(
			ctx SpecContext,
		) {
			createHash(ctx, db, subject(), "Dave-"+id, pbkdf2SHA256("p"))
			createHash(ctx, db, subject(), "dave-"+id, pbkdf2SHA256("p"))
			Expect(svc.Find(ctx, db, "DAVE-"+id)).Error().
				To(MatchError(query.ErrNotFound))
		})
	})
	Describe("Stored before the rule", func() {
		It("Should log in with a username the rule refuses", func(ctx SpecContext) {
			bob := subject()
			legacy := "bob " + id
			createHash(ctx, db, bob, legacy, pbkdf2SHA256("p"))
			identity := MustSucceed(svc.Authenticate(ctx, proof(legacy, "p")))
			Expect(identity.Subject).To(Equal(bob))
			Expect(set(ctx, bob, legacy)).To(Succeed())
			Expect(svc.Authenticate(ctx, proof("BOB "+id, "p"))).Error().
				To(MatchError(auth.ErrInvalidCredentials))
		})
		It(
			"Should log in with an exact match when two usernames differ only in case",
			func(ctx SpecContext) {
				upper, lower := subject(), subject()
				createHash(ctx, db, upper, "Carol-"+id, pbkdf2SHA256("upper"))
				createHash(ctx, db, lower, "carol-"+id, pbkdf2SHA256("lower"))
				Expect(MustSucceed(
					svc.Authenticate(ctx, proof("Carol-"+id, "upper")),
				).Subject).To(Equal(upper))
				Expect(MustSucceed(
					svc.Authenticate(ctx, proof("carol-"+id, "lower")),
				).Subject).To(Equal(lower))
				Expect(svc.Authenticate(ctx, proof("CAROL-"+id, "lower"))).Error().
					To(MatchError(auth.ErrInvalidCredentials))
			},
		)
	})
})
