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
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/installation"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/sys/windows"
)

var _ = Describe("A crash log that another account owns", func() {
	var path string
	BeforeEach(func() {
		path = filepath.Join(GinkgoT().TempDir(), installation.CrashLogFile)
	})
	expectOwn := func() {
		GinkgoHelper()
		Expect(MustSucceed(os.Lstat(path)).Mode().IsRegular()).To(BeTrue())
		Expect(MustSucceed(xfs.TrustedSIDs())).
			To(ContainElement(MustSucceed(xfs.OwnerSID(path)).String()))
		Expect(string(MustSucceed(os.ReadFile(filepath.Clean(path))))).
			To(HavePrefix(crashText))
	}

	It("Should replace the file", func(ctx SpecContext) {
		Expect(os.WriteFile(path, []byte("planted\n"), 0o600)).To(Succeed())
		SetOwner(ctx, path, LocalSID(windows.WinAccountGuestSid))
		crash(ctx, path)
		expectOwn()
	})

	It("Should replace a link, and leave its target", func(ctx SpecContext) {
		target := GinkgoT().TempDir()
		file := filepath.Join(target, "file")
		Expect(os.WriteFile(file, nil, 0o600)).To(Succeed())
		LinkDir(ctx, path, target)
		SetOwner(ctx, path, LocalSID(windows.WinAccountGuestSid))
		crash(ctx, path)
		expectOwn()
		Expect(file).To(BeAnExistingFile())
	})
})
