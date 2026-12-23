// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package installation

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unsafe"

	"github.com/synnaxlabs/x/errors"
	"golang.org/x/sys/windows"
)

// StateDir returns the state folder of the Core that runs as a service on this
// computer.
func StateDir() string {
	programData := os.Getenv("ProgramData")
	if programData == "" {
		programData = `C:\ProgramData`
	}
	return filepath.Join(programData, "Synnax", "state")
}

const (
	systemSID = "S-1-5-18"
	adminsSID = "S-1-5-32-544"
)

// folderSDDL gives the state folder to the local Administrators group. SYSTEM and that
// group have full access, and users of the computer can read. The folder inherits no
// entry of its parent, which is closed to users.
const folderSDDL = "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FRFX;;;BU)"

// secureDir makes the state folder at dir, with the owner and the access of folderSDDL.
// Any user of Windows can create a folder below ProgramData first, and its owner keeps
// the right to change it. So secureDir deletes a folder that has another owner than
// SYSTEM or the local Administrators group, with all that it holds.
func secureDir(dir string) error {
	want, err := windows.SecurityDescriptorFromString(folderSDDL)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	trusted, err := hasTrustedOwner(dir)
	if err != nil {
		return err
	}
	if !trusted {
		if err = os.RemoveAll(dir); err != nil {
			return err
		}
		return createDir(dir, want)
	}
	got, err := windows.GetNamedSecurityInfo(
		dir,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION,
	)
	if err != nil {
		return err
	}
	if daclText(got) == daclText(want) {
		return nil
	}
	dacl, _, err := want.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(
		dir,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil,
		nil,
		dacl,
		nil,
	)
}

// hasTrustedOwner reports whether dir is a folder, and not a link, that SYSTEM or the
// local Administrators group owns.
func hasTrustedOwner(dir string) (bool, error) {
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || !info.IsDir() {
		return false, err
	}
	sd, err := windows.GetNamedSecurityInfo(
		dir,
		windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION,
	)
	if err != nil {
		return false, err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return false, err
	}
	return slices.Contains([]string{systemSID, adminsSID}, owner.String()), nil
}

// createDir creates the folder dir with the security descriptor sd. It fails when a
// file or a folder is at dir.
func createDir(dir string, sd *windows.SECURITY_DESCRIPTOR) error {
	path, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	if err = windows.CreateDirectory(path, sa); err != nil {
		return &os.PathError{Op: "mkdir", Path: dir, Err: err}
	}
	return nil
}

// daclText returns the access entries of sd as text. It drops the flag that Windows
// adds when it copies the entries to the files in a folder.
func daclText(sd *windows.SECURITY_DESCRIPTOR) string {
	_, dacl, _ := strings.Cut(sd.String(), "D:")
	return strings.Replace(dacl, "AI", "", 1)
}
