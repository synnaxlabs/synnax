// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build !windows

package installation_test

import (
	"os"
	"path/filepath"
	"runtime"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/installation"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("StateDir", func() {
	It("Should name a folder on macOS only", func() {
		want := ""
		if runtime.GOOS == "darwin" {
			want = "/Library/Application Support/synnax-core/state"
		}
		Expect(installation.StateDir()).To(Equal(want))
	})
})

var _ = Describe("Access to the state folder", Serial, func() {
	It("Should let every user read under the permission mask of the Core", func() {
		mask := syscall.Umask(0o077)
		DeferCleanup(func() { syscall.Umask(mask) })
		dir := filepath.Join(GinkgoT().TempDir(), "state")
		Expect(installation.WriteHold(dir, installation.Hold{
			StartType: installation.StartTypeAutomatic,
		})).To(Succeed())
		mode := func(path string) os.FileMode {
			GinkgoHelper()
			return MustSucceed(os.Stat(path)).Mode().Perm()
		}
		Expect(mode(dir)).To(Equal(os.FileMode(0o755)))
		Expect(mode(filepath.Join(dir, "hold.json"))).To(Equal(os.FileMode(0o644)))
	})
})
