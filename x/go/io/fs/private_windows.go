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
	"path/filepath"
	"slices"
	"strings"
	"syscall"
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
	return mkdirFor(path, sids)
}

// mkdirFor creates the folder at path. Only sids can open it or the files that it
// holds.
func mkdirFor(path string, sids []string) error {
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
	// Changed tells whether the access changed.
	Changed bool
	// Explicit tells whether the own entries of the file or folder give access to other
	// accounts. They stay.
	Explicit bool
	// Foreign is the path of the first file, folder, or link found in the folder that
	// another account owns. That account can change the access to it. RestrictDir looks
	// for one only when it changes the access to the folder, and leaves it as it is.
	Foreign string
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
	if err = setProtectedDACL(path, nil, dacl); err != nil {
		return Restriction{}, err
	}
	r.Changed = true
	return r, nil
}

// restrictingFile marks a folder that RestrictDir did not finish. Windows changes the
// files in a folder one by one, and does not document if the folder changes first.
const restrictingFile = "RESTRICTING"

// RestrictDir removes the access to the folder at path, and to all that it holds, that
// other accounts inherit from its parent. Other accounts are all except SYSTEM, the
// local Administrators group, and the user of this process. An administrator that runs
// this process gets access only through the group. RestrictDir creates the folder and
// its missing parents if they do not exist, and follows a link at path.
//
// The owner of a folder can always change its access. RestrictDir takes the folder from
// another account that owns it, with none of the access entries that the account could
// have made. It does not take the files and folders in it.
//
// The change takes time for each file in the folder. When it stops partway, it leaves a
// file named RESTRICTING in the folder, and the next RestrictDir changes all files.
//
// RestrictDir returns validate.ErrValidation when path, or the folder that it leads to
// through links and mapped drives, is not on a local drive or is the root of one. On a
// network share, the service has an account of its own, which could lose its access.
// RestrictDir fails if a file is at path, and if path is a link to a folder that does
// not exist.
//
// A link that another account owns can lead to any folder. When such a link is at path
// or above it, RestrictDir returns validate.ErrValidation and changes nothing.
func RestrictDir(path string) (Restriction, error) {
	trusted, err := TrustedSIDs()
	if err != nil {
		return Restriction{}, err
	}
	if path, err = resolveLocalDir(path, trusted); err != nil {
		return Restriction{}, err
	}
	admin, err := isAdmin()
	if err != nil {
		return Restriction{}, err
	}
	sids := trusted
	if admin {
		sids = []string{systemSID, adminsSID}
	}
	marker := filepath.Join(path, restrictingFile)
	info, err := os.Lstat(marker)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Restriction{}, err
	}
	unfinished := err == nil && info.Mode().IsRegular()
	owner, dacl, r, err := restrictedDir(path, sids, unfinished)
	if err != nil || dacl == nil {
		return r, err
	}
	created, err := createMarker(marker)
	if err != nil {
		return Restriction{}, err
	}
	// This also replaces the entries that the files and folders in path inherit.
	if err = setProtectedDACL(path, owner, dacl); err != nil {
		return Restriction{}, err
	}
	if r.Foreign, err = foreignEntry(path, trusted); err != nil {
		return Restriction{}, err
	}
	if created || unfinished {
		if err = RemoveFile(marker); err != nil {
			return Restriction{}, err
		}
	}
	r.Changed = true
	return r, nil
}

// resolveLocalDir creates the folder at path if it does not exist, and returns its path
// with no links in it. It returns validate.ErrValidation when checkLocalDir does, and
// when an account outside trusted owns a link at path or above it.
func resolveLocalDir(path string, trusted []string) (string, error) {
	path = filepath.Clean(path)
	if err := checkLocalDir(path); err != nil {
		return "", err
	}
	if err := checkLinks(path, trusted); err != nil {
		return "", err
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		return "", err
	}
	// A link has access entries of its own, which do not protect its target. A mapped
	// drive, or a link above path, can lead to a network share.
	path, err := finalPath(path)
	if err != nil {
		return "", err
	}
	return path, checkLocalDir(path)
}

// checkLinks returns validate.ErrValidation when an account outside trusted owns a link
// at path or above it.
func checkLinks(path string, trusted []string) error {
	for p := path; filepath.Dir(p) != p; p = filepath.Dir(p) {
		foreign, err := isForeignLink(p, trusted)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if foreign {
			return foreignLinkError(p)
		}
	}
	return nil
}

// restrictedDir returns the new DACL of the folder at path, as restrictedDACL does. If
// an account outside sids owns the folder, it returns the last of sids as the new
// owner, and a DACL with none of the entries that the account could have made.
func restrictedDir(
	path string,
	sids []string,
	force bool,
) (*windows.SID, *windows.ACL, Restriction, error) {
	owner, err := OwnerSID(path)
	if err != nil {
		return nil, nil, Restriction{}, err
	}
	if slices.Contains(sids, owner.String()) {
		dacl, r, err := restrictedDACL(path, sids, "OICI", force)
		return nil, dacl, r, err
	}
	if owner, err = windows.StringToSid(sids[len(sids)-1]); err != nil {
		return nil, nil, Restriction{}, err
	}
	dacl, err := fullAccessDACL(sids, "OICI")
	return owner, dacl, Restriction{}, err
}

// createMarker creates an empty file at path and returns true. It returns false when
// something has the name already, and leaves it as it is. Other accounts can still make
// files and links in the folder, and O_EXCL does not follow a link.
func createMarker(path string) (bool, error) {
	f, err := os.OpenFile(
		filepath.Clean(path),
		os.O_WRONLY|os.O_CREATE|os.O_EXCL,
		UserRW,
	)
	if errors.Is(err, os.ErrExist) || errors.Is(err, syscall.EISDIR) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, f.Close()
}

