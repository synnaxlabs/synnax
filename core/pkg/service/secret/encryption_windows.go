// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows

package secret

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"unsafe"

	"github.com/synnaxlabs/alamos"
	"go.uber.org/zap"
	"golang.org/x/sys/windows"
)

// syncDir does nothing, because Windows cannot flush a directory opened for reading.
func syncDir(string) error { return nil }

// ownerOnlyDescriptor returns a security descriptor with a protected DACL. The DACL
// gives full access to the user of this process, SYSTEM, and the local Administrators
// group, and to no one else. The Windows service runs as SYSTEM, and an administrator
// can take ownership of any file, so the two groups get no access they could not get.
func ownerOnlyDescriptor() (*windows.SECURITY_DESCRIPTOR, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	sddl := "D:P(A;;FA;;;SY)(A;;FA;;;BA)"
	sid := user.User.Sid
	if !sid.IsWellKnown(windows.WinLocalSystemSid) &&
		!sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
		sddl += "(A;;FA;;;" + sid.String() + ")"
	}
	return windows.SecurityDescriptorFromString(sddl)
}

// createTemp creates a new file in dir whose name starts with prefix. The file has the
// DACL of ownerOnlyDescriptor from the moment it exists.
func createTemp(dir, prefix string) (*os.File, error) {
	sd, err := ownerOnlyDescriptor()
	if err != nil {
		return nil, err
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	name := filepath.Join(dir, prefix+rand.Text()+".tmp")
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(
		p,
		windows.GENERIC_WRITE,
		0,
		sa,
		windows.CREATE_NEW,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return nil, &os.PathError{Op: "createtemp", Path: name, Err: err}
	}
	return os.NewFile(uintptr(h), name), nil
}

// restrictToOwner gives the file at path the DACL of ownerOnlyDescriptor. It logs a
// warning to ins when it cannot, because the Core can still run with the key.
func restrictToOwner(ins alamos.Instrumentation, path string) {
	if err := setOwnerOnlyDACL(path); err != nil {
		ins.L.Warn(
			"could not restrict the secrets key file to its owner",
			zap.String("path", path),
			zap.Error(err),
		)
	}
}

func setOwnerOnlyDACL(path string) error {
	sd, err := ownerOnlyDescriptor()
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil,
		nil,
		dacl,
		nil,
	)
}
