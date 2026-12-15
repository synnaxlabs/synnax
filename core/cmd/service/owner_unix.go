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
	"path/filepath"
	"syscall"

	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
)

// MatchOwner gives the owner of dir each file and directory that root owns under the
// names of the Core's layout in dir (storage.Layout), when root runs the command on a
// directory that another user owns. A Core service that runs as that user can then open
// the files that a root command wrote, also after an earlier root command that ended
// early. It follows a store that links to a directory of that user. Files outside the
// layout keep their owner, also in a store, such as lost+found at the top of a disk.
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
		walkErr = errors.Combine(walkErr, chownLayout(root, dir, name, owner))
	}
	return errors.Combine(walkErr, root.Close())
}

// chownLayout gives owner what root owns under name in root, the open dir. It skips a
// name that does not exist, and a link that does not name a store.
func chownLayout(root *os.Root, dir, name string, owner *syscall.Stat_t) error {
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	linked := info.Mode()&fs.ModeSymlink != 0
	inStore := storage.StoreEntries(name)
	if inStore == nil {
		if linked {
			return nil
		}
		return chownTree(root, name, owner)
	}
	if !linked {
		if err = chownFile(root, name, owner); err != nil {
			return err
		}
	}
	return chownStore(filepath.Join(dir, name), inStore, owner)
}

// chownStore runs chownTree on each entry of the directory at path that inStore
// accepts, when owner owns the directory that it opened.
func chownStore(path string, inStore func(string) bool, owner *syscall.Stat_t) error {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && !info.IsDir()) {
		return nil
	}
	if err != nil {
		return err
	}
	store, err := os.OpenRoot(path)
	if err != nil {
		return err
	}
	return errors.Combine(chownEntries(store, inStore, owner), store.Close())
}

func chownEntries(
	store *os.Root,
	inStore func(string) bool,
	owner *syscall.Stat_t,
) error {
	info, err := store.Stat(".")
	if err != nil || fileStatus(info).Uid != owner.Uid {
		return err
	}
	entries, err := fs.ReadDir(store.FS(), ".")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Type()&fs.ModeSymlink != 0 || !inStore(entry.Name()) {
			continue
		}
		err = errors.Combine(err, chownTree(store, entry.Name(), owner))
	}
	return err
}

// chownTree gives owner each directory and each regular file with one link under name
// in root that root owns. A symlink in the walk keeps its owner. It resolves each path
// through root, so the walk stays in that directory.
func chownTree(root *os.Root, name string, owner *syscall.Stat_t) error {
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
