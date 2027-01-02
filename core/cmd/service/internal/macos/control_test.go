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
	"bufio"
	"context"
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
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/errors"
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
	ask := func(ctx context.Context, request string) (string, error) {
		GinkgoHelper()
		user, control := net.Pipe()
		errs := make(chan error, 1)
		recorded := &conn{Conn: control}
		go func() {
			defer GinkgoRecover()
			err := host.Answer(ctx, recorded, macos.Actions{})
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
			Expect(host.Configure()).To(Succeed())
			Expect(os.WriteFile(job(), []byte("old"), 0o644)).To(Succeed())
			Expect(host.Configure()).To(Succeed())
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

		It("Should start the Core for any user", func(ctx SpecContext) {
			Expect(ask(ctx, "start\n")).To(Equal("ok\n"))
			Expect(launchctl.calls()).To(HaveExactElements(
				HavePrefix("bootstrap system "),
			))
		})

		It("Should not start a Core on hold", func(ctx SpecContext) {
			Expect(launch.Hold(host.StateDir(), "ana", host)).To(Succeed())
			launchctl.calls()
			Expect(ask(ctx, "start\n")).To(ContainSubstring(" stopped the Core on "))
			Expect(filepath.Join(launchctl.dir, "calls")).ToNot(BeAnExistingFile())
		})

		It(
			"Should start no Core that a move of its data needs stopped",
			func(ctx SpecContext) {
				move := installation.Move{
					From:  "/old",
					To:    "/new",
					Phase: installation.MovePhaseSwitching,
				}
				Expect(installation.WriteMove(host.StateDir(), move)).To(Succeed())
				Expect(ask(ctx, "start\n")).To(Equal(
					"a move of the data to /new is in progress\n",
				))
				Expect(filepath.Join(launchctl.dir, "calls")).ToNot(BeAnExistingFile())
				move.Phase = installation.MovePhaseCopying
				Expect(installation.WriteMove(host.StateDir(), move)).To(Succeed())
				Expect(ask(ctx, "start\n")).To(Equal("ok\n"))
			},
		)

		It("Should tell why the start failed, in one line", func(ctx SpecContext) {
			Expect(host.TurnOff()).To(Succeed())
			answer := MustSucceed(ask(ctx, "start\n"))
			Expect(answer).To(ContainSubstring("Service is disabled"))
			Expect(strings.Count(answer, "\n")).To(Equal(1))
		})

		DescribeTable("Should do nothing for another request, and not repeat it",
			func(ctx SpecContext, request string) {
				Expect(ask(ctx, request)).To(Equal("the request is not known\n"))
				Expect(filepath.Join(launchctl.dir, "calls")).
					ToNot(BeAnExistingFile())
			},
			Entry("another verb", "install\n"),
			Entry("a password on the line", "setup secret\n"),
			Entry("an uninstall with a path", "uninstall /tmp/evil\n"),
			Entry("an argument", "start /tmp/evil\n"),
			Entry("an argument of an administrator", "stop /tmp/evil\n"),
			Entry("the log", "log\n"),
			Entry("a setting with no value", "set port\n"),
			Entry("a move with a path", "move /tmp/evil\n"),
			Entry("a setting with two values", "set port 9091 9092\n"),
			Entry("an update with no version", "update\n"),
			Entry("an update to a path", "update /tmp/evil\n"),
			Entry("an update with a flag", "update --file=/tmp/evil\n"),
			Entry("an update with a second argument", "update 0.64.0 --file\n"),
			Entry("a file with a path", "update-file /tmp/evil\n"),
			Entry("an update of the Core with no version", "core-update\n"),
			Entry("an update of the Core with a file", "core-update --file=/tmp/x\n"),
			Entry("an update of the Core with a flag",
				"core-update 0.64.0 --file=/tmp/x\n"),
			Entry("an update of the Core to a path", "core-update /tmp/evil\n"),
			Entry("an update of the Core to a tag", "core-update v0.64.0\n"),
			Entry("an update of the Core that waits, with a file",
				"core-update-when-idle --file=/tmp/x\n"),
			Entry("an update of the Core that waits, with no version",
				"core-update-when-idle\n"),
			Entry("a resume of the Core with a version", "core-update-resume 0.64.0\n"),
			Entry("a cancel of the Core", "core-update-cancel\n"),
			Entry("a file of the Core", "core-update-file\n"),
			Entry("an undo to a backup", "undo 1793000000-0.60.1\n"),
			Entry("a space", " start\n"),
			Entry("other letters", "START\n"),
			Entry("a zero byte", "start\x00\n"),
			Entry("no verb", "\n"),
		)

		DescribeTable("Should not answer a request that does not end",
			func(ctx SpecContext, request string) {
				answer, err := ask(ctx, request)
				Expect(err).To(MatchError(io.EOF))
				Expect(answer).To(BeEmpty())
				Expect(filepath.Join(launchctl.dir, "calls")).
					ToNot(BeAnExistingFile())
			},
			Entry("no bytes", ""),
			Entry("no end of the line", "start"),
		)

		It("Should not answer a request that is too long", func(ctx SpecContext) {
			answer, err := ask(ctx, strings.Repeat("start", 1000)+"\n")
			Expect(err).To(MatchError("the request is too long"))
			Expect(answer).To(BeEmpty())
			Expect(filepath.Join(launchctl.dir, "calls")).ToNot(BeAnExistingFile())
		})
	})

	It("Should detach a process that goes on without this one", func() {
		core := newCore(host.Binary())
		Expect(host.Detach("service", "move", "--resume")).To(Succeed())
		Expect(core.args()).To(Equal("service move --resume"))
		Expect(core.read("group")).To(Equal("own group\n"))
		Expect(os.Remove(host.Binary())).To(Succeed())
		Expect(host.Detach("service")).
			To(MatchError(HavePrefix("failed to start synnax service: ")))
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

		It("Should start the Core", func(ctx SpecContext) {
			launchctl.calls()
			serve(
				func(conn net.Conn) { Expect(host.Answer(ctx, conn, macos.Actions{})).To(Succeed()) },
			)
			Expect(host.RequestStart()).To(Succeed())
			Expect(launchctl.calls()).To(HaveExactElements(
				HavePrefix("bootstrap system "),
			))
		})

		It("Should return the answer of the job as an error", func(ctx SpecContext) {
			Expect(launch.Hold(host.StateDir(), "ana", host)).To(Succeed())
			serve(
				func(conn net.Conn) { Expect(host.Answer(ctx, conn, macos.Actions{})).To(Succeed()) },
			)
			Expect(host.RequestStart()).
				To(MatchError(ContainSubstring(" stopped the Core on ")))
		})

		It("Should fail when the job gives no answer", func() {
			serve(func(conn net.Conn) {
				Expect(bufio.NewReader(conn).ReadString('\n')).To(Equal("start\n"))
			})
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

	Describe("RequestRestart", func() {
		// answer answers one connection to the socket with the error of a restart.
		answer := func(ctx context.Context, restart error) {
			GinkgoHelper()
			listener := MustSucceed(net.Listen("unix", socket))
			done := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(done)
				conn := MustSucceed(listener.Accept())
				Expect(host.Answer(ctx, conn, macos.Actions{
					Restart: func() error { return restart },
				})).To(Succeed())
				Expect(conn.Close()).To(Succeed())
			}()
			DeferCleanup(func() {
				Eventually(done).Should(BeClosed())
				Expect(listener.Close()).To(Succeed())
			})
		}

		It("Should restart the Core", func(ctx SpecContext) {
			answer(ctx, nil)
			Expect(host.RequestRestart()).To(Succeed())
		})

		It("Should return why the Core did not restart", func(ctx SpecContext) {
			answer(ctx, errors.New("the Core did not start: a problem"))
			Expect(host.RequestRestart()).
				To(MatchError("the Core did not start: a problem"))
		})
	})

	Describe("The requests of the Core", func() {
		// answerOnce answers one connection to the socket.
		answerOnce := func(ctx context.Context) {
			GinkgoHelper()
			listener := MustSucceed(net.Listen("unix", socket))
			done := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(done)
				conn := MustSucceed(listener.Accept())
				Expect(host.Answer(ctx, conn, macos.Actions{})).To(Succeed())
				Expect(conn.Close()).To(Succeed())
			}()
			DeferCleanup(func() {
				Eventually(done).Should(BeClosed())
				Expect(listener.Close()).To(Succeed())
			})
		}

		// resume gives RequestResume, which returns no process, the form of the others.
		resume := func() (uint32, error) {
			if err := host.RequestResume(); err != nil {
				return 0, err
			}
			return 1, nil
		}
		update := func(to string, whenIdle bool) func() (uint32, error) {
			return func() (uint32, error) { return host.RequestUpdate(to, whenIdle) }
		}
		resumeNow := func() (uint32, error) { return host.RequestResumeNow() }

		// A client can ask for a version of 40 characters.
		longest := "0.64.0-" + strings.Repeat("a", 33)

		DescribeTable("Should start the update only for root",
			func(ctx SpecContext, request func() (uint32, error), args string) {
				core := newCore(host.Binary())
				answerOnce(ctx)
				if os.Geteuid() != 0 {
					Expect(request()).Error().
						To(MatchError("only the Core can ask for this"))
					return
				}
				Expect(request()).To(BeNumerically(">", 0))
				Expect(core.args()).To(Equal(args))
			},
			Entry("the update that waits, when nothing records", resume,
				"update resume --when-idle"),
			Entry("the update that waits, now", resumeNow, "update resume"),
			Entry("an update", update("0.64.0", false), "update 0.64.0 --detached"),
			Entry("an update that waits", update("0.64.0-rc.1", true),
				"update 0.64.0-rc.1 --detached --when-idle"),
			Entry("the longest request", update(longest, true),
				"update "+longest+" --detached --when-idle"),
		)

		DescribeTable("Should start nothing for root with a version that is not one",
			func(ctx SpecContext, to string, whenIdle bool) {
				Expect(os.Remove(host.Binary())).To(Succeed())
				answerOnce(ctx)
				Expect(host.RequestUpdate(to, whenIdle)).Error().
					To(MatchError("the request is not known"))
			},
			Entry("a flag", "--file=/tmp/x", false),
			Entry("a flag, later", "--file=/tmp/x", true),
			Entry("a version and a flag", "0.64.0 --file=/tmp/x", false),
			Entry("a path", "/tmp/x", false),
		)

		DescribeTable("Should fail when nothing listens",
			func(request func() (uint32, error)) {
				Expect(request()).Error().To(MatchError(
					ContainSubstring("failed to ask macOS to start the update"),
				))
			},
			Entry("the update that waits, when nothing records", resume),
			Entry("the update that waits, now", resumeNow),
			Entry("an update", update("0.64.0", false)),
		)
	})
})
