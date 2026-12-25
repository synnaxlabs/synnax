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

		It("Should keep another program, and say where the Core is", func() {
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
			Expect(host.Uninstall()).To(Succeed())
			Expect(read(link)).To(Equal("other"))
		})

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
			Expect(host.Update()).To(Succeed())
			Expect(os.SameFile(before, MustSucceed(os.Stat(plist)))).To(BeTrue())
			Expect(os.WriteFile(plist, []byte("old"), 0o644)).To(Succeed())
			Expect(host.Update()).To(Succeed())
			Expect(read(plist)).To(Equal(want))
		})
	})

	Describe("Start and Stop", func() {
		It("Should not start or uninstall a service that is not installed", func() {
			const message = "the Core service is not installed. Run " +
				"`sudo synnax service install`"
			Expect(host.Start()).To(MatchError(message))
			Expect(host.Uninstall()).To(MatchError(message))
		})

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
			Expect(launch.Hold(host.StateDir(), host)).To(Succeed())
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
			Expect(launch.Hold(host.StateDir(), host)).To(Succeed())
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
			Expect(launch.Hold(host.StateDir(), host)).To(MatchError(
				"the Core service is not installed. Run `sudo synnax service install`",
			))
			Expect(host.StateDir()).ToNot(BeADirectory())
			Expect(filepath.Join(launchctl.dir, "calls")).ToNot(BeAnExistingFile())
		})

		It("Should fail when it cannot read the hold", func() {
			Expect(host.Install(io.Discard, core)).To(Succeed())
			Expect(launch.Hold(host.StateDir(), host)).To(Succeed())
			path := filepath.Join(host.StateDir(), "hold.json")
			Expect(os.WriteFile(path, []byte("{"), 0o644)).To(Succeed())
			Expect(host.Off()).Error().
				To(MatchError(HavePrefix("failed to read %s: ", path)))
		})
	})

	Describe("Uninstall", func() {
		It("Should remove the service, a hold, and nothing of the user", func() {
			Expect(host.Install(io.Discard, core)).To(Succeed())
			Expect(os.WriteFile(host.ConfigPath(), nil, 0o600)).To(Succeed())
			Expect(host.Start()).To(Succeed())
			Expect(launch.Hold(host.StateDir(), host)).To(Succeed())
			Expect(host.Uninstall()).To(Succeed())
			Expect(host.Installed()).To(BeFalse())
			Expect(host.Binary()).ToNot(BeAnExistingFile())
			Expect(os.Lstat(link)).Error().To(MatchError(os.ErrNotExist))
			Expect(host.ConfigPath()).To(BeAnExistingFile())
			Expect(installation.ReadHold(host.StateDir())).To(BeNil())
			Expect(host.Install(io.Discard, core)).To(Succeed())
			Expect(host.Start()).To(Succeed())
		})

		It("Should still answer a person when the Core does not stop", func() {
			host.StopTimeout = 5 * time.Millisecond
			Expect(host.Install(io.Discard, core)).To(Succeed())
			reporter := MustSucceed(installation.OpenReporter(
				installation.ReporterConfig{Dir: host.StateDir(), Version: "0.64.0"},
			))
			defer reporter.Close(nil)
			launchctl.calls()
			Expect(host.Uninstall()).To(MatchError("the Core did not stop within 5ms"))
			Expect(host.Installed()).To(BeTrue())
			Expect(control).To(BeAnExistingFile())
			Expect(launchctl.calls()).To(HaveExactElements(
				"bootout system/"+coreLabel+".control",
				"bootstrap system "+control,
			))
		})

		It("Should remove the last update", func() {
			Expect(host.Install(io.Discard, core)).To(Succeed())
			Expect(installation.WriteUpdate(host.StateDir(), installation.Update{
				Phase: installation.UpdatePhaseWaiting,
				Step:  installation.UpdateStepDownload,
			})).To(Succeed())
			Expect(host.Uninstall()).To(Succeed())
			Expect(installation.ReadUpdate(host.StateDir())).To(BeNil())
		})

		DescribeTable("Should remove each binary of an update",
			func(path func(installation.Installation) string) {
				Expect(host.Install(io.Discard, core)).To(Succeed())
				binary := path(installation.Installation{Binary: host.Binary()})
				Expect(os.WriteFile(binary, nil, 0o755)).To(Succeed())
				Expect(host.Uninstall()).To(Succeed())
				Expect(binary).ToNot(BeAnExistingFile())
			},
			Entry("the replaced one", installation.Installation.Old),
			Entry("the one that it checks", installation.Installation.New),
			Entry("the one that waits", installation.Installation.Waiting),
		)

		DescribeTable("Should finish an uninstall that failed at",
			func(path func() string) {
				Expect(host.Install(io.Discard, core)).To(Succeed())
				inst := installation.Installation{Binary: host.Binary()}
				binaries := [...]string{inst.Old(), inst.New(), inst.Waiting()}
				for _, binary := range binaries {
					Expect(os.WriteFile(binary, nil, 0o755)).To(Succeed())
				}
				// No system removes a folder that is not empty.
				blocked := path()
				Expect(os.RemoveAll(blocked)).To(Succeed())
				Expect(os.MkdirAll(filepath.Join(blocked, "x"), 0o700)).To(Succeed())
				launchctl.calls()
				Expect(host.Uninstall()).To(MatchError(
					HavePrefix("remove " + blocked + ": "),
				))
				By("Still answering the management tool")
				Expect(host.Installed()).To(BeTrue())
				Expect(control).To(BeAnExistingFile())
				Expect(launchctl.calls()).To(HaveExactElements(
					"bootout system/"+coreLabel+".control",
					"enable system/"+coreLabel,
					"bootstrap system "+control,
				))
				By("Trying again with some files already gone")
				Expect(os.RemoveAll(blocked)).To(Succeed())
				Expect(host.Uninstall()).To(Succeed())
				Expect(host.Installed()).To(BeFalse())
				Expect(host.Binary()).ToNot(BeAnExistingFile())
				Expect(control).ToNot(BeAnExistingFile())
				for _, binary := range binaries {
					Expect(binary).ToNot(BeAnExistingFile())
				}
				Expect(os.Lstat(link)).Error().To(MatchError(os.ErrNotExist))
			},
			Entry("the last update", func() string {
				return filepath.Join(host.StateDir(), "update.json")
			}),
			Entry("the binary that an update replaced", func() string {
				return installation.Installation{Binary: host.Binary()}.Old()
			}),
			Entry("the Core", func() string { return host.Binary() }),
		)

		It("Should remove a service whose Core is gone", func() {
			Expect(host.Install(io.Discard, core)).To(Succeed())
			Expect(os.Remove(host.Binary())).To(Succeed())
			Expect(host.Uninstall()).To(Succeed())
			Expect(host.Installed()).To(BeFalse())
			Expect(control).ToNot(BeAnExistingFile())
		})

		It("Should keep a synnax command that is not of the service", func() {
			Expect(host.Install(io.Discard, core)).To(Succeed())
			Expect(os.Remove(link)).To(Succeed())
			Expect(os.WriteFile(link, []byte("other"), 0o755)).To(Succeed())
			Expect(host.Uninstall()).To(Succeed())
			Expect(read(link)).To(Equal("other"))
		})
	})
})
