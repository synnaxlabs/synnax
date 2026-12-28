// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows

package installation_test

import (
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/sys/windows"
)

var _ = Describe("SupportFile", func() {
	It("Should wait for a write that replaces a file of the state folder", func() {
		dir := filepath.Join(GinkgoT().TempDir(), "state")
		Expect(installation.WriteHold(dir, installation.Hold{
			StartType: installation.StartTypeAutomatic,
		})).To(Succeed())
		path := MustSucceed(windows.UTF16PtrFromString(filepath.Join(dir, "hold.json")))
		DropBackupPrivileges()
		// A rename opens the file that it replaces in the same way: for itself alone.
		alone := MustSucceed(windows.CreateFile(
			path, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0,
		))
		done := make(chan error, 1)
		time.AfterFunc(20*time.Millisecond, func() {
			done <- windows.CloseHandle(alone)
		})
		files := MustSucceed(installation.SupportFile(installation.SupportFileConfig{
			ReadLog:  func(int) ([]byte, error) { return nil, errors.New("no log") },
			StateDir: dir,
		}))
		Eventually(done).Should(Receive(BeNil()))
		Expect(files).To(HaveKey("state/hold.json"))
	})
})
