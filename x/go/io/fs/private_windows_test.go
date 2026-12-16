// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows

package fs_test

import (
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/sys/windows"
)

// readDACL returns whether the DACL of the file at path is protected, and its entries
// in SDDL form.
func readDACL(path string) (protected bool, sddl string) {
	GinkgoHelper()
	sd := MustSucceed(windows.GetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION,
	))
	control, _ := MustSucceed2(sd.Control())
	return control&windows.SE_DACL_PROTECTED != 0, sd.String()
}

func setDACL(path, sddl string) {
	GinkgoHelper()
	sd := MustSucceed(windows.SecurityDescriptorFromString(sddl))
	dacl, _ := MustSucceed2(sd.DACL())
	Expect(windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION,
		nil,
		nil,
		dacl,
		nil,
	)).To(Succeed())
}

var _ = Describe("CreatePrivateDir", func() {
	It("Should create a folder whose files only trusted accounts can open", func() {
		parent := GinkgoT().TempDir()
		setDACL(parent, "D:(A;OICI;FA;;;WD)")
		dir := filepath.Join(parent, "logs")
		Expect(xfs.CreatePrivateDir(dir)).To(Succeed())
		trusted := MustSucceed(xfs.TrustedSIDs())
		protected, sddl := readDACL(dir)
		Expect(protected).To(BeTrue())
		Expect(sddl).ToNot(ContainSubstring(";WD)"))
		for _, sid := range trusted {
			Expect(sddl).To(ContainSubstring(sid))
		}
		file := filepath.Join(dir, "synnax.log")
		Expect(os.WriteFile(file, []byte("entry"), xfs.UserRW)).To(Succeed())
		_, sddl = readDACL(file)
		Expect(sddl).ToNot(ContainSubstring(";WD)"))
		for _, sid := range trusted {
			Expect(sddl).To(ContainSubstring(sid))
		}
	})

	It("Should create a folder with a path of 248 characters or more", func() {
		parent := GinkgoT().TempDir()
		dir := filepath.Join(parent, strings.Repeat("a", 250-len(parent)-1))
		Expect(xfs.CreatePrivateDir(dir)).To(Succeed())
		protected, _ := readDACL(dir)
		Expect(protected).To(BeTrue())
	})

	It("Should not change a folder that exists", func() {
		dir := GinkgoT().TempDir()
		setDACL(dir, "D:(A;OICI;FA;;;WD)")
		Expect(xfs.CreatePrivateDir(dir)).To(Succeed())
		_, sddl := readDACL(dir)
		Expect(sddl).To(ContainSubstring(";WD)"))
	})
})
