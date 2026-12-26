// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package installation_test

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	const line = `{"level":"info","ts":1,"msg":"one"}` + "\n"
	var (
		dir      string
		clock    *timetestutil.Clock
		reporter installation.ReporterConfig
		cfg      installation.ServiceConfig
		restarts int
	)
	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		restarts = 0
		clock = timetestutil.NewClock(time.Unix(1766500000, 0))
		reporter = installation.ReporterConfig{Version: "0.63.0", Clock: clock}
		cfg = installation.ServiceConfig{
			ConfigPath: filepath.Join(dir, "config.yaml"),
			Restart: func() error {
				restarts++
				return nil
			},
		}
		Expect(
			os.WriteFile(cfg.ConfigPath, []byte("password: hunter2-secret\n"), 0o600),
		).
			To(Succeed())
	})
	open := func() *installation.Service {
		GinkgoHelper()
		r := MustSucceed(installation.OpenReporter(reporter))
		DeferCleanup(func() { r.Close(nil) })
		cfg.Reporter = r
		return MustSucceed(installation.NewService(cfg))
	}

	Describe("NewService", func() {
		DescribeTable("Should refuse a config with no",
			func(change func(), field string) {
				open()
				change()
				Expect(installation.NewService(cfg)).Error().To(And(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(field)),
				))
			},
			Entry("reporter", func() { cfg.Reporter = nil }, "reporter"),
			Entry("restart", func() { cfg.Restart = nil }, "restart"),
		)
	})

	Describe("Info", func() {
		It("Should return the state of now", func() {
			s := open()
			cfg.Reporter.Running(
				[]installation.Address{{Host: "localhost", Port: 9090}},
			)
			clock.Advance(time.Minute)
			info := MustSucceed(s.Info(true))
			Expect(info.State.Version).To(Equal("0.63.0"))
			Expect(info.State.Phase).To(Equal(installation.PhaseRunning))
			Expect(info.State.Addresses).To(HaveLen(1))
			Expect(info.State.Updated).To(Equal(telem.NewTimeStamp(clock.Now())))
		})

		It("Should return no disk space for a Core with its data in memory", func() {
			info := MustSucceed(open().Info(true))
			Expect(info.FreeSpace).To(BeNil())
			Expect(info.LastBackup).To(BeNil())
		})

		It("Should return the free space of the disk with the data", func() {
			reporter.Data = dir
			info := MustSucceed(open().Info(true))
			Expect(info.FreeSpace).To(HaveValue(BeNumerically(">", 0)))
			Expect(info.LastBackup).To(BeNil())
		})

		It("Should fail when it cannot read the disk", func() {
			reporter.Data = filepath.Join(dir, "none")
			Expect(open().Info(true)).Error().To(MatchError(os.ErrNotExist))
		})
	})

	Describe("Log", func() {
		It("Should return the entries of the log file", func() {
			cfg.LogPath = filepath.Join(dir, "synnax.log")
			Expect(os.WriteFile(cfg.LogPath, []byte(line+line), 0o600)).To(Succeed())
			s := open()
			Expect(s.Log(1000)).To(HaveLen(2))
			Expect(s.Log(len(line))).To(HaveLen(1))
		})

		It("Should return the entries of the buffer when there is no file", func() {
			cfg.LogBuffer = &installation.LogBuffer{}
			MustSucceed(cfg.LogBuffer.Write([]byte(line)))
			second := strings.Replace(line, "one", "two", 1)
			MustSucceed(cfg.LogBuffer.Write([]byte(second)))
			one, two := HaveField("Message", "one"), HaveField("Message", "two")
			s := open()
			Expect(s.Log(1000)).To(HaveExactElements(one, two))
			Expect(s.Log(len(line) + 1)).To(HaveExactElements(two))
		})

		It("Should return no entry when there is no log", func() {
			Expect(open().Log(1000)).To(BeEmpty())
		})
	})

	Describe("SupportFile", func() {
		It("Should hold each part with no secret", func() {
			reporter.Dir = filepath.Join(dir, "state")
			reporter.Data = dir
			cfg.LogPath = filepath.Join(dir, "synnax.log")
			cfg.Describe = func() (string, error) { return "running", nil }
			Expect(os.WriteFile(
				cfg.LogPath, []byte("got hunter2-secret\n"), 0o600,
			)).To(Succeed())
			Expect(os.WriteFile(
				filepath.Join(dir, "crash.log"), []byte("panic\n"), 0o600,
			)).To(Succeed())
			files := MustSucceed(open().SupportFile())
			Expect(files).To(And(
				HaveLen(6),
				HaveKey("summary.json"),
				HaveKey("state/core.json"),
				HaveKeyWithValue("config.yaml", []byte("password: <removed>\n")),
				HaveKeyWithValue("logs/synnax.log", []byte("got <removed>\n")),
				HaveKeyWithValue("logs/crash.log", []byte("panic\n")),
				HaveKeyWithValue("service.txt", []byte("running")),
			))
		})

		It("Should hold whole lines of the buffer, and at most 1 MB", func() {
			cfg.LogBuffer = &installation.LogBuffer{}
			line := []byte(strings.Repeat("a", 999) + "\n")
			for range 5000 {
				Expect(cfg.LogBuffer.Write(line)).To(Equal(len(line)))
			}
			kept := MustSucceed(open().SupportFile())["logs/synnax.log"]
			Expect(len(kept)).To(And(
				BeNumerically("<=", 1<<20),
				BeNumerically(">", 1e6),
			))
			Expect(len(kept) % len(line)).To(BeZero())
		})
	})

	Describe("Restart", func() {
		It("Should ask for a restart", func() {
			Expect(open().Restart()).To(Succeed())
			Expect(restarts).To(Equal(1))
		})

		It("Should return why the Core cannot restart", func() {
			refusal := errors.New("the service does not start again")
			cfg.Restart = func() error { return refusal }
			Expect(open().Restart()).To(MatchError(refusal))
		})
	})
})
