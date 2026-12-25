// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build darwin || windows

package codesign_test

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/update/internal/codesign"
	. "github.com/synnaxlabs/x/testutil"
)

// SYNNAX_TEST_SIGNED_CORE names a Core of a release for this operating system. The
// module holds none, because a Core has some hundred megabytes.
const signedCore = "SYNNAX_TEST_SIGNED_CORE"

var _ = Describe("Check of a signature", func() {
	It("Should refuse the signature of another company", func(ctx SpecContext) {
		Expect(codesign.Check(ctx, otherCompanyBinary())).To(refuseOtherCompany)
	})

	It("Should accept a release, and refuse it after a change", func(ctx SpecContext) {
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
			To(refuseChangedBinary)
	})
})
