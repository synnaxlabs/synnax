// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build linux

package service

import (
	"encoding/binary"
	"syscall"

	"github.com/synnaxlabs/x/errors"
	"golang.org/x/sys/unix"
)

// The names of the access ACL and the default ACL of a directory.
const (
	accessACL  = "system.posix_acl_access"
	defaultACL = "system.posix_acl_default"
)

// The tags and the write bit of the entries of a POSIX ACL, as Linux stores them.
const (
	aclUser     = 0x02
	aclGroupObj = 0x04
	aclGroup    = 0x08
	aclMask     = 0x10
	aclOther    = 0x20
	aclWrite    = 0x2
	aclVersion  = 2
)

// aclShared reports whether an ACL of the directory at path lets a user other than root
// and its owner st.Uid change the files in it: its access ACL, or its default ACL,
// which each directory that root makes in it takes as its access ACL. ok is false when
// the directory has no access ACL.
func aclShared(path string, st *syscall.Stat_t) (shared, ok bool, err error) {
	if shared, _, err = readACL(path, defaultACL, st); shared || err != nil {
		return shared, false, err
	}
	return readACL(path, accessACL, st)
}

// readACL reports whether the ACL name of the directory at path gives write to a user
// other than root and st.Uid, or to a group other than root's. The other users of a
// default ACL count too, since the mode bits hold only those of the access ACL. ok is
// false when the directory has no such ACL.
func readACL(path, name string, st *syscall.Stat_t) (shared, ok bool, err error) {
	size, err := unix.Lgetxattr(path, name, nil)
	if errors.Is(err, unix.ENODATA) || errors.Is(err, unix.ENOTSUP) {
		return false, false, nil
	}
	if err != nil {
		return false, false, errors.Wrapf(err, "failed to read the ACL of %s", path)
	}
	data := make([]byte, size)
	if size, err = unix.Lgetxattr(path, name, data); err != nil {
		return false, false, errors.Wrapf(err, "failed to read the ACL of %s", path)
	}
	data = data[:size]
	if len(data) < 4 || (len(data)-4)%8 != 0 ||
		binary.LittleEndian.Uint32(data) != aclVersion {
		return false, false, errors.Newf("the ACL of %s has an unknown format", path)
	}
	type entry struct {
		tag, perm uint16
		id        uint32
	}
	entries := make([]entry, 0, (len(data)-4)/8)
	mask := uint16(aclWrite)
	for b := data[4:]; len(b) > 0; b = b[8:] {
		e := entry{
			tag:  binary.LittleEndian.Uint16(b),
			perm: binary.LittleEndian.Uint16(b[2:]),
			id:   binary.LittleEndian.Uint32(b[4:]),
		}
		if e.tag == aclMask {
			mask = e.perm
		}
		entries = append(entries, e)
	}
	for _, e := range entries {
		// The mask limits each entry but those of the owner and the other users.
		write := e.perm&aclWrite != 0
		masked := write && mask&aclWrite != 0
		switch e.tag {
		case aclUser:
			shared = masked && e.id != 0 && e.id != st.Uid
		case aclGroup:
			shared = masked && e.id != 0
		case aclGroupObj:
			shared = masked && st.Gid != 0
		case aclOther:
			shared = write && name == defaultACL
		}
		if shared {
			return true, true, nil
		}
	}
	return false, true, nil
}
