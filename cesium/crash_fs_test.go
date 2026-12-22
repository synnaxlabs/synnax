// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"os"
	"path"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	. "github.com/synnaxlabs/x/testutil"
)

// restoreCrashes are the crashes that each step of a restore takes. Each keeps every
// write to a file it keeps, so no metadata file is torn.
var restoreCrashes = crashes(1, 0)

// snapFS calls onEvent after each call that changes the disk.
type snapFS struct {
	inner   xfs.FS
	onEvent func()
}

func (s *snapFS) Open(name string, flag int) (xfs.File, error) {
	f, err := s.inner.Open(name, flag)
	if err != nil {
		return nil, err
	}
	if flag&os.O_CREATE != 0 {
		s.onEvent()
	}
	return &snapFile{File: f, onEvent: s.onEvent}, nil
}

func (s *snapFS) Sub(name string) (xfs.FS, error) {
	sub, err := s.inner.Sub(name)
	if err != nil {
		return nil, err
	}
	s.onEvent()
	return &snapFS{inner: sub, onEvent: s.onEvent}, nil
}

func (s *snapFS) List(name string) ([]xfs.FileInfo, error) { return s.inner.List(name) }
func (s *snapFS) Exists(name string) (bool, error) {
	return s.inner.Exists(name)
}
func (s *snapFS) Stat(name string) (xfs.FileInfo, error) { return s.inner.Stat(name) }

func (s *snapFS) Remove(name string) error {
	err := s.inner.Remove(name)
	s.onEvent()
	return err
}

func (s *snapFS) Rename(o, n string) error {
	err := s.inner.Rename(o, n)
	s.onEvent()
	return err
}

func (s *snapFS) SyncDir(name string) error {
	err := s.inner.SyncDir(name)
	s.onEvent()
	return err
}

type snapFile struct {
	xfs.File
	onEvent func()
}

func (f *snapFile) Write(p []byte) (int, error) {
	n, err := f.File.Write(p)
	f.onEvent()
	return n, err
}

func (f *snapFile) WriteAt(p []byte, off int64) (int, error) {
	n, err := f.File.WriteAt(p, off)
	f.onEvent()
	return n, err
}

func (f *snapFile) Truncate(size int64) error {
	err := f.File.Truncate(size)
	f.onEvent()
	return err
}

func (f *snapFile) Sync() error {
	err := f.File.Sync()
	f.onEvent()
	return err
}

// syncAll makes every file and directory under dir durable.
func syncAll(f *fault.FS, dir string) {
	GinkgoHelper()
	for _, i := range MustSucceed(f.List(dir)) {
		p := path.Join(dir, i.Name())
		if i.IsDir() {
			syncAll(f, p)
			continue
		}
		h := MustSucceed(f.Open(p, os.O_RDWR))
		Expect(h.Sync()).To(Succeed())
		Expect(h.Close()).To(Succeed())
	}
	Expect(f.SyncDir(dir)).To(Succeed())
}
