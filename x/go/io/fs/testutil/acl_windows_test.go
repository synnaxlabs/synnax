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
	. "github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/sys/windows"
)

var _ = Describe("SetDACL and AllowedSIDs", func() {
	It("Should set and read the access that a file inherits", func() {
		dir := GinkgoT().TempDir()
		file := filepath.Join(dir, "file")
		Expect(os.WriteFile(file, nil, xfs.UserRW)).To(Succeed())
		Expect(AllowedSIDs(file)).ToNot(ContainElement(EveryoneSID))
		SetDACL(dir, "D:(A;OICI;FA;;;WD)")
		Expect(AllowedSIDs(dir)).To(ContainElement(EveryoneSID))
		Expect(AllowedSIDs(file)).To(ContainElement(EveryoneSID))
	})
})

var _ = Describe("LocalSID and SetOwner", func() {
	It("Should give a file to a built-in account", func(ctx SpecContext) {
		file := filepath.Join(GinkgoT().TempDir(), "file")
		Expect(os.WriteFile(file, nil, xfs.UserRW)).To(Succeed())
		guest := LocalSID(windows.WinAccountGuestSid)
		Expect(guest).To(And(HavePrefix("S-1-5-21-"), HaveSuffix("-501")))
		SetOwner(ctx, file, guest)
		sd := MustSucceed(windows.GetNamedSecurityInfo(
			file,
			windows.SE_FILE_OBJECT,
			windows.OWNER_SECURITY_INFORMATION,
		))
		owner, _ := MustSucceed2(sd.Owner())
		Expect(owner.String()).To(Equal(guest))
	})
})

var _ = Describe("LinkDir", func() {
	It("Should make a link that leads to the folder", func(ctx SpecContext) {
		dir := GinkgoT().TempDir()
		target := filepath.Join(dir, "target")
		Expect(os.Mkdir(target, xfs.UserRWX)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(target, "file"), nil, xfs.UserRW)).
			To(Succeed())
		link := filepath.Join(dir, "link")
		LinkDir(ctx, link, target)
		Expect(filepath.Join(link, "file")).To(BeAnExistingFile())
		Expect(os.Readlink(link)).ToNot(BeEmpty())
	})
})

var _ = Describe("DropBackupPrivileges", func() {
	It("Should stop the process from opening past the access of a file", func() {
		path := filepath.Join(GinkgoT().TempDir(), "closed")
		Expect(os.WriteFile(path, nil, xfs.UserRW)).To(Succeed())
		// Without an entry for OWNER RIGHTS, an owner can always read the owner.
		SetDACL(path, "D:(D;;RC;;;OW)(D;;RC;;;WD)")
		open := func() error {
			GinkgoHelper()
			h, err := windows.CreateFile(
				MustSucceed(windows.UTF16PtrFromString(path)),
				windows.READ_CONTROL,
				windows.FILE_SHARE_READ,
				nil,
				windows.OPEN_EXISTING,
				windows.FILE_FLAG_BACKUP_SEMANTICS,
				0,
			)
			if err != nil {
				return err
			}
			return windows.CloseHandle(h)
		}
		DropBackupPrivileges()
		Expect(open()).To(MatchError(windows.ERROR_ACCESS_DENIED))
	})
})
