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

var _ = Describe("OwnerSID", func() {
	It("Should return the owner of a file, and of a link itself", func(
		ctx SpecContext,
	) {
		target := GinkgoT().TempDir()
		link := filepath.Join(GinkgoT().TempDir(), "link")
		LinkDir(ctx, link, target)
		guest := LocalSID(windows.WinAccountGuestSid)
		SetOwner(ctx, link, guest)
		Expect(MustSucceed(xfs.OwnerSID(link)).String()).To(Equal(guest))
		Expect(MustSucceed(xfs.OwnerSID(target)).String()).To(Equal(ownerSID(target)))
		Expect(ownerSID(target)).ToNot(Equal(guest))
	})

	It("Should fail when nothing is at the path", func() {
		Expect(xfs.OwnerSID(filepath.Join(GinkgoT().TempDir(), "missing"))).
			Error().To(MatchError(os.ErrNotExist))
	})
})

var _ = Describe("WritableByOthers", func() {
	var (
		path string
		sids []string
	)
	BeforeEach(func() {
		path = filepath.Join(GinkgoT().TempDir(), "file")
		Expect(os.WriteFile(path, nil, xfs.UserRW)).To(Succeed())
		sids = MustSucceed(xfs.TrustedSIDs())
	})

	DescribeTable("Should tell whether an entry lets another account change the file",
		func(sddl string, want bool) {
			SetDACL(path, sddl)
			Expect(xfs.WritableByOthers(path, sids)).To(Equal(want))
		},
		Entry("full access", "D:(A;;FA;;;WD)", true),
		Entry("write", "D:(A;;0x2;;;WD)", true),
		Entry("append", "D:(A;;0x4;;;WD)", true),
		Entry("change the access", "D:(A;;WD;;;WD)", true),
		Entry("take the ownership", "D:(A;;WO;;;WD)", true),
		Entry("no DACL", "D:NO_ACCESS_CONTROL", true),
		Entry("read", "D:(A;;FR;;;WD)", false),
		Entry("no access", "D:(D;;FA;;;BG)", false),
		Entry("full access for SYSTEM", "D:(A;;FA;;;SY)", false),
	)

	It("Should report a file that another account owns", func(ctx SpecContext) {
		SetOwner(ctx, path, LocalSID(windows.WinAccountGuestSid))
		Expect(xfs.WritableByOthers(path, sids)).To(BeTrue())
	})

	It("Should report the file that a link leads to", func() {
		SetDACL(path, "D:(A;;FA;;;WD)")
		link := path + "-link"
		Expect(os.Symlink(path, link)).To(Succeed())
		Expect(xfs.WritableByOthers(link, sids)).To(BeTrue())
	})

	It("Should fail when nothing is at the path", func() {
		Expect(xfs.WritableByOthers(path+"-missing", sids)).
			Error().To(MatchError(os.ErrNotExist))
	})
})

