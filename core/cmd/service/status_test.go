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
	"fmt"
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
			{Host: "localhost", NetworkHost: new("test-cell-2"), Port: 9093},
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
			ContainSubstring("Address: test-cell-2:9093 (not encrypted)\n"),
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

		It("Should warn when its dates are wrong", func() {
			end := time.Now().Add(-day).Format(time.DateOnly)
			Expect(show(-day)).To(ContainSubstring(
				"Warning: The CA certificate ended on " + end + ", so no client can",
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
			BaseCause: installation.BaseCause{Message: "in use by \x1b[2J nginx"},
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
			ContainSubstring("Cause:   in use by  [2J nginx\n"),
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

	Describe("Move", func() {
		var move installation.Move
		BeforeEach(func() {
			move = installation.Move{
				From:   filepath.Join(GinkgoT().TempDir(), "old"),
				To:     "/new",
				Copied: 12 * telem.Gigabyte,
				Total:  48 * telem.Gigabyte,
			}
		})
		show := func(phase installation.MovePhase, moving bool) string {
			move.Phase = phase
			return format(service.StatusInfo{
				Installed: true,
				Move:      &move,
				Moving:    moving,
			})
		}

		It("Should show how much is copied, and the change of the folder", func() {
			Expect(show(installation.MovePhaseCopying, true)).To(ContainSubstring(
				"Move:    Copied 12 GB of 48 GB to /new. `synnax service move --cancel` " +
					"ends it.\n",
			))
			Expect(show(installation.MovePhaseSwitching, true)).To(ContainSubstring(
				"Move:    The Core changes to the data in /new.\n",
			))
		})

		It("Should show no size before the command knows it", func() {
			move.Copied, move.Total = 0, 0
			for _, phase := range []installation.MovePhase{
				installation.MovePhaseWaiting,
				installation.MovePhaseCopying,
			} {
				Expect(show(phase, true)).To(ContainSubstring(
					"Move:    Getting ready to copy the data to /new.\n",
				))
			}
		})

		It("Should show a move whose process ended too early", func() {
			for _, phase := range []installation.MovePhase{
				installation.MovePhaseWaiting,
				installation.MovePhaseCopying,
				installation.MovePhaseSwitching,
			} {
				Expect(show(phase, false)).To(ContainSubstring(
					"Move:    The move of the data to /new did not end.\n",
				))
			}
		})

		It("Should show that the data moved when the Core has the new folder", func() {
			Expect(os.Mkdir(move.From, 0o700)).To(Succeed())
			move.Phase = installation.MovePhaseSwitching
			info := service.StatusInfo{
				Installed: true,
				Move:      &move,
				DataDir:   move.To,
			}
			Expect(format(info)).
				To(ContainSubstring("Move:    The data moved to /new. Delete the old"))
		})

		It("Should show why a move failed", func() {
			move.Error = new("the disk is full")
			Expect(show(installation.MovePhaseFailed, false)).To(ContainSubstring(
				"Move:    The data did not move to /new: the disk is full\n",
			))
		})

		It("Should name the old folder until a person deletes it", func() {
			Expect(show(installation.MovePhaseDone, false)).
				ToNot(ContainSubstring("Move:"))
			Expect(os.Mkdir(move.From, 0o700)).To(Succeed())
			Expect(show(installation.MovePhaseDone, false)).To(ContainSubstring(
				"Move:    The data moved to /new. Delete the old folder " + move.From +
					" when you no longer need it.\n",
			))
		})

		It("Should tell the data of an older Core from a move", func() {
			move.Older, move.Error = true, new("the disk is full")
			Expect(show(installation.MovePhaseFailed, false)).To(ContainSubstring(
				"Move:    The data of an older Core did not get to /new: the disk is " +
					"full\n",
			))
			move.Error = nil
			Expect(show(installation.MovePhaseFailed, false)).To(ContainSubstring(
				"Move:    An administrator canceled the copy of the data of an older " +
					"Core.\n",
			))
			Expect(os.Mkdir(move.From, 0o700)).To(Succeed())
			Expect(show(installation.MovePhaseDone, false)).To(ContainSubstring(
				"Move:    The Core has the data of an older Core, in /new. The data " +
					"that it had before is in " + move.From + ".\n",
			))
		})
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

	Describe("The copies that each user can read", func() {
		var info service.StatusInfo
		write := func(name, content string) string {
			GinkgoHelper()
			path := filepath.Join(GinkgoT().TempDir(), name)
			Expect(os.WriteFile(path, []byte(content), 0o600)).To(Succeed())
			return path
		}
		BeforeEach(func() {
			info = service.StatusInfo{
				Copies: installation.CopyPaths{
					Config: write("config.yaml", "data: /from/copy\n"),
				},
				ConfigPath: "/closed/config.yaml",
			}
		})

		It(
			"Should show the settings to a user who cannot read the config file",
			func() {
				info.ConfigError = fs.ErrPermission
				Expect(format(info)).To(And(
					ContainSubstring("Config file:  /closed/config.yaml\n"),
					ContainSubstring("Data dir:     /from/copy\n"),
					Not(ContainSubstring("Only an administrator")),
				))
			},
		)

		It("Should show the settings of the config file to a user who can", func() {
			info.DataDir = "/from/file"
			Expect(format(info)).To(And(
				ContainSubstring("Data dir:     /from/file\n"),
				Not(ContainSubstring("/from/copy")),
			))
		})

		It("Should not hide an error of the config file", func() {
			info.ConfigError = errors.New("line 3 is wrong")
			Expect(format(info)).To(And(
				ContainSubstring("(Error reading config: line 3 is wrong)\n"),
				Not(ContainSubstring("/from/copy")),
			))
		})

		DescribeTable("Should say who can read the config file without a copy",
			func(copies installation.CopyPaths) {
				info.Copies, info.ConfigError = copies, fs.ErrPermission
				Expect(format(info)).To(ContainSubstring(
					"(Only an administrator can read it)\n",
				))
			},
			Entry("when the Core makes none", installation.CopyPaths{}),
			Entry("when it is not there", installation.CopyPaths{Config: "/no/copy"}),
		)

		It("Should show the last errors from the copy of the log", func() {
			line := `{"level":"error","ts":2,"msg":"%s"}` + "\n"
			info.Installed, info.State = true, "Stopped"
			info.LogFile = write("synnax.log", fmt.Sprintf(line, "from the file"))
			info.Copies.Log = write("copy.log", fmt.Sprintf(line, "from the copy"))
			Expect(format(info)).To(And(
				ContainSubstring("from the copy"),
				Not(ContainSubstring("from the file")),
			))
		})
	})
})
