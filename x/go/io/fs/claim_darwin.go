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
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
	"golang.org/x/sys/unix"
)

// adminGroup is the ID of the group admin, which holds the administrators of a Mac.
const adminGroup = 80

func resolve(dir string) (string, error) { return filepath.EvalSymlinks(dir) }

func mkdirClosed(path string) error { return mkdirPrivate(path) }

func isDiskRoot(path string) bool {
	var disk unix.Statfs_t
	return unix.Statfs(path, &disk) == nil && mountPoint(disk) == path
}

func mountPoint(disk unix.Statfs_t) string {
	return unix.ByteSliceToString(disk.Mntonname[:])
}

// checkDisk returns an error when the disk that holds the folder dir is not on this
// computer, or keeps no owner for a file.
func checkDisk(dir string) error {
	var disk unix.Statfs_t
	if err := unix.Statfs(dir, &disk); err != nil {
		return &os.PathError{Op: "statfs", Path: dir, Err: err}
	}
	if disk.Flags&unix.MNT_LOCAL == 0 {
		return validate.Errorf("%s is not on a disk of this computer", dir)
	}
	if disk.Flags&unix.MNT_IGNORE_OWNERSHIP == 0 {
		return nil
	}
	switch format := unix.ByteSliceToString(disk.Fstypename[:]); format {
	case "apfs", "hfs":
		return validate.Errorf(
			"every user can open the files on %s. In Finder, select the disk, choose "+
				`Get Info in the File menu, and turn off "Ignore ownership on this `+
				`volume" under Sharing & Permissions. Then try again`,
			mountPoint(disk),
		)
	default:
		return validate.Errorf(
			"every user can open the files on %s, because its format is %s. Choose a "+
				"disk with the format APFS",
			mountPoint(disk),
			format,
		)
	}
}

// checkMovers returns an error when a user who is not an administrator can rename what
// the folder dir holds.
func checkMovers(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	const (
		groupWrite = 0o020
		otherWrite = 0o002
	)
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return errors.Newf("read the owner of %s", dir)
	}
	open := info.Mode()&otherWrite != 0 ||
		(info.Mode()&groupWrite != 0 && owner.Gid != 0 && owner.Gid != adminGroup)
	// In a sticky folder, a user can rename only what the user owns.
	if open && info.Mode()&os.ModeSticky == 0 {
		return moversError(
			dir,
			"In Finder, select it, choose Get Info in the File menu, and give everyone "+
				"but its owner Read only under Sharing & Permissions. Or choose "+
				"another folder",
		)
	}
	if owner.Uid == 0 {
		return nil
	}
	admin, err := isAdmin(owner.Uid)
	if err != nil || admin {
		return err
	}
	return moversError(dir, "Choose another folder")
}

func isAdmin(id uint32) (bool, error) {
	u, err := user.LookupId(strconv.FormatUint(uint64(id), 10))
	if err != nil {
		return false, err
	}
	groups, err := u.GroupIds()
	if err != nil {
		return false, err
	}
	return slices.Contains(groups, strconv.Itoa(adminGroup)), nil
}
