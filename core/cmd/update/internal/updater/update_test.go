// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package updater_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service"
	"github.com/synnaxlabs/synnax/cmd/update/internal/updater"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/release"
	releasetest "github.com/synnaxlabs/synnax/pkg/release/testutil"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetest "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	versiontest "github.com/synnaxlabs/synnax/pkg/version/testutil"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var (
	errDriver = errors.New("the Core did not start: the Driver does not load")
	errPort   = errors.Mark(
		errors.New("the Core did not start: port 9090 is in use by nginx"),
		service.ErrPortInUse,
	)
	errStop = errors.New("the Core did not stop")
	errDisk = errors.New("the disk is full")
)

var _ = Describe("Update", func() {
	var h *host
	BeforeEach(func() { h = newHost() })

	from := func(ctx context.Context, whenIdle bool) error {
		GinkgoHelper()
		return updater.New(h.cfg).File(ctx, h.file(), whenIdle)
	}
	done := installation.Update{
		From:  "0.60.0",
		To:    new("0.61.0"),
		Phase: installation.UpdatePhaseDone,
		Step:  installation.UpdateStepStart,
	}
	waiting := installation.Update{
		From:     "0.60.0",
		To:       new("0.61.0"),
		Phase:    installation.UpdatePhaseWaiting,
		Step:     installation.UpdateStepDownload,
		WhenIdle: true,
	}
	failed := func(step installation.UpdateStep, err error) *installation.Update {
		return &installation.Update{
			From:  "0.60.0",
			To:    new("0.61.0"),
			Phase: installation.UpdatePhaseFailed,
			Step:  step,
			Error: new(err.Error()),
		}
	}
	// refused returns the update of a version that the Core refuses from now on.
	refused := func(why string) *installation.Update {
		update := failed(installation.UpdateStepRestore, errors.New(why))
		update.Refused = true
		return update
	}
	// expectOld checks that Core 0.60.0 is back and that nothing of the update is left.
	expectOld := func() {
		GinkgoHelper()
		Expect(h.installed()).To(Equal("0.60.0"))
		Expect(h.dataVersion()).To(Equal("0.60.0"))
		Expect(h.cfg.Installation.New()).ToNot(BeAnExistingFile())
		Expect(h.cfg.Installation.Waiting()).ToNot(BeAnExistingFile())
	}

	It("Should replace the Core, and show each step", func(ctx SpecContext) {
		Expect(from(ctx, false)).To(Succeed())
		Expect(h.calls).To(Equal([]string{"stop 0.60.0", "start 0.61.0"}))
		Expect(h.steps()).To(Equal([]installation.UpdateStep{
			installation.UpdateStepStop,
			installation.UpdateStepStart,
		}))
		Expect(h.seen).To(HaveEach(SatisfyAll(
			HaveField("From", "0.60.0"),
			HaveField("To", HaveValue(Equal("0.61.0"))),
			HaveField("Phase", installation.UpdatePhaseRunning),
		)))
		Expect(h.update()).To(HaveValue(Equal(done)))
		Expect(h.installed()).To(Equal("0.61.0"))
		Expect(installed(h.cfg.Installation.Old())).To(Equal("0.60.0"))
		Expect(h.cfg.Installation.New()).ToNot(BeAnExistingFile())
		Expect(h.out.String()).To(HaveSuffix("Updated to Core 0.61.0.\n"))
	})

	Describe("A new Core that fails", func() {
		// expectBack checks that the updater put the old Core back.
		expectBack := func(want *installation.Update) {
			GinkgoHelper()
			expectOld()
			// The last step can remove the state folder.
			Expect(h.calls).To(Equal([]string{
				"stop 0.60.0",
				"start 0.61.0",
				"stop 0.61.0",
				"stop 0.61.0",
				"start 0.60.0",
				"finish 0.60.0 0.60.0",
			}))
			Expect(h.update()).To(Equal(want))
		}

		It("Should put the old Core back after an undo of the data",
			func(ctx SpecContext) {
				h.onStart = []func() error{func() error {
					h.put("UPDATE_FAILED", "0.61.0")
					return errDriver
				}}
				Expect(from(ctx, false)).To(MatchError(
					"Update to Core 0.61.0 failed. Core 0.60.0 runs again. Fix the " +
						"cause and run `synnax update retry` before you update " +
						"again. Cause: " + errDriver.Error(),
				))
				expectBack(refused(
					"Core 0.60.0 runs again. Cause: " + errDriver.Error(),
				))
			})

		It("Should show the cause without the command that allows the version again",
			func(ctx SpecContext) {
				h.onStart = []func() error{func() error {
					h.put("UPDATE_FAILED", "0.61.0")
					return errors.New("the disk is full" + storage.AdviceMark +
						"Core 0.60.0. Fix the cause and run `synnax update retry`.")
				}}
				Expect(from(ctx, false)).To(MatchError(ContainSubstring("retry")))
				expectBack(refused("Core 0.60.0 runs again. Cause: the disk is full"))
			})

		DescribeTable("Should put the old Core back before the commit",
			func(ctx SpecContext, marker string) {
				h.onStart = []func() error{func() error {
					if marker != "" {
						h.put(marker, "0000000001-0.60.0\n0.61.0")
					}
					return errDriver
				}}
				err := from(ctx, false)
				Expect(err).To(MatchError(
					"Update to Core 0.61.0 failed. Core 0.60.0 runs again. Cause: " +
						errDriver.Error(),
				))
				expectBack(failed(installation.UpdateStepRestore, err))
			},
			Entry("before it opens the data", ""),
			Entry("during the update of the data", "UPDATING"),
		)

		It("Should put the data and the old Core back after the commit",
			func(ctx SpecContext) {
				h.onStart = []func() error{func() error {
					h.backUp()
					h.put("VERSION", "0.61.0")
					return errDriver
				}}
				err := from(ctx, false)
				Expect(err).To(MatchError(errDriver))
				expectBack(failed(installation.UpdateStepRestore, err))
			})

		It("Should name where the undo of the data moved telemetry",
			func(ctx SpecContext) {
				h.onStart = []func() error{func() error {
					h.backUp()
					h.put("VERSION", "0.61.0")
					Expect(os.MkdirAll(filepath.Join(h.data, "cesium", "7"), 0o700)).
						To(Succeed())
					return errDriver
				}}
				Expect(from(ctx, false)).To(MatchError(errDriver))
				Expect(h.out.String()).To(ContainSubstring(
					"Moved the telemetry of channels created after the backup to " +
						filepath.Join(h.data, "cesium", "orphaned-"),
				))
			})

		It("Should keep the new Core when the update made no backup",
			func(ctx SpecContext) {
				// An undo to the backup of an earlier update would lose every change
				// since then.
				earlier := "0000000001-0.59.0"
				storagetest.WriteBackup(h.data, earlier)
				h.onStart = []func() error{func() error {
					h.put("VERSION", "0.61.0")
					return errDriver
				}}
				err := from(ctx, false)
				Expect(err).To(MatchError(
					"Update to Core 0.61.0 failed, and the data did not go back to " +
						"Core 0.60.0. Fix the cause, then start the Core. Cause: the " +
						"update made no backup. Before that: " + errDriver.Error(),
				))
				Expect(h.dataVersion()).To(Equal("0.61.0"))
				Expect(h.installed()).To(Equal("0.61.0"))
				Expect(h.calls).To(Equal([]string{
					"stop 0.60.0", "start 0.61.0", "stop 0.61.0", "start 0.61.0",
				}))
				Expect(h.update()).
					To(Equal(failed(installation.UpdateStepRestore, err)))
			})

		It("Should keep the new Core when the data does not go back",
			func(ctx SpecContext) {
				h.onStart = []func() error{func() error {
					h.backUp()
					h.put(filepath.Join("backups", "0000000001-0.60.0.tar"), "broken")
					h.put("VERSION", "0.61.0")
					return errDriver
				}}
				err := from(ctx, false)
				Expect(err).To(MatchError(And(
					ContainSubstring("the data did not go back to Core 0.60.0"),
					ContainSubstring("Run `synnax update undo`"),
					ContainSubstring(errDriver.Error()),
				)))
				Expect(h.installed()).To(Equal("0.61.0"))
				Expect(h.calls).To(HaveLen(4))
				Expect(h.update()).
					To(Equal(failed(installation.UpdateStepRestore, err)))
			})

		It("Should name both causes when the old Core does not start",
			func(ctx SpecContext) {
				h.onStart = []func() error{
					func() error { return errDriver },
					func() error { return errors.New("the disk is full") },
				}
				err := from(ctx, false)
				Expect(err).To(MatchError(And(
					ContainSubstring("Core 0.60.0 is back, but did not start"),
					ContainSubstring("the disk is full"),
					ContainSubstring(errDriver.Error()),
				)))
				expectBack(failed(installation.UpdateStepRestore, err))
			})
	})

	Describe("A port that another program holds", func() {
		// The Core of the next start updates the data and then finds the port in use.
		BeforeEach(func() {
			h.onStart = []func() error{func() error {
				h.backUp()
				h.put("VERSION", "0.61.0")
				return errPort
			}}
		})

		It("Should keep the updated Core, which waits for the port",
			func(ctx SpecContext) {
				Expect(from(ctx, false)).To(Succeed())
				Expect(h.calls).To(Equal([]string{"stop 0.60.0", "start 0.61.0"}))
				Expect(h.installed()).To(Equal("0.61.0"))
				Expect(h.dataVersion()).To(Equal("0.61.0"))
				Expect(h.update()).To(HaveValue(Equal(done)))
				Expect(h.out.String()).To(HaveSuffix(
					"Updated to Core 0.61.0.\nWarning: " + errPort.Error() + ". The " +
						"Core starts by itself once the port is free.\n",
				))
			})

		It("Should put the old Core back when the update did not commit",
			func(ctx SpecContext) {
				h.onStart = []func() error{func() error { return errPort }}
				Expect(from(ctx, false)).To(MatchError(errPort))
				expectOld()
			})
	})

	It("Should start the old Core again when it did not stop", func(ctx SpecContext) {
		h.stopErrs = []error{errStop}
		Expect(from(ctx, false)).To(MatchError(errStop))
		expectOld()
		Expect(h.calls).To(Equal([]string{"stop 0.60.0", "start 0.60.0"}))
		Expect(h.update()).To(Equal(failed(installation.UpdateStepStop, errStop)))
	})

	It("Should start the old Core again when the binary stays", func(ctx SpecContext) {
		// No file can replace a folder.
		Expect(os.MkdirAll(filepath.Join(h.cfg.Installation.Old(), "x"), 0o700)).
			To(Succeed())
		err := from(ctx, false)
		Expect(err).To(MatchError(HavePrefix("rename ")))
		expectOld()
		Expect(h.calls).To(Equal([]string{"stop 0.60.0", "start 0.60.0"}))
		Expect(h.update()).To(Equal(failed(installation.UpdateStepInstall, err)))
	})

	It("Should put the old Core back when the new binary is gone",
		func(ctx SpecContext) {
			// A virus scanner can remove it.
			h.cfg.Stop = func() error {
				return errors.Combine(h.stop(), os.Remove(h.cfg.Installation.New()))
			}
			err := from(ctx, false)
			Expect(err).To(MatchError(os.ErrNotExist))
			expectOld()
			Expect(h.calls).To(Equal([]string{"stop 0.60.0", "start 0.60.0"}))
			Expect(h.update()).To(Equal(failed(installation.UpdateStepInstall, err)))
		})

	It("Should update the Core when it cannot show the steps", func(ctx SpecContext) {
		// No system can make a folder with a name this long.
		h.cfg.StateDir += strings.Repeat("e", 300)
		h.cfg.Start = func(context.Context, io.Writer) error { return nil }
		h.cfg.Stop = func() error { return nil }
		Expect(from(ctx, false)).To(MatchError(
			HavePrefix("failed to show the update in the management tool: "),
		))
		Expect(h.installed()).To(Equal("0.61.0"))
	})

	It("Should keep no binary when it cannot show the wait", func(ctx SpecContext) {
		// As above, no system can make this folder.
		h.cfg.StateDir += strings.Repeat("e", 300)
		Expect(from(ctx, true)).To(MatchError(
			HavePrefix("failed to show the update in the management tool: "),
		))
		expectOld()
		Expect(h.calls).To(BeEmpty())
	})

	Describe("A signed file", func() {
		signed := func(ctx context.Context, check error) error {
			GinkgoHelper()
			h.cfg.CheckSignature = func(_ context.Context, path string) error {
				Expect(path).To(Equal(h.cfg.Installation.New()))
				return check
			}
			f := h.file()
			f.Signed = true
			return updater.New(h.cfg).File(ctx, f, false)
		}

		It("Should update the Core", func(ctx SpecContext) {
			Expect(signed(ctx, nil)).To(Succeed())
			Expect(h.installed()).To(Equal("0.61.0"))
		})

		It("Should not execute a file with no signature", func(ctx SpecContext) {
			// An execution of this file would return another error.
			Expect(os.WriteFile(h.next, []byte("not a binary"), 0o600)).To(Succeed())
			err := signed(ctx, errors.New("no signature"))
			Expect(err).To(MatchError(h.next + " is not a signed Core: no signature"))
			expectOld()
			Expect(h.calls).To(BeEmpty())
			update := failed(installation.UpdateStepDownload, err)
			update.To = nil
			Expect(h.update()).To(Equal(update))
		})
	})

	Describe("A release", func() {
		BeforeEach(func() { h.publish("0.61.0") })

		It("Should download the Core, and replace the installed one",
			func(ctx SpecContext) {
				Expect(updater.New(h.cfg).Release(ctx, "0.61.0", false)).To(Succeed())
				Expect(h.calls).To(Equal([]string{"stop 0.60.0", "start 0.61.0"}))
				Expect(h.update()).To(HaveValue(Equal(done)))
				Expect(h.installed()).To(Equal("0.61.0"))
				Expect(h.cfg.Installation.New()).ToNot(BeAnExistingFile())
				Expect(h.out.String()).To(HavePrefix("Downloading Core 0.61.0.\n"))
			})

		It("Should keep the checked download until nothing records",
			func(ctx SpecContext) {
				Expect(updater.New(h.cfg).Release(ctx, "0.61.0", true)).To(Succeed())
				Expect(h.calls).To(BeEmpty())
				Expect(h.update()).To(HaveValue(Equal(waiting)))
				Expect(h.installed()).To(Equal("0.60.0"))
				Expect(h.cfg.Installation.New()).ToNot(BeAnExistingFile())
				Expect(installed(h.cfg.Installation.Waiting())).To(Equal("0.61.0"))
				Expect(updater.New(h.cfg).Resume(ctx, true)).To(Succeed())
				Expect(h.installed()).To(Equal("0.61.0"))
			})

		DescribeTable("Should show a download that failed",
			func(ctx SpecContext, whenIdle bool) {
				h.cfg.Release.MLDSAKeys = map[string]string{
					"1": releasetest.NewSigner().MLDSAKey,
				}
				err := updater.New(h.cfg).Release(ctx, "0.61.0", whenIdle)
				Expect(err).To(MatchError(release.ErrSignature))
				expectOld()
				Expect(h.calls).To(BeEmpty())
				update := failed(installation.UpdateStepDownload, err)
				update.WhenIdle = whenIdle
				Expect(h.update()).To(Equal(update))
			},
			Entry("of an update now", false),
			Entry("of an update that waits", true),
		)

		It("Should refuse a version that is not a Core version",
			func(ctx SpecContext) {
				err := updater.New(h.cfg).Release(ctx, "latest", true)
				Expect(err).To(MatchError(
					"latest is not a Core version, such as 0.61.0.",
				))
				Expect(errors.Is(err, validate.ErrValidation)).To(BeTrue())
				Expect(h.update()).To(BeNil())
			})
	})

	It("Should refuse a file that is not a Core", func(ctx SpecContext) {
		f := h.file()
		f.Content = strings.NewReader("not a binary")
		Expect(updater.New(h.cfg).File(ctx, f, false)).To(MatchError(
			HavePrefix(h.next + " is not a Core binary for this computer: "),
		))
		expectOld()
		Expect(h.calls).To(BeEmpty())
	})

	It("Should show that the version of a file is already installed",
		func(ctx SpecContext) {
			h.next = h.cfg.Installation.Binary
			Expect(from(ctx, false)).To(Succeed())
			Expect(h.calls).To(BeEmpty())
			Expect(h.update()).To(HaveValue(Equal(installation.Update{
				From:  "0.60.0",
				To:    new("0.60.0"),
				Phase: installation.UpdatePhaseDone,
				Step:  installation.UpdateStepDownload,
			})))
		})

	It("Should refuse a second update at the same time", func(ctx SpecContext) {
		h.cfg.Stop = func() error {
			return updater.New(h.cfg).File(ctx, h.file(), false)
		}
		Expect(from(ctx, false)).To(MatchError(
			HavePrefix("another change of the Core is in progress: "),
		))
		expectOld()
	})

	Describe("With no service", func() {
		BeforeEach(func() { h.cfg.Installation.Data, h.cfg.StateDir = "", "" })

		It("Should only replace the binary", func(ctx SpecContext) {
			Expect(from(ctx, false)).To(Succeed())
			Expect(h.calls).To(BeEmpty())
			Expect(h.installed()).To(Equal("0.61.0"))
			Expect(h.out.String()).To(ContainSubstring("Start the Core."))
		})

		It("Should not wait", func(ctx SpecContext) {
			err := from(ctx, true)
			Expect(err).To(MatchError(
				"Only the Core service of Windows and macOS can wait with an update.",
			))
			Expect(errors.Is(err, validate.ErrValidation)).To(BeTrue())
			expectOld()
		})
	})

	Describe("An update that waits", func() {
		BeforeEach(func(ctx SpecContext) {
			Expect(from(ctx, true)).To(Succeed())
			Expect(h.update()).To(HaveValue(Equal(waiting)))
		})
		resume := func(ctx context.Context, whenIdle bool) error {
			return updater.New(h.cfg).Resume(ctx, whenIdle)
		}

		It("Should keep the checked binary, and not touch the Core", func() {
			Expect(h.calls).To(BeEmpty())
			Expect(h.installed()).To(Equal("0.60.0"))
			Expect(installed(h.cfg.Installation.Waiting())).To(Equal("0.61.0"))
			Expect(h.out.String()).To(HaveSuffix(
				"Core 0.61.0 waits until nothing records. To end the wait, run " +
					"`synnax update cancel`.\n",
			))
		})

		It("Should install when nothing records", func(ctx SpecContext) {
			Expect(resume(ctx, true)).To(Succeed())
			Expect(h.calls).To(Equal([]string{"stop 0.60.0", "start 0.61.0"}))
			update := done
			update.WhenIdle = true
			Expect(h.update()).To(HaveValue(Equal(update)))
			Expect(h.cfg.Installation.Waiting()).ToNot(BeAnExistingFile())
		})

		It("Should wait on while something records", func(ctx SpecContext) {
			h.record()
			Expect(resume(ctx, true)).To(Succeed())
			Expect(h.calls).To(BeEmpty())
			Expect(h.update()).To(HaveValue(Equal(waiting)))
			Expect(h.cfg.Installation.Waiting()).To(BeAnExistingFile())
		})

		It("Should install during a recording when a person asks for it",
			func(ctx SpecContext) {
				h.record()
				Expect(resume(ctx, false)).To(Succeed())
				Expect(h.installed()).To(Equal("0.61.0"))
			})

		It("Should end the wait when the new Core fails", func(ctx SpecContext) {
			h.onStart = []func() error{func() error { return errDriver }}
			Expect(resume(ctx, true)).To(MatchError(errDriver))
			expectOld()
			Expect(h.update().Phase).To(Equal(installation.UpdatePhaseFailed))
			Expect(resume(ctx, true)).To(MatchError(updater.ErrNotWaiting))
		})

		It("Should end the wait when its binary is gone", func(ctx SpecContext) {
			Expect(os.Remove(h.cfg.Installation.Waiting())).To(Succeed())
			err := resume(ctx, true)
			Expect(err).To(MatchError(os.ErrNotExist))
			Expect(h.calls).To(BeEmpty())
			update := failed(installation.UpdateStepDownload, err)
			update.WhenIdle = true
			Expect(h.update()).To(Equal(update))
		})

		It("Should end the wait when the version is already installed",
			func(ctx SpecContext) {
				versiontest.WriteBinary(h.cfg.Installation.Binary, "0.61.0")
				Expect(resume(ctx, true)).To(Succeed())
				Expect(h.calls).To(BeEmpty())
				Expect(h.update().Phase).To(Equal(installation.UpdatePhaseDone))
				Expect(h.cfg.Installation.Waiting()).ToNot(BeAnExistingFile())
			})

		Describe("HandOver", func() {
			// result gets the result of the update that the service does.
			var result chan error
			BeforeEach(func() { result = make(chan error, 1) })
			// service returns what the service does when the updater asks it.
			service := func(ctx context.Context) func() error {
				cfg := h.cfg
				cfg.Out = io.Discard
				return func() error {
					go func() { result <- updater.New(cfg).Resume(ctx, true) }()
					return nil
				}
			}
			handOver := func(ctx context.Context, ask func() error) error {
				return updater.New(h.cfg).HandOver(ctx, ask)
			}

			It("Should return once the service installed the update",
				func(ctx SpecContext) {
					Expect(handOver(ctx, service(ctx))).To(Succeed())
					Eventually(result).WithTimeout(time.Minute).
						Should(Receive(BeNil()))
					Expect(h.installed()).To(Equal("0.61.0"))
					Expect(h.out.String()).To(HaveSuffix(
						"Nothing records, so the update to Core 0.61.0 starts.\n" +
							"Updated to Core 0.61.0.\n",
					))
				})

			// The macOS package asks for its own Core first, and hands over what waits.
			It("Should install what waits after a package of the installed Core",
				func(ctx SpecContext) {
					versiontest.WriteBinary(h.next, "0.60.0")
					Expect(from(ctx, true)).To(Succeed())
					Expect(handOver(ctx, service(ctx))).To(Succeed())
					Eventually(result).WithTimeout(time.Minute).
						Should(Receive(BeNil()))
					Expect(h.installed()).To(Equal("0.61.0"))
				})

			It("Should return why the update failed", func(ctx SpecContext) {
				h.onStart = []func() error{func() error { return errPort }}
				Expect(handOver(ctx, service(ctx))).To(MatchError(
					"Update to Core 0.61.0 failed. Core 0.60.0 runs again. Cause: " +
						errPort.Error(),
				))
				Eventually(result).WithTimeout(time.Minute).
					Should(Receive(MatchError(errPort)))
				expectOld()
			})

			It("Should not ask while something records", func(ctx SpecContext) {
				h.record()
				Expect(handOver(ctx, func() error {
					Fail("the updater asked for the update")
					return nil
				})).To(Succeed())
				Expect(h.update()).To(HaveValue(Equal(waiting)))
			})

			It("Should return when something records before the update starts",
				func(ctx SpecContext) {
					Expect(handOver(ctx, func() error {
						h.record()
						return nil
					})).To(Succeed())
					Expect(h.update()).To(HaveValue(Equal(waiting)))
				})

			It("Should return before an update that takes too long",
				func(ctx SpecContext) {
					short, cancel := context.WithCancel(ctx)
					Expect(handOver(short, func() error {
						cancel()
						return nil
					})).To(Succeed())
					Expect(h.out.String()).To(HaveSuffix(
						"The update goes on. Synnax Core Manager shows its steps.\n",
					))
				})

			It("Should return why the service cannot install the update",
				func(ctx SpecContext) {
					Expect(handOver(ctx, func() error { return errDisk })).
						To(MatchError(errDisk))
				})

			It("Should return when a person cancels the update", func(ctx SpecContext) {
				Expect(handOver(ctx, updater.New(h.cfg).Cancel)).
					To(MatchError(updater.ErrNotWaiting))
			})
		})

		It("Should give way to a new update", func(ctx SpecContext) {
			Expect(from(ctx, false)).To(Succeed())
			Expect(h.update()).To(HaveValue(Equal(done)))
			Expect(h.cfg.Installation.Waiting()).ToNot(BeAnExistingFile())
		})

		It("Should give way to a new update that waits", func(ctx SpecContext) {
			versiontest.WriteBinary(h.next, "0.62.0")
			Expect(from(ctx, true)).To(Succeed())
			next := waiting
			next.To = new("0.62.0")
			Expect(h.update()).To(HaveValue(Equal(next)))
			Expect(installed(h.cfg.Installation.Waiting())).To(Equal("0.62.0"))
		})

		DescribeTable("Should wait on after a new request that installs nothing",
			func(ctx SpecContext, file func() updater.File, matcher OmegaMatcher) {
				for _, whenIdle := range []bool{false, true} {
					f := file()
					Expect(updater.New(h.cfg).File(ctx, f, whenIdle)).To(matcher)
					Expect(h.calls).To(BeEmpty())
					Expect(h.update()).To(HaveValue(Equal(waiting)))
					Expect(h.cfg.Installation.New()).ToNot(BeAnExistingFile())
				}
				Expect(resume(ctx, true)).To(Succeed())
				Expect(h.installed()).To(Equal("0.61.0"))
			},
			Entry("a file with no signature", func() updater.File {
				h.cfg.CheckSignature = func(context.Context, string) error {
					return errors.New("no signature")
				}
				f := h.file()
				f.Signed = true
				return f
			}, MatchError(HaveSuffix(" is not a signed Core: no signature"))),
			Entry("a file that is not a Core", func() updater.File {
				return updater.File{Content: strings.NewReader("not a binary")}
			}, MatchError(ContainSubstring(" is not a Core binary for this computer: "))),
			Entry("an older Core", func() updater.File {
				versiontest.WriteBinary(h.next, "0.59.0")
				return h.file()
			}, MatchError(HavePrefix(
				"Core 0.59.0 is older than the installed Core 0.60.0.",
			))),
			Entry("the installed Core", func() updater.File {
				versiontest.WriteBinary(h.next, "0.60.0")
				return h.file()
			}, Succeed()),
		)

		It("Should give way to a release that waits", func(ctx SpecContext) {
			versiontest.WriteBinary(h.next, "0.62.0")
			h.publish("0.62.0")
			Expect(updater.New(h.cfg).Release(ctx, "0.62.0", true)).To(Succeed())
			next := waiting
			next.To = new("0.62.0")
			Expect(h.update()).To(HaveValue(Equal(next)))
			Expect(installed(h.cfg.Installation.Waiting())).To(Equal("0.62.0"))
		})

		DescribeTable("Should wait on after a release that installs nothing",
			func(
				ctx SpecContext,
				to string,
				downloads bool,
				matcher OmegaMatcher,
			) {
				versiontest.WriteBinary(h.next, "0.62.0")
				h.publish("0.62.0")
				h.cfg.Release.Ed25519Keys = map[string]string{
					"1": releasetest.NewSigner().Ed25519Key,
				}
				for _, whenIdle := range []bool{false, true} {
					h.out.Reset()
					Expect(updater.New(h.cfg).Release(ctx, to, whenIdle)).To(matcher)
					Expect(strings.Contains(h.out.String(), "Downloading")).
						To(Equal(downloads))
					Expect(h.calls).To(BeEmpty())
					Expect(h.update()).To(HaveValue(Equal(waiting)))
					Expect(h.cfg.Installation.New()).ToNot(BeAnExistingFile())
				}
				Expect(resume(ctx, true)).To(Succeed())
				Expect(h.installed()).To(Equal("0.61.0"))
			},
			Entry("an older Core", "0.59.0", false, MatchError(HavePrefix(
				"Core 0.59.0 is older than the installed Core 0.60.0.",
			))),
			Entry("the installed Core", "0.60.0", false, Succeed()),
			Entry("a Core with a wrong signature", "0.62.0", true,
				MatchError(release.ErrSignature)),
			Entry("a Core with no release", "0.63.0", true, MatchError(HavePrefix(
				"Core 0.63.0 has no signed release file ",
			))),
		)

		It("Should end with a cancel", func(ctx SpecContext) {
			Expect(updater.New(h.cfg).Cancel()).To(Succeed())
			expectOld()
			Expect(h.update()).To(BeNil())
			Expect(h.out.String()).To(HaveSuffix("Canceled the update.\n"))
			Expect(resume(ctx, true)).To(MatchError(updater.ErrNotWaiting))
			Expect(updater.New(h.cfg).Cancel()).To(MatchError(updater.ErrNotWaiting))
		})
	})

	Describe("An update that the Core starts", func() {
		BeforeEach(func() {
			h.publish("0.61.0")
			h.cfg.Detached = true
		})
		release := func(ctx context.Context, to string, whenIdle bool) error {
			return updater.New(h.cfg).Release(ctx, to, whenIdle)
		}

		It("Should update the Core", func(ctx SpecContext) {
			Expect(release(ctx, "0.61.0", false)).To(Succeed())
			Expect(h.update()).To(HaveValue(Equal(done)))
			Expect(h.installed()).To(Equal("0.61.0"))
		})

		It("Should wait until nothing records", func(ctx SpecContext) {
			Expect(release(ctx, "0.61.0", true)).To(Succeed())
			Expect(h.update()).To(HaveValue(Equal(waiting)))
		})

		DescribeTable(
			"Should show a failure before its first step",
			func(ctx SpecContext, to string, prepare func(), message string) {
				prepare()
				err := release(ctx, to, false)
				Expect(err).To(MatchError(ContainSubstring(message)))
				Expect(h.calls).To(BeEmpty())
				Expect(h.update()).To(HaveValue(And(
					HaveField("To", HaveValue(Equal(to))),
					HaveField("Phase", installation.UpdatePhaseFailed),
					HaveField("Step", installation.UpdateStepDownload),
					HaveField("Error", HaveValue(Equal(err.Error()))),
				)))
			},
			Entry(
				"an older version",
				"0.59.0",
				func() {},
				"Core 0.59.0 is older than the installed Core 0.60.0. To go back, use "+
					"Synnax Core Manager or run `synnax update undo`.",
			),
			Entry(
				"the installed version, which does not serve yet",
				"0.60.0",
				func() {},
				"Core 0.60.0 is already installed. Restart the Core to use it.",
			),
			Entry("data that is gone", "0.61.0", func() {
				Expect(os.RemoveAll(h.data)).To(Succeed())
			}, "failed to open the data of the Core service"),
			Entry("a binary that does not run", "0.61.0", func() {
				Expect(os.WriteFile(
					h.cfg.Installation.Binary, []byte("not a binary"), 0o600,
				)).To(Succeed())
			}, "synnax.exe"),
		)

		It("Should not write over an update that waits", func(ctx SpecContext) {
			h.cfg.Detached = false
			Expect(release(ctx, "0.61.0", true)).To(Succeed())
			h.cfg.Detached = true
			path := filepath.Join(h.cfg.StateDir, "update.json")
			before := MustSucceed(os.ReadFile(filepath.Clean(path)))
			h.publish("0.62.0")
			for _, to := range []string{"0.59.0", "0.60.0", "0.61.0", "0.62.0"} {
				for _, whenIdle := range []bool{false, true} {
					Expect(release(ctx, to, whenIdle)).To(MatchError(
						"another update waits until nothing records",
					))
				}
			}
			Expect(os.ReadFile(filepath.Clean(path))).To(Equal(before))
			Expect(installed(h.cfg.Installation.Waiting())).To(Equal("0.61.0"))
			Expect(h.calls).To(BeEmpty())
		})

		It("Should not write over a file that does not read", func(ctx SpecContext) {
			Expect(release(ctx, "0.61.0", true)).To(Succeed())
			path := filepath.Join(h.cfg.StateDir, "update.json")
			Expect(os.WriteFile(path, []byte("{"), 0o600)).To(Succeed())
			Expect(release(ctx, "0.61.0", false)).To(MatchError(ContainSubstring(
				"update.json",
			)))
			Expect(os.ReadFile(filepath.Clean(path))).To(Equal([]byte("{")))
			Expect(h.calls).To(BeEmpty())
			h.cfg.Detached = false
			Expect(release(ctx, "0.61.0", false)).To(Succeed())
			Expect(h.update()).To(HaveValue(Equal(done)))
		})

		It("Should not write over an update that goes on", func(ctx SpecContext) {
			path := filepath.Join(h.cfg.StateDir, "update.json")
			h.cfg.Stop = func() error {
				before := MustSucceed(os.ReadFile(filepath.Clean(path)))
				for _, to := range []string{"0.59.0", "0.61.0", "0.62.0"} {
					Expect(release(ctx, to, false)).To(MatchError(
						HavePrefix("another change of the Core is in progress: "),
					))
				}
				Expect(os.ReadFile(filepath.Clean(path))).To(Equal(before))
				return h.stop()
			}
			Expect(release(ctx, "0.61.0", false)).To(Succeed())
			Expect(h.update()).To(HaveValue(Equal(done)))
		})
	})

	Describe("A version that the Core refuses", func() {
		const why = "Core 0.60.0 runs again. Cause: the Driver does not load"
		again := func(why string) *installation.Update {
			update := refused(why)
			update.Step = installation.UpdateStepDownload
			return update
		}
		refusal := MatchError("The update to Core 0.61.0 failed before. Fix the " +
			"cause, run `synnax update retry`, then update again.")
		show := func(update installation.Update) {
			GinkgoHelper()
			Expect(installation.WriteUpdate(h.cfg.StateDir, update)).To(Succeed())
		}
		BeforeEach(func() {
			h.put("UPDATE_FAILED", "0.61.0")
			h.publish("0.61.0")
		})

		It("Should show it again with the first cause", func(ctx SpecContext) {
			show(*refused(why))
			Expect(updater.New(h.cfg).Release(ctx, "0.61.0", false)).To(refusal)
			Expect(h.update()).To(Equal(again(why)))
			Expect(from(ctx, false)).To(refusal)
			Expect(h.update()).To(Equal(again(why)))
			Expect(h.calls).To(BeEmpty())
		})

		It("Should show it with no cause after another update", func(ctx SpecContext) {
			show(done)
			Expect(updater.New(h.cfg).Release(ctx, "0.61.0", false)).To(refusal)
			Expect(h.update()).
				To(Equal(again("The update to Core 0.61.0 failed before.")))
		})

		It("Should not hide an update that waits", func(ctx SpecContext) {
			other := waiting
			other.To = new("0.62.0")
			show(other)
			Expect(updater.New(h.cfg).Release(ctx, "0.61.0", false)).To(refusal)
			Expect(h.update()).To(HaveValue(Equal(other)))
		})

		It("Should not refuse a version after a failed download", func(
			ctx SpecContext,
		) {
			Expect(updater.New(h.cfg).Release(ctx, "0.63.0", false)).
				To(MatchError(HavePrefix("Core 0.63.0 has no signed release file")))
			Expect(h.update()).To(HaveValue(And(
				HaveField("Phase", installation.UpdatePhaseFailed),
				HaveField("Refused", false),
			)))
		})

		It("Should update to it after a retry", func(ctx SpecContext) {
			show(*refused(why))
			Expect(updater.New(h.cfg).Retry(h.open)).To(Succeed())
			Expect(h.update()).To(BeNil())
			Expect(h.out.String()).To(HaveSuffix(
				"Core 0.61.0 updates the data again at its next start.\n",
			))
			Expect(from(ctx, false)).To(Succeed())
			Expect(h.update()).To(HaveValue(Equal(done)))
		})

		It("Should keep an update that waits on a retry", func() {
			show(waiting)
			Expect(updater.New(h.cfg).Retry(h.open)).To(Succeed())
			Expect(h.update()).To(HaveValue(Equal(waiting)))
			Expect(updater.New(h.cfg).Retry(h.open)).
				To(MatchError("there is no failed update to retry"))
		})
	})

	It("Should show no refusal of a request from a person", func(ctx SpecContext) {
		Expect(updater.New(h.cfg).Release(ctx, "0.59.0", false)).
			To(MatchError(HavePrefix("Core 0.59.0 is older than the installed Core")))
		Expect(updater.New(h.cfg).Release(ctx, "0.60.0", false)).To(Succeed())
		Expect(h.update()).To(BeNil())
	})

	It("Should not hand over an update when none waits", func(ctx SpecContext) {
		Expect(updater.New(h.cfg).HandOver(ctx, func() error { return errDisk })).
			To(MatchError(updater.ErrNotWaiting))
	})

	It("Should not cancel an update that is done", func(ctx SpecContext) {
		Expect(from(ctx, false)).To(Succeed())
		Expect(updater.New(h.cfg).Cancel()).To(MatchError(updater.ErrNotWaiting))
		Expect(h.update()).To(HaveValue(Equal(done)))
	})
})
