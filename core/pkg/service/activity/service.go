// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package activity finds what a stop of the Core interrupts: each task that a person
// made and that is running, and each open client writer that saves data and belongs to
// no task.
package activity

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// ServiceConfig is the configuration for creating a Service.
type ServiceConfig struct {
	// Instrumentation logs each search that Watch repeats after an error.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
	// DB opens the snapshots that a search reads.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Task retrieves the tasks.
	//
	// [REQUIRED]
	Task *task.Service
	// Status reports which tasks are running.
	//
	// [REQUIRED]
	Status *status.Service
	// Interval is the least time between two reports of Watch.
	//
	// [OPTIONAL] - Defaults to 1 second.
	Interval time.Duration
	// Clock paces the reports of Watch.
	//
	// [OPTIONAL] - Defaults to xtime.Real.
	Clock xtime.Clock
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Task = override.Nil(c.Task, other.Task)
	c.Status = override.Nil(c.Status, other.Status)
	c.Interval = override.Numeric(c.Interval, other.Interval)
	c.Clock = override.Nil(c.Clock, other.Clock)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("task", c.Task)
	v.NotNil("status", c.Status)
	v.Positive("interval", c.Interval)
	v.NotNil("clock", c.Clock)
	return v.Error()
}

// Service finds what a stop of the Core interrupts. It is safe for concurrent use.
type Service struct {
	cfg ServiceConfig
	// writersChanged notifies each Watch that a writer opened or closed.
	writersChanged observe.Observer[struct{}]
	mu             struct {
		sync.Mutex
		next    uint64
		writers map[uint64]control.Subject
	}
}

// NewService creates a Service from the given configurations.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(
		ServiceConfig{Interval: time.Second, Clock: xtime.Real},
		cfgs...,
	)
	if err != nil {
		return nil, err
	}
	s := &Service{cfg: cfg, writersChanged: observe.New[struct{}]()}
	s.mu.writers = make(map[uint64]control.Subject)
	return s, nil
}

// OpenWriter adds a client writer that saves data. The caller must call release once
// the writer closes. login is what the client logged in as, and subject is the control
// subject of the writer. A writer of a Driver, which logs in as a rack, belongs to a
// task, so OpenWriter does not add it.
func (s *Service) OpenWriter(
	ctx context.Context,
	login resource.ID,
	subject control.Subject,
) (release func()) {
	if login.Type == resource.TypeRack {
		return func() {}
	}
	s.mu.Lock()
	key := s.mu.next
	s.mu.next++
	s.mu.writers[key] = subject
	s.mu.Unlock()
	s.writersChanged.Notify(ctx, struct{}{})
	return func() {
		s.mu.Lock()
		delete(s.mu.writers, key)
		s.mu.Unlock()
		s.writersChanged.Notify(ctx, struct{}{})
	}
}

// retrieve returns what a stop of the Core interrupts now.
func (s *Service) retrieve(ctx context.Context) ([]installation.Activity, error) {
	var (
		tasks    []task.Task
		statuses []task.Status
	)
	if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		if err := s.cfg.Task.NewRetrieve().
			Entries(&tasks).
			Exec(ctx, snap); err != nil {
			return err
		}
		return s.cfg.Status.NewRetrieve[task.StatusDetails]().
			Where(status.MatchOwners[task.StatusDetails](
				task.ResourceIDsFromTasks(tasks)...,
			)).
			Entries(&statuses).
			Exec(ctx, snap)
	}); errors.Skip(err, query.ErrNotFound) != nil {
		return nil, err
	}
	running := make(set.Set[resource.ID])
	for _, st := range statuses {
		if st.Details.Running && st.Owner != nil {
			running.Add(*st.Owner)
		}
	}
	activities := make([]installation.Activity, 0, len(running))
	for _, t := range tasks {
		if !t.Internal && running.Contains(t.ResourceID()) {
			activities = append(activities, installation.Activity{
				Type: installation.ActivityTypeTask,
				Name: t.Name,
			})
		}
	}
	slices.SortFunc(activities, func(a, b installation.Activity) int {
		return cmp.Compare(a.Name, b.Name)
	})
	for _, name := range s.writerNames(tasks) {
		activities = append(activities, installation.Activity{
			Type: installation.ActivityTypeWriter,
			Name: name,
		})
	}
	return activities, nil
}

// writerNames returns the sorted names of the open writers that belong to none of
// tasks. A task opens its writers with its key as the key of the control subject, or
// with its key, a dot, and a suffix.
func (s *Service) writerNames(tasks []task.Task) []string {
	keys := set.New(lo.Map(tasks, func(t task.Task, _ int) string {
		return t.Key.String()
	})...)
	names := make(set.Set[string])
	s.mu.Lock()
	for _, subject := range s.mu.writers {
		if key, _, _ := strings.Cut(subject.Key, "."); !keys.Contains(key) {
			names.Add(subject.Name)
		}
	}
	s.mu.Unlock()
	return slices.Sorted(maps.Keys(names))
}

// Watch calls report with what a stop of the Core interrupts, at once and then after
// each change, until ctx ends: the tasks by name, then the writers by name. Writers
// with the same name count as one. Watch logs an error and tries again after the
// interval.
func (s *Service) Watch(
	ctx context.Context,
	report func([]installation.Activity),
) error {
	changed := make(chan struct{}, 1)
	signal := func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	}
	signal()
	disconnectWriters := s.writersChanged.OnChange(
		func(context.Context, struct{}) { signal() },
	)
	defer disconnectWriters()
	disconnectTasks := s.cfg.Task.Observe().OnChange(
		func(context.Context, gorp.TxReader[task.Key, *task.Task]) { signal() },
	)
	defer disconnectTasks()
	disconnectStatuses := s.cfg.Status.Observe().OnChange(func(
		_ context.Context,
		r gorp.TxReader[status.Key, *status.Status[any]],
	) {
		for c := range r {
			// A deleted status has no owner to check.
			if c.Kind == gorp.ChangeDelete ||
				(c.Value.Owner != nil && c.Value.Owner.Type == resource.TypeTask) {
				signal()
				return
			}
		}
	})
	defer disconnectStatuses()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-changed:
		}
		activities, err := s.retrieve(ctx)
		if err == nil {
			report(activities)
		} else if ctx.Err() == nil {
			s.cfg.L.Warn("failed to find what a stop interrupts", zap.Error(err))
			signal()
		}
		if !s.wait(ctx) {
			return nil
		}
	}
}

// wait waits for the interval, and returns false when ctx ends first.
func (s *Service) wait(ctx context.Context) bool {
	done := make(chan struct{})
	timer := s.cfg.Clock.RunAt(
		s.cfg.Clock.Now().Add(s.cfg.Interval),
		func() { close(done) },
	)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-done:
		return true
	}
}
