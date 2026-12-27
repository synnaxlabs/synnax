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
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gexec"
	starttestutil "github.com/synnaxlabs/synnax/cmd/start/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Proof 1: the process of a Core rebuilt from its records", func() {
	names := func(dir string) (out []string) {
		GinkgoHelper()
		for _, e := range MustSucceed(os.ReadDir(dir)) {
			out = append(out, e.Name())
		}
		return out
	}

	// launch starts a Core on dir that listens only on the loopback interface.
	launch := func(dir string) (*gexec.Session, io.WriteCloser) {
		GinkgoHelper()
		config := filepath.Join(GinkgoT().TempDir(), "config.yaml")
		Expect(os.WriteFile(
			config,
			[]byte("listen:\n  - address: \"127.0.0.1:0\"\n    loopback: true\n"),
			0o600,
		)).To(Succeed())
		cmd := exec.Command(
			MustSucceed(os.Executable()), "start", "--insecure", "--no-driver",
			"--password", "test-password", "--data", dir, "--config", config,
		)
		cmd.Dir = GinkgoT().TempDir()
		cmd.Env = append(os.Environ(), coreEnv+"=1")
		stdin := MustSucceed(cmd.StdinPipe())
		session := MustSucceed(gexec.Start(cmd, GinkgoWriter, GinkgoWriter))
		DeferCleanup(func() { session.Kill().Wait() })
		return session, stdin
	}
	// serving waits until the Core serves, checks that no other interface answers, and
	// returns its address.
	serving := func(session *gexec.Session) string {
		GinkgoHelper()
		var found [][]byte
		Eventually(func() [][]byte {
			out := slices.Concat(session.Out.Contents(), session.Err.Contents())
			found = running.FindSubmatch(colorCode.ReplaceAll(out, nil))
			return found
		}).WithTimeout(startTimeout).ShouldNot(BeEmpty())
		address := string(found[1])
		_, port := MustSucceed2(net.SplitHostPort(address))
		for _, a := range MustSucceed(net.InterfaceAddrs()) {
			ip, ok := a.(*net.IPNet)
			if !ok || ip.IP.IsLoopback() || ip.IP.To4() == nil {
				continue
			}
			conn, err := net.DialTimeout(
				"tcp", net.JoinHostPort(ip.IP.String(), port), time.Second,
			)
			if err == nil {
				_ = conn.Close()
			}
			Expect(err).To(HaveOccurred(), "the Core answers on another interface")
		}
		return address
	}

	It("refuses another secrets key, and starts with the old file", func() {
		source := GinkgoT().TempDir()
		session, stdin := launch(source)
		serving(session)
		MustSucceed(io.WriteString(stdin, "stop\n"))
		Eventually(session).WithTimeout(time.Minute).Should(gexec.Exit(0))
		GinkgoWriter.Println("RESULT files of the source:", names(source))

		rebuilt := GinkgoT().TempDir()
		Expect(os.CopyFS(
			filepath.Join(rebuilt, "kv"), os.DirFS(filepath.Join(source, "kv")),
		)).To(Succeed())
		refused, _ := launch(rebuilt)
		Eventually(refused).WithTimeout(startTimeout).Should(gexec.Exit())
		GinkgoWriter.Printf(
			"RESULT start with no secrets.key: exit code %d, files after %v\n",
			refused.ExitCode(), names(rebuilt),
		)
		Expect(refused.ExitCode()).ToNot(BeZero())
		Expect(string(refused.Out.Contents()) + string(refused.Err.Contents())).
			To(ContainSubstring("secrets key does not match"))

		Expect(os.WriteFile(
			filepath.Join(rebuilt, "secrets.key"),
			MustSucceed(os.ReadFile(filepath.Join(source, "secrets.key"))), 0o600,
		)).To(Succeed())
		again, _ := launch(rebuilt)
		address := serving(again)
		starttestutil.LogIn(address, "test-password")
		GinkgoWriter.Println(
			"RESULT start with the old secrets.key: running, and the old password logs in",
		)
	})
})
