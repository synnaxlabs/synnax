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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/update/internal/codesign"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check", func() {
	It("Should refuse a binary with no signature of Synnax", func(ctx SpecContext) {
		Expect(codesign.Check(ctx, MustSucceed(os.Executable()))).To(refuseUnsigned)
	})

	It("Should refuse a file that is not a binary", func(ctx SpecContext) {
		path := filepath.Join(GinkgoT().TempDir(), "synnax.exe")
		Expect(os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755)).To(Succeed())
		Expect(codesign.Check(ctx, path)).To(refuseText)
	})
})
