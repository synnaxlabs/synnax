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
	"crypto/mldsa"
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

	// newSeed runs the key command and returns the seed and its public key.
	newSeed := func() (string, *mldsa.PublicKey) {
		GinkgoHelper()
		Expect(run("key")).To(Succeed())
		seed := strings.TrimSpace(stdout.String())
		pub, ok := strings.CutPrefix(strings.TrimSpace(stderr.String()), "public key: ")
		Expect(ok).To(BeTrue())
		stdout.Reset()
		stderr.Reset()
		return seed, MustSucceed(mldsa.NewPublicKey(
			mldsa.MLDSA87(),
			MustSucceed(base64.StdEncoding.DecodeString(pub)),
		))
	}

	Describe("key", func() {
		It("Should write a seed and the public key of its ML-DSA-87 key", func() {
			seed, pub := newSeed()
			raw := MustSucceed(base64.StdEncoding.DecodeString(seed))
			Expect(raw).To(HaveLen(mldsa.PrivateKeySize))
			priv := MustSucceed(mldsa.NewPrivateKey(mldsa.MLDSA87(), raw))
			Expect(priv.PublicKey().Equal(pub)).To(BeTrue())
		})

		It("Should write a new seed each time", func() {
			first, _ := newSeed()
			second, _ := newSeed()
			Expect(first).ToNot(Equal(second))
		})
	})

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

		It("Should sign a file with the seed of the environment", func() {
			env["RELEASE_ML_DSA_KEY"] = seed
			Expect(run("sign", "-kid", "1", "-version", "0.63.0", path)).To(Succeed())
			Expect(stdout.String()).To(HaveSuffix("\n"))
			Expect(strings.Count(stdout.String(), "\n")).To(Equal(1))
			Expect(pkgrelease.VerifyStatement(
				keys,
				stdout.Bytes(),
				statement,
			)).To(Succeed())
			Expect(stdout.String() + stderr.String()).ToNot(ContainSubstring(seed))
		})

		It("Should read the seed from stdin when the environment has none", func() {
			stdin = seed + "\n"
			Expect(run("sign", "-kid", "1", "-version", "0.63.0", path)).To(Succeed())
			Expect(pkgrelease.VerifyStatement(
				keys,
				stdout.Bytes(),
				statement,
			)).To(Succeed())
		})

		It("Should sign under the name of the file in its release", func() {
			env["RELEASE_ML_DSA_KEY"] = seed
			Expect(run(
				"sign",
				"-kid", "1",
				"-version", "0.63.0-2",
				"-name", "Synnax_0.63.0_x64-setup.exe",
				path,
			)).To(Succeed())
			statement.File = "Synnax_0.63.0_x64-setup.exe"
			statement.Version = "0.63.0-2"
			Expect(pkgrelease.VerifyStatement(
				keys,
				stdout.Bytes(),
				statement,
			)).To(Succeed())
		})

		It("Should fail with no seed", func() {
			Expect(run("sign", "-kid", "1", "-version", "0.63.0", path)).
				To(MatchError(ContainSubstring("set RELEASE_ML_DSA_KEY")))
			Expect(stdout.String()).To(BeEmpty())
		})

		DescribeTable(
			"Should reject a seed that is not 32 bytes in base64",
			func(text string) {
				env["RELEASE_ML_DSA_KEY"] = text
				Expect(run("sign", "-kid", "1", "-version", "0.63.0", path)).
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
				"sign",
				"-kid", "1",
				"-version", "0.63.0",
				path+"-missing",
			)).To(MatchError(os.ErrNotExist))
		})

		DescribeTable(
			"Should reject incomplete arguments",
			func(args ...string) {
				env["RELEASE_ML_DSA_KEY"] = seed
				Expect(run(append([]string{"sign"}, args...)...)).
					To(MatchError(validate.ErrValidation))
				Expect(stdout.String()).To(BeEmpty())
			},
			Entry("no kid", "-version", "0.63.0", "file"),
			Entry("no version", "-kid", "1", "file"),
			Entry("no file", "-kid", "1", "-version", "0.63.0"),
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

	DescribeTable(
		"Should print the usage for an unknown command",
		func(args ...string) {
			Expect(run(args...)).To(MatchError(validate.ErrValidation))
			Expect(stderr.String()).To(ContainSubstring("Usage:"))
		},
		Entry("no command"),
		Entry("unknown command", "verify"),
	)
})
