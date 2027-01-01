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
	"strings"
	"sync/atomic"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gleak"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/fault"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Commander", func() {
	var (
		t       task.Task
		handler *driver.StatusHandler
	)

	BeforeEach(func(ctx SpecContext) {
		r := rack.Rack{Name: "commander-rack"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rackService.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		t = task.Task{
			Key:  uuid.New(),
			Name: "commander",
			Type: "mock",
			Rack: new(r.Key),
		}
		createTask(ctx, t)
		handler = driver.NewStatusHandler(db, statusSvc, t)
		Expect(handler.Ack(ctx, driver.NoCommand, true)).To(Succeed())
	})

	openGuarded := func(
		guard fault.Guard,
		exec func(context.Context, task.Command) (msgpack.EncodedJSON, error),
	) *driver.Commander {
		GinkgoHelper()
		c := MustSucceed(driver.NewCommander(driver.CommanderConfig{
			Status:     handler,
			Exec:       exec,
			Message:    "Listed files",
			FaultGuard: guard,
		}))
		DeferCleanup(func(ctx SpecContext) { Expect(c.Stop(ctx)).To(Succeed()) })
		StartRun(c.Run)
		return c
	}

	open := func(
		exec func(context.Context, task.Command) (msgpack.EncodedJSON, error),
	) *driver.Commander {
		GinkgoHelper()
		return openGuarded(fault.Guard{}, exec)
	}

	run := func(ctx context.Context, c *driver.Commander, cmdType string) task.Command {
		GinkgoHelper()
		cmd := task.Command{Task: t.Key, Type: cmdType, Key: uuid.New().String()}
		Expect(c.Exec(ctx, cmd)).To(Succeed())
		return cmd
	}

	answer := func(ctx context.Context, cmd task.Command) task.Status {
		GinkgoHelper()
		var stat task.Status
		Eventually(func(g Gomega) {
			stat = retrieveStatus[task.StatusDetails](ctx, t.ResourceID())
			g.Expect(stat.Details.Cmd).To(Equal(cmd.Key))
		}).Should(Succeed())
		return stat
	}

	// create returns a Commander that no Run runs.
	create := func(
		exec func(context.Context, task.Command) (msgpack.EncodedJSON, error),
	) *driver.Commander {
		GinkgoHelper()
		return MustSucceed(driver.NewCommander(driver.CommanderConfig{
			Status:  handler,
			Exec:    exec,
			Message: "Listed files",
		}))
	}

	Describe("Run", func() {
		It("Should return nil when ctx ends", func(ctx SpecContext) {
			c := open(func(context.Context, task.Command) (msgpack.EncodedJSON, error) {
				return nil, nil
			})
			runCtx, cancel := context.WithCancel(ctx)
			cancel()
			Expect(c.Run(runCtx)).To(Succeed())
		})

		It("Should run a command that Exec queued before Run started",
			func(ctx SpecContext) {
				c := create(
					func(context.Context, task.Command) (msgpack.EncodedJSON, error) {
						return nil, nil
					},
				)
				cmd := run(ctx, c, "list")
				StartRun(c.Run)
				Expect(answer(ctx, cmd).Variant).To(Equal(status.VariantSuccess))
			},
		)

		It("Should end the command that runs, with no answer, when its ctx ends",
			func(ctx SpecContext) {
				var (
					started = make(chan struct{})
					ended   = make(chan struct{})
				)
				c := create(func(
					ctx context.Context,
					_ task.Command,
				) (msgpack.EncodedJSON, error) {
					close(started)
					<-ctx.Done()
					close(ended)
					return nil, ctx.Err()
				})
				before := gleak.Goroutines()
				stopRun := GoRun(ctx, c.Run)
				run(ctx, c, "list")
				Eventually(started).Should(BeClosed())
				Expect(stopRun()).To(Succeed())
				Expect(ended).To(BeClosed())
				Eventually(gleak.Goroutines).ShouldNot(gleak.HaveLeaked(before))
				stat := retrieveStatus[task.StatusDetails](ctx, t.ResourceID())
				Expect(stat.Details.Cmd).To(Equal(driver.NoCommand))
			},
		)
	})

	Describe("NewCommander", func() {
		It("Should require a status handler, an exec function, and a message", func() {
			Expect(
				driver.NewCommander(driver.CommanderConfig{}),
			).Error().
				To(MatchError(And(
					ContainSubstring("status: must be non-nil"),
					ContainSubstring("exec: must be non-nil"),
					ContainSubstring("message: required"),
				)))
		})
	})

	Describe("Exec", func() {
		It(
			"Should answer a command with its data and the message",
			func(ctx SpecContext) {
				c := open(
					func(context.Context, task.Command) (msgpack.EncodedJSON, error) {
						return msgpack.EncodedJSON{"entries": []any{}}, nil
					},
				)
				stat := answer(ctx, run(ctx, c, "list"))
				Expect(stat.Variant).To(Equal(status.VariantSuccess))
				Expect(stat.Message).To(Equal("Listed files"))
				Expect(
					stat.Details.Data,
				).To(Equal(msgpack.EncodedJSON{"entries": []any{}}))
				Expect(stat.Details.Running).To(BeTrue())
			},
		)

		It("Should answer a failure with its message, description, and data",
			func(ctx SpecContext) {
				c := open(
					func(context.Context, task.Command) (msgpack.EncodedJSON, error) {
						return msgpack.EncodedJSON{"path": "/x"}, driver.Failure{
							Message:     "Failed to list files",
							Description: "/x does not exist.",
						}
					},
				)
				stat := answer(ctx, run(ctx, c, "list"))
				Expect(stat.Variant).To(Equal(status.VariantError))
				Expect(stat.Message).To(Equal("Failed to list files"))
				Expect(stat.Description).To(Equal("/x does not exist."))
				Expect(stat.Details.Data).To(Equal(msgpack.EncodedJSON{"path": "/x"}))
			})

		It("Should answer an error with the failure message and the error text",
			func(ctx SpecContext) {
				c := open(
					func(context.Context, task.Command) (msgpack.EncodedJSON, error) {
						return nil, errors.New("disk read failed")
					},
				)
				stat := answer(ctx, run(ctx, c, "list"))
				Expect(stat.Variant).To(Equal(status.VariantError))
				Expect(stat.Message).To(Equal("Failed to execute command"))
				Expect(stat.Description).To(Equal("Disk read failed."))
			})

		It(
			"Should answer joined errors with a sentence for each",
			func(ctx SpecContext) {
				c := open(
					func(context.Context, task.Command) (msgpack.EncodedJSON, error) {
						return nil, errors.Join(
							errors.New("topic is empty"), errors.New("broker is down"),
						)
					},
				)
				Expect(answer(ctx, run(ctx, c, "list")).Description).
					To(Equal("Topic is empty.\nBroker is down."))
			},
		)

		It("Should answer a command that exec does not support with an error",
			func(ctx SpecContext) {
				c := open(
					func(context.Context, task.Command) (msgpack.EncodedJSON, error) {
						return nil, driver.ErrUnsupportedCommand
					},
				)
				stat := answer(ctx, run(ctx, c, "restart"))
				Expect(stat.Variant).To(Equal(status.VariantError))
				Expect(stat.Message).To(Equal("Failed to execute command"))
				Expect(stat.Description).
					To(Equal("The task does not accept the 'restart' command."))
			})

		Describe("Panic", func() {
			var exits *ExitRecorder
			BeforeEach(func() { exits = &ExitRecorder{} })

			// panicExec returns an Exec that panics with value for a "panic" command
			// and answers any other command.
			panicExec := func(
				value any,
			) func(context.Context, task.Command) (msgpack.EncodedJSON, error) {
				return func(
					_ context.Context,
					cmd task.Command,
				) (msgpack.EncodedJSON, error) {
					if cmd.Type == "panic" {
						panic(value)
					}
					return nil, nil
				}
			}

			It("Should run the command after a panic",
				func(ctx SpecContext) {
					c := open(panicExec("decoder broke"))
					run(ctx, c, "panic")
					next := run(ctx, c, "list")
					Expect(answer(ctx, next).Variant).To(Equal(status.VariantSuccess))
				})

			It("Should answer the panicked command with its panic",
				func(ctx SpecContext) {
					c := open(panicExec("decoder broke"))
					stat := answer(ctx, run(ctx, c, "panic"))
					Expect(stat.Variant).To(Equal(status.VariantError))
					Expect(stat.Message).To(Equal("Failed to execute command"))
					Expect(stat.Description).
						To(Equal("Command panicked: decoder broke."))
					Expect(exits.Codes()).To(BeEmpty())
				})

			It("Should exit on a hardware fault on Windows", func(ctx SpecContext) {
				c := openGuarded(exits.Guard("windows"), panicExec(HardwareFault))
				answer(ctx, run(ctx, c, "panic"))
				Expect(exits.Codes()).To(Equal([]int{2}))
			})

			It("Should still recover a hardware fault on other OSes",
				func(ctx SpecContext) {
					c := openGuarded(exits.Guard("linux"), panicExec(HardwareFault))
					stat := answer(ctx, run(ctx, c, "panic"))
					Expect(stat.Description).To(HavePrefix("Command panicked"))
					Expect(exits.Codes()).To(BeEmpty())
				})
		})

		It("Should answer a command whose data is over 1 MiB with an error",
			func(ctx SpecContext) {
				c := open(
					func(context.Context, task.Command) (msgpack.EncodedJSON, error) {
						return msgpack.EncodedJSON{
							"data": strings.Repeat("a", 2<<20),
						}, nil
					},
				)
				stat := answer(ctx, run(ctx, c, "list"))
				Expect(stat.Variant).To(Equal(status.VariantError))
				Expect(stat.Message).To(Equal("Answer too large"))
				Expect(stat.Description).To(Equal(
					"The answer holds 2.0 MiB of JSON, and a command answers with at " +
						"most 1 MiB. Ask for less data, such as fewer topics.",
				))
				Expect(stat.Details.Data).To(BeNil())
			})

		It("Should run one command at a time", func(ctx SpecContext) {
			var (
				running, done atomic.Int32
				overlapped    atomic.Bool
				release       = make(chan struct{})
			)
			c := open(func(context.Context, task.Command) (msgpack.EncodedJSON, error) {
				if running.Add(1) > 1 {
					overlapped.Store(true)
				}
				<-release
				running.Add(-1)
				done.Add(1)
				return nil, nil
			})
			run(ctx, c, "list")
			run(ctx, c, "list")
			Eventually(running.Load).Should(BeEquivalentTo(1))
			Consistently(running.Load, 50*time.Millisecond).Should(BeEquivalentTo(1))
			close(release)
			Eventually(done.Load).Should(BeEquivalentTo(2))
			Expect(overlapped.Load()).To(BeFalse())
		})

		It("Should run the commands in the order that Exec queued them",
			func(ctx SpecContext) {
				var (
					order   = make(chan string, 3)
					release = make(chan struct{})
				)
				c := open(func(
					_ context.Context,
					cmd task.Command,
				) (msgpack.EncodedJSON, error) {
					if cmd.Type == "hold" {
						<-release
					}
					order <- cmd.Type
					return nil, nil
				})
				run(ctx, c, "hold")
				run(ctx, c, "first")
				last := run(ctx, c, "second")
				close(release)
				answer(ctx, last)
				for _, want := range []string{"hold", "first", "second"} {
					Eventually(order).Should(Receive(Equal(want)))
				}
			})

		It("Should start the time limit of a command at its turn",
			func(ctx SpecContext) {
				started, release := make(chan struct{}), make(chan struct{})
				c := open(func(
					ctx context.Context,
					cmd task.Command,
				) (msgpack.EncodedJSON, error) {
					if cmd.Type == "hold" {
						close(started)
						<-release
					}
					return nil, ctx.Err()
				})
				run(ctx, c, "hold")
				Eventually(started).Should(BeClosed())
				limited, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
				defer cancel()
				next := run(limited, c, "list")
				Eventually(limited.Done()).Should(BeClosed())
				close(release)
				Expect(answer(ctx, next).Variant).To(Equal(status.VariantSuccess))
			})

		It("Should end a command at the time limit of its context, and answer it",
			func(ctx SpecContext) {
				c := open(func(
					ctx context.Context,
					_ task.Command,
				) (msgpack.EncodedJSON, error) {
					<-ctx.Done()
					return nil, ctx.Err()
				})
				limited, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
				defer cancel()
				stat := answer(ctx, run(limited, c, "list"))
				Expect(stat.Variant).To(Equal(status.VariantError))
				Expect(stat.Description).To(Equal("Context deadline exceeded."))
			})
	})

	Describe("Stop", func() {
		It("Should cancel the commands and wait for them, with no answer",
			func(ctx SpecContext) {
				started := make(chan struct{})
				c := open(func(
					ctx context.Context,
					_ task.Command,
				) (msgpack.EncodedJSON, error) {
					close(started)
					<-ctx.Done()
					return nil, ctx.Err()
				})
				run(ctx, c, "list")
				Eventually(started).Should(BeClosed())
				Expect(c.Stop(ctx)).To(Succeed())
				stat := retrieveStatus[task.StatusDetails](ctx, t.ResourceID())
				Expect(stat.Details.Cmd).To(Equal(driver.NoCommand))
			})

		It("Should cancel the command that runs and drop the queued commands",
			func(ctx SpecContext) {
				var (
					started = make(chan struct{})
					ran     atomic.Int32
				)
				c := open(func(
					ctx context.Context,
					_ task.Command,
				) (msgpack.EncodedJSON, error) {
					if ran.Add(1) == 1 {
						close(started)
						<-ctx.Done()
					}
					return nil, ctx.Err()
				})
				run(ctx, c, "list")
				Eventually(started).Should(BeClosed())
				run(ctx, c, "list")
				run(ctx, c, "list")
				Expect(c.Stop(ctx)).To(Succeed())
				Consistently(ran.Load, 50*time.Millisecond).Should(BeEquivalentTo(1))
				stat := retrieveStatus[task.StatusDetails](ctx, t.ResourceID())
				Expect(stat.Details.Cmd).To(Equal(driver.NoCommand))
			})

		It("Should not wait for a slow command past its ctx", func(ctx SpecContext) {
			var (
				started  = make(chan struct{})
				release  = make(chan struct{})
				errLimit = errors.New("out of time")
			)
			c := create(
				func(context.Context, task.Command) (msgpack.EncodedJSON, error) {
					close(started)
					<-release
					return nil, nil
				},
			)
			stopRun := GoRun(ctx, c.Run)
			run(ctx, c, "list")
			Eventually(started).Should(BeClosed())
			stopCtx, cancel := context.WithCancelCause(ctx)
			cancel(errLimit)
			Expect(c.Stop(stopCtx)).To(MatchError(errLimit))
			By("Waiting for the command in Run")
			returned := make(chan error, 1)
			go func() { returned <- stopRun() }()
			Consistently(returned, 20*time.Millisecond).ShouldNot(Receive())
			close(release)
			Eventually(returned).Should(Receive(Succeed()))
		})

		It("Should answer commands sent after a stop", func(ctx SpecContext) {
			c := open(func(context.Context, task.Command) (msgpack.EncodedJSON, error) {
				return nil, nil
			})
			Expect(c.Stop(ctx)).To(Succeed())
			Expect(answer(ctx, run(ctx, c, "list")).Variant).
				To(Equal(status.VariantSuccess))
		})
	})
})
