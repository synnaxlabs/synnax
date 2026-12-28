// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package fs_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing/iotest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("ReplaceFile", func() {
	var path string
	BeforeEach(func() { path = filepath.Join(GinkgoT().TempDir(), "file") })
	names := func() (names []string) {
		GinkgoHelper()
		for _, entry := range MustSucceed(os.ReadDir(filepath.Dir(path))) {
			names = append(names, entry.Name())
		}
		return names
	}

	It("Should create and then replace a file, and leave no other file", func() {
		Expect(xfs.ReplaceFile(path, strings.NewReader("one"), 0o644)).To(Succeed())
		Expect(os.ReadFile(filepath.Clean(path))).To(BeEquivalentTo("one"))
		Expect(xfs.ReplaceFile(path, strings.NewReader("two"), 0o644)).To(Succeed())
		Expect(os.ReadFile(filepath.Clean(path))).To(BeEquivalentTo("two"))
		Expect(names()).To(ConsistOf("file"))
	})

	It("Should set the permissions of the new file", func() {
		if runtime.GOOS == "windows" {
			Skip("Windows has no permission bits")
		}
		Expect(os.WriteFile(path, nil, 0o600)).To(Succeed())
		Expect(xfs.ReplaceFile(path, strings.NewReader("one"), 0o666)).To(Succeed())
		Expect(MustSucceed(os.Stat(path)).Mode().Perm()).To(BeEquivalentTo(0o666))
	})

	It("Should replace a leftover of a write that did not finish", func() {
		Expect(os.WriteFile(path+".tmp", []byte("part"), 0o600)).To(Succeed())
		Expect(xfs.ReplaceFile(path, strings.NewReader("one"), 0o644)).To(Succeed())
		Expect(os.ReadFile(filepath.Clean(path))).To(BeEquivalentTo("one"))
		Expect(names()).To(ConsistOf("file"))
	})

	It("Should not write through a link", func() {
		other := filepath.Join(GinkgoT().TempDir(), "other")
		Expect(os.WriteFile(other, []byte("other"), 0o600)).To(Succeed())
		if err := os.Symlink(other, path+".tmp"); err != nil {
			Skip("this user may not create links")
		}
		Expect(os.Symlink(other, path)).To(Succeed())
		Expect(xfs.ReplaceFile(path, strings.NewReader("one"), 0o644)).To(Succeed())
		Expect(os.ReadFile(filepath.Clean(other))).To(BeEquivalentTo("other"))
		Expect(os.ReadFile(filepath.Clean(path))).To(BeEquivalentTo("one"))
	})

	It("Should keep the old file when the content cannot be read", func() {
		Expect(os.WriteFile(path, []byte("old"), 0o600)).To(Succeed())
		broken := errors.New("broken")
		Expect(xfs.ReplaceFile(path, iotest.ErrReader(broken), 0o644)).
			To(MatchError(broken))
		Expect(os.ReadFile(filepath.Clean(path))).To(BeEquivalentTo("old"))
		Expect(names()).To(ConsistOf("file"))
	})

	It("Should fail when a folder is at the path", func() {
		Expect(os.Mkdir(path, 0o700)).To(Succeed())
		Expect(xfs.ReplaceFile(path, strings.NewReader("one"), 0o644)).
			To(MatchError(ContainSubstring("rename")))
		Expect(names()).To(ConsistOf("file"))
	})
})

var _ = Describe("Replace", func() {
	It("Should rename a file over another one", func() {
		disk := xfs.NewMem()
		Expect(xfs.WriteFile(disk, "file", []byte("old"))).To(Succeed())
		Expect(xfs.WriteFile(disk, "next", []byte("new"))).To(Succeed())
		Expect(xfs.Replace(disk, "next", "file")).To(Succeed())
		Expect(xfs.ReadFile(disk, "file")).To(BeEquivalentTo("new"))
		Expect(disk.Exists("next")).To(BeFalse())
	})

	It("Should try once when no program has a file open", func() {
		disk, tries := Intercept(xfs.NewMem()), 0
		broken := errors.New("broken")
		disk.Add(On(OpRename),
			func(*Call, func() error) error {
				tries++
				return broken
			},
		)
		Expect(xfs.Replace(disk, "next", "file")).To(MatchError(broken))
		Expect(tries).To(Equal(1))
	})
})

var _ = Describe("Remove", func() {
	It("Should remove a file, a folder that is not empty, and nothing", func() {
		disk := xfs.NewMem()
		Expect(xfs.WriteFile(disk, "file", []byte("old"))).To(Succeed())
		Expect(xfs.WriteFile(MustSucceed(disk.Sub("dir")), "file", nil)).To(Succeed())
		for _, name := range []string{"file", "dir", "none"} {
			Expect(xfs.Remove(disk, name)).To(Succeed())
			Expect(disk.Exists(name)).To(BeFalse())
		}
	})

	It("Should try once when no program has the file open", func() {
		disk, tries := Intercept(xfs.NewMem()), 0
		broken := errors.New("broken")
		disk.Add(On(OpRemove),
			func(*Call, func() error) error {
				tries++
				return broken
			},
		)
		Expect(xfs.Remove(disk, "file")).To(MatchError(broken))
		Expect(tries).To(Equal(1))
	})
})

var _ = Describe("RemoveFile", func() {
	var path string
	BeforeEach(func() { path = filepath.Join(GinkgoT().TempDir(), "file") })

	It("Should remove a file", func() {
		Expect(os.WriteFile(path, []byte("old"), xfs.UserRW)).To(Succeed())
		Expect(xfs.RemoveFile(path)).To(Succeed())
		Expect(path).ToNot(BeAnExistingFile())
	})

	It("Should do nothing when there is no file", func() {
		Expect(xfs.RemoveFile(path)).To(Succeed())
	})

	It("Should keep a folder that is not empty", func() {
		Expect(os.MkdirAll(filepath.Join(path, "x"), xfs.UserRWX)).To(Succeed())
		Expect(xfs.RemoveFile(path)).To(MatchError(HavePrefix("remove " + path + ": ")))
		Expect(filepath.Join(path, "x")).To(BeADirectory())
	})
})
