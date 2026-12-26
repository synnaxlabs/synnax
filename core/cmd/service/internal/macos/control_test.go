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
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service/internal/launch"
	"github.com/synnaxlabs/synnax/cmd/service/internal/macos"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	controlLabel  = "com.synnaxlabs.core.control"
	controlTarget = "system/" + controlLabel
)

// conn records the last deadline, because a spec does not wait for one.
type conn struct {
	net.Conn
	deadline time.Time
}

func (c *conn) SetDeadline(t time.Time) error {
	c.deadline = t
	return c.Conn.SetDeadline(t)
}

var _ = Describe("Control job", func() {
	var (
		root      string
		socket    string
		launchctl launchctl
		host      macos.Host
	)
	BeforeEach(func() {
		// macOS limits the length of the path of a socket.
		root = MustSucceed(os.MkdirTemp("/tmp", "synnax"))
		DeferCleanup(func() { Expect(os.RemoveAll(root)).To(Succeed()) })
		Expect(os.MkdirAll(filepath.Join(root, "Library", "LaunchDaemons"), 0o755)).
			To(Succeed())
		socket = filepath.Join(root, "var", "run", controlLabel+".sock")
		Expect(os.MkdirAll(filepath.Dir(socket), 0o755)).To(Succeed())
		binary := filepath.Join(root, "synnax-core")
		Expect(os.WriteFile(binary, []byte("core"), 0o700)).To(Succeed())
		launchctl = newLaunchctl()
		host = macos.Host{
			Root:        root,
			Launchctl:   launchctl.path(),
			Security:    newSecurity().path(),
			StopTimeout: 5 * time.Second,
		}
		Expect(host.Install(io.Discard, binary)).To(Succeed())
	})
	job := func() string {
		return filepath.Join(root, "Library", "LaunchDaemons", controlLabel+".plist")
	}
	// ask sends request, and returns the answer and the error of Answer.
	ask := func(request string) (string, error) {
		GinkgoHelper()
		user, control := net.Pipe()
		errs := make(chan error, 1)
		recorded := &conn{Conn: control}
		go func() {
			defer GinkgoRecover()
			err := host.Answer(recorded, macos.Actions{})
			Expect(control.Close()).To(Succeed())
			errs <- err
		}()
		go func() {
			defer GinkgoRecover()
			// Answer can close the connection before it reads a long request.
			if _, err := io.WriteString(user, request); err != nil {
				Expect(err).To(MatchError(io.ErrClosedPipe))
			}
			if !strings.HasSuffix(request, "\n") {
				Expect(user.Close()).To(Succeed())
			}
		}()
		answer, err := io.ReadAll(user)
		if err != nil {
			Expect(err).To(MatchError(io.ErrClosedPipe))
		}
		err = <-errs
		Expect(recorded.deadline).
			To(BeTemporally("~", time.Now(), 10*time.Second))
		return string(answer), err
	}

	Describe("Install", func() {
		It("Should load the job, and load it again only when it changed", func() {
			Expect(launchctl.calls()).To(ConsistOf("bootstrap system " + job()))
			Expect(host.Update()).To(Succeed())
			Expect(os.WriteFile(job(), []byte("old"), 0o644)).To(Succeed())
			Expect(host.Update()).To(Succeed())
			Expect(launchctl.calls()).To(Equal([]string{
				"bootout " + controlTarget,
				"bootstrap system " + job(),
			}))
		})

		It("Should write a job that launchd can read", func() {
			value := func(key string) string {
				GinkgoHelper()
				out := MustSucceed(exec.Command(
					"/usr/bin/plutil", "-extract", key, "raw", "-o", "-", job(),
				).CombinedOutput())
				return strings.TrimSpace(string(out))
			}
			Expect(value("Label")).To(Equal(controlLabel))
			Expect(value("ProgramArguments")).To(Equal("3"))
			Expect(value("ProgramArguments.0")).To(Equal(host.Binary()))
			Expect(value("ProgramArguments.1")).To(Equal("service"))
			Expect(value("ProgramArguments.2")).To(Equal("control"))
			Expect(value("EnvironmentVariables.HOME")).To(Equal(host.Dir()))
			Expect(value("Sockets.Control.SockPathName")).
				To(Equal(filepath.Join(root, readContract().Socket)))
			Expect(value("Sockets.Control.SockPathMode")).To(Equal("438"))
			Expect(value("inetdCompatibility.Wait")).To(Equal("false"))
		})

		It("Should remove the job with the service", func(ctx SpecContext) {
			launchctl.calls()
			Expect(os.WriteFile(socket, nil, 0o600)).To(Succeed())
			Expect(host.Uninstall(ctx, GinkgoWriter, newTool(root, host))).To(Succeed())
			Expect(launchctl.calls()).To(ContainElement("bootout " + controlTarget))
			Expect(job()).ToNot(BeAnExistingFile())
			Expect(socket).ToNot(BeAnExistingFile())
		})
	})

	Describe("Answer", func() {
		BeforeEach(func() { launchctl.calls() })

		It("Should start the Core for any user", func() {
			Expect(ask("start\n")).To(Equal("ok\n"))
			Expect(launchctl.calls()).To(HaveExactElements(
				HavePrefix("bootstrap system "),
			))
		})

		It("Should not start a Core on hold", func() {
			Expect(launch.Hold(host.StateDir(), host)).To(Succeed())
			launchctl.calls()
			Expect(ask("start\n")).To(ContainSubstring(" stopped the Core on "))
			Expect(filepath.Join(launchctl.dir, "calls")).ToNot(BeAnExistingFile())
		})

		It("Should tell why the start failed, in one line", func() {
			Expect(host.TurnOff()).To(Succeed())
			answer := MustSucceed(ask("start\n"))
			Expect(answer).To(ContainSubstring("Service is disabled"))
			Expect(strings.Count(answer, "\n")).To(Equal(1))
		})

		DescribeTable("Should do nothing for another request, and not repeat it",
			func(request string) {
				Expect(ask(request)).To(Equal("the request is not known\n"))
				Expect(filepath.Join(launchctl.dir, "calls")).
					ToNot(BeAnExistingFile())
			},
			Entry("another verb", "install\n"),
			Entry("a password on the line", "setup secret\n"),
			Entry("an uninstall with a path", "uninstall /tmp/evil\n"),
			Entry("an argument", "start /tmp/evil\n"),
			Entry("an argument of an administrator", "stop /tmp/evil\n"),
			Entry("a path for the log", "log /tmp/evil\n"),
			Entry("a path for the support file", "support-file /tmp/evil\n"),
			Entry("a setting with no value", "set port\n"),
			Entry("a setting with two values", "set port 9091 9092\n"),
			Entry("an update with no version", "update\n"),
			Entry("an update to a path", "update /tmp/evil\n"),
			Entry("an update with a flag", "update --file=/tmp/evil\n"),
			Entry("an update with a second argument", "update 0.64.0 --file\n"),
			Entry("a file with a path", "update-file /tmp/evil\n"),
			Entry("an undo to a backup", "undo 1793000000-0.60.1\n"),
			Entry("a space", " start\n"),
			Entry("other letters", "START\n"),
			Entry("a zero byte", "start\x00\n"),
			Entry("no verb", "\n"),
		)

		DescribeTable("Should not answer a request that does not end",
			func(request string) {
				answer, err := ask(request)
				Expect(err).To(MatchError(io.EOF))
				Expect(answer).To(BeEmpty())
				Expect(filepath.Join(launchctl.dir, "calls")).
					ToNot(BeAnExistingFile())
			},
			Entry("no bytes", ""),
			Entry("no end of the line", "start"),
		)

		It("Should not answer a request that is too long", func() {
			answer, err := ask(strings.Repeat("start", 1000) + "\n")
			Expect(err).To(MatchError("the request is too long"))
			Expect(answer).To(BeEmpty())
			Expect(filepath.Join(launchctl.dir, "calls")).ToNot(BeAnExistingFile())
		})
	})

	Describe("RequestStart", func() {
		// serve answers one connection to the socket, as launchd makes the job do.
		serve := func(answer func(net.Conn)) {
			GinkgoHelper()
			listener := MustSucceed(net.Listen("unix", socket))
			done := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(done)
				conn := MustSucceed(listener.Accept())
				answer(conn)
				Expect(conn.Close()).To(Succeed())
			}()
			DeferCleanup(func() {
				Eventually(done).Should(BeClosed())
				Expect(listener.Close()).To(Succeed())
			})
		}

		It("Should start the Core", func() {
			launchctl.calls()
			serve(
				func(conn net.Conn) { Expect(host.Answer(conn, macos.Actions{})).To(Succeed()) },
			)
			Expect(host.RequestStart()).To(Succeed())
			Expect(launchctl.calls()).To(HaveExactElements(
				HavePrefix("bootstrap system "),
			))
		})

		It("Should return the answer of the job as an error", func() {
			Expect(launch.Hold(host.StateDir(), host)).To(Succeed())
			serve(
				func(conn net.Conn) { Expect(host.Answer(conn, macos.Actions{})).To(Succeed()) },
			)
			Expect(host.RequestStart()).
				To(MatchError(ContainSubstring(" stopped the Core on ")))
		})

		It("Should fail when the job gives no answer", func() {
			serve(func(net.Conn) {})
			Expect(host.RequestStart()).
				To(MatchError(ContainSubstring("gave no answer")))
		})

		It("Should fail when nothing listens", func() {
			Expect(host.RequestStart()).
				To(MatchError(ContainSubstring("failed to ask macOS to start the Core")))
		})

		It("Should tell when there is no service", func(ctx SpecContext) {
			Expect(host.Uninstall(ctx, GinkgoWriter, newTool(root, host))).To(Succeed())
			Expect(host.RequestStart()).
				To(MatchError(ContainSubstring("is not installed")))
		})
	})

	Describe("RequestResume", func() {
		// answerOnce answers one connection to the socket.
		answerOnce := func() {
			GinkgoHelper()
			listener := MustSucceed(net.Listen("unix", socket))
			done := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(done)
				conn := MustSucceed(listener.Accept())
				Expect(host.Answer(conn, macos.Actions{})).To(Succeed())
				Expect(conn.Close()).To(Succeed())
			}()
			DeferCleanup(func() {
				Eventually(done).Should(BeClosed())
				Expect(listener.Close()).To(Succeed())
			})
		}

		It("Should ask for the update as the Core", func() {
			core := newCore(host.Binary())
			answerOnce()
			if os.Geteuid() != 0 {
				Expect(host.RequestResume()).
					To(MatchError("only the Core can ask for this"))
				return
			}
			Expect(host.RequestResume()).To(Succeed())
			Expect(core.args()).To(Equal("update resume --when-idle"))
		})

		It("Should fail when nothing listens", func() {
			Expect(host.RequestResume()).To(MatchError(
				ContainSubstring("failed to ask macOS to start the update"),
			))
		})
	})
})
