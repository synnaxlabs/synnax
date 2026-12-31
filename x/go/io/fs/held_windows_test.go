// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows

package fs_test

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/sys/windows"
)

var _ = Describe("A file that another program has open", func() {
	var (
		path string
		disk *Interceptor
	)
	BeforeEach(func() {
		dir := GinkgoT().TempDir()
		path = filepath.Join(dir, "file")
		Expect(os.WriteFile(path, []byte("old"), xfs.UserRW)).To(Succeed())
		disk = Intercept(MustSucceed(xfs.Default.Sub(dir)))
	})

	DescribeTable("Should delay WriteFile only until the program closes it",
		func(suffix string) {
			held := path + suffix
			Expect(os.WriteFile(held, []byte("old"), xfs.UserRW)).To(Succeed())
			disk.After(On(OpRename), Hold(held))
			Expect(xfs.WriteFile(disk, "file", []byte("new"))).To(Succeed())
			Expect(os.ReadFile(filepath.Clean(path))).To(BeEquivalentTo("new"))
			Expect(path + ".tmp").ToNot(BeAnExistingFile())
		},
		Entry("when it is the file to replace", ""),
		Entry("when it is the new file", ".tmp"),
	)

	It("Should delay Remove only until the program closes it", func() {
		disk.After(On(OpRemove), Hold(path))
		Expect(xfs.Remove(disk, "file")).To(Succeed())
		Expect(path).ToNot(BeAnExistingFile())
	})

	DescribeTable("Should stay while the program keeps it open",
		func(remove func() error) {
			Hold(path)
			begin := time.Now()
			Expect(remove()).To(MatchError(windows.ERROR_SHARING_VIOLATION))
			Expect(time.Since(begin)).To(BeNumerically(">", 40*time.Millisecond))
			Expect(path).To(BeAnExistingFile())
		},
		Entry("with Remove", func() error { return xfs.Remove(disk, "file") }),
		Entry("with RemoveFile", func() error { return xfs.RemoveFile(path) }),
	)

	DescribeTable("Should stay as it is while the program keeps it open",
		func(replace func() error) {
			Hold(path)
			Expect(replace()).To(MatchError(windows.ERROR_ACCESS_DENIED))
			Expect(os.ReadFile(filepath.Clean(path))).To(BeEquivalentTo("old"))
			Expect(path + ".tmp").ToNot(BeAnExistingFile())
		},
		Entry("with WriteFile", func() error {
			return xfs.WriteFile(disk, "file", []byte("new"))
		}),
		Entry("with Replace", func() error {
			next := filepath.Join(GinkgoT().TempDir(), "next")
			Expect(os.WriteFile(next, []byte("new"), xfs.UserRW)).To(Succeed())
			return xfs.Replace(xfs.Default, next, path)
		}),
		Entry("with ReplaceFile", func() error {
			return xfs.ReplaceFile(path, strings.NewReader("new"), xfs.UserRW)
		}),
	)
})
