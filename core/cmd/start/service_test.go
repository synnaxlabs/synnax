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
	"encoding/json/v2"
	"net/http"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gbytes"
	"github.com/onsi/gomega/gexec"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/exit"
	"github.com/synnaxlabs/synnax/cmd/start"
	"github.com/synnaxlabs/synnax/cmd/start/testutil"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/encoding/zip"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Service", func() {
	const none = `{"installation":null}`
	// serve starts a Core as the service that value describes, and logs in to it.
	serve := func(value string, flags ...string) (*gexec.Session, testutil.Client) {
		GinkgoHelper()
		GinkgoT().Setenv(serviceEnv, value)
		session, _, address := startCore(flags...)
		return session, testutil.LogIn(address, "synnax-test-password")
	}

	It("Should show the state, the log, and the support file", func() {
		_, client := serve("ok")
		var res struct {
			Installation installation.Info `json:"installation"`
		}
		Expect(json.Unmarshal(client.Post("installation/retrieve", struct{}{}), &res)).
			To(Succeed())
		Expect(res.Installation.State.Phase).To(Equal(installation.PhaseRunning))
		Expect(res.Installation.State.Addresses).To(HaveLen(1))
		// The Core writes to the terminal before the log that it keeps.
		Eventually(func(g Gomega) {
			var log struct {
				Entries []installation.LogEntry `json:"entries"`
			}
			body := client.Post("installation/log/retrieve", struct{}{})
			g.Expect(json.Unmarshal(body, &log)).To(Succeed())
			g.Expect(log.Entries).To(ContainElement(HaveField(
				"Message", ContainSubstring("Synnax is running and available"),
			)))
		}).Should(Succeed())
		var files zip.Files
		Expect(zip.Codec.Decode(
			client.Post("installation/support-file", struct{}{}), &files,
		)).To(Succeed())
		Expect(files).To(And(
			HaveKeyWithValue("service.txt", []byte("a service of the specs")),
			HaveKeyWithValue("logs/synnax.log", ContainSubstring("Synnax is running")),
		))
	})

	It("Should return the log of the log file when there is one", func() {
		path := filepath.Join(GinkgoT().TempDir(), "synnax.log")
		_, client := serve("ok", "--log-file-path", path)
		Eventually(func() []byte {
			return client.Post("installation/log/retrieve", struct{}{})
		}).Should(ContainSubstring("Synnax is running and available"))
	})

	It("Should end with the code that makes the system start it again", func() {
		session, client := serve("ok")
		client.Post("installation/restart", struct{}{})
		Eventually(session).WithTimeout(startTimeout).
			Should(gexec.Exit(exit.Failure))
		Expect(session.Out).To(gbytes.Say("Synnax has shut down"))
		Expect(session.Err).To(gbytes.Say(start.ErrRestart.Error()))
	})

	It("Should refuse a restart that the system does not finish", func() {
		session, client := serve("systemd has Restart=no")
		status, answer := client.Try("installation/restart", struct{}{})
		Expect(status).ToNot(Equal(http.StatusOK))
		Expect(string(answer)).To(ContainSubstring("systemd has Restart=no"))
		Consistently(session).ShouldNot(gexec.Exit())
	})

	It("Should serve when the system does not say if it is a service", func() {
		session, client := serve("lost")
		Expect(string(client.Post("installation/retrieve", struct{}{}))).To(Equal(none))
		Expect(string(session.Out.Contents())).To(ContainSubstring(
			"failed to look for the service of the Core",
		))
	})

	It("Should show no service for a Core that is none", func() {
		_, _, address := startCore()
		client := testutil.LogIn(address, "synnax-test-password")
		Expect(string(client.Post("installation/retrieve", struct{}{}))).To(Equal(none))
	})
})

var _ = Describe("DataDir", func() {
	BeforeEach(func() {
		viper.Reset()
		DeferCleanup(viper.Reset)
	})

	It("Should return the absolute path of the folder", func() {
		viper.Set(start.FlagData, "synnax-data")
		Expect(start.DataDir()).To(Equal(MustSucceed(filepath.Abs("synnax-data"))))
	})

	It("Should return no path when the config names no folder", func() {
		Expect(start.DataDir()).To(BeEmpty())
	})

	It("Should return no path for a Core that keeps the data in memory", func() {
		viper.Set(start.FlagData, "synnax-data")
		viper.Set(start.FlagMem, true)
		Expect(start.DataDir()).To(BeEmpty())
	})
})

var _ = Describe("Restarts", func() {
	It("Should keep one request, and never wait", func() {
		restarts := start.NewRestarts()
		restarts.Request()
		restarts.Request()
		Expect(restarts).To(Receive())
		Expect(restarts).ToNot(Receive())
	})
})
