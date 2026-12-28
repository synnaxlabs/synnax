// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"os"
	"path/filepath"
	"sync"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/x/testutil"
	"golang.org/x/sys/windows"
)

// Hold keeps each program from moving or removing the file at path, until release or
// the end of the spec.
func Hold(path string) (release func()) {
	ginkgo.GinkgoHelper()
	// Go opens a file without the right of others to move or remove it.
	f := testutil.MustSucceed(os.Open(filepath.Clean(path)))
	release = sync.OnceFunc(func() {
		gomega.Expect(f.Close()).To(gomega.Succeed())
	})
	ginkgo.DeferCleanup(release)
	return release
}

// HoldAlone keeps each program from opening the file at path, until release or the end
// of the spec. A process with the backup privilege can still read the file, so call
// DropBackupPrivileges first.
func HoldAlone(path string) (release func()) {
	ginkgo.GinkgoHelper()
	name := testutil.MustSucceed(windows.UTF16PtrFromString(path))
	const shareNothing = 0
	handle := testutil.MustSucceed(windows.CreateFile(
		name,
		windows.GENERIC_READ,
		shareNothing,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	))
	release = sync.OnceFunc(func() {
		gomega.Expect(windows.CloseHandle(handle)).To(gomega.Succeed())
	})
	ginkgo.DeferCleanup(release)
	return release
}
