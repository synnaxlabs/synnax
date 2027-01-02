// Copyright 2027 Synnax Labs, Inc.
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
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json/v2"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/service"
	"github.com/synnaxlabs/x/encoding/zip"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"golang.org/x/sys/unix"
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
		Expect(service.CertsDir()).To(BeEmpty())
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
		Entry("set", "set", "port", "9091"),
		Entry("setup", "setup"),
	)

	It("Should take the paths of a Core that a person starts in a terminal", func() {
		if os.Geteuid() == 0 {
			Skip("root can change the service of this computer")
		}
		viper.SetConfigType("yaml")
		Expect(viper.ReadConfig(strings.NewReader(
			"data: /old/data\nlog-file-path: ./synnax-logs/synnax.log\n",
		))).To(Succeed())
		Expect(execute("install", "--copy-data")).Error().
			To(MatchError("run this command as an administrator, with sudo"))
		Expect(viper.GetString("data")).To(Equal("/old/data"))
		Expect(viper.GetString("certs-dir")).To(Equal("/usr/local/synnax/certs"))
		Expect(viper.GetString("log-file-path")).
			To(Equal(filepath.Join(service.ConfigDir(), "logs", "synnax.log")))
	})

	DescribeTable("Relative paths of a Core that a person starts in a terminal",
		func(settings, key, path string) {
			config := filepath.Join(GinkgoT().TempDir(), "config.yaml")
			Expect(os.WriteFile(config, []byte(settings), 0o600)).To(Succeed())
			viper.SetConfigFile(config)
			Expect(viper.ReadInConfig()).To(Succeed())
			Expect(execute("install", "--copy-data")).Error().To(SatisfyAll(
				MatchError(
					func(err error) bool {
						return errors.Is(err, validate.ErrValidation)
					},
					"validate.ErrValidation",
				),
				MatchError(fmt.Sprintf(
					"write the full path of %s in %s. %q is not a full path",
					key, config, path,
				)),
			))
		},
		Entry("data", "data: ./old", "data", "./old"),
		Entry("no data folder", "insecure: true", "data", "synnax-data"),
		Entry("certificates", "data: /old\ncerts-dir: certs", "certs-dir", "certs"),
		Entry(
			"key of the secrets",
			"data: /old\nsecrets-key-file: old.key", "secrets-key-file", "old.key",
		),
		Entry("secrets", "data: /old\nsecrets-dir: keys", "secrets-dir", "keys"),
		Entry("license", "data: /old\nlicense-file: key", "license-file", "key"),
	)

	It("Should refuse a setting of another type before it copies the data", func() {
		if _, err := os.Stat(service.ConfigPath()); err == nil {
			Skip("this computer has a config file of the Core service")
		}
		viper.SetConfigType("yaml")
		Expect(viper.ReadConfig(strings.NewReader("data: /old\ninsecure: yes\n"))).
			To(Succeed())
		Expect(execute("install", "--copy-data")).Error().
			To(MatchError(`invalid --insecure: "yes" is not true or false`))
	})

	It("Should take a relative path of a flag", func() {
		if os.Geteuid() == 0 {
			Skip("root can change the service of this computer")
		}
		Expect(execute("install", "--copy-data", "--data=./old")).Error().
			To(MatchError("run this command as an administrator, with sudo"))
	})

	It("Should save a support file for each user", func() {
		dir := GinkgoT().TempDir()
		path := filepath.Join(dir, "support.zip")
		Expect(execute("support-file", path)).To(ContainSubstring(path))
		folder := MustOpen(os.OpenRoot(dir))
		var files zip.Files
		Expect(zip.Codec.Decode(
			MustSucceed(folder.ReadFile("support.zip")), &files,
		)).To(Succeed())
		Expect(files).To(And(HaveKey("summary.json"), HaveKey("service.txt")))
	})

	It("Should know each command that the management tool can start", func() {
		var contract struct {
			MacOS struct {
				UserCommands []string `json:"user_commands"`
			} `json:"macos"`
		}
		Expect(json.Unmarshal(
			MustSucceed(os.ReadFile("../../testdata/manager/requests.json")),
			&contract,
		)).To(Succeed())
		Expect(contract.MacOS.UserCommands).To(HaveLen(2))
		for _, line := range contract.MacOS.UserCommands {
			args := strings.Fields(strings.TrimPrefix(line, "service "))
			cmd, rest := MustSucceed2(
				service.NewCmd().Find(append(args, "--answer", "-")),
			)
			Expect(cmd.Name()).To(Equal(args[0]))
			Expect(cmd.ParseFlags(rest)).To(Succeed(), line)
			Expect(cmd.ValidateArgs(cmd.Flags().Args())).To(Succeed(), line)
		}
	})

	It("Should print the log for each user", func() {
		if installed {
			Skip("this computer has the Core service")
		}
		Expect(execute("log")).Error().
			To(MatchError("the log of the Core is empty"))
	})

	It("Should send the support file to the management tool", func() {
		conns := MustSucceed(unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0))
		tool := DeferClose(os.NewFile(uintptr(conns[0]), "tool"))
		answers := make(chan []byte, 1)
		go func() {
			defer GinkgoRecover()
			answers <- MustSucceed(io.ReadAll(tool))
		}()
		cmd := service.NewCmd()
		cmd.SetArgs([]string{"support-file", "--answer", "-"})
		in := os.NewFile(uintptr(conns[1]), "command")
		cmd.SetIn(in)
		Expect(cmd.Execute()).To(Succeed())
		Expect(in.Close()).To(Succeed())
		var answer []byte
		Eventually(answers).Should(Receive(&answer))
		line, data, found := bytes.Cut(answer, []byte("\n"))
		Expect(found).To(BeTrue())
		Expect(string(line)).To(Equal(fmt.Sprintf("ok %d", len(data))))
		Expect(string(data)).To(HavePrefix("PK"))
	})

	It("Should give the management tool the result of an uninstall", func() {
		if os.Geteuid() == 0 {
			Skip("root can change the service of this computer")
		}
		conns := MustSucceed(unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0))
		tool := DeferClose(os.NewFile(uintptr(conns[0]), "tool"))
		cmd := service.NewCmd()
		cmd.SetArgs([]string{"uninstall", "--answer", "-"})
		cmd.SetIn(DeferClose(os.NewFile(uintptr(conns[1]), "command")))
		cmd.SetOut(GinkgoWriter)
		cmd.SetErr(GinkgoWriter)
		cmd.SilenceErrors = true
		const refusal = "run this command as an administrator, with sudo"
		Expect(cmd.Execute()).To(MatchError(refusal))
		Expect(bufio.NewReader(tool).ReadString('\n')).To(Equal(refusal + "\n"))
	})

	Describe("Move", func() {
		DescribeTable("Should refuse a request with",
			func(want string, args ...string) {
				cmd := service.NewCmd()
				cmd.SetArgs(append([]string{"move"}, args...))
				cmd.SetOut(GinkgoWriter)
				cmd.SetErr(GinkgoWriter)
				Expect(cmd.Execute()).To(MatchError(want))
			},
			Entry("no folder", "the command needs the new folder"),
			Entry("a folder for a cancel", "--cancel takes no folder",
				"--cancel", "/tmp/data"),
		)

		It("Should refuse for a user", func() {
			if os.Geteuid() == 0 {
				Skip("root can change the service of this computer")
			}
			const refusal = "run this command as an administrator, with sudo"
			Expect(execute("move", "/tmp/data")).Error().To(MatchError(refusal))
			Expect(execute("move", "--resume")).Error().To(MatchError(refusal))
			Expect(execute("move", "--cancel")).Error().To(MatchError(refusal))
		})

		DescribeTable("Should check the path that the management tool sends",
			func(path, want string) {
				if os.Geteuid() == 0 {
					Skip("root can change the service of this computer")
				}
				conns := MustSucceed(unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0))
				tool := os.NewFile(uintptr(conns[0]), "tool")
				size := binary.BigEndian.AppendUint64(nil, uint64(len(path)))
				Expect(tool.Write(append(size, path...))).To(Equal(8 + len(path)))
				DeferClose(tool)
				cmd := service.NewCmd()
				cmd.SetArgs([]string{"move", "--answer", "-"})
				cmd.SetIn(DeferClose(os.NewFile(uintptr(conns[1]), "command")))
				cmd.SetOut(GinkgoWriter)
				cmd.SetErr(GinkgoWriter)
				cmd.SilenceErrors = true
				Expect(cmd.Execute()).To(MatchError(want))
				Expect(bufio.NewReader(tool).ReadString('\n')).To(Equal(want + "\n"))
			},
			Entry("a folder", "/Volumes/My Disk/Synnax Core",
				"run this command as an administrator, with sudo"),
			Entry("no path", "", "the path of the folder is not valid"),
			Entry("bytes that are no text", "/\xff",
				"the path of the folder is not valid"),
			Entry("a path that is too long", "/"+strings.Repeat("a", 4096),
				"the path of the folder is too long"),
		)
	})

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
			"install",
			"uninstall",
			"start",
			"stop",
			"restart",
			"set",
			"move",
			"setup",
			"status",
			"log",
			"support-file",
		} {
			Expect(out).To(MatchRegexp(`(?m)^  ` + name + ` `))
		}
		Expect(out).ToNot(MatchRegexp(`(?m)^  (run|control) `))
	})
})
