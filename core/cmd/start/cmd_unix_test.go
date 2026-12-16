// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build !windows

package start_test

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gbytes"
	"github.com/onsi/gomega/gexec"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Start", func() {
	// holdShutdown opens a request to a route of the Core at addr that reads its body,
	// and leaves the body unsent. The Core waits on the request when it shuts down,
	// until its 10s read timeout from the request ends it, so stop signals sent in that
	// window reach a shutting-down Core.
	holdShutdown := func(addr string) {
		GinkgoHelper()
		conn := MustSucceed(net.Dial("tcp", addr))
		DeferCleanup(conn.Close)
		MustSucceed(io.WriteString(
			conn,
			"POST /api/v1/auth/methods HTTP/1.1\r\nHost: core\r\n"+
				"Content-Type: application/json\r\nContent-Length: 1\r\n"+
				"Expect: 100-continue\r\n\r\n",
		))
		Expect(conn.SetReadDeadline(time.Now().Add(5 * time.Second))).To(Succeed())
		Expect(bufio.NewReader(conn).ReadString('\n')).
			To(Equal("HTTP/1.1 100 Continue\r\n"))
	}

	DescribeTable("Should shut down cleanly on a stop signal",
		func(sig syscall.Signal) {
			session, _, _ := startCore()
			session.Signal(sig)
			Eventually(session, 30*time.Second).Should(gexec.Exit(0))
			Expect(session.Out).To(gbytes.Say("Synnax has shut down"))
		},
		Entry("SIGINT", syscall.SIGINT),
		Entry("SIGTERM", syscall.SIGTERM),
	)

	It("Should write the error that ends it as the first line of stderr", func() {
		GinkgoT().Setenv("SYNNAX_SESSION_IDLE_TIMEOUT", "-1s")
		session, _ := launchCore()
		Eventually(session, 30*time.Second).Should(gexec.Exit())
		Expect(session.ExitCode()).ToNot(BeZero())
		first, _, _ := bytes.Cut(session.Err.Contents(), []byte("\n"))
		Expect(string(first)).To(ContainSubstring("session-idle-timeout"))
	})

	It("Should exit at once when a second signal arrives during shutdown", func() {
		session, _, addr := startCore()
		holdShutdown(addr)
		// Distinct signals, so the kernel cannot merge them into one.
		session.Signal(syscall.SIGTERM)
		session.Signal(syscall.SIGINT)
		Eventually(session, 30*time.Second).Should(gexec.Exit(1))
		Expect(session.Out).To(gbytes.Say("second stop signal"))
	})

	It(
		"Should shut down cleanly on the stop keyword followed by a closed stdin",
		func() {
			session, stdin, _ := startCore("--stop-on-stdin-close")
			MustSucceed(io.WriteString(stdin, "stop\n"))
			Expect(stdin.Close()).To(Succeed())
			Eventually(session, 30*time.Second).Should(gexec.Exit(0))
			Expect(session.Out).To(gbytes.Say("Synnax has shut down"))
		},
	)

	It("Should shut down cleanly on one signal after the stop keyword", func() {
		session, stdin, _ := startCore()
		MustSucceed(io.WriteString(stdin, "stop\n"))
		Eventually(session.Out).Should(gbytes.Say("Synnax is shutting down"))
		session.Signal(syscall.SIGTERM)
		Eventually(session, 30*time.Second).Should(gexec.Exit(0))
		Expect(session.Out).To(gbytes.Say("Synnax has shut down"))
	})

	Describe("Secrets key", func() {
		var path string
		BeforeEach(func() {
			path = filepath.Join(GinkgoT().TempDir(), "secrets.key")
		})

		It("Should create the secrets key file it is given", func() {
			startCore("--secrets-key-file", path)
			Expect(MustSucceed(os.Stat(path)).Mode().Perm()).To(Equal(xfs.UserRW))
		})

		It("Should create the secrets key file in the data directory", func() {
			data := GinkgoT().TempDir()
			startCore("--mem=false", "--data", data)
			Expect(MustSucceed(os.Stat(filepath.Join(data, "secrets.key"))).Mode().
				Perm()).To(Equal(xfs.UserRW))
		})

		It("Should write no secrets key file for a Core in memory", func() {
			data := GinkgoT().TempDir()
			startCore("--data", data)
			Expect(filepath.Join(data, "secrets.key")).ToNot(BeAnExistingFile())
		})

		It("Should use the secrets key before the secrets key file", func() {
			key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
			startCore("--secrets-key", key, "--secrets-key-file", path)
			Expect(path).ToNot(BeAnExistingFile())
		})
	})

	It("Should print a generated password for a Core in memory", func() {
		data := GinkgoT().TempDir()
		session, _, _ := startCore("--password", "", "--data", data)
		Expect(regexp.MustCompile(
			`generated root password for synnax: [A-Z2-7]{26}\n.*in memory`,
		).Match(session.Err.Contents())).To(BeTrue())
		Expect(filepath.Join(data, "root-password")).ToNot(BeAnExistingFile())
	})

	It("Should refuse a secrets folder that does not exist", func() {
		dir := filepath.Join(GinkgoT().TempDir(), "missing")
		session, _ := launchCore("--secrets-dir", dir)
		Eventually(session, 30*time.Second).Should(gexec.Exit())
		Expect(session.ExitCode()).ToNot(BeZero())
		Expect(string(session.Err.Contents())).To(ContainSubstring(
			"secrets folder: stat " + dir + ": no such file or directory",
		))
	})

	It("Should exit at once on two signals after the stop keyword", func() {
		session, stdin, addr := startCore()
		holdShutdown(addr)
		MustSucceed(io.WriteString(stdin, "stop\n"))
		session.Signal(syscall.SIGTERM)
		session.Signal(syscall.SIGINT)
		Eventually(session, 30*time.Second).Should(gexec.Exit(1))
		Expect(session.Out).To(gbytes.Say("second stop signal"))
	})
})
