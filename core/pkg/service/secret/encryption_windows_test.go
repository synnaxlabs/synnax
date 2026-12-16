// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows

package secret_test

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/sys/windows"
)

const (
	everyoneSID = "S-1-1-0"
	usersSID    = "S-1-5-32-545"
	systemSID   = "S-1-5-18"
	adminsSID   = "S-1-5-32-544"
)

func processUserSID() string {
	GinkgoHelper()
	return MustSucceed(
		windows.GetCurrentProcessToken().GetTokenUser(),
	).User.Sid.String()
}

// readDACL returns whether the DACL of the file at path is protected, the SID of the
// file's owner, and the SID of each access-allowed entry of the DACL.
func readDACL(path string) (protected bool, owner string, allowed []string) {
	GinkgoHelper()
	sd := MustSucceed(windows.GetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION,
	))
	control, _ := MustSucceed2(sd.Control())
	ownerSID, _ := MustSucceed2(sd.Owner())
	dacl, _ := MustSucceed2(sd.DACL())
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		Expect(windows.GetAce(dacl, i, &ace)).To(Succeed())
		Expect(ace.Header.AceType).To(BeEquivalentTo(windows.ACCESS_ALLOWED_ACE_TYPE))
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		allowed = append(allowed, sid.String())
	}
	return control&windows.SE_DACL_PROTECTED != 0, ownerSID.String(), allowed
}

func setDACL(path, sddl string, flags windows.SECURITY_INFORMATION) {
	GinkgoHelper()
	sd := MustSucceed(windows.SecurityDescriptorFromString(sddl))
	dacl, _ := MustSucceed2(sd.DACL())
	Expect(windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|flags,
		nil,
		nil,
		dacl,
		nil,
	)).To(Succeed())
}

