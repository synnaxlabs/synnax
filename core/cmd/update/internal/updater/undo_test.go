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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/update/internal/updater"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/storage"
	versiontest "github.com/synnaxlabs/synnax/pkg/version/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
)

var _ = Describe("Undo", func() {
	var h *host
	// After an update from 0.60.0 to 0.61.0.
	BeforeEach(func() {
		h = newHost()
		Expect(os.Rename(h.cfg.Installation.Binary, h.cfg.Installation.Old())).
			To(Succeed())
		Expect(os.Rename(h.next, h.cfg.Installation.Binary)).To(Succeed())
		h.put("VERSION", "0.61.0")
		h.backUp()
	})

	undo := func(ctx context.Context) error {
		return updater.New(h.cfg).Undo(ctx, updater.Undo{Open: h.open})
	}
	record := func(
		phase installation.UpdatePhase,
		step installation.UpdateStep,
	) installation.Update {
		return installation.Update{
			From:  "0.61.0",
			To:    new("0.60.0"),
			Phase: phase,
			Step:  step,
			Undo:  true,
		}
	}

	It("Should stop the Core, put the old one back, and start it",
		func(ctx SpecContext) {
			Expect(undo(ctx)).To(Succeed())
			Expect(h.calls).To(Equal([]string{
				"stop 0.61.0", "stop 0.60.0", "start 0.60.0", "finish 0.60.0 0.60.0",
			}))
			Expect(h.seen).To(Equal([]installation.Update{
				record(installation.UpdatePhaseRunning, installation.UpdateStepStop),
				record(installation.UpdatePhaseRunning, installation.UpdateStepInstall),
				record(installation.UpdatePhaseRunning, installation.UpdateStepStart),
				record(installation.UpdatePhaseDone, installation.UpdateStepStart),
			}))
			Expect(h.dataVersion()).To(Equal("0.60.0"))
			Expect(installed(h.cfg.Installation.Old())).To(Equal("0.61.0"))
			Expect(h.out.String()).To(HaveSuffix("Went back to Core 0.60.0.\n"))
		})

	It("Should put back the binary when the Core undid the update itself",
		func(ctx SpecContext) {
			h.put("VERSION", "0.60.0")
			Expect(undo(ctx)).To(Succeed())
			Expect(h.installed()).To(Equal("0.60.0"))
			Expect(h.out.String()).
				To(ContainSubstring("The Core already undid the update.\n"))
		})

	It("Should replace a binary that does not run", func(ctx SpecContext) {
		h.cfg.Stop = func() error { return nil }
		Expect(os.WriteFile(h.cfg.Installation.Binary, []byte("broken"), 0o755)).
			To(Succeed())
		Expect(undo(ctx)).To(Succeed())
		Expect(h.installed()).To(Equal("0.60.0"))
		Expect(h.out.String()).To(HavePrefix("Warning: failed to run "))
	})

	It("Should start the Core again when it did not stop", func(ctx SpecContext) {
		h.stopErrs = []error{errStop}
		Expect(undo(ctx)).To(MatchError(errStop))
		Expect(h.calls).To(Equal([]string{"stop 0.61.0", "start 0.61.0"}))
		Expect(h.dataVersion()).To(Equal("0.61.0"))
	})

	Describe("With nothing to undo", func() {
		// expectRunning checks that the undo did not touch the Core.
		expectRunning := func() {
			GinkgoHelper()
			Expect(h.calls).To(BeEmpty())
			Expect(h.update()).To(BeNil())
			Expect(h.installed()).To(Equal("0.61.0"))
		}

		It("Should not stop the Core with no backup", func(ctx SpecContext) {
			Expect(os.RemoveAll(filepath.Join(h.data, "backups"))).To(Succeed())
			Expect(undo(ctx)).
				To(MatchError(HavePrefix("there is no update to undo")))
			expectRunning()
		})

		It("Should not stop the Core for a backup that is not there", func(
			ctx SpecContext,
		) {
			Expect(updater.New(h.cfg).Undo(ctx, updater.Undo{
				Open:   h.open,
				Backup: "0000000009-0.50.0",
			})).To(And(
				MatchError(query.ErrNotFound),
				MatchError(HavePrefix("failed to restore backup 0000000009-0.50.0: ")),
			))
			expectRunning()
		})

		It("Should not stop the Core when the update is undone already", func(
			ctx SpecContext,
		) {
			h.put("VERSION", "0.60.0")
			Expect(os.Remove(h.cfg.Installation.Old())).To(Succeed())
			Expect(errors.Is(undo(ctx), storage.ErrUndone)).To(BeTrue())
			expectRunning()
		})
	})

	It("Should start the Core again when the restore fails", func(ctx SpecContext) {
		looked := false
		err := updater.New(h.cfg).Undo(ctx, updater.Undo{
			Open: func(f func(*storage.Backups) error) error {
				if looked {
					return errDisk
				}
				looked = true
				return h.open(f)
			},
		})
		Expect(err).To(MatchError(errDisk))
		Expect(h.calls).To(Equal([]string{"stop 0.61.0", "start 0.61.0"}))
		update := record(
			installation.UpdatePhaseFailed,
			installation.UpdateStepInstall,
		)
		update.Error = new(err.Error())
		Expect(h.update()).To(HaveValue(Equal(update)))
	})

	It("Should leave the Core stopped when the old binary is gone",
		func(ctx SpecContext) {
			versiontest.WriteBinary(h.cfg.Installation.Old(), "0.59.0")
			Expect(undo(ctx)).To(Succeed())
			Expect(h.calls).To(Equal([]string{"stop 0.61.0"}))
			Expect(h.dataVersion()).To(Equal("0.60.0"))
			Expect(h.out.String()).To(HaveSuffix("Run Core 0.60.0 on the data.\n"))
			update := record(
				installation.UpdatePhaseDone,
				installation.UpdateStepInstall,
			)
			update.To = nil
			Expect(h.update()).To(HaveValue(Equal(update)))
		})

	It("Should leave the Core stopped when its binary stays", func(ctx SpecContext) {
		// No file can replace a folder.
		Expect(
			os.MkdirAll(filepath.Join(h.cfg.Installation.Binary+".swap", "x"), 0o700),
		).
			To(Succeed())
		err := undo(ctx)
		Expect(err).To(MatchError(HavePrefix(
			"failed to put back the binary at " + h.cfg.Installation.Binary + ": ",
		)))
		// The newer Core would update the restored data again.
		Expect(h.calls).To(Equal([]string{"stop 0.61.0"}))
		Expect(h.installed()).To(Equal("0.61.0"))
		Expect(h.dataVersion()).To(Equal("0.60.0"))
		Expect(h.out.String()).To(HaveSuffix("Run Core 0.60.0 on the data.\n"))
		update := record(
			installation.UpdatePhaseFailed,
			installation.UpdateStepInstall,
		)
		update.To, update.Error = nil, new(err.Error())
		Expect(h.update()).To(HaveValue(Equal(update)))
	})

	It("Should replace an update that waits", func(ctx SpecContext) {
		next := h.cfg.Installation.Waiting()
		versiontest.WriteBinary(next, "0.62.0")
		Expect(installation.WriteUpdate(h.cfg.StateDir, installation.Update{
			From:     "0.61.0",
			To:       new("0.62.0"),
			Phase:    installation.UpdatePhaseWaiting,
			Step:     installation.UpdateStepDownload,
			WhenIdle: true,
		})).To(Succeed())
		Expect(undo(ctx)).To(Succeed())
		Expect(h.installed()).To(Equal("0.60.0"))
		Expect(next).ToNot(BeAnExistingFile())
	})

	It("Should say that the old Core did not start", func(ctx SpecContext) {
		h.onStart = []func() error{func() error { return errPort }}
		Expect(undo(ctx)).To(MatchError(
			"Core 0.60.0 is back, but did not start: " + errPort.Error(),
		))
		Expect(h.installed()).To(Equal("0.60.0"))
		// The computer fits the old Core also when the old Core does not start.
		Expect(h.calls).To(HaveExactElements(
			"stop 0.61.0", "stop 0.60.0", "start 0.60.0", "finish 0.60.0 0.60.0",
		))
	})

	It("Should name both causes when the last step fails too", func(ctx SpecContext) {
		h.onStart = []func() error{func() error { return errPort }}
		h.cfg.FinishUndo = func(context.Context, io.Writer, string) error {
			return errors.New("access is denied")
		}
		Expect(undo(ctx)).To(MatchError(And(
			ContainSubstring("failed to remove the management tool: access is denied"),
			ContainSubstring(errPort.Error()),
		)))
	})

	Describe("That loses telemetry", func() {
		BeforeEach(func() { h.convert() })

		It("Should ask before the stop", func(ctx SpecContext) {
			stopped := errors.New("stopped the undo")
			Expect(updater.New(h.cfg).Undo(ctx, updater.Undo{
				Open:    h.open,
				Confirm: func() error { return stopped },
			})).To(MatchError(stopped))
			Expect(h.calls).To(BeEmpty())
			Expect(h.dataVersion()).To(Equal("0.61.0"))
			Expect(h.update()).To(BeNil())
		})

		It("Should go on after a yes", func(ctx SpecContext) {
			Expect(updater.New(h.cfg).Undo(ctx, updater.Undo{
				Open:    h.open,
				Confirm: func() error { return nil },
			})).To(Succeed())
			Expect(h.dataVersion()).To(Equal("0.60.0"))
		})
	})

	It("Should not touch a service with no service", func(ctx SpecContext) {
		h.cfg.Installation.Data, h.cfg.StateDir = "", ""
		Expect(undo(ctx)).To(Succeed())
		Expect(h.calls).To(BeEmpty())
		Expect(h.installed()).To(Equal("0.60.0"))
		Expect(h.out.String()).To(HaveSuffix(
			"Put back Core 0.60.0 at " + h.cfg.Installation.Binary +
				". Start the Core.\n",
		))
	})
})
