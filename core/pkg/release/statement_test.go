// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package release_test

import (
	"crypto/mldsa"
	"crypto/sha512"
	"encoding/base64"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/release"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var rawURL = base64.RawURLEncoding

// signRaw signs the given header and payload JSON with priv, as Sign does, so a spec
// can sign a statement that Sign would not write.
func signRaw(priv *mldsa.PrivateKey, header, payload string) string {
	GinkgoHelper()
	input := rawURL.EncodeToString([]byte(header)) + "." +
		rawURL.EncodeToString([]byte(payload))
	sig := MustSucceed(priv.Sign(nil, []byte(input), nil))
	return input + "." + rawURL.EncodeToString(sig)
}

var _ = Describe("Statement", func() {
	var (
		priv, other *mldsa.PrivateKey
		keys        map[string]*mldsa.PublicKey
		statement   release.Statement
	)
	BeforeEach(func() {
		priv = MustSucceed(mldsa.GenerateKey(mldsa.MLDSA87()))
		other = MustSucceed(mldsa.GenerateKey(mldsa.MLDSA87()))
		keys = map[string]*mldsa.PublicKey{"1": priv.PublicKey()}
		statement = release.Statement{
			File:    "synnax-v0.63.0-linux",
			Version: "0.63.0",
			SHA512:  sha512.Sum512([]byte("core")),
		}
	})

	sign := func(priv *mldsa.PrivateKey, kid string, s release.Statement) []byte {
		GinkgoHelper()
		return []byte(MustSucceed(release.Sign(priv, kid, s)))
	}

	Describe("Sign", func() {
		It("Should write the header and payload of a release statement", func() {
			parts := strings.Split(string(sign(priv, "1", statement)), ".")
			Expect(parts).To(HaveLen(3))
			Expect(rawURL.DecodeString(parts[0])).To(BeEquivalentTo(
				`{"alg":"ML-DSA-87","kid":"1","typ":"synnax-release"}`,
			))
			hash := rawURL.EncodeToString(statement.SHA512[:])
			Expect(rawURL.DecodeString(parts[1])).To(BeEquivalentTo(
				`{"file":"synnax-v0.63.0-linux","version":"0.63.0","sha512":"` +
					hash + `"}`,
			))
			sig := MustSucceed(rawURL.DecodeString(parts[2]))
			Expect(mldsa.Verify(
				priv.PublicKey(),
				[]byte(parts[0]+"."+parts[1]),
				sig,
				nil,
			)).To(Succeed())
		})

		It("Should reject a key of another parameter set", func() {
			small := MustSucceed(mldsa.GenerateKey(mldsa.MLDSA44()))
			Expect(release.Sign(small, "1", statement)).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("needs an ML-DSA-87 key")),
				))
		})
	})

	Describe("VerifyStatement", func() {
		It("Should accept a statement signed with a trusted key", func() {
			Expect(release.VerifyStatement(
				keys,
				sign(priv, "1", statement),
				statement,
			)).To(Succeed())
		})

		It("Should accept a statement that ends in a newline", func() {
			text := append(sign(priv, "1", statement), '\r', '\n')
			Expect(release.VerifyStatement(keys, text, statement)).To(Succeed())
		})

		It("Should reject a statement with a changed signature", func() {
			text := sign(priv, "1", statement)
			parts := strings.Split(string(text), ".")
			sig := MustSucceed(rawURL.DecodeString(parts[2]))
			sig[0] ^= 1
			parts[2] = rawURL.EncodeToString(sig)
			Expect(release.VerifyStatement(
				keys,
				[]byte(strings.Join(parts, ".")),
				statement,
			)).To(MatchError(release.ErrSignature))
		})

		It("Should reject a statement signed with another key", func() {
			Expect(release.VerifyStatement(
				keys,
				sign(other, "1", statement),
				statement,
			)).To(MatchError(release.ErrSignature))
		})

		It("Should skip a statement whose key ID it does not trust", func() {
			keys["2"] = other.PublicKey()
			delete(keys, "1")
			Expect(release.VerifyStatement(
				keys,
				sign(priv, "1", statement),
				statement,
			)).To(MatchError(release.ErrSignature))
		})

		It("Should reject a trusted key of another parameter set", func() {
			small := MustSucceed(mldsa.GenerateKey(mldsa.MLDSA44()))
			keys["1"] = small.PublicKey()
			Expect(release.VerifyStatement(
				keys,
				sign(priv, "1", statement),
				statement,
			)).To(MatchError(release.ErrSignature))
		})

		DescribeTable(
			"Should reject a statement of another file",
			func(change func(*release.Statement)) {
				want := statement
				change(&want)
				Expect(release.VerifyStatement(
					keys,
					sign(priv, "1", statement),
					want,
				)).To(MatchError(release.ErrSignature))
			},
			Entry("with another name", func(s *release.Statement) {
				s.File = "synnax-driver-v0.63.0-linux"
			}),
			Entry("with another version", func(s *release.Statement) {
				s.Version = "0.63.1"
			}),
			Entry("with another hash", func(s *release.Statement) {
				s.SHA512 = sha512.Sum512([]byte("changed core"))
			}),
		)

		DescribeTable(
			"Should reject a signed statement that Sign does not write",
			func(header, payload func() string) {
				Expect(release.VerifyStatement(
					keys,
					[]byte(signRaw(priv, header(), payload())),
					statement,
				)).To(MatchError(release.ErrSignature))
			},
			Entry(
				"with another algorithm",
				func() string { return `{"alg":"ML-DSA-44","kid":"1","typ":"synnax-release"}` },
				func() string { return payloadOf(statement) },
			),
			Entry(
				"with another type",
				func() string { return `{"alg":"ML-DSA-87","kid":"1","typ":"JWT"}` },
				func() string { return payloadOf(statement) },
			),
			Entry(
				"with a header that is not JSON",
				func() string { return "header" },
				func() string { return payloadOf(statement) },
			),
			Entry(
				"with a payload that is not JSON",
				func() string { return `{"alg":"ML-DSA-87","kid":"1","typ":"synnax-release"}` },
				func() string { return "payload" },
			),
			Entry(
				"with a hash that is not base64url",
				func() string { return `{"alg":"ML-DSA-87","kid":"1","typ":"synnax-release"}` },
				func() string {
					return `{"file":"synnax-v0.63.0-linux","version":"0.63.0","sha512":"+"}`
				},
			),
		)

		DescribeTable(
			"Should reject text that holds no statement",
			func(text string) {
				Expect(release.VerifyStatement(keys, []byte(text), statement)).
					To(MatchError(release.ErrSignature))
			},
			Entry("empty", ""),
			Entry("two parts", "a.b"),
			Entry("parts that are not base64url", "*.*.*"),
		)

		It("Should reject a signature that is not base64url", func() {
			parts := strings.Split(string(sign(priv, "1", statement)), ".")
			parts[2] = "*"
			Expect(release.VerifyStatement(
				keys,
				[]byte(strings.Join(parts, ".")),
				statement,
			)).To(MatchError(release.ErrSignature))
		})

		Describe("Rotation", func() {
			var text []byte
			BeforeEach(func() {
				text = append(sign(other, "2", statement), '\n')
				text = append(text, sign(priv, "1", statement)...)
			})

			It("Should accept one trusted statement among several", func() {
				Expect(release.VerifyStatement(keys, text, statement)).To(Succeed())
			})

			It("Should accept each key that it trusts", func() {
				Expect(release.VerifyStatement(
					map[string]*mldsa.PublicKey{"2": other.PublicKey()},
					text,
					statement,
				)).To(Succeed())
			})

			It("Should skip a line that is not a statement", func() {
				text = append([]byte("not a statement\n\n"), text...)
				Expect(release.VerifyStatement(keys, text, statement)).To(Succeed())
			})
		})
	})
})

// payloadOf returns the payload JSON of s, as Sign writes it.
func payloadOf(s release.Statement) string {
	return `{"file":"` + s.File + `","version":"` + s.Version + `","sha512":"` +
		rawURL.EncodeToString(s.SHA512[:]) + `"}`
}
