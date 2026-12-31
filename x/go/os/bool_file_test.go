// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package os_test

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	xfs "github.com/synnaxlabs/x/io/fs"
	xos "github.com/synnaxlabs/x/os"
)

var _ = Describe("ReadBoolFile", func() {
	DescribeTable(
		"Should report whether the file holds 1",
		func(content string, on bool) {
			path := filepath.Join(GinkgoT().TempDir(), "fips_enabled")
			Expect(os.WriteFile(path, []byte(content), xfs.UserRW)).To(Succeed())
			Expect(xos.ReadBoolFile(path)).To(Equal(on))
		},
		Entry("1", "1\n", true),
		Entry("0", "0\n", false),
	)

	It("Should report false when the file is missing", func() {
		path := filepath.Join(GinkgoT().TempDir(), "fips_enabled")
		Expect(xos.ReadBoolFile(path)).To(BeFalse())
	})
})
