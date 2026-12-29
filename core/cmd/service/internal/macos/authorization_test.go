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
	"io"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service/internal/macos"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	approved = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	refused  = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

var _ = Describe("Authorization", func() {
	var (
		root     string
		binary   string
		security security
		host     macos.Host
		calls    []string
		actions  macos.Actions
	)
	BeforeEach(func() {
		// macOS limits the length of the path of a socket.
		root = MustSucceed(os.MkdirTemp("/tmp", "synnax"))
		DeferCleanup(func() { Expect(os.RemoveAll(root)).To(Succeed()) })
		Expect(os.MkdirAll(filepath.Join(root, "Library", "LaunchDaemons"), 0o755)).
			To(Succeed())
		binary = filepath.Join(root, "synnax-core")
		Expect(os.WriteFile(binary, []byte("core"), 0o700)).To(Succeed())
		security = newSecurity()
		host = macos.Host{
			Root:        root,
			Launchctl:   newLaunchctl().path(),
			Security:    security.path(),
			StopTimeout: 5 * time.Second,
		}
		calls = nil
		call := func(text string) error {
			calls = append(calls, text)
			return nil
		}
		actions = macos.Actions{
			StartHeld: func() error { return call("start-held") },
			Stop:      func(name string) error { return call("stop for " + name) },
			Restart:   func() error { return call("restart") },
			Set: func(settings []string) error {
				return call("set " + strings.Join(settings, " "))
			},
		}
	})
	// ask sends request over a socket, and returns the answer and the error of Answer.
	ask := func(request string) (string, error) {
		GinkgoHelper()
		listener := MustSucceed(net.Listen("unix", filepath.Join(root, "control")))
		errs := make(chan error, 1)
		go func() {
			defer GinkgoRecover()
			conn := MustSucceed(listener.Accept())
			err := host.Answer(conn, actions)
			Expect(conn.Close()).To(Succeed())
			errs <- err
		}()
		conn, ok := MustSucceed(net.Dial("unix", listener.Addr().String())).(*net.UnixConn)
		Expect(ok).To(BeTrue())
		MustSucceed(io.WriteString(conn, request))
		Expect(conn.CloseWrite()).To(Succeed())
		answer := MustSucceed(io.ReadAll(conn))
		Expect(conn.Close()).To(Succeed())
		var err error
		Eventually(errs).Should(Receive(&err))
		Expect(listener.Close()).To(Succeed())
		return string(answer), err
	}

	It("Should restart the Core with no authorization", func() {
		Expect(ask("restart\n")).To(Equal("ok\n"))
		Expect(calls).To(Equal([]string{"restart"}))
	})

	DescribeTable("Should do what an administrator asks for",
		func(line, call string) {
			Expect(ask(line + "\n" + approved)).To(Equal("ok\n"))
			Expect(calls).To(Equal([]string{call}))
		},
		Entry("start under a hold", "start-held", "start-held"),
		Entry("change the port", "set port 9091", "set port 9091"),
		Entry("encrypt", "set encryption on", "set encryption on"),
	)

	It("Should do each request of the management tool", func() {
		Expect(host.Install(io.Discard, binary)).To(Succeed())
		core := newCore(host.Binary())
		for _, request := range readContract().Requests {
			Expect(ask(request+"\n"+approved)).To(HavePrefix("ok"), request)
			switch {
			case slices.Contains([]string{
				"move", "use-data", "setup", "keep-password", "uninstall",
			}, request):
				Expect(core.args()).To(Equal("service " + request + " --answer -"))
			case request == "move-cancel":
				Expect(core.args()).To(Equal("service move --cancel --answer -"))
			case strings.HasPrefix(request, "update"), request == "undo":
				Expect(core.args()).To(HavePrefix("update "))
			}
		}
		Expect(calls).To(HaveExactElements(
			"start-held",
			HavePrefix("stop for "),
			"restart",
			"set port 9091",
			"set encryption on",
			"set encryption off",
			"set networks none",
			"set networks all",
			"set networks 192.168.1.0/24",
			"set networks fd00:1234::/64",
			"set disk-reserve 2000",
			"set driver on",
			"set driver off",
			"set verbose on",
			"set verbose off",
			"set console-updates on",
			"set console-updates off",
			HavePrefix("set port 65535 encryption off networks 2001:db8:"),
		))
	})

	DescribeTable("Should give another process the rest of the request",
		func(line, args string) {
			Expect(host.Install(io.Discard, binary)).To(Succeed())
			core := newCore(host.Binary())
			Expect(ask(line + "\n" + approved + "the content")).To(Equal("ok\n"))
			Expect(core.args()).To(Equal(args + " --answer -"))
			Expect(core.read("input")).To(Equal("the content"))
			Expect(core.read("group")).To(Equal("own group\n"))
			Expect(calls).To(BeEmpty())
		},
		Entry("a release", "update 0.64.0", "update 0.64.0"),
		Entry("a candidate", "update 0.64.0-rc.1", "update 0.64.0-rc.1"),
		Entry("a release, later",
			"update-when-idle 0.64.0", "update 0.64.0 --when-idle"),
		Entry("a file", "update-file", "update --file -"),
		Entry("a file, later",
			"update-file-when-idle", "update --file - --when-idle"),
		Entry("the update that waits", "update-resume", "update resume"),
		Entry("the end of a wait", "update-cancel", "update cancel"),
		Entry("a version that failed", "update-retry", "update retry"),
		Entry("an undo", "undo", "update undo --yes"),
		Entry("a move of the data", "move", "service move"),
		Entry("the end of a move", "move-cancel", "service move --cancel"),
		Entry("the data of an older Core", "use-data", "service use-data"),
		Entry("the first password", "setup", "service setup"),
		Entry("the shared password", "keep-password", "service keep-password"),
		Entry("an uninstall", "uninstall", "service uninstall"),
	)

	It("Should answer when the other process did not start", func() {
		Expect(ask("update-file\n" + approved)).
			To(HavePrefix("failed to start synnax update: "))
	})

	DescribeTable("Should refuse a request of the Core from an administrator",
		func(line string) {
			if os.Geteuid() == 0 {
				Skip("root can act as the Core")
			}
			Expect(host.Install(io.Discard, binary)).To(Succeed())
			Expect(os.Remove(host.Binary())).To(Succeed())
			for _, authorization := range []string{"", approved} {
				Expect(ask(line + "\n" + authorization)).
					To(Equal("only the Core can ask for this\n"))
			}
		},
		Entry("the update that waits, when nothing records", "update-resume-when-idle"),
		Entry("the update that waits, now", "core-update-resume"),
		Entry("an update", "core-update 0.64.0"),
		Entry("an update that waits", "core-update-when-idle 0.64.0"),
	)

	It("Should stop the Core for the user of the connection", func() {
		Expect(ask("stop\n" + approved)).To(Equal("ok\n"))
		Expect(calls).To(Equal([]string{
			"stop for " + MustSucceed(user.Current()).Username,
		}))
	})

	DescribeTable("Should do nothing with an authorization that macOS refuses",
		func(line string) {
			// An update that starts would give another answer.
			Expect(ask(line + "\n" + refused)).
				To(Equal("only an administrator can do this\n"))
			Expect(calls).To(BeEmpty())
		},
		Entry("start under a hold", "start-held"),
		Entry("stop", "stop"),
		Entry("change the port", "set port 9091"),
		Entry("update", "update 0.64.0"),
		Entry("update from a file", "update-file"),
		Entry("update now", "update-resume"),
		Entry("cancel an update", "update-cancel"),
		Entry("allow a version again", "update-retry"),
		Entry("undo", "undo"),
		Entry("move the data", "move"),
		Entry("cancel a move", "move-cancel"),
		Entry("use the data of an older Core", "use-data"),
		Entry("set the first password", "setup"),
		Entry("keep the shared password", "keep-password"),
		Entry("uninstall", "uninstall"),
	)

	DescribeTable("Should do nothing with an authorization that does not end",
		func(authorization string, cause error) {
			answer, err := ask("stop\n" + authorization)
			Expect(err).To(MatchError(cause))
			Expect(answer).To(BeEmpty())
			Expect(calls).To(BeEmpty())
		},
		Entry("no bytes", "", io.EOF),
		Entry("too few bytes", approved[1:], io.ErrUnexpectedEOF),
	)

	It("Should do nothing when it cannot ask macOS", func() {
		host.Security = filepath.Join(root, "gone")
		Expect(ask("stop\n" + approved)).To(ContainSubstring("no such file"))
		Expect(calls).To(BeEmpty())
	})

	It("Should tell why an action failed, in one line", func() {
		actions.Restart = func() error { return errors.New("the Core\ndid not stop") }
		Expect(ask("restart\n")).To(Equal("the Core did not stop\n"))
	})

	Describe("Rule", func() {
		value := func(key string) string {
			GinkgoHelper()
			out := MustSucceed(exec.Command(
				"/usr/bin/plutil", "-extract", key, "raw", "-o", "-", security.rule(),
			).CombinedOutput())
			return strings.TrimSpace(string(out))
		}

		It("Should ask an administrator each time", func() {
			Expect(host.Install(io.Discard, binary)).To(Succeed())
			Expect(value("class")).To(Equal("user"))
			Expect(value("group")).To(Equal("admin"))
			Expect(value("allow-root")).To(Equal("false"))
			Expect(value("shared")).To(Equal("false"))
			Expect(value("timeout")).To(Equal("30"))
			Expect(value("default-prompt.en")).
				To(Equal("Synnax Core Manager wants to make a change."))
		})

		It("Should replace a rule that another user added", func() {
			Expect(os.WriteFile(security.rule(), []byte("allow"), 0o600)).To(Succeed())
			Expect(host.Install(io.Discard, binary)).To(Succeed())
			Expect(value("class")).To(Equal("user"))
			Expect(os.WriteFile(security.rule(), []byte("allow"), 0o600)).To(Succeed())
			Expect(host.Configure()).To(Succeed())
			Expect(value("class")).To(Equal("user"))
		})

		It("Should not open the socket when macOS refuses the rule", func() {
			Expect(os.WriteFile(filepath.Join(security.dir, "refuse"), nil, 0o600)).
				To(Succeed())
			Expect(host.Install(io.Discard, binary)).To(MatchError(And(
				ContainSubstring("failed to write the right "+readContract().Right),
				ContainSubstring("NO (-60005)"),
			)))
			Expect(filepath.Glob(filepath.Join(
				root, "Library", "LaunchDaemons", "*.control.plist",
			))).To(BeEmpty())
		})

		It("Should go with the service", func(ctx SpecContext) {
			Expect(host.Install(io.Discard, binary)).To(Succeed())
			Expect(host.Uninstall(ctx, GinkgoWriter, newTool(root, host))).To(Succeed())
			Expect(security.rule()).ToNot(BeAnExistingFile())
		})

		It("Should let the service go when it is gone already", func(ctx SpecContext) {
			Expect(host.Install(io.Discard, binary)).To(Succeed())
			Expect(os.Remove(security.rule())).To(Succeed())
			Expect(host.Uninstall(ctx, GinkgoWriter, newTool(root, host))).To(Succeed())
		})
	})
})