var _ = Describe("OwnByAdmins", func() {
	It("Should change the owner of a file, and not its access", func(ctx SpecContext) {
		file := filepath.Join(GinkgoT().TempDir(), "config.yaml")
		Expect(os.WriteFile(file, nil, xfs.UserRW)).To(Succeed())
		SetDACL(file, "D:P(A;;FA;;;BA)(A;;FR;;;WD)")
		SetOwner(ctx, file, LocalSID(windows.WinAccountGuestSid))
		access := AllowedSIDs(file)
		Expect(xfs.OwnByAdmins(file)).To(Succeed())
		Expect(ownerSID(file)).To(Equal(adminsSID))
		Expect(AllowedSIDs(file)).To(Equal(access))
	})

	It("Should fail when nothing is at the path", func() {
		Expect(xfs.OwnByAdmins(filepath.Join(GinkgoT().TempDir(), "missing"))).
			To(MatchError(os.ErrNotExist))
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
		// The two can be the same SID, which ContainElements would look for twice.
		Expect(sids).To(ContainElement(processUserSID()))
		Expect(sids).To(ContainElement(ownerSID(file)))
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

	It("Should keep and report access that an administrator gave", func(
		ctx SpecContext,
	) {
		Expect(os.MkdirAll(dir, xfs.UserRWX)).To(Succeed())
		SetOwner(ctx, dir, adminsSID)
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

	It("Should take a folder from another account that owns it", func(ctx SpecContext) {
		Expect(os.MkdirAll(dir, xfs.UserRWX)).To(Succeed())
		guest := LocalSID(windows.WinAccountGuestSid)
		SetDACL(dir, "D:(A;OICI;FA;;;"+guest+")(A;OICI;FR;;;WD)")
		SetOwner(ctx, dir, guest)
		restriction := MustSucceed(xfs.RestrictDir(dir))
		Expect(restriction.Changed).To(BeTrue())
		Expect(restriction.Explicit).To(BeFalse())
		Expect(ownerSID(dir)).To(Equal(adminsSID))
		expectRestricted(dir)
		Expect(MustSucceed(xfs.RestrictDir(dir)).Changed).To(BeFalse())
	})

	DescribeTable("Should report what another account owns in the folder, and leave it",
		func(ctx SpecContext, name string) {
			nested := filepath.Join(dir, "kv")
			Expect(os.MkdirAll(nested, xfs.UserRWX)).To(Succeed())
			Expect(os.WriteFile(
				filepath.Join(nested, "000001.log"), nil, xfs.UserRW,
			)).To(Succeed())
			target := filepath.Join(parent, "target")
			Expect(os.Mkdir(target, xfs.UserRWX)).To(Succeed())
			LinkDir(ctx, filepath.Join(dir, "link"), target)
			guest := LocalSID(windows.WinAccountGuestSid)
			path := filepath.Join(dir, name)
			SetOwner(ctx, path, guest)
			restriction := MustSucceed(xfs.RestrictDir(dir))
			Expect(restriction.Changed).To(BeTrue())
			Expect(restriction.Foreign).To(HaveSuffix(`\data\` + name))
			expectRestricted(dir)
			Expect(ownerSID(path)).To(Equal(guest))
			Expect(AllowedSIDs(target)).To(ContainElement(EveryoneSID))
			Expect(filepath.Join(dir, "RESTRICTING")).ToNot(BeAnExistingFile())
			Expect(xfs.RestrictDir(dir)).To(BeZero())
		},
		Entry("a folder", "kv"),
		Entry("a file", `kv\000001.log`),
		Entry("a link", "link"),
	)

	It("Should report a file whose owner it cannot read", func() {
		Expect(os.MkdirAll(dir, xfs.UserRWX)).To(Succeed())
		denied := filepath.Join(dir, "a")
		Expect(os.WriteFile(denied, nil, xfs.UserRW)).To(Succeed())
		// Without an entry for OWNER RIGHTS, an owner can always read the owner.
		SetDACL(denied, "D:(D;;RC;;;OW)(D;;RC;;;WD)")
		DropBackupPrivileges()
		restriction := MustSucceed(xfs.RestrictDir(dir))
		Expect(restriction.Changed).To(BeTrue())
		Expect(restriction.Foreign).To(HaveSuffix(`\data\a`))
		expectRestricted(dir)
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

	It("Should not delete a folder that has the marker's name", func() {
		held := filepath.Join(dir, "RESTRICTING", "held")
		Expect(os.MkdirAll(held, xfs.UserRWX)).To(Succeed())
		Expect(MustSucceed(xfs.RestrictDir(dir)).Changed).To(BeTrue())
		expectRestricted(dir)
		expectRestricted(held)
		Expect(MustSucceed(xfs.RestrictDir(dir)).Changed).To(BeFalse())
	})

	DescribeTable("Should not write through a link that has the marker's name",
		func(exists bool) {
			Expect(os.MkdirAll(dir, xfs.UserRWX)).To(Succeed())
			target := filepath.Join(parent, "target")
			if exists {
				Expect(
					os.WriteFile(target, []byte("content"), xfs.UserRW),
				).To(Succeed())
			}
			Expect(os.Symlink(target, filepath.Join(dir, "RESTRICTING"))).To(Succeed())
			Expect(MustSucceed(xfs.RestrictDir(dir)).Changed).To(BeTrue())
			expectRestricted(dir)
			if exists {
				Expect(os.ReadFile(filepath.Clean(target))).To(Equal([]byte("content")))
			} else {
				Expect(target).ToNot(BeAnExistingFile())
			}
		},
		Entry("to a file", true),
		Entry("to a file that does not exist", false),
	)

	It("Should not follow a link that another account owns", func(ctx SpecContext) {
		Expect(os.MkdirAll(dir, xfs.UserRWX)).To(Succeed())
		link := filepath.Join(parent, "link")
		LinkDir(ctx, link, dir)
		SetOwner(ctx, link, LocalSID(windows.WinAccountGuestSid))
		Expect(xfs.RestrictDir(link)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("another account owns the link "+link)),
			MatchError(HaveSuffix("/L` as an administrator")),
		))
		Expect(AllowedSIDs(dir)).To(ContainElement(EveryoneSID))
	})

	It("Should not follow a link above the path that another account owns", func(
		ctx SpecContext,
	) {
		target := filepath.Join(parent, "target", "data")
		Expect(os.MkdirAll(target, xfs.UserRWX)).To(Succeed())
		link := filepath.Join(parent, "link")
		LinkDir(ctx, link, filepath.Dir(target))
		SetOwner(ctx, link, LocalSID(windows.WinAccountGuestSid))
		for _, name := range []string{"data", "missing"} {
			Expect(xfs.RestrictDir(filepath.Join(link, name))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("another account owns the link "+link)),
			))
		}
		Expect(AllowedSIDs(target)).To(ContainElement(EveryoneSID))
		Expect(filepath.Join(link, "missing")).ToNot(BeADirectory())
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

	It("Should follow a relative link", func() {
		Expect(os.MkdirAll(dir, xfs.UserRWX)).To(Succeed())
		target := filepath.Join(parent, "disk", "kv")
		Expect(os.MkdirAll(target, xfs.UserRWX)).To(Succeed())
		link := filepath.Join(dir, "kv")
		Expect(os.Symlink(`..\..\disk\kv`, link)).To(Succeed())
		MustSucceed(xfs.RestrictDir(link))
		Expect(AllowedSIDs(target)).ToNot(ContainElement(EveryoneSID))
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
