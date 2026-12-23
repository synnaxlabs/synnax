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
	"syscall"
	"unsafe"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"golang.org/x/sys/windows"
)

const (
	systemSID = "S-1-5-18"
	adminsSID = "S-1-5-32-544"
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

var _ = Describe("TrustedSIDs", func() {
	It("Should return SYSTEM, Administrators, and the process user", func() {
		Expect(xfs.TrustedSIDs()).To(ConsistOf(systemSID, adminsSID, processUserSID()))
	})
})

var _ = Describe("SecurityAttributes", func() {
	DescribeTable("Should give full access to only the SIDs, with the entry flags",
		func(aceFlags string, expected int) {
			sa := MustSucceed(
				xfs.SecurityAttributes([]string{systemSID, adminsSID}, aceFlags),
			)
			Expect(sa.Length).To(BeEquivalentTo(unsafe.Sizeof(*sa)))
			protected, sids, flags := aces(sa.SecurityDescriptor)
			Expect(protected).To(BeTrue())
			Expect(sids).To(Equal([]string{systemSID, adminsSID}))
			Expect(flags).To(HaveEach(BeEquivalentTo(expected)))
		},
		Entry("with no flags", "", 0),
		Entry(
			"with entries that files and folders inherit",
			"OICI",
			windows.OBJECT_INHERIT_ACE|windows.CONTAINER_INHERIT_ACE,
		),
	)
})

var _ = Describe("CreatePrivateDir", func() {
	It("Should create a folder whose files only trusted accounts can open", func() {
		parent := GinkgoT().TempDir()
		SetDACL(parent, "D:(A;OICI;FA;;;WD)")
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
		SetDACL(dir, "D:(A;OICI;FA;;;WD)")
		Expect(xfs.CreatePrivateDir(dir)).To(Succeed())
		_, sids := readDACL(dir)
		Expect(sids).To(ContainElement(EveryoneSID))
	})
})

// ownerSID returns the SID of the owner of the file or folder at path.
func ownerSID(path string) string {
	GinkgoHelper()
	sd := MustSucceed(windows.GetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION,
	))
	owner, _ := MustSucceed2(sd.Owner())
	return owner.String()
}

var _ = Describe("UntrustedAccount", func() {
	It("Should return the name of a user that is not an administrator", func() {
		Expect(xfs.UntrustedAccount(LocalSID(windows.WinAccountGuestSid))).
			To(HaveSuffix(`\Guest`))
	})

	DescribeTable("Should return no name for a trusted account",
		func(sid func() string) {
			Expect(xfs.UntrustedAccount(sid())).To(BeEmpty())
		},
		Entry("SYSTEM", func() string { return systemSID }),
		Entry("the Administrators group", func() string { return adminsSID }),
		Entry("a member of the group", func() string {
			return LocalSID(windows.WinAccountAdministratorSid)
		}),
		Entry("the user of this process", processUserSID),
	)

	It("Should fail for another group", func() {
		Expect(xfs.UntrustedAccount(EveryoneSID)).Error().
			To(MatchError(ContainSubstring("should be user account type")))
	})

	It("Should fail for a SID that no account has", func() {
		Expect(xfs.UntrustedAccount("S-1-5-21-1-1-1-1")).Error().
			To(MatchError(windows.ERROR_NONE_MAPPED))
	})
})

var _ = Describe("RestrictFile", func() {
	var file string
	BeforeEach(func() {
		dir := GinkgoT().TempDir()
		SetDACL(dir, "D:(A;OICI;FA;;;WD)")
		file = filepath.Join(dir, "secrets.key")
		Expect(os.WriteFile(file, nil, xfs.UserRW)).To(Succeed())
		Expect(AllowedSIDs(file)).To(ContainElement(EveryoneSID))
	})

	It("Should remove the access that the file inherits", func() {
		restriction := MustSucceed(xfs.RestrictFile(file))
		Expect(restriction.Changed).To(BeTrue())
		Expect(restriction.Explicit).To(BeFalse())
		protected, sids := readDACL(file)
		Expect(protected).To(BeTrue())
		Expect(sids).To(ContainElements(processUserSID(), ownerSID(file)))
		Expect(sids).To(HaveEach(
			BeElementOf(systemSID, adminsSID, processUserSID(), ownerSID(file)),
		))
	})

	It("Should keep and report access that the file's own entries give", func() {
		SetDACL(file, "D:(A;;FR;;;WD)")
		restriction := MustSucceed(xfs.RestrictFile(file))
		Expect(restriction.Changed).To(BeTrue())
		Expect(restriction.Explicit).To(BeTrue())
		Expect(AllowedSIDs(file)).To(ContainElement(EveryoneSID))
	})

	It("Should not change a file that is already restricted", func() {
		MustSucceed(xfs.RestrictFile(file))
		restriction := MustSucceed(xfs.RestrictFile(file))
		Expect(restriction.Changed).To(BeFalse())
		Expect(restriction.Explicit).To(BeFalse())
	})

	It("Should fail when the file does not exist", func() {
		Expect(xfs.RestrictFile(file + ".missing")).Error().
			To(MatchError(os.ErrNotExist))
	})
})

