// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package driver_test

import (
	"context"
	"sync"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/testutil/hookkv"
	"github.com/synnaxlabs/x/validate"
)

type statusCall = func(context.Context, *driver.StatusHandler) error

func replyFirst(ctx context.Context, h *driver.StatusHandler) error {
	return h.Reply(
		ctx,
		"cmd-1",
		status.VariantSuccess,
		"Command executed successfully",
		"",
		msgpack.EncodedJSON{"attempts": 3.0},
	)
}

func ackFirst(ctx context.Context, h *driver.StatusHandler) error {
	return h.Ack(ctx, "cmd-1", true)
}

func sendFirst(ctx context.Context, h *driver.StatusHandler) error {
	return h.Send(ctx, "cmd-1", status.VariantSuccess, true, "Started task", "")
}

func stopSecond(ctx context.Context, h *driver.StatusHandler) error {
	return h.Send(ctx, "cmd-2", status.VariantSuccess, false, "Stopped task", "")
}

func warnSecond(ctx context.Context, h *driver.StatusHandler) error {
	return h.Warn(ctx, driver.Warning{
		Message:     "Connection lost",
		Description: "The broker closed the connection.",
	})
}

var _ = Describe("StatusHandler", func() {
	var (
		t       task.Task
		handler *driver.StatusHandler
	)

	BeforeEach(func(ctx SpecContext) {
		t = task.Task{
			Key:        uuid.New(),
			Name:       "handler-test",
			Type:       "mock",
			ConfigHash: "hash-1",
			Rack:       new(rack.Key(7)),
		}
		createTask(ctx, t)
		handler = driver.NewStatusHandler(db, statusSvc, t)
	})

	// setUnreadable stores a status owned by t whose details are not task details, so
	// the handler fails to read it back and every write fails.
	setUnreadable := func(ctx SpecContext) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return statusSvc.NewWriter(tx).Set(ctx, &status.Status[string]{
				Owner:   new(t.ResourceID()),
				Name:    t.Name,
				Time:    telem.Now(),
				Variant: status.VariantInfo,
				Details: "not task details",
			})
		})).To(Succeed())
	}

	deleteStored := func(ctx SpecContext) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return statusSvc.NewWriter(tx).DeleteOwned(ctx, t.ResourceID())
		})).To(Succeed())
	}

	retrieve := func(ctx SpecContext) task.Status {
		GinkgoHelper()
		var stat task.Status
		Expect(statusSvc.NewRetrieve[task.StatusDetails]().
			Where(status.MatchOwners[task.StatusDetails](t.ResourceID())).
			Entry(&stat).Exec(ctx, db)).To(Succeed())
		return stat
	}

	Describe("Send", func() {
		It("should write the transition with the task's facts", func(ctx SpecContext) {
			Expect(handler.Send(
				ctx,
				"cmd-1",
				status.VariantSuccess,
				true,
				"Started task",
				"",
			)).To(Succeed())
			stat := retrieve(ctx)
			Expect(stat.Name).To(Equal("handler-test"))
			Expect(stat.Variant).To(Equal(status.VariantSuccess))
			Expect(stat.Message).To(Equal("Started task"))
			Expect(stat.Details.Cmd).To(Equal("cmd-1"))
			Expect(stat.Details.Running).To(BeTrue())
			Expect(stat.Details.ConfigHash).To(Equal("hash-1"))
			Expect(stat.Details.Rack).To(HaveValue(BeEquivalentTo(7)))
		})

		It("should clear the description a prior warning set", func(ctx SpecContext) {
			Expect(
				handler.Warn(
					ctx,
					driver.Warning{Message: "Node failed", Description: "details"},
				),
			).
				To(Succeed())
			Expect(handler.Send(
				ctx,
				"cmd-2",
				status.VariantSuccess,
				false,
				"Stopped task",
				"",
			)).To(Succeed())
			stat := retrieve(ctx)
			Expect(stat.Description).To(BeEmpty())
			Expect(stat.Variant).To(Equal(status.VariantSuccess))
		})

		It("should clear the data of a prior warning", func(ctx SpecContext) {
			Expect(handler.Warn(ctx, driver.Warning{
				Message: "Skipped 1 of 1 record",
				Data:    msgpack.EncodedJSON{"stats": "old"},
			})).To(Succeed())
			Expect(handler.Send(
				ctx, "cmd-2", status.VariantSuccess, false, "Stopped task", "",
			)).To(Succeed())
			Expect(retrieve(ctx).Details.Data).To(BeEmpty())
		})

		It("should write the description it is given", func(ctx SpecContext) {
			Expect(handler.Send(
				ctx,
				"cmd-3",
				status.VariantError,
				false,
				"Failed to start task",
				"The device is unreachable.",
			)).To(Succeed())
			stat := retrieve(ctx)
			Expect(stat.Message).To(Equal("Failed to start task"))
			Expect(stat.Description).To(Equal("The device is unreachable."))
		})

		It("should keep the name the task was renamed to", func(ctx SpecContext) {
			Expect(handler.Send(
				ctx,
				"cmd-1",
				status.VariantSuccess,
				true,
				"Started task",
				"",
			)).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return statusSvc.NewWriter(tx).
					RenameOwned(ctx, t.ResourceID(), "renamed")
			})).
				To(Succeed())
			Expect(handler.Ack(ctx, "cmd-2", true)).To(Succeed())
			Expect(retrieve(ctx).Name).To(Equal("renamed"))
		})
	})

	Describe("Warn", func() {
		It("should keep the running state and carry the description",
			func(ctx SpecContext) {
				Expect(handler.Send(
					ctx,
					"cmd-1",
					status.VariantSuccess,
					true,
					"Started task",
					"",
				)).To(Succeed())
				Expect(
					handler.Warn(
						ctx,
						driver.Warning{
							Message:     "Node failed",
							Description: "div by zero",
						},
					),
				).
					To(Succeed())
				stat := retrieve(ctx)
				Expect(stat.Variant).To(Equal(status.VariantWarning))
				Expect(stat.Message).To(Equal("Node failed"))
				Expect(stat.Description).To(Equal("div by zero"))
				Expect(stat.Details.Running).To(BeTrue())
				Expect(stat.Details.Cmd).To(Equal(driver.NoCommand))
			},
		)
	})

	Describe("Warn deduplication", func() {
		It("should write nothing for a warning equal to the active one",
			func(ctx SpecContext) {
				Expect(
					handler.Warn(
						ctx,
						driver.Warning{
							Message:     "Broker unreachable",
							Description: "dial timeout",
						},
					),
				).
					To(Succeed())
				first := retrieve(ctx).Time
				Expect(
					handler.Warn(
						ctx,
						driver.Warning{
							Message:     "Broker unreachable",
							Description: "dial timeout",
						},
					),
				).
					To(Succeed())
				Expect(retrieve(ctx).Time).To(Equal(first))
			},
		)
		It(
			"should write a warning again after its write failed",
			func(ctx SpecContext) {
				setUnreadable(ctx)
				Expect(
					handler.Warn(
						ctx,
						driver.Warning{
							Message:     "Broker unreachable",
							Description: "dial timeout",
						},
					),
				).
					To(MatchError(ContainSubstring("failed to decode")))
				deleteStored(ctx)
				Expect(
					handler.Warn(
						ctx,
						driver.Warning{
							Message:     "Broker unreachable",
							Description: "dial timeout",
						},
					),
				).
					To(Succeed())
				stat := retrieve(ctx)
				Expect(stat.Variant).To(Equal(status.VariantWarning))
				Expect(stat.Message).To(Equal("Broker unreachable"))
				Expect(stat.Description).To(Equal("dial timeout"))
			},
		)
		It("should write a warning whose description changed", func(ctx SpecContext) {
			Expect(
				handler.Warn(
					ctx,
					driver.Warning{
						Message:     "Broker unreachable",
						Description: "dial timeout",
					},
				),
			).
				To(Succeed())
			Expect(
				handler.Warn(
					ctx,
					driver.Warning{
						Message:     "Broker unreachable",
						Description: "refused",
					},
				),
			).To(Succeed())
			Expect(retrieve(ctx).Description).To(Equal("refused"))
		})
	})

	Describe("SetBackground", func() {
		blocked := driver.Warning{
			Message:     "Writes blocked",
			Description: "Schematic 1 controls valve.",
		}
		nodeFailed := driver.Warning{Message: "Node failed", Description: "div by zero"}

		BeforeEach(func(ctx SpecContext) {
			Expect(handler.Send(
				ctx, "cmd-1", status.VariantSuccess, true, "Started task", "",
			)).To(Succeed())
		})

		It(
			"Should show over a running status until it is cleared",
			func(ctx SpecContext) {
				Expect(
					handler.SetBackground(ctx, driver.BackgroundGaps, blocked),
				).To(Succeed())
				stat := retrieve(ctx)
				Expect(stat.Variant).To(Equal(status.VariantWarning))
				Expect(stat.Message).To(Equal("Writes blocked"))
				Expect(stat.Details.Running).To(BeTrue())
				Expect(stat.Details.Cmd).To(Equal(driver.NoCommand))
				Expect(
					handler.SetBackground(ctx, driver.BackgroundGaps, driver.Warning{}),
				).To(Succeed())
				stat = retrieve(ctx)
				Expect(stat.Variant).To(Equal(status.VariantSuccess))
				Expect(stat.Message).To(Equal("Started task"))
			},
		)

		It("Should show the first source that has a warning", func(ctx SpecContext) {
			lossy := driver.Warning{Message: "Scaled values lose their fraction"}
			set := func(source driver.Background, w driver.Warning) string {
				GinkgoHelper()
				Expect(handler.SetBackground(ctx, source, w)).To(Succeed())
				return retrieve(ctx).Message
			}
			Expect(set(driver.BackgroundScaling, lossy)).To(Equal(lossy.Message))
			Expect(set(driver.BackgroundBlockedWrites, blocked)).
				To(Equal(blocked.Message))
			Expect(set(driver.BackgroundScaling, driver.Warning{})).
				To(Equal(blocked.Message))
			Expect(set(driver.BackgroundScaling, lossy)).To(Equal(blocked.Message))
			Expect(set(driver.BackgroundBlockedWrites, driver.Warning{})).
				To(Equal(lossy.Message))
			Expect(set(driver.BackgroundScaling, driver.Warning{})).
				To(Equal("Started task"))
		})

		It("Should keep the text of a running status for when it clears",
			func(ctx SpecContext) {
				Expect(
					handler.SetBackground(ctx, driver.BackgroundGaps, blocked),
				).To(Succeed())
				Expect(handler.SendRunning(ctx, "Idle", "", nil)).To(Succeed())
				Expect(retrieve(ctx).Message).To(Equal("Writes blocked"))
				Expect(
					handler.SetBackground(ctx, driver.BackgroundGaps, driver.Warning{}),
				).To(Succeed())
				Expect(retrieve(ctx).Message).To(Equal("Idle"))
			},
		)

		It("Should not replace an error", func(ctx SpecContext) {
			Expect(handler.Send(
				ctx,
				driver.NoCommand,
				status.VariantError,
				false,
				"Program ran too long",
				"",
			)).To(Succeed())
			Expect(
				handler.SetBackground(ctx, driver.BackgroundGaps, blocked),
			).To(Succeed())
			stat := retrieve(ctx)
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(stat.Message).To(Equal("Program ran too long"))
		})

		It("Should keep a warning of the task through a set and a clear",
			func(ctx SpecContext) {
				Expect(handler.Warn(ctx, nodeFailed)).To(Succeed())
				Expect(
					handler.SetBackground(ctx, driver.BackgroundGaps, blocked),
				).To(Succeed())
				Expect(retrieve(ctx).Message).To(Equal("Node failed"))
				Expect(
					handler.SetBackground(ctx, driver.BackgroundGaps, driver.Warning{}),
				).To(Succeed())
				stat := retrieve(ctx)
				Expect(stat.Variant).To(Equal(status.VariantWarning))
				Expect(stat.Message).To(Equal("Node failed"))
			},
		)

		It("Should hide under a warning of the task", func(ctx SpecContext) {
			Expect(
				handler.SetBackground(ctx, driver.BackgroundGaps, blocked),
			).To(Succeed())
			Expect(handler.Warn(ctx, nodeFailed)).To(Succeed())
			stat := retrieve(ctx)
			Expect(stat.Variant).To(Equal(status.VariantWarning))
			Expect(stat.Message).To(Equal("Node failed"))
		})

		It("Should clear when the task stops", func(ctx SpecContext) {
			Expect(
				handler.SetBackground(ctx, driver.BackgroundGaps, blocked),
			).To(Succeed())
			Expect(handler.Send(
				ctx, "cmd-2", status.VariantSuccess, false, "Stopped task", "",
			)).To(Succeed())
			Expect(handler.Send(
				ctx, "cmd-3", status.VariantSuccess, true, "Started task", "",
			)).To(Succeed())
			stat := retrieve(ctx)
			Expect(stat.Variant).To(Equal(status.VariantSuccess))
			Expect(stat.Message).To(Equal("Started task"))
		})

		It(
			"Should write the warning again after its write failed",
			func(ctx SpecContext) {
				setUnreadable(ctx)
				Expect(handler.SetBackground(ctx, driver.BackgroundGaps, blocked)).
					To(MatchError(ContainSubstring("failed to decode")))
				deleteStored(ctx)
				Expect(
					handler.SetBackground(ctx, driver.BackgroundGaps, blocked),
				).To(Succeed())
				Expect(retrieve(ctx).Message).To(Equal("Writes blocked"))
			},
		)
	})

	Describe("SendRunning", func() {
		data := msgpack.EncodedJSON{"scopes": []any{}}

		It(
			"should write the text and data of a running instance",
			func(ctx SpecContext) {
				Expect(handler.Send(
					ctx, "cmd-1", status.VariantSuccess, true, "Started task", "",
				)).To(Succeed())
				Expect(handler.SendRunning(ctx, "Idle", "waits", data)).To(Succeed())
				stat := retrieve(ctx)
				Expect(stat.Variant).To(Equal(status.VariantSuccess))
				Expect(stat.Message).To(Equal("Idle"))
				Expect(stat.Description).To(Equal("waits"))
				Expect(stat.Details.Running).To(BeTrue())
				Expect(stat.Details.Cmd).To(Equal(driver.NoCommand))
				Expect(stat.Details.Data).To(HaveKey("scopes"))
			},
		)

		It(
			"should keep an active warning and take only the data",
			func(ctx SpecContext) {
				Expect(handler.Send(
					ctx, "cmd-1", status.VariantSuccess, true, "Started task", "",
				)).To(Succeed())
				Expect(handler.Warn(ctx, driver.Warning{Message: "Node failed"})).
					To(Succeed())
				Expect(handler.SendRunning(ctx, "Idle", "", data)).To(Succeed())
				stat := retrieve(ctx)
				Expect(stat.Variant).To(Equal(status.VariantWarning))
				Expect(stat.Message).To(Equal("Node failed"))
				Expect(stat.Details.Data).To(HaveKey("scopes"))
			},
		)

		DescribeTable("should write nothing",
			func(ctx SpecContext, variant status.Variant, running bool) {
				Expect(handler.Send(
					ctx, "cmd-1", variant, running, "Before", "",
				)).To(Succeed())
				Expect(handler.SendRunning(ctx, "Idle", "", data)).To(Succeed())
				stat := retrieve(ctx)
				Expect(stat.Message).To(Equal("Before"))
				Expect(stat.Details.Data).To(BeNil())
			},
			Entry("when the instance does not run", status.VariantSuccess, false),
			Entry("when the instance reports an error", status.VariantError, true),
		)

		It(
			"should leave the status as it was after a failed write",
			func(ctx SpecContext) {
				Expect(handler.Send(
					ctx, "cmd-1", status.VariantSuccess, true, "Started task", "",
				)).To(Succeed())
				setUnreadable(ctx)
				Expect(handler.SendRunning(ctx, "Idle", "", data)).
					To(MatchError(ContainSubstring("failed to decode")))
				deleteStored(ctx)
				Expect(handler.Ack(ctx, "cmd-2", true)).To(Succeed())
				Expect(retrieve(ctx).Message).To(Equal("Started task"))
			},
		)
	})

	Describe("SendState", func() {
		data := msgpack.EncodedJSON{"last": 7.0}

		DescribeTable(
			"should replace the active status",
			func(ctx SpecContext, before, variant status.Variant) {
				Expect(handler.Send(
					ctx, "cmd-1", before, true, "Before", "outage",
				)).To(Succeed())
				Expect(handler.SendState(ctx, variant, "Now", "why", data)).
					To(Succeed())
				stat := retrieve(ctx)
				Expect(stat.Variant).To(Equal(variant))
				Expect(stat.Message).To(Equal("Now"))
				Expect(stat.Description).To(Equal("why"))
				Expect(stat.Details.Running).To(BeTrue())
				Expect(stat.Details.Cmd).To(Equal(driver.NoCommand))
				Expect(stat.Details.Data).To(Equal(data))
			},
			Entry(
				"an error with a success",
				status.VariantError,
				status.VariantSuccess,
			),
			Entry("a warning with a success",
				status.VariantWarning, status.VariantSuccess),
			Entry(
				"a success with an error",
				status.VariantSuccess,
				status.VariantError,
			),
			Entry(
				"an error with a warning",
				status.VariantError,
				status.VariantWarning,
			),
		)

		It(
			"should write nothing when the instance does not run",
			func(ctx SpecContext) {
				Expect(handler.Send(
					ctx, "cmd-1", status.VariantSuccess, false, "Stopped task", "",
				)).To(Succeed())
				Expect(handler.SendState(
					ctx, status.VariantError, "Now", "", data,
				)).To(Succeed())
				Expect(retrieve(ctx).Message).To(Equal("Stopped task"))
			},
		)

		It("should write the same state only once", func(ctx SpecContext) {
			Expect(handler.Send(
				ctx, "cmd-1", status.VariantSuccess, true, "Started task", "",
			)).To(Succeed())
			Expect(handler.SendState(
				ctx, status.VariantError, "Now", "why", data,
			)).To(Succeed())
			first := retrieve(ctx).Time
			Expect(handler.SendState(
				ctx,
				status.VariantError,
				"Now",
				"why",
				msgpack.EncodedJSON{"last": 7.0},
			)).To(Succeed())
			Expect(retrieve(ctx).Time).To(Equal(first))
			Expect(handler.SendState(
				ctx,
				status.VariantError,
				"Now",
				"why",
				msgpack.EncodedJSON{"last": 8.0},
			)).To(Succeed())
			Expect(retrieve(ctx).Time).To(BeNumerically(">", first))
		})

		It(
			"should leave the status as it was after a failed write",
			func(ctx SpecContext) {
				Expect(handler.Send(
					ctx, "cmd-1", status.VariantError, true, "Before", "",
				)).To(Succeed())
				setUnreadable(ctx)
				Expect(handler.SendState(ctx, status.VariantSuccess, "Now", "", data)).
					To(MatchError(ContainSubstring("failed to decode")))
				deleteStored(ctx)
				Expect(handler.Ack(ctx, "cmd-2", true)).To(Succeed())
				Expect(retrieve(ctx).Message).To(Equal("Before"))
			},
		)
	})

	Describe("Ack", func() {
		It("should attribute the current status to the command unchanged",
			func(ctx SpecContext) {
				Expect(
					handler.Warn(
						ctx,
						driver.Warning{
							Message:     "Task degraded",
							Description: "sensor offline",
						},
					),
				).
					To(Succeed())
				Expect(handler.Ack(ctx, "cmd-3", true)).To(Succeed())
				stat := retrieve(ctx)
				Expect(stat.Details.Cmd).To(Equal("cmd-3"))
				// The answer is the task's real state, not a synthesized success.
				Expect(stat.Variant).To(Equal(status.VariantWarning))
				Expect(stat.Message).To(Equal("Task degraded"))
				Expect(stat.Description).To(Equal("sensor offline"))
				Expect(stat.Details.Running).To(BeTrue())
			},
		)

		It("should correct facts another writer left stale", func(ctx SpecContext) {
			// The core blanks these for every task on a rack it thinks is
			// unreachable, without stopping the live instance.
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return statusSvc.NewWriter(tx).Set(ctx, &task.Status{
					Owner:   new(t.ResourceID()),
					Name:    t.Name,
					Time:    telem.Now(),
					Variant: status.VariantWarning,
					Message: "Rack unreachable",
					Details: task.StatusDetails{Running: false},
				})
			})).To(Succeed())
			Expect(handler.Ack(ctx, "cmd-4", true)).To(Succeed())
			stat := retrieve(ctx)
			Expect(stat.Details.Running).To(BeTrue())
			Expect(stat.Details.ConfigHash).To(Equal("hash-1"))
			Expect(stat.Details.Rack).To(HaveValue(BeEquivalentTo(7)))
		})

		DescribeTable("should answer with the seeded status before any send",
			func(ctx SpecContext, running bool) {
				Expect(handler.Ack(ctx, "cmd-5", running)).To(Succeed())
				stat := retrieve(ctx)
				Expect(stat.Details.Cmd).To(Equal("cmd-5"))
				Expect(stat.Variant).To(Equal(status.VariantSuccess))
				Expect(stat.Message).To(Equal("Task configured"))
				Expect(stat.Details.Running).To(Equal(running))
			},
			Entry("running", true),
			Entry("stopped", false),
		)
	})

	Describe("Reply", func() {
		It("should answer the command with data and keep the running state",
			func(ctx SpecContext) {
				Expect(handler.Send(
					ctx,
					"cmd-1",
					status.VariantSuccess,
					true,
					"Started task",
					"",
				)).To(Succeed())
				Expect(handler.Reply(
					ctx,
					"cmd-2",
					status.VariantError,
					"Failed to reach broker",
					"connection refused",
					msgpack.EncodedJSON{"attempts": 3.0},
				)).To(Succeed())
				stat := retrieve(ctx)
				Expect(stat.Variant).To(Equal(status.VariantError))
				Expect(stat.Message).To(Equal("Failed to reach broker"))
				Expect(stat.Description).To(Equal("connection refused"))
				Expect(stat.Details.Cmd).To(Equal("cmd-2"))
				Expect(stat.Details.Running).To(BeTrue())
				Expect(stat.Details.Data).To(HaveKeyWithValue("attempts", 3.0))
			},
		)
		It("should not carry the reply into later statuses", func(ctx SpecContext) {
			Expect(handler.Reply(
				ctx,
				"cmd-2",
				status.VariantError,
				"Failed to reach broker",
				"connection refused",
				msgpack.EncodedJSON{"attempts": 3.0},
			)).To(Succeed())
			Expect(handler.Ack(ctx, "cmd-3", false)).To(Succeed())
			stat := retrieve(ctx)
			Expect(stat.Variant).To(Equal(status.VariantSuccess))
			Expect(stat.Message).To(Equal("Task configured"))
			Expect(stat.Description).To(BeEmpty())
			Expect(stat.Details.Data).To(BeEmpty())
		})
	})

	DescribeTable("should store the status of the last transition",
		func(
			ctx SpecContext,
			first, second statusCall,
			variant status.Variant,
			message, cmd string,
			running bool,
		) {
			handler := driver.NewStatusHandler(db, statusSvc, t)
			Expect(handler.Send(
				ctx, "cmd-0", status.VariantSuccess, true, "Started task", "",
			)).To(Succeed())
			// Cleanup opens the gate for a spec that fails before the release below.
			held, gate := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(gate) })
			DeferCleanup(release)
			DeferCleanup(hookedKV.HookKey(
				[]byte(retrieve(ctx).Key),
				hookkv.Hold(held, gate),
			))
			firstDone, secondDone := make(chan error, 1), make(chan error, 1)
			go func() { firstDone <- first(ctx, handler) }()
			Eventually(held).Should(BeClosed())
			go func() { secondDone <- second(ctx, handler) }()
			Consistently(secondDone).ShouldNot(Receive())
			release()
			Eventually(firstDone).Should(Receive(BeNil()))
			Eventually(secondDone).Should(Receive(BeNil()))
			stat := retrieve(ctx)
			Expect(stat.Variant).To(Equal(variant))
			Expect(stat.Message).To(Equal(message))
			Expect(stat.Details.Cmd).To(Equal(cmd))
			Expect(stat.Details.Running).To(Equal(running))
			Expect(stat.Details.Data).To(BeEmpty())
		},
		Entry("when a stop passes a Reply",
			replyFirst, stopSecond,
			status.VariantSuccess, "Stopped task", "cmd-2", false,
		),
		Entry("when a stop passes an Ack",
			ackFirst, stopSecond,
			status.VariantSuccess, "Stopped task", "cmd-2", false,
		),
		Entry("when a warning passes a Send",
			sendFirst, warnSecond,
			status.VariantWarning, "Connection lost", driver.NoCommand, true,
		),
	)

	Describe("ConfigReporter", func() {
		cfgErr := errors.New("bad config")
		reporter := func() driver.ConfigReporter {
			return driver.ConfigReporter{DB: db, Status: statusSvc}
		}
		It("should answer the command with an error status", func(ctx SpecContext) {
			reporter().Report(ctx, t, "cmd-9", cfgErr)
			stat := retrieve(ctx)
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(stat.Message).To(Equal("Failed to configure task"))
			Expect(stat.Description).To(Equal("bad config"))
			Expect(stat.Details.Cmd).To(Equal("cmd-9"))
			Expect(stat.Details.Running).To(BeFalse())
			Expect(stat.Details.ConfigHash).To(BeEmpty())
		})
		It("should describe a validation error with no config path", func(
			ctx SpecContext,
		) {
			err := validate.PathedError(
				validate.Errorf("topic plant/+/x: must not hold the wildcards + or #"),
				"entries", "0",
			)
			reporter().Report(ctx, t, "cmd-9", err)
			Expect(retrieve(ctx).Description).To(Equal(
				"Topic plant/+/x: must not hold the wildcards + or #. Change the " +
					"config, then deploy the task.",
			))
		})
		It("should describe a validation error with no config path when the task "+
			"still runs its last deployed config", func(ctx SpecContext) {
			Expect(sendFirst(ctx, handler)).To(Succeed())
			changed := t
			changed.ConfigHash = "hash-2"
			err := validate.PathedError(
				validate.Errorf("channel 4 does not exist"), "entries", "0",
			)
			reporter().Report(ctx, changed, "cmd-2", err)
			Expect(retrieve(ctx).Description).To(Equal(
				"The task still runs its last deployed config. Channel 4 does not " +
					"exist. Change the config, then deploy the task.",
			))
		})
		It("should describe a Failure with its own description", func(
			ctx SpecContext,
		) {
			reporter().Report(ctx, t, "cmd-9", driver.Failure{
				Message:     "Invalid cluster settings",
				Description: "The cluster has no brokers. Edit the cluster settings.",
			})
			stat := retrieve(ctx)
			Expect(stat.Message).To(Equal("Failed to configure task"))
			Expect(stat.Description).To(Equal(
				"The cluster has no brokers. Edit the cluster settings.",
			))
		})
		It("should write an error status at boot", func(ctx SpecContext) {
			reporter().Report(ctx, t, driver.NoCommand, cfgErr)
			stat := retrieve(ctx)
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(stat.Message).To(Equal("Failed to configure task"))
			Expect(stat.Description).To(Equal("bad config"))
			Expect(stat.Details.Cmd).To(Equal(driver.NoCommand))
			Expect(stat.Details.Running).To(BeFalse())
		})
		It("should keep a running task running on its last deployed config", func(
			ctx SpecContext,
		) {
			Expect(sendFirst(ctx, handler)).To(Succeed())
			changed := t
			changed.ConfigHash = "hash-2"
			reporter().Report(ctx, changed, "cmd-2", cfgErr)
			stat := retrieve(ctx)
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(stat.Message).To(Equal("Failed to deploy changes"))
			Expect(stat.Description).To(Equal(
				"The task still runs its last deployed config. bad config",
			))
			Expect(stat.Details.Cmd).To(Equal("cmd-2"))
			Expect(stat.Details.Running).To(BeTrue())
			Expect(stat.Details.ConfigHash).To(Equal("hash-1"))
		})
		It("should report a task that another rack ran as not configured", func(
			ctx SpecContext,
		) {
			Expect(sendFirst(ctx, handler)).To(Succeed())
			moved := t
			moved.Rack = new(*t.Rack + 1)
			moved.ConfigHash = "hash-2"
			reporter().Report(ctx, moved, "cmd-2", cfgErr)
			stat := retrieve(ctx)
			Expect(stat.Message).To(Equal("Failed to configure task"))
			Expect(stat.Details.Running).To(BeFalse())
			Expect(stat.Details.Rack).To(Equal(moved.Rack))
			Expect(stat.Details.ConfigHash).To(BeEmpty())
		})
		It("should report a stopped task as not configured", func(ctx SpecContext) {
			Expect(sendFirst(ctx, handler)).To(Succeed())
			Expect(stopSecond(ctx, handler)).To(Succeed())
			changed := t
			changed.ConfigHash = "hash-2"
			reporter().Report(ctx, changed, "cmd-3", cfgErr)
			stat := retrieve(ctx)
			Expect(stat.Variant).To(Equal(status.VariantError))
			Expect(stat.Message).To(Equal("Failed to configure task"))
			Expect(stat.Description).To(Equal("bad config"))
			Expect(stat.Details.Cmd).To(Equal("cmd-3"))
			Expect(stat.Details.Running).To(BeFalse())
			Expect(stat.Details.ConfigHash).To(BeEmpty())
		})
	})
})
