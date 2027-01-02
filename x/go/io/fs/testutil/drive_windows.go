// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"context"
	"os"
	"os/exec"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/x/testutil"
)

// UseDrive makes dir the root of a free drive letter and that drive the current one,
// until the spec ends. A spec can then use a path such as \usr, which Windows resolves
// on the current drive. It returns the drive, such as "Z:".
func UseDrive(dir string) string {
	ginkgo.GinkgoHelper()
	ctx := ginkgo.GinkgoT().Context()
	before := testutil.MustSucceed(os.Getwd())
	suite, _ := ginkgo.GinkgoConfiguration()
	first := 'Z' - rune(ginkgo.GinkgoParallelProcess()-1)
	// Processes that call subst at the same time can all get one letter, so each
	// process of the suite tries letters of its own.
	for letter := first; letter >= 'D'; letter -= rune(suite.ParallelTotal) {
		drive := string(letter) + ":"
		if _, err := os.Stat(drive + `\`); err == nil {
			continue
		}
		// Another program can take the letter first, and the command then fails.
		if exec.CommandContext(ctx, "subst", drive, dir).Run() != nil {
			continue
		}
		ginkgo.DeferCleanup(func(ctx context.Context) {
			gomega.Expect(os.Chdir(before)).To(gomega.Succeed())
			gomega.Expect(exec.CommandContext(ctx, "subst", drive, "/D").Run()).
				To(gomega.Succeed())
		})
		gomega.Expect(os.Chdir(drive + `\`)).To(gomega.Succeed())
		return drive
	}
	ginkgo.Fail("no drive letter is free")
	return ""
}
