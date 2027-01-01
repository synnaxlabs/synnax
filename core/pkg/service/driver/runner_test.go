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
	"fmt"
	"sync"
	"sync/atomic"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/hookkv"
)

var errCommit = errors.New("commit failed")

// refuse fails the commit it intercepts.
func refuse(func() error) error { return errCommit }

var _ = Describe("Runner", func() {
	var (
		t      task.Task
		opened int
		runErr error
	)
	waitRun := func(ctx context.Context) error {
		<-ctx.Done()
		return runErr
	}

	BeforeEach(func(ctx SpecContext) {
		t = task.Task{Key: uuid.New(), Name: "runner-test", Type: "mock"}
		createTask(ctx, t)
		opened, runErr = 0, nil
	})

	openGuarded := func(
		guard fault.Guard,
		run func(context.Context) error,
	) *driver.Runner {
		GinkgoHelper()
		r := MustSucceed(driver.NewRunner(driver.RunnerConfig{
			Channel:    channelSvc,
			DB:         db,
			Status:     statusSvc,
			Task:       t,
			FaultGuard: guard,
			Open: func(context.Context) (func(context.Context) error, error) {
				opened++
				return run, nil
			},
		}))
		DeferCleanup(func(ctx SpecContext) { Expect(r.Stop(ctx)).To(Succeed()) })
		StartRun(r.Run)
		return r
	}
	open := func(run func(context.Context) error) *driver.Runner {
		GinkgoHelper()
		return openGuarded(fault.Guard{}, run)
	}

	retrieve := func(ctx context.Context) task.Status {
		GinkgoHelper()
		return retrieveStatus[task.StatusDetails](ctx, t.ResourceID())
	}

	Describe("EndRun", func() {
		It("Should leave the ctx of a stopped run live", func(ctx SpecContext) {
			var (
				running = make(chan struct{})
				end     = make(chan struct{})
				ended   = make(chan error, 1)
			)
			r := MustSucceed(driver.NewRunner(driver.RunnerConfig{
				Channel: channelSvc,
				DB:      db,
				Status:  statusSvc,
				Task:    t,
				Open: func(context.Context) (func(context.Context) error, error) {
					return func(ctx context.Context) error {
						close(running)
						<-end
						ended <- ctx.Err()
						return nil
					}, nil
				},
				EndRun: func() { close(end) },
			}))
			StartRun(r.Run)
			Expect(r.Start(ctx, "cmd-1")).To(Succeed())
			Eventually(running).Should(BeClosed())
			Expect(r.Stop(ctx)).To(Succeed())
			Expect(ended).To(Receive(BeNil()))
		})
	})

	Describe("Fault guard", func() {
		var exits *ExitRecorder
		BeforeEach(func() { exits = &ExitRecorder{} })

		// panicRun starts a run that panics with value and waits for the status that
		// reports it.
		panicRun := func(ctx context.Context, os string, value any) {
			GinkgoHelper()
			r := openGuarded(exits.Guard(os), func(context.Context) error {
				panic(value)
			})
			Expect(r.Start(ctx, "cmd-1")).To(Succeed())
			Eventually(func(g Gomega) {
				stat := retrieve(ctx)
				g.Expect(stat.Variant).To(Equal(status.VariantError))
				g.Expect(stat.Description).To(HavePrefix("task panicked"))
			}).Should(Succeed())
		}

		It("Should exit on a hardware fault on Windows", func(ctx SpecContext) {
			panicRun(ctx, "windows", HardwareFault)
			Expect(exits.Codes()).To(Equal([]int{2}))
		})

		It(
			"Should still recover a hardware fault on other OSes",
			func(ctx SpecContext) {
				panicRun(ctx, "linux", HardwareFault)
				Expect(exits.Codes()).To(BeEmpty())
			},
		)

		DescribeTable("Should still recover a software panic",
			func(ctx SpecContext, os string) {
				panicRun(ctx, os, "decoder broke")
				Expect(exits.Codes()).To(BeEmpty())
			},
			Entry("on Windows", "windows"),
			Entry("on Linux", "linux"),
		)
	})

	Describe("RunRecovered", func() {
		boom := errors.New("boom")
		recovered := func(ctx context.Context, run func(context.Context) error) error {
			return open(waitRun).RunRecovered(ctx, run)
		}

		It("Should return the error of the run", func(ctx SpecContext) {
			Expect(recovered(ctx, func(context.Context) error { return boom })).
				To(BeIdenticalTo(boom))
		})

		It("Should return no error for a run that succeeds", func(ctx SpecContext) {
			Expect(recovered(ctx, func(context.Context) error { return nil })).
				To(Succeed())
		})

		It("Should wrap the error that the run panics with", func(ctx SpecContext) {
			Expect(recovered(ctx, func(context.Context) error { panic(boom) })).
				To(And(MatchError(boom), MatchError("task panicked: boom")))
		})

		It("Should name any other value that the run panics with", func(
			ctx SpecContext,
		) {
			Expect(recovered(ctx, func(context.Context) error { panic(42) })).
				To(MatchError("task panicked: 42"))
		})

		It("Should check a panic with the fault guard", func(ctx SpecContext) {
			exits := &ExitRecorder{}
			r := openGuarded(exits.Guard("windows"), waitRun)
			Expect(r.RunRecovered(ctx, func(context.Context) error {
				panic(HardwareFault)
			})).To(MatchError(HavePrefix("task panicked")))
			Expect(exits.Codes()).To(Equal([]int{2}))
		})
	})

	Describe("Run", func() {
		// openIdle returns a Runner whose Run the spec starts itself.
		openIdle := func(run func(context.Context) error) *driver.Runner {
			GinkgoHelper()
			r := MustSucceed(driver.NewRunner(driver.RunnerConfig{
				Channel: channelSvc,
				DB:      db,
				Status:  statusSvc,
				Task:    t,
				Open: func(context.Context) (func(context.Context) error, error) {
					return run, nil
				},
			}))
			DeferCleanup(func(ctx SpecContext) { Expect(r.Stop(ctx)).To(Succeed()) })
			return r
		}

		It(
			"Should run a run that a start opened before Run started",
			func(ctx SpecContext) {
				started := make(chan struct{})
				r := openIdle(func(ctx context.Context) error {
					close(started)
					return waitRun(ctx)
				})
				Expect(r.Start(ctx, "cmd-1")).To(Succeed())
				Consistently(started, 20*time.Millisecond).ShouldNot(BeClosed())
				StartRun(r.Run)
				Eventually(started).Should(BeClosed())
			},
		)

		It(
			"Should end the run with no status when its ctx ends",
			func(ctx SpecContext) {
				var (
					started = make(chan struct{})
					ended   = make(chan struct{})
				)
				r := openIdle(func(ctx context.Context) error {
					close(started)
					<-ctx.Done()
					close(ended)
					return ctx.Err()
				})
				Expect(r.Start(ctx, "cmd-1")).To(Succeed())
				stop := StartRun(r.Run)
				Eventually(started).Should(BeClosed())
				stop()
				Expect(ended).To(BeClosed())
				stat := retrieve(ctx)
				Expect(stat.Message).To(Equal("Started task"))
				Expect(stat.Details.Running).To(BeTrue())
			},
		)

		It("Should run a run it did not reach on its ended ctx", func(ctx SpecContext) {
			var released atomic.Bool
			r := openIdle(func(ctx context.Context) error {
				released.Store(ctx.Err() != nil)
				return nil
			})
			Expect(r.Start(ctx, "cmd-1")).To(Succeed())
			runCtx, cancel := context.WithCancelCause(ctx)
			cancel(errors.New("stopped"))
			Expect(r.Run(runCtx)).To(Succeed())
			Expect(released.Load()).To(BeTrue())
		})

		It(
			"Should release the run of a start after Run returned",
			func(ctx SpecContext) {
				var released atomic.Bool
				r := openIdle(func(ctx context.Context) error {
					released.Store(ctx.Err() != nil)
					return nil
				})
				runCtx, cancel := context.WithCancelCause(ctx)
				cancel(errors.New("stopped"))
				Expect(r.Run(runCtx)).To(Succeed())
				Expect(r.Start(ctx, "cmd-1")).
					To(MatchError(ContainSubstring("the task is stopping")))
				Expect(released.Load()).To(BeTrue())
				stat := retrieve(ctx)
				Expect(stat.Message).To(Equal("Failed to start task"))
				Expect(stat.Details.Running).To(BeFalse())
				Expect(r.Stop(ctx)).To(Succeed())
			},
		)

		DescribeTable(
			"Should end a run that Run has not claimed",
			func(ctx SpecContext, stop func(context.Context, *driver.Runner) error) {
				var released atomic.Bool
				r := openIdle(func(ctx context.Context) error {
					released.Store(ctx.Err() != nil)
					return nil
				})
				Expect(r.Start(ctx, "cmd-1")).To(Succeed())
				stopped := make(chan error, 1)
				go func() { stopped <- stop(ctx, r) }()
				Consistently(stopped, 20*time.Millisecond).ShouldNot(Receive())
				StartRun(r.Run)
				Eventually(stopped).Should(Receive(Succeed()))
				Expect(released.Load()).To(BeTrue())
			},
			Entry("with Stop", func(ctx context.Context, r *driver.Runner) error {
				return r.Stop(ctx)
			}),
			Entry(
				"with a stop command",
				func(ctx context.Context, r *driver.Runner) error {
					return r.Exec(
						ctx,
						task.Command{Task: t.Key, Type: "stop", Key: "cmd-2"},
					)
				},
			),
		)
	})

	Describe("Stop", func() {
		errLimit := errors.New("out of time")
		ended := func(ctx context.Context) context.Context {
			stopCtx, cancel := context.WithCancelCause(ctx)
			cancel(errLimit)
			return stopCtx
		}

		It("Should not wait for a slow run past its ctx", func(ctx SpecContext) {
			var (
				started = make(chan struct{})
				release = make(chan struct{})
			)
			r := open(func(ctx context.Context) error {
				close(started)
				<-ctx.Done()
				<-release
				return nil
			})
			DeferCleanup(func() { close(release) })
			Expect(r.Start(ctx, "cmd-1")).To(Succeed())
			Eventually(started).Should(BeClosed())
			stopCtx, cancel := context.WithCancelCause(ctx)
			stopped := make(chan error, 1)
			go func() { stopped <- r.Stop(stopCtx) }()
			Consistently(stopped, 20*time.Millisecond).ShouldNot(Receive())
			cancel(errLimit)
			Eventually(stopped).Should(Receive(MatchError(errLimit)))
		})

		It("Should not wait for a slow start past its ctx", func(ctx SpecContext) {
			var (
				opening = make(chan struct{})
				release = make(chan struct{})
				started = make(chan error, 1)
			)
			r := MustSucceed(driver.NewRunner(driver.RunnerConfig{
				Channel: channelSvc,
				DB:      db,
				Status:  statusSvc,
				Task:    t,
				Open: func(context.Context) (func(context.Context) error, error) {
					close(opening)
					<-release
					return waitRun, nil
				},
			}))
			StartRun(r.Run)
			go func() { started <- r.Start(ctx, "cmd-1") }()
			Eventually(opening).Should(BeClosed())
			Expect(r.Stop(ended(ctx))).To(MatchError(errLimit))
			close(release)
			Eventually(started).Should(Receive(Succeed()))
		})
	})

	Describe("NewRunner", func() {
		It("Should reject a configuration with no open", func() {
			Expect(driver.NewRunner(driver.RunnerConfig{
				Channel: channelSvc,
				DB:      db,
				Status:  statusSvc,
				Task:    t,
			})).Error().To(MatchError(ContainSubstring("open: must be non-nil")))
		})

		It("Should reject a configuration with no channel service", func() {
			Expect(driver.NewRunner(driver.RunnerConfig{
				DB:     db,
				Status: statusSvc,
				Task:   t,
				Open: func(context.Context) (func(context.Context) error, error) {
					return func(context.Context) error { return nil }, nil
				},
			})).Error().To(MatchError(ContainSubstring("channel: must be non-nil")))
		})
	})

	Describe("Exec", func() {
		var configured driver.RunnerConfig
		BeforeEach(func() {
			configured = driver.RunnerConfig{
				Channel: channelSvc,
				DB:      db,
				Status:  statusSvc,
				Task:    t,
				Open: func(context.Context) (func(context.Context) error, error) {
					return waitRun, nil
				},
				Exec: func(
					_ context.Context, cmd task.Command,
				) (msgpack.EncodedJSON, error) {
					if cmd.Type != "count" {
						return nil, driver.ErrUnsupportedCommand
					}
					return msgpack.EncodedJSON{"count": 2}, nil
				},
			}
		})
		start := func() *driver.Runner {
			GinkgoHelper()
			r := MustSucceed(driver.NewRunner(configured))
			StartRun(r.Run)
			DeferCleanup(func(ctx SpecContext) { Expect(r.Stop(ctx)).To(Succeed()) })
			return r
		}
		answer := func(ctx context.Context) status.Status[task.StatusDetails] {
			GinkgoHelper()
			return retrieveStatus[task.StatusDetails](ctx, t.ResourceID())
		}
		exec := func(ctx context.Context, r *driver.Runner, cmdType string) string {
			GinkgoHelper()
			key := uuid.New().String()
			Expect(r.Exec(ctx, task.Command{Task: t.Key, Key: key, Type: cmdType})).
				To(Succeed())
			return key
		}

		DescribeTable("Should answer a command of the task",
			func(ctx SpecContext, running bool) {
				r := start()
				if running {
					Expect(r.Start(ctx, driver.NoCommand)).To(Succeed())
				}
				key := exec(ctx, r, "count")
				Eventually(answer).WithArguments(ctx).Should(SatisfyAll(
					HaveField("Details.Cmd", key),
					HaveField("Details.Running", running),
					HaveField("Details.Data", HaveKeyWithValue(
						"count", BeNumerically("==", 2),
					)),
				))
			},
			Entry("while it is stopped", false),
			Entry("while it runs", true),
		)

		It("Should show a warning again after an answer", func(ctx SpecContext) {
			r := start()
			Expect(r.Start(ctx, driver.NoCommand)).To(Succeed())
			warn := errors.New("the disk is full")
			r.Report(ctx, "Cannot store", warn)
			key := exec(ctx, r, "count")
			Eventually(answer).WithArguments(ctx).
				Should(HaveField("Details.Cmd", key))
			r.Report(ctx, "Cannot store", warn)
			Expect(answer(ctx)).To(HaveField("Message", "Cannot store"))
		})

		It("Should show that it works again after a command that failed", func(
			ctx SpecContext,
		) {
			r := start()
			Expect(r.Start(ctx, driver.NoCommand)).To(Succeed())
			key := exec(ctx, r, "nope")
			Eventually(answer).WithArguments(ctx).Should(SatisfyAll(
				HaveField("Details.Cmd", key),
				HaveField("Variant", status.VariantError),
			))
			r.Report(ctx, "", nil)
			Expect(answer(ctx)).To(SatisfyAll(
				HaveField("Details.Cmd", driver.NoCommand),
				HaveField("Details.Running", BeTrue()),
				HaveField("Variant", status.VariantSuccess),
			))
		})

		It("Should keep the answer of a command while the task works", func(
			ctx SpecContext,
		) {
			r := start()
			Expect(r.Start(ctx, driver.NoCommand)).To(Succeed())
			key := exec(ctx, r, "count")
			Eventually(answer).WithArguments(ctx).
				Should(HaveField("Details.Cmd", key))
			r.Report(ctx, "", nil)
			Expect(answer(ctx)).To(HaveField("Details.Cmd", key))
		})

		It("Should answer a command that the task does not know with an error", func(
			ctx SpecContext,
		) {
			key := exec(ctx, start(), "nope")
			Eventually(answer).WithArguments(ctx).Should(SatisfyAll(
				HaveField("Details.Cmd", key),
				HaveField("Variant", status.VariantError),
			))
		})

		It("Should support no command but start and stop by default", func(
			ctx SpecContext,
		) {
			configured.Exec = nil
			Expect(start().Exec(ctx, task.Command{Type: "count"})).
				To(MatchError(driver.ErrUnsupportedCommand))
		})
	})

	Describe("Start and Stop", func() {
		It("Should open once and answer both commands", func(ctx SpecContext) {
			r := open(waitRun)
			Expect(r.Start(ctx, "cmd-1")).To(Succeed())
			Expect(r.Start(ctx, "cmd-2")).To(Succeed())
			Expect(opened).To(Equal(1))
			stat := retrieve(ctx)
			Expect(stat.Details.Cmd).To(Equal("cmd-2"))
			Expect(stat.Details.Running).To(BeTrue())
			Expect(r.Exec(ctx, task.Command{Type: "stop", Key: "cmd-3"})).To(Succeed())
			stat = retrieve(ctx)
			Expect(stat.Details.Cmd).To(Equal("cmd-3"))
			Expect(stat.Details.Running).To(BeFalse())
			Expect(stat.Message).To(Equal("Stopped task"))
		})

		It(
			"Should stop the run when the running status cannot be written",
			func(ctx SpecContext) {
				ended := make(chan struct{}, 2)
				r := open(func(ctx context.Context) error {
					defer func() { ended <- struct{}{} }()
					return waitRun(ctx)
				})
				refuseCtx := hookkv.WithHook(ctx, refuse)
				Expect(r.Start(refuseCtx, "cmd-1")).To(MatchError(errCommit))
				Eventually(ended).Should(Receive())
				Expect(r.Start(refuseCtx, "cmd-2")).To(MatchError(errCommit))
				Expect(opened).To(Equal(2))
			},
		)

		It("Should answer the start with the error of a failed open",
			func(ctx SpecContext) {
				r := MustSucceed(driver.NewRunner(driver.RunnerConfig{
					Channel: channelSvc,
					DB:      db,
					Status:  statusSvc,
					Task:    t,
					Open: func(context.Context) (func(context.Context) error, error) {
						return nil, errors.New("port is in use")
					},
				}))
				StartRun(r.Run)
				Expect(r.Start(ctx, "cmd-1")).To(MatchError("port is in use"))
				stat := retrieve(ctx)
				Expect(stat.Variant).To(Equal(status.VariantError))
				Expect(stat.Message).To(Equal("Failed to start task"))
				Expect(stat.Description).To(Equal("port is in use"))
				Expect(stat.Details.Cmd).To(Equal("cmd-1"))
				Expect(stat.Details.Running).To(BeFalse())
			},
		)

		It("Should return no error from Exec for a start it answered",
			func(ctx SpecContext) {
				r := MustSucceed(driver.NewRunner(driver.RunnerConfig{
					Channel: channelSvc,
					DB:      db,
					Status:  statusSvc,
					Task:    t,
					Open: func(context.Context) (func(context.Context) error, error) {
						return nil, errors.New("port is in use")
					},
				}))
				StartRun(r.Run)
				Expect(r.Exec(ctx, task.Command{Type: "start", Key: "cmd-1"})).
					To(Succeed())
				stat := retrieve(ctx)
				Expect(stat.Message).To(Equal("Failed to start task"))
				Expect(stat.Details.Cmd).To(Equal("cmd-1"))
			},
		)

		It("Should return no error from Exec for a start answered before ctx ended",
			func(ctx SpecContext) {
				cmdCtx, cancel := context.WithCancel(ctx)
				cmdCtx = hookkv.WithHook(cmdCtx, func(commit func() error) error {
					err := commit()
					cancel()
					return err
				})
				r := MustSucceed(driver.NewRunner(driver.RunnerConfig{
					Channel: channelSvc,
					DB:      db,
					Status:  statusSvc,
					Task:    t,
					Open: func(context.Context) (func(context.Context) error, error) {
						return nil, errors.New("port is in use")
					},
				}))
				StartRun(r.Run)
				Expect(r.Exec(cmdCtx, task.Command{Type: "start", Key: "cmd-1"})).
					To(Succeed())
				Expect(cmdCtx.Err()).To(MatchError(context.Canceled))
				stat := retrieve(ctx)
				Expect(stat.Message).To(Equal("Failed to start task"))
				Expect(stat.Details.Cmd).To(Equal("cmd-1"))
			},
		)

		DescribeTable(
			"Should return the error from Exec for a command it could not answer",
			func(ctx SpecContext, cmdType string) {
				r := open(waitRun)
				Expect(r.Exec(
					hookkv.WithHook(ctx, refuse),
					task.Command{Type: cmdType, Key: "cmd-1"},
				)).To(MatchError(errCommit))
			},
			Entry("start", "start"),
			Entry("stop", "stop"),
		)

		It("Should report a run that ends on its own", func(ctx SpecContext) {
			r := open(func(context.Context) error { return errors.New("boom") })
			Expect(r.Start(ctx, "cmd-1")).To(Succeed())
			Eventually(func(g Gomega) {
				stat := retrieve(ctx)
				g.Expect(stat.Variant).To(Equal(status.VariantError))
				g.Expect(stat.Message).To(Equal("Failed to run task"))
				g.Expect(stat.Description).To(Equal("boom"))
				g.Expect(stat.Details.Running).To(BeFalse())
			}).Should(Succeed())
		})

		It("Should report a run that panics, and open a new run on the next start",
			func(ctx SpecContext) {
				// Only the first run panics, so the stop at cleanup ends a live run.
				var runs atomic.Int32
				r := open(func(ctx context.Context) error {
					if runs.Add(1) == 1 {
						panic("decoder broke")
					}
					return waitRun(ctx)
				})
				Expect(r.Start(ctx, "cmd-1")).To(Succeed())
				Eventually(func(g Gomega) {
					stat := retrieve(ctx)
					g.Expect(stat.Variant).To(Equal(status.VariantError))
					g.Expect(stat.Message).To(Equal("Failed to run task"))
					g.Expect(stat.Description).To(Equal("task panicked: decoder broke"))
					g.Expect(stat.Details.Running).To(BeFalse())
				}).Should(Succeed())
				Expect(r.Start(ctx, "cmd-2")).To(Succeed())
				Expect(opened).To(Equal(2))
			},
		)

		It("Should report a start as running after the status of a run that ended",
			func(ctx SpecContext) {
				fail := make(chan struct{})
				var runs atomic.Int32
				r := open(func(ctx context.Context) error {
					if runs.Add(1) > 1 {
						return waitRun(ctx)
					}
					select {
					case <-fail:
						return errors.New("boom")
					case <-ctx.Done():
						return nil
					}
				})
				// Cleanup runs in reverse, so a failed spec opens the gate before the
				// stop waits on the run that holds it.
				held, gate := make(chan struct{}), make(chan struct{})
				release := sync.OnceFunc(func() { close(gate) })
				DeferCleanup(release)
				Expect(r.Start(ctx, "cmd-1")).To(Succeed())
				DeferCleanup(hookedKV.HookKey(
					[]byte(retrieve(ctx).Key),
					hookkv.Hold(held, gate),
				))
				close(fail)
				Eventually(held).Should(BeClosed())
				started := make(chan error, 1)
				go func() { started <- r.Start(ctx, "cmd-2") }()
				Consistently(started).ShouldNot(Receive())
				release()
				Eventually(started).Should(Receive(BeNil()))
				stat := retrieve(ctx)
				Expect(stat.Details.Running).To(BeTrue())
				Expect(stat.Details.Cmd).To(Equal("cmd-2"))
			},
		)

		Describe("Given a run that fails while a repeat start writes its answer",
			func() {
				// failDuringAnswer holds the commit of the answer to a repeat start
				// until release runs, and ends the run during that hold.
				failDuringAnswer := func(ctx context.Context) (
					r *driver.Runner,
					started chan error,
					release func(),
				) {
					GinkgoHelper()
					fail, ended := make(chan struct{}), make(chan struct{})
					r = open(func(ctx context.Context) error {
						defer close(ended)
						select {
						case <-fail:
							return errors.New("boom")
						case <-ctx.Done():
							return nil
						}
					})
					// Cleanup runs in reverse, so a failed spec opens the gate before
					// the stop waits on the start that holds it.
					held, gate := make(chan struct{}), make(chan struct{})
					release = sync.OnceFunc(func() { close(gate) })
					DeferCleanup(release)
					Expect(r.Start(ctx, "cmd-1")).To(Succeed())
					DeferCleanup(hookedKV.HookKey(
						[]byte(retrieve(ctx).Key),
						hookkv.Hold(held, gate),
					))
					started = make(chan error, 1)
					go func() { started <- r.Start(ctx, "cmd-2") }()
					Eventually(held).Should(BeClosed())
					close(fail)
					Eventually(ended).Should(BeClosed())
					return r, started, release
				}

				It("Should keep the error status of the run", func(ctx SpecContext) {
					_, started, release := failDuringAnswer(ctx)
					Consistently(started).ShouldNot(Receive())
					release()
					Eventually(started).Should(Receive(BeNil()))
					Eventually(func(g Gomega) {
						stat := retrieve(ctx)
						g.Expect(stat.Variant).To(Equal(status.VariantError))
						g.Expect(stat.Message).To(Equal("Failed to run task"))
						g.Expect(stat.Details.Running).To(BeFalse())
					}).Should(Succeed())
				})

				It("Should let a stop finish once the answer commits",
					func(ctx SpecContext) {
						r, started, release := failDuringAnswer(ctx)
						stopped := make(chan error, 1)
						go func() { stopped <- r.Stop(ctx) }()
						Consistently(stopped).ShouldNot(Receive())
						release()
						Eventually(started).Should(Receive(BeNil()))
						// A stop that passes the end of the run returns its error.
						result := Or(BeNil(), MatchError("boom"))
						Eventually(stopped).Should(Receive(result))
					},
				)
			},
		)
	})

	Describe("Report", func() {
		It("Should warn with the text of any error and restore the running status",
			func(ctx SpecContext) {
				r := open(waitRun)
				Expect(r.Start(ctx, "cmd-1")).To(Succeed())
				r.Report(ctx, "Failed to read data", errors.New("flaky"))
				stat := retrieve(ctx)
				Expect(stat.Variant).To(Equal(status.VariantWarning))
				Expect(stat.Message).To(Equal("Failed to read data"))
				Expect(stat.Description).To(Equal("flaky"))
				Expect(stat.Details.Running).To(BeTrue())
				r.Report(ctx, "Failed to read data", nil)
				stat = retrieve(ctx)
				Expect(stat.Variant).To(Equal(status.VariantSuccess))
				Expect(stat.Message).To(Equal("Started task"))
				Expect(stat.Description).To(BeEmpty())
			},
		)

		It("Should warn with the text and data of a Warning, and restore the data",
			func(ctx SpecContext) {
				r := open(waitRun)
				Expect(r.Start(ctx, "cmd-1")).To(Succeed())
				r.Report(ctx, "Failed to read data", driver.Warning{
					Message:     "Skipped 1 of 2 records",
					Description: "Record is not JSON",
					Data:        msgpack.EncodedJSON{"stats": "counts"},
				}.Degraded())
				stat := retrieve(ctx)
				Expect(stat.Variant).To(Equal(status.VariantWarning))
				Expect(stat.Message).To(Equal("Skipped 1 of 2 records"))
				Expect(stat.Description).To(Equal("Record is not JSON"))
				Expect(stat.Details.Data).To(HaveKeyWithValue("stats", "counts"))
				r.Report(ctx, "Failed to read data", nil)
				stat = retrieve(ctx)
				Expect(stat.Message).To(Equal("Started task"))
				Expect(stat.Details.Data).To(BeNil())
			},
		)

		It("Should restore the error status of the run that a warning replaced",
			func(ctx SpecContext) {
				r := open(waitRun)
				Expect(r.Start(ctx, "cmd-1")).To(Succeed())
				r.ReportError(ctx, "Failed to send event", "outage")
				r.Report(ctx, "Broker unreachable", errors.New("dial timeout"))
				r.Report(ctx, "Broker unreachable", errors.New("refused"))
				r.Report(ctx, "Broker unreachable", nil)
				stat := retrieve(ctx)
				Expect(stat.Variant).To(Equal(status.VariantError))
				Expect(stat.Message).To(Equal("Failed to send event"))
				Expect(stat.Description).To(Equal("outage"))
				Expect(stat.Details.Running).To(BeTrue())
				Expect(stat.Details.Cmd).To(Equal(driver.NoCommand))
			},
		)

		It("Should not restore the data of a warning that a later status replaced",
			func(ctx SpecContext) {
				r := open(waitRun)
				Expect(r.Start(ctx, "cmd-1")).To(Succeed())
				r.Report(ctx, "", driver.Warning{
					Message: "Skipped 1 of 1 record",
					Data:    msgpack.EncodedJSON{"stats": "old"},
				}.Degraded())
				r.ReportError(ctx, "Failed to send event", "outage")
				r.Report(ctx, "Node failed", errors.New("details"))
				r.Report(ctx, "Node failed", nil)
				Expect(retrieve(ctx).Details.Data).To(BeEmpty())
			},
		)

		It("Should clear a warning again after its write failed",
			func(ctx SpecContext) {
				r := open(waitRun)
				Expect(r.Start(ctx, "cmd-1")).To(Succeed())
				r.Report(ctx, "Broker unreachable", errors.New("dial timeout"))
				r.Report(hookkv.WithHook(ctx, refuse), "Broker unreachable", nil)
				Expect(retrieve(ctx).Variant).To(Equal(status.VariantWarning))
				r.Report(ctx, "Broker unreachable", nil)
				stat := retrieve(ctx)
				Expect(stat.Variant).To(Equal(status.VariantSuccess))
				Expect(stat.Message).To(Equal("Started task"))
			},
		)

		It("Should write nothing when no warning is active", func(ctx SpecContext) {
			r := open(waitRun)
			Expect(r.Start(ctx, "cmd-1")).To(Succeed())
			r.Report(ctx, "Failed to read data", nil)
			Expect(retrieve(ctx).Details.Cmd).To(Equal("cmd-1"))
		})
	})

	Describe("SetBackground", func() {
		blocked := driver.Warning{Message: "Writes blocked", Description: "Taken"}

		It("Should show under a report of the run until it is cleared",
			func(ctx SpecContext) {
				r := open(waitRun)
				Expect(r.Start(ctx, "cmd-1")).To(Succeed())
				r.SetBackground(ctx, driver.BackgroundGaps, blocked)
				stat := retrieve(ctx)
				Expect(stat.Variant).To(Equal(status.VariantWarning))
				Expect(stat.Message).To(Equal("Writes blocked"))
				Expect(stat.Description).To(Equal("Taken"))
				r.Report(ctx, "Failed to read data", errors.New("flaky"))
				Expect(retrieve(ctx).Message).To(Equal("Failed to read data"))
				r.Report(ctx, "Failed to read data", nil)
				Expect(retrieve(ctx).Message).To(Equal("Writes blocked"))
				r.SetBackground(ctx, driver.BackgroundGaps, driver.Warning{})
				stat = retrieve(ctx)
				Expect(stat.Variant).To(Equal(status.VariantSuccess))
				Expect(stat.Message).To(Equal("Started task"))
			},
		)

		It("Should write the warning again after its write failed",
			func(ctx SpecContext) {
				r := open(waitRun)
				Expect(r.Start(ctx, "cmd-1")).To(Succeed())
				r.SetBackground(
					hookkv.WithHook(ctx, refuse), driver.BackgroundGaps, blocked,
				)
				Expect(retrieve(ctx).Message).To(Equal("Started task"))
				r.SetBackground(ctx, driver.BackgroundGaps, blocked)
				Expect(retrieve(ctx).Message).To(Equal("Writes blocked"))
			},
		)
	})

	Describe("Channel errors", func() {
		var (
			ch    channel.Channel
			chErr error
		)
		BeforeEach(func(ctx SpecContext) {
			ch = channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			chErr = cesium.ChannelError{
				Key: uint32(ch.Key()),
				Err: errors.New("disk full"),
			}
		})
		named := func() string { return fmt.Sprintf("channel %q: disk full", ch.Name) }

		It("Should name the channel of an error that fails a start",
			func(ctx SpecContext) {
				r := MustSucceed(driver.NewRunner(driver.RunnerConfig{
					Channel: channelSvc,
					DB:      db,
					Status:  statusSvc,
					Task:    t,
					Open: func(context.Context) (func(context.Context) error, error) {
						return nil, chErr
					},
				}))
				Expect(r.Start(ctx, "cmd-1")).To(MatchError(chErr))
				stat := retrieve(ctx)
				Expect(stat.Message).To(Equal("Failed to start task"))
				Expect(stat.Description).To(Equal(named()))
			},
		)

		It("Should name the channel of an error that ends a run",
			func(ctx SpecContext) {
				r := open(func(context.Context) error { return chErr })
				Expect(r.Start(ctx, "cmd-1")).To(Succeed())
				Eventually(func(g Gomega) {
					stat := retrieve(ctx)
					g.Expect(stat.Message).To(Equal("Failed to run task"))
					g.Expect(stat.Description).To(Equal(named()))
				}).Should(Succeed())
			},
		)

		It("Should name the channel of an error that a stopped run returns",
			func(ctx SpecContext) {
				r := open(func(ctx context.Context) error {
					<-ctx.Done()
					return chErr
				})
				Expect(r.Start(ctx, "cmd-1")).To(Succeed())
				Expect(r.Exec(ctx, task.Command{Type: "stop", Key: "cmd-2"})).
					To(Succeed())
				stat := retrieve(ctx)
				Expect(stat.Message).To(Equal("Failed to stop task"))
				Expect(stat.Description).To(Equal(named()))
			},
		)

		It("Should name the channel of an error in a warning", func(ctx SpecContext) {
			r := open(waitRun)
			Expect(r.Start(ctx, "cmd-1")).To(Succeed())
			r.Report(ctx, "Failed to read data", chErr)
			stat := retrieve(ctx)
			Expect(stat.Variant).To(Equal(status.VariantWarning))
			Expect(stat.Description).To(Equal(named()))
		})
	})

	Describe("ReportError", func() {
		It("Should write an error status that Report does not clear",
			func(ctx SpecContext) {
				r := open(waitRun)
				Expect(r.Start(ctx, "cmd-1")).To(Succeed())
				r.ReportError(ctx, "Failed to send event", "outage")
				stat := retrieve(ctx)
				Expect(stat.Variant).To(Equal(status.VariantError))
				Expect(stat.Message).To(Equal("Failed to send event"))
				Expect(stat.Description).To(Equal("outage"))
				Expect(stat.Details.Running).To(BeTrue())
				Expect(stat.Details.Cmd).To(Equal(driver.NoCommand))
				r.Report(ctx, "Failed to read data", nil)
				stat = retrieve(ctx)
				Expect(stat.Variant).To(Equal(status.VariantError))
				Expect(stat.Message).To(Equal("Failed to send event"))
				Expect(stat.Description).To(Equal("outage"))
			},
		)
	})

	Describe("ReportState", func() {
		data := msgpack.EncodedJSON{"sent": 1.0}

		DescribeTable("Should take the place of",
			func(
				ctx SpecContext,
				before func(context.Context, *driver.Runner),
				variant status.Variant,
			) {
				r := open(waitRun)
				Expect(r.Start(ctx, "cmd-1")).To(Succeed())
				before(ctx, r)
				r.ReportState(ctx, variant, "Now", "why", data)
				stat := retrieve(ctx)
				Expect(stat.Variant).To(Equal(variant))
				Expect(stat.Message).To(Equal("Now"))
				Expect(stat.Description).To(Equal("why"))
				Expect(stat.Details.Running).To(BeTrue())
				Expect(stat.Details.Cmd).To(Equal(driver.NoCommand))
				Expect(stat.Details.Data).To(Equal(data))
			},
			Entry("an error, with a success", func(
				ctx context.Context, r *driver.Runner,
			) {
				r.ReportError(ctx, "Failed to send event", "outage")
			}, status.VariantSuccess),
			Entry("an error, with a warning", func(
				ctx context.Context, r *driver.Runner,
			) {
				r.ReportError(ctx, "Failed to send event", "outage")
			}, status.VariantWarning),
			Entry("a warning, with a success", func(
				ctx context.Context, r *driver.Runner,
			) {
				r.Report(ctx, "Broker unreachable", errors.New("outage"))
			}, status.VariantSuccess),
			Entry("a success, with an error",
				func(context.Context, *driver.Runner) {}, status.VariantError),
		)

		It("Should let Report clear its warning back to the status before it",
			func(ctx SpecContext) {
				r := open(waitRun)
				Expect(r.Start(ctx, "cmd-1")).To(Succeed())
				r.ReportError(ctx, "Failed to send event", "outage")
				r.ReportState(ctx, status.VariantWarning, "Not sent", "offline", data)
				r.Report(ctx, "", nil)
				Expect(retrieve(ctx).Message).To(Equal("Failed to send event"))
			},
		)

		It("Should write nothing when the task does not run", func(ctx SpecContext) {
			r := open(waitRun)
			Expect(r.Start(ctx, "cmd-1")).To(Succeed())
			Expect(r.Exec(
				ctx, task.Command{Task: t.Key, Type: "stop", Key: "cmd-2"},
			)).To(Succeed())
			before := retrieve(ctx)
			Expect(before.Details.Running).To(BeFalse())
			r.ReportState(ctx, status.VariantError, "Now", "", data)
			Expect(retrieve(ctx)).To(Equal(before))
		})

		It("Should write the same status only once", func(ctx SpecContext) {
			r := open(waitRun)
			Expect(r.Start(ctx, "cmd-1")).To(Succeed())
			r.ReportState(ctx, status.VariantError, "Now", "why", data)
			first := retrieve(ctx).Time
			r.ReportState(
				ctx, status.VariantError, "Now", "why",
				msgpack.EncodedJSON{"sent": 1.0},
			)
			Expect(retrieve(ctx).Time).To(Equal(first))
			r.ReportState(
				ctx, status.VariantError, "Now", "why",
				msgpack.EncodedJSON{"sent": 2.0},
			)
			Expect(retrieve(ctx).Time).To(BeNumerically(">", first))
		})

		It("Should write the same status again after a write that failed",
			func(ctx SpecContext) {
				r := open(waitRun)
				Expect(r.Start(ctx, "cmd-1")).To(Succeed())
				r.ReportState(
					hookkv.WithHook(ctx, refuse), status.VariantError, "Now", "", data,
				)
				Expect(retrieve(ctx).Message).To(Equal("Started task"))
				r.ReportState(ctx, status.VariantError, "Now", "", data)
				Expect(retrieve(ctx).Message).To(Equal("Now"))
			},
		)
	})
})
