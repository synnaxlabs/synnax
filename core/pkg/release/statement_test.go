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
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha512"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/release"
	"github.com/synnaxlabs/synnax/pkg/release/testutil"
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

		It("Should sign a release statement with Ed25519", func() {
			pub, key := MustSucceed2(ed25519.GenerateKey(rand.Reader))
			text := MustSucceed(release.Sign(key, "1", statement))
			parts := strings.Split(text, ".")
			Expect(parts).To(HaveLen(3))
			Expect(rawURL.DecodeString(parts[0])).To(BeEquivalentTo(
				`{"alg":"Ed25519","kid":"1","typ":"synnax-release"}`,
			))
			Expect(rawURL.DecodeString(parts[1])).To(BeEquivalentTo(
				payloadOf(statement),
			))
			Expect(ed25519.Verify(
				pub,
				[]byte(parts[0]+"."+parts[1]),
				MustSucceed(rawURL.DecodeString(parts[2])),
			)).To(BeTrue())
		})

		DescribeTable(
			"Should reject a key of another algorithm",
			func(key func() crypto.Signer) {
				Expect(release.Sign(key(), "1", statement)).Error().
					To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(
							"needs an ML-DSA-87 or Ed25519 key",
						)),
					))
			},
			Entry("ML-DSA-44", func() crypto.Signer {
				return MustSucceed(mldsa.GenerateKey(mldsa.MLDSA44()))
			}),
			Entry("ECDSA", func() crypto.Signer {
				return MustSucceed(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
			}),
		)
	})

	Describe("Download", func() {
		// verify downloads the Linux Core 0.63.0, which holds "core", with a valid
		// Ed25519 signature and the ML-DSA signature file text, and checks the
		// statements in it against keys.
		verify := func(keys map[string]*mldsa.PublicKey, text []byte) error {
			GinkgoHelper()
			dir := GinkgoT().TempDir()
			files := filepath.Join(dir, "files", "core", "v0.63.0")
			Expect(os.MkdirAll(files, 0o755)).To(Succeed())
			signer := testutil.NewSigner()
			for name, data := range map[string][]byte{
				statement.File: []byte("core"),
				statement.File + ".ed25519": signer.SignEd25519(
					"1",
					statement.File,
					statement.Version,
					[]byte("core"),
				),
				statement.File + ".mldsa": text,
			} {
				Expect(os.WriteFile(filepath.Join(files, name), data, 0o644)).
					To(Succeed())
			}
			server := httptest.NewServer(
				http.FileServer(http.Dir(filepath.Join(dir, "files"))),
			)
			DeferCleanup(server.Close)
			cfg := release.DefaultConfig
			cfg.URL = server.URL
			cfg.Ed25519Keys = map[string]string{"1": signer.Ed25519Key}
			cfg.MLDSAKeys = make(map[string]string, len(keys))
			for kid, key := range keys {
				cfg.MLDSAKeys[kid] = base64.StdEncoding.EncodeToString(key.Bytes())
			}
			return release.Download(
				context.Background(),
				cfg,
				release.File{
					Product:  release.Core,
					Version:  "0.63.0",
					Platform: release.Linux,
				},
				filepath.Join(dir, "dst"),
			)
		}

		It("Should accept a statement signed with a trusted key", func() {
			Expect(verify(keys, sign(priv, "1", statement))).To(Succeed())
		})

		It("Should accept a statement that ends in a newline", func() {
			text := append(sign(priv, "1", statement), '\r', '\n')
			Expect(verify(keys, text)).To(Succeed())
		})

		It("Should reject a statement with a changed signature", func() {
			text := sign(priv, "1", statement)
			parts := strings.Split(string(text), ".")
			sig := MustSucceed(rawURL.DecodeString(parts[2]))
			sig[0] ^= 1
			parts[2] = rawURL.EncodeToString(sig)
			Expect(
				verify(keys, []byte(strings.Join(parts, "."))),
			).To(MatchError(release.ErrSignature))
		})

		It("Should reject a statement signed with another key", func() {
			Expect(
				verify(keys, sign(other, "1", statement)),
			).To(MatchError(release.ErrSignature))
		})

		It("Should skip a statement whose key ID it does not trust", func() {
			keys["2"] = other.PublicKey()
			delete(keys, "1")
			Expect(
				verify(keys, sign(priv, "1", statement)),
			).To(MatchError(release.ErrSignature))
		})

		DescribeTable(
			"Should reject a statement of another file",
			func(change func(*release.Statement)) {
				signed := statement
				change(&signed)
				Expect(verify(keys, sign(priv, "1", signed))).
					To(MatchError(release.ErrSignature))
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
				Expect(
					verify(keys, []byte(signRaw(priv, header(), payload()))),
				).To(MatchError(release.ErrSignature))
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
				Expect(verify(keys, []byte(text))).
					To(MatchError(release.ErrSignature))
			},
			Entry("empty", ""),
			Entry("two parts", "a.b"),
			Entry("parts that are not base64url", "*.*.*"),
		)

		It("Should reject a signature that is not base64url", func() {
			parts := strings.Split(string(sign(priv, "1", statement)), ".")
			parts[2] = "*"
			Expect(
				verify(keys, []byte(strings.Join(parts, "."))),
			).To(MatchError(release.ErrSignature))
		})

		Describe("Rotation", func() {
			var text []byte
			BeforeEach(func() {
				text = append(sign(other, "2", statement), '\n')
				text = append(text, sign(priv, "1", statement)...)
			})

			It("Should accept one trusted statement among several", func() {
				Expect(verify(keys, text)).To(Succeed())
			})

			It("Should accept each key that it trusts", func() {
				Expect(
					verify(map[string]*mldsa.PublicKey{"2": other.PublicKey()}, text),
				).To(Succeed())
			})

			It("Should skip a line that is not a statement", func() {
				text = append([]byte("not a statement\n\n"), text...)
				Expect(verify(keys, text)).To(Succeed())
			})
		})
	})
})

// payloadOf returns the payload JSON of s, as Sign writes it.
func payloadOf(s release.Statement) string {
	return `{"file":"` + s.File + `","version":"` + s.Version + `","sha512":"` +
		rawURL.EncodeToString(s.SHA512[:]) + `"}`
}
