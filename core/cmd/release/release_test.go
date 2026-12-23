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
	"bytes"
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha512"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/release"
	pkgrelease "github.com/synnaxlabs/synnax/pkg/release"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Run", func() {
	var (
		stdout, stderr bytes.Buffer
		env            map[string]string
		stdin          string
	)
	BeforeEach(func() {
		stdout.Reset()
		stderr.Reset()
		env = map[string]string{}
		stdin = ""
	})

	run := func(args ...string) error {
		return release.Run(
			args,
			func(key string) string { return env[key] },
			strings.NewReader(stdin),
			&stdout,
			&stderr,
		)
	}

	// newSeed returns the seed of a new ML-DSA-87 key and its public key.
	newSeed := func() (string, *mldsa.PublicKey) {
		GinkgoHelper()
		priv := MustSucceed(mldsa.GenerateKey(mldsa.MLDSA87()))
		return base64.StdEncoding.EncodeToString(priv.Bytes()), priv.PublicKey()
	}

	Describe("sign", func() {
		var (
			path, seed string
			keys       map[string]*mldsa.PublicKey
			statement  pkgrelease.Statement
		)
		BeforeEach(func() {
			path = filepath.Join(GinkgoT().TempDir(), "synnax-v0.63.0-linux")
			Expect(os.WriteFile(path, []byte("core"), 0o600)).To(Succeed())
			var pub *mldsa.PublicKey
			seed, pub = newSeed()
			keys = map[string]*mldsa.PublicKey{"1": pub}
			statement = pkgrelease.Statement{
				File:    "synnax-v0.63.0-linux",
				Version: "0.63.0",
				SHA512:  sha512.Sum512([]byte("core")),
			}
		})

		// expectStatement checks that text is one statement of the statement spec var,
		// signed by the key of kid 1.
		expectStatement := func(text []byte) {
			GinkgoHelper()
			rawURL := base64.RawURLEncoding
			parts := strings.Split(strings.TrimSpace(string(text)), ".")
			Expect(parts).To(HaveLen(3))
			Expect(rawURL.DecodeString(parts[0])).To(BeEquivalentTo(
				`{"alg":"ML-DSA-87","kid":"1","typ":"synnax-release"}`,
			))
			Expect(rawURL.DecodeString(parts[1])).To(BeEquivalentTo(
				`{"file":"` + statement.File + `","version":"` + statement.Version +
					`","sha512":"` + rawURL.EncodeToString(statement.SHA512[:]) + `"}`,
			))
			Expect(mldsa.Verify(
				keys["1"],
				[]byte(parts[0]+"."+parts[1]),
				MustSucceed(rawURL.DecodeString(parts[2])),
				nil,
			)).To(Succeed())
		}

		It("Should sign a file with the seed of the environment", func() {
			env["RELEASE_ML_DSA_KEY"] = seed
			Expect(run("-kid", "1", "-version", "0.63.0", path)).To(Succeed())
			Expect(stdout.String()).To(HaveSuffix("\n"))
			Expect(strings.Count(stdout.String(), "\n")).To(Equal(1))
			expectStatement(stdout.Bytes())
			Expect(stdout.String() + stderr.String()).ToNot(ContainSubstring(seed))
		})

		It("Should read the seed from stdin when the environment has none", func() {
			stdin = seed + "\n"
			Expect(run("-kid", "1", "-version", "0.63.0", path)).To(Succeed())
			expectStatement(stdout.Bytes())
		})

		It("Should sign under the name of the file in its release", func() {
			env["RELEASE_ML_DSA_KEY"] = seed
			Expect(run(
				"-kid", "1",
				"-version", "0.63.0-2",
				"-name", "Synnax_0.63.0_x64-setup.exe",
				path,
			)).To(Succeed())
			statement.File = "Synnax_0.63.0_x64-setup.exe"
			statement.Version = "0.63.0-2"
			expectStatement(stdout.Bytes())
		})

		It("Should fail with no seed", func() {
			Expect(run("-kid", "1", "-version", "0.63.0", path)).
				To(MatchError(ContainSubstring("set RELEASE_ML_DSA_KEY")))
			Expect(stdout.String()).To(BeEmpty())
		})

		DescribeTable(
			"Should reject a seed that is not 32 bytes in base64",
			func(text string) {
				env["RELEASE_ML_DSA_KEY"] = text
				Expect(run("-kid", "1", "-version", "0.63.0", path)).
					To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring("must be 32 bytes")),
						Not(MatchError(ContainSubstring(text))),
					))
			},
			Entry("not base64", "not a seed!"),
			Entry("too short", base64.StdEncoding.EncodeToString(make([]byte, 31))),
		)

		It("Should fail on a file that does not exist", func() {
			env["RELEASE_ML_DSA_KEY"] = seed
			Expect(run(
				"-kid", "1",
				"-version", "0.63.0",
				path+"-missing",
			)).To(MatchError(os.ErrNotExist))
		})

		Describe("Ed25519", func() {
			var pub ed25519.PublicKey
			BeforeEach(func() {
				var key ed25519.PrivateKey
				pub, key = MustSucceed2(ed25519.GenerateKey(rand.Reader))
				seed = base64.StdEncoding.EncodeToString(key.Seed())
			})

			It("Should sign a file with the Ed25519 seed of the environment", func() {
				env["RELEASE_ED25519_KEY"] = seed
				env["RELEASE_ML_DSA_KEY"] = "not a seed"
				Expect(run(
					"-alg", "Ed25519",
					"-kid", "1",
					"-version", "0.63.0",
					path,
				)).To(Succeed())
				rawURL := base64.RawURLEncoding
				parts := strings.Split(strings.TrimSpace(stdout.String()), ".")
				Expect(parts).To(HaveLen(3))
				Expect(rawURL.DecodeString(parts[0])).To(BeEquivalentTo(
					`{"alg":"Ed25519","kid":"1","typ":"synnax-release"}`,
				))
				Expect(ed25519.Verify(
					pub,
					[]byte(parts[0]+"."+parts[1]),
					MustSucceed(rawURL.DecodeString(parts[2])),
				)).To(BeTrue())
				Expect(stdout.String() + stderr.String()).
					ToNot(ContainSubstring(seed))
			})

			It("Should read the Ed25519 seed from stdin", func() {
				stdin = seed + "\n"
				Expect(run(
					"-alg", "Ed25519",
					"-kid", "1",
					"-version", "0.63.0",
					path,
				)).To(Succeed())
				parts := strings.Split(strings.TrimSpace(stdout.String()), ".")
				Expect(parts).To(HaveLen(3))
				Expect(ed25519.Verify(
					pub,
					[]byte(parts[0]+"."+parts[1]),
					MustSucceed(base64.RawURLEncoding.DecodeString(parts[2])),
				)).To(BeTrue())
			})

			DescribeTable(
				"Should reject an Ed25519 seed that is not 32 bytes in base64",
				func(text func() string) {
					env["RELEASE_ED25519_KEY"] = text()
					Expect(run(
						"-alg", "Ed25519",
						"-kid", "1",
						"-version", "0.63.0",
						path,
					)).To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring("must be 32 bytes")),
					))
					Expect(stdout.String()).To(BeEmpty())
				},
				Entry("not base64", func() string { return "not a seed!" }),
				Entry("too short", func() string {
					return base64.StdEncoding.EncodeToString(make([]byte, 31))
				}),
				Entry("a 64-byte private key", func() string {
					_, key := MustSucceed2(ed25519.GenerateKey(rand.Reader))
					return base64.StdEncoding.EncodeToString(key)
				}),
			)

			It("Should fail with no Ed25519 seed", func() {
				env["RELEASE_ML_DSA_KEY"] = seed
				Expect(run(
					"-alg", "Ed25519",
					"-kid", "1",
					"-version", "0.63.0",
					path,
				)).To(MatchError(ContainSubstring("set RELEASE_ED25519_KEY")))
			})
		})

		It("Should reject an unknown algorithm", func() {
			env["RELEASE_ML_DSA_KEY"] = seed
			Expect(run(
				"-alg", "RSA",
				"-kid", "1",
				"-version", "0.63.0",
				path,
			)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("-alg must be")),
			))
			Expect(stdout.String()).To(BeEmpty())
		})

		DescribeTable(
			"Should reject incomplete arguments",
			func(args ...string) {
				env["RELEASE_ML_DSA_KEY"] = seed
				Expect(run(args...)).
					To(MatchError(validate.ErrValidation))
				Expect(stdout.String()).To(BeEmpty())
			},
			Entry("no kid", "-version", "0.63.0", "file"),
			Entry("no version", "-kid", "1", "file"),
			Entry("no file", "-kid", "1", "-version", "0.63.0"),
			Entry("no arguments"),
			Entry("two files", "-kid", "1", "-version", "0.63.0", "a", "b"),
			Entry("unknown flag", "-seed", "x", "file"),
			Entry(
				"version with a v prefix",
				"-kid",
				"1",
				"-version",
				"v0.63.0",
				"file",
			),
		)
	})
})
