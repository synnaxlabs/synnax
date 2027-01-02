// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package fs_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("ClaimDir on macOS", func() {
	var above string
	BeforeEach(func() {
		above = MustSucceed(filepath.EvalSymlinks(GinkgoT().TempDir()))
	})
	// letAllWrite lets every user change what dir holds.
	letAllWrite := func(dir string) {
		GinkgoHelper()
		mode := MustSucceed(os.Stat(dir)).Mode()
		Expect(os.Chmod(dir, mode|0o022)).To(Succeed())
	}

	It("Should close a folder that was open to other users", func() {
		path := filepath.Join(above, "data")
		Expect(os.Mkdir(path, 0o755)).To(Succeed())
		letAllWrite(path)
		Expect(xfs.ClaimDir(path)).To(Equal(path))
		Expect(MustSucceed(os.Stat(path)).Mode().Perm()).To(Equal(xfs.UserRWX))
	})

	It("Should refuse a folder that other users can replace", func() {
		open := filepath.Join(above, "open")
		Expect(os.Mkdir(open, 0o755)).To(Succeed())
		letAllWrite(open)
		path := filepath.Join(open, "data")
		Expect(xfs.ClaimDir(path)).Error().
			To(beRefused("can move or replace "+open, "Read only"))
		Expect(path).ToNot(BeAnExistingFile())
	})

	It("Should refuse a folder below one that other users can replace", func() {
		open := filepath.Join(above, "open")
		Expect(os.MkdirAll(filepath.Join(open, "closed"), 0o755)).To(Succeed())
		letAllWrite(open)
		Expect(xfs.ClaimDir(filepath.Join(open, "closed", "data"))).Error().
			To(beRefused("can move or replace " + open))
	})

	It("Should take a folder in one where each user can move only their own", func() {
		sticky := filepath.Join(above, "sticky")
		Expect(os.Mkdir(sticky, 0o755)).To(Succeed())
		letAllWrite(sticky)
		mode := MustSucceed(os.Stat(sticky)).Mode()
		Expect(os.Chmod(sticky, mode|os.ModeSticky)).To(Succeed())
		path := filepath.Join(sticky, "data")
		Expect(xfs.ClaimDir(path)).To(Equal(path))
	})

	Describe("A disk that ignores ownership", Ordered, func() {
		disk := func(ctx context.Context, format string) string {
			GinkgoHelper()
			dir := MustSucceed(filepath.EvalSymlinks(GinkgoT().TempDir()))
			image := filepath.Join(dir, "disk.dmg")
			mount := filepath.Join(dir, "mount")
			run := func(ctx context.Context, args ...string) {
				GinkgoHelper()
				out, err := exec.CommandContext(ctx, "hdiutil", args...).
					CombinedOutput()
				Expect(err).ToNot(HaveOccurred(), string(out))
			}
			run(
				ctx,
				"create",
				"-quiet",
				"-size",
				"8m",
				"-fs",
				format,
				"-volname",
				"T",
				image,
			)
			run(ctx, "attach", "-quiet", "-nobrowse", "-mountpoint", mount, image)
			DeferCleanup(func(ctx SpecContext) {
				run(ctx, "detach", "-quiet", "-force", mount)
			})
			return mount
		}
		DescribeTable(
			"Should refuse a folder on it, with the fix",
			func(ctx SpecContext, format, fix string) {
				mount := disk(ctx, format)
				Expect(xfs.ClaimDir(filepath.Join(mount, "data"))).Error().
					To(beRefused("every user can open the files on "+mount, fix))
				Expect(xfs.ClaimDir(mount)).Error().
					To(beRefused("is a whole disk"))
			},
			Entry(
				"With a format of the Mac",
				"HFS+",
				"Ignore ownership on this volume",
			),
			Entry("With a format that keeps no owners", "MS-DOS", "format is msdos"),
		)
	})
})
