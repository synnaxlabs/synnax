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
	"slices"
	"unsafe"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/x/errors"
	"go.uber.org/zap"
	"golang.org/x/sys/windows"
)

// syncDir does nothing, because Windows cannot flush a directory opened for reading.
func syncDir(string) error { return nil }

// The local service runs as SYSTEM, and an administrator can take ownership of any
// file, so the two accounts get no access to a key file that they could not get.
const (
	systemSID = "S-1-5-18"
	adminsSID = "S-1-5-32-544"
)

// trustedSIDs returns SYSTEM, the local Administrators group, the user of this process,
// and the extra SIDs, each once.
func trustedSIDs(extra ...*windows.SID) ([]string, error) {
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

// protectedDescriptor returns a security descriptor with a protected DACL that gives
// full access to sids and to no one else.
func protectedDescriptor(sids []string) (*windows.SECURITY_DESCRIPTOR, error) {
	sddl := "D:P"
	for _, sid := range sids {
		sddl += "(A;;FA;;;" + sid + ")"
	}
	return windows.SecurityDescriptorFromString(sddl)
}

// createTemp creates a new file in dir whose name starts with prefix. From the moment
// the file exists, only SYSTEM, the local Administrators group, and the user of this
// process can open it.
func createTemp(dir, prefix string) (*os.File, error) {
	sids, err := trustedSIDs()
	if err != nil {
		return nil, err
	}
	sd, err := protectedDescriptor(sids)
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

// errExplicitAccess is the error for a key file whose own DACL entries give access to
// an account other than its trusted ones. An operator set those entries, so the Core
// leaves them.
var errExplicitAccess = errors.New(
	"the key file's own access entries give access to other accounts",
)

// restrictToOwner removes access to the file at path that other accounts get from its
// folder. Other accounts are all except its owner, the user of this process, SYSTEM,
// and the local Administrators group. It logs when it changes the access, and logs a
// warning when it cannot, because the Core can still run with the key.
func restrictToOwner(ins alamos.Instrumentation, path string) {
	changed, err := restrictDACL(path)
	if err != nil {
		ins.L.Warn(
			"could not restrict access to the secrets key file to its owner",
			zap.String("path", path),
			zap.Error(err),
		)
		return
	}
	if changed {
		ins.L.Info(
			"restricted access to the secrets key file to its owner",
			zap.String("path", path),
		)
	}
}

// restrictDACL gives the file at path a protected DACL for its trusted SIDs when its
// DACL is empty or inherits access for another SID. It returns errExplicitAccess when
// an entry that is not inherited gives access to another SID. It returns whether it
// changed the DACL.
func restrictDACL(path string) (bool, error) {
	sd, err := windows.GetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION,
	)
	if err != nil {
		return false, err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return false, err
	}
	sids, err := trustedSIDs(owner)
	if err != nil {
		return false, err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return false, err
	}
	if dacl != nil {
		inherited, explicit := untrustedAccess(dacl, sids)
		if explicit {
			return false, errExplicitAccess
		}
		if !inherited {
			return false, nil
		}
	}
	restricted, err := protectedDescriptor(sids)
	if err != nil {
		return false, err
	}
	if dacl, _, err = restricted.DACL(); err != nil {
		return false, err
	}
	if err = windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil,
		nil,
		dacl,
		nil,
	); err != nil {
		return false, err
	}
	return true, nil
}

// untrustedAccess returns whether an inherited entry of dacl allows access to a SID
// outside sids, and whether an entry that is not inherited does. An allow entry of a
// type that it cannot read counts as one that is not inherited.
func untrustedAccess(dacl *windows.ACL, sids []string) (inherited, explicit bool) {
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return inherited, true
		}
		switch ace.Header.AceType {
		case windows.ACCESS_DENIED_ACE_TYPE:
			continue
		case windows.ACCESS_ALLOWED_ACE_TYPE:
			sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
			if slices.Contains(sids, sid.String()) {
				continue
			}
			if ace.Header.AceFlags&windows.INHERITED_ACE != 0 {
				inherited = true
			} else {
				explicit = true
			}
		default:
			explicit = true
		}
	}
	return inherited, explicit
}
