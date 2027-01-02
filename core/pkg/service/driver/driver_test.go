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
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/pagerduty"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/lifetime"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// The status keys that watched configs name. A config names its status by a cluster
// key, so each is a UUID.
const (
	stWatch  = "00000000-0000-4000-8000-000000000001"
	stDetach = "00000000-0000-4000-8000-000000000003"
)

// routingKey1 and routingKey2 are the keys of the secrets that the suite creates for
// the routing keys of alert configs.
const (
	routingKey1 = "6c1f4f6e-2b0a-4b8e-9d55-0e3c5f1a7b01"
	routingKey2 = "6c1f4f6e-2b0a-4b8e-9d55-0e3c5f1a7b02"
)

// watchedType is a task type whose config hash covers the message of the status that
// its device field names.
const watchedType = "watched"

// running is a Driver whose Run and RunTasks run. Close stops Run, the tasks, and
// RunTasks in that order, then closes the Driver.
type running struct {
	*driver.Driver
	stop, stopRunTasks func()
}

func (r running) Close(ctx context.Context) error {
	r.stop()
	err := r.StopTasks(ctx)
	r.stopRunTasks()
	return errors.Combine(err, r.Driver.Close())
}

// run runs d on the embedded rack until the spec ends, and returns once d takes
// commands.
func run(ctx context.Context, d *driver.Driver) running {
	GinkgoHelper()
	start := telem.Now()
	r := running{Driver: d, stopRunTasks: StartRun(d.RunTasks)}
	r.stop = StartRun(d.Run)
	DeferCleanup(func(ctx SpecContext) { Expect(r.Close(ctx)).To(Succeed()) })
	Eventually(func(g Gomega) {
		var stat rack.Status
		g.Expect(statusSvc.NewRetrieve[rack.StatusDetails]().
			Where(status.MatchOwners[rack.StatusDetails](coreRack.ResourceID())).
			Entry(&stat).
			Exec(ctx, db)).To(Succeed())
		g.Expect(stat.Details.Running).To(BeTrue())
		g.Expect(stat.Time).To(BeNumerically(">=", start))
	}).Should(Succeed())
	return r
}