// foreignEntry returns the path of a file, folder, or link in the folder at path that
// an account outside sids owns, or an empty path when there is none. An entry that it
// cannot read counts as one. It changes nothing: a user could put a link in the place
// of a folder during a change, and lead it out of the folder.
func foreignEntry(path string, sids []string) (string, error) {
	var foreign string
	err := filepath.WalkDir(path, func(p string, _ os.DirEntry, err error) error {
		if err == nil {
			var owner *windows.SID
			if owner, err = OwnerSID(p); err == nil &&
				slices.Contains(sids, owner.String()) {
				return nil
			}
		}
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		foreign = p
		return filepath.SkipAll
	})
	return foreign, err
}

// isForeignLink reports whether a link is at path and an account outside sids owns it.
func isForeignLink(path string, sids []string) (bool, error) {
	info, err := os.Lstat(path)
	if err != nil || info.IsDir() || info.Mode().IsRegular() {
		return false, err
	}
	owner, err := OwnerSID(path)
	if err != nil {
		return false, err
	}
	return !slices.Contains(sids, owner.String()), nil
}

// foreignLinkError returns validate.ErrValidation for a link that another account owns.
func foreignLinkError(link string) error {
	return errors.Wrapf(
		validate.ErrValidation,
		"another account owns the link %s: check where it leads, then run "+
			"`icacls \"%s\" /setowner *%s /L` as an administrator",
		link, link, adminsSID,
	)
}

// OwnerSID returns the owner of the file, folder, or link at path. It does not follow a
// link.
func OwnerSID(path string) (_ *windows.SID, err error) {
	p, err := windows.UTF16PtrFromString(extendedLength(path))
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(
		p,
		windows.READ_CONTROL,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return nil, &os.PathError{Op: "owner", Path: path, Err: err}
	}
	defer func() { err = errors.Combine(err, windows.CloseHandle(h)) }()
	sd, err := windows.GetSecurityInfo(
		h,
		windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION,
	)
	if err != nil {
		return nil, err
	}
	owner, _, err := sd.Owner()
	return owner, err
}

// writeAccess holds each right that lets an account change a file, or give itself the
// right to.
const writeAccess = windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA |
	windows.WRITE_DAC | windows.WRITE_OWNER | windows.GENERIC_WRITE |
	windows.GENERIC_ALL

// WritableByOthers reports whether an account outside sids owns the file at path, or
// has an access entry that lets it change the file. It follows a link.
func WritableByOthers(path string, sids []string) (bool, error) {
	owner, dacl, err := security(path)
	if err != nil {
		return false, err
	}
	// Windows reads a missing DACL as access for every account.
	if dacl == nil || !slices.Contains(sids, owner.String()) {
		return true, nil
	}
	var writable bool
	err = eachUntrusted(dacl, sids, func(ace *windows.ACCESS_ALLOWED_ACE) {
		writable = writable || ace.Mask&writeAccess != 0
	})
	return writable, err
}

func ownByAdmins(path string) error {
	admins, err := windows.StringToSid(adminsSID)
	if err != nil {
		return err
	}
	if err = windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION,
		admins,
		nil,
		nil,
		nil,
	); err != nil {
		return &os.PathError{Op: "chown", Path: path, Err: err}
	}
	return nil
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
	restricted, err := fullAccessDACL(sids, aceFlags)
	if err != nil {
		return nil, Restriction{}, err
	}
	if dacl == nil {
		return restricted, Restriction{}, nil
	}
	var (
		inherited bool
		r         Restriction
	)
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

// fullAccessDACL returns a DACL that gives full access to sids and to no one else, with
// aceFlags as in protectedDescriptor.
func fullAccessDACL(sids []string, aceFlags string) (*windows.ACL, error) {
	sd, err := protectedDescriptor(sids, aceFlags)
	if err != nil {
		return nil, err
	}
	dacl, _, err := sd.DACL()
	if err == nil && dacl == nil {
		// Windows reads a missing DACL as access for every account.
		err = errors.New("the security descriptor has no DACL")
	}
	return dacl, err
}

// setProtectedDACL gives the file or folder at path dacl, and stops it from inheriting
// entries. It also makes owner its owner, unless owner is nil.
func setProtectedDACL(path string, owner *windows.SID, dacl *windows.ACL) error {
	info := windows.SECURITY_INFORMATION(
		windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION,
	)
	if owner != nil {
		info |= windows.OWNER_SECURITY_INFORMATION
	}
	return windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		info,
		owner,
		nil,
		dacl,
		nil,
	)
}

// untrustedAccess returns whether an inherited entry of dacl allows access to a SID
// outside sids, and whether an entry that is not inherited does.
func untrustedAccess(
	dacl *windows.ACL,
	sids []string,
) (inherited, explicit bool, err error) {
	err = eachUntrusted(dacl, sids, func(ace *windows.ACCESS_ALLOWED_ACE) {
		if ace.Header.AceFlags&windows.INHERITED_ACE != 0 {
			inherited = true
		} else {
			explicit = true
		}
	})
	return inherited, explicit, err
}

// eachUntrusted calls f with each entry of dacl that allows access to a SID outside
// sids. An entry of a type that it cannot read counts as one.
func eachUntrusted(
	dacl *windows.ACL,
	sids []string,
	f func(*windows.ACCESS_ALLOWED_ACE),
) error {
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return err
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
		f(ace)
	}
	return nil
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
