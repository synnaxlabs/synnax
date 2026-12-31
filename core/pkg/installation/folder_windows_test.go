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
	"encoding/json/v2"
	"os"
	"os/exec"
	"path/filepath"
	"unsafe"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/installation"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/sys/windows"
)

const (
	systemSID = "S-1-5-18"
	adminsSID = "S-1-5-32-544"
	usersSID  = "S-1-5-32-545"
	// readAccess is the file access that lets an account read and list, and no more.
	readAccess = windows.ACCESS_MASK(
		windows.FILE_GENERIC_READ | windows.FILE_GENERIC_EXECUTE,
	)
	// fullAccess is every right to a file.
	fullAccess = windows.ACCESS_MASK(windows.STANDARD_RIGHTS_ALL | 0x1FF)
)

// access returns the owner of path, and the rights that each account has to it.
func access(path string) (string, map[string]windows.ACCESS_MASK) {
	GinkgoHelper()
	sd := MustSucceed(windows.GetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION,
	))
	owner, _ := MustSucceed2(sd.Owner())
	dacl, _ := MustSucceed2(sd.DACL())
	rights := make(map[string]windows.ACCESS_MASK)
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		Expect(windows.GetAce(dacl, i, &ace)).To(Succeed())
		Expect(ace.Header.AceType).To(BeEquivalentTo(windows.ACCESS_ALLOWED_ACE_TYPE))
		rights[(*windows.SID)(unsafe.Pointer(&ace.SidStart)).String()] |= ace.Mask
	}
	return owner.String(), rights
}

// setSecurity gives path the owner and the access entries in sddl.
func setSecurity(path, sddl string) {
	GinkgoHelper()
	sd := MustSucceed(windows.SecurityDescriptorFromString(sddl))
	owner, _ := MustSucceed2(sd.Owner())
	dacl, _ := MustSucceed2(sd.DACL())
	Expect(windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|
			windows.DACL_SECURITY_INFORMATION|
			windows.PROTECTED_DACL_SECURITY_INFORMATION,
		owner,
		nil,
		dacl,
		nil,
	)).To(Succeed())
}

var _ = Describe("StateDir", func() {
	It("Should be in the config folder of the service", func() {
		GinkgoT().Setenv("ProgramData", `D:\Shared`)
		Expect(installation.StateDir()).To(Equal(`D:\Shared\Synnax\state`))
	})

	It("Should be the folder that the management tool reads", func() {
		var contract struct {
			Windows struct {
				StateFolder string `json:"state_folder"`
			} `json:"windows"`
		}
		Expect(json.Unmarshal(readSample("requests.json"), &contract)).To(Succeed())
		GinkgoT().Setenv("ProgramData", "")
		Expect(installation.StateDir()).To(Equal(contract.Windows.StateFolder))
	})
})

