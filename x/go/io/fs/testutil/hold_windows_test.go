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
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil"
	"golang.org/x/sys/windows"
)

var _ = Describe("HoldAlone", func() {
	It("Should keep others from opening a file until the release", func() {
		testutil.DropBackupPrivileges()
		path := filepath.Join(GinkgoT().TempDir(), "file")
		Expect(os.WriteFile(path, []byte("held"), xfs.UserRW)).To(Succeed())
		release := testutil.HoldAlone(path)
		Expect(os.ReadFile(path)).Error().
			To(MatchError(windows.ERROR_SHARING_VIOLATION))
		release()
		Expect(os.ReadFile(path)).To(BeEquivalentTo("held"))
	})
})
