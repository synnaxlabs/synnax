// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build linux

package service_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service"
	"github.com/synnaxlabs/x/encoding/zip"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Current", func() {
	// program puts a fake program with script on the PATH until the spec ends.
	program := func(name, script string) {
		GinkgoHelper()
		dir := GinkgoT().TempDir()
		Expect(os.WriteFile(
			filepath.Join(dir, name),
			[]byte("#!/bin/sh\n"+script),
			0o755,
		)).To(Succeed())
		GinkgoT().Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	// unit makes systemd report the Core service with the given process and policy.
	unit := func(process int, restart string) {
		GinkgoHelper()
		program("systemctl", fmt.Sprintf(
			"printf 'LoadState=loaded\nActiveState=active\nSubState=running\n"+
				"MainPID=%d\nExecMainStatus=0\nRestart=%s\n'\n",
			process,
			restart,
		))
	}
	BeforeEach(func() { GinkgoT().Setenv("INVOCATION_ID", "1") })

	It("Should return the service that this process is", func() {
		unit(os.Getpid(), "always")
		current := MustSucceed(service.Current())
		Expect(current).ToNot(BeNil())
		Expect(current.CheckRestart()).To(Succeed())
		Expect(current.Describe()).To(ContainSubstring(
			fmt.Sprintf("active (running) (PID: %d)", os.Getpid()),
		))
	})

	It("Should return nothing for a process that systemd did not start", func() {
		GinkgoT().Setenv("INVOCATION_ID", "")
		unit(os.Getpid(), "always")
		Expect(service.Current()).To(BeNil())
	})

	It("Should return nothing for the process of another unit", func() {
		unit(os.Getpid()+1, "always")
		Expect(service.Current()).To(BeNil())
	})

	It("Should return why systemd does not answer", func() {
		program("systemctl", "echo 'no bus' >&2; exit 1")
		Expect(service.Current()).Error().To(MatchError(ContainSubstring("no bus")))
	})

	DescribeTable("Restart",
		func(policy string, restarts bool) {
			unit(os.Getpid(), policy)
			current := MustSucceed(service.Current())
			if restarts {
				Expect(current.CheckRestart()).To(Succeed())
				return
			}
			Expect(current.CheckRestart()).To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("Restart="+policy)),
			))
		},
		Entry("always", "always", true),
		Entry("after a failure", "on-failure", true),
		Entry("after a signal", "on-abnormal", false),
		Entry("never", "no", false),
	)

	Describe("support-file", func() {
		execute := func(args ...string) error {
			cmd := service.NewCmd()
			cmd.SilenceErrors = true
			cmd.SetArgs(append([]string{"support-file"}, args...))
			cmd.SetOut(new(bytes.Buffer))
			cmd.SetErr(new(bytes.Buffer))
			return cmd.Execute()
		}

		It("Should refuse a user other than root", func() {
			if os.Geteuid() == 0 {
				Skip("root can save a support file")
			}
			Expect(execute()).To(MatchError("run this command as root"))
		})

		It("Should hold the journal when there is no log file", func() {
			if os.Geteuid() != 0 {
				Skip("only root can save a support file")
			}
			unit(1, "always")
			program("journalctl", "[ \"$2\" = synnax ] && echo 'the Core started'")
			path := filepath.Join(GinkgoT().TempDir(), "support.zip")
			Expect(execute(path)).To(Succeed())
			var files zip.Files
			Expect(
				zip.Codec.Decode(
					MustSucceed(os.ReadFile(filepath.Clean(path))),
					&files,
				),
			).To(Succeed())
			Expect(files).To(HaveKeyWithValue(
				"logs/synnax.log", []byte("the Core started\n"),
			))
			Expect(
				MustSucceed(os.Stat(path)).Mode().Perm(),
			).To(Equal(os.FileMode(0o600)))
			Expect(execute(path)).To(MatchError(os.ErrExist))

			By("Not following a link")
			target := filepath.Join(GinkgoT().TempDir(), "target")
			link := filepath.Join(GinkgoT().TempDir(), "link.zip")
			Expect(os.Symlink(target, link)).To(Succeed())
			Expect(execute(link)).To(MatchError(os.ErrExist))
			Expect(target).ToNot(BeAnExistingFile())
		})
	})
})
