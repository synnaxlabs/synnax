// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package segment_test

import (
	"os"
	"path/filepath"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Probe raw ReadAt", func() {
	It("Should count allocations per 1000 OS file reads", func() {
		path := filepath.Join(GinkgoT().TempDir(), "f")
		Expect(os.WriteFile(path, make([]byte, 8192), 0o644)).To(Succeed())
		f, err := os.Open(path)
		Expect(err).ToNot(HaveOccurred())
		defer func() { _ = f.Close() }()
		p := make([]byte, 4096)
		per1000 := testing.AllocsPerRun(5, func() {
			for range 1000 {
				_, _ = f.ReadAt(p, 100)
			}
		})
		Expect(per1000).To(BeZero(), "PROBE allocs per 1000 ReadAt: %v", per1000)
	})
})
