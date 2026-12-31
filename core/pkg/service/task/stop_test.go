// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package task_test

import (
	"context"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/pagerduty"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

var _ = Describe("Stopper", func() {
	Describe("Config", func() {
		full := func() task.StopperConfig {
			return task.StopperConfig{
				DB:      &gorp.DB{},
				Task:    &task.Service{},
				Status:  &status.Service{},
				Framer:  &framer.Service{},
				Timeout: time.Second,
				Clock:   xtime.Real,
			}
		}
		It("Should validate a full config", func() {
			Expect(full().Validate()).To(Succeed())
		})
		It("Should take the fields that the other config sets", func() {
			other := full()
			merged := task.StopperConfig{
				DB:      &gorp.DB{},
				Task:    &task.Service{},
				Status:  &status.Service{},
				Framer:  &framer.Service{},
				Timeout: time.Minute,
				Clock:   &timetestutil.Clock{},
			}.Override(other)
			Expect(merged.DB).To(BeIdenticalTo(other.DB))
			Expect(merged.Task).To(BeIdenticalTo(other.Task))
			Expect(merged.Status).To(BeIdenticalTo(other.Status))
			Expect(merged.Framer).To(BeIdenticalTo(other.Framer))
			Expect(merged.Timeout).To(Equal(other.Timeout))
			Expect(merged.Clock).To(BeIdenticalTo(other.Clock))
		})
		It("Should keep its fields when the other config is empty", func() {
			cfg := full()
			merged := cfg.Override(task.StopperConfig{})
			Expect(merged.DB).To(BeIdenticalTo(cfg.DB))
			Expect(merged.Task).To(BeIdenticalTo(cfg.Task))
			Expect(merged.Status).To(BeIdenticalTo(cfg.Status))
			Expect(merged.Framer).To(BeIdenticalTo(cfg.Framer))
			Expect(merged.Timeout).To(Equal(cfg.Timeout))
			Expect(merged.Clock).To(BeIdenticalTo(cfg.Clock))
		})
		It("Should default the timeout and the clock", func() {
			cfg := full()
			cfg.Timeout = 0
			cfg.Clock = nil
			Expect(task.NewStopper(cfg)).ToNot(BeNil())
		})
		DescribeTable(
			"Should fail when a field is missing",
			func(unset func(*task.StopperConfig), msg string) {
				cfg := full()
				unset(&cfg)
				Expect(cfg.Validate()).To(MatchError(msg))
				Expect(task.NewStopper(cfg)).Error().To(MatchError(msg))
			},
			Entry(
				"db",
				func(c *task.StopperConfig) { c.DB = nil },
				"db: must be non-nil",
			),
			Entry(
				"task",
				func(c *task.StopperConfig) { c.Task = nil },
				"task: must be non-nil",
			),
			Entry(
				"status",
				func(c *task.StopperConfig) { c.Status = nil },
				"status: must be non-nil",
			),
			Entry(
				"framer",
				func(c *task.StopperConfig) { c.Framer = nil },
				"framer: must be non-nil",
			),
		)
		It("Should reject a config with no clock", func() {
			cfg := full()
			cfg.Clock = nil
			Expect(cfg.Validate()).To(MatchError("clock: must be non-nil"))
		})
		It("Should reject a negative timeout", func() {
			cfg := full()
			cfg.Timeout = -time.Second
			Expect(cfg.Validate()).To(MatchError("timeout: must be positive"))
		})
	})

	Describe("Stop and Running", func() {
		var (
			node testutil.Node
			svc  *service.Layer
		)
		BeforeEach(func(ctx SpecContext) {
			node = testutil.NewNode(ctx)
			svc = MustOpenContext(layer.Open(ctx, node))
		})
		const timeout = 10 * time.Second
		withClock := func(clock xtime.Clock) *task.Stopper {
			GinkgoHelper()
			return MustSucceed(task.NewStopper(task.StopperConfig{
				DB:      node.DB,
				Task:    svc.Task,
				Status:  svc.Status,
				Framer:  svc.Framer,
				Timeout: timeout,
				Clock:   clock,
			}))
		}
		// stop runs Stop on a new goroutine and returns the channel of its result.
		stop := func(
			ctx context.Context,
			s *task.Stopper,
			keys []task.Key,
		) <-chan error {
			done := make(chan error, 1)
			go func() { done <- s.Stop(ctx, keys) }()
			return done
		}
		// setRunning writes the status that t reports when it starts or stops.
		setRunning := func(ctx context.Context, t task.Task, running bool) {
			GinkgoHelper()
			stat := task.Status{
				Owner:   new(t.ResourceID()),
				Variant: status.VariantSuccess,
				Message: "Task status",
				Time:    telem.Now(),
				Details: task.StatusDetails{Running: running},
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Status.NewWriter(tx).Set(ctx, &stat)
			})).To(Succeed())
		}
		// createTask creates a task on a new rack, because the rack monitor marks the
		// tasks of a rack that is silent for a health check interval as not running.
		createTask := func(ctx SpecContext, running bool) task.Task {
			GinkgoHelper()
			r := rack.Rack{Name: "Driver"}
			t := task.Task{Type: pagerduty.AlertTaskType}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				if err := svc.Rack.NewWriter(tx).Create(ctx, &r); err != nil {
					return err
				}
				t.Rack, t.Name = new(r.Key), "On rack "+r.Key.String()
				return svc.Task.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			setRunning(ctx, t, running)
			return t
		}
		It("Should name only the tasks that report running", func(ctx SpecContext) {
			on, off := createTask(ctx, true), createTask(ctx, false)
			s := withClock(&timetestutil.Clock{})
			Expect(s.Running(ctx, []task.Key{on.Key, off.Key, uuid.New()})).
				To(Equal([]task.Key{on.Key}))
			Expect(s.Running(ctx, []task.Key{off.Key})).To(BeEmpty())
		})
		It("Should read the running tasks from a snapshot", func(ctx SpecContext) {
			on, off := createTask(ctx, true), createTask(ctx, false)
			keys := []task.Key{on.Key, off.Key, uuid.New()}
			Expect(node.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
				Expect(task.Running(ctx, snap, svc.Status, keys)).
					To(Equal([]task.Key{on.Key}))
				return nil
			})).To(Succeed())
		})
		It("Should return when a running task reports that it stopped", func(
			ctx SpecContext,
		) {
			t := createTask(ctx, true)
			clock := &timetestutil.Clock{}
			done := stop(ctx, withClock(clock), []task.Key{t.Key})
			Eventually(clock.Pending).Should(Equal(1))
			setRunning(ctx, t, false)
			Eventually(done).Should(Receive(Succeed()))
		})
		It("Should hold control of the command channel as Task stopper", func(
			ctx SpecContext,
		) {
			holders := make(chan string, 10)
			disconnect := node.Framer.OnControlUpdate(
				func(_ context.Context, u framer.ControlUpdate) {
					for _, t := range u.Transfers {
						if t.To == nil {
							continue
						}
						select {
						case holders <- t.To.Subject.Name:
						default:
						}
					}
				},
			)
			defer disconnect()
			t := createTask(ctx, true)
			clock := &timetestutil.Clock{}
			done := stop(ctx, withClock(clock), []task.Key{t.Key})
			Eventually(holders).Should(Receive(Equal("Task stopper")))
			clock.Advance(timeout)
			Eventually(done).Should(Receive(Succeed()))
		})
		// The clock never moves, so a Stop that returns did not wait for its timeout.
		It("Should not wait for no keys", func(ctx SpecContext) {
			Expect(withClock(&timetestutil.Clock{}).Stop(ctx, nil)).To(Succeed())
		})
		It("Should not wait for a task that is not running", func(ctx SpecContext) {
			t := createTask(ctx, false)
			Expect(
				withClock(&timetestutil.Clock{}).Stop(ctx, []task.Key{t.Key}),
			).To(Succeed())
		})
		It("Should return at the timeout with no error", func(ctx SpecContext) {
			t := createTask(ctx, true)
			clock := &timetestutil.Clock{}
			done := stop(ctx, withClock(clock), []task.Key{t.Key})
			Eventually(clock.Pending).Should(Equal(1))
			clock.Advance(timeout - time.Nanosecond)
			Consistently(done, 100*time.Millisecond).ShouldNot(Receive())
			clock.Advance(time.Nanosecond)
			Eventually(done).Should(Receive(Succeed()))
		})
		It("Should return no error for a caller whose deadline passed", func(
			ctx SpecContext,
		) {
			t := createTask(ctx, true)
			reqCtx, cancel := context.WithDeadline(ctx, time.Now())
			defer cancel()
			Expect(withClock(xtime.Real).Stop(reqCtx, []task.Key{t.Key})).To(Succeed())
		})
		It("Should return the error of a canceled caller", func(ctx SpecContext) {
			t := createTask(ctx, true)
			reqCtx, cancel := context.WithCancel(ctx)
			defer time.AfterFunc(50*time.Millisecond, cancel).Stop()
			Expect(withClock(xtime.Real).Stop(reqCtx, []task.Key{t.Key})).
				To(MatchError(context.Canceled))
		})
		It("Should return the tasks that report running", func(ctx SpecContext) {
			on, off := createTask(ctx, true), createTask(ctx, false)
			other := createTask(ctx, true)
			Expect(task.Running(ctx, node.DB, svc.Status, []task.Key{on.Key, off.Key})).
				To(Equal([]task.Key{on.Key}))
			Expect(
				task.Running(ctx, node.DB, svc.Status, []task.Key{on.Key, other.Key}),
			).
				To(ConsistOf(on.Key, other.Key))
		})
		It("Should read the statuses as the snapshot holds them", func(
			ctx SpecContext,
		) {
			t := createTask(ctx, true)
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				Expect(svc.Status.NewWriter(tx).Set(ctx, &task.Status{
					Owner:   new(t.ResourceID()),
					Variant: status.VariantSuccess,
					Message: "Task status",
					Time:    telem.Now(),
					Details: task.StatusDetails{Running: false},
				})).To(Succeed())
				Expect(
					task.Running(ctx, tx, svc.Status, []task.Key{t.Key}),
				).To(BeEmpty())
				Expect(task.Running(ctx, node.DB, svc.Status, []task.Key{t.Key})).
					To(Equal([]task.Key{t.Key}))
				return nil
			})).To(Succeed())
		})
	})
})
