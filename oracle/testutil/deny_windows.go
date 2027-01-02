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
)

// denyDirRead denies the Everyone SID (S-1-1-0) list-directory access through an ACL
// entry, because chmod cannot remove read permission on Windows.
func denyDirRead(ctx context.Context, dir string) {
	ginkgo.GinkgoHelper()
	gomega.Expect(
		exec.CommandContext(ctx, "icacls", dir, "/deny", "*S-1-1-0:(RD)").Run(),
	).To(gomega.Succeed())
	ginkgo.DeferCleanup(func(ctx context.Context) {
		gomega.Expect(
			exec.CommandContext(ctx, "icacls", dir, "/remove:d", "*S-1-1-0").Run(),
		).To(gomega.Succeed())
	})
	// Git Bash enables the backup privilege for administrators, and Go opens
	// directories with backup semantics, which skip the deny entry.
	if _, err := os.ReadDir(dir); err == nil {
		ginkgo.Skip("the backup privilege bypasses directory permissions")
	}
}
