// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package fs_test

import (
	"os"
	"path/filepath"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	xfs "github.com/synnaxlabs/x/io/fs"
)

var _ = Describe("CreatePrivateDir", func() {
	It("Should fail when a file is at the path", func() {
		file := filepath.Join(GinkgoT().TempDir(), "synnax.log")
		Expect(os.WriteFile(file, nil, xfs.UserRW)).To(Succeed())
		Expect(xfs.CreatePrivateDir(file)).To(MatchError(os.ErrExist))
	})

	It("Should fail when a parent of the path is a file", func() {
		file := filepath.Join(GinkgoT().TempDir(), "synnax")
		Expect(os.WriteFile(file, nil, xfs.UserRW)).To(Succeed())
		Expect(xfs.CreatePrivateDir(filepath.Join(file, "logs", "core"))).To(
			MatchError(&os.PathError{Op: "mkdir", Path: file, Err: syscall.ENOTDIR}),
		)
	})
})
