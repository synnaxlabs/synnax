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

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
	"golang.org/x/sys/windows"
)

const (
	// installerSID is the account that owns the folders of Windows.
	installerSID = "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"

	// Rights that golang.org/x/sys/windows does not name.
	fileDeleteChild    = 0x40
	filePersistentACLs = 0x8
)

func isDiskRoot(path string) bool { return filepath.Dir(path) == path }

// resolve returns the path of the folder dir with no links in it.
func resolve(dir string) (string, error) {
	trusted, err := TrustedSIDs()
	if err != nil {
		return "", err
	}
	if err = checkLinks(dir, trusted); err != nil {
		return "", err
	}
	return finalPath(dir)
}

// mkdirClosed makes the folder at path with the access that RestrictDir gives.
func mkdirClosed(path string) error {
	admin, err := isAdmin()
	if err != nil {
		return err
	}
	if !admin {
		return mkdirPrivate(path)
	}
	if err = mkdirFor(path, []string{systemSID, adminsSID}); err != nil {
		return err
	}
	return ownByAdmins(path)
}

// checkDisk returns an error when the disk that holds the folder dir is not on this
// computer, or keeps no access rights.
func checkDisk(dir string) error {
	drive := filepath.VolumeName(dir)
	if len(drive) != len("C:") {
		return validate.Errorf("%s is not on a disk of this computer", dir)
	}
	root, err := windows.UTF16PtrFromString(drive + `\`)
	if err != nil {
		return err
	}
	var (
		flags  uint32
		format [windows.MAX_PATH + 1]uint16
	)
	if err = windows.GetVolumeInformation(
		root, nil, 0, nil, nil, &flags, &format[0], uint32(len(format)),
	); err != nil {
		return &os.PathError{Op: "volume", Path: drive, Err: err}
	}
	if flags&filePersistentACLs != 0 {
		return nil
	}
	return validate.Errorf(
		"every user can open the files on %s, because its format is %s. Choose a disk "+
			"with the format NTFS",
		drive,
		windows.UTF16ToString(format[:]),
	)
}

// checkMovers returns an error when a user who is not an administrator can rename the
// folder dir or what it holds.
func checkMovers(dir string) error {
	trusted, err := TrustedSIDs()
	if err != nil {
		return err
	}
	trusted = append(trusted, installerSID)
	owner, dacl, err := security(dir)
	if err != nil {
		return err
	}
	rights := windows.ACCESS_MASK(
		fileDeleteChild | windows.WRITE_DAC | windows.WRITE_OWNER | windows.GENERIC_ALL,
	)
	// Nobody can rename the root of a disk.
	if !isDiskRoot(dir) {
		rights |= windows.DELETE
	}
	// Windows reads a missing DACL as access for every account.
	open := dacl == nil || !slices.Contains(trusted, owner.String())
	if !open {
		err = eachUntrusted(dacl, trusted, func(ace *windows.ACCESS_ALLOWED_ACE) {
			applies := ace.Header.AceFlags&windows.INHERIT_ONLY_ACE == 0
			open = open || (applies && ace.Mask&rights != 0)
		})
	}
	if err != nil || !open {
		return err
	}
	return moversError(dir, "Choose a folder directly on a disk, such as "+
		filepath.VolumeName(dir)+`\Synnax Core`)
}

// security returns the owner and the DACL of the file or folder at path. It follows a
// link.
func security(path string) (
	owner *windows.SID,
	dacl *windows.ACL,
	err error,
) {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return nil, nil, err
	}
	defer func() { err = errors.Combine(err, f.Close()) }()
	sd, err := windows.GetSecurityInfo(
		windows.Handle(f.Fd()),
		windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION,
	)
	if err != nil {
		return nil, nil, err
	}
	if owner, _, err = sd.Owner(); err != nil {
		return nil, nil, err
	}
	if dacl, _, err = sd.DACL(); err != nil {
		return nil, nil, err
	}
	return owner, dacl, nil
}
