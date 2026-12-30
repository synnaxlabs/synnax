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

	It("Should copy the data into the folder of the service", func() {
		old := filepath.Join(GinkgoT().TempDir(), "VERSION")
		Expect(os.WriteFile(old, []byte("0.62.1"), 0o600)).To(Succeed())
		data := MustSucceed(host.CopyData(filepath.Dir(old)))
		Expect(data).To(Equal(filepath.Join(host.Dir(), "data")))
		Expect(os.ReadFile(filepath.Join(data, "VERSION"))).To(BeEquivalentTo("0.62.1"))
		Expect(old).To(BeARegularFile())
	})

	DescribeTable("Should refuse",
		func(from func() string, cause error, text string) {
			Expect(host.CopyData(from())).Error().
				To(MatchError(SatisfyAll(MatchError(cause), ContainSubstring(text))))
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
			"failed to copy the data in /no/synnax-data",
		),
		Entry("a folder that macOS keeps closed", func() string {
			dir := GinkgoT().TempDir()
			Expect(os.Chmod(dir, 0)).To(Succeed())
			return dir
		}, fs.ErrPermission, "move the folder out of Desktop"),
		Entry("a folder on another disk", func() string {
			dir := GinkgoT().TempDir()
			image, mount := filepath.Join(dir, "disk.dmg"), filepath.Join(dir, "mount")
			hdiutil := func(args ...string) {
				out, err := exec.Command("hdiutil", args...).CombinedOutput()
				Expect(err).ToNot(HaveOccurred(), string(out))
			}
			hdiutil("create", "-quiet", "-size", "8m", "-fs", "HFS+", image)
			hdiutil("attach", "-quiet", "-nobrowse", "-mountpoint", mount, image)
			DeferCleanup(hdiutil, "detach", "-quiet", "-force", mount)
			return mount
		}, unix.EXDEV, "copy the folder to the disk of macOS"),
	)
})
