// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows || darwin

package testutil_test

import (
	"os"
	"path/filepath"
	"runtime"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Hold", func() {
	It("Should keep a file in its place until the release", func() {
		path := filepath.Join(GinkgoT().TempDir(), "file")
		Expect(os.WriteFile(path, []byte("held"), xfs.UserRW)).To(Succeed())
		release := testutil.Hold(path)
		Expect(os.Remove(path)).To(MatchError(ContainSubstring("remove " + path)))
		Expect(os.Rename(path, path+".moved")).
			To(MatchError(ContainSubstring("rename " + path)))
		Expect(os.ReadFile(filepath.Clean(path))).To(BeEquivalentTo("held"))
		release()
		Expect(os.Remove(path)).To(Succeed())
	})

	It("Should keep a folder and what it holds", func() {
		if runtime.GOOS == "windows" {
			Skip("Windows holds only files")
		}
		dir := filepath.Join(GinkgoT().TempDir(), "dir")
		Expect(os.Mkdir(dir, xfs.UserRWX)).To(Succeed())
		file := filepath.Join(dir, "file")
		Expect(os.WriteFile(file, nil, xfs.UserRW)).To(Succeed())
		release := testutil.Hold(dir)
		Expect(os.Rename(dir, dir+".moved")).To(MatchError(os.ErrPermission))
		Expect(os.RemoveAll(dir)).To(MatchError(os.ErrPermission))
		Expect(file).To(BeAnExistingFile())
		release()
		Expect(os.RemoveAll(dir)).To(Succeed())
	})

	Describe("with no release", Ordered, func() {
		var path string
		BeforeAll(func() {
			ShouldNotLeakGoroutines()
			path = filepath.Join(GinkgoT().TempDir(), "file")
			Expect(os.WriteFile(path, nil, xfs.UserRW)).To(Succeed())
		})

		It("Should keep the file until the end of the spec", func() {
			testutil.Hold(path)
			Expect(os.Remove(path)).To(MatchError(ContainSubstring("remove " + path)))
		})

		It("Should let the next spec remove it", func() {
			Expect(os.Remove(path)).To(Succeed())
		})
	})
})