var _ = Describe("Access to the state folder", func() {
	var dir string
	hold := installation.Hold{StartType: installation.StartTypeAutomatic}
	want := map[string]windows.ACCESS_MASK{
		systemSID: fullAccess,
		adminsSID: fullAccess,
		usersSID:  readAccess,
	}
	BeforeEach(func() { dir = filepath.Join(GinkgoT().TempDir(), "Synnax", "state") })

	expectSecure := func() {
		GinkgoHelper()
		owner, rights := access(dir)
		Expect(owner).To(Equal(adminsSID))
		Expect(rights).To(Equal(want))
		owner, rights = access(filepath.Join(dir, "hold.json"))
		Expect(owner).To(Equal(adminsSID))
		Expect(rights).To(Equal(want))
	}

	It("Should let users read, and only administrators write", func() {
		Expect(installation.WriteHold(dir, hold)).To(Succeed())
		expectSecure()
	})

	It("Should let users read the copies, and only administrators write", func() {
		parent := GinkgoT().TempDir()
		config := filepath.Join(parent, "config.yaml")
		crash := filepath.Join(parent, installation.CrashLogFile)
		Expect(os.WriteFile(config, []byte("listen: localhost:9090\n"), 0o600)).
			To(Succeed())
		Expect(os.WriteFile(crash, []byte("panic\n"), 0o600)).To(Succeed())
		var copies installation.Copies
		Expect(copies.Open(installation.CopiesConfig{
			Dir:          dir,
			ConfigPath:   config,
			CrashLogPath: crash,
		})).To(Succeed())
		Expect(copies.Close()).To(Succeed())
		paths := MustSucceed(installation.FindCopies(dir))
		for _, path := range []string{paths.Config, paths.Log, paths.CrashLog} {
			owner, rights := access(path)
			Expect(owner).To(Equal(adminsSID), path)
			Expect(rights).To(Equal(want), path)
		}
	})

	It("Should take no access from a folder that is closed to users", func() {
		parent := filepath.Dir(dir)
		Expect(os.Mkdir(parent, 0o755)).To(Succeed())
		setSecurity(parent, "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
		Expect(installation.WriteHold(dir, hold)).To(Succeed())
		expectSecure()
	})

	It("Should put the access of an administrator's folder right", func() {
		Expect(os.MkdirAll(dir, 0o755)).To(Succeed())
		setSecurity(dir, "O:BAD:P(A;OICI;FA;;;WD)")
		Expect(installation.WriteHold(dir, hold)).To(Succeed())
		expectSecure()
	})

	Describe("What a user made first", func() {
		var other, sddl string
		BeforeEach(func() {
			user := MustSucceed(windows.GetCurrentProcessToken().GetTokenUser())
			sid := user.User.Sid.String()
			if sid == systemSID {
				Skip("SYSTEM owns no file that the Core does not trust")
			}
			sddl = "O:" + sid + "D:P(A;OICI;FA;;;WD)"
			other = filepath.Join(GinkgoT().TempDir(), "other")
			Expect(os.Mkdir(other, 0o755)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(other, "keep"), nil, 0o644)).To(Succeed())
			Expect(os.MkdirAll(filepath.Dir(dir), 0o755)).To(Succeed())
		})
		// link makes a junction, which needs no administrator, from path to other.
		link := func(path string) {
			GinkgoHelper()
			Expect(exec.Command("cmd", "/c", "mklink", "/J", path, other).
				CombinedOutput()).Error().ToNot(HaveOccurred())
		}
		AfterEach(func() {
			Expect(filepath.Join(other, "keep")).To(BeAnExistingFile())
		})

		It("Should replace the folder", func() {
			planted := filepath.Join(dir, "core.json")
			Expect(os.Mkdir(dir, 0o755)).To(Succeed())
			Expect(os.WriteFile(planted, []byte("{}"), 0o644)).To(Succeed())
			setSecurity(dir, sddl)
			Expect(installation.ReadState(dir)).To(BeNil())
			Expect(installation.FindCopies(dir)).To(BeZero())
			Expect(installation.WriteHold(dir, hold)).To(Succeed())
			expectSecure()
			Expect(planted).ToNot(BeAnExistingFile())
		})

		It("Should replace a link with the name of the folder", func() {
			link(dir)
			Expect(installation.WriteHold(dir, hold)).To(Succeed())
			expectSecure()
			Expect(filepath.Join(other, "hold.json")).ToNot(BeAnExistingFile())
		})

		It("Should delete files and links in a folder that was open", func() {
			Expect(installation.WriteHold(dir, hold)).To(Succeed())
			setSecurity(dir, "O:BAD:P(A;OICI;FA;;;WD)")
			planted := filepath.Join(dir, "core.json")
			Expect(os.WriteFile(planted, []byte("{}"), 0o644)).To(Succeed())
			setSecurity(planted, sddl)
			link(filepath.Join(dir, "core.json.tmp"))
			Expect(installation.WriteHold(dir, hold)).To(Succeed())
			expectSecure()
			Expect(MustSucceed(os.ReadDir(dir))).
				To(ConsistOf(HaveField("Name()", "hold.json")))
		})
	})

	It("Should replace a file with the name of the folder", func() {
		Expect(os.MkdirAll(filepath.Dir(dir), 0o755)).To(Succeed())
		Expect(os.WriteFile(dir, nil, 0o644)).To(Succeed())
		Expect(installation.WriteHold(dir, hold)).To(Succeed())
		expectSecure()
	})
})