var _ = Describe("Driver", func() {
	// Run configures every stored task of the rack, so a task that a spec leaves would
	// race the commands of a later spec.
	BeforeEach(func() {
		DeferCleanup(func(ctx SpecContext) {
			var tasks []task.Task
			Expect(taskService.NewRetrieve().
				Where(task.MatchRacks(coreRack)).
				Entries(&tasks).
				Exec(ctx, db)).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				w := taskService.NewWriter(tx)
				for _, t := range tasks {
					if err := w.Delete(ctx, t.Key, true); err != nil {
						return err
					}
				}
				return nil
			})).To(Succeed())
		})
	})

	embeddedRackKey := func(ctx context.Context) rack.Key {
		GinkgoHelper()
		var r rack.Rack
		Expect(rackService.NewRetrieve().
			Where(rack.And(rack.MatchEmbedded(true), rack.MatchNames("Node 1"))).
			Entry(&r).
			Exec(ctx, db)).To(Succeed())
		return r.Key
	}

	openDriver := func(ctx context.Context, factory driver.Factory) running {
		GinkgoHelper()
		return run(ctx, MustSucceed(driver.Open(ctx, driver.Config{
			DB:        node.DB,
			Rack:      rackService,
			RackKey:   coreRack,
			Task:      taskService,
			Framer:    framerSvc,
			Channel:   channelSvc,
			Status:    statusSvc,
			Factories: []driver.Factory{factory},
			HostKey:   1,
		})))
	}

	openDriverWithInterval := func(
		ctx context.Context,
		interval time.Duration,
	) running {
		GinkgoHelper()
		return run(ctx, MustSucceed(driver.Open(ctx, driver.Config{
			DB:                node.DB,
			Rack:              rackService,
			RackKey:           coreRack,
			Task:              taskService,
			Framer:            framerSvc,
			Channel:           channelSvc,
			Status:            statusSvc,
			Factories:         []driver.Factory{&mockFactory{name: "test"}},
			HostKey:           1,
			HeartbeatInterval: interval,
		})))
	}

	renameRack := func(ctx context.Context, key rack.Key, name string) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return rackService.NewWriter(tx).Rename(ctx, key, name)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return rackService.NewWriter(tx).Rename(ctx, key, "Node 1")
			})).To(Succeed())
		})
	}

	newTask := func(rackKey rack.Key) task.Task {
		return task.Task{
			Key:  uuid.New(),
			Rack: new(rackKey),
			Name: uuid.New().String(),
			Type: pagerduty.AlertTaskType,
		}
	}

	setTask := func(ctx context.Context, key task.Key, path []string, value any) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := taskService.NewWriter(tx).Apply(
				ctx,
				key,
				task.NewSetAction(task.SetPayload{Path: path, Value: value}),
			)
			return err
		})).To(Succeed())
	}

	writeCommand := func(ctx context.Context, cmd task.Command) {
		GinkgoHelper()
		w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
			Keys:           channel.Keys{taskService.CommandChannelKey()},
			Start:          telem.Now(),
			ControlSubject: testSubject,
		}))
		defer func() { Expect(w.Close()).To(Succeed()) }()
		Expect(w.Write(frame.NewUnary(
			taskService.CommandChannelKey(),
			MustSucceed(telem.NewJSONSeriesV(cmd)),
		))).To(BeTrue())
	}

	Describe("Open", func() {
		It("should create driver with valid config", func(ctx SpecContext) {
			driver := openDriver(ctx, &mockFactory{name: "test"})
			Expect(driver).ToNot(BeNil())
			Expect(embeddedRackKey(ctx)).ToNot(BeZero())
		})

		It("should fail for a rack that does not exist", func(ctx SpecContext) {
			Expect(driver.Open(ctx, driver.Config{
				DB:        node.DB,
				Rack:      rackService,
				RackKey:   9999,
				Task:      taskService,
				Framer:    framerSvc,
				Channel:   channelSvc,
				Status:    statusSvc,
				Factories: []driver.Factory{&mockFactory{name: "test"}},
				HostKey:   1,
			})).Error().To(MatchError(query.ErrNotFound))
		})

		It(
			"should set integrations on the rack from factory names",
			func(ctx SpecContext) {
				MustOpen(driver.Open(ctx, driver.Config{
					DB:      node.DB,
					Rack:    rackService,
					RackKey: coreRack,
					Task:    taskService,
					Framer:  framerSvc,
					Channel: channelSvc,
					Status:  statusSvc,
					Factories: []driver.Factory{
						&mockFactory{name: "arc"},
						&mockFactory{name: "opc"},
					},
					HostKey: 1,
				}))
				var r rack.Rack
				Expect(rackService.NewRetrieve().
					Where(rack.And(rack.MatchEmbedded(true), rack.MatchNames("Node 1"))).
					Entry(&r).
					Exec(ctx, db)).To(Succeed())
				Expect(r.Integrations).To(Equal([]rack.Integration{"arc", "opc"}))
			},
		)

		It("should set the Core version on the rack", func(ctx SpecContext) {
			openDriverWithInterval(ctx, time.Second)
			var r rack.Rack
			Expect(rackService.NewRetrieve().
				Where(rack.MatchKeys(embeddedRackKey(ctx))).
				Entry(&r).
				Exec(ctx, db)).To(Succeed())
			Expect(r.Version).To(HaveValue(Equal(version.Get())))
		})

		It(
			"should update integrations on existing rack when reopened with different factories",
			func(ctx SpecContext) {
				d1 := run(ctx, MustSucceed(driver.Open(ctx, driver.Config{
					DB:        node.DB,
					Rack:      rackService,
					RackKey:   coreRack,
					Task:      taskService,
					Framer:    framerSvc,
					Channel:   channelSvc,
					Status:    statusSvc,
					Factories: []driver.Factory{&mockFactory{name: "arc"}},
					HostKey:   1,
				})))
				Expect(d1.Close(ctx)).To(Succeed())

				MustOpen(driver.Open(ctx, driver.Config{
					DB:      node.DB,
					Rack:    rackService,
					RackKey: coreRack,
					Task:    taskService,
					Framer:  framerSvc,
					Channel: channelSvc,
					Status:  statusSvc,
					Factories: []driver.Factory{
						&mockFactory{name: "arc"},
						&mockFactory{name: "ni"},
						&mockFactory{name: "opc"},
					},
					HostKey: 1,
				}))

				var r rack.Rack
				Expect(rackService.NewRetrieve().
					Where(rack.And(rack.MatchEmbedded(true), rack.MatchNames("Node 1"))).
					Entry(&r).
					Exec(ctx, db)).To(Succeed())
				Expect(r.Integrations).To(Equal([]rack.Integration{"arc", "ni", "opc"}))
			},
		)

		It("should reuse a renamed rack when reopened", func(ctx SpecContext) {
			d1 := openDriverWithInterval(ctx, time.Second)
			key := embeddedRackKey(ctx)
			Expect(d1.Close(ctx)).To(Succeed())
			renameRack(ctx, key, "Renamed Driver")
			openDriverWithInterval(ctx, time.Second)
			var r rack.Rack
			Expect(rackService.NewRetrieve().
				Where(rack.MatchKeys(key)).
				Entry(&r).
				Exec(ctx, db)).To(Succeed())
			Expect(r.Name).To(Equal("Renamed Driver"))
			Expect(rackService.NewRetrieve().
				Where(rack.And(rack.MatchEmbedded(true), rack.MatchNames("Node 1"))).
				Exists(ctx, db)).To(BeFalse())
		})

		It("should fail with invalid config", func(ctx SpecContext) {
			Expect(
				driver.Open(ctx, driver.Config{}),
			).Error().
				To(MatchError(ContainSubstring("must be non-nil")))
		})

		It(
			"should return nil from Run when ctx ends while it configures tasks",
			func(ctx SpecContext) {
				cfg := driver.Config{
					DB:        node.DB,
					Rack:      rackService,
					RackKey:   coreRack,
					Task:      taskService,
					Framer:    framerSvc,
					Channel:   channelSvc,
					Status:    statusSvc,
					Factories: []driver.Factory{&mockFactory{name: "test"}},
					HostKey:   1,
				}
				Expect(MustSucceed(driver.Open(ctx, cfg)).Close()).To(Succeed())
				t := newTask(embeddedRackKey(ctx))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				cCtx, cancel := context.WithCancel(ctx)
				cfg.Factories = []driver.Factory{&mockFactory{
					name: "test",
					configureFunc: func(context.Context, task.Task) (driver.Task, error) {
						cancel()
						return nil, driver.ErrTaskNotHandled
					},
				}}
				d := DeferClose(MustSucceed(driver.Open(ctx, cfg)))
				Expect(d.Run(cCtx)).To(Succeed())
			},
			NodeTimeout(10*time.Second),
		)

		It("Should give each factory the slots of its task", func(ctx SpecContext) {
			t := newTask(coreRack)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return taskService.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			slots := []task.ChannelSlot{{Channel: new(channel.Key(12)), Unit: "bar"}}
			configured := make(chan task.Task, 1)
			run(ctx, MustSucceed(driver.Open(ctx, driver.Config{
				DB:      node.DB,
				Rack:    rackService,
				RackKey: coreRack,
				Task:    taskService,
				Framer:  framerSvc,
				Channel: channelSvc,
				Status:  statusSvc,
				Factories: []driver.Factory{&mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						configured <- t
						return nil, driver.ErrTaskNotHandled
					},
				}},
				HostKey: 1,
				Slots: func(
					_ context.Context,
					_ gorp.Snapshot,
					planned task.Task,
				) ([]task.ChannelSlot, error) {
					Expect(planned.Key).To(Equal(t.Key))
					return slots, nil
				},
			})))
			var got task.Task
			Eventually(configured).Should(Receive(&got))
			Expect(got.Key).To(Equal(t.Key))
			Expect(got.ChannelSlots).To(Equal(slots))
		})

		It(
			"should configure no task when ctx ends before Run configures",
			func(ctx SpecContext) {
				cfg := driver.Config{
					DB:        node.DB,
					Rack:      rackService,
					RackKey:   coreRack,
					Task:      taskService,
					Framer:    framerSvc,
					Channel:   channelSvc,
					Status:    statusSvc,
					Factories: []driver.Factory{&mockFactory{name: "test"}},
					HostKey:   1,
				}
				Expect(MustSucceed(driver.Open(ctx, cfg)).Close()).To(Succeed())
				t := newTask(embeddedRackKey(ctx))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				var configured atomic.Bool
				cfg.Factories = []driver.Factory{&mockFactory{
					name: "test",
					configureFunc: func(context.Context, task.Task) (driver.Task, error) {
						configured.Store(true)
						return nil, driver.ErrTaskNotHandled
					},
				}}
				cCtx, cancel := context.WithCancel(ctx)
				defer cancel()
				// This log line is the last point that can cancel before the factories
				// run.
				core, logs := observer.New(zap.InfoLevel)
				logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
					ZapLogger: zap.New(core, zap.Hooks(func(e zapcore.Entry) error {
						if e.Message == "configuring existing tasks" {
							cancel()
						}
						return nil
					})),
				}))
				cfg.Instrumentation = alamos.New("test", alamos.WithLogger(logger))
				d := DeferClose(MustSucceed(driver.Open(ctx, cfg)))
				Expect(d.Run(cCtx)).To(Succeed())
				Expect(configured.Load()).To(BeFalse())
				Expect(
					logs.FilterMessage("failed to configure task").Len(),
				).To(BeZero())
			},
			NodeTimeout(10*time.Second),
		)
	})

	Describe("Run", func() {
		It("Should return an error when called twice", func(ctx SpecContext) {
			d := openDriver(ctx, &mockFactory{name: "test"})
			Expect(d.Run(ctx)).To(MatchError(ContainSubstring("run called twice")))
		})

		It("Should not close while Run runs", func(ctx SpecContext) {
			d := openDriver(ctx, &mockFactory{name: "test"})
			d.stopRunTasks()
			Expect(d.Driver.Close()).
				To(MatchError(ContainSubstring("close called while Run runs")))
		})

		It("Should not close while RunTasks runs", func(ctx SpecContext) {
			d := openDriver(ctx, &mockFactory{name: "test"})
			d.stop()
			Expect(d.Driver.Close()).
				To(MatchError(ContainSubstring("close called while Run runs")))
		})

		It("Should return an error when RunTasks is called twice", func(
			ctx SpecContext,
		) {
			d := openDriver(ctx, &mockFactory{name: "test"})
			Expect(d.RunTasks(ctx)).
				To(MatchError(ContainSubstring("run called twice")))
		})

		It("Should return nil when ctx ended before Run", func(ctx SpecContext) {
			d := DeferClose(MustSucceed(driver.Open(ctx, driver.Config{
				DB:        node.DB,
				Rack:      rackService,
				RackKey:   coreRack,
				Task:      taskService,
				Framer:    framerSvc,
				Channel:   channelSvc,
				Status:    statusSvc,
				Factories: []driver.Factory{&mockFactory{name: "test"}},
				HostKey:   1,
			})))
			runCtx, cancel := context.WithCancelCause(ctx)
			cancel(errors.New("stopped"))
			Expect(d.Run(runCtx)).To(Succeed())
		})

		It("Should close Ready once Run takes commands", func(ctx SpecContext) {
			d := openDriver(ctx, &mockFactory{name: "test"})
			Expect(d.Ready()).To(BeClosed())
		})

		It("Should log once Run has configured the stored tasks", func(
			ctx SpecContext,
		) {
			t := task.Task{
				Rack: new(coreRack),
				Name: uuid.New().String(),
				Type: pagerduty.AlertTaskType,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return taskService.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Delete(ctx, t.Key, false)
				})).To(Succeed())
			})
			configuring := make(chan struct{})
			gate := make(chan struct{})
			core, logs := observer.New(zap.InfoLevel)
			logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
				ZapLogger: zap.New(core),
			}))
			run(ctx, MustSucceed(driver.Open(ctx, driver.Config{
				Instrumentation: alamos.New("test", alamos.WithLogger(logger)),
				DB:              node.DB,
				Rack:            rackService,
				RackKey:         coreRack,
				Task:            taskService,
				Framer:          framerSvc,
				Channel:         channelSvc,
				Status:          statusSvc,
				Factories: []driver.Factory{&mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						st task.Task,
					) (driver.Task, error) {
						if st.Key != t.Key {
							return nil, driver.ErrTaskNotHandled
						}
						close(configuring)
						<-gate
						return &mockTask{key: st.Key}, nil
					},
				}},
				HostKey: 1,
			})))
			configured := func() int {
				return logs.FilterMessage("configured existing tasks").Len()
			}
			// The gate opens before Run stops, so a failed spec does not hang.
			openGate := sync.OnceFunc(func() { close(gate) })
			DeferCleanup(openGate)
			Eventually(configuring).Should(BeClosed())
			Expect(configured()).To(BeZero())
			openGate()
			Eventually(configured).Should(Equal(1))
		})

		It("Should return an error when called after Close", func(ctx SpecContext) {
			d := openDriver(ctx, &mockFactory{name: "test"})
			Expect(d.Close(ctx)).To(Succeed())
			Expect(d.Run(ctx)).
				To(MatchError(ContainSubstring("run called after close")))
			Expect(d.RunTasks(ctx)).
				To(MatchError(ContainSubstring("run called after close")))
		})
	})

	Describe("Task runs", func() {
		// runFactory builds the task of key with a Run that closes running, then
		// returns when its ctx ends. A Stop closes stopped while Run runs.
		runFactory := func(
			key task.Key,
			running, returned, stopped chan struct{},
		) driver.Factory {
			return &mockFactory{
				name: "test",
				configureFunc: func(_ context.Context, t task.Task) (driver.Task, error) {
					if t.Key != key {
						return &mockTask{key: t.Key}, nil
					}
					return &mockTask{
						key: t.Key,
						runFunc: func(ctx context.Context) error {
							close(running)
							<-ctx.Done()
							close(returned)
							return nil
						},
						stopFunc: func(context.Context) error {
							select {
							case <-returned:
								return errors.New("stopped after Run returned")
							default:
								close(stopped)
								return nil
							}
						},
					}, nil
				},
			}
		}

		It("should run a started task until a delete stops it", func(ctx SpecContext) {
			t := newTask(embeddedRackKey(ctx))
			var (
				running  = make(chan struct{})
				returned = make(chan struct{})
				stopped  = make(chan struct{})
			)
			openDriver(ctx, runFactory(t.Key, running, returned, stopped))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return taskService.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			writeCommand(ctx, task.Command{Task: t.Key, Type: "start", Key: "cmd"})
			Eventually(running).Should(BeClosed())
			Consistently(returned, 20*time.Millisecond).ShouldNot(BeClosed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return taskService.NewWriter(tx).Delete(ctx, t.Key, false)
			})).To(Succeed())
			Eventually(stopped).Should(BeClosed())
		})

		It("should run a stored task once Run starts", func(ctx SpecContext) {
			t := newTask(embeddedRackKey(ctx))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return taskService.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Delete(ctx, t.Key, false)
				})).To(Succeed())
			})
			var (
				running  = make(chan struct{})
				returned = make(chan struct{})
				stopped  = make(chan struct{})
			)
			d := openDriver(ctx, runFactory(t.Key, running, returned, stopped))
			Eventually(running).Should(BeClosed())
			// A task runs on when Driver.Run returns, until StopTasks.
			d.stop()
			Consistently(returned, 20*time.Millisecond).ShouldNot(BeClosed())
			Expect(d.Close(ctx)).To(Succeed())
			Expect(stopped).To(BeClosed())
			Expect(returned).To(BeClosed())
		})

		It(
			"should log a task Run that fails and keep taking commands",
			func(ctx SpecContext) {
				core, logs := observer.New(zap.ErrorLevel)
				logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
					ZapLogger: zap.New(core),
				}))
				var (
					t     = newTask(embeddedRackKey(ctx))
					execs atomic.Int32
				)
				factory := &mockFactory{
					name: "test",
					configureFunc: func(_ context.Context, cfg task.Task) (driver.Task, error) {
						if cfg.Key != t.Key {
							return &mockTask{key: cfg.Key}, nil
						}
						return &mockTask{
							key:     cfg.Key,
							runFunc: func(context.Context) error { return errors.New("run failed") },
							execFunc: func(context.Context, task.Command) error {
								execs.Add(1)
								return nil
							},
						}, nil
					},
				}
				run(ctx, MustSucceed(driver.Open(ctx, driver.Config{
					Instrumentation: alamos.New("test", alamos.WithLogger(logger)),
					DB:              node.DB,
					Rack:            rackService,
					RackKey:         coreRack,
					Task:            taskService,
					Framer:          framerSvc,
					Channel:         channelSvc,
					Status:          statusSvc,
					Factories:       []driver.Factory{factory},
					HostKey:         1,
				})))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-1"},
				)
				Eventually(func() int {
					return logs.FilterMessage("task run failed").Len()
				}).Should(Equal(1))
				writeCommand(ctx, task.Command{Task: t.Key, Type: "scan", Key: "cmd-2"})
				Eventually(execs.Load).Should(Equal(int32(2)))
			},
		)

		It(
			"should hold a command for a stored task until it configures",
			func(ctx SpecContext) {
				t := newTask(embeddedRackKey(ctx))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				DeferCleanup(func(ctx SpecContext) {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return taskService.NewWriter(tx).Delete(ctx, t.Key, false)
					})).To(Succeed())
				})
				var (
					configs     atomic.Int32
					execs       atomic.Int32
					configuring = make(chan struct{})
					release     = make(chan struct{})
				)
				factory := &mockFactory{
					name: "test",
					configureFunc: func(ctx context.Context, cfg task.Task) (driver.Task, error) {
						if cfg.Key == t.Key && configs.Add(1) == 1 {
							close(configuring)
							select {
							case <-release:
							case <-ctx.Done():
								return nil, ctx.Err()
							}
						}
						return &mockTask{
							key: cfg.Key,
							execFunc: func(context.Context, task.Command) error {
								execs.Add(1)
								return nil
							},
						}, nil
					},
				}
				openDriver(ctx, factory)
				Eventually(configuring).Should(BeClosed())
				writeCommand(ctx, task.Command{Task: t.Key, Type: "start", Key: "cmd"})
				Consistently(execs.Load, 50*time.Millisecond).Should(BeZero())
				close(release)
				Eventually(execs.Load).Should(Equal(int32(1)))
				Expect(configs.Load()).To(Equal(int32(1)))
			},
		)
	})

	Describe("Initial tasks", func() {
		retrieveAlertTasks := func(ctx context.Context) []task.Task {
			GinkgoHelper()
			var tasks []task.Task
			Expect(taskService.NewRetrieve().
				Where(task.And(
					task.MatchRacks(embeddedRackKey(ctx)),
					task.MatchTypes(pagerduty.AlertTaskType),
				)).
				Entries(&tasks).
				Exec(ctx, db)).To(Succeed())
			return tasks
		}

		It("should create and configure a task once per rack", func(ctx SpecContext) {
			var configured sync.Map
			factory := &mockFactory{
				name: "test",
				initialTasks: []task.Task{
					{Name: "Scanner", Type: pagerduty.AlertTaskType},
				},
				configureFunc: func(_ context.Context, t task.Task) (driver.Task, error) {
					configured.Store(t.Key, true)
					return &mockTask{key: t.Key}, nil
				},
			}
			d := openDriver(ctx, factory)
			tasks := retrieveAlertTasks(ctx)
			Expect(tasks).To(HaveLen(1))
			Expect(tasks[0].Name).To(Equal("Scanner"))
			Expect(tasks[0].Internal).To(BeTrue())
			Eventually(func() bool {
				_, ok := configured.Load(tasks[0].Key)
				return ok
			}).Should(BeTrue())
			Expect(d.Close(ctx)).To(Succeed())

			openDriver(ctx, factory)
			Expect(retrieveAlertTasks(ctx)).To(HaveLen(1))
		})

		It("should fail to open when the task type is unknown", func(ctx SpecContext) {
			Expect(driver.Open(ctx, driver.Config{
				DB:      node.DB,
				Rack:    rackService,
				RackKey: coreRack,
				Task:    taskService,
				Framer:  framerSvc,
				Channel: channelSvc,
				Status:  statusSvc,
				Factories: []driver.Factory{&mockFactory{
					name:         "test",
					initialTasks: []task.Task{{Name: "Scanner", Type: "unknown_scan"}},
				}},
				HostKey: 1,
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(
					ContainSubstring("failed to create initial unknown_scan task"),
				),
			))
		})
	})

	Describe("Task Management", func() {
		It("should configure on start command, not on create", func(ctx SpecContext) {
			var (
				configuredTask atomic.Pointer[mockTask]
				taskKey        atomic.Value
			)
			factory := &mockFactory{
				name: "test",
				configureFunc: func(
					_ context.Context,
					t task.Task,
				) (driver.Task, error) {
					mt := &mockTask{key: t.Key}
					if t.Key == taskKey.Load() {
						configuredTask.Store(mt)
					}
					return mt, nil
				},
			}
			openDriver(ctx, factory)

			t := newTask(embeddedRackKey(ctx))
			taskKey.Store(t.Key)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return taskService.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			Consistently(
				func() bool { return configuredTask.Load() != nil },
			).Should(BeFalse())

			writeCommand(ctx, task.Command{Task: t.Key, Type: "start", Key: "cmd-1"})
			Eventually(
				func() bool { return configuredTask.Load() != nil },
			).Should(BeTrue())
			Expect(configuredTask.Load().key).To(Equal(t.Key))
		})

		It(
			"should not write a status when the started task does not exist",
			func(ctx SpecContext) {
				var (
					configured atomic.Bool
					taskKey    atomic.Value
				)
				factory := &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						if t.Key == taskKey.Load() {
							configured.Store(true)
						}
						return &mockTask{key: t.Key}, nil
					},
				}
				openDriver(ctx, factory)

				// Never created: the deploy fetch fails with not-found, which
				// must stay silent so the Driver cannot recreate a status the
				// delete removed.
				ghost := uuid.New()
				writeCommand(
					ctx,
					task.Command{Task: ghost, Type: "start", Key: "ghost-cmd"},
				)
				// Commands process in order: once this start configures, the
				// ghost start was handled.
				t := newTask(embeddedRackKey(ctx))
				taskKey.Store(t.Key)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-1"},
				)
				Eventually(func() bool { return configured.Load() }).Should(BeTrue())

				var stat task.Status
				Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](
						task.ResourceID(ghost),
					)).
					Entry(&stat).
					Exec(ctx, db)).To(MatchError(query.ErrNotFound))
			},
		)

		It(
			"should rebuild the task when the stored config changes between starts",
			func(ctx SpecContext) {
				var (
					stopCount   atomic.Int32
					configCount atomic.Int32
					taskKey     atomic.Value
				)
				factory := &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						if t.Key == taskKey.Load() {
							configCount.Add(1)
						}
						return &mockTask{
							key: t.Key,
							stopFunc: func(context.Context) error {
								if t.Key == taskKey.Load() {
									stopCount.Add(1)
								}
								return nil
							},
						}, nil
					},
				}
				openDriver(ctx, factory)

				t := newTask(embeddedRackKey(ctx))
				t.Config = map[string]any{"routing_key": routingKey1}
				taskKey.Store(t.Key)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())

				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-1"},
				)
				Eventually(
					func() int32 { return configCount.Load() },
				).Should(Equal(int32(1)))

				// Same stored config: a second start runs the live instance as-is.
				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-2"},
				)
				Consistently(
					func() int32 { return configCount.Load() },
				).Should(Equal(int32(1)))
				Expect(stopCount.Load()).To(BeZero())

				setTask(ctx, t.Key, []string{"config", "routing_key"}, routingKey2)

				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-3"},
				)
				Eventually(
					func() int32 { return configCount.Load() },
				).Should(Equal(int32(2)))
				// The Driver stops the old task only after the new one configures.
				Eventually(stopCount.Load).Should(Equal(int32(1)))
			},
		)

		It(
			"should rebuild the task when a delete detaches its stored config",
			func(ctx SpecContext) {
				var (
					configCount atomic.Int32
					config      atomic.Value
					taskKey     atomic.Value
				)
				openDriver(ctx, &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						if t.Key == taskKey.Load() {
							config.Store(t.Config)
							configCount.Add(1)
						}
						return &mockTask{key: t.Key}, nil
					},
				})
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return statusSvc.NewWriter(tx).Set(ctx, &status.Status[any]{
						Key:     stDetach,
						Name:    stDetach,
						Variant: status.VariantInfo,
						Time:    telem.Now(),
					})
				})).To(Succeed())
				t := newTask(embeddedRackKey(ctx))
				t.Config = map[string]any{
					"routing_key": routingKey1,
					"alerts": []any{
						map[string]any{"key": "a", "status": stDetach},
					},
				}
				taskKey.Store(t.Key)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-1"},
				)
				Eventually(configCount.Load).Should(Equal(int32(1)))

				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return statusSvc.NewWriter(tx).Delete(ctx, stDetach)
				})).To(Succeed())
				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-2"},
				)
				Eventually(configCount.Load).Should(Equal(int32(2)))
				Expect(config.Load()).To(HaveKeyWithValue(
					"alerts",
					HaveExactElements(HaveKeyWithValue("status", "")),
				))
			},
		)

		It(
			"should rebuild the task when a record its config uses changes the hash",
			func(ctx SpecContext) {
				var (
					configCount atomic.Int32
					taskKey     atomic.Value
				)
				openDriver(ctx, &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						if t.Key == taskKey.Load() {
							configCount.Add(1)
						}
						return &mockTask{key: t.Key}, nil
					},
				})
				setWatched := func(message string) {
					GinkgoHelper()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return statusSvc.NewWriter(tx).Set(ctx, &status.Status[any]{
							Key:     stWatch,
							Name:    stWatch,
							Message: message,
							Variant: status.VariantInfo,
							Time:    telem.Now(),
						})
					})).To(Succeed())
				}
				setWatched("a")
				t := newTask(embeddedRackKey(ctx))
				t.Type = watchedType
				t.Config = map[string]any{"device": stWatch}
				taskKey.Store(t.Key)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-1"},
				)
				Eventually(configCount.Load).Should(Equal(int32(1)))

				setWatched("b")
				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-2"},
				)
				Eventually(configCount.Load).Should(Equal(int32(2)))
			},
		)

		It(
			"should not rebuild when only metadata changes between starts",
			func(ctx SpecContext) {
				var (
					configCount atomic.Int32
					execCount   atomic.Int32
					taskKey     atomic.Value
				)
				factory := &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						if t.Key == taskKey.Load() {
							configCount.Add(1)
						}
						return &mockTask{
							key: t.Key,
							execFunc: func(context.Context, task.Command) error {
								execCount.Add(1)
								return nil
							},
						}, nil
					},
				}
				openDriver(ctx, factory)

				t := newTask(embeddedRackKey(ctx))
				t.Config = map[string]any{"routing_key": routingKey1}
				taskKey.Store(t.Key)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())

				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-1"},
				)
				Eventually(
					func() int32 { return execCount.Load() },
				).Should(Equal(int32(1)))

				t.Name = "Renamed Task"
				setTask(ctx, t.Key, []string{"name"}, t.Name)

				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-2"},
				)
				Eventually(
					func() int32 { return execCount.Load() },
				).Should(Equal(int32(2)))
				Expect(configCount.Load()).To(Equal(int32(1)))
			},
		)

		It(
			"should ignore start commands for tasks on other racks",
			func(ctx SpecContext) {
				var (
					configured atomic.Bool
					taskKey    atomic.Value
				)
				factory := &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						if t.Key == taskKey.Load() {
							configured.Store(true)
						}
						return &mockTask{key: t.Key}, nil
					},
				}
				openDriver(ctx, factory)

				otherRack := rack.Rack{Name: "Other Rack"}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return rackService.NewWriter(tx).Create(ctx, &otherRack)
				})).To(Succeed())

				t := newTask(otherRack.Key)
				taskKey.Store(t.Key)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())

				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-1"},
				)
				Consistently(configured.Load).Should(BeFalse())
			},
		)

		It(
			"should stop the live instance when a started task moves to another rack",
			func(ctx SpecContext) {
				var (
					stopped   atomic.Bool
					execCount atomic.Int32
					taskKey   atomic.Value
				)
				factory := &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						return &mockTask{
							key: t.Key,
							execFunc: func(context.Context, task.Command) error {
								execCount.Add(1)
								return nil
							},
							stopFunc: func(context.Context) error {
								if t.Key == taskKey.Load() {
									stopped.Store(true)
								}
								return nil
							},
						}, nil
					},
				}
				openDriver(ctx, factory)

				t := newTask(embeddedRackKey(ctx))
				taskKey.Store(t.Key)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-1"},
				)
				Eventually(
					func() int32 { return execCount.Load() },
				).Should(Equal(int32(1)))

				otherRack := rack.Rack{Name: "Move Target Rack"}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return rackService.NewWriter(tx).Create(ctx, &otherRack)
				})).To(Succeed())
				t.Rack = new(otherRack.Key)
				setTask(ctx, t.Key, []string{"rack"}, t.Rack)

				// The redeploy start lands on the new rack; for this Driver it is the
				// teardown signal for the instance it still holds.
				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-2"},
				)
				Eventually(func() bool { return stopped.Load() }).Should(BeTrue())
			},
		)

		Describe("Pinned start", func() {
			var (
				configured *atomic.Int32
				t          task.Task
			)
			BeforeEach(func(ctx SpecContext) {
				count, key := &atomic.Int32{}, &atomic.Value{}
				configured = count
				openDriver(ctx, &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						cfgTask task.Task,
					) (driver.Task, error) {
						if cfgTask.Key == key.Load() {
							count.Add(1)
						}
						return &mockTask{key: cfgTask.Key}, nil
					},
				})
				t = newTask(embeddedRackKey(ctx))
				key.Store(t.Key)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
			})
			retrieveStatus := func(ctx context.Context, g Gomega) task.Status {
				GinkgoHelper()
				var stat task.Status
				g.Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](
						t.ResourceID(),
					)).
					Entry(&stat).
					Exec(ctx, db)).To(Succeed())
				return stat
			}

			It("should start a task whose stored config has the pinned hash", func(
				ctx SpecContext,
			) {
				writeCommand(ctx, task.Command{
					Task:       t.Key,
					Type:       "start",
					Key:        "cmd-pinned",
					ConfigHash: t.ConfigHash,
					Pinned:     true,
				})
				Eventually(configured.Load).Should(Equal(int32(1)))
			})

			It("should refuse a start whose pinned hash is stale", func(
				ctx SpecContext,
			) {
				writeCommand(ctx, task.Command{
					Task:       t.Key,
					Type:       "start",
					Key:        "cmd-stale",
					ConfigHash: "stale",
					Pinned:     true,
				})
				Eventually(func(g Gomega) {
					stat := retrieveStatus(ctx, g)
					g.Expect(stat.Details.Cmd).To(Equal("cmd-stale"))
					g.Expect(stat.Variant).To(Equal(status.VariantWarning))
					g.Expect(stat.Message).To(Equal("Config changed"))
					g.Expect(stat.Description).
						To(ContainSubstring("Review the task, then start it again."))
				}).Should(Succeed())
				Expect(configured.Load()).To(BeZero())
			})

			It("should keep the running state and config hash of a refused start", func(
				ctx SpecContext,
			) {
				details := task.NewStatusDetails(t, true)
				details.ConfigHash = "deployed"
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return statusSvc.NewWriter(tx).Set(ctx, &task.Status{
						Owner:   new(t.ResourceID()),
						Name:    t.Name,
						Time:    telem.Now(),
						Variant: status.VariantSuccess,
						Message: "Task running",
						Details: details,
					})
				})).To(Succeed())
				writeCommand(ctx, task.Command{
					Task:       t.Key,
					Type:       "start",
					Key:        "cmd-stale",
					ConfigHash: "stale",
					Pinned:     true,
				})
				Eventually(func(g Gomega) {
					stat := retrieveStatus(ctx, g)
					g.Expect(stat.Details.Cmd).To(Equal("cmd-stale"))
					g.Expect(stat.Variant).To(Equal(status.VariantWarning))
					g.Expect(stat.Details.Running).To(BeTrue())
					g.Expect(stat.Details.ConfigHash).To(Equal("deployed"))
				}).Should(Succeed())
			})

			It(
				"should not claim a config hash for a refused start with no status",
				func(
					ctx SpecContext,
				) {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return statusSvc.NewWriter(tx).DeleteOwned(ctx, t.ResourceID())
					})).
						To(Succeed())
					writeCommand(ctx, task.Command{
						Task:       t.Key,
						Type:       "start",
						Key:        "cmd-stale",
						ConfigHash: "stale",
						Pinned:     true,
					})
					Eventually(func(g Gomega) {
						stat := retrieveStatus(ctx, g)
						g.Expect(stat.Details.Cmd).To(Equal("cmd-stale"))
						g.Expect(stat.Variant).To(Equal(status.VariantWarning))
						g.Expect(stat.Details.Running).To(BeFalse())
						g.Expect(stat.Details.ConfigHash).To(BeEmpty())
					}).Should(Succeed())
				},
			)

			It("should deploy the stored config for an unpinned stale hash", func(
				ctx SpecContext,
			) {
				writeCommand(ctx, task.Command{
					Task:       t.Key,
					Type:       "start",
					Key:        "cmd-unpinned",
					ConfigHash: "stale",
				})
				Eventually(configured.Load).Should(Equal(int32(1)))
			})
		})

		It("should delete task and stop it", func(ctx SpecContext) {
			var (
				stopped    atomic.Bool
				configured atomic.Bool
				taskKey    atomic.Value
			)
			factory := &mockFactory{
				name: "test",
				configureFunc: func(
					_ context.Context,
					t task.Task,
				) (driver.Task, error) {
					if t.Key == taskKey.Load() {
						configured.Store(true)
					}
					return &mockTask{
						key: t.Key,
						stopFunc: func(context.Context) error {
							if t.Key == taskKey.Load() {
								stopped.Store(true)
							}
							return nil
						},
					}, nil
				},
			}
			openDriver(ctx, factory)

			t := newTask(embeddedRackKey(ctx))
			taskKey.Store(t.Key)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return taskService.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			writeCommand(ctx, task.Command{Task: t.Key, Type: "start", Key: "cmd-1"})

			Eventually(func() bool { return configured.Load() }).Should(BeTrue())
			Expect(stopped.Load()).To(BeFalse())

			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return taskService.NewWriter(tx).Delete(ctx, t.Key, false)
			})).To(Succeed())
			Eventually(func() bool { return stopped.Load() }).Should(BeTrue())
		})

		It(
			"should stop, then end the run of, a task deleted while it deploys",
			func(ctx SpecContext) {
				var (
					stopped     atomic.Bool
					endedLast   atomic.Bool
					taskKey     atomic.Value
					configuring = make(chan struct{})
					released    = make(chan struct{})
				)
				factory := &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						if t.Key == taskKey.Load() {
							close(configuring)
							<-released
						}
						return &mockTask{
							key: t.Key,
							runFunc: func(ctx context.Context) error {
								<-ctx.Done()
								if t.Key == taskKey.Load() {
									endedLast.Store(stopped.Load())
								}
								return nil
							},
							stopFunc: func(context.Context) error {
								if t.Key == taskKey.Load() {
									stopped.Store(true)
								}
								return nil
							},
						}, nil
					},
				}
				openDriver(ctx, factory)
				t := newTask(embeddedRackKey(ctx))
				taskKey.Store(t.Key)
				Expect(gorp.NewCreate[task.Key, *task.Task]().Entry(&t).Exec(ctx, db)).
					To(Succeed())
				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-1"},
				)
				Eventually(configuring).Should(BeClosed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Delete(ctx, t.Key, false)
				})).To(Succeed())
				close(released)
				Eventually(endedLast.Load).Should(BeTrue())
			},
		)

		It(
			"should stop each task that a commit deletes while a stop blocks",
			func(ctx SpecContext) {
				var (
					mu         sync.Mutex
					stopped    = make(set.Set[task.Key])
					configured = make(set.Set[task.Key])
					blocked    atomic.Value
					released   = make(chan struct{})
					release    = sync.OnceFunc(func() { close(released) })
				)
				factory := &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						mu.Lock()
						configured.Add(t.Key)
						mu.Unlock()
						return &mockTask{
							key: t.Key,
							stopFunc: func(context.Context) error {
								if t.Key == blocked.Load() {
									<-released
								}
								mu.Lock()
								defer mu.Unlock()
								stopped.Add(t.Key)
								return nil
							},
						}, nil
					},
				}
				openDriver(ctx, factory)
				// Runs before Close, which waits for the blocked stop.
				DeferCleanup(release)
				tasks := make([]task.Task, 3)
				for i := range tasks {
					tasks[i] = newTask(embeddedRackKey(ctx))
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return taskService.NewWriter(tx).Create(ctx, &tasks[i])
					})).To(Succeed())
					writeCommand(ctx, task.Command{
						Task: tasks[i].Key,
						Type: "start",
						Key:  fmt.Sprintf("cmd-%d", i),
					})
				}
				// The Driver also configures the tasks that earlier specs left, so wait
				// for the keys of these tasks.
				Eventually(func(g Gomega) {
					mu.Lock()
					defer mu.Unlock()
					for _, t := range tasks {
						g.Expect(configured.Contains(t.Key)).To(BeTrue())
					}
				}).Should(Succeed())
				blocked.Store(tasks[0].Key)
				for _, t := range tasks {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return taskService.NewWriter(tx).Delete(ctx, t.Key, false)
					})).To(Succeed())
				}
				release()
				Eventually(func() set.Set[task.Key] {
					mu.Lock()
					defer mu.Unlock()
					return stopped.Copy()
				}).Should(Equal(set.New(tasks[0].Key, tasks[1].Key, tasks[2].Key)))
			},
		)

		It(
			"should stop a deleted task that is created again before its stop runs",
			func(ctx SpecContext) {
				var (
					mu         sync.Mutex
					stopped    = make(set.Set[task.Key])
					configured = make(set.Set[task.Key])
					blocked    atomic.Value
					blocking   = make(chan struct{})
					released   = make(chan struct{})
					release    = sync.OnceFunc(func() { close(released) })
				)
				factory := &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						mu.Lock()
						configured.Add(t.Key)
						mu.Unlock()
						return &mockTask{
							key: t.Key,
							stopFunc: func(context.Context) error {
								if t.Key == blocked.Load() {
									close(blocking)
									<-released
								}
								mu.Lock()
								defer mu.Unlock()
								stopped.Add(t.Key)
								return nil
							},
						}, nil
					},
				}
				openDriver(ctx, factory)
				// Runs before Close, which waits for the blocked stop.
				DeferCleanup(release)
				blocker := newTask(embeddedRackKey(ctx))
				recreated := newTask(embeddedRackKey(ctx))
				for i, t := range []*task.Task{&blocker, &recreated} {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return taskService.NewWriter(tx).Create(ctx, t)
					})).To(Succeed())
					writeCommand(ctx, task.Command{
						Task: t.Key,
						Type: "start",
						Key:  fmt.Sprintf("cmd-%d", i),
					})
				}
				Eventually(func(g Gomega) {
					mu.Lock()
					defer mu.Unlock()
					g.Expect(configured.Contains(blocker.Key)).To(BeTrue())
					g.Expect(configured.Contains(recreated.Key)).To(BeTrue())
				}).Should(Succeed())
				blocked.Store(blocker.Key)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Delete(ctx, blocker.Key, false)
				})).To(Succeed())
				Eventually(blocking).Should(BeClosed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Delete(ctx, recreated.Key, false)
				})).To(Succeed())
				again := recreated
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &again)
				})).To(Succeed())
				release()
				Eventually(func() set.Set[task.Key] {
					mu.Lock()
					defer mu.Unlock()
					return stopped.Copy()
				}).Should(Equal(set.New(blocker.Key, recreated.Key)))
			},
		)

		It(
			"should keep a deleted task that is created and started again before its "+
				"stop runs",
			func(ctx SpecContext) {
				var (
					mu         sync.Mutex
					stops      = make(map[task.Key]int)
					configures = make(map[task.Key]int)
					blocked    atomic.Value
					blocking   = make(chan struct{})
					released   = make(chan struct{})
					release    = sync.OnceFunc(func() { close(released) })
				)
				factory := &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						mu.Lock()
						configures[t.Key]++
						mu.Unlock()
						return &mockTask{
							key: t.Key,
							stopFunc: func(context.Context) error {
								if t.Key == blocked.Load() {
									close(blocking)
									<-released
								}
								mu.Lock()
								defer mu.Unlock()
								stops[t.Key]++
								return nil
							},
						}, nil
					},
				}
				openDriver(ctx, factory)
				// Runs before Close, which waits for the blocked stop.
				DeferCleanup(release)
				blocker := newTask(embeddedRackKey(ctx))
				recreated := newTask(embeddedRackKey(ctx))
				for i, t := range []*task.Task{&blocker, &recreated} {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return taskService.NewWriter(tx).Create(ctx, t)
					})).To(Succeed())
					writeCommand(ctx, task.Command{
						Task: t.Key,
						Type: "start",
						Key:  fmt.Sprintf("cmd-%d", i),
					})
				}
				Eventually(func(g Gomega) {
					mu.Lock()
					defer mu.Unlock()
					g.Expect(configures[blocker.Key]).To(Equal(1))
					g.Expect(configures[recreated.Key]).To(Equal(1))
				}).Should(Succeed())
				blocked.Store(blocker.Key)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Delete(ctx, blocker.Key, false)
				})).To(Succeed())
				Eventually(blocking).Should(BeClosed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Delete(ctx, recreated.Key, false)
				})).To(Succeed())
				again := recreated
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &again)
				})).To(Succeed())
				writeCommand(ctx, task.Command{
					Task: recreated.Key,
					Type: "start",
					Key:  "cmd-again",
				})
				Eventually(func(g Gomega) {
					mu.Lock()
					defer mu.Unlock()
					g.Expect(configures[recreated.Key]).To(Equal(2))
					g.Expect(stops[recreated.Key]).To(Equal(1))
				}).Should(Succeed())
				release()
				Eventually(func() int {
					mu.Lock()
					defer mu.Unlock()
					return stops[blocker.Key]
				}).Should(Equal(1))
				Consistently(func() int {
					mu.Lock()
					defer mu.Unlock()
					return stops[recreated.Key]
				}).Should(Equal(1))
			},
		)

		It(
			"should deploy a recreated task only after its deleted instance stops",
			func(ctx SpecContext) {
				var (
					mu         sync.Mutex
					configures = make(map[task.Key]int)
					armed      atomic.Bool
					blocking   = make(chan struct{})
					released   = make(chan struct{})
					release    = sync.OnceFunc(func() { close(released) })
				)
				factory := &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						mu.Lock()
						configures[t.Key]++
						mu.Unlock()
						return &mockTask{
							key: t.Key,
							stopFunc: func(context.Context) error {
								if armed.CompareAndSwap(true, false) {
									close(blocking)
									<-released
								}
								return nil
							},
						}, nil
					},
				}
				openDriver(ctx, factory)
				// Runs before Close, which waits for the blocked stop.
				DeferCleanup(release)
				recreated := newTask(embeddedRackKey(ctx))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &recreated)
				})).To(Succeed())
				writeCommand(ctx, task.Command{
					Task: recreated.Key,
					Type: "start",
					Key:  "cmd-first",
				})
				configured := func() int {
					mu.Lock()
					defer mu.Unlock()
					return configures[recreated.Key]
				}
				Eventually(configured).Should(Equal(1))
				armed.Store(true)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Delete(ctx, recreated.Key, false)
				})).To(Succeed())
				Eventually(blocking).Should(BeClosed())
				again := recreated
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &again)
				})).To(Succeed())
				writeCommand(ctx, task.Command{
					Task: recreated.Key,
					Type: "start",
					Key:  "cmd-again",
				})
				Consistently(configured).Should(Equal(1))
				release()
				Eventually(configured).Should(Equal(2))
			},
		)

		It(
			"should not resurrect the status of a deleted task",
			func(ctx SpecContext) {
				var (
					stopped    atomic.Bool
					configured atomic.Bool
					taskKey    atomic.Value
				)
				factory := &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						if t.Key == taskKey.Load() {
							configured.Store(true)
						}
						return &mockTask{
							key: t.Key,
							stopFunc: func(context.Context) error {
								if t.Key == taskKey.Load() {
									stopped.Store(true)
								}
								return nil
							},
						}, nil
					},
				}
				openDriver(ctx, factory)

				t := newTask(embeddedRackKey(ctx))
				taskKey.Store(t.Key)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-1"},
				)
				Eventually(func() bool { return configured.Load() }).Should(BeTrue())

				// Deleting the task deletes its status too, so nothing should be
				// left behind once the Driver tears the instance down.
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Delete(ctx, t.Key, false)
				})).To(Succeed())
				Eventually(func() bool { return stopped.Load() }).Should(BeTrue())
				var stat task.Status
				Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](
						t.ResourceID(),
					)).
					Entry(&stat).
					Exec(ctx, db)).To(MatchError(query.ErrNotFound))
			},
		)

		It(
			"should handle stop error gracefully during deletion",
			func(ctx SpecContext) {
				var (
					stopCalled atomic.Bool
					configured atomic.Bool
					taskKey    atomic.Value
				)
				factory := &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						if t.Key == taskKey.Load() {
							configured.Store(true)
						}
						return &mockTask{
							key: t.Key,
							stopFunc: func(context.Context) error {
								if t.Key == taskKey.Load() {
									stopCalled.Store(true)
								}
								return errors.New("stop failed")
							},
						}, nil
					},
				}
				openDriver(ctx, factory)

				t := newTask(embeddedRackKey(ctx))
				taskKey.Store(t.Key)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-1"},
				)
				Eventually(func() bool { return configured.Load() }).Should(BeTrue())

				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Delete(ctx, t.Key, false)
				})).To(Succeed())
				Eventually(func() bool { return stopCalled.Load() }).Should(BeTrue())
			},
		)

		It(
			"should not run the task when factory returns not handled",
			func(ctx SpecContext) {
				var (
					configureCalled atomic.Bool
					execCalled      atomic.Bool
					taskKey         atomic.Value
				)
				factory := &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						if t.Key == taskKey.Load() {
							configureCalled.Store(true)
							return nil, driver.ErrTaskNotHandled
						}
						return &mockTask{
							key: t.Key,
							execFunc: func(context.Context, task.Command) error {
								execCalled.Store(true)
								return nil
							},
						}, nil
					},
				}
				openDriver(ctx, factory)

				t := newTask(embeddedRackKey(ctx))
				taskKey.Store(t.Key)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-1"},
				)

				Eventually(
					func() bool { return configureCalled.Load() },
				).Should(BeTrue())
				Consistently(func() bool { return execCalled.Load() }).Should(BeFalse())
			},
		)

		It(
			"should handle factory configuration error gracefully",
			func(ctx SpecContext) {
				var (
					configCalled atomic.Bool
					execCalled   atomic.Bool
					taskKey      atomic.Value
				)
				factory := &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						if t.Key == taskKey.Load() {
							configCalled.Store(true)
							return nil, errors.New("factory configuration failed")
						}
						return &mockTask{
							key: t.Key,
							execFunc: func(context.Context, task.Command) error {
								execCalled.Store(true)
								return nil
							},
						}, nil
					},
				}
				openDriver(ctx, factory)

				t := newTask(embeddedRackKey(ctx))
				taskKey.Store(t.Key)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-1"},
				)

				Eventually(func() bool { return configCalled.Load() }).Should(BeTrue())
				Consistently(func() bool { return execCalled.Load() }).Should(BeFalse())
			},
		)

		It(
			"should acknowledge a start command whose deploy fails",
			func(ctx SpecContext) {
				var taskKey atomic.Value
				factory := &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						if t.Key == taskKey.Load() {
							return nil, errors.New("bad config")
						}
						return &mockTask{key: t.Key}, nil
					},
				}
				openDriver(ctx, factory)

				t := newTask(embeddedRackKey(ctx))
				taskKey.Store(t.Key)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-ack"},
				)

				Eventually(func(g Gomega) {
					var statuses []status.Status[task.StatusDetails]
					g.Expect(statusSvc.NewRetrieve[task.StatusDetails]().
						Where(status.MatchOwners[task.StatusDetails](
							task.ResourceID(t.Key),
						)).
						Entries(&statuses).
						Exec(ctx, node.DB)).To(Succeed())
					g.Expect(statuses).To(HaveLen(1))
					g.Expect(statuses[0].Variant).To(Equal(status.VariantError))
					g.Expect(statuses[0].Message).To(Equal("Failed to configure task"))
					g.Expect(statuses[0].Description).To(Equal("Bad config."))
					g.Expect(statuses[0].Details.Cmd).To(Equal("cmd-ack"))
					g.Expect(statuses[0].Details.Running).To(BeFalse())
				}).Should(Succeed())
			},
		)

		It(
			"should acknowledge a start command for an unhandled task type",
			func(ctx SpecContext) {
				factory := &mockFactory{name: "test"}
				openDriver(ctx, factory)

				t := newTask(embeddedRackKey(ctx))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-unhandled"},
				)

				Eventually(func(g Gomega) {
					var stat status.Status[task.StatusDetails]
					g.Expect(statusSvc.NewRetrieve[task.StatusDetails]().
						Where(status.MatchOwners[task.StatusDetails](
							task.ResourceID(t.Key),
						)).
						Entry(&stat).
						Exec(ctx, node.DB)).To(Succeed())
					g.Expect(stat.Name).To(Equal(t.Name))
					g.Expect(stat.Variant).To(Equal(status.VariantError))
					g.Expect(stat.Message).To(Equal("Failed to configure task"))
					g.Expect(stat.Description).To(Equal(
						"No integration on this Core runs 'pagerduty_alert' tasks. " +
							"Move the task to a Driver that has the integration. " +
							"Task type 'pagerduty_alert': task not handled by factory.",
					))
					g.Expect(stat.Details.Cmd).To(Equal("cmd-unhandled"))
					g.Expect(stat.Details.Running).To(BeFalse())
					g.Expect(stat.Details.ConfigHash).To(BeEmpty())
				}).Should(Succeed())
			},
		)

		It(
			"should continue processing new tasks after a configuration error",
			func(ctx SpecContext) {
				var (
					knownKeys   sync.Map
					configCount atomic.Int32
					execCalled  atomic.Bool
				)
				factory := &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						if _, ok := knownKeys.Load(t.Key); !ok {
							return nil, driver.ErrTaskNotHandled
						}
						n := configCount.Add(1)
						if n == 1 {
							return nil, errors.New("first task fails")
						}
						return &mockTask{
							key: t.Key,
							execFunc: func(context.Context, task.Command) error {
								execCalled.Store(true)
								return nil
							},
						}, nil
					},
				}
				openDriver(ctx, factory)

				// First task: configuration fails.
				t1 := newTask(embeddedRackKey(ctx))
				knownKeys.Store(t1.Key, true)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t1)
				})).To(Succeed())
				writeCommand(
					ctx,
					task.Command{Task: t1.Key, Type: "start", Key: "cmd-1"},
				)
				Eventually(
					func() int32 { return configCount.Load() },
				).Should(Equal(int32(1)))

				// Second task: configuration succeeds, proving the Driver is still
				// functional after the first error.
				t2 := newTask(embeddedRackKey(ctx))
				knownKeys.Store(t2.Key, true)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t2)
				})).To(Succeed())
				writeCommand(
					ctx,
					task.Command{Task: t2.Key, Type: "start", Key: "cmd-2"},
				)
				Eventually(
					func() int32 { return configCount.Load() },
				).Should(Equal(int32(2)))
				Eventually(func() bool { return execCalled.Load() }).Should(BeTrue())
			},
		)

		It(
			"should continue configuring new tasks after a configuration panic",
			func(ctx SpecContext) {
				var (
					knownKeys         sync.Map
					configAttempts    atomic.Int32
					healthyConfigured atomic.Bool
				)
				factory := &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						if _, ok := knownKeys.Load(t.Key); !ok {
							return nil, driver.ErrTaskNotHandled
						}
						if configAttempts.Add(1) == 1 {
							panic("boom during configure")
						}
						healthyConfigured.Store(true)
						return &mockTask{key: t.Key}, nil
					},
				}
				openDriver(ctx, factory)

				t1 := newTask(embeddedRackKey(ctx))
				knownKeys.Store(t1.Key, true)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t1)
				})).To(Succeed())
				writeCommand(
					ctx,
					task.Command{Task: t1.Key, Type: "start", Key: "cmd-1"},
				)
				Eventually(
					func() int32 { return configAttempts.Load() },
				).Should(Equal(int32(1)))

				t2 := newTask(embeddedRackKey(ctx))
				knownKeys.Store(t2.Key, true)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t2)
				})).To(Succeed())
				writeCommand(
					ctx,
					task.Command{Task: t2.Key, Type: "start", Key: "cmd-2"},
				)
				Eventually(
					func() bool { return healthyConfigured.Load() },
				).Should(BeTrue())
			},
		)

		It(
			"should handle task stop error gracefully during reconfiguration",
			func(ctx SpecContext) {
				var (
					stopCalled  atomic.Bool
					configCount atomic.Int32
					taskKey     atomic.Value
				)
				factory := &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						if t.Key == taskKey.Load() {
							configCount.Add(1)
						}
						return &mockTask{
							key: t.Key,
							stopFunc: func(context.Context) error {
								if t.Key == taskKey.Load() {
									stopCalled.Store(true)
								}
								return errors.New("stop failed")
							},
						}, nil
					},
				}
				openDriver(ctx, factory)

				t := newTask(embeddedRackKey(ctx))
				t.Config = map[string]any{"routing_key": routingKey1}
				taskKey.Store(t.Key)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-1"},
				)

				Eventually(configCount.Load).Should(Equal(int32(1)))

				setTask(ctx, t.Key, []string{"config", "routing_key"}, routingKey2)
				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-2"},
				)

				Eventually(func() bool { return stopCalled.Load() }).Should(BeTrue())
			},
		)

		It("should keep a running task on its deployed config when an edit is saved",
			func(ctx SpecContext) {
				var (
					configCount atomic.Int32
					stopped     atomic.Bool
					taskKey     atomic.Value
				)
				openDriver(ctx, &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						if t.Key == taskKey.Load() {
							configCount.Add(1)
						}
						return &mockTask{
							key: t.Key,
							stopFunc: func(context.Context) error {
								if t.Key == taskKey.Load() {
									stopped.Store(true)
								}
								return nil
							},
						}, nil
					},
				})
				t := newTask(embeddedRackKey(ctx))
				t.Config = map[string]any{"routing_key": routingKey1}
				taskKey.Store(t.Key)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-1"},
				)
				Eventually(configCount.Load).Should(Equal(int32(1)))
				setTask(ctx, t.Key, []string{"config", "routing_key"}, routingKey2)
				Consistently(configCount.Load).Should(Equal(int32(1)))
				Expect(stopped.Load()).To(BeFalse())
			},
		)

		It("should build a redeploy before it stops the instance it replaces", func(
			ctx SpecContext,
		) {
			var (
				mu      sync.Mutex
				events  []string
				taskKey atomic.Value
			)
			record := func(event string) {
				mu.Lock()
				defer mu.Unlock()
				events = append(events, event)
			}
			recorded := func() []string {
				mu.Lock()
				defer mu.Unlock()
				return slices.Clone(events)
			}
			factory := &mockFactory{
				name: "test",
				configureFunc: func(_ context.Context, t task.Task) (driver.Task, error) {
					if t.Key != taskKey.Load() {
						return &mockTask{key: t.Key}, nil
					}
					record("build " + t.ConfigHash)
					return &mockTask{key: t.Key, stopFunc: func(context.Context) error {
						record("stop " + t.ConfigHash)
						return nil
					}}, nil
				},
			}
			openDriver(ctx, factory)
			t := newTask(embeddedRackKey(ctx))
			t.ConfigHash = "a"
			taskKey.Store(t.Key)
			createTask(ctx, t)
			writeCommand(ctx, task.Command{Task: t.Key, Type: "start", Key: "cmd-1"})
			Eventually(recorded).Should(Equal([]string{"build a"}))
			t.ConfigHash = "b"
			Expect(gorp.NewCreate[task.Key, *task.Task]().Entry(&t).Exec(ctx, db)).
				To(Succeed())
			writeCommand(ctx, task.Command{Task: t.Key, Type: "start", Key: "cmd-2"})
			Eventually(recorded).
				Should(Equal([]string{"build a", "build b", "stop a"}))
		})

		DescribeTable("should keep the deployed instance when a redeploy fails",
			func(ctx SpecContext, running bool, message, description, hash string) {
				var (
					stopped atomic.Bool
					taskKey atomic.Value
				)
				factory := &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						if t.ConfigHash == "bad" {
							return nil, errors.New("bad config")
						}
						h := driver.NewStatusHandler(db, statusSvc, t)
						return &mockTask{
							key: t.Key,
							execFunc: func(ctx context.Context, cmd task.Command) error {
								return h.Send(
									ctx,
									cmd.Key,
									status.VariantSuccess,
									cmd.Type == "start",
									"Ran command",
									"",
								)
							},
							stopFunc: func(context.Context) error {
								if t.Key == taskKey.Load() {
									stopped.Store(true)
								}
								return nil
							},
						}, nil
					},
				}
				openDriver(ctx, factory)
				t := newTask(embeddedRackKey(ctx))
				t.ConfigHash = "good"
				taskKey.Store(t.Key)
				createTask(ctx, t)
				answered := func(cmdKey string) task.Status {
					GinkgoHelper()
					var stat task.Status
					Eventually(func(g Gomega) {
						stat = retrieveStatus[task.StatusDetails](ctx, t.ResourceID())
						g.Expect(stat.Details.Cmd).To(Equal(cmdKey))
					}).Should(Succeed())
					return stat
				}
				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-1"},
				)
				answered("cmd-1")
				if !running {
					writeCommand(
						ctx,
						task.Command{Task: t.Key, Type: "stop", Key: "cmd-stop"},
					)
					answered("cmd-stop")
				}
				t.ConfigHash = "bad"
				Expect(gorp.NewCreate[task.Key, *task.Task]().Entry(&t).Exec(ctx, db)).
					To(Succeed())
				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-2"},
				)
				stat := answered("cmd-2")
				Expect(stat.Variant).To(Equal(status.VariantError))
				Expect(stat.Message).To(Equal(message))
				Expect(stat.Description).To(Equal(description))
				Expect(stat.Details.Running).To(Equal(running))
				Expect(stat.Details.ConfigHash).To(Equal(hash))
				Expect(stopped.Load()).To(BeFalse())
				By("Sending the next stop to the deployed instance")
				writeCommand(ctx, task.Command{Task: t.Key, Type: "stop", Key: "cmd-3"})
				Expect(answered("cmd-3").Message).To(Equal("Ran command"))
			},
			Entry("running", true,
				"Failed to deploy changes",
				"The task still runs its last deployed config. Bad config.",
				"good",
			),
			Entry("stopped", false, "Failed to configure task", "Bad config.", ""),
		)

		It("should configure existing tasks on startup", func(ctx SpecContext) {
			var configuredTasks sync.Map

			factory := &mockFactory{
				name: "test",
				configureFunc: func(
					_ context.Context,
					t task.Task,
				) (driver.Task, error) {
					configuredTasks.Store(t.Key, true)
					return &mockTask{key: t.Key}, nil
				},
			}

			d1 := run(ctx, MustSucceed(driver.Open(ctx, driver.Config{
				DB:        node.DB,
				Rack:      rackService,
				RackKey:   coreRack,
				Task:      taskService,
				Framer:    framerSvc,
				Channel:   channelSvc,
				Status:    statusSvc,
				Factories: []driver.Factory{factory},
				HostKey:   1,
			})))
			rackKey := embeddedRackKey(ctx)

			t1 := task.Task{
				Rack: new(rackKey),
				Name: uuid.New().String(),
				Type: pagerduty.AlertTaskType,
			}
			t2 := task.Task{
				Rack: new(rackKey),
				Name: uuid.New().String(),
				Type: pagerduty.AlertTaskType,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return taskService.NewWriter(tx).Create(ctx, &t1)
			})).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return taskService.NewWriter(tx).Create(ctx, &t2)
			})).To(Succeed())

			// Sets don't deploy: nothing configures until the next boot.
			Consistently(func() bool {
				_, ok1 := configuredTasks.Load(t1.Key)
				_, ok2 := configuredTasks.Load(t2.Key)
				return ok1 || ok2
			}).Should(BeFalse())

			Expect(d1.Close(ctx)).To(Succeed())

			run(ctx, MustSucceed(driver.Open(ctx, driver.Config{
				DB:        node.DB,
				Rack:      rackService,
				RackKey:   coreRack,
				Task:      taskService,
				Framer:    framerSvc,
				Channel:   channelSvc,
				Status:    statusSvc,
				Factories: []driver.Factory{factory},
				HostKey:   1,
			})))

			Expect(embeddedRackKey(ctx)).To(Equal(rackKey))
			Eventually(func() bool {
				_, ok1 := configuredTasks.Load(t1.Key)
				_, ok2 := configuredTasks.Load(t2.Key)
				return ok1 && ok2
			}).Should(BeTrue())
		})

		It(
			"should configure with the command key on a start command",
			func(ctx SpecContext) {
				factory := &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						return &mockTask{key: t.Key}, nil
					},
				}
				openDriver(ctx, factory)

				t := newTask(embeddedRackKey(ctx))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-1"},
				)
				Eventually(func() bool {
					key, ok := factory.cmdKey.Load(t.Key)
					return ok && key == "cmd-1"
				}).Should(BeTrue())
			},
		)

		It("should configure with NoCommand at boot", func(ctx SpecContext) {
			factory := &mockFactory{
				name: "test",
				configureFunc: func(
					_ context.Context,
					t task.Task,
				) (driver.Task, error) {
					return &mockTask{key: t.Key}, nil
				},
			}
			d1 := run(ctx, MustSucceed(driver.Open(ctx, driver.Config{
				DB:        node.DB,
				Rack:      rackService,
				RackKey:   coreRack,
				Task:      taskService,
				Framer:    framerSvc,
				Channel:   channelSvc,
				Status:    statusSvc,
				Factories: []driver.Factory{factory},
				HostKey:   1,
			})))
			rackKey := embeddedRackKey(ctx)
			t := newTask(rackKey)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return taskService.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			Expect(d1.Close(ctx)).To(Succeed())

			run(ctx, MustSucceed(driver.Open(ctx, driver.Config{
				DB:        node.DB,
				Rack:      rackService,
				RackKey:   coreRack,
				Task:      taskService,
				Framer:    framerSvc,
				Channel:   channelSvc,
				Status:    statusSvc,
				Factories: []driver.Factory{factory},
				HostKey:   1,
			})))
			Eventually(func() bool {
				key, ok := factory.cmdKey.Load(t.Key)
				return ok && key == driver.NoCommand
			}).Should(BeTrue())
		})
	})

	Describe("Interrupted tasks", func() {
		It(
			"should report a task that ran when the Core stopped",
			func(ctx SpecContext) {
				rackKey := embeddedRackKey(ctx)
				ran, moved := newTask(rackKey), newTask(rackKey)
				ran.ConfigHash = "deployed"
				createTask(ctx, ran)
				createTask(ctx, moved)
				storeRunning := func(t task.Task, on rack.Key) {
					GinkgoHelper()
					details := task.NewStatusDetails(t, true)
					details.Rack = new(on)
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return statusSvc.NewWriter(tx).Set(ctx, &task.Status{
							Owner:   new(t.ResourceID()),
							Name:    t.Name,
							Time:    telem.Now(),
							Variant: status.VariantSuccess,
							Message: "Started task",
							Details: details,
						})
					})).To(Succeed())
				}
				storeRunning(ran, rackKey)
				// A task moved here runs on its old rack until a start arrives.
				storeRunning(moved, rackKey+1)
				openDriver(ctx, &mockFactory{
					name: "test",
					configureFunc: func(_ context.Context, t task.Task) (driver.Task, error) {
						return &mockTask{key: t.Key}, nil
					},
				})
				stat := retrieveStatus[task.StatusDetails](ctx, ran.ResourceID())
				Expect(stat.Variant).To(Equal(status.VariantWarning))
				Expect(stat.Message).To(Equal("Task stopped"))
				Expect(stat.Description).To(Equal(
					"The Core restarted while the task was running. Start the task again.",
				))
				Expect(stat.Details.Running).To(BeFalse())
				Expect(stat.Details.ConfigHash).To(Equal("deployed"))
				stat = retrieveStatus[task.StatusDetails](ctx, moved.ResourceID())
				Expect(stat.Message).To(Equal("Started task"))
				Expect(stat.Details.Running).To(BeTrue())
			},
		)
	})

	Describe("Close", func() {
		It("should stop all tasks without a status", func(ctx SpecContext) {
			var (
				stopCount     atomic.Int32
				configCount   atomic.Int32
				testTaskKeys  sync.Map
				allConfigured = make(chan struct{})
				closeOnce     sync.Once
			)
			const expectedTasks = int32(3)

			factory := &mockFactory{
				name: "test",
				configureFunc: func(
					_ context.Context,
					t task.Task,
				) (driver.Task, error) {
					if _, isTestTask := testTaskKeys.Load(t.Key); isTestTask {
						if configCount.Add(1) == expectedTasks {
							closeOnce.Do(func() { close(allConfigured) })
						}
					}
					return &mockTask{
						key: t.Key,
						stopFunc: func(context.Context) error {
							if _, isTestTask := testTaskKeys.Load(t.Key); isTestTask {
								stopCount.Add(1)
							}
							return nil
						},
					}, nil
				},
			}

			driver := run(ctx, MustSucceed(driver.Open(ctx, driver.Config{
				DB:        node.DB,
				Rack:      rackService,
				RackKey:   coreRack,
				Task:      taskService,
				Framer:    framerSvc,
				Channel:   channelSvc,
				Status:    statusSvc,
				Factories: []driver.Factory{factory},
				HostKey:   1,
			})))

			time.Sleep(50 * time.Millisecond)
			for i := range expectedTasks {
				t := newTask(embeddedRackKey(ctx))
				testTaskKeys.Store(t.Key, true)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				writeCommand(ctx, task.Command{
					Task: t.Key,
					Type: "start",
					Key:  fmt.Sprintf("cmd-%d", i),
				})
			}

			Eventually(allConfigured).Should(BeClosed())
			Expect(stopCount.Load()).To(BeZero())

			Expect(driver.Close(ctx)).To(Succeed())
			Expect(stopCount.Load()).To(Equal(expectedTasks))
		})

		It("should handle stop errors during close gracefully", func(ctx SpecContext) {
			var (
				stopCalled atomic.Bool
				configured atomic.Bool
				taskKey    atomic.Value
			)
			factory := &mockFactory{
				name: "test",
				configureFunc: func(
					_ context.Context,
					t task.Task,
				) (driver.Task, error) {
					if t.Key == taskKey.Load() {
						configured.Store(true)
					}
					return &mockTask{
						key: t.Key,
						stopFunc: func(context.Context) error {
							if t.Key == taskKey.Load() {
								stopCalled.Store(true)
							}
							return errors.New("stop failed")
						},
					}, nil
				},
			}

			driver := run(ctx, MustSucceed(driver.Open(ctx, driver.Config{
				DB:        node.DB,
				Rack:      rackService,
				RackKey:   coreRack,
				Task:      taskService,
				Framer:    framerSvc,
				Channel:   channelSvc,
				Status:    statusSvc,
				Factories: []driver.Factory{factory},
				HostKey:   1,
			})))
			time.Sleep(50 * time.Millisecond)

			t := newTask(embeddedRackKey(ctx))
			taskKey.Store(t.Key)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return taskService.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			writeCommand(ctx, task.Command{Task: t.Key, Type: "start", Key: "cmd-1"})

			Eventually(func() bool { return configured.Load() }).Should(BeTrue())

			Expect(driver.Close(ctx)).To(Succeed())
			Expect(stopCalled.Load()).To(BeTrue())
		})

		It("should be idempotent", func(ctx SpecContext) {
			driver := openDriver(ctx, &mockFactory{name: "test"})
			Expect(driver.Close(ctx)).To(Succeed())
			Expect(driver.Close(ctx)).To(Succeed())
		})

		DescribeTable(
			"should stop a task that a start in flight deploys",
			func(ctx SpecContext, redeploy bool) {
				var (
					other, target = uuid.New(), uuid.New()
					started       = make(chan task.Key, 1)
					otherStopped  = make(chan struct{})
					deploying     = make(chan struct{})
					released      = make(chan struct{})
					deployedStop  = make(chan struct{}, 1)
				)
				factory := &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						inFlight := t.ConfigHash == "in-flight"
						if inFlight {
							close(deploying)
							<-released
						}
						return &mockTask{
							key: t.Key,
							execFunc: func(context.Context, task.Command) error {
								started <- t.Key
								return nil
							},
							stopFunc: func(context.Context) error {
								switch {
								case inFlight:
									deployedStop <- struct{}{}
								case t.Key == other:
									close(otherStopped)
								}
								return nil
							},
						}, nil
					},
				}
				d := openDriver(ctx, factory)
				var releaseOnce sync.Once
				release := func() { releaseOnce.Do(func() { close(released) }) }
				DeferCleanup(release)
				rackKey := embeddedRackKey(ctx)
				create := func(key task.Key, hash string) task.Task {
					t := newTask(rackKey)
					t.Key, t.ConfigHash = key, hash
					createTask(ctx, t)
					return t
				}
				start := func(key task.Key) {
					writeCommand(
						ctx,
						task.Command{Task: key, Type: "start", Key: "cmd"},
					)
				}
				create(other, "")
				start(other)
				Eventually(started).Should(Receive(Equal(other)))
				if redeploy {
					t := create(target, "deployed")
					start(target)
					Eventually(started).Should(Receive(Equal(target)))
					t.ConfigHash = "in-flight"
					Expect(
						gorp.NewCreate[task.Key, *task.Task]().Entry(&t).Exec(ctx, db),
					).
						To(Succeed())
				} else {
					create(target, "in-flight")
				}
				start(target)
				Eventually(deploying).Should(BeClosed())
				closed := make(chan error, 1)
				go func() { closed <- d.Close(ctx) }()
				Consistently(otherStopped).ShouldNot(BeClosed())
				release()
				Eventually(closed).Should(Receive(BeNil()))
				Expect(deployedStop).To(Receive())
			},
			Entry("new task", false),
			Entry("task whose config changed", true),
		)
	})

	Describe("StopTasks", func() {
		// deploy runs a Driver with one started task per stop.
		deploy := func(
			ctx SpecContext,
			stops ...func(context.Context) error,
		) (running, []task.Task) {
			GinkgoHelper()
			var (
				tasks   = make([]task.Task, len(stops))
				byKey   = make(map[task.Key]func(context.Context) error, len(stops))
				started = make(chan struct{}, len(stops))
			)
			for i, stop := range stops {
				tasks[i] = newTask(embeddedRackKey(ctx))
				tasks[i].Key = uuid.New()
				byKey[tasks[i].Key] = stop
			}
			d := openDriver(ctx, &mockFactory{
				name: "test",
				configureFunc: func(_ context.Context, t task.Task) (driver.Task, error) {
					return &mockTask{
						key:      t.Key,
						stopFunc: byKey[t.Key],
						execFunc: func(context.Context, task.Command) error {
							started <- struct{}{}
							return nil
						},
					}, nil
				},
			})
			for _, t := range tasks {
				createTask(ctx, t)
				writeCommand(ctx, task.Command{Task: t.Key, Type: "start", Key: "cmd"})
				Eventually(started).Should(Receive())
			}
			return d, tasks
		}

		It("should stop the tasks in parallel", func(ctx SpecContext) {
			var (
				first  = make(chan struct{})
				second = make(chan struct{})
			)
			// Each stop waits for the other one to begin.
			meet := func(mine, other chan struct{}) func(context.Context) error {
				return func(ctx context.Context) error {
					close(mine)
					select {
					case <-other:
						return nil
					case <-ctx.Done():
						return context.Cause(ctx)
					}
				}
			}
			d, _ := deploy(ctx, meet(first, second), meet(second, first))
			Expect(d.Close(ctx)).To(Succeed())
		}, NodeTimeout(10*time.Second))

		It("should wait no longer than StopTimeout", func(ctx SpecContext) {
			t := newTask(embeddedRackKey(ctx))
			t.Key = uuid.New()
			createTask(ctx, t)
			started := make(chan struct{})
			d := run(ctx, MustSucceed(driver.Open(ctx, driver.Config{
				DB:      node.DB,
				Rack:    rackService,
				RackKey: coreRack,
				Task:    taskService,
				Framer:  framerSvc,
				Channel: channelSvc,
				Status:  statusSvc,
				Factories: []driver.Factory{&mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						cfg task.Task,
					) (driver.Task, error) {
						if cfg.Key != t.Key {
							return nil, driver.ErrTaskNotHandled
						}
						return &mockTask{
							key: cfg.Key,
							runFunc: func(ctx context.Context) error {
								close(started)
								<-ctx.Done()
								return nil
							},
							stopFunc: func(ctx context.Context) error {
								<-ctx.Done()
								return context.Cause(ctx)
							},
						}, nil
					},
				}},
				HostKey:     1,
				StopTimeout: 20 * time.Millisecond,
			})))
			Eventually(started).Should(BeClosed())
			d.stop()
			Expect(d.StopTasks(ctx)).To(MatchError(ContainSubstring(
				"tasks did not stop: " + t.Key.String(),
			)))
			Expect(ctx.Err()).To(Succeed())
		}, NodeTimeout(10*time.Second))

		It("should name a task that does not stop before ctx ends", func(
			ctx SpecContext,
		) {
			var stopped atomic.Bool
			d, tasks := deploy(
				ctx,
				func(ctx context.Context) error {
					<-ctx.Done()
					return context.Cause(ctx)
				},
				func(context.Context) error {
					stopped.Store(true)
					return nil
				},
			)
			d.stop()
			errLimit := errors.New("out of time")
			stopCtx, cancel := context.WithCancelCause(ctx)
			done := make(chan error, 1)
			go func() { done <- d.StopTasks(stopCtx) }()
			Eventually(stopped.Load).Should(BeTrue())
			Consistently(done, 20*time.Millisecond).ShouldNot(Receive())
			cancel(errLimit)
			Eventually(done).Should(Receive(SatisfyAll(
				MatchError(errLimit),
				MatchError(ContainSubstring(
					"tasks did not stop: "+tasks[0].Key.String(),
				)),
			)))
		})
	})

	Describe("Lifetimes", func() {
		// replaceTask changes the stored config of t and starts it, so that its Driver
		// replaces the live instance.
		replaceTask := func(ctx context.Context, t task.Task) {
			GinkgoHelper()
			t.ConfigHash = "new"
			Expect(gorp.NewCreate[task.Key, *task.Task]().Entry(&t).Exec(ctx, db)).
				To(Succeed())
			writeCommand(ctx, task.Command{Task: t.Key, Type: "start", Key: "replace"})
		}
		// deleteTask deletes t, so that its Driver stops the live instance.
		deleteTask := func(ctx context.Context, t task.Task) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return taskService.NewWriter(tx).Delete(ctx, t.Key, false)
			})).To(Succeed())
		}
		// start runs d as the Core does, on a Stack.
		start := func(ctx context.Context, d *driver.Driver) *lifetime.Stack {
			s := lifetime.NewStack()
			returned := make(chan struct{})
			tasks := s.Go(ctx, "driver tasks", func(ctx context.Context) error {
				defer close(returned)
				return d.RunTasks(ctx)
			}, nil)
			// A stop that runs out of time does not wait for RunTasks, and the Driver
			// closes only after RunTasks returns.
			DeferCleanup(func() { Eventually(returned).Should(BeClosed()) })
			s.Go(tasks, "driver", d.Run, d.StopTasks)
			return s
		}
		open := func(
			ctx context.Context,
			f driver.Factory,
			cfgs ...driver.Config,
		) *driver.Driver {
			GinkgoHelper()
			return MustOpen(driver.Open(ctx, append([]driver.Config{{
				DB:        node.DB,
				Rack:      rackService,
				RackKey:   coreRack,
				Task:      taskService,
				Framer:    framerSvc,
				Channel:   channelSvc,
				Status:    statusSvc,
				Factories: []driver.Factory{f},
				HostKey:   1,
			}}, cfgs...)...))
		}

		It("should fail and still stop when the command stream fails", func(
			ctx SpecContext,
		) {
			// The command channel is not on this node.
			other := svctestutil.OpenSignals(ctx)
			d := open(
				ctx,
				&mockFactory{name: "test"},
				driver.Config{Framer: other.Framer},
			)
			s := start(ctx, d)
			Eventually(s.Failed()).Should(BeClosed())
			Expect(d.Ready()).ToNot(BeClosed())
			Expect(s.Stop(ctx)).To(MatchError(query.ErrNotFound))
		})

		It("should stop before Run is ready", func(ctx SpecContext) {
			Expect(start(ctx, open(ctx, &mockFactory{name: "test"})).Stop(ctx)).
				To(Succeed())
		})

		It("should release a task whose deploy the stop overtakes", func(
			ctx SpecContext,
		) {
			t := newTask(embeddedRackKey(ctx))
			t.Key = uuid.New()
			createTask(ctx, t)
			var (
				building = make(chan struct{})
				stops    atomic.Int32
				returns  atomic.Int32
			)
			s := start(ctx, open(ctx, &mockFactory{
				name: "test",
				configureFunc: func(
					ctx context.Context,
					cfg task.Task,
				) (driver.Task, error) {
					if cfg.Key != t.Key {
						return nil, driver.ErrTaskNotHandled
					}
					close(building)
					<-ctx.Done()
					return &mockTask{
						key: cfg.Key,
						runFunc: func(ctx context.Context) error {
							<-ctx.Done()
							returns.Add(1)
							return nil
						},
						stopFunc: func(context.Context) error {
							stops.Add(1)
							return nil
						},
					}, nil
				},
			}))
			Eventually(building).Should(BeClosed())
			Expect(s.Stop(ctx)).To(Succeed())
			Expect(stops.Load()).To(Equal(int32(1)))
			Expect(returns.Load()).To(Equal(int32(1)))
		})

		DescribeTable(
			"should wait in StopTasks for a stop that Run began",
			func(
				ctx SpecContext,
				end func(ctx context.Context, t task.Task),
				timedOut bool,
			) {
				t := newTask(embeddedRackKey(ctx))
				t.Key, t.ConfigHash = uuid.New(), "old"
				createTask(ctx, t)
				var (
					started  = make(chan struct{}, 1)
					stopping = make(chan context.Context, 1)
					release  = make(chan struct{})
					errLimit = errors.New("out of time")
				)
				d := openDriver(ctx, &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						cfg task.Task,
					) (driver.Task, error) {
						m := &mockTask{key: cfg.Key}
						if cfg.Key != t.Key || cfg.ConfigHash != "old" {
							return m, nil
						}
						m.runFunc = func(ctx context.Context) error {
							<-ctx.Done()
							return nil
						}
						m.execFunc = func(context.Context, task.Command) error {
							started <- struct{}{}
							return nil
						}
						m.stopFunc = func(ctx context.Context) error {
							stopping <- ctx
							select {
							case <-release:
								return nil
							case <-ctx.Done():
								return context.Cause(ctx)
							}
						}
						return m, nil
					},
				})
				writeCommand(ctx, task.Command{Task: t.Key, Type: "start", Key: "cmd"})
				Eventually(started).Should(Receive())
				end(ctx, t)
				var taskCtx context.Context
				Eventually(stopping).Should(Receive(&taskCtx))
				d.stop()
				Expect(taskCtx.Err()).To(Succeed())
				stopCtx, cancel := context.WithCancelCause(ctx)
				defer cancel(nil)
				stopped := make(chan error, 1)
				go func() { stopped <- d.StopTasks(stopCtx) }()
				Consistently(stopped, 20*time.Millisecond).ShouldNot(Receive())
				Expect(taskCtx.Err()).To(Succeed())
				if timedOut {
					cancel(errLimit)
					Eventually(stopped).Should(Receive(MatchError(errLimit)))
					Expect(context.Cause(taskCtx)).To(MatchError(errLimit))
					return
				}
				close(release)
				Eventually(stopped).Should(Receive(Succeed()))
				Expect(taskCtx.Err()).To(MatchError(context.Canceled))
			},
			Entry("for a replace", replaceTask, false),
			Entry("for a replace, until its ctx ends", replaceTask, true),
			Entry("for a delete", deleteTask, false),
			Entry("for a delete, until its ctx ends", deleteTask, true),
		)

		It("should end the Run of a task that does not stop in time", func(
			ctx SpecContext,
		) {
			t := newTask(embeddedRackKey(ctx))
			t.Key = uuid.New()
			createTask(ctx, t)
			var (
				running  = make(chan struct{})
				returned = make(chan struct{})
				stopping = make(chan struct{})
			)
			s := start(ctx, open(ctx, &mockFactory{
				name: "test",
				configureFunc: func(_ context.Context, cfg task.Task) (driver.Task, error) {
					if cfg.Key != t.Key {
						return nil, driver.ErrTaskNotHandled
					}
					return &mockTask{
						key: cfg.Key,
						runFunc: func(ctx context.Context) error {
							close(running)
							<-ctx.Done()
							close(returned)
							return nil
						},
						stopFunc: func(ctx context.Context) error {
							close(stopping)
							<-ctx.Done()
							return context.Cause(ctx)
						},
					}, nil
				},
			}))
			Eventually(running).Should(BeClosed())
			stopCtx, cancel := context.WithCancel(ctx)
			stopped := make(chan error, 1)
			go func() { stopped <- s.Stop(stopCtx) }()
			Eventually(stopping).Should(BeClosed())
			Expect(returned).ToNot(BeClosed())
			cancel()
			Eventually(stopped).Should(Receive(MatchError(context.Canceled)))
			Eventually(returned).Should(BeClosed())
		})
	})

	Describe("Heartbeat", func() {
		It("should publish the rack's current name", func(ctx SpecContext) {
			openDriverWithInterval(ctx, 25*time.Millisecond)
			key := embeddedRackKey(ctx)
			renameRack(ctx, key, "Renamed Driver")
			renamedAt := telem.Now()
			Eventually(func(g Gomega) {
				var stat rack.Status
				g.Expect(statusSvc.NewRetrieve[rack.StatusDetails]().
					Where(status.MatchOwners[rack.StatusDetails](key.ResourceID())).
					Entry(&stat).
					Exec(ctx, node.DB)).To(Succeed())
				g.Expect(stat.Time).To(BeNumerically(">", renamedAt))
				g.Expect(stat.Name).To(Equal("Renamed Driver"))
			}).Should(Succeed())
		})

		It(
			"should recreate a deleted status with the current name",
			func(ctx SpecContext) {
				openDriverWithInterval(ctx, 25*time.Millisecond)
				key := embeddedRackKey(ctx)
				renameRack(ctx, key, "Renamed Driver")
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return statusSvc.NewWriter(tx).DeleteOwned(ctx, key.ResourceID())
				})).
					To(Succeed())
				deletedAt := telem.Now()
				Eventually(func(g Gomega) {
					var stat rack.Status
					g.Expect(statusSvc.NewRetrieve[rack.StatusDetails]().
						Where(status.MatchOwners[rack.StatusDetails](key.ResourceID())).
						Entry(&stat).
						Exec(ctx, node.DB)).To(Succeed())
					g.Expect(stat.Time).To(BeNumerically(">", deletedAt))
					g.Expect(stat.Name).To(Equal("Renamed Driver"))
				}).Should(Succeed())
			},
		)

		It("should send periodic status updates", func(ctx SpecContext) {
			run(ctx, MustSucceed(driver.Open(ctx, driver.Config{
				DB:                node.DB,
				Rack:              rackService,
				RackKey:           coreRack,
				Task:              taskService,
				Framer:            framerSvc,
				Channel:           channelSvc,
				Status:            statusSvc,
				Factories:         []driver.Factory{&mockFactory{name: "test"}},
				HostKey:           1,
				HeartbeatInterval: 50 * time.Millisecond,
			})))

			owner := embeddedRackKey(ctx).ResourceID()
			Eventually(func(g Gomega) {
				var statuses []rack.Status
				g.Expect(statusSvc.NewRetrieve[rack.StatusDetails]().
					Where(status.MatchOwners[rack.StatusDetails](owner)).
					Entries(&statuses).
					Exec(ctx, node.DB)).To(Succeed())
				g.Expect(statuses).To(HaveLen(1))
				g.Expect(statuses[0].Variant).To(Equal(status.VariantSuccess))
				g.Expect(statuses[0].Details.Running).To(BeTrue())
			}).Should(Succeed())
		})

		It("should use the configured heartbeat interval", func(ctx SpecContext) {
			run(ctx, MustSucceed(driver.Open(ctx, driver.Config{
				DB:                node.DB,
				Rack:              rackService,
				RackKey:           coreRack,
				Task:              taskService,
				Framer:            framerSvc,
				Channel:           channelSvc,
				Status:            statusSvc,
				Factories:         []driver.Factory{&mockFactory{name: "test"}},
				HostKey:           1,
				HeartbeatInterval: 25 * time.Millisecond,
			})))

			owner := embeddedRackKey(ctx).ResourceID()
			var firstTime telem.TimeStamp
			Eventually(func(g Gomega) {
				var statuses []rack.Status
				g.Expect(statusSvc.NewRetrieve[rack.StatusDetails]().
					Where(status.MatchOwners[rack.StatusDetails](owner)).
					Entries(&statuses).
					Exec(ctx, node.DB)).To(Succeed())
				g.Expect(statuses).To(HaveLen(1))
				firstTime = statuses[0].Time
			}).Should(Succeed())

			Eventually(func(g Gomega) {
				var statuses []rack.Status
				g.Expect(statusSvc.NewRetrieve[rack.StatusDetails]().
					Where(status.MatchOwners[rack.StatusDetails](owner)).
					Entries(&statuses).
					Exec(ctx, node.DB)).To(Succeed())
				g.Expect(statuses).To(HaveLen(1))
				g.Expect(statuses[0].Time).To(BeNumerically(">", firstTime))
			}).Should(Succeed())
		})

		It("should stop heartbeat when driver is closed", func(ctx SpecContext) {
			driver := run(ctx, MustSucceed(driver.Open(ctx, driver.Config{
				DB:                node.DB,
				Rack:              rackService,
				RackKey:           coreRack,
				Task:              taskService,
				Framer:            framerSvc,
				Channel:           channelSvc,
				Status:            statusSvc,
				Factories:         []driver.Factory{&mockFactory{name: "test"}},
				HostKey:           1,
				HeartbeatInterval: 25 * time.Millisecond,
			})))

			owner := embeddedRackKey(ctx).ResourceID()
			Eventually(func(g Gomega) {
				var statuses []rack.Status
				g.Expect(statusSvc.NewRetrieve[rack.StatusDetails]().
					Where(status.MatchOwners[rack.StatusDetails](owner)).
					Entries(&statuses).
					Exec(ctx, node.DB)).To(Succeed())
				g.Expect(statuses).To(HaveLen(1))
			}).Should(Succeed())

			Expect(driver.Close(ctx)).To(Succeed())

			var lastTime telem.TimeStamp
			var statuses []rack.Status
			Expect(statusSvc.NewRetrieve[rack.StatusDetails]().
				Where(status.MatchOwners[rack.StatusDetails](owner)).
				Entries(&statuses).
				Exec(ctx, node.DB)).To(Succeed())
			lastTime = statuses[0].Time

			Consistently(func(g Gomega) {
				var statuses []rack.Status
				g.Expect(statusSvc.NewRetrieve[rack.StatusDetails]().
					Where(status.MatchOwners[rack.StatusDetails](owner)).
					Entries(&statuses).
					Exec(ctx, node.DB)).To(Succeed())
				g.Expect(statuses[0].Time).To(Equal(lastTime))
			}, time.Millisecond*100, time.Millisecond*25).Should(Succeed())
		})
	})

	Describe("Command Processing", func() {
		It(
			"should handle malformed command JSON without crashing",
			func(ctx SpecContext) {
				var execCalled atomic.Bool
				factory := &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						return &mockTask{
							key: t.Key,
							execFunc: func(context.Context, task.Command) error {
								execCalled.Store(true)
								return nil
							},
						}, nil
					},
				}
				openDriver(ctx, factory)

				// Write valid JSON that won't unmarshal into task.Command
				// (task field expects a UUID string).
				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           channel.Keys{taskService.CommandChannelKey()},
					Start:          telem.Now(),
					ControlSubject: testSubject,
				}))
				Expect(w.Write(frame.NewUnary(
					taskService.CommandChannelKey(),
					MustSucceed(telem.NewJSONSeriesV(
						map[string]any{"task": "not-a-uuid", "type": "start"},
					)),
				))).To(BeTrue())
				Expect(w.Close()).To(Succeed())

				Consistently(
					func() bool { return execCalled.Load() },
					time.Millisecond*200,
					time.Millisecond*50,
				).
					Should(BeFalse())
			},
		)

		It(
			"should decode each command of a frame on its own",
			func(ctx SpecContext) {
				var taskKey atomic.Value
				received := make(chan task.Command, 10)
				factory := &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						return &mockTask{
							key: t.Key,
							execFunc: func(_ context.Context, cmd task.Command) error {
								if t.Key == taskKey.Load() && cmd.Type == "tare" {
									received <- cmd
								}
								return nil
							},
						}, nil
					},
				}
				openDriver(ctx, factory)
				t := newTask(embeddedRackKey(ctx))
				taskKey.Store(t.Key)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-1"},
				)

				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           channel.Keys{taskService.CommandChannelKey()},
					Start:          telem.Now(),
					ControlSubject: testSubject,
				}))
				Expect(w.Write(frame.NewUnary(
					taskService.CommandChannelKey(),
					MustSucceed(telem.NewJSONSeriesV(
						map[string]any{
							"task": t.Key,
							"type": "tare",
							"key":  "cmd-2",
							"args": map[string]any{"channels": []int{1}},
						},
						map[string]any{"task": t.Key, "type": "tare", "key": "cmd-3"},
					)),
				))).To(BeTrue())
				Expect(w.Close()).To(Succeed())

				var first, second task.Command
				Eventually(received).Should(Receive(&first))
				Eventually(received).Should(Receive(&second))
				Expect(first.Key).To(Equal("cmd-2"))
				Expect(first.Args).To(HaveKey("channels"))
				Expect(second.Key).To(Equal("cmd-3"))
				Expect(second.Args).To(BeEmpty())
			},
		)

		It(
			"should execute the start command on the freshly deployed task",
			func(ctx SpecContext) {
				var (
					execCalled  atomic.Bool
					receivedCmd atomic.Pointer[task.Command]
					taskKey     atomic.Value
				)
				factory := &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						return &mockTask{
							key: t.Key,
							execFunc: func(_ context.Context, cmd task.Command) error {
								if t.Key == taskKey.Load() {
									receivedCmd.Store(&cmd)
									execCalled.Store(true)
								}
								return nil
							},
						}, nil
					},
				}
				openDriver(ctx, factory)
				// Allow streamer to boot up
				time.Sleep(50 * time.Millisecond)

				t := newTask(embeddedRackKey(ctx))
				taskKey.Store(t.Key)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())

				cmd := task.Command{
					Task: t.Key,
					Type: "start",
					Key:  "cmd-1",
				}
				writeCommand(ctx, cmd)

				Eventually(
					func() bool { return execCalled.Load() },
					time.Second*2,
				).Should(BeTrue())
				stored := receivedCmd.Load()
				Expect(stored.Type).To(Equal("start"))
				Expect(stored.Key).To(Equal("cmd-1"))
			},
		)

		It(
			"should route non-start commands to the live instance",
			func(ctx SpecContext) {
				var (
					receivedCmd atomic.Pointer[task.Command]
					taskKey     atomic.Value
				)
				factory := &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						return &mockTask{
							key: t.Key,
							execFunc: func(_ context.Context, cmd task.Command) error {
								if t.Key == taskKey.Load() && cmd.Type == "stop" {
									receivedCmd.Store(&cmd)
								}
								return nil
							},
						}, nil
					},
				}
				openDriver(ctx, factory)

				t := newTask(embeddedRackKey(ctx))
				taskKey.Store(t.Key)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-1"},
				)
				writeCommand(ctx, task.Command{Task: t.Key, Type: "stop", Key: "cmd-2"})

				Eventually(
					func() bool { return receivedCmd.Load() != nil },
					time.Second*2,
				).Should(BeTrue())
				Expect(receivedCmd.Load().Key).To(Equal("cmd-2"))
			},
		)

		It(
			"should leave a command for a moved task to the Driver that runs it",
			func(ctx SpecContext) {
				openDriver(ctx, &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						return &mockTask{key: t.Key}, nil
					},
				})
				otherRack := rack.Rack{Name: "Other Rack"}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return rackService.NewWriter(tx).Create(ctx, &otherRack)
				})).To(Succeed())
				t := newTask(otherRack.Key)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				details := task.NewStatusDetails(t, true)
				details.Cmd = "cmd-0"
				t.Rack = new(embeddedRackKey(ctx))
				setTask(ctx, t.Key, []string{"rack"}, t.Rack)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return statusSvc.NewWriter(tx).Set(ctx, &task.Status{
						Owner:   new(t.ResourceID()),
						Name:    t.Name,
						Time:    telem.Now(),
						Variant: status.VariantSuccess,
						Message: "Started task",
						Details: details,
					})
				})).To(Succeed())

				stored := retrieveStatus[task.StatusDetails](ctx, t.ResourceID())
				writeCommand(ctx, task.Command{Task: t.Key, Type: "stop", Key: "cmd-1"})
				Consistently(func() task.Status {
					return retrieveStatus[task.StatusDetails](ctx, t.ResourceID())
				}, 200*time.Millisecond, 50*time.Millisecond).Should(Equal(stored))
			},
		)

		It(
			"should keep a running status that lands while it refuses a command",
			func(ctx SpecContext) {
				// A heartbeat would wait for the same lock as the running status.
				openDriverWithInterval(ctx, time.Hour)
				moved := newTask(embeddedRackKey(ctx))
				idle := newTask(embeddedRackKey(ctx))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					w := taskService.NewWriter(tx)
					if err := w.Create(ctx, &moved); err != nil {
						return err
					}
					return w.Create(ctx, &idle)
				})).To(Succeed())
				details := task.NewStatusDetails(moved, true)
				details.Cmd = "cmd-0"
				landed := make(chan error, 1)
				stored := retrieveStatus[task.StatusDetails](ctx, moved.ResourceID())
				Expect(stored.Details.Running).To(BeFalse())
				// The running status waits for the lock before the read returns, so it
				// lands before any transaction that opens after the read.
				readsKV.hookNextRead([]byte(stored.Key), func() {
					defer GinkgoRecover()
					go func() {
						landed <- db.WithTx(ctx, func(tx gorp.Tx) error {
							return statusSvc.NewWriter(tx).Set(ctx, &task.Status{
								Owner:   new(moved.ResourceID()),
								Name:    moved.Name,
								Time:    telem.Now(),
								Variant: status.VariantSuccess,
								Message: "Started task",
								Details: details,
							})
						})
					}()
					Eventually(transactionWaits).Should(BeTrue())
				})

				writeCommand(
					ctx,
					task.Command{Task: moved.Key, Type: "stop", Key: "cmd-1"},
				)
				Eventually(landed).Should(Receive(BeNil()))
				// The Driver runs commands in order, so an answer to this one means
				// that it is done with the first.
				writeCommand(
					ctx,
					task.Command{Task: idle.Key, Type: "stop", Key: "cmd-2"},
				)
				Eventually(func() string {
					return retrieveStatus[task.StatusDetails](
						ctx, idle.ResourceID(),
					).Details.Cmd
				}).Should(Equal("cmd-2"))
				stat := retrieveStatus[task.StatusDetails](ctx, moved.ResourceID())
				Expect(stat.Details.Running).To(BeTrue())
				Expect(stat.Details.Cmd).To(Equal("cmd-0"))
				Expect(stat.Message).To(Equal("Started task"))
			},
		)

		It(
			"should refuse a command for a task on its rack that it never deployed",
			func(ctx SpecContext) {
				openDriver(ctx, &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						return &mockTask{key: t.Key}, nil
					},
				})
				t := newTask(embeddedRackKey(ctx))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())

				writeCommand(ctx, task.Command{Task: t.Key, Type: "stop", Key: "cmd-1"})
				Eventually(func(g Gomega) {
					stat := retrieveStatus[task.StatusDetails](
						ctx, t.ResourceID(),
					)
					g.Expect(stat.Details.Cmd).To(Equal("cmd-1"))
					g.Expect(stat.Variant).To(Equal(status.VariantError))
					g.Expect(stat.Message).To(Equal("Task is not running"))
					g.Expect(stat.Description).To(Equal(
						"The task is not running on this Driver. Start the task first.",
					))
					g.Expect(stat.Details.Running).To(BeFalse())
				}).Should(Succeed())
			},
		)

		It(
			"should leave a command for a failed task that moved to another rack",
			func(ctx SpecContext) {
				openDriver(ctx, &mockFactory{
					name: "test",
					configureFunc: func(
						context.Context,
						task.Task,
					) (driver.Task, error) {
						return nil, errors.New("device is not connected")
					},
				})
				t := newTask(embeddedRackKey(ctx))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-1"},
				)
				Eventually(func() string {
					return retrieveStatus[task.StatusDetails](
						ctx, t.ResourceID(),
					).Details.Cmd
				}).Should(Equal("cmd-1"))
				otherRack := rack.Rack{Name: "Other Rack"}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return rackService.NewWriter(tx).Create(ctx, &otherRack)
				})).To(Succeed())
				t.Rack = new(otherRack.Key)
				setTask(ctx, t.Key, []string{"rack"}, t.Rack)

				writeCommand(ctx, task.Command{Task: t.Key, Type: "stop", Key: "cmd-2"})
				Consistently(func() string {
					return retrieveStatus[task.StatusDetails](
						ctx, t.ResourceID(),
					).Details.Cmd
				}, 200*time.Millisecond, 50*time.Millisecond).ShouldNot(Equal("cmd-2"))
			},
		)

		It(
			"should answer a command with the error of a failed configure at boot",
			func(ctx SpecContext) {
				d1 := run(ctx, MustSucceed(driver.Open(ctx, driver.Config{
					DB:        node.DB,
					Rack:      rackService,
					RackKey:   coreRack,
					Task:      taskService,
					Framer:    framerSvc,
					Channel:   channelSvc,
					Status:    statusSvc,
					Factories: []driver.Factory{&mockFactory{name: "test"}},
					HostKey:   1,
				})))
				t := newTask(embeddedRackKey(ctx))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				details := task.NewStatusDetails(t, false)
				details.Cmd = "cmd-0"
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return statusSvc.NewWriter(tx).Set(ctx, &task.Status{
						Owner:       new(t.ResourceID()),
						Name:        t.Name,
						Time:        telem.Now(),
						Variant:     status.VariantError,
						Message:     "Failed to execute command",
						Description: "The task does not accept the 'scan' command.",
						Details:     details,
					})
				})).To(Succeed())
				Expect(d1.Close(ctx)).To(Succeed())
				// No factory handles the task, so the configure at boot fails and
				// writes no status.
				openDriver(ctx, &mockFactory{name: "test"})

				writeCommand(ctx, task.Command{Task: t.Key, Type: "stop", Key: "cmd-1"})
				Eventually(func(g Gomega) {
					stat := retrieveStatus[task.StatusDetails](
						ctx, t.ResourceID(),
					)
					g.Expect(stat.Details.Cmd).To(Equal("cmd-1"))
					g.Expect(stat.Variant).To(Equal(status.VariantError))
					g.Expect(stat.Message).To(Equal("Task is not running"))
					g.Expect(stat.Description).To(Equal(
						"Task type 'pagerduty_alert': task not handled by factory.",
					))
					g.Expect(stat.Details.Running).To(BeFalse())
				}).Should(Succeed())
			},
		)

		It(
			"should answer a command with no live instance with the configure error",
			func(ctx SpecContext) {
				factory := &mockFactory{
					name: "test",
					configureFunc: func(
						context.Context,
						task.Task,
					) (driver.Task, error) {
						return nil, errors.Wrap(
							validate.ErrValidation, "device is not connected",
						)
					},
				}
				openDriver(ctx, factory)

				t := newTask(embeddedRackKey(ctx))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-1"},
				)
				Eventually(func() string {
					return retrieveStatus[task.StatusDetails](
						ctx, t.ResourceID(),
					).Details.Cmd
				}).Should(Equal("cmd-1"))
				writeCommand(ctx, task.Command{Task: t.Key, Type: "stop", Key: "cmd-2"})

				Eventually(func(g Gomega) {
					stat := retrieveStatus[task.StatusDetails](
						ctx, t.ResourceID(),
					)
					g.Expect(stat.Details.Cmd).To(Equal("cmd-2"))
					g.Expect(stat.Variant).To(Equal(status.VariantError))
					g.Expect(stat.Message).To(Equal("Task is not running"))
					g.Expect(stat.Description).To(Equal("Device is not connected."))
					g.Expect(stat.Details.Running).To(BeFalse())
				}).Should(Succeed())
			},
		)

		It("should ignore commands for unknown tasks", func(ctx SpecContext) {
			var execCalled atomic.Bool
			factory := &mockFactory{
				name: "test",
				configureFunc: func(
					_ context.Context,
					t task.Task,
				) (driver.Task, error) {
					return &mockTask{
						key: t.Key,
						execFunc: func(context.Context, task.Command) error {
							execCalled.Store(true)
							return nil
						},
					}, nil
				},
			}
			openDriver(ctx, factory)

			unknownTaskKey := uuid.New()
			cmd := task.Command{
				Task: unknownTaskKey,
				Type: "start",
				Key:  "cmd-unknown",
			}
			writeCommand(ctx, cmd)

			Consistently(
				func() bool { return execCalled.Load() },
				time.Millisecond*200,
				time.Millisecond*50,
			).Should(BeFalse())
		})

		It("should ignore commands for tasks on other racks", func(ctx SpecContext) {
			var execCalled atomic.Bool
			factory := &mockFactory{
				name: "test",
				configureFunc: func(
					_ context.Context,
					t task.Task,
				) (driver.Task, error) {
					return &mockTask{
						key: t.Key,
						execFunc: func(context.Context, task.Command) error {
							execCalled.Store(true)
							return nil
						},
					}, nil
				},
			}
			openDriver(ctx, factory)

			otherRack := rack.Rack{Name: "Other Rack for Commands"}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return rackService.NewWriter(tx).Create(ctx, &otherRack)
			})).To(Succeed())
			otherTask := newTask(otherRack.Key)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return taskService.NewWriter(tx).Create(ctx, &otherTask)
			})).To(Succeed())

			cmd := task.Command{
				Task: otherTask.Key,
				Type: "start",
				Key:  "cmd-other-rack",
			}
			writeCommand(ctx, cmd)

			Consistently(
				func() bool { return execCalled.Load() },
				time.Millisecond*200,
				time.Millisecond*50,
			).Should(BeFalse())
		})

		It("should answer a command whose Exec fails", func(ctx SpecContext) {
			factory := &mockFactory{
				name: "test",
				configureFunc: func(
					_ context.Context,
					t task.Task,
				) (driver.Task, error) {
					return &mockTask{
						key: t.Key,
						execFunc: func(context.Context, task.Command) error {
							return errors.Wrap(
								validate.ErrValidation, "execution failed",
							)
						},
					}, nil
				},
			}
			openDriver(ctx, factory)

			t := newTask(embeddedRackKey(ctx))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return taskService.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())

			writeCommand(ctx, task.Command{Task: t.Key, Type: "start", Key: "cmd-fail"})

			Eventually(func(g Gomega) {
				stat := retrieveStatus[task.StatusDetails](ctx, t.ResourceID())
				g.Expect(stat.Details.Cmd).To(Equal("cmd-fail"))
				g.Expect(stat.Variant).To(Equal(status.VariantError))
				g.Expect(stat.Message).To(Equal("Failed to start task"))
				g.Expect(stat.Description).To(Equal("Execution failed."))
				g.Expect(stat.Name).To(Equal(t.Name))
				g.Expect(stat.Owner).To(HaveValue(Equal(t.ResourceID())))
				g.Expect(stat.Details.Rack).To(Equal(t.Rack))
			}).Should(Succeed())
		})

		It("should not answer a command for a deleted task", func(ctx SpecContext) {
			var (
				taskKey  atomic.Value
				deleting = make(chan struct{})
			)
			factory := &mockFactory{
				name: "test",
				configureFunc: func(
					_ context.Context,
					t task.Task,
				) (driver.Task, error) {
					return &mockTask{
						key: t.Key,
						execFunc: func(ctx context.Context, cmd task.Command) error {
							if cmd.Type == "start" || t.Key != taskKey.Load() {
								return nil
							}
							if err := db.WithTx(ctx, func(tx gorp.Tx) error {
								return taskService.NewWriter(tx).
									Delete(ctx, t.Key, false)
							}); err != nil {
								return err
							}
							close(deleting)
							return errors.New("execution failed")
						},
					}, nil
				},
			}
			openDriver(ctx, factory)

			t := newTask(embeddedRackKey(ctx))
			taskKey.Store(t.Key)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return taskService.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			writeCommand(ctx, task.Command{Task: t.Key, Type: "start", Key: "cmd-1"})
			writeCommand(ctx, task.Command{Task: t.Key, Type: "tare", Key: "cmd-2"})
			Eventually(deleting).Should(BeClosed())

			Consistently(func() status.Key {
				return retrieveStatus[task.StatusDetails](
					ctx, t.ResourceID(),
				).Key
			}, 200*time.Millisecond, 50*time.Millisecond).Should(BeEmpty())
		})

		DescribeTable(
			"should not crash the process when a task's Exec panics",
			func(ctx SpecContext, reason any, description string) {
				var (
					panicExecCalled   atomic.Bool
					healthyExecCalled atomic.Bool
					taskKey           atomic.Value
				)
				factory := &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						return &mockTask{
							key: t.Key,
							execFunc: func(_ context.Context, cmd task.Command) error {
								if t.Key != taskKey.Load() {
									return nil
								}
								if cmd.Type == "panic" {
									panicExecCalled.Store(true)
									panic(reason)
								}
								healthyExecCalled.Store(true)
								return nil
							},
						}, nil
					},
				}
				openDriver(ctx, factory)

				t := newTask(embeddedRackKey(ctx))
				taskKey.Store(t.Key)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())

				// Deploy the task, then trigger the panic via a non-start command.
				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-1"},
				)
				Eventually(
					func() bool { return healthyExecCalled.Load() },
					time.Second*2,
				).Should(BeTrue())

				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "panic", Key: "cmd-panic"},
				)
				Eventually(
					func() bool { return panicExecCalled.Load() },
					time.Second*2,
				).Should(BeTrue())

				Eventually(func(g Gomega) {
					stat := retrieveStatus[task.StatusDetails](
						ctx, t.ResourceID(),
					)
					g.Expect(stat.Details.Cmd).To(Equal("cmd-panic"))
					g.Expect(stat.Variant).To(Equal(status.VariantError))
					g.Expect(stat.Message).To(Equal("Failed to execute command"))
					g.Expect(stat.Description).To(Equal(description))
				}).Should(Succeed())

				healthyExecCalled.Store(false)
				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-healthy"},
				)
				Eventually(
					func() bool { return healthyExecCalled.Load() },
					time.Second*2,
				).Should(BeTrue())
			},
			Entry("with a string", "boom during exec", "Boom during exec."),
			Entry(
				"with an error",
				errors.New("boom during exec"),
				"Task panicked: boom during exec.",
			),
		)

		It(
			"should answer a command the task does not support",
			func(ctx SpecContext) {
				factory := &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						handler := driver.NewStatusHandler(db, statusSvc, t)
						return &mockTask{
							key: t.Key,
							execFunc: func(
								ctx context.Context,
								cmd task.Command,
							) error {
								if cmd.Type != "start" {
									return driver.ErrUnsupportedCommand
								}
								return handler.Send(
									ctx,
									cmd.Key,
									status.VariantSuccess,
									true,
									"Started task",
									"",
								)
							},
						}, nil
					},
				}
				openDriver(ctx, factory)

				t := newTask(embeddedRackKey(ctx))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd-1"},
				)
				Eventually(func() string {
					return retrieveStatus[task.StatusDetails](
						ctx, t.ResourceID(),
					).Details.Cmd
				}).Should(Equal("cmd-1"))

				writeCommand(ctx, task.Command{Task: t.Key, Type: "scan", Key: "cmd-2"})

				Eventually(func(g Gomega) {
					stat := retrieveStatus[task.StatusDetails](
						ctx, t.ResourceID(),
					)
					g.Expect(stat.Details.Cmd).To(Equal("cmd-2"))
					g.Expect(stat.Variant).To(Equal(status.VariantError))
					g.Expect(stat.Message).To(Equal("Failed to execute command"))
					g.Expect(stat.Description).To(Equal(
						"The task does not accept the 'scan' command.",
					))
					g.Expect(stat.Details.Running).To(BeTrue())
				}).Should(Succeed())
			},
		)

		Describe("Returned cancels", func() {
			openLogged := func(
				ctx context.Context,
				factory driver.Factory,
			) *observer.ObservedLogs {
				GinkgoHelper()
				core, logs := observer.New(zap.ErrorLevel)
				logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
					ZapLogger: zap.New(core),
				}))
				run(ctx, MustSucceed(driver.Open(ctx, driver.Config{
					Instrumentation: alamos.New("test", alamos.WithLogger(logger)),
					DB:              node.DB,
					Rack:            rackService,
					RackKey:         coreRack,
					Task:            taskService,
					Framer:          framerSvc,
					Channel:         channelSvc,
					Status:          statusSvc,
					Factories:       []driver.Factory{factory},
					HostKey:         1,
				})))
				return logs
			}

			// stopDuring runs a Driver with factory, sends a start command for t, and
			// stops Run once started closes. It returns the error logs of the Driver.
			stopDuring := func(
				ctx context.Context,
				t task.Task,
				factory driver.Factory,
				started <-chan struct{},
			) *observer.ObservedLogs {
				GinkgoHelper()
				core, logs := observer.New(zap.ErrorLevel)
				logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
					ZapLogger: zap.New(core),
				}))
				r := run(ctx, MustSucceed(driver.Open(ctx, driver.Config{
					Instrumentation: alamos.New("test", alamos.WithLogger(logger)),
					DB:              node.DB,
					Rack:            rackService,
					RackKey:         coreRack,
					Task:            taskService,
					Framer:          framerSvc,
					Channel:         channelSvc,
					Status:          statusSvc,
					Factories:       []driver.Factory{factory},
					HostKey:         1,
				})))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd"},
				)
				Eventually(started).Should(BeClosed())
				Expect(r.Close(ctx)).To(Succeed())
				return logs
			}

			It("should not log a command that a stop cancels", func(ctx SpecContext) {
				started := make(chan struct{})
				logs := stopDuring(ctx, newTask(embeddedRackKey(ctx)), &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						return &mockTask{
							key: t.Key,
							execFunc: func(ctx context.Context, _ task.Command) error {
								close(started)
								<-ctx.Done()
								return ctx.Err()
							},
						}, nil
					},
				}, started)
				Expect(logs.All()).To(BeEmpty())
			})

			It("should not log a configure that a stop cancels", func(ctx SpecContext) {
				var (
					started = make(chan struct{})
					t       = newTask(embeddedRackKey(ctx))
				)
				logs := stopDuring(ctx, t, &mockFactory{
					name: "test",
					configureFunc: func(
						ctx context.Context,
						cfg task.Task,
					) (driver.Task, error) {
						if cfg.Key != t.Key {
							return &mockTask{key: cfg.Key}, nil
						}
						close(started)
						<-ctx.Done()
						return nil, ctx.Err()
					},
				}, started)
				Expect(logs.All()).To(BeEmpty())
			})

			It("should log a cancel that a task returns", func(ctx SpecContext) {
				logs := openLogged(ctx, &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						return &mockTask{
							key: t.Key,
							execFunc: func(context.Context, task.Command) error {
								return context.Canceled
							},
						}, nil
					},
				})
				t := newTask(embeddedRackKey(ctx))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd"},
				)
				Eventually(func() int {
					return logs.FilterMessage("failed to execute command").Len()
				}).Should(Equal(1))
			})

			It("should log a cancel that a factory returns", func(ctx SpecContext) {
				key := uuid.New()
				factory := &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						if t.Key == key {
							return nil, context.Canceled
						}
						return &mockTask{key: t.Key}, nil
					},
				}
				logs := openLogged(ctx, factory)
				t := newTask(embeddedRackKey(ctx))
				t.Key = key
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				writeCommand(
					ctx,
					task.Command{Task: t.Key, Type: "start", Key: "cmd"},
				)
				Eventually(func() int {
					return logs.FilterMessage("failed to configure task").Len()
				}).Should(Equal(1))
			})

			It("should log a cancel that a factory returns during Open", func(
				ctx SpecContext,
			) {
				key := uuid.New()
				factory := &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						if t.Key == key {
							return nil, context.Canceled
						}
						return &mockTask{key: t.Key}, nil
					},
				}
				d := openDriver(ctx, factory)
				t := newTask(embeddedRackKey(ctx))
				t.Key = key
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				Expect(d.Close(ctx)).To(Succeed())
				logs := openLogged(ctx, factory)
				Eventually(func() int {
					return logs.FilterMessage("failed to configure task").Len()
				}).Should(Equal(1))
			})
		})

		It(
			"should start a task while a scanner command runs",
			func(ctx SpecContext) {
				var (
					scanner = newMapScanner()
					scanKey atomic.Value
					started = make(chan task.Key, 1)
				)
				factory := &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						if t.Key == scanKey.Load() {
							return driver.NewScanTask(brokerScanTaskConfig{
								Channel:            channelSvc,
								Scanner:            scanner,
								DB:                 db,
								Status:             statusSvc,
								Resources:          newBrokerResources(*t.Rack),
								ReachableMessage:   "Broker connected",
								UnreachableMessage: "Failed to reach broker",
								Task:               t,
								Interval:           time.Hour,
							})
						}
						return &mockTask{
							key: t.Key,
							execFunc: func(_ context.Context, cmd task.Command) error {
								if cmd.Type == "start" {
									started <- t.Key
								}
								return nil
							},
						}, nil
					},
				}
				openDriver(ctx, factory)
				scanTask := newTask(embeddedRackKey(ctx))
				other := newTask(embeddedRackKey(ctx))
				scanKey.Store(scanTask.Key)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &scanTask)
				})).To(Succeed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return taskService.NewWriter(tx).Create(ctx, &other)
				})).To(Succeed())
				writeCommand(ctx, task.Command{Task: scanTask.Key, Type: "start"})
				Eventually(func() bool {
					return retrieveStatus[task.StatusDetails](
						ctx, scanTask.ResourceID(),
					).Details.Running
				}).Should(BeTrue())
				writeCommand(ctx, task.Command{
					Task: scanTask.Key, Type: "wait", Key: "cmd-wait",
				})
				Eventually(scanner.waiting.Load).Should(BeEquivalentTo(1))

				writeCommand(ctx, task.Command{Task: other.Key, Type: "start"})
				Eventually(started).Should(Receive(Equal(other.Key)))

				Eventually(scanner.release).Should(BeSent(struct{}{}))
				Eventually(func() string {
					return retrieveStatus[task.StatusDetails](
						ctx, scanTask.ResourceID(),
					).Details.Cmd
				}).Should(Equal("cmd-wait"))
			},
		)
	})

	Describe("Timeouts", func() {
		It("should pass timeouts to ConfigureTask", func(ctx SpecContext) {
			var (
				configureStarted = make(chan struct{})
				startOnce        sync.Once
				timedOut         atomic.Bool
			)
			factory := &mockFactory{
				name: "test",
				configureFunc: func(
					cfgCtx context.Context,
					t task.Task,
				) (driver.Task, error) {
					startOnce.Do(func() { close(configureStarted) })
					// Block until context is canceled (simulates a well-behaved but
					// slow implementation that respects cancellation).
					<-cfgCtx.Done()
					timedOut.Store(true)
					return nil, cfgCtx.Err()
				},
			}
			run(ctx, MustSucceed(driver.Open(ctx, driver.Config{
				DB:          node.DB,
				Rack:        rackService,
				RackKey:     coreRack,
				Task:        taskService,
				Framer:      framerSvc,
				Channel:     channelSvc,
				Status:      statusSvc,
				Factories:   []driver.Factory{factory},
				HostKey:     1,
				TaskTimeout: 50 * time.Millisecond,
			})))
			time.Sleep(50 * time.Millisecond)

			t := newTask(embeddedRackKey(ctx))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return taskService.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			writeCommand(ctx, task.Command{Task: t.Key, Type: "start", Key: "cmd-1"})

			Eventually(configureStarted, time.Second).Should(BeClosed())
			// The goroutine should receive context cancellation after the timeout.
			Eventually(func() bool { return timedOut.Load() }).Should(BeTrue())
			// The factory had no live context to report with, so the Driver owes
			// the start command an answer.
			Eventually(func(g Gomega) {
				var stat status.Status[task.StatusDetails]
				g.Expect(statusSvc.NewRetrieve[task.StatusDetails]().
					Where(status.MatchOwners[task.StatusDetails](
						task.ResourceID(t.Key),
					)).
					Entry(&stat).
					Exec(ctx, node.DB)).To(Succeed())
				g.Expect(stat.Variant).To(Equal(status.VariantError))
				g.Expect(stat.Message).To(Equal("Failed to configure task"))
				g.Expect(stat.Details.Cmd).To(Equal("cmd-1"))
			}).Should(Succeed())
		})

		It("should wait for a replaced task past TaskTimeout", func(ctx SpecContext) {
			var (
				started  = make(chan string, 2)
				stopping = make(chan struct{})
				release  = make(chan struct{})
			)
			unblock := sync.OnceFunc(func() { close(release) })
			const taskTimeout = 50 * time.Millisecond
			run(ctx, MustSucceed(driver.Open(ctx, driver.Config{
				DB:      node.DB,
				Rack:    rackService,
				RackKey: coreRack,
				Task:    taskService,
				Framer:  framerSvc,
				Channel: channelSvc,
				Status:  statusSvc,
				Factories: []driver.Factory{&mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						key := fmt.Sprint(t.Config["routing_key"])
						return &mockTask{
							key: t.Key,
							execFunc: func(context.Context, task.Command) error {
								started <- key
								return nil
							},
							stopFunc: func(context.Context) error {
								if key == routingKey1 {
									close(stopping)
									<-release
								}
								return nil
							},
						}, nil
					},
				}},
				HostKey:     1,
				TaskTimeout: taskTimeout,
			})))
			DeferCleanup(unblock)
			t := newTask(embeddedRackKey(ctx))
			t.Config = map[string]any{"routing_key": routingKey1}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return taskService.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			writeCommand(ctx, task.Command{Task: t.Key, Type: "start", Key: "cmd-1"})
			Eventually(started).Should(Receive(Equal(routingKey1)))
			setTask(ctx, t.Key, []string{"config", "routing_key"}, routingKey2)
			writeCommand(ctx, task.Command{Task: t.Key, Type: "start", Key: "cmd-2"})
			Eventually(stopping).Should(BeClosed())
			Consistently(started, 3*taskTimeout).ShouldNot(Receive())
			unblock()
			Eventually(started).Should(Receive(Equal(routingKey2)))
		})

		It("should timeout a hanging Exec", func(ctx SpecContext) {
			var (
				execStarted = make(chan struct{}, 1)
				taskKey     atomic.Value
			)
			factory := &mockFactory{
				name: "test",
				configureFunc: func(
					_ context.Context,
					t task.Task,
				) (driver.Task, error) {
					return &mockTask{
						key: t.Key,
						execFunc: func(eCtx context.Context, _ task.Command) error {
							if t.Key != taskKey.Load() {
								return nil
							}
							select {
							case execStarted <- struct{}{}:
							default:
							}
							// Block until context is canceled by the timeout.
							<-eCtx.Done()
							return eCtx.Err()
						},
					}, nil
				},
			}
			run(ctx, MustSucceed(driver.Open(ctx, driver.Config{
				DB:          node.DB,
				Rack:        rackService,
				RackKey:     coreRack,
				Task:        taskService,
				Framer:      framerSvc,
				Channel:     channelSvc,
				Status:      statusSvc,
				Factories:   []driver.Factory{factory},
				HostKey:     1,
				TaskTimeout: 50 * time.Millisecond,
			})))
			time.Sleep(50 * time.Millisecond)

			t := newTask(embeddedRackKey(ctx))
			taskKey.Store(t.Key)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return taskService.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())

			writeCommand(ctx, task.Command{Task: t.Key, Type: "start", Key: "cmd-1"})
			Eventually(execStarted).Should(Receive())
			Eventually(func(g Gomega) {
				stat := retrieveStatus[task.StatusDetails](ctx, t.ResourceID())
				g.Expect(stat.Details.Cmd).To(Equal("cmd-1"))
				g.Expect(stat.Variant).To(Equal(status.VariantError))
				g.Expect(stat.Message).To(Equal("Failed to start task"))
				g.Expect(stat.Description).To(Equal(
					"The task did not finish the command within 50ms.",
				))
			}).Should(Succeed())
		})
	})

	Describe("Parallelism", func() {
		It(
			"should configure existing tasks in parallel when Run starts",
			func(ctx SpecContext) {
				var (
					configCount    atomic.Int32
					allConfiguring = make(chan struct{})
					configGate     = make(chan struct{})
				)
				const numTasks = 3

				// Pre-create tasks before opening the Driver.
				d1 := run(ctx, MustSucceed(driver.Open(ctx, driver.Config{
					DB:        node.DB,
					Rack:      rackService,
					RackKey:   coreRack,
					Task:      taskService,
					Framer:    framerSvc,
					Channel:   channelSvc,
					Status:    statusSvc,
					Factories: []driver.Factory{&mockFactory{name: "noop"}},
					HostKey:   1,
				})))
				rackKey := embeddedRackKey(ctx)
				for range numTasks {
					t := task.Task{
						Rack: new(rackKey),
						Name: uuid.New().String(),
						Type: pagerduty.AlertTaskType,
					}
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return taskService.NewWriter(tx).Create(ctx, &t)
					})).To(Succeed())
				}
				Expect(d1.Close(ctx)).To(Succeed())

				// Run a new driver with a factory that blocks until all tasks are
				// being configured concurrently.
				factory := &mockFactory{
					name: "test",
					configureFunc: func(
						_ context.Context,
						t task.Task,
					) (driver.Task, error) {
						if configCount.Add(1) == numTasks {
							close(allConfiguring)
						}
						<-configGate
						return &mockTask{key: t.Key}, nil
					},
				}

				d2 := DeferClose(MustSucceed(driver.Open(ctx, driver.Config{
					DB:        node.DB,
					Rack:      rackService,
					RackKey:   coreRack,
					Task:      taskService,
					Framer:    framerSvc,
					Channel:   channelSvc,
					Status:    statusSvc,
					Factories: []driver.Factory{factory},
					HostKey:   1,
				})))
				// The gate opens before Run stops, so a failed spec does not hang.
				StartRun(d2.RunTasks)
				DeferCleanup(StartRun(d2.Run))
				DeferCleanup(sync.OnceFunc(func() { close(configGate) }))
				// If sequential, only 1 would be configuring at a time — never reaching
				// numTasks.
				Eventually(allConfiguring).Should(BeClosed())
			},
		)
	})
})
