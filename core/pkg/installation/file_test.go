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
	"encoding/json/v2"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Files", func() {
	var dir string
	BeforeEach(func() { dir = filepath.Join(GinkgoT().TempDir(), "synnax", "state") })

	put := func(name, content string) {
		GinkgoHelper()
		// A write makes the folder one that a read trusts.
		if _, err := os.Stat(dir); err != nil {
			Expect(installation.WriteHold(dir, installation.Hold{
				StartType: installation.StartTypeAutomatic,
			})).To(Succeed())
			Expect(installation.RemoveHold(dir)).To(Succeed())
		}
		root := MustSucceed(os.OpenRoot(dir))
		Expect(root.WriteFile(name, []byte(content), 0o644)).To(Succeed())
		Expect(root.Close()).To(Succeed())
	}

	Describe("ReadState", func() {
		It("Should return nil when no Core wrote a state", func() {
			Expect(installation.ReadState(dir)).To(BeNil())
		})

		It("Should ignore a field that it does not know", func() {
			put("core.json", `{
				"version": "0.70.0", "phase": "running", "step": "driver",
				"process": 12, "addresses": [], "activities": [], "first_password": true
			}`)
			state := MustSucceed(installation.ReadState(dir))
			Expect(state.Version).To(Equal("0.70.0"))
			Expect(state.Process).To(BeEquivalentTo(12))
		})

		DescribeTable("Should keep the form that the management tool reads",
			func(name string) {
				sample := readSample(name)
				put("core.json", string(sample))
				state := MustSucceed(installation.ReadState(dir))
				Expect(json.Marshal(state)).To(MatchJSON(sample))
			},
			Entry("a Core that serves", "state.json"),
			Entry("a Core that failed", "state_failed.json"),
		)

		It("Should fail on a file that is not JSON", func() {
			put("core.json", "{")
			Expect(installation.ReadState(dir)).Error().To(MatchError(HavePrefix(
				"failed to read %s: ", filepath.Join(dir, "core.json"),
			)))
		})

		It("Should fail on a phase that it does not know", func() {
			put("core.json", `{"phase": "paused", "step": "driver"}`)
			Expect(installation.ReadState(dir)).Error().
				To(MatchError(validate.ErrValidation))
		})
	})

	Describe("WriteConsoleUpdates", func() {
		It("Should change the last state of a Core that does not run", func() {
			put("core.json", string(readSample("state_failed.json")))
			before := MustSucceed(installation.ReadState(dir))
			Expect(before.ConsoleUpdates).To(BeFalse())
			Expect(installation.WriteConsoleUpdates(dir, true)).To(Succeed())
			before.ConsoleUpdates = true
			Expect(installation.ReadState(dir)).To(Equal(before))
		})

		It("Should leave the state of a Core that runs to that Core", func() {
			r := MustSucceed(installation.OpenReporter(
				installation.ReporterConfig{Dir: dir, Version: "0.63.0"},
			))
			DeferCleanup(func() { r.Close(nil) })
			Expect(installation.WriteConsoleUpdates(dir, true)).To(Succeed())
			Expect(installation.ReadState(dir)).
				To(HaveField("ConsoleUpdates", BeFalse()))
		})

		It("Should write no state when no Core wrote one", func() {
			Expect(installation.WriteConsoleUpdates(dir, true)).To(Succeed())
			Expect(installation.ReadState(dir)).To(BeNil())
		})

		It("Should fail on a state that it cannot read", func() {
			put("core.json", "{")
			Expect(installation.WriteConsoleUpdates(dir, true)).
				To(MatchError(HavePrefix("failed to read ")))
		})
	})

	Describe("RemoveSetup", func() {
		It("Should change the last state of a Core that does not run", func() {
			put("core.json", string(readSample("state_failed.json")))
			before := MustSucceed(installation.ReadState(dir))
			before.Setup = &installation.Setup{Username: "synnax", Shared: true}
			put("core.json", string(MustSucceed(json.Marshal(before))))
			Expect(installation.RemoveSetup(dir)).To(Succeed())
			before.Setup = nil
			Expect(installation.ReadState(dir)).To(Equal(before))
		})

		It("Should leave the state of a Core that runs to that Core", func() {
			r := MustSucceed(installation.OpenReporter(
				installation.ReporterConfig{
					Dir:      dir,
					Version:  "0.63.0",
					Interval: time.Millisecond,
				},
			))
			DeferCleanup(func() { r.Close(nil) })
			left := &installation.Setup{Username: "synnax"}
			r.Setup(left)
			Eventually(installation.ReadState).WithArguments(dir).
				Should(HaveField("Setup", left))
			Expect(installation.RemoveSetup(dir)).To(Succeed())
			Expect(installation.ReadState(dir)).To(HaveField("Setup", left))
		})
	})

	Describe("Hold", func() {
		hold := installation.Hold{
			User:      "ada",
			Created:   telem.NewTimeStamp(time.Unix(1766500000, 0)),
			StartType: installation.StartTypeDelayed,
		}

		It("Should keep a hold until its removal", func() {
			Expect(installation.ReadHold(dir)).To(BeNil())
			Expect(installation.WriteHold(dir, hold)).To(Succeed())
			Expect(installation.ReadHold(dir)).To(HaveValue(Equal(hold)))
			Expect(installation.RemoveHold(dir)).To(Succeed())
			Expect(installation.ReadHold(dir)).To(BeNil())
		})

		It("Should replace a hold, and a temporary file that a crash left", func() {
			Expect(installation.WriteHold(dir, hold)).To(Succeed())
			put("hold.json.tmp", "{")
			next := hold
			next.User = "grace"
			Expect(installation.WriteHold(dir, next)).To(Succeed())
			Expect(installation.ReadHold(dir)).To(HaveValue(Equal(next)))
			entries := MustSucceed(os.ReadDir(dir))
			Expect(entries).To(HaveLen(1))
			Expect(entries[0].Name()).To(Equal("hold.json"))
		})

		It("Should read a hold while writes replace it", func() {
			Expect(installation.WriteHold(dir, hold)).To(Succeed())
			done := make(chan struct{})
			go func() {
				defer GinkgoRecover()
				defer close(done)
				for range 30 {
					// Windows can refuse a write while a read has the file open.
					Eventually(installation.WriteHold).WithArguments(dir, hold).
						Should(Succeed())
				}
			}()
			for writing := true; writing; {
				select {
				case <-done:
					writing = false
				default:
					Expect(installation.ReadHold(dir)).Error().ToNot(HaveOccurred())
				}
			}
		})

		It("Should reject a hold with no start type", func() {
			Expect(installation.WriteHold(dir, installation.Hold{User: "ada"})).
				To(MatchError(validate.ErrValidation))
			Expect(dir).ToNot(BeADirectory())
		})

		It("Should remove nothing when there is no hold", func() {
			Expect(installation.RemoveHold(dir)).To(Succeed())
		})
	})

	Describe("Update", func() {
		update := installation.Update{
			From:     "0.63.0",
			To:       new("0.64.0"),
			Phase:    installation.UpdatePhaseRunning,
			Step:     installation.UpdateStepStop,
			WhenIdle: true,
		}

		It("Should keep an update", func() {
			Expect(installation.ReadUpdate(dir)).To(BeNil())
			before := telem.NewTimeStamp(time.Now())
			Expect(installation.WriteUpdate(dir, update)).To(Succeed())
			read := *MustSucceed(installation.ReadUpdate(dir))
			Expect(read.Process).To(BeEquivalentTo(os.Getpid()))
			Expect(read.Updated).To(BeNumerically(">=", before))
			want := update
			want.Process, want.Started, want.Updated = read.Process, read.Started,
				read.Updated
			Expect(read).To(Equal(want))
		})

		It("Should replace the last update", func() {
			Expect(installation.WriteUpdate(dir, update)).To(Succeed())
			next := update
			next.Phase, next.Error = installation.UpdatePhaseFailed, new("disk full")
			Expect(installation.WriteUpdate(dir, next)).To(Succeed())
			Expect(MustSucceed(installation.ReadUpdate(dir)).Error).
				To(HaveValue(Equal("disk full")))
		})

		DescribeTable("Should keep the form that the management tool reads",
			func(name string) {
				sample := readSample(name)
				put("update.json", string(sample))
				read := MustSucceed(installation.ReadUpdate(dir))
				Expect(json.Marshal(read)).To(MatchJSON(sample))
			},
			Entry("an update that goes on", "update.json"),
			Entry("an update that the Core refuses", "update_refused.json"),
		)

		It("Should find no update in a new folder", func() {
			Expect(installation.CheckUpdate(dir)).To(Succeed())
		})

		DescribeTable("Should find an update that goes on",
			func(phase installation.UpdatePhase, matcher types.GomegaMatcher) {
				working := update
				working.Phase = phase
				Expect(installation.WriteUpdate(dir, working)).To(Succeed())
				Expect(installation.CheckUpdate(dir)).To(matcher)
			},
			Entry("one that waits", installation.UpdatePhaseWaiting, Succeed()),
			Entry("one that works", installation.UpdatePhaseRunning, MatchError(
				"an update or an undo of the Core is in progress",
			)),
			Entry("one that is done", installation.UpdatePhaseDone, Succeed()),
			Entry("one that failed", installation.UpdatePhaseFailed, Succeed()),
		)

		It("Should not count an updater that ended", func() {
			put("update.json", string(readSample("update.json")))
			Expect(installation.CheckUpdate(dir)).To(Succeed())
		})

		It("Should reject an update with no phase", func() {
			Expect(installation.WriteUpdate(dir, installation.Update{
				Step: installation.UpdateStepStop,
			})).To(MatchError(validate.ErrValidation))
			Expect(dir).ToNot(BeADirectory())
		})

		It("Should fail on a step that it does not know", func() {
			put("update.json", `{"phase": "running", "step": "verify"}`)
			Expect(installation.ReadUpdate(dir)).Error().
				To(MatchError(validate.ErrValidation))
		})
	})
})
