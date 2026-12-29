// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package update_test

import (
	"bytes"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service"
	"github.com/synnaxlabs/synnax/cmd/update"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/release"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
)

// serviceName is the name of the real service, because the commands take no other.
const serviceName = "SynnaxCore"

var _ = Describe("A hold", Serial, func() {
	// A hold counts only while the service is disabled, so the specs install one that
	// cannot start. They never touch a Core service that the computer has already.
	BeforeEach(func() {
		if !windows.GetCurrentProcessToken().IsElevated() {
			Skip("only an administrator can install a service")
		}
		manager := MustSucceed(mgr.Connect())
		DeferCleanup(manager.Disconnect)
		if installed, err := manager.OpenService(serviceName); err == nil {
			Expect(installed.Close()).To(Succeed())
			Skip("this computer has a Core service")
		}
		held := MustSucceed(manager.CreateService(
			serviceName,
			filepath.Join(GinkgoT().TempDir(), "synnax.exe"),
			mgr.Config{StartType: mgr.StartDisabled},
		))
		DeferCleanup(func() {
			Expect(held.Delete()).To(Succeed())
			Expect(held.Close()).To(Succeed())
		})
		GinkgoT().Setenv("ProgramData", GinkgoT().TempDir())
		Expect(installation.WriteHold(installation.StateDir(), installation.Hold{
			User:      "Operator",
			Created:   telem.NewTimeStamp(time.Now()),
			StartType: installation.StartTypeAutomatic,
		})).To(Succeed())
		Expect(os.WriteFile(
			service.ConfigPath(),
			[]byte("data: '"+GinkgoT().TempDir()+"'\n"),
			0o600,
		)).To(Succeed())
	})
	execute := func(args ...string) error {
		cmd := update.NewCmd(release.Config{})
		cmd.SetOut(new(bytes.Buffer))
		cmd.SetErr(new(bytes.Buffer))
		cmd.SetArgs(args)
		return cmd.Execute()
	}

	DescribeTable("Should stop an update before it changes a file",
		func(args ...string) {
			Expect(execute(args...)).
				To(MatchError(HavePrefix("Operator stopped the Core on ")))
		},
		Entry("a file", "--file", filepath.Join("missing", "synnax.exe")),
		Entry("a release", "0.61.0"),
		Entry("an update that waits", "resume"),
	)

	It("Should stop an undo, and say how to go on", func() {
		Expect(execute("undo")).To(MatchError(And(
			HavePrefix("an undo starts the Core again, which a hold blocks. "),
			ContainSubstring("Run `synnax service start` as an administrator"),
			ContainSubstring("Operator stopped the Core on "),
		)))
	})
})
