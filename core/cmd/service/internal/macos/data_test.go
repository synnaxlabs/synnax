// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build darwin

package macos_test

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service/internal/macos"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"golang.org/x/sys/unix"
)

var _ = Describe("CopyData", func() {
	var host macos.Host
	BeforeEach(func() { host = macos.Host{Root: GinkgoT().TempDir()} })
	// use leaves in dir the file that each Core leaves in its data.
	use := func(dir string) string {
		GinkgoHelper()
		Expect(os.WriteFile(filepath.Join(dir, "LOCK"), nil, 0o600)).To(Succeed())
		return dir
	}

	It("Should copy the data into the folder of the service", func() {
		old := filepath.Join(use(GinkgoT().TempDir()), "VERSION")
		Expect(os.WriteFile(old, []byte("0.62.1"), 0o600)).To(Succeed())
		data := MustSucceed(host.CopyData(filepath.Dir(old)))
		Expect(data).To(Equal(filepath.Join(host.Dir(), "data")))
		Expect(
			os.ReadFile(filepath.Clean(data + "/VERSION")),
		).To(BeEquivalentTo("0.62.1"))
		Expect(old).To(BeARegularFile())
	})

	DescribeTable("Should refuse",
		func(from func() string, cause error, text string) {
			Expect(host.CopyData(from())).Error().
				To(SatisfyAll(MatchError(cause), MatchError(ContainSubstring(text))))
		},
		Entry(
			"a path that is not full",
			func() string { return "synnax-data" },
			validate.ErrValidation,
			`"synnax-data" is not a full path`,
		),
		Entry(
			"a folder that is not there",
			func() string { return "/no/synnax-data" },
			fs.ErrNotExist,
			"failed to copy the data in /no/synnax-data: the folder holds no data",
		),
		Entry("data that an earlier install left", func() string {
			Expect(os.MkdirAll(filepath.Join(host.Dir(), "data"), 0o755)).To(Succeed())
			return use(GinkgoT().TempDir())
		}, fs.ErrExist, "synnax-core/data to another folder"),
		Entry("a folder that macOS keeps closed", func() string {
			dir := GinkgoT().TempDir()
			Expect(os.Chmod(dir, 0)).To(Succeed())
			return dir
		}, fs.ErrPermission, "move the folder out of Desktop"),
		Entry("a folder on another disk", func() string {
			dir := GinkgoT().TempDir()
			image, mount := filepath.Join(dir, "disk.dmg"), filepath.Join(dir, "mount")
			hdiutil := func(args ...string) {
				GinkgoHelper()
				out, err := exec.Command("hdiutil", args...).CombinedOutput()
				Expect(err).ToNot(HaveOccurred(), string(out))
			}
			hdiutil("create", "-quiet", "-size", "8m", "-fs", "HFS+", image)
			hdiutil("attach", "-quiet", "-nobrowse", "-mountpoint", mount, image)
			DeferCleanup(hdiutil, "detach", "-quiet", "-force", mount)
			return use(mount)
		}, unix.EXDEV, "copy the folder to the disk of macOS"),
	)
})
