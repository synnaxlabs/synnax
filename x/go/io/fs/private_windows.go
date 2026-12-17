// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package fs

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The local service runs as SYSTEM, and an administrator can take ownership of any
// file, so the two accounts get no access to a file that they could not get.
const (
	systemSID = "S-1-5-18"
	adminsSID = "S-1-5-32-544"
)

// TrustedSIDs returns SYSTEM, the local Administrators group, the user of this process,
// and the extra SIDs, each once.
func TrustedSIDs(extra ...*windows.SID) ([]string, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	sids := []string{systemSID, adminsSID}
	for _, sid := range append([]*windows.SID{user.User.Sid}, extra...) {
		if s := sid.String(); !slices.Contains(sids, s) {
			sids = append(sids, s)
		}
	}
	return sids, nil
}

// ProtectedDescriptor returns a security descriptor with a protected DACL that gives
// full access to sids and to no one else. aceFlags are the SDDL flags of each entry,
// such as "OICI" for entries that the files and folders in a folder inherit.
func ProtectedDescriptor(
	sids []string,
	aceFlags string,
) (*windows.SECURITY_DESCRIPTOR, error) {
	var sddl strings.Builder
	sddl.WriteString("D:P")
	for _, sid := range sids {
		sddl.WriteString("(A;" + aceFlags + ";FA;;;" + sid + ")")
	}
	return windows.SecurityDescriptorFromString(sddl.String())
}

// SecurityAttributes returns security attributes that hold the descriptor that
// ProtectedDescriptor returns for sids and aceFlags.
func SecurityAttributes(
	sids []string,
	aceFlags string,
) (*windows.SecurityAttributes, error) {
	sd, err := ProtectedDescriptor(sids, aceFlags)
	if err != nil {
		return nil, err
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	return sa, nil
}

// mkdirPrivate creates the folder at path. Only SYSTEM, the local Administrators
// group, and the user of this process can open it or the files that it holds.
func mkdirPrivate(path string) error {
	sids, err := TrustedSIDs()
	if err != nil {
		return err
	}
	sa, err := SecurityAttributes(sids, "OICI")
	if err != nil {
		return err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	p, err := windows.UTF16PtrFromString(extendedLength(abs))
	if err != nil {
		return err
	}
	if err = windows.CreateDirectory(p, sa); err != nil {
		return &os.PathError{Op: "mkdir", Path: path, Err: err}
	}
	return nil
}

// extendedLength returns the absolute path abs in the \\?\ form, which turns off the
// limit on path length.
func extendedLength(abs string) string {
	switch {
	case strings.HasPrefix(abs, `\\?\`):
		return abs
	case strings.HasPrefix(abs, `\\`):
		return `\\?\UNC\` + abs[2:]
	default:
		return `\\?\` + abs
	}
}