var _ = Describe("LoadEncryptionKey", func() {
	var (
		path string
		user string
	)
	BeforeEach(func() {
		path = filepath.Join(GinkgoT().TempDir(), "secrets.key")
		user = processUserSID()
	})

	writeKey := func() secret.EncryptionKey {
		k := secret.NewEncryptionKey()
		encoded := []byte(base64.StdEncoding.EncodeToString(k[:]))
		Expect(os.WriteFile(path, encoded, xfs.UserRW)).To(Succeed())
		return k
	}

	It("Should create a key file that only its user can open", func() {
		MustSucceed(secret.LoadEncryptionKey(alamos.Instrumentation{}, path))
		protected, _, allowed := readDACL(path)
		Expect(protected).To(BeTrue())
		Expect(allowed).To(ContainElement(user))
		Expect(allowed).To(HaveEach(BeElementOf(user, systemSID, adminsSID)))
	})

	It("Should restrict a key file that its folder lets everyone open", func() {
		setDACL(filepath.Dir(path), "D:(A;OICI;FA;;;WD)", 0)
		k := writeKey()
		_, _, allowed := readDACL(path)
		Expect(allowed).To(ContainElement(everyoneSID))
		Expect(secret.LoadEncryptionKey(alamos.Instrumentation{}, path)).To(Equal(k))
		protected, owner, allowed := readDACL(path)
		Expect(protected).To(BeTrue())
		Expect(allowed).To(ContainElement(user))
		Expect(allowed).To(ContainElement(owner))
		Expect(allowed).To(HaveEach(BeElementOf(user, owner, systemSID, adminsSID)))
	})

	It("Should keep access that the key file's own entries give", func() {
		k := writeKey()
		setDACL(
			path,
			"D:P(A;;FA;;;"+user+")(A;;FR;;;WD)",
			windows.PROTECTED_DACL_SECURITY_INFORMATION,
		)
		Expect(secret.LoadEncryptionKey(alamos.Instrumentation{}, path)).To(Equal(k))
		_, _, allowed := readDACL(path)
		Expect(allowed).To(ConsistOf(user, everyoneSID))
	})

	It("Should remove inherited access and keep the key file's own entries", func() {
		setDACL(filepath.Dir(path), "D:(A;OICI;FA;;;WD)", 0)
		k := writeKey()
		setDACL(path, "D:(A;;FR;;;BU)", 0)
		_, _, allowed := readDACL(path)
		Expect(allowed).To(ContainElements(usersSID, everyoneSID))
		Expect(secret.LoadEncryptionKey(alamos.Instrumentation{}, path)).To(Equal(k))
		protected, owner, allowed := readDACL(path)
		Expect(protected).To(BeTrue())
		Expect(allowed).To(ContainElements(usersSID, user))
		Expect(allowed).To(ContainElement(owner))
		Expect(allowed).To(
			HaveEach(BeElementOf(usersSID, user, owner, systemSID, adminsSID)),
		)
	})

	It("Should return the key when it cannot restrict the key file", func() {
		if windows.GetCurrentProcessToken().IsElevated() {
			Skip("an elevated process can always change the DACL")
		}
		setDACL(
			filepath.Dir(path),
			"D:P(A;;FA;;;"+user+")(A;OICIIO;FR;;;WD)",
			windows.PROTECTED_DACL_SECURITY_INFORMATION,
		)
		k := writeKey()
		setDACL(path, "D:(A;;FR;;;OW)", 0)
		Expect(secret.LoadEncryptionKey(alamos.Instrumentation{}, path)).To(Equal(k))
		protected, _, allowed := readDACL(path)
		Expect(protected).To(BeFalse())
		Expect(allowed).To(ContainElement(everyoneSID))
	})

	It("Should fail when it cannot create the key file in its folder", func() {
		setDACL(
			filepath.Dir(path),
			"D:P(A;;FR;;;"+user+")",
			windows.PROTECTED_DACL_SECURITY_INFORMATION,
		)
		Expect(secret.LoadEncryptionKey(alamos.Instrumentation{}, path)).Error().
			To(MatchError(os.ErrPermission))
	})

	It("Should not change an existing key file that is already restricted", func() {
		k := writeKey()
		setDACL(
			path,
			"D:P(A;;FA;;;"+user+")",
			windows.PROTECTED_DACL_SECURITY_INFORMATION,
		)
		Expect(secret.LoadEncryptionKey(alamos.Instrumentation{}, path)).To(Equal(k))
		protected, _, allowed := readDACL(path)
		Expect(protected).To(BeTrue())
		Expect(allowed).To(ConsistOf(user))
	})
})

var _ = Describe("CreateDir", func() {
	It("Should create a folder whose files only trusted accounts can open", func() {
		parent := GinkgoT().TempDir()
		setDACL(parent, "D:(A;OICI;FA;;;WD)", 0)
		dir := filepath.Join(parent, "logs")
		Expect(secret.CreateDir(dir)).To(Succeed())
		user := processUserSID()
		protected, _, allowed := readDACL(dir)
		Expect(protected).To(BeTrue())
		Expect(allowed).To(ConsistOf(user, systemSID, adminsSID))
		file := filepath.Join(dir, "synnax.log")
		Expect(os.WriteFile(file, []byte("entry"), xfs.UserRW)).To(Succeed())
		_, _, allowed = readDACL(file)
		Expect(allowed).To(ConsistOf(user, systemSID, adminsSID))
	})

	It("Should create a folder with a path of 248 characters or more", func() {
		parent := GinkgoT().TempDir()
		dir := filepath.Join(parent, strings.Repeat("a", 250-len(parent)-1))
		Expect(secret.CreateDir(dir)).To(Succeed())
		protected, _, _ := readDACL(dir)
		Expect(protected).To(BeTrue())
	})

	It("Should not change a folder that exists", func() {
		dir := GinkgoT().TempDir()
		setDACL(dir, "D:(A;OICI;FA;;;WD)", 0)
		Expect(secret.CreateDir(dir)).To(Succeed())
		_, _, allowed := readDACL(dir)
		Expect(allowed).To(ContainElement(everyoneSID))
	})
})
