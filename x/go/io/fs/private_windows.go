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
	"encoding/binary"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"unsafe"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
	"golang.org/x/sys/windows"
)

// The local service runs as SYSTEM, and an administrator can take ownership of any
// file, so the two accounts get no access to a file that they could not get.
const (
	systemSID = "S-1-5-18"
	adminsSID = "S-1-5-32-544"
)

// TrustedSIDs returns SYSTEM, the local Administrators group, and the user of this
// process, each once.
func TrustedSIDs() ([]string, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	return withSID([]string{systemSID, adminsSID}, user.User.Sid), nil
}

// withSID returns sids with sid, once.
func withSID(sids []string, sid *windows.SID) []string {
	s := sid.String()
	if slices.Contains(sids, s) {
		return sids
	}
	return append(slices.Clip(sids), s)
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

// SecurityAttributes returns security attributes with a protected DACL that gives full
// access to sids and to no one else. aceFlags are the SDDL flags of each entry, such as
// "OICI" for entries that the files and folders in a folder inherit.
func SecurityAttributes(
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

// Restriction is the outcome of RestrictFile or RestrictDir.
type Restriction struct {
	// Owner is the SID of the owner of the file or folder, which keeps full access.
	Owner string
	// Changed tells whether the access changed.
	Changed bool
	// Explicit tells whether the own entries of the file or folder give access to other
	// accounts. They stay.
	Explicit bool
}

// RestrictFile removes the access to the file at path that other accounts inherit from
// its folder. Other accounts are all except its owner, the user of this process,
// SYSTEM, and the local Administrators group.
func RestrictFile(path string) (Restriction, error) {
	sids, err := TrustedSIDs()
	if err != nil {
		return Restriction{}, err
	}
	dacl, r, err := restrictedDACL(path, sids, "", false)
	if err != nil || dacl == nil {
		return r, err
	}
	if err = setProtectedDACL(path, dacl); err != nil {
		return Restriction{}, err
	}
	r.Changed = true
	return r, nil
}

// restrictingFile marks a folder that RestrictDir did not finish. Windows changes the
// files in a folder one by one, and does not document if the folder changes first.
const restrictingFile = "RESTRICTING"

// RestrictDir removes the access to the folder at path, and to all that it holds, that
// other accounts inherit from its parent. Other accounts are all except its owner, the
// user of this process, SYSTEM, and the local Administrators group. An administrator
// that runs this process gets access only through the group. RestrictDir creates the
// folder and its missing parents if they do not exist, and follows a link at path.
//
// The change takes time for each file in the folder. When it stops partway, it leaves a
// file named RESTRICTING in the folder, and the next RestrictDir changes all files.
//
// RestrictDir returns validate.ErrValidation when path, or the folder that it leads to
// through links and mapped drives, is not on a local drive or is the root of one. On a
// network share, the service has an account of its own, which could lose its access.
// RestrictDir fails if a file is at path, and if path is a link to a folder that does
// not exist.
func RestrictDir(path string) (Restriction, error) {
	path = filepath.Clean(path)
	err := checkLocalDir(path)
	if err != nil {
		return Restriction{}, err
	}
	if err = os.MkdirAll(path, 0o755); err != nil {
		return Restriction{}, err
	}
	// A link has access entries of its own, which do not protect its target. A mapped
	// drive, or a link above path, can lead to a network share.
	if path, err = finalPath(path); err != nil {
		return Restriction{}, err
	}
	if err = checkLocalDir(path); err != nil {
		return Restriction{}, err
	}
	sids := []string{systemSID, adminsSID}
	admin, err := isAdmin()
	if err != nil {
		return Restriction{}, err
	}
	if !admin {
		if sids, err = TrustedSIDs(); err != nil {
			return Restriction{}, err
		}
	}
	marker := filepath.Join(path, restrictingFile)
	_, err = os.Lstat(marker)
	unfinished := !errors.Is(err, os.ErrNotExist)
	dacl, r, err := restrictedDACL(path, sids, "OICI", unfinished)
	if err != nil || dacl == nil {
		return r, err
	}
	// Another account can make a folder or a link with the name of the marker while it
	// still has access, so do not write to a marker that exists.
	if !unfinished {
		if err = os.WriteFile(marker, nil, UserRW); err != nil {
			return Restriction{}, err
		}
	}
	// This also replaces the entries that the files and folders in path inherit.
	if err = setProtectedDACL(path, dacl); err != nil {
		return Restriction{}, err
	}
	if err = os.RemoveAll(marker); err != nil {
		return Restriction{}, err
	}
	r.Changed = true
	return r, nil
}

// checkLocalDir returns validate.ErrValidation unless path has a drive letter and is
// not the root of the drive.
func checkLocalDir(path string) error {
	if filepath.IsAbs(path) && !strings.HasPrefix(path, `\\`) &&
		filepath.Dir(path) != path {
		return nil
	}
	return errors.Wrapf(
		validate.ErrValidation,
		"%s must be an absolute path to a folder on a local drive, not to its root",
		path,
	)
}

// finalPath returns the path of the file or folder at path, with no links in it.
func finalPath(path string) (_ string, err error) {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Combine(err, f.Close()) }()
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(
		windows.Handle(f.Fd()),
		&buf[0],
		uint32(len(buf)),
		0,
	)
	if err != nil {
		return "", &os.PathError{Op: "finalpath", Path: path, Err: err}
	}
	final := windows.UTF16ToString(buf[:n])
	if share, ok := strings.CutPrefix(final, `\\?\UNC\`); ok {
		return `\\` + share, nil
	}
	return strings.TrimPrefix(final, `\\?\`), nil
}

// isAdmin reports whether this process has the rights of the local Administrators
// group.
func isAdmin() (bool, error) {
	admins, err := windows.StringToSid(adminsSID)
	if err != nil {
		return false, err
	}
	// The zero token stands for the token of the process.
	return windows.Token(0).IsMember(admins)
}

// UntrustedAccount returns the name of the user with sid, such as HOST\user. The name
// is empty when sid is SYSTEM, the user of this process, or the local Administrators
// group or a member of it. UntrustedAccount fails for a group that is not one of them,
// and for a SID that Windows cannot look up.
func UntrustedAccount(sid string) (name string, err error) {
	sids, err := TrustedSIDs()
	if err != nil || slices.Contains(sids, sid) {
		return "", err
	}
	account, err := user.LookupId(sid)
	if err != nil {
		return "", err
	}
	groups, err := account.GroupIds()
	if err != nil || slices.Contains(groups, adminsSID) {
		return "", err
	}
	return account.Username, nil
}

// restrictedDACL returns a new DACL for the file or folder at path when its DACL is
// empty, when it inherits access for a SID other than sids and its owner, or with
// force. Otherwise it returns nil. The new DACL keeps the own entries of the file or
// folder and gives full access to sids and the owner, with aceFlags.
func restrictedDACL(
	path string,
	sids []string,
	aceFlags string,
	force bool,
) (*windows.ACL, Restriction, error) {
	sd, err := windows.GetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION,
	)
	if err != nil {
		return nil, Restriction{}, err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return nil, Restriction{}, err
	}
	sids = withSID(sids, owner)
	dacl, _, err := sd.DACL()
	if err != nil {
		return nil, Restriction{}, err
	}
	trusted, err := protectedDescriptor(sids, aceFlags)
	if err != nil {
		return nil, Restriction{}, err
	}
	restricted, _, err := trusted.DACL()
	if err != nil {
		return nil, Restriction{}, err
	}
	r := Restriction{Owner: owner.String()}
	if dacl == nil {
		return restricted, r, nil
	}
	var inherited bool
	if inherited, r.Explicit, err = untrustedAccess(dacl, sids); err != nil {
		return nil, Restriction{}, err
	}
	if !inherited && !force {
		return nil, r, nil
	}
	// With force, dacl can hold the entries of sids already. A second one changes no
	// access.
	if restricted, err = withoutInherited(dacl, restricted); err != nil {
		return nil, Restriction{}, err
	}
	return restricted, r, nil
}

// setProtectedDACL gives the file or folder at path dacl, and stops it from inheriting
// entries.
func setProtectedDACL(path string, dacl *windows.ACL) error {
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

// untrustedAccess returns whether an inherited entry of dacl allows access to a SID
// outside sids, and whether an entry that is not inherited does. An entry of a type
// that it cannot read counts as one that allows access.
func untrustedAccess(
	dacl *windows.ACL,
	sids []string,
) (inherited, explicit bool, err error) {
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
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
