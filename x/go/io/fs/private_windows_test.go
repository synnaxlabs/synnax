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
	"unsafe"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/sys/windows"
)

const (
	everyoneSID = "S-1-1-0"
	systemSID   = "S-1-5-18"
	adminsSID   = "S-1-5-32-544"
)

func processUserSID() string {
	GinkgoHelper()
	return MustSucceed(
		windows.GetCurrentProcessToken().GetTokenUser(),
	).User.Sid.String()
}

// aces returns whether sd has a protected DACL, and the SID and flags of each of its
// access-allowed entries.
func aces(
	sd *windows.SECURITY_DESCRIPTOR,
) (protected bool, sids []string, flags []uint8) {
	GinkgoHelper()
	control, _ := MustSucceed2(sd.Control())
	dacl, _ := MustSucceed2(sd.DACL())
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		Expect(windows.GetAce(dacl, i, &ace)).To(Succeed())
		Expect(ace.Header.AceType).To(BeEquivalentTo(windows.ACCESS_ALLOWED_ACE_TYPE))
		sids = append(sids, (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String())
		flags = append(flags, ace.Header.AceFlags)
	}
	return control&windows.SE_DACL_PROTECTED != 0, sids, flags
}

func readDACL(path string) (protected bool, sids []string) {
	GinkgoHelper()
	protected, sids, _ = aces(MustSucceed(windows.GetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION,
	)))
	return protected, sids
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

var _ = Describe("TrustedSIDs", func() {
	It("Should return SYSTEM, Administrators, and the process user", func() {
		Expect(xfs.TrustedSIDs()).To(ConsistOf(systemSID, adminsSID, processUserSID()))
	})

	It("Should add each extra SID once", func() {
		everyone := MustSucceed(windows.StringToSid(everyoneSID))
		system := MustSucceed(windows.StringToSid(systemSID))
		Expect(xfs.TrustedSIDs(everyone, system, everyone)).To(
			ConsistOf(systemSID, adminsSID, processUserSID(), everyoneSID),
		)
	})
})

var _ = Describe("ProtectedDescriptor", func() {
	It("Should give full access to only the SIDs, with the entry flags", func() {
		sd := MustSucceed(
			xfs.ProtectedDescriptor([]string{systemSID, adminsSID}, "OICI"),
		)
		protected, sids, flags := aces(sd)
		Expect(protected).To(BeTrue())
		Expect(sids).To(Equal([]string{systemSID, adminsSID}))
		inherit := uint8(windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE)
		Expect(flags).To(HaveEach(inherit))
	})
})

var _ = Describe("SecurityAttributes", func() {
	It("Should hold the protected descriptor", func() {
		sa := MustSucceed(xfs.SecurityAttributes([]string{systemSID}, ""))
		Expect(sa.Length).To(BeEquivalentTo(unsafe.Sizeof(*sa)))
		protected, sids, flags := aces(sa.SecurityDescriptor)
		Expect(protected).To(BeTrue())
		Expect(sids).To(Equal([]string{systemSID}))
		Expect(flags).To(HaveEach(uint8(0)))
	})
})

var _ = Describe("CreatePrivateDir", func() {
	It("Should create a folder whose files only trusted accounts can open", func() {
		parent := GinkgoT().TempDir()
		setDACL(parent, "D:(A;OICI;FA;;;WD)")
		dir := filepath.Join(parent, "logs")
		Expect(xfs.CreatePrivateDir(dir)).To(Succeed())
		trusted := []string{systemSID, adminsSID, processUserSID()}
		protected, sids := readDACL(dir)
		Expect(protected).To(BeTrue())
		Expect(sids).To(ConsistOf(trusted))
		file := filepath.Join(dir, "synnax.log")
		Expect(os.WriteFile(file, []byte("entry"), xfs.UserRW)).To(Succeed())
		_, sids = readDACL(file)
		Expect(sids).To(ConsistOf(trusted))
	})

	It("Should create a folder with a path of 248 characters or more", func() {
		parent := GinkgoT().TempDir()
		dir := filepath.Join(parent, strings.Repeat("a", 250-len(parent)-1))
		Expect(xfs.CreatePrivateDir(dir)).To(Succeed())
		protected, _ := readDACL(dir)
		Expect(protected).To(BeTrue())
	})

	It("Should create a folder at a relative path", func() {
		parent := GinkgoT().TempDir()
		GinkgoT().Chdir(parent)
		Expect(xfs.CreatePrivateDir("logs")).To(Succeed())
		protected, _ := readDACL(filepath.Join(parent, "logs"))
		Expect(protected).To(BeTrue())
	})

	It("Should not change a folder that exists", func() {
		dir := GinkgoT().TempDir()
		setDACL(dir, "D:(A;OICI;FA;;;WD)")
		Expect(xfs.CreatePrivateDir(dir)).To(Succeed())
		_, sids := readDACL(dir)
		Expect(sids).To(ContainElement(everyoneSID))
	})
})
