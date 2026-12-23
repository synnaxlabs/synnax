// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package activity_test

import (
	"context"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/activity"
	"github.com/synnaxlabs/synnax/pkg/service/pagerduty"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

var _ = Describe("ServiceConfig", func() {
	full := func() activity.ServiceConfig {
		return activity.ServiceConfig{
			DB:       &gorp.DB{},
			Task:     &task.Service{},
			Status:   &status.Service{},
			Interval: time.Second,
			Clock:    xtime.Real,
		}
	}

	It("Should take the fields that the other config sets", func() {
		other := full()
		merged := activity.ServiceConfig{
			DB:       &gorp.DB{},
			Task:     &task.Service{},
			Status:   &status.Service{},
			Interval: time.Minute,
			Clock:    &timetestutil.Clock{},
		}.Override(other)
		Expect(merged.DB).To(BeIdenticalTo(other.DB))
		Expect(merged.Task).To(BeIdenticalTo(other.Task))
		Expect(merged.Status).To(BeIdenticalTo(other.Status))
		Expect(merged.Interval).To(Equal(other.Interval))
		Expect(merged.Clock).To(BeIdenticalTo(other.Clock))
	})

	It("Should default the interval and the clock", func() {
		cfg := full()
		cfg.Interval, cfg.Clock = 0, nil
		Expect(activity.NewService(cfg)).ToNot(BeNil())
	})

	DescribeTable("Should fail when a field is missing",
		func(unset func(*activity.ServiceConfig), msg string) {
			cfg := full()
			unset(&cfg)
			Expect(cfg.Validate()).To(MatchError(msg))
		},
		Entry("db", func(c *activity.ServiceConfig) {
			c.DB = nil
		}, "db: must be non-nil"),
		Entry("task", func(c *activity.ServiceConfig) {
			c.Task = nil
		}, "task: must be non-nil"),
		Entry("status", func(c *activity.ServiceConfig) {
			c.Status = nil
		}, "status: must be non-nil"),
		Entry("interval", func(c *activity.ServiceConfig) {
			c.Interval = 0
		}, "interval: must be positive"),
		Entry("clock", func(c *activity.ServiceConfig) {
			c.Clock = nil
		}, "clock: must be non-nil"),
	)
})

var _ = Describe("Service", func() {
	var (
		node  testutil.Node
		svc   *service.Layer
		clock *timetestutil.Clock
		s     *activity.Service
		login = resource.ID{Type: resource.TypeUser, Key: uuid.New().String()}
	)
	BeforeEach(func(ctx SpecContext) {
		node = testutil.NewNode(ctx)
		svc = MustOpenContext(layer.Open(ctx, node))
		clock = &timetestutil.Clock{}
		s = MustSucceed(activity.NewService(activity.ServiceConfig{
			DB:     node.DB,
			Task:   svc.Task,
			Status: svc.Status,
			Clock:  clock,
		}))
	})

	setRunning := func(ctx context.Context, t task.Task, running bool) {
		GinkgoHelper()
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Status.NewWriter(tx).Set(ctx, &task.Status{
				Owner:   new(t.ResourceID()),
				Variant: status.VariantSuccess,
				Message: "Task status",
				Time:    telem.Now(),
				Details: task.StatusDetails{Running: running},
			})
		})).To(Succeed())
	}
	// createTask creates a task on a new rack, because the rack monitor marks the tasks
	// of a silent rack as not running.
	createTask := func(
		ctx SpecContext,
		name string,
		internal, running bool,
	) task.Task {
		GinkgoHelper()
		r := rack.Rack{Name: "Driver"}
		t := task.Task{Type: pagerduty.AlertTaskType, Name: name, Internal: internal}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := svc.Rack.NewWriter(tx).Create(ctx, &r); err != nil {
				return err
			}
			t.Rack = new(r.Key)
			return svc.Task.NewWriter(tx).Create(ctx, &t)
		})).To(Succeed())
		setRunning(ctx, t, running)
		return t
	}
	taskNamed := func(name string) installation.Activity {
		return installation.Activity{Type: installation.ActivityTypeTask, Name: name}
	}
	writerNamed := func(name string) installation.Activity {
		return installation.Activity{Type: installation.ActivityTypeWriter, Name: name}
	}

	Describe("The first report of Watch", func() {
		current := func(ctx SpecContext) (activities []installation.Activity) {
			GinkgoHelper()
			wCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			Expect(s.Watch(wCtx, func(a []installation.Activity) {
				activities = a
				cancel()
			})).To(Succeed())
			return activities
		}

		It("Should return nothing on an idle Core", func(ctx SpecContext) {
			Expect(current(ctx)).To(BeEmpty())
		})

		It("Should return the running tasks that are not internal", func(
			ctx SpecContext,
		) {
			createTask(ctx, "Read tank", false, true)
			createTask(ctx, "Read engine", false, true)
			createTask(ctx, "Stopped", false, false)
			createTask(ctx, "Scanner", true, true)
			Expect(current(ctx)).To(Equal([]installation.Activity{
				taskNamed("Read engine"), taskNamed("Read tank"),
			}))
		})

		It("Should return a writer until its release", func(ctx SpecContext) {
			release := s.OpenWriter(ctx, login, control.Subject{Name: "Script"})
			other := s.OpenWriter(ctx, login, control.Subject{Name: "Notebook"})
			Expect(current(ctx)).To(Equal([]installation.Activity{
				writerNamed("Notebook"), writerNamed("Script"),
			}))
			release()
			Expect(current(ctx)).
				To(Equal([]installation.Activity{writerNamed("Notebook")}))
			other()
			Expect(current(ctx)).To(BeEmpty())
		})

		It("Should return one entry for the writers of one name", func(
			ctx SpecContext,
		) {
			release := s.OpenWriter(ctx, login, control.Subject{Name: "Script"})
			defer s.OpenWriter(ctx, login, control.Subject{Name: "Script"})()
			Expect(current(ctx)).To(HaveLen(1))
			release()
			Expect(current(ctx)).To(HaveLen(1))
		})

		It("Should not count a task and its writers twice", func(ctx SpecContext) {
			t := createTask(ctx, "Read tank", false, true)
			for _, key := range []string{t.Key.String(), t.Key.String() + ".check"} {
				defer s.OpenWriter(
					ctx,
					login,
					control.Subject{Key: key, Name: "Read tank"},
				)()
			}
			Expect(current(ctx)).
				To(Equal([]installation.Activity{taskNamed("Read tank")}))
		})

		It("Should not count a writer of a Driver", func(ctx SpecContext) {
			defer s.OpenWriter(
				ctx,
				resource.ID{Type: resource.TypeRack, Key: "65537"},
				control.Subject{Key: uuid.New().String(), Name: "Read tank (spool)"},
			)()
			Expect(current(ctx)).To(BeEmpty())
		})
	})

	Describe("Watch", func() {
		// watch starts a Watch that ends with the spec, and returns its reports.
		watch := func(ctx SpecContext) <-chan []installation.Activity {
			reports := make(chan []installation.Activity, 10)
			wCtx, cancel := context.WithCancel(ctx)
			done := make(chan error, 1)
			go func() {
				done <- s.Watch(wCtx, func(a []installation.Activity) { reports <- a })
			}()
			DeferCleanup(func() {
				cancel()
				Eventually(done).Should(Receive(BeNil()))
			})
			return reports
		}

		It("Should report at once, and after each kind of change", func(
			ctx SpecContext,
		) {
			t := createTask(ctx, "Read tank", false, false)
			reports := watch(ctx)
			Eventually(reports).Should(Receive(BeEmpty()))
			next := func() []installation.Activity {
				GinkgoHelper()
				Eventually(clock.Pending).Should(Equal(1))
				clock.Advance(time.Second)
				var report []installation.Activity
				Eventually(reports).Should(Receive(&report))
				return report
			}
			setRunning(ctx, t, true)
			Expect(next()).To(Equal([]installation.Activity{taskNamed("Read tank")}))
			release := s.OpenWriter(ctx, login, control.Subject{Name: "Script"})
			Expect(next()).To(Equal([]installation.Activity{
				taskNamed("Read tank"), writerNamed("Script"),
			}))
			release()
			Expect(next()).To(HaveLen(1))
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Task.NewWriter(tx).Delete(ctx, t.Key, false)
			})).To(Succeed())
			Expect(next()).To(BeEmpty())
		})

		It("Should report many changes in one interval once", func(ctx SpecContext) {
			reports := watch(ctx)
			Eventually(reports).Should(Receive())
			Eventually(clock.Pending).Should(Equal(1))
			for range 5 {
				defer s.OpenWriter(ctx, login, control.Subject{Name: "Script"})()
			}
			clock.Advance(time.Second)
			Eventually(reports).Should(Receive(HaveLen(1)))
			Eventually(clock.Pending).Should(Equal(1))
			clock.Advance(time.Second)
			Consistently(reports, 50*time.Millisecond).ShouldNot(Receive())
		})
	})
})
