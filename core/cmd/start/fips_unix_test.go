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
	"crypto/fips140"
	"crypto/tls"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gexec"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/start"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("FIPS mode", func() {
	const (
		onMsg  = "the Core runs in FIPS mode"
		offMsg = "the cryptographic module of the Core is not in FIPS mode"
	)
	// startFIPS starts a Core as startCore does, and expects it to be in FIPS mode.
	startFIPS := func(flags ...string) (*gexec.Session, string) {
		GinkgoHelper()
		session, _, addr := startCore(flags...)
		out := string(session.Out.Contents())
		Expect(strings.Count(out, onMsg)).To(Equal(1))
		Expect(out).ToNot(ContainSubstring(offMsg))
		return session, addr
	}

	It("Should start with the flag and stop on a signal", func() {
		session, _ := startFIPS("--fips")
		session.Terminate()
		Eventually(session, 30*time.Second).Should(gexec.Exit(0))
		Expect(string(session.Out.Contents())).
			To(ContainSubstring("Synnax has shut down"))
	})

	It("Should keep the process ID of the first start", func() {
		session, addr := startFIPS("--fips")
		Expect(MustSucceed(net.Dial("tcp", addr)).Close()).To(Succeed())
		session.Kill()
		Eventually(session).Should(gexec.Exit())
		// A Core in a child process would still answer.
		Eventually(func() error {
			conn, err := net.Dial("tcp", addr)
			if err != nil {
				return err
			}
			return conn.Close()
		}).Should(MatchError(ContainSubstring("connection refused")))
	})

	It("Should start with the environment variable", func() {
		GinkgoT().Setenv("SYNNAX_FIPS", "true")
		startFIPS()
	})

	It("Should start with the config file", func() {
		config := filepath.Join(GinkgoT().TempDir(), "config.yaml")
		Expect(os.WriteFile(config, []byte("fips: true\n"), 0o600)).To(Succeed())
		startFIPS("--config", config)
	})

	It("Should start when GODEBUG turns off the FIPS mode of Go", func() {
		GinkgoT().Setenv("GODEBUG", "fips140=off,panicnil=0")
		startFIPS("--fips")
	})

	It("Should refuse a TLS client that offers only X25519", func() {
		session, addr := startFIPS(
			"--fips",
			"--insecure=false",
			"--auto-cert",
			"--certs-dir",
			GinkgoT().TempDir(),
		)
		dial := func(group tls.CurveID) error {
			conn, err := tls.Dial("tcp", addr, &tls.Config{
				InsecureSkipVerify: true,
				CurvePreferences:   []tls.CurveID{group},
			})
			if err != nil {
				return err
			}
			return conn.Close()
		}
		Expect(dial(tls.CurveP256)).To(Succeed())
		Expect(dial(tls.X25519)).
			To(MatchError(ContainSubstring("handshake failure")))
		Eventually(func() string { return string(session.Out.Contents()) }).
			Should(ContainSubstring("FIPS mode refuses this TLS client"))
	})

	It("Should fail when the second start is not in FIPS mode", func() {
		if fips140.Enabled() {
			Skip("these specs run in FIPS mode")
		}
		viper.Reset()
		DeferCleanup(viper.Reset)
		viper.Set(start.FlagFIPS, true)
		GinkgoT().Setenv("GODEBUG", "fips140=on")
		Expect(start.EnterFIPSMode()).
			To(MatchError(ContainSubstring("the FIPS mode of Go stays off")))
	})
})
