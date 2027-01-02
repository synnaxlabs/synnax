// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package installation_test

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/installation"
)

var _ = Describe("MoveBinary", func() {
	var from, to string
	BeforeEach(func() {
		dir := GinkgoT().TempDir()
		from = filepath.Join(dir, "synnax.exe.new")
		to = filepath.Join(dir, "synnax.exe")
	})

	It("Should replace the binary at the new path", func() {
		Expect(os.WriteFile(from, []byte("new"), 0o600)).To(Succeed())
		Expect(os.WriteFile(to, []byte("old"), 0o600)).To(Succeed())
		Expect(installation.MoveBinary(from, to)).To(Succeed())
		Expect(from).ToNot(BeAnExistingFile())
		Expect(os.ReadFile(filepath.Clean(to))).To(BeEquivalentTo("new"))
	})

	It("Should fail when there is no binary", func() {
		Expect(installation.MoveBinary(from, to)).To(MatchError(os.ErrNotExist))
	})
})

var _ = Describe("RemoveBinary", func() {
	It("Should remove the binary", func() {
		path := filepath.Join(GinkgoT().TempDir(), "synnax")
		Expect(os.WriteFile(path, []byte("core"), 0o600)).To(Succeed())
		Expect(installation.RemoveBinary(path)).To(Succeed())
		Expect(path).ToNot(BeAnExistingFile())
	})

	It("Should do nothing when there is no binary", func() {
		path := filepath.Join(GinkgoT().TempDir(), "synnax")
		Expect(installation.RemoveBinary(path)).To(Succeed())
	})
})