var _ = Describe("RestrictDir", func() {
	var parent, dir string
	BeforeEach(func() {
		parent = GinkgoT().TempDir()
		SetDACL(parent, "D:(A;OICI;FA;;;WD)")
		dir = filepath.Join(parent, "Synnax", "data")
	})

	// expectRestricted expects only SYSTEM, Administrators, and the owner of dir to
	// have access to path.
	expectRestricted := func(path string) {
		GinkgoHelper()
		Expect(AllowedSIDs(path)).To(ContainElements(systemSID, adminsSID))
		Expect(AllowedSIDs(path)).To(
			HaveEach(BeElementOf(systemSID, adminsSID, ownerSID(dir))),
		)
	}

	It("Should create a folder that other accounts cannot open", func() {
		MustSucceed(xfs.RestrictDir(dir))
		expectRestricted(dir)
		file := filepath.Join(dir, "config.yaml")
		Expect(os.WriteFile(file, nil, xfs.UserRW)).To(Succeed())
		expectRestricted(file)
		Expect(AllowedSIDs(filepath.Dir(dir))).To(ContainElement(EveryoneSID))
	})

	It("Should restrict all that a folder already holds", func() {
		nested := filepath.Join(dir, "cesium", "1")
		Expect(os.MkdirAll(nested, xfs.UserRWX)).To(Succeed())
		file := filepath.Join(nested, "0.domain")
		Expect(os.WriteFile(file, []byte("telemetry"), xfs.UserRW)).To(Succeed())
		Expect(AllowedSIDs(file)).To(ContainElement(EveryoneSID))
		restriction := MustSucceed(xfs.RestrictDir(dir))
		Expect(restriction.Changed).To(BeTrue())
		Expect(restriction.Explicit).To(BeFalse())
		protected, _ := readDACL(dir)
		Expect(protected).To(BeTrue())
		expectRestricted(dir)
		expectRestricted(nested)
		expectRestricted(file)
		Expect(os.ReadFile(filepath.Clean(file))).To(Equal([]byte("telemetry")))
		Expect(filepath.Join(dir, "RESTRICTING")).ToNot(BeAnExistingFile())
	})

	It("Should keep and report access that the folder's own entries give", func() {
		Expect(os.MkdirAll(dir, xfs.UserRWX)).To(Succeed())
		SetDACL(dir, "D:(A;OICI;FR;;;WD)")
		restriction := MustSucceed(xfs.RestrictDir(dir))
		Expect(restriction.Changed).To(BeTrue())
		Expect(restriction.Explicit).To(BeTrue())
		Expect(AllowedSIDs(dir)).To(ContainElement(EveryoneSID))
	})

	It("Should not change a folder that is already restricted", func() {
		MustSucceed(xfs.RestrictDir(dir))
		restriction := MustSucceed(xfs.RestrictDir(dir))
		Expect(restriction.Changed).To(BeFalse())
		Expect(restriction.Explicit).To(BeFalse())
	})

	It("Should return the owner, which keeps its access", func(ctx SpecContext) {
		Expect(os.MkdirAll(dir, xfs.UserRWX)).To(Succeed())
		guest := LocalSID(windows.WinAccountGuestSid)
		SetOwner(ctx, dir, guest)
		Expect(MustSucceed(xfs.RestrictDir(dir)).Owner).To(Equal(guest))
		Expect(AllowedSIDs(dir)).To(ContainElement(guest))
	})

	It("Should finish a change that stopped partway", func() {
		MustSucceed(xfs.RestrictDir(dir))
		// A moved file keeps the access that it inherited, as a file that the change
		// did not reach does.
		file := filepath.Join(dir, "0.domain")
		moved := filepath.Join(parent, "0.domain")
		Expect(os.WriteFile(moved, nil, xfs.UserRW)).To(Succeed())
		Expect(os.Rename(moved, file)).To(Succeed())
		Expect(AllowedSIDs(file)).To(ContainElement(EveryoneSID))
		marker := filepath.Join(dir, "RESTRICTING")
		Expect(os.WriteFile(marker, nil, xfs.UserRW)).To(Succeed())
		restriction := MustSucceed(xfs.RestrictDir(dir))
		Expect(restriction.Changed).To(BeTrue())
		Expect(restriction.Explicit).To(BeFalse())
		expectRestricted(dir)
		expectRestricted(file)
		Expect(marker).ToNot(BeAnExistingFile())
	})

	It("Should restrict a folder that holds a folder with the marker's name", func() {
		marker := filepath.Join(dir, "RESTRICTING")
		Expect(os.MkdirAll(filepath.Join(marker, "held"), xfs.UserRWX)).To(Succeed())
		Expect(MustSucceed(xfs.RestrictDir(dir)).Changed).To(BeTrue())
		expectRestricted(dir)
		Expect(marker).ToNot(BeADirectory())
	})

	It("Should restrict the folder that a link leads to", func(ctx SpecContext) {
		Expect(os.MkdirAll(dir, xfs.UserRWX)).To(Succeed())
		file := filepath.Join(dir, "0.domain")
		Expect(os.WriteFile(file, nil, xfs.UserRW)).To(Succeed())
		link := filepath.Join(parent, "link")
		LinkDir(ctx, link, dir)
		restriction := MustSucceed(xfs.RestrictDir(link))
		Expect(restriction.Changed).To(BeTrue())
		Expect(restriction.Explicit).To(BeFalse())
		expectRestricted(dir)
		expectRestricted(file)
	})

	It("Should resolve a relative link from the folder that holds it", func(
		ctx SpecContext,
	) {
		Expect(os.MkdirAll(dir, xfs.UserRWX)).To(Succeed())
		disk := filepath.Join(parent, "disk")
		target, inner := filepath.Join(disk, "kv"), filepath.Join(disk, "data")
		Expect(os.MkdirAll(target, xfs.UserRWX)).To(Succeed())
		Expect(os.Mkdir(inner, xfs.UserRWX)).To(Succeed())
		Expect(os.Symlink(`..\kv`, filepath.Join(inner, "kv"))).To(Succeed())
		outer := filepath.Join(dir, "outer")
		LinkDir(ctx, outer, inner)
		MustSucceed(xfs.RestrictDir(filepath.Join(outer, "kv")))
		Expect(AllowedSIDs(target)).ToNot(ContainElement(EveryoneSID))
		Expect(filepath.Join(dir, "kv")).ToNot(BeADirectory())
	})

	It("Should not create the folder that a link leads to", func(ctx SpecContext) {
		Expect(os.MkdirAll(dir, xfs.UserRWX)).To(Succeed())
		link := filepath.Join(parent, "link")
		LinkDir(ctx, link, dir)
		Expect(os.Remove(dir)).To(Succeed())
		Expect(xfs.RestrictDir(link)).Error().To(MatchError(os.ErrExist))
		Expect(dir).ToNot(BeADirectory())
	})

	It("Should not change a folder below a link to a network share", func() {
		Expect(os.MkdirAll(dir, xfs.UserRWX)).To(Succeed())
		// Windows shares each drive with administrators, such as C: as C$.
		share := `\\localhost\` + strings.Replace(parent, ":", "$", 1)
		if _, err := os.Stat(share); err != nil {
			Skip("this computer does not share its drives")
		}
		link := filepath.Join(GinkgoT().TempDir(), "share")
		Expect(os.Symlink(share, link)).To(Succeed())
		Expect(xfs.RestrictDir(filepath.Join(link, "Synnax", "data"))).Error().
			To(MatchError(validate.ErrValidation))
		Expect(AllowedSIDs(dir)).To(ContainElement(EveryoneSID))
	})

	DescribeTable("Should fail for a path that names no folder of its own",
		func(path string) {
			Expect(xfs.RestrictDir(path)).Error().
				To(MatchError(validate.ErrValidation))
		},
		Entry("empty", ""),
		Entry("relative", "data"),
		Entry("without a volume", `\data`),
		Entry("the root of a volume that does not exist", `?:\`),
		Entry("on a network share", `\\server\share\data`),
	)

	It("Should fail when a file is at the path", func() {
		file := filepath.Join(parent, "file")
		Expect(os.WriteFile(file, nil, xfs.UserRW)).To(Succeed())
		Expect(xfs.RestrictDir(file)).Error().To(MatchError(syscall.ENOTDIR))
	})
})
