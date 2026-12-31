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
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gbytes"
	"github.com/synnaxlabs/synnax/cmd/service/internal/launch"
	"github.com/synnaxlabs/synnax/cmd/service/internal/macos"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/manager"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	coreLabel  = "com.synnaxlabs.core"
	coreTarget = "system/" + coreLabel
)

var _ = Describe("Host", func() {
	var (
		root      string
		jobs      string
		plist     string
		control   string
		core      string
		link      string
		launchctl launchctl
		host      macos.Host
		tool      manager.Tool
	)
	BeforeEach(func() {
		root = GinkgoT().TempDir()
		jobs = filepath.Join(root, "Library", "LaunchDaemons")
		Expect(os.MkdirAll(jobs, 0o755)).To(Succeed())
		plist = filepath.Join(jobs, coreLabel+".plist")
		control = filepath.Join(jobs, coreLabel+".control.plist")
		core = filepath.Join(GinkgoT().TempDir(), "synnax-core")
		Expect(os.WriteFile(core, []byte("core 1"), 0o700)).To(Succeed())
		link = filepath.Join(root, "usr", "local", "bin", "synnax")
		launchctl = newLaunchctl()
		host = macos.Host{
			Root:        root,
			Launchctl:   launchctl.path(),
			Security:    newSecurity().path(),
			StopTimeout: 5 * time.Second,
		}
		tool = newTool(root, host)
	})
	read := func(path string) string {
		GinkgoHelper()
		return string(MustSucceed(os.ReadFile(filepath.Clean(path))))
	}

	It("Should default to this computer", func() {
		system := macos.System()
		const dir = "/Library/Application Support/synnax-core"
		Expect(system.Dir()).To(Equal(dir))
		Expect(system.Binary()).To(Equal(dir + "/synnax"))
		Expect(system.ConfigPath()).To(Equal(dir + "/config.yaml"))
		Expect(system.StateDir()).To(Equal(dir + "/state"))
		Expect(system.StateDir()).To(Equal(installation.StateDir()))
	})

	Describe("Install", func() {
		It("Should copy the Core, link it, and write its job", func() {
			Expect(host.Installed()).To(BeFalse())
			Expect(host.Install(io.Discard, core)).To(Succeed())
			Expect(host.Installed()).To(BeTrue())
			Expect(read(host.Binary())).To(Equal("core 1"))
			Expect(MustSucceed(os.Stat(host.Binary())).Mode().Perm()).
				To(BeEquivalentTo(0o755))
			Expect(MustSucceed(os.Stat(host.Dir())).Mode().Perm()).
				To(BeEquivalentTo(0o755))
			Expect(os.Readlink(link)).To(Equal(host.Binary()))
			Expect(MustSucceed(os.Stat(plist)).Mode().Perm()).
				To(BeEquivalentTo(0o644))
			Expect(filepath.Glob(filepath.Join(root, "*", "*", "*.tmp"))).To(BeEmpty())
		})

		It("Should write a job that launchd can read", func() {
			Expect(host.Install(io.Discard, core)).To(Succeed())
			value := func(key string) string {
				GinkgoHelper()
				out := MustSucceed(exec.Command(
					"/usr/bin/plutil", "-extract", key, "raw", "-o", "-", plist,
				).CombinedOutput())
				return string(out[:len(out)-1])
			}
			Expect(value("Label")).To(Equal(coreLabel))
			Expect(value("ProgramArguments.0")).To(Equal(host.Binary()))
			Expect(value("ProgramArguments.1")).To(Equal("service"))
			Expect(value("ProgramArguments.2")).To(Equal("run"))
			Expect(value("RunAtLoad")).To(Equal("true"))
			Expect(value("KeepAlive.SuccessfulExit")).To(Equal("false"))
			Expect(value("ExitTimeOut")).To(Equal("120"))
			Expect(value("ProcessType")).To(Equal("Interactive"))
			Expect(value("WorkingDirectory")).To(Equal(host.Dir()))
			Expect(value("EnvironmentVariables.HOME")).To(Equal(host.Dir()))
			Expect(value("SoftResourceLimits.NumberOfFiles")).To(Equal("65536"))
			Expect(value("Umask")).To(Equal("63"))
		})

		It("Should replace the Core that the user downloaded with the link", func() {
			Expect(os.MkdirAll(filepath.Dir(link), 0o755)).To(Succeed())
			Expect(os.Rename(core, link)).To(Succeed())
			Expect(host.Install(io.Discard, link)).To(Succeed())
			Expect(os.Readlink(link)).To(Equal(host.Binary()))
			Expect(read(link)).To(Equal("core 1"))
		})

		It("Should replace a link to a Core that is gone", func() {
			Expect(os.MkdirAll(filepath.Dir(link), 0o755)).To(Succeed())
			Expect(os.Symlink(filepath.Join(root, "gone"), link)).To(Succeed())
			Expect(host.Install(io.Discard, core)).To(Succeed())
			Expect(os.Readlink(link)).To(Equal(host.Binary()))
		})

		It(
			"Should keep another program, and say where the Core is",
			func(ctx SpecContext) {
				Expect(os.MkdirAll(filepath.Dir(link), 0o755)).To(Succeed())
				Expect(os.WriteFile(link, []byte("other"), 0o755)).To(Succeed())
				out := gbytes.NewBuffer()
				Expect(host.Install(out, core)).To(Succeed())
				Expect(string(out.Contents())).To(Equal(
					"Warning: " + link + " is another program, so it stays as it is. It " +
						"is not the Core that the service runs. For a command of that " +
						"Core, use the full path \"" + host.Binary() + "\".\n",
				))
				Expect(read(link)).To(Equal("other"))
				Expect(host.Installed()).To(BeTrue())
				By("Starting nothing through the other program")
				for _, job := range []string{plist, control} {
					Expect(read(job)).To(ContainSubstring(host.Binary()))
					Expect(read(job)).ToNot(ContainSubstring(link))
				}
				By("Keeping it when the service goes")
				Expect(host.Uninstall(ctx, GinkgoWriter, tool)).To(Succeed())
				Expect(read(link)).To(Equal("other"))
			},
		)

		It("Should update the Core of a service that exists", func() {
			Expect(host.Install(io.Discard, core)).To(Succeed())
			Expect(os.WriteFile(core, []byte("core 2"), 0o700)).To(Succeed())
			Expect(host.Install(io.Discard, core)).To(Succeed())
			Expect(read(host.Binary())).To(Equal("core 2"))
		})

		It("Should keep the Core when the installed Core installs itself", func() {
			Expect(host.Install(io.Discard, core)).To(Succeed())
			Expect(host.Install(io.Discard, host.Binary())).To(Succeed())
			Expect(read(host.Binary())).To(Equal("core 1"))
			Expect(os.Readlink(link)).To(Equal(host.Binary()))
		})

		It("Should fail when the Core does not exist", func() {
			Expect(
				host.Install(io.Discard, core+"-gone"),
			).To(MatchError(os.ErrNotExist))
		})
	})

	Describe("Update", func() {
		It("Should repair a job file that changed, and no other", func() {
			Expect(host.Install(io.Discard, core)).To(Succeed())
			want := read(plist)
			before := MustSucceed(os.Stat(plist))
			Expect(host.Configure()).To(Succeed())
			Expect(os.SameFile(before, MustSucceed(os.Stat(plist)))).To(BeTrue())
			Expect(os.WriteFile(plist, []byte("old"), 0o644)).To(Succeed())
			Expect(host.Configure()).To(Succeed())
			Expect(read(plist)).To(Equal(want))
		})
	})

	Describe("Start and Stop", func() {
		It(
			"Should not start or uninstall a service that is not installed",
			func(ctx SpecContext) {
				const message = "the Core service is not installed. Run " +
					"`sudo synnax service install`"
				Expect(host.Start()).To(MatchError(message))
				Expect(host.Uninstall(ctx, GinkgoWriter, tool)).To(MatchError(message))
			},
		)

		It("Should load the job, and start a job that launchd has", func() {
			Expect(host.Install(io.Discard, core)).To(Succeed())
			launchctl.calls()
			Expect(host.Start()).To(Succeed())
			Expect(launchctl.calls()).To(ConsistOf("bootstrap system " + plist))
			Expect(host.Start()).To(Succeed())
			Expect(launchctl.calls()).To(ConsistOf("kickstart " + coreTarget))
		})

		It("Should start with another start at the same time", func() {
			Expect(host.Install(io.Discard, core)).To(Succeed())
			launchctl.set("raced")
			launchctl.calls()
			Expect(host.Start()).To(Succeed())
			Expect(launchctl.calls()).To(ConsistOf("bootstrap system " + plist))
		})

		It("Should unload the job, and do nothing when it is not loaded", func() {
			Expect(host.Install(io.Discard, core)).To(Succeed())
			Expect(host.Start()).To(Succeed())
			launchctl.calls()
			Expect(host.Stop()).To(Succeed())
			Expect(launchctl.calls()).To(ConsistOf("bootout " + coreTarget))
			Expect(host.Stop()).To(Succeed())
			Expect(filepath.Join(launchctl.dir, "calls")).ToNot(BeAnExistingFile())
		})

		It("Should wait for a Core that saves its data", func() {
			Expect(host.Install(io.Discard, core)).To(Succeed())
			Expect(host.Start()).To(Succeed())
			launchctl.set("slow")
			Expect(host.Stop()).To(Succeed())
		})

		It("Should fail when the Core does not stop", func() {
			host = macos.Host{
				Root:        root,
				Launchctl:   launchctl.path(),
				Security:    newSecurity().path(),
				StopTimeout: time.Millisecond,
			}
			Expect(host.Install(io.Discard, core)).To(Succeed())
			Expect(host.Start()).To(Succeed())
			launchctl.set("stuck")
			Expect(host.Stop()).To(MatchError("the Core did not stop within 1ms"))
		})

		It("Should wait for the process that wrote the state", func() {
			host = macos.Host{
				Root:        root,
				Launchctl:   launchctl.path(),
				Security:    newSecurity().path(),
				StopTimeout: 5 * time.Millisecond,
			}
			reporter := MustSucceed(installation.OpenReporter(
				installation.ReporterConfig{Dir: host.StateDir(), Version: "0.64.0"},
			))
			defer reporter.Close(nil)
			Expect(host.Stop()).To(MatchError("the Core did not stop within 5ms"))
		})

		It("Should stop a Core whose state this version cannot read", func() {
			Expect(host.Install(io.Discard, core)).To(Succeed())
			Expect(host.Start()).To(Succeed())
			Expect(os.Mkdir(host.StateDir(), 0o755)).To(Succeed())
			Expect(os.WriteFile(
				filepath.Join(host.StateDir(), "core.json"),
				[]byte(`{"phase": "paused"}`),
				0o644,
			)).To(Succeed())
			Expect(installation.ReadState(host.StateDir())).Error().
				To(MatchError(ContainSubstring("invalid phase")))
			Expect(host.Stop()).To(Succeed())
		})

		It("Should return the text of an error from launchctl", func() {
			Expect(host.Install(io.Discard, core)).To(Succeed())
			Expect(host.TurnOff()).To(Succeed())
			Expect(host.Start()).To(MatchError(
				ContainSubstring("launchctl bootstrap failed: Service is disabled"),
			))
		})

		It("Should fail with no launchctl", func() {
			host = macos.Host{
				Root:      root,
				Launchctl: filepath.Join(root, "gone"),
			}
			Expect(host.Stop()).To(MatchError(os.ErrNotExist))
		})
	})

	Describe("Look", func() {
		DescribeTable("A live process",
			func(phase installation.Phase, progress launch.Progress) {
				reporter := MustSucceed(installation.OpenReporter(
					installation.ReporterConfig{
						Dir:     host.StateDir(),
						Version: "0.64.0",
					},
				))
				state := MustSucceed(installation.ReadState(host.StateDir()))
				reporter.Close(nil)
				state.Phase = phase
				Expect(host.Look()(state)).To(Equal(progress))
			},
			Entry("starting", installation.PhaseStarting, launch.ProgressMoves),
			Entry("running", installation.PhaseRunning, launch.ProgressServes),
			Entry("stopping", installation.PhaseStopping, launch.ProgressMoves),
			Entry("stopped", installation.PhaseStopped, launch.ProgressStopped),
			Entry("failed", installation.PhaseFailed, launch.ProgressStopped),
		)

		It("Should find a Core that crashed", func() {
			Expect(host.Look()(&installation.State{
				Phase:   installation.PhaseStarting,
				Process: 1 << 30,
			})).To(Equal(launch.ProgressStopped))
		})

		It("Should show no progress before the first state", func() {
			Expect(host.Look()(nil)).To(Equal(launch.ProgressNone))
		})
	})

	Describe("Hold", func() {
		It("Should turn the job off until the hold ends", func(ctx SpecContext) {
			Expect(host.Install(io.Discard, core)).To(Succeed())
			launchctl.calls()
			Expect(host.Off()).To(BeFalse())
			Expect(launch.Hold(host.StateDir(), "ana", host)).To(Succeed())
			Expect(host.Off()).To(BeTrue())
			Expect(launchctl.calls()).To(ConsistOf("disable " + coreTarget))
			Expect(MustSucceed(installation.ReadHold(host.StateDir())).StartType).
				To(Equal(installation.StartTypeAutomatic))
			Expect(host.StartType()).To(Equal(installation.StartTypeAutomatic))
			Expect(launch.Launch(ctx, GinkgoWriter, launch.Config{
				Dir:   host.StateDir(),
				Gate:  host,
				Start: host.Start,
				Look: func(*installation.State) (launch.Progress, error) {
					return launch.ProgressServes, nil
				},
			})).To(Succeed())
			Expect(launchctl.calls()).To(HaveExactElements(
				"enable "+coreTarget,
				HavePrefix("bootstrap system "),
			))
			Expect(host.Off()).To(BeFalse())
		})

		It("Should tell a user who may not end it only who can", func(ctx SpecContext) {
			Expect(host.Install(io.Discard, core)).To(Succeed())
			Expect(launch.Hold(host.StateDir(), "ana", host)).To(Succeed())
			launchctl.set("user")
			Expect(launch.Launch(ctx, GinkgoWriter, launch.Config{
				Dir:   host.StateDir(),
				Gate:  host,
				Start: host.Start,
				Look: func(*installation.State) (launch.Progress, error) {
					return launch.ProgressServes, nil
				},
			})).To(MatchError(And(
				ContainSubstring(" stopped the Core on "),
				HaveSuffix("as an administrator to start it"),
			)))
			Expect(host.Off()).To(BeTrue())
		})

		It("Should change nothing when the service is not installed", func() {
			Expect(launch.Hold(host.StateDir(), "ana", host)).To(MatchError(
				"the Core service is not installed. Run `sudo synnax service install`",
			))
			Expect(host.StateDir()).ToNot(BeADirectory())
			Expect(filepath.Join(launchctl.dir, "calls")).ToNot(BeAnExistingFile())
		})

		It("Should fail when it cannot read the hold", func() {
			Expect(host.Install(io.Discard, core)).To(Succeed())
			Expect(launch.Hold(host.StateDir(), "ana", host)).To(Succeed())
			path := filepath.Join(host.StateDir(), "hold.json")
			Expect(os.WriteFile(path, []byte("{"), 0o644)).To(Succeed())
			Expect(host.Off()).Error().
				To(MatchError(HavePrefix("failed to read %s: ", path)))
		})
	})

	Describe("Uninstall", func() {
		It(
			"Should remove the service, a hold, and nothing of the user",
			func(ctx SpecContext) {
				Expect(host.Install(io.Discard, core)).To(Succeed())
				Expect(os.WriteFile(host.ConfigPath(), nil, 0o600)).To(Succeed())
				Expect(host.Start()).To(Succeed())
				Expect(launch.Hold(host.StateDir(), "ana", host)).To(Succeed())
				Expect(host.Uninstall(ctx, GinkgoWriter, tool)).To(Succeed())
				Expect(host.Installed()).To(BeFalse())
				Expect(host.Binary()).ToNot(BeAnExistingFile())
				Expect(os.Lstat(link)).Error().To(MatchError(os.ErrNotExist))
				Expect(host.ConfigPath()).To(BeAnExistingFile())
				Expect(installation.ReadHold(host.StateDir())).To(BeNil())
				Expect(host.Install(io.Discard, core)).To(Succeed())
				Expect(host.Start()).To(Succeed())
			},
		)

		It("Should remove the last update", func(ctx SpecContext) {
			Expect(host.Install(io.Discard, core)).To(Succeed())
			Expect(installation.WriteUpdate(host.StateDir(), installation.Update{
				Phase: installation.UpdatePhaseWaiting,
				Step:  installation.UpdateStepDownload,
			})).To(Succeed())
			Expect(host.Uninstall(ctx, GinkgoWriter, tool)).To(Succeed())
			Expect(installation.ReadUpdate(host.StateDir())).To(BeNil())
		})

		DescribeTable("Should remove each binary of an update",
			func(ctx SpecContext, path func(installation.Installation) string) {
				Expect(host.Install(io.Discard, core)).To(Succeed())
				binary := path(installation.Installation{Binary: host.Binary()})
				Expect(os.WriteFile(binary, nil, 0o755)).To(Succeed())
				Expect(host.Uninstall(ctx, GinkgoWriter, tool)).To(Succeed())
				Expect(binary).ToNot(BeAnExistingFile())
			},
			Entry("the replaced one", installation.Installation.Old),
			Entry("the one that it checks", installation.Installation.New),
			Entry("the one that waits", installation.Installation.Waiting),
		)

		DescribeTable(
			"Should let a person try again, and then finish, after it failed",
			func(
				ctx SpecContext,
				toolStays bool,
				message string,
				fail func(SpecContext) (repair func(), uninstall context.Context),
			) {
				Expect(host.Install(io.Discard, core)).To(Succeed())
				Expect(launch.Hold(host.StateDir(), "ana", host)).To(Succeed())
				Expect(installation.WriteUpdate(
					host.StateDir(),
					installation.Update{
						Phase: installation.UpdatePhaseWaiting,
						Step:  installation.UpdateStepDownload,
					},
				)).To(Succeed())
				Expect(installation.WriteMove(
					host.StateDir(),
					installation.Move{Phase: installation.MovePhaseDone},
				)).To(Succeed())
				inst := installation.Installation{Binary: host.Binary()}
				binaries := [...]string{inst.Old(), inst.New(), inst.Waiting()}
				for _, binary := range binaries {
					Expect(os.WriteFile(binary, nil, 0o755)).To(Succeed())
				}
				Expect(tool.Update(ctx)).To(Succeed())
				repair, uninstallCtx := fail(ctx)
				Expect(host.Uninstall(uninstallCtx, GinkgoWriter, tool)).
					To(MatchError(SatisfyAll(
						HavePrefix("the uninstall did not finish. Fix the cause, then "+
							"uninstall again: "),
						ContainSubstring(message),
					)))

				By("Keeping the window and what answers it")
				if toolStays {
					Expect(filepath.Join(tool.Dir, bundle)).To(BeADirectory())
					Expect(host.Installed()).To(BeTrue())
				}
				Expect(control).To(BeAnExistingFile())
				Expect(launchctl.loaded(coreLabel + ".control")).To(BeAnExistingFile())
				if MustSucceed(host.Installed()) {
					By("Keeping the hold of a Core that is still there")
					Expect(installation.ReadHold(host.StateDir())).ToNot(BeNil())
					Expect(launchctl.disabled(coreLabel)).To(BeAnExistingFile())
				}
				By("Keeping the synnax command")
				Expect(os.Readlink(link)).To(Equal(host.Binary()))
				Expect(read(host.Binary())).To(Equal("core 1"))

				repair()
				Expect(host.Uninstall(ctx, GinkgoWriter, tool)).To(Succeed())
				Expect(tool.Installed()).To(BeFalse())
				for _, path := range append(
					binaries[:],
					host.Binary(),
					plist,
					control,
					launchctl.loaded(coreLabel+".control"),
					launchctl.disabled(coreLabel),
					filepath.Join(tool.Dir, bundle),
				) {
					Expect(path).ToNot(BeAnExistingFile())
				}
				Expect(os.Lstat(link)).Error().To(MatchError(os.ErrNotExist))
				Expect(installation.ReadHold(host.StateDir())).To(BeNil())
				Expect(installation.ReadUpdate(host.StateDir())).To(BeNil())
				Expect(installation.ReadMove(host.StateDir())).To(BeNil())
				Expect(host.Uninstall(ctx, GinkgoWriter, tool)).
					To(MatchError(ContainSubstring("is not installed")))
			},
			Entry("to remove the control job", true, "not permitted", held(
				func() string { return control },
			)),
			Entry("to stop the Core", true, "the Core did not stop within 5ms",
				func(ctx SpecContext) (func(), context.Context) {
					host.StopTimeout = 5 * time.Millisecond
					reporter := MustSucceed(installation.OpenReporter(
						installation.ReporterConfig{
							Dir:     host.StateDir(),
							Version: "0.64.0",
						},
					))
					return func() {
						reporter.Close(nil)
						// The state names this process, which goes on, unlike a Core.
						Expect(os.Remove(filepath.Join(host.StateDir(), "core.json"))).
							To(Succeed())
					}, ctx
				},
			),
			Entry("to remove the last update", true, "update.json", held(
				func() string { return filepath.Join(host.StateDir(), "update.json") },
			)),
			Entry("to remove the last move", true, "move.json", held(
				func() string { return filepath.Join(host.StateDir(), "move.json") },
			)),
			Entry("to remove the replaced binary", true, "synnax.old", held(
				func() string { return host.Binary() + ".old" },
			)),
			Entry("to remove the binary that it checks", true, "synnax.new", held(
				func() string { return host.Binary() + ".new" },
			)),
			Entry("to remove the binary that waits", true, "synnax.waiting", held(
				func() string { return host.Binary() + ".waiting" },
			)),
			Entry("to move the tool", true, "rename", held(
				func() string { return filepath.Join(tool.Dir, bundle) },
			)),
			// The tool ends itself without its files, so only the command is left.
			Entry("to delete the moved tool", false, "manager",
				func(ctx SpecContext) (func(), context.Context) {
					stuck := filepath.Join(tool.Staging, "stuck")
					Expect(os.MkdirAll(tool.Staging, 0o700)).To(Succeed())
					Expect(os.WriteFile(stuck, nil, 0o600)).To(Succeed())
					release := Hold(stuck)
					// The spec does not wait as long as an open tool can need.
					uninstallCtx, cancel := context.WithCancel(ctx)
					installed := filepath.Join(tool.Dir, bundle)
					go func() {
						defer GinkgoRecover()
						defer cancel()
						Eventually(installed).WithContext(ctx).
							ShouldNot(BeADirectory())
					}()
					return release, uninstallCtx
				},
			),
			Entry("to remove the job of the Core", false, "not permitted", held(
				func() string { return plist },
			)),
			Entry("to end what keeps the Core off", false, "Could not enable service",
				func(ctx SpecContext) (func(), context.Context) {
					launchctl.set("user")
					return func() {
						Expect(os.Remove(filepath.Join(launchctl.dir, "user"))).
							To(Succeed())
					}, ctx
				},
			),
			Entry("to remove a hold", false, "hold.json", held(
				func() string { return filepath.Join(host.StateDir(), "hold.json") },
			)),
			Entry("to remove the link", false, "not permitted", held(
				func() string { return filepath.Dir(link) },
			)),
			Entry("to remove the Core", false, "not permitted", held(
				func() string { return host.Binary() },
			)),
		)

		It("Should go on with a warning when the tool cannot start", func(
			ctx SpecContext,
		) {
			Expect(host.Install(io.Discard, core)).To(Succeed())
			Expect(tool.Update(ctx)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(root, "refuse"), nil, 0o600)).
				To(Succeed())
			out := gbytes.NewBuffer()
			Expect(host.Uninstall(ctx, out, tool)).To(Succeed())
			Expect(out).
				To(gbytes.Say("Warning: .* did not unregister itself: no rights"))
			Expect(tool.Installed()).To(BeFalse())
			Expect(host.Installed()).To(BeFalse())
			Expect(host.Binary()).ToNot(BeAnExistingFile())
		})

		It("Should remove a tool whose service is gone", func(ctx SpecContext) {
			Expect(tool.Update(ctx)).To(Succeed())
			Expect(host.Uninstall(ctx, GinkgoWriter, tool)).To(Succeed())
			Expect(tool.Installed()).To(BeFalse())
		})

		It("Should remove a service whose Core is gone", func(ctx SpecContext) {
			Expect(host.Install(io.Discard, core)).To(Succeed())
			Expect(os.Remove(host.Binary())).To(Succeed())
			Expect(host.Uninstall(ctx, GinkgoWriter, tool)).To(Succeed())
			Expect(host.Installed()).To(BeFalse())
			Expect(control).ToNot(BeAnExistingFile())
		})

		It(
			"Should keep a synnax command that is not of the service",
			func(ctx SpecContext) {
				Expect(host.Install(io.Discard, core)).To(Succeed())
				Expect(os.Remove(link)).To(Succeed())
				Expect(os.WriteFile(link, []byte("other"), 0o755)).To(Succeed())
				Expect(host.Uninstall(ctx, GinkgoWriter, tool)).To(Succeed())
				Expect(read(link)).To(Equal("other"))
			},
		)
	})
})
