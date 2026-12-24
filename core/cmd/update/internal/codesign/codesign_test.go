// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package codesign_test

import (
	"os"
	"path/filepath"
	"runtime"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/update/internal/codesign"
	. "github.com/synnaxlabs/x/testutil"
)

// SYNNAX_TEST_SIGNED_CORE names a Core of a release for this operating system. The
// module holds none, because a Core has some hundred megabytes.
const signedCore = "SYNNAX_TEST_SIGNED_CORE"

var _ = Describe("Check", func() {
	It("Should refuse a binary with no signature of Synnax", func(ctx SpecContext) {
		// macOS gives each binary that Go builds a signature with no identity.
		Expect(codesign.Check(ctx, MustSucceed(os.Executable()))).
			To(MatchError(Not(BeEmpty())))
	})

	It("Should refuse a file that is not a binary", func(ctx SpecContext) {
		path := filepath.Join(GinkgoT().TempDir(), "synnax.exe")
		Expect(os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755)).To(Succeed())
		Expect(codesign.Check(ctx, path)).To(MatchError(Not(BeEmpty())))
	})

	Describe("A signature", func() {
		BeforeEach(func() {
			if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
				Skip("only macOS and Windows check the signature of a program")
			}
		})

		It("Should refuse the signature of another company", func(ctx SpecContext) {
			path, message := "/bin/ls", "failed to satisfy specified code requirement(s)"
			if runtime.GOOS == "windows" {
				path = filepath.Join(os.Getenv("SystemRoot"), "explorer.exe")
				message = "signed it, and not Synnax Labs, Inc."
			}
			Expect(codesign.Check(ctx, path)).
				To(MatchError(ContainSubstring(message)))
		})

		It("Should accept a release, and refuse it after a change", func(
			ctx SpecContext,
		) {
			core := os.Getenv(signedCore)
			if core == "" {
				Skip(signedCore + " names no Core of a release")
			}
			Expect(codesign.Check(ctx, core)).To(Succeed())
			from := MustOpen(os.OpenRoot(filepath.Dir(core)))
			data := MustSucceed(from.ReadFile(filepath.Base(core)))
			data[len(data)/2]++
			dir := GinkgoT().TempDir()
			to := MustOpen(os.OpenRoot(dir))
			Expect(to.WriteFile("synnax.exe", data, 0o755)).To(Succeed())
			Expect(codesign.Check(ctx, filepath.Join(dir, "synnax.exe"))).
				To(MatchError(Not(BeEmpty())))
		})
	})
})
