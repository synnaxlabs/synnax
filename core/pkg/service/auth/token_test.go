// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package auth_test

import (
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Token", func() {
	It("Should round trip a key and the hash of its secret", func() {
		key := uuid.New()
		token, hash := MustSucceed2(auth.NewToken("syk_", key))
		Expect(token).To(HavePrefix("syk_"))
		parsedKey, secret := MustSucceed2(auth.ParseToken("syk_", token))
		Expect(parsedKey).To(Equal(key))
		Expect(auth.HashSecret(secret)).To(Equal(hash))
	})
	It("Should hash a secret with SHA-384 after a tag byte", func() {
		secret := []byte("secret")
		sum := sha512.Sum384(secret)
		hash := auth.HashSecret(secret)
		Expect(hash).To(HaveLen(1 + sha512.Size384))
		Expect(hash[1:]).To(Equal(sum[:]))
	})
	Describe("MatchSecret", func() {
		secret := []byte("secret")
		legacy := sha256.Sum256(secret)
		DescribeTable(
			"Should check a secret against its hash",
			func(hash []byte, secret string, match, stale bool) {
				gotMatch, gotStale := auth.MatchSecret(hash, []byte(secret))
				Expect(gotMatch).To(Equal(match))
				Expect(gotStale).To(Equal(stale))
			},
			Entry("SHA-384", auth.HashSecret(secret), "secret", true, false),
			Entry(
				"wrong secret for SHA-384",
				auth.HashSecret(secret),
				"wrong",
				false,
				false,
			),
			Entry("SHA-256 from an earlier release", legacy[:], "secret", true, true),
			Entry("wrong secret for SHA-256", legacy[:], "wrong", false, true),
			Entry("untagged SHA-384", func() []byte {
				sum := sha512.Sum384(secret)
				return sum[:]
			}(), "secret", false, false),
			Entry("empty hash", []byte{}, "secret", false, false),
		)
	})
	It("Should make a different secret every time", func() {
		key := uuid.New()
		a, aHash := MustSucceed2(auth.NewToken("sys_", key))
		b, bHash := MustSucceed2(auth.NewToken("sys_", key))
		Expect(a).ToNot(Equal(b))
		Expect(aHash).ToNot(Equal(bHash))
	})
	DescribeTable("Should reject a malformed token", func(token string) {
		Expect(auth.ParseToken("syk_", token)).Error().
			To(MatchError(auth.ErrInvalidToken))
	},
		Entry("wrong prefix", func() string {
			token, _ := MustSucceed2(auth.NewToken("sys_", uuid.New()))
			return token
		}()),
		Entry("invalid encoding", "syk_!!!"),
		Entry(
			"wrong decoded length",
			"syk_"+base64.RawURLEncoding.EncodeToString([]byte("short")),
		),
		Entry("empty", ""),
		Entry("prefix only", "syk_"),
	)
})
