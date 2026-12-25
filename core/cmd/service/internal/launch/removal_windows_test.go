// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows

package launch_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/sys/windows"
)

// blockRemoval makes each removal of the file at path fail until the spec ends.
func blockRemoval(path string) {
	GinkgoHelper()
	DeferCleanup(windows.CloseHandle, MustSucceed(windows.CreateFile(
		MustSucceed(windows.UTF16PtrFromString(path)),
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ,
		nil,
		windows.OPEN_EXISTING,
		0,
		0,
	)))
}
