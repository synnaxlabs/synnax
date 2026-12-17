// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package password

import (
	. "github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/crypto/bcrypt"
)

// countingHasher counts the hashes it verifies.
type countingHasher struct {
	hasher
	checked *[][]byte
}

func (c countingHasher) verify(hash []byte, plaintext string) error {
	*c.checked = append(*c.checked, hash)
	return c.hasher.verify(hash, plaintext)
}

var _ = Describe("check", func() {
	var (
		s       *Service
		checked [][]byte
	)
	BeforeEach(func() {
		checked = nil
		current, accepted := hashers(false, true)
		counting := countingHasher{hasher: current, checked: &checked}
		s = &Service{
			current:  counting,
			accepted: append([]verifier{counting}, accepted[1:]...),
			dummy:    MustSucceed(current.hash("dummy")),
		}
	})
	creds := func(password string) auth.PasswordProof {
		return auth.PasswordProof{
			Credentials: auth.Credentials{Username: "u", Password: password},
		}
	}

	DescribeTable(
		"Should also check the dummy hash when an earlier hash rejects the password",
		func(stored []byte) {
			gomega.Expect(s.check(stored, creds("wrong"))).Error().
				To(gomega.MatchError(auth.ErrInvalidCredentials))
			gomega.Expect(checked).To(gomega.Equal([][]byte{s.dummy}))
		},
		Entry("Argon2id", []byte(
			"$argon2id$v=19$m=8,t=1,p=1$MDEyMzQ1Njc4OWFiY2RlZg$"+
				"7vkdGmsx5k2sHYMuEsJUrxxp86z2sYVPmA7FY6O6bGQ",
		)),
		Entry(
			"bcrypt",
			MustSucceed(bcrypt.GenerateFromPassword([]byte("p"), bcrypt.MinCost)),
		),
		Entry("an algorithm the service does not accept", []byte("$unknown$hash")),
	)

	It("Should check a current hash once when it rejects the password", func() {
		stored := MustSucceed(s.current.hash("p"))
		gomega.Expect(s.check(stored, creds("wrong"))).Error().
			To(gomega.MatchError(auth.ErrInvalidCredentials))
		gomega.Expect(checked).To(gomega.Equal([][]byte{stored}))
	})

	It("Should not check the dummy hash when an earlier hash matches", func() {
		stored := MustSucceed(bcrypt.GenerateFromPassword([]byte("p"), bcrypt.MinCost))
		gomega.Expect(s.check(stored, creds("p"))).ToNot(gomega.BeNil())
		gomega.Expect(checked).To(gomega.BeEmpty())
	})
})
