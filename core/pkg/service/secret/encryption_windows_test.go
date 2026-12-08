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
	"unsafe"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/sys/windows"
)

// daclSIDs returns whether the DACL of the file at path is protected, and the SID of
// each of its access-allowed entries.
func daclSIDs(path string) (bool, []string) {
	sd := MustSucceed(windows.GetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION,
	))
	control, _ := MustSucceed2(sd.Control())
	dacl, _ := MustSucceed2(sd.DACL())
	sids := make([]string, 0, dacl.AceCount)
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		Expect(windows.GetAce(dacl, i, &ace)).To(Succeed())
		Expect(ace.Header.AceType).To(BeEquivalentTo(windows.ACCESS_ALLOWED_ACE_TYPE))
		sids = append(sids, (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String())
	}
	return control&windows.SE_DACL_PROTECTED != 0, sids
}

func expectOwnerOnly(path string) {
	user := MustSucceed(windows.GetCurrentProcessToken().GetTokenUser())
	system := MustSucceed(windows.CreateWellKnownSid(windows.WinLocalSystemSid))
	admins := MustSucceed(
		windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid),
	)
	protected, sids := daclSIDs(path)
	Expect(protected).To(BeTrue())
	Expect(sids).To(ContainElement(user.User.Sid.String()))
	Expect(sids).To(HaveEach(BeElementOf(
		user.User.Sid.String(),
		system.String(),
		admins.String(),
	)))
}

var _ = Describe("LoadEncryptionKey", func() {
	var path string
	BeforeEach(func() {
		path = filepath.Join(GinkgoT().TempDir(), "secrets.key")
	})

	It("Should create the key file with access only for its owner", func() {
		MustSucceed(secret.LoadEncryptionKey(alamos.Instrumentation{}, path))
		expectOwnerOnly(path)
	})

	It("Should restrict an existing key file that everyone can read", func() {
		k := secret.NewEncryptionKey()
		encoded := []byte(base64.StdEncoding.EncodeToString(k[:]))
		Expect(os.WriteFile(path, encoded, xfs.UserRW)).To(Succeed())
		everyone := MustSucceed(windows.SecurityDescriptorFromString("D:(A;;FA;;;WD)"))
		dacl, _ := MustSucceed2(everyone.DACL())
		Expect(windows.SetNamedSecurityInfo(
			path,
			windows.SE_FILE_OBJECT,
			windows.DACL_SECURITY_INFORMATION,
			nil,
			nil,
			dacl,
			nil,
		)).To(Succeed())
		_, sids := daclSIDs(path)
		Expect(sids).To(ContainElement("S-1-1-0"))
		Expect(secret.LoadEncryptionKey(alamos.Instrumentation{}, path)).To(Equal(k))
		expectOwnerOnly(path)
	})
})
