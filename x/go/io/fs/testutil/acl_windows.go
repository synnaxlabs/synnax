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
	"context"
	"os"
	"os/exec"
	"unsafe"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/x/testutil"
	"golang.org/x/sys/windows"
)

// EveryoneSID is the SID of the group that holds every account.
const EveryoneSID = "S-1-1-0"

// SetDACL replaces the own access entries of the file or folder at path with the
// entries in sddl. The entries that it inherits stay.
func SetDACL(path, sddl string) {
	ginkgo.GinkgoHelper()
	sd := testutil.MustSucceed(windows.SecurityDescriptorFromString(sddl))
	dacl, _ := testutil.MustSucceed2(sd.DACL())
	gomega.Expect(windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION,
		nil,
		nil,
		dacl,
		nil,
	)).To(gomega.Succeed())
}

// LocalSID returns the SID of the built-in account of this computer with the given
// type, such as windows.WinAccountGuestSid. The account can have any name.
func LocalSID(sidType windows.WELL_KNOWN_SID_TYPE) string {
	ginkgo.GinkgoHelper()
	computer, _, _, err := windows.LookupSID("", testutil.MustSucceed(os.Hostname()))
	gomega.Expect(err).ToNot(gomega.HaveOccurred())
	return testutil.MustSucceed(
		windows.CreateWellKnownDomainSid(sidType, computer),
	).String()
}

// SetOwner makes the account with sid the owner of the file, folder, or link at path.
// Only an administrator can give a file to another account, so it skips the spec for
// any other user.
func SetOwner(ctx context.Context, path, sid string) {
	ginkgo.GinkgoHelper()
	if !windows.GetCurrentProcessToken().IsElevated() {
		ginkgo.Skip("only an administrator can give a folder to another account")
	}
	gomega.Expect(
		exec.CommandContext(ctx, "icacls", path, "/setowner", "*"+sid, "/L").Run(),
	).To(gomega.Succeed())
}

// DropBackupPrivileges makes the process open only what the access of a file allows,
// until the spec ends. A session of an administrator can hold the backup and restore
// privileges, which open every file. Git Bash turns both on.
func DropBackupPrivileges() {
	ginkgo.GinkgoHelper()
	var token windows.Token
	gomega.Expect(windows.OpenProcessToken(
		windows.CurrentProcess(),
		windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY,
		&token,
	)).To(gomega.Succeed())
	ginkgo.DeferCleanup(token.Close)
	for _, name := range []string{"SeBackupPrivilege", "SeRestorePrivilege"} {
		off := windows.Tokenprivileges{PrivilegeCount: 1}
		gomega.Expect(windows.LookupPrivilegeValue(
			nil,
			testutil.MustSucceed(windows.UTF16PtrFromString(name)),
			&off.Privileges[0].Luid,
		)).To(gomega.Succeed())
		var (
			before windows.Tokenprivileges
			size   uint32
		)
		gomega.Expect(windows.AdjustTokenPrivileges(
			token, false, &off, uint32(unsafe.Sizeof(before)), &before, &size,
		)).To(gomega.Succeed())
		ginkgo.DeferCleanup(func() {
			gomega.Expect(
				windows.AdjustTokenPrivileges(token, false, &before, 0, nil, nil),
			).To(gomega.Succeed())
		})
	}
}

// LinkDir makes a link at path that leads to the folder target, and removes it when the
// spec ends. It needs no rights that a normal user lacks.
func LinkDir(ctx context.Context, path, target string) {
	ginkgo.GinkgoHelper()
	gomega.Expect(
		exec.CommandContext(ctx, "cmd", "/c", "mklink", "/J", path, target).Run(),
	).To(gomega.Succeed())
	ginkgo.DeferCleanup(os.Remove, path)
}

// AllowedSIDs returns the SID of each entry that gives access to the file or folder at
// path. It fails the spec when an entry is not one that gives access.
func AllowedSIDs(path string) []string {
	ginkgo.GinkgoHelper()
	sd := testutil.MustSucceed(windows.GetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION,
	))
	dacl, _ := testutil.MustSucceed2(sd.DACL())
	sids := make([]string, dacl.AceCount)
	for i := range sids {
		var ace *windows.ACCESS_ALLOWED_ACE
		gomega.Expect(windows.GetAce(dacl, uint32(i), &ace)).To(gomega.Succeed())
		gomega.Expect(ace.Header.AceType).
			To(gomega.BeEquivalentTo(windows.ACCESS_ALLOWED_ACE_TYPE))
		sids[i] = (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String()
	}
	return sids
}
