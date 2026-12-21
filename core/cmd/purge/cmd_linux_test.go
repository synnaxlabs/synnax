// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build linux

package purge_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

// owners returns the owner of each file and directory in dir.
func owners(dir string) map[string]uint32 {
	GinkgoHelper()
	found := make(map[string]uint32)
	Expect(filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		Expect(ok).To(BeTrue())
		found[path] = st.Uid
		return nil
	})).To(Succeed())
	return found
}

// createConverted returns the data directory of createKept once a purge that lists the
// data converted its root to the pointer log, as the conversion writes into the
// directory of each channel.
func createConverted(ctx SpecContext) string {
	GinkgoHelper()
	dir := createKept(ctx)
	MustSucceed(runPurge(dir))
	return dir
}

var _ = Describe("Purge on Linux", func() {
	It("Should finish a purge whose removal failed when the operator runs it again",
		func(ctx SpecContext) {
			if os.Geteuid() == 0 {
				Skip(
					"root removes the files of a directory that gives it no write access",
				)
			}
			dir := createConverted(ctx)
			channelDir := filepath.Join(dir, "cesium", "12")
			Expect(os.Chmod(channelDir, 0o500)).To(Succeed())
			Expect(runPurge(dir, "12")).Error().To(Satisfy(func(err error) bool {
				return errors.Is(err, cesium.ErrRemoveFailed)
			}))
			Expect(os.Chmod(channelDir, 0o700)).To(Succeed())
			Expect(MustSucceed(runPurge(dir, "12"))).
				To(HavePrefix("Channel 12 holds no data.\n"))
			Expect(channelDir).ToNot(BeAnExistingFile())
		},
	)

	It("Should fail a rerun whose removal fails again, and print no line for the key",
		func(ctx SpecContext) {
			if os.Geteuid() == 0 {
				Skip(
					"root removes the files of a directory that gives it no write access",
				)
			}
			dir := createConverted(ctx)
			channelDir := filepath.Join(dir, "cesium", "12")
			Expect(os.Chmod(channelDir, 0o500)).To(Succeed())
			DeferCleanup(func() { Expect(os.Chmod(channelDir, 0o700)).To(Succeed()) })
			Expect(runPurge(dir, "12")).Error().To(Satisfy(func(err error) bool {
				return errors.Is(err, cesium.ErrRemoveFailed)
			}))
			out, err := runPurge(dir, "12")
			Expect(err).To(Satisfy(func(err error) bool {
				return errors.Is(err, cesium.ErrRemoveFailed)
			}))
			Expect(out).To(SatisfyAll(
				Not(ContainSubstring("holds no data")),
				Not(ContainSubstring("Removed")),
			))
		},
	)

	It("Should give the owner of the data directory each file that a root purge "+
		"writes", func(ctx SpecContext) {
		if os.Geteuid() != 0 {
			Skip("only root writes files that another user must get back")
		}
		const nobody = 65534
		dir := createKept(ctx)
		Expect(filepath.WalkDir(dir, func(path string, _ fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			return os.Lchown(path, nobody, nobody)
		})).To(Succeed())
		MustSucceed(runPurge(dir))
		MustSucceed(runPurge(dir, "12"))
		for path, uid := range owners(dir) {
			Expect(uid).To(BeEquivalentTo(nobody), path)
		}
	})

	It("Should name the command that gives the owner a file that root owns", func(
		ctx SpecContext,
	) {
		if os.Geteuid() != 0 {
			Skip("only root runs a purge as the owner of the data directory")
		}
		const nobody = 65534
		dir := createKept(ctx)
		Expect(filepath.WalkDir(dir, func(path string, _ fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			return os.Lchown(path, nobody, nobody)
		})).To(Succeed())
		// An undo of a Core before 0.63.0 could end before it gave its files back.
		lock := filepath.Join(dir, "LOCK")
		Expect(os.Chown(lock, 0, 0)).To(Succeed())
		Expect(os.Chmod(lock, 0o600)).To(Succeed())
		Expect(runPurge(dir)).Error().To(MatchError(ContainSubstring(
			"Run `chown -R nobody " + lock + "` as root, then run this command again",
		)))
		Expect(os.Chown(lock, nobody, nobody)).To(Succeed())
		MustSucceed(runPurge(dir))
	})

	It(
		"Should find a relative data directory from a directory that only root can enter",
		func(ctx SpecContext) {
			if os.Geteuid() != 0 {
				Skip("only root runs a purge as the owner of the data directory")
			}
			const nobody = 65534
			dir := createKept(ctx)
			Expect(filepath.WalkDir(
				dir,
				func(path string, _ fs.DirEntry, err error) error {
					if err != nil {
						return err
					}
					return os.Lchown(path, nobody, nobody)
				},
			)).To(Succeed())
			private := GinkgoT().TempDir()
			GinkgoT().Chdir(private)
			relative := MustSucceed(filepath.Rel(private, dir))
			Expect(runPurge(relative)).To(ContainSubstring("12"))
		},
	)

	It("Should leave root the owner of a file in the data directory that a root purge "+
		"did not write", func(ctx SpecContext) {
		if os.Geteuid() != 0 {
			Skip("only root gives files to the owner of the data directory")
		}
		const nobody = 65534
		dir := createKept(ctx)
		Expect(filepath.WalkDir(dir, func(path string, _ fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			return os.Lchown(path, nobody, nobody)
		})).To(Succeed())
		// mkfs makes this directory at the root of a file system, such as a data
		// directory at /mnt/ssd1, and fsck puts the files it recovers in it.
		lostFound := filepath.Join(dir, "lost+found")
		Expect(os.Mkdir(lostFound, 0o700)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(lostFound, "#1234"), nil, 0o600)).
			To(Succeed())
		MustSucceed(runPurge(dir))
		Expect(owners(lostFound)).To(HaveEach(BeEquivalentTo(0)))
	})

	It("Should return a removal that fails once, with no success line, and print what "+
		"else storage reported", func(ctx SpecContext) {
		if os.Geteuid() == 0 {
			Skip("root removes the files of a directory that gives it no write access")
		}
		dir := createConverted(ctx)
		channelDir := filepath.Join(dir, "cesium", "12")
		Expect(os.Chmod(channelDir, 0o500)).To(Succeed())
		DeferCleanup(func() { Expect(os.Chmod(channelDir, 0o700)).To(Succeed()) })
		skipped(dir)
		out, err := runPurge(dir, "12")
		Expect(err).To(SatisfyAll(
			Satisfy(func(err error) bool {
				return errors.Is(err, cesium.ErrRemoveFailed)
			}),
			MatchError(ContainSubstring("permission denied")),
		))
		Expect(out).To(SatisfyAll(
			Not(ContainSubstring("Removed")),
			ContainSubstring("Storage reported: channel <77>"),
			Not(ContainSubstring("permission denied")),
		))
		Expect(strings.Count(err.Error(), "permission denied")).To(Equal(1))
	})

	It("Should fail a purge whose removal of the clock that it ends fails, with no "+
		"success line", func(ctx SpecContext) {
		if os.Geteuid() == 0 {
			Skip("root removes the files of a directory that gives it no write access")
		}
		dir := createClocked(ctx)
		clockDir := filepath.Join(dir, "cesium", "50")
		Expect(os.Chmod(clockDir, 0o500)).To(Succeed())
		DeferCleanup(func() { Expect(os.Chmod(clockDir, 0o700)).To(Succeed()) })
		out, err := runPurge(dir, "13")
		Expect(err).To(SatisfyAll(
			Satisfy(func(err error) bool {
				chErr, ok := errors.AsType[cesium.ChannelError](err)
				return ok && chErr.Key == endedClock &&
					errors.Is(err, cesium.ErrRemoveFailed)
			}),
			MatchError(ContainSubstring("permission denied")),
		))
		Expect(out).ToNot(ContainSubstring("Removed"))
	})
})
