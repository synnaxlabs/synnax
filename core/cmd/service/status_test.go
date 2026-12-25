// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows || darwin

package service_test

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
	"github.com/synnaxlabs/synnax/cmd/service"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("FormatStatus", func() {
	format := func(info service.StatusInfo) string {
		cmd := &cobra.Command{}
		out := new(bytes.Buffer)
		cmd.SetOut(out)
		service.FormatStatus(cmd, info)
		return out.String()
	}
	updated := telem.NewTimeStamp(time.Date(2026, 12, 23, 9, 30, 0, 0, time.Local))
	state := func(phase installation.Phase) *installation.State {
		return &installation.State{
			Version: "0.64.0",
			Phase:   phase,
			Step:    installation.StepData,
			Process: 42,
			Updated: updated,
		}
	}
	portInUse := &installation.Cause{Variant: installation.PortInUseCause{
		BaseCause: installation.BaseCause{Message: "port 9090 is in use by nginx"},
		Port:      9090,
	}}

	It("Should show the version", func() {
		Expect(format(service.StatusInfo{})).
			To(ContainSubstring("Version: " + version.Get() + "\n"))
	})

	It("Should show nothing of the Core when the service is not installed", func() {
		out := format(service.StatusInfo{Core: state(installation.PhaseStopped)})
		Expect(out).To(ContainSubstring("Status:  Not installed\n"))
		Expect(out).ToNot(ContainSubstring("Stopped"))
	})

	It("Should show the addresses and what records of a Core that serves", func() {
		core := state(installation.PhaseRunning)
		core.Addresses = []installation.Address{
			{Host: "127.0.0.1", Port: 9090},
			{Host: "core.local", Port: 9091, Secure: true},
			{Host: "fe80::1", Port: 9092, Secure: true},
		}
		core.Activities = []installation.Activity{
			{Variant: installation.TaskActivity{
				BaseActivity: installation.BaseActivity{Name: "Fuel pressure"},
			}},
			{Variant: installation.WriterActivity{
				BaseActivity: installation.BaseActivity{Name: "Notebook"},
			}},
		}
		Expect(format(service.StatusInfo{
			Installed: true,
			State:     "Running",
			ProcessID: 42,
			Core:      core,
		})).To(And(
			ContainSubstring("Status:  Running (PID: 42)\n"),
			ContainSubstring("Address: 127.0.0.1:9090 (not encrypted)\n"),
			ContainSubstring("Address: core.local:9091 (encrypted)\n"),
			ContainSubstring("Address: [fe80::1]:9092 (encrypted)\n"),
			ContainSubstring(
				"Recording:\n  Task    Fuel pressure\n  Client  Notebook\n",
			),
		))
	})

	Describe("The certificate authority", func() {
		show := func(left time.Duration) string {
			core := state(installation.PhaseRunning)
			core.Ca = &installation.Authority{
				Fingerprint: "ba7816bf8f01cfea414140de5dae2223" +
					"b00361a396177a9cb410ff61f20015ad",
				Expires: telem.NewTimeStamp(time.Now().Add(left)),
			}
			return format(
				service.StatusInfo{Installed: true, ProcessID: 42, Core: core},
			)
		}
		const day = 24 * time.Hour

		It("Should show its code", func() {
			Expect(show(100 * day)).To(And(
				ContainSubstring("Certificate code: XJ4B-NP4P-AHH6-UQKB\n"),
				Not(ContainSubstring("Warning")),
			))
		})

		It("Should warn before it ends, and say what to do", func() {
			end := time.Now().Add(30 * day).Format(time.DateOnly)
			Expect(show(30 * day)).To(ContainSubstring(
				"Warning: The CA certificate ends on " + end + ". After that, no " +
					"client can connect with TLS. To make a new one, stop the Core, " +
					"delete ca.crt and ca.key in the certificate folder, and start " +
					"the Core.",
			))
		})

		It("Should warn after it ended", func() {
			end := time.Now().Add(-day).Format(time.DateOnly)
			Expect(show(-day)).To(ContainSubstring(
				"The CA certificate ended on " + end + ", so no client can connect",
			))
		})

		It("Should say when the fingerprint is not valid", func() {
			core := state(installation.PhaseRunning)
			core.Ca = &installation.Authority{Expires: telem.TimeStampMax}
			Expect(format(
				service.StatusInfo{Installed: true, ProcessID: 42, Core: core},
			)).To(ContainSubstring("Certificate code: Not available: "))
		})
	})

	It("Should say that a full disk saves nothing, and what to do", func() {
		core := state(installation.PhaseRunning)
		core.Data = "/var/lib/synnax"
		core.DiskFull = true
		core.Activities = []installation.Activity{{
			Variant: installation.WriterActivity{
				BaseActivity: installation.BaseActivity{Name: "Notebook"},
			},
		}}
		Expect(format(service.StatusInfo{
			Installed: true,
			State:     "Running",
			ProcessID: 42,
			Core:      core,
		})).To(And(
			ContainSubstring(
				"Disk:    Full. Data is not being saved. Free space on the "+
					"disk that holds /var/lib/synnax.\n",
			),
			ContainSubstring("Not saved:\n  Client  Notebook\n"),
			Not(ContainSubstring("Recording")),
		))
	})

	It("Should print no control character of a client or a program", func() {
		core := state(installation.PhaseRunning)
		core.Cause = &installation.Cause{Variant: installation.PortInUseCause{
			BaseCause: installation.BaseCause{Message: "in use by \x1b[2Jnginx"},
		}}
		core.Activities = []installation.Activity{{
			Variant: installation.WriterActivity{
				BaseActivity: installation.BaseActivity{Name: "Note\x1b]0;x\abook\r\n"},
			},
		}}
		Expect(format(service.StatusInfo{
			Installed: true,
			ProcessID: 42,
			Core:      core,
		})).To(And(
			ContainSubstring("Cause:   in use by  [2Jnginx\n"),
			ContainSubstring("  Client  Note ]0;x book  \n"),
		))
	})

	It("Should say that it cannot read the state, and show the rest", func() {
		Expect(format(service.StatusInfo{
			Installed:  true,
			State:      "Running",
			ProcessID:  42,
			CoreError:  errors.New("failed to read core.json: phase: invalid phase"),
			ConfigPath: "config.yaml",
		})).To(And(
			ContainSubstring("Status:  Running (PID: 42)\n"),
			ContainSubstring("Details: Not available: failed to read core.json: "),
			ContainSubstring("Config file:  config.yaml\n"),
		))
	})

	It("Should say when nothing records", func() {
		Expect(format(service.StatusInfo{
			Installed: true,
			State:     "Running",
			ProcessID: 42,
			Core:      state(installation.PhaseRunning),
		})).To(ContainSubstring("Recording: Nothing\n"))
	})

	It("Should show the step of a start and why the last one failed", func() {
		core := state(installation.PhaseStarting)
		core.Cause = portInUse
		Expect(format(service.StatusInfo{
			Installed: true,
			State:     "Starting",
			ProcessID: 42,
			Core:      core,
		})).To(And(
			ContainSubstring("Step:    Opening the data."),
			ContainSubstring("Cause:   port 9090 is in use by nginx\n"),
			Not(ContainSubstring("Recording")),
		))
	})

	DescribeTable("Stopped Cores", func(phase installation.Phase, want string) {
		core := state(phase)
		core.Cause = portInUse
		core.Addresses = []installation.Address{{Host: "127.0.0.1", Port: 9090}}
		Expect(format(service.StatusInfo{
			Installed: true,
			State:     "Stopped",
			Exit:      "Core error code 1",
			Core:      core,
		})).To(And(
			ContainSubstring("Status:  Stopped\n"),
			ContainSubstring("Exit:    Core error code 1\n"),
			ContainSubstring("Stopped: "+want+"2026-12-23 09:30:00\n"),
			ContainSubstring("Cause:   port 9090 is in use by nginx\n"),
			Not(ContainSubstring("Address")),
			Not(ContainSubstring("Recording")),
		))
	},
		Entry("after a failure", installation.PhaseFailed, ""),
		Entry("after a stop", installation.PhaseStopped, ""),
		Entry("after a crash", installation.PhaseRunning, "By itself, after "),
		Entry("after a crash of a start", installation.PhaseStarting,
			"By itself, after "),
	)

	It("Should name the administrator behind a hold", func() {
		Expect(format(service.StatusInfo{
			Installed: true,
			State:     "Stopped",
			Hold:      &installation.Hold{User: "Operator", Created: updated},
		})).To(ContainSubstring(
			"Hold:    Operator stopped the Core on 2026-12-23 09:30:00. Only an " +
				"administrator can start it.\n",
		))
	})

	Describe("Update", func() {
		update := func(phase installation.UpdatePhase) string {
			return format(
				service.StatusInfo{Installed: true, Update: &installation.Update{
					From:  "0.63.0",
					To:    new("0.64.0"),
					Phase: phase,
				}},
			)
		}

		It("Should show an update that waits, and how to end the wait", func() {
			Expect(update(installation.UpdatePhaseWaiting)).To(ContainSubstring(
				"Update:  Core 0.64.0 waits until nothing records. `synnax update " +
					"cancel` ends the wait.\n",
			))
		})

		It("Should not show an update that ended", func() {
			Expect(update(installation.UpdatePhaseDone)).
				ToNot(ContainSubstring("Update:"))
			Expect(update(installation.UpdatePhaseFailed)).
				ToNot(ContainSubstring("Update:"))
		})
	})

	Describe("Configuration", func() {
		It("Should show the settings", func() {
			Expect(format(service.StatusInfo{
				ConfigPath: "config.yaml",
				DataDir:    "data",
				LogFile:    "synnax.log",
				CertsDir:   "certs",
				Listen:     "localhost:9090",
				Insecure:   true,
			})).To(And(
				ContainSubstring("Config file:  config.yaml\n"),
				ContainSubstring("Data dir:     data\n"),
				ContainSubstring("Log file:     synnax.log\n"),
				ContainSubstring("Certs dir:    certs\n"),
				ContainSubstring("Listen:       localhost:9090\n"),
				ContainSubstring("Insecure:     true\n"),
			))
		})

		DescribeTable("Files with no settings", func(err error, want string) {
			Expect(format(service.StatusInfo{ConfigError: err})).
				To(ContainSubstring(want))
		},
			Entry("closed to the user", &fs.PathError{Err: fs.ErrPermission},
				"(Only an administrator can read it)"),
			Entry("missing", &fs.PathError{Err: fs.ErrNotExist},
				"(No config file found)"),
			Entry("not valid", errors.New("line 3"),
				"(Error reading config: line 3)"),
			Entry("empty", nil, "(No settings found)"),
		)
	})

	It("Should show the last errors of a Core that does not run", func() {
		log := filepath.Join(GinkgoT().TempDir(), "synnax.log")
		Expect(os.WriteFile(
			log,
			[]byte(`{"level":"info","ts":1,"msg":"fine"}`+"\n"+
				`{"level":"error","ts":2,"msg":"broken","error":"no\ndisk"}`+"\n"),
			0o600,
		)).To(Succeed())
		info := service.StatusInfo{Installed: true, State: "Stopped", LogFile: log}
		Expect(format(info)).To(And(
			ContainSubstring("Recent warnings/errors:"),
			ContainSubstring("broken: no disk"),
			Not(ContainSubstring("fine")),
		))
		info.ProcessID = 42
		Expect(format(info)).ToNot(ContainSubstring("Recent warnings/errors:"))
	})
})
