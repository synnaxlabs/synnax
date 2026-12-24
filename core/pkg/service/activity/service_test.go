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
	"io"
	"sync/atomic"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/activity"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/pagerduty"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// failingDB is a database whose reads fail while failing is true.
type failingDB struct {
	kv.DB
	failing atomic.Bool
}

var errRead = errors.New("the disk is gone")

func (d *failingDB) Get(key []byte, opts ...any) ([]byte, io.Closer, error) {
	if d.failing.Load() {
		return nil, nil, errRead
	}
	return d.DB.Get(key, opts...)
}

func (d *failingDB) OpenIterator(opts kv.IteratorOptions) (kv.Iterator, error) {
	if d.failing.Load() {
		return nil, errRead
	}
	return d.DB.OpenIterator(opts)
}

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
	// epoch is when each spec starts.
	const epoch = 1000 * telem.SecondTS
	BeforeEach(func(ctx SpecContext) {
		node = testutil.NewNode(ctx)
		svc = MustOpenContext(layer.Open(ctx, node))
		clock = timetestutil.NewClock(epoch.Time())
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
	setAutoStart := func(ctx context.Context, t task.Task, autoStart bool) {
		GinkgoHelper()
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := svc.Task.NewWriter(tx).Apply(
				ctx,
				t.Key,
				task.NewSetAction(task.SetPayload{
					Path:  []string{"config", "auto_start"},
					Value: autoStart,
				}),
			)
			return err
		})).To(Succeed())
	}
	// taskNamed returns the activity of a task that starts again only by hand.
	taskNamed := func(name string, started telem.TimeStamp) installation.Activity {
		return installation.Activity{Variant: installation.TaskActivity{
			BaseActivity: installation.BaseActivity{Name: name, Started: started},
		}}
	}
	writerNamed := func(name string, started telem.TimeStamp) installation.Activity {
		return installation.Activity{Variant: installation.WriterActivity{
			BaseActivity: installation.BaseActivity{Name: name, Started: started},
		}}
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
				taskNamed("Read engine", epoch), taskNamed("Read tank", epoch),
			}))
		})

		It("Should return a writer until its release", func(ctx SpecContext) {
			release := s.OpenWriter(ctx, login, control.Subject{Name: "Script"})
			other := s.OpenWriter(ctx, login, control.Subject{Name: "Notebook"})
			Expect(current(ctx)).To(Equal([]installation.Activity{
				writerNamed("Notebook", epoch), writerNamed("Script", epoch),
			}))
			release()
			Expect(current(ctx)).
				To(Equal([]installation.Activity{writerNamed("Notebook", epoch)}))
			other()
			Expect(current(ctx)).To(BeEmpty())
		})

		It("Should return the first open writer of one name", func(ctx SpecContext) {
			script := func(started telem.TimeStamp) []installation.Activity {
				return []installation.Activity{writerNamed("Script", started)}
			}
			release := s.OpenWriter(ctx, login, control.Subject{Name: "Script"})
			clock.Advance(time.Second)
			defer s.OpenWriter(ctx, login, control.Subject{Name: "Script"})()
			Expect(current(ctx)).To(Equal(script(epoch)))
			release()
			Expect(current(ctx)).To(Equal(script(epoch + telem.SecondTS)))
		})

		It("Should not count a task and its writers twice", func(ctx SpecContext) {
			t := createTask(ctx, "Read tank", false, true)
			source := framer.SubjectReference(t.ResourceID())
			for _, name := range []string{"Read tank", "Read tank (check)"} {
				defer s.OpenWriter(
					ctx,
					login,
					control.Subject{Name: name, Source: source},
				)()
			}
			Expect(current(ctx)).
				To(Equal([]installation.Activity{taskNamed("Read tank", epoch)}))
		})

		DescribeTable("Should return a writer whose source is not a task of the Core",
			func(ctx SpecContext, source control.Reference) {
				defer s.OpenWriter(
					ctx,
					login,
					control.Subject{Name: "Engine", Source: &source},
				)()
				Expect(current(ctx)).
					To(Equal([]installation.Activity{writerNamed("Engine", epoch)}))
			},
			Entry("but a schematic", control.Reference{
				Type: string(resource.TypeSchematic), Key: uuid.New().String(),
			}),
			Entry("but a deleted task", control.Reference{
				Type: string(resource.TypeTask), Key: uuid.New().String(),
			}),
		)

		It("Should not count a writer of a Driver", func(ctx SpecContext) {
			defer s.OpenWriter(
				ctx,
				resource.ID{Type: resource.TypeRack, Key: "65537"},
				control.Subject{Name: "Read tank (spool)"},
			)()
			Expect(current(ctx)).To(BeEmpty())
		})

		// noSetting creates a running task of a type with no Auto start setting.
		noSetting := func(ctx SpecContext) task.Task {
			GinkgoHelper()
			r := rack.Rack{Name: "Driver"}
			t := task.Task{Type: "rack_status", Name: "Heartbeat"}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				if err := svc.Rack.NewWriter(tx).Create(ctx, &r); err != nil {
					return err
				}
				t.Rack = new(r.Key)
				return svc.Task.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			setRunning(ctx, t, true)
			return t
		}

		It("Should not promise a new start of a task with no such setting", func(
			ctx SpecContext,
		) {
			noSetting(ctx)
			Expect(current(ctx)).To(HaveExactElements(taskNamed("Heartbeat", epoch)))
		})

		It("Should keep a task with no stored config beside the others", func(
			ctx SpecContext,
		) {
			t := noSetting(ctx)
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.RackTask.Status.Delete(ctx, tx, t.Key)
			})).To(Succeed())
			setAutoStart(ctx, createTask(ctx, "Pump", false, true), true)
			Expect(current(ctx)).To(HaveExactElements(
				taskNamed("Heartbeat", epoch),
				HaveField("Variant.AutoStart", BeTrue()),
			))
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
		// next ends the interval, and returns the report that follows it.
		next := func(
			reports <-chan []installation.Activity,
		) (report []installation.Activity) {
			GinkgoHelper()
			Eventually(clock.Pending).Should(Equal(1))
			clock.Advance(time.Second)
			Eventually(reports).Should(Receive(&report))
			return report
		}

		It("Should report at once, and after each kind of change", func(
			ctx SpecContext,
		) {
			t := createTask(ctx, "Read tank", false, false)
			reports := watch(ctx)
			Eventually(reports).Should(Receive(BeEmpty()))
			setRunning(ctx, t, true)
			tank := taskNamed("Read tank", epoch+telem.SecondTS)
			Expect(next(reports)).To(Equal([]installation.Activity{tank}))
			release := s.OpenWriter(ctx, login, control.Subject{Name: "Script"})
			Expect(next(reports)).To(Equal([]installation.Activity{
				tank, writerNamed("Script", epoch+telem.SecondTS),
			}))
			release()
			Expect(next(reports)).To(HaveLen(1))
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Task.NewWriter(tx).Delete(ctx, t.Key, false)
			})).To(Succeed())
			Expect(next(reports)).To(BeEmpty())
		})

		It("Should keep the start of a task until it stops", func(ctx SpecContext) {
			t := createTask(ctx, "Read tank", false, true)
			reports := watch(ctx)
			tank := func(started telem.TimeStamp) []installation.Activity {
				return []installation.Activity{taskNamed("Read tank", started)}
			}
			Eventually(reports).Should(Receive(Equal(tank(epoch))))
			By("Reporting a later status of the same start")
			setRunning(ctx, t, true)
			Expect(next(reports)).To(Equal(tank(epoch)))
			By("Stopping")
			setRunning(ctx, t, false)
			Expect(next(reports)).To(BeEmpty())
			By("Starting")
			setRunning(ctx, t, true)
			Expect(next(reports)).To(Equal(tank(epoch + 3*telem.SecondTS)))
			By("Stopping and starting between two reports")
			setRunning(ctx, t, false)
			setRunning(ctx, t, true)
			Expect(next(reports)).To(Equal(tank(epoch + 4*telem.SecondTS)))
		})

		It("Should report a change of Auto start while the task is running", func(
			ctx SpecContext,
		) {
			t := createTask(ctx, "Read tank", false, true)
			reports := watch(ctx)
			autoStart := func(v bool) OmegaMatcher {
				return HaveExactElements(HaveField("Variant", And(
					HaveField("AutoStart", v),
					HaveField("Started", epoch),
				)))
			}
			Eventually(reports).Should(Receive(autoStart(false)))
			setAutoStart(ctx, t, true)
			Expect(next(reports)).To(autoStart(true))
			setAutoStart(ctx, t, false)
			Expect(next(reports)).To(autoStart(false))
		})

		It("Should log the first of the searches that fail in a series", func(
			ctx SpecContext,
		) {
			core, logs := observer.New(zapcore.WarnLevel)
			kvDB := &failingDB{DB: node.DB.DB}
			kvDB.failing.Store(true)
			s = MustSucceed(activity.NewService(activity.ServiceConfig{
				Instrumentation: alamos.New("activity", alamos.WithLogger(MustSucceed(
					alamos.NewLogger(alamos.LoggerConfig{ZapLogger: zap.New(core)}),
				))),
				DB:     gorp.Wrap(kvDB, gorp.WithCodec(node.DB.Codec)),
				Task:   svc.Task,
				Status: svc.Status,
				Clock:  clock,
			}))
			reports := watch(ctx)
			for range 3 {
				Eventually(clock.Pending).Should(Equal(1))
				clock.Advance(time.Second)
			}
			Eventually(clock.Pending).Should(Equal(1))
			Expect(logs.FilterMessage("failed to find what a stop interrupts").Len()).
				To(Equal(1))
			Expect(reports).ToNot(Receive())
			By("Reporting once a search succeeds")
			kvDB.failing.Store(false)
			Expect(next(reports)).To(BeEmpty())
			By("Logging the next series")
			kvDB.failing.Store(true)
			defer s.OpenWriter(ctx, login, control.Subject{Name: "Script"})()
			Eventually(clock.Pending).Should(Equal(1))
			clock.Advance(time.Second)
			Eventually(logs.Len).Should(Equal(2))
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
