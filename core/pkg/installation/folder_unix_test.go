// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build !windows

package installation_test

import (
	"os"
	"path/filepath"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/installation"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Access to the state folder", Serial, func() {
	It("Should let every user read under the permission mask of the Core", func() {
		mask := syscall.Umask(0o077)
		DeferCleanup(func() { syscall.Umask(mask) })
		dir := filepath.Join(GinkgoT().TempDir(), "state")
		Expect(installation.WriteHold(dir, installation.Hold{
			StartType: installation.StartTypeAutomatic,
		})).To(Succeed())
		mode := func(path string) os.FileMode {
			GinkgoHelper()
			return MustSucceed(os.Stat(path)).Mode().Perm()
		}
		Expect(mode(dir)).To(Equal(os.FileMode(0o755)))
		Expect(mode(filepath.Join(dir, "hold.json"))).To(Equal(os.FileMode(0o644)))
		config := filepath.Join(GinkgoT().TempDir(), "config.yaml")
		Expect(os.WriteFile(config, []byte("insecure: true\n"), 0o600)).To(Succeed())
		copies := DeferClose(&installation.Copies{})
		Expect(copies.Open(installation.CopiesConfig{
			Dir: dir, ConfigPath: config, CrashLogPath: config,
		})).To(Succeed())
		paths := MustSucceed(installation.FindCopies(dir))
		Expect(mode(paths.Log)).To(Equal(os.FileMode(0o644)))
		Expect(mode(paths.Config)).To(Equal(os.FileMode(0o644)))
		Expect(mode(paths.CrashLog)).To(Equal(os.FileMode(0o644)))
	})
})

var _ = Describe("A state folder with no space for a new file", Serial, func() {
	var (
		dir string
		r   *installation.Reporter
	)
	cause := &installation.Cause{Variant: installation.DiskFullCause{
		BaseCause: installation.BaseCause{Message: "no space left on device"},
	}}
	BeforeEach(func() {
		if os.Geteuid() == 0 {
			Skip("root can make a file in each folder")
		}
		dir = filepath.Join(GinkgoT().TempDir(), "state")
		r = MustSucceed(installation.OpenReporter(installation.ReporterConfig{
			Dir:      dir,
			Version:  "0.64.0",
			Interval: time.Millisecond,
		}))
		Expect(os.Chmod(dir, 0o555)).To(Succeed())
		DeferCleanup(os.Chmod, dir, os.FileMode(0o755))
	})

	It("Should still get the last state", func() {
		r.Close(cause)
		Expect(MustSucceed(installation.ReadState(dir)).Cause).To(Equal(cause))
	})

	It("Should still tell that the disk is full, and that it has room", func(
		ctx SpecContext,
	) {
		r.DiskFull(true)
		Eventually(installation.ReadState).WithContext(ctx).WithArguments(dir).
			Should(HaveField("DiskFull", BeTrue()))
		Expect(os.Chmod(dir, 0o755)).To(Succeed())
		r.DiskFull(false)
		Eventually(installation.ReadState).WithContext(ctx).WithArguments(dir).
			Should(HaveField("DiskFull", BeFalse()))
	}, SpecTimeout(time.Minute))

	It("Should keep the whole old state until then", func() {
		r.Step(installation.StepDriver)
		Consistently(installation.ReadState).WithArguments(dir).
			WithTimeout(100 * time.Millisecond).
			Should(HaveField("Step", installation.StepConfig))
		r.Close(nil)
		Expect(MustSucceed(installation.ReadState(dir)).Step).
			To(Equal(installation.StepDriver))
	})

	It("Should let every user read a last state that is the first", func() {
		Expect(os.Chmod(dir, 0o755)).To(Succeed())
		path := filepath.Join(dir, "core.json")
		Expect(os.Remove(path)).To(Succeed())
		// A folder with the name of the temporary file stops only the new file.
		Expect(os.MkdirAll(filepath.Join(path+".tmp", "keep"), 0o755)).To(Succeed())
		mask := syscall.Umask(0o077)
		DeferCleanup(func() { syscall.Umask(mask) })
		r.Close(cause)
		Expect(MustSucceed(os.Stat(path)).Mode().Perm()).
			To(Equal(os.FileMode(0o644)))
	})
})
