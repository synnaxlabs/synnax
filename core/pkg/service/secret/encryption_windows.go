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
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unsafe"

	"github.com/synnaxlabs/alamos"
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
// full access to sids and to no one else. aceFlags are the SDDL flags of each entry,
// such as "OICI" for entries that the files and folders in a folder inherit.
func protectedDescriptor(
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

func securityAttributes(
	sids []string,
	aceFlags string,
) (*windows.SecurityAttributes, error) {
	sd, err := protectedDescriptor(sids, aceFlags)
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
	sids, err := trustedSIDs()
	if err != nil {
		return err
	}
	sa, err := securityAttributes(sids, "OICI")
	if err != nil {
		return err
	}
	// A path of 248 characters or more needs the \\?\ prefix, which turns off the
	// limit on path length.
	long := path
	if len(path) >= 248 && filepath.IsAbs(path) && !strings.HasPrefix(path, `\\`) {
		long = `\\?\` + path
	}
	p, err := windows.UTF16PtrFromString(long)
	if err != nil {
		return err
	}
	if err = windows.CreateDirectory(p, sa); err != nil {
		return &os.PathError{Op: "mkdir", Path: path, Err: err}
	}
	return nil
}

// createTemp creates a new file in dir whose name starts with prefix. From the moment
// the file exists, only SYSTEM, the local Administrators group, and the user of this
// process can open it.
func createTemp(dir, prefix string) (*os.File, error) {
	sids, err := trustedSIDs()
	if err != nil {
		return nil, err
	}
	sa, err := securityAttributes(sids, "")
	if err != nil {
		return nil, err
	}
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

// restrictToOwner removes access to the file at path that other accounts get from its
// folder. Other accounts are all except its owner, the user of this process, SYSTEM,
// and the local Administrators group. It logs when it changes the access. It logs a
// warning when it cannot, and when the file's own entries give access to other
// accounts, because an operator set those entries and the Core can still run.
func restrictToOwner(ins alamos.Instrumentation, path string) {
	changed, explicit, err := restrictDACL(path)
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
	if explicit {
		ins.L.Warn(
			"the secrets key file's own access entries give access to other accounts",
			zap.String("path", path),
		)
	}
}

// restrictDACL gives the file at path a protected DACL when its DACL is empty or
// inherits access for an untrusted SID. The new DACL keeps the file's own entries and
// gives full access to the trusted SIDs. It returns whether it changed the DACL, and
// whether an entry that is not inherited gives access to an untrusted SID.
func restrictDACL(path string) (changed, explicit bool, err error) {
	sd, err := windows.GetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION,
	)
	if err != nil {
		return false, false, err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return false, false, err
	}
	sids, err := trustedSIDs(owner)
	if err != nil {
		return false, false, err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return false, false, err
	}
	trusted, err := protectedDescriptor(sids, "")
	if err != nil {
		return false, false, err
	}
	restricted, _, err := trusted.DACL()
	if err != nil {
		return false, false, err
	}
	if dacl != nil {
		var inherited bool
		if inherited, explicit, err = untrustedAccess(dacl, sids); err != nil {
			return false, false, err
		}
		if !inherited {
			return false, explicit, nil
		}
		if restricted, err = withoutInherited(dacl, restricted); err != nil {
			return false, false, err
		}
	}
	if err = windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil,
		nil,
		restricted,
		nil,
	); err != nil {
		return false, false, err
	}
	return true, explicit, nil
}

// untrustedAccess returns whether an inherited entry of dacl allows access to a SID
// outside sids, and whether an entry that is not inherited does. An entry of a type
// that it cannot read counts as one that allows access.
func untrustedAccess(
	dacl *windows.ACL,
	sids []string,
) (inherited, explicit bool, err error) {
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err = windows.GetAce(dacl, i, &ace); err != nil {
			return false, false, err
		}
		switch ace.Header.AceType {
		case windows.ACCESS_DENIED_ACE_TYPE:
			continue
		case windows.ACCESS_ALLOWED_ACE_TYPE:
			sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
			if slices.Contains(sids, sid.String()) {
				continue
			}
		}
		if ace.Header.AceFlags&windows.INHERITED_ACE != 0 {
			inherited = true
		} else {
			explicit = true
		}
	}
	return inherited, explicit, nil
}

// aclHeaderSize is the size of the ACL header that comes before the entries.
const aclHeaderSize = 8

// withoutInherited returns an ACL with each entry of dacl that is not inherited, in
// its order, and then each entry of extra.
func withoutInherited(dacl, extra *windows.ACL) (*windows.ACL, error) {
	var aces []byte
	var count uint16
	appendACEs := func(acl *windows.ACL, skipInherited bool) error {
		for i := range uint32(acl.AceCount) {
			var ace *windows.ACCESS_ALLOWED_ACE
			if err := windows.GetAce(acl, i, &ace); err != nil {
				return err
			}
			if skipInherited && ace.Header.AceFlags&windows.INHERITED_ACE != 0 {
				continue
			}
			b := unsafe.Slice((*byte)(unsafe.Pointer(ace)), ace.Header.AceSize)
			aces = append(aces, b...)
			count++
		}
		return nil
	}
	if err := appendACEs(dacl, true); err != nil {
		return nil, err
	}
	if err := appendACEs(extra, false); err != nil {
		return nil, err
	}
	buf := slices.Concat(make([]byte, aclHeaderSize), aces)
	// An ACL that holds object entries has a higher revision, so the result takes the
	// higher revision of the two.
	buf[0] = max(aclRevision(dacl), aclRevision(extra))
	binary.LittleEndian.PutUint16(buf[2:], uint16(len(buf)))
	binary.LittleEndian.PutUint16(buf[4:], count)
	return (*windows.ACL)(unsafe.Pointer(&buf[0])), nil
}

// aclRevision returns the revision of acl, which is the first byte of its header.
func aclRevision(acl *windows.ACL) byte { return *(*byte)(unsafe.Pointer(acl)) }
