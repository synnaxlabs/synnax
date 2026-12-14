// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build unix

package service

import (
	"fmt"
	"io/fs"
	"os"
	"syscall"

	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
)

// MatchOwner gives the owner of dir each file and directory that root owns under the
// names of the Core's layout in dir (storage.Layout), when root runs the command on a
// directory that another user owns. A Core service that runs as that user can then open
// the files that a root command wrote, also after an earlier root command that ended
// early. Files outside the layout, such as lost+found, keep their owner.
func MatchOwner(dir string) error {
	if os.Geteuid() != 0 {
		return nil
	}
	info, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	owner := fileStatus(info)
	if owner.Uid == 0 {
		return nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	var walkErr error
	for _, name := range storage.Layout() {
		walkErr = errors.Combine(walkErr, chownTree(root, name, owner))
	}
	return errors.Combine(walkErr, root.Close())
}

// chownTree gives owner each directory and each regular file with one link under name
// in root that root owns. It skips a name that does not exist, and a name that is a
// symlink, such as a store on another disk, which keeps its owner as each symlink in
// the walk does. It walks through root, so a symlink that the owner of dir adds during
// the walk cannot send it outside dir.
func chownTree(root *os.Root, name string, owner *syscall.Stat_t) error {
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return nil
	}
	var paths []string
	if err := fs.WalkDir(
		root.FS(),
		name,
		func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || d.Type().IsRegular() {
				paths = append(paths, path)
			}
			return nil
		},
	); err != nil {
		return err
	}
	for _, path := range paths {
		if err := chownFile(root, path, owner); err != nil {
			return err
		}
	}
	return nil
}

// chownFile gives owner the directory or the regular file with one link at path in root
// when root owns it. It opens path through root and checks and changes the inode that
// it opened, so the owner of dir cannot swap in a symlink or a hard link to a file
// outside dir between the two.
func chownFile(root *os.Root, path string, owner *syscall.Stat_t) error {
	f, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		return errors.Combine(err, f.Close())
	}
	st := fileStatus(info)
	sole := info.IsDir() || (info.Mode().IsRegular() && st.Nlink == 1)
	if st.Uid != 0 || !sole {
		return f.Close()
	}
	return errors.Combine(f.Chown(int(owner.Uid), int(owner.Gid)), f.Close())
}

func fileStatus(info fs.FileInfo) *syscall.Stat_t {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		panic(fmt.Sprintf("file info of %s is a %T", info.Name(), info.Sys()))
	}
	return st
}
