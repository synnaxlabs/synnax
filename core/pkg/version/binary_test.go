// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package version_test

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/version"
	versiontest "github.com/synnaxlabs/synnax/pkg/version/testutil"
)

var _ = Describe("OfBinary", func() {
	var binary string
	BeforeEach(func() { binary = filepath.Join(GinkgoT().TempDir(), "synnax.exe") })

	DescribeTable("Should return the version that the binary prints",
		func(ctx SpecContext, v string) {
			versiontest.WriteBinary(binary, v)
			Expect(version.OfBinary(ctx, binary)).To(Equal(v))
		},
		Entry("a release", "0.63.0"),
		Entry("a release candidate", "0.63.0-rc.2"),
		Entry("a dev build", "0.0.0"),
	)

	DescribeTable("Should return an error for a program that is not a Core",
		func(ctx SpecContext, v string) {
			versiontest.WriteBinary(binary, v)
			Expect(version.OfBinary(ctx, binary)).Error().
				To(MatchError("\"" + binary + "\" printed no Core version"))
		},
		Entry("no version", ""),
		Entry("another text", "latest"),
	)

	It("Should return an error for a file that does not run", func(ctx SpecContext) {
		Expect(os.WriteFile(binary, []byte("not a binary"), 0o755)).To(Succeed())
		Expect(version.OfBinary(ctx, binary)).Error().
			To(MatchError(HavePrefix("failed to run " + binary + ": ")))
	})

	It("Should return an error when there is no file", func(ctx SpecContext) {
		Expect(version.OfBinary(ctx, binary)).Error().To(MatchError(os.ErrNotExist))
	})
})
