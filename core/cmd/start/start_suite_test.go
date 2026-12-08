// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package start_test

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gbytes"
	"github.com/onsi/gomega/gexec"
	"github.com/synnaxlabs/synnax/cmd"
	"github.com/synnaxlabs/synnax/cmd/exit"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

// coreEnv makes the test binary run as the Core instead of running the specs.
const coreEnv = "SYNNAX_START_TEST_CORE"

// TestMain runs the Core when coreEnv is set, so specs can start a real Core process
// from this binary without building one.
func TestMain(m *testing.M) {
	if os.Getenv(coreEnv) != "" {
		msgpack.RegisterUUID()
		err := cmd.NewCmd(start.Options{WeakPasswordHashes: true}).Execute()
		if err != nil {
			os.Exit(exit.Code(err))
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// launchCore launches a Core with in-memory storage and the given extra flags. It
// returns the Core's session and the writing end of its stdin.
func launchCore(flags ...string) (*gexec.Session, io.WriteCloser) {
	GinkgoHelper()
	dir := GinkgoT().TempDir()
	cmd := exec.Command(
		MustSucceed(os.Executable()),
		append([]string{
			"start", "--mem", "--insecure", "--no-driver",
			"--listen", "127.0.0.1:0", "--data", dir,
		}, flags...)...,
	)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), coreEnv+"=1")
	stdin := MustSucceed(cmd.StdinPipe())
	session := MustSucceed(gexec.Start(cmd, GinkgoWriter, GinkgoWriter))
	DeferCleanup(func() { session.Kill().Wait() })
	return session, stdin
}

var (
	running   = regexp.MustCompile(`Synnax is running and available at (\S+)`)
	colorCode = regexp.MustCompile(`\x1b\[[0-9;]*m`)
)

// startTimeout bounds the start of a Core. A Core on disk waits for a sync on each of
// the few hundred commits of its first start, so on a busy disk a start can take over a
// minute.
const startTimeout = 3 * time.Minute

// startCore launches a Core as launchCore does and returns once the Core is running,
// with the address the Core bound. It fails at once when the Core exits first, and the
// spec output holds the output of the Core. When the Core does not start within
// startTimeout, the failure names the last line that the Core logged and how long ago
// it logged it.
func startCore(flags ...string) (*gexec.Session, io.WriteCloser, string) {
	GinkgoHelper()
	session, stdin := launchCore(flags...)
	var (
		size   int
		lastAt = time.Now()
	)
	Eventually(func(g Gomega) {
		code := session.ExitCode()
		out := session.Out.Contents()
		if len(out) != size {
			size, lastAt = len(out), time.Now()
		}
		started := running.Match(out)
		if !started && code != -1 {
			StopTrying(
				fmt.Sprintf("the Core exited with code %d before it started", code),
			).Now()
		}
		g.Expect(started).To(BeTrue(), func() string {
			return fmt.Sprintf(
				"the Core has not started; its last log line, %s ago: %s",
				time.Since(lastAt).Round(time.Second),
				lastLine(out),
			)
		})
	}).WithTimeout(startTimeout).Should(Succeed())
	Expect(session.Out).To(gbytes.Say(running.String()))
	return session, stdin, running.FindStringSubmatch(string(session.Out.Contents()))[1]
}

// lastLine returns the last line of out that holds text, without its color codes.
func lastLine(out []byte) string {
	text := strings.TrimSpace(colorCode.ReplaceAllString(string(out), ""))
	if text == "" {
		return "(no output)"
	}
	return text[strings.LastIndexByte(text, '\n')+1:]
}

func TestStart(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Start Suite", SuiteConfig())
}
