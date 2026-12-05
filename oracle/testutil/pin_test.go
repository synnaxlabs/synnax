// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/oracle/testutil"
	"github.com/synnaxlabs/oracle/versions"
)

var _ = Describe("MustPinRequest", func() {
	chainOf := func(frozen bool) versions.Chain {
		return MustPinRequest(frozen).Versions.Chains()["schemas/synnax/log"]
	}

	It("Should analyze the live log and color schemas", func() {
		req := MustPinRequest(false)
		_, ok := req.Resolutions.Get("log.Log")
		Expect(ok).To(BeTrue())
		_, ok = req.Resolutions.Get("color.Band")
		Expect(ok).To(BeTrue())
		Expect(req.RepoRoot).To(BeADirectory())
	})

	It("Should end the log chain at v1 when not frozen", func() {
		Expect(chainOf(false).Numbers).To(Equal([]int{0, 1}))
	})

	It("Should add a log v2 that freezes v1 when frozen", func() {
		req := MustPinRequest(true)
		Expect(filepath.Join(
			req.RepoRoot, "schemas/synnax/versions/log/v2.oracle",
		)).To(BeAnExistingFile())
		Expect(chainOf(true).Numbers).To(Equal([]int{0, 1, 2}))
	})

	It("Should pin color v0 at log v0 and color v1 at log v1", func() {
		req := MustPinRequest(false)
		resolver := req.Versions
		v0, err := resolver.File("schemas/synnax/log", 0)
		Expect(err).ToNot(HaveOccurred())
		Expect(v0.Pins).To(HaveKeyWithValue("schemas/x/color", 0))
		v1, err := resolver.File("schemas/synnax/log", 1)
		Expect(err).ToNot(HaveOccurred())
		Expect(v1.Pins).To(HaveKeyWithValue("schemas/x/color", 1))
	})
})
