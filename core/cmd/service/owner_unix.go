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

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// MatchOwner records each file and directory in dir that root owns, and returns a
// function that gives the owner of dir each one that root owns when the function runs
// and did not own before. Call MatchOwner before a root command writes to dir, and the
// function after, so a Core service that runs as another user can open the files that
// the command wrote, while root keeps the files that it already owned. Both do nothing
// unless root runs them on a directory that exists and that another user owns.
func MatchOwner(dir string) (func() error, error) {
	none := func() error { return nil }
	if os.Geteuid() != 0 {
		return none, nil
	}
	info, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return none, nil
	}
	if err != nil {
		return nil, err
	}
	owner := fileStatus(info)
	if owner.Uid == 0 {
		return none, nil
	}
	before := set.New[string]()
	if err = walkSole(dir, func(path string, st *syscall.Stat_t, _ *os.File) error {
		if st.Uid == 0 {
			before.Add(path)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return func() error {
		return walkSole(dir, func(path string, st *syscall.Stat_t, f *os.File) error {
			if st.Uid != 0 || before.Contains(path) {
				return nil
			}
			return f.Chown(int(owner.Uid), int(owner.Gid))
		})
	}, nil
}

// walkSole calls visit with each directory in dir and each regular file with one link,
// opened through a root at dir, so a symlink that the owner of dir adds during the walk
// cannot send it outside dir. visit checks and changes the inode that walkSole opened,
// so the owner of dir cannot swap in a hard link to a file outside dir between the two.
func walkSole(
	dir string,
	visit func(path string, st *syscall.Stat_t, f *os.File) error,
) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	walkErr := fs.WalkDir(
		root.FS(),
		".",
		func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() && !d.Type().IsRegular() {
				return nil
			}
			f, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
			if err != nil {
				return err
			}
			info, err := f.Stat()
			if err != nil {
				return errors.Combine(err, f.Close())
			}
			st := fileStatus(info)
			if !info.IsDir() && (!info.Mode().IsRegular() || st.Nlink != 1) {
				return f.Close()
			}
			return errors.Combine(visit(path, st, f), f.Close())
		},
	)
	return errors.Combine(walkErr, root.Close())
}

func fileStatus(info fs.FileInfo) *syscall.Stat_t {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		panic(fmt.Sprintf("file info of %s is a %T", info.Name(), info.Sys()))
	}
	return st
}
