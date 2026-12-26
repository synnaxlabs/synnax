// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows

package scm_test

import (
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service/internal/scm"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Detach", func() {
	It("Should start the program and not wait for it", func() {
		done := filepath.Join(GinkgoT().TempDir(), "done")
		system := MustSucceed(filepath.Abs(os.Getenv("ComSpec")))
		Expect(scm.Detach(system, "/c", "mkdir", done)).
			To(And(BeNumerically(">", 0), Not(BeEquivalentTo(os.Getpid()))))
		Eventually(done).WithTimeout(time.Minute).Should(BeADirectory())
	})

	It("Should return an error when there is no such program", func() {
		missing := filepath.Join(GinkgoT().TempDir(), "none.exe")
		Expect(scm.Detach(missing)).Error().To(MatchError(And(
			ContainSubstring("failed to start"),
			ContainSubstring(missing),
		)))
	})
})
