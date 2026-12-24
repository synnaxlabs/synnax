// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build darwin

package service_test

import (
	"bytes"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/service"
	. "github.com/synnaxlabs/x/testutil"
)

// These specs only read this computer, and never change it.
var _ = Describe("macOS service", func() {
	var installed bool
	BeforeEach(func() {
		viper.Reset()
		DeferCleanup(viper.Reset)
		_, err := os.Stat("/Library/LaunchDaemons/com.synnaxlabs.core.plist")
		installed = err == nil
	})
	execute := func(args ...string) (string, error) {
		cmd := service.NewCmd()
		out := new(bytes.Buffer)
		cmd.SetOut(out)
		cmd.SetErr(out)
		cmd.SetArgs(args)
		cmd.SilenceErrors = true
		err := cmd.Execute()
		return out.String(), err
	}

	It("Should find no service on a computer that has none", func() {
		if installed {
			Skip("this computer has the Core service")
		}
		_, found := MustSucceed2(service.Lookup())
		Expect(found).To(BeFalse())
		Expect(service.CheckHold()).To(Succeed())
		Expect(execute("status")).To(ContainSubstring("Status:  Not installed"))
		Expect(execute("start")).Error().
			To(MatchError(ContainSubstring("the Core service is not installed")))
	})

	DescribeTable("Commands that need root", func(args ...string) {
		if os.Geteuid() == 0 {
			Skip("root can change the service of this computer")
		}
		Expect(execute(args...)).Error().
			To(MatchError("run this command as an administrator, with sudo"))
	},
		Entry("install", "install"),
		Entry("uninstall", "uninstall"),
		Entry("stop", "stop"),
		Entry("hold", "stop", "--hold"),
		Entry("restart", "restart"),
		Entry("set", "set", "port", "9091"),
		Entry("log", "log"),
		Entry("support file", "support-file"),
	)

	It("Should refuse to stop for a user", func() {
		if os.Geteuid() == 0 {
			Skip("root can change the service of this computer")
		}
		Expect(service.Stop()).
			To(MatchError("run this command as an administrator, with sudo"))
	})

	It("Should list the commands that a person uses", func() {
		out := MustSucceed(execute("--help"))
		for _, name := range []string{
			"install", "uninstall", "start", "stop", "restart", "set", "status", "log",
			"support-file",
		} {
			Expect(out).To(MatchRegexp(`(?m)^  ` + name + ` `))
		}
		Expect(out).ToNot(MatchRegexp(`(?m)^  (run|control) `))
	})
})
