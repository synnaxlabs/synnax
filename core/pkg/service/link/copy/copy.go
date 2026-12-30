// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package copy copies the stored samples of channels of this Core to the Core at the
// other end of a link.
package copy

import (
	"context"
	"sync"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/copy/ranges"
	"github.com/synnaxlabs/synnax/pkg/service/link/copy/remote"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/metadata"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/breaker"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/lifetime"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// taskType is the type of a task that copies channels to a linked Core.
const taskType = "link_copy"

// FactoryConfig is the configuration of a Factory.
type FactoryConfig struct {
	alamos.Instrumentation
	// DB opens the transactions that status writes run in.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Status stores the progress of each copy.
	//
	// [REQUIRED]
	Status *status.Service
	// Link logs in to the other Cores.
	//
	// [REQUIRED]
	Link *link.Service
	// ClusterKey is the cluster key of this Core.
	//
	// [REQUIRED]
	ClusterKey uuid.UUID
	// Project holds the names of projects, by which copies find theirs.
	//
	// [REQUIRED]
	Project *project.Service
	// Group holds the channel folders that sources name.
	//
	// [REQUIRED]
	Group *group.Service
	// Channel holds the channels to copy.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Framer reads the samples to copy.
	//
	// [REQUIRED]
	Framer *framer.Service
	// Range holds the ranges to copy.
	//
	// [REQUIRED]
	Range *ranger.Service
	// Pair holds the metadata of the ranges.
	//
	// [REQUIRED]
	Pair *metadata.Service
	// Label holds the labels of the ranges.
	//
	// [REQUIRED]
	Label *label.Service
	// Color holds the named colors of the ranges and the labels.
	//
	// [REQUIRED]
	Color *color.Service
	// Task tells which task copies to a Core.
	//
	// [REQUIRED]
	Task *task.Service
	// MetricsFolder returns the key of the folder of the metrics of this Core, which no
	// task copies. It is first called when a task starts or a person asks for a plan.
	//
	// [REQUIRED]
	MetricsFolder func() group.Key
	// IsMetric reports whether a channel of this Core, in any folder, holds one of its
	// metrics. It is first called when MetricsFolder is.
	//
	// [REQUIRED]
	IsMetric func(channel.Channel) bool
	// SaveInterval is how often a task that copies saves its progress.
	//
	// [OPTIONAL] - Defaults to 10 s.
	SaveInterval telem.TimeSpan
	// FollowInterval is how often a task that copies takes over what changed in the
	// channels of its sources.
	//
	// [OPTIONAL] - Defaults to 5 s.
	FollowInterval telem.TimeSpan
	// Retry is the wait between two attempts to reach the other Core. Each field that
	// it leaves zero keeps the value of engine.DefaultConfig.
	//
	// [OPTIONAL]
	Retry breaker.Config
}

var (
	_ config.Config[FactoryConfig] = FactoryConfig{}

	defaultFactoryConfig = FactoryConfig{
		SaveInterval: 10 * telem.Second, FollowInterval: 5 * telem.Second,
	}
)

// Override implements config.Config.
func (c FactoryConfig) Override(other FactoryConfig) FactoryConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Status = override.Nil(c.Status, other.Status)
	c.Link = override.Nil(c.Link, other.Link)
	c.ClusterKey = override.UUID(c.ClusterKey, other.ClusterKey)
	c.Project = override.Nil(c.Project, other.Project)
	c.Group = override.Nil(c.Group, other.Group)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Framer = override.Nil(c.Framer, other.Framer)
	c.Range = override.Nil(c.Range, other.Range)
	c.Pair = override.Nil(c.Pair, other.Pair)
	c.Label = override.Nil(c.Label, other.Label)
	c.Color = override.Nil(c.Color, other.Color)
	c.Task = override.Nil(c.Task, other.Task)
	c.MetricsFolder = override.Nil(c.MetricsFolder, other.MetricsFolder)
	c.IsMetric = override.Nil(c.IsMetric, other.IsMetric)
	c.SaveInterval = override.Numeric(c.SaveInterval, other.SaveInterval)
	c.FollowInterval = override.Numeric(c.FollowInterval, other.FollowInterval)
	c.Retry = c.Retry.Override(other.Retry)
	return c
}

// Validate implements config.Config.
func (c FactoryConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("status", c.Status)
	v.NotNil("link", c.Link)
	v.Ternary("cluster_key", c.ClusterKey == uuid.Nil(), "must be set")
	v.NotNil("project", c.Project)
	v.NotNil("group", c.Group)
	v.NotNil("channel", c.Channel)
	v.NotNil("framer", c.Framer)
	v.NotNil("range", c.Range)
	v.NotNil("pair", c.Pair)
	v.NotNil("label", c.Label)
	v.NotNil("color", c.Color)
	v.NotNil("task", c.Task)
	v.NotNil("metrics_folder", c.MetricsFolder)
	v.NotNil("is_metric", c.IsMetric)
	v.Positive("save_interval", c.SaveInterval)
	v.Positive("follow_interval", c.FollowInterval)
	return v.Error()
}

// Factory configures the tasks that copy channels to a linked Core. From open to close
// it adds the samples that storage gets late, and the deletes, to the progress of each
// copy, also while its task is stopped. It is safe for concurrent use.
type Factory struct {
	cfg      FactoryConfig
	progress *registry
	ranges   *ranges.Registry
	// disconnects end the calls of the progress for changes of samples and of tasks.
	disconnects []observe.Disconnect
	guard       lifetime.Guard
	mu          sync.Mutex
	// stop ends the ctx of a running Run.
	stop context.CancelCauseFunc
	// running counts the Run that Close waits for.
	running sync.WaitGroup
	closed  bool
}

var _ driver.Factory = (*Factory)(nil)

// OpenFactory opens a Factory. Open it before anything writes samples, so that it
// misses no change. The caller must Close it after the last of its tasks stops.
func OpenFactory(ctx context.Context, cfgs ...FactoryConfig) (*Factory, error) {
	cfg, err := config.New(defaultFactoryConfig, cfgs...)
	if err != nil {
		return nil, err
	}
	f := &Factory{cfg: cfg}
	if f.progress, err = openRegistry(ctx, cfg); err != nil {
		return nil, err
	}
	if f.ranges, err = ranges.Open(ctx, ranges.Config{
		Instrumentation: cfg.Instrumentation,
		DB:              cfg.DB,
		Status:          cfg.Status,
		Task:            cfg.Task,
		Link:            cfg.Link,
		Range:           cfg.Range,
		Pair:            cfg.Pair,
		Label:           cfg.Label,
		Color:           cfg.Color,
		ClusterKey:      cfg.ClusterKey,
		Retry:           cfg.Retry,
	}); err != nil {
		return nil, errors.Combine(err, f.progress.close())
	}
	if err = f.ranges.Unread(); err != nil && f.progress.unread == nil {
		f.progress.unread = unreadError(err)
	}
	f.disconnects = []observe.Disconnect{
		cfg.Framer.OnHistoryChange(f.progress.onHistoryChange),
		cfg.Task.Observe().OnChange(f.progress.onTaskChange),
	}
	return f, nil
}

// Run saves the changes for each copy until ctx ends or Close is called. A second Run,
// or a Run after Close, returns an error.
func (f *Factory) Run(ctx context.Context) error {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return errors.New("run called after close")
	}
	if err := f.guard.Begin(); err != nil {
		f.mu.Unlock()
		return err
	}
	f.stop = stop
	f.running.Add(1)
	f.mu.Unlock()
	defer f.running.Done()
	defer f.guard.End()
	f.progress.follow(ctx)
	return nil
}

// Close ends a running Run, waits for it, and saves the changes that no save holds yet.
// It is safe to call concurrently with Run.
func (f *Factory) Close() error {
	f.mu.Lock()
	f.closed = true
	if f.stop != nil {
		f.stop(errors.New("copy factory closed"))
	}
	f.mu.Unlock()
	f.running.Wait()
	first, err := f.guard.Close()
	if first {
		for _, disconnect := range f.disconnects {
			disconnect()
		}
		// The ctx of Run has ended, and the changes must still be saved.
		f.progress.save(context.Background())
		err = errors.Combine(err, errors.Combine(f.ranges.Close(), f.progress.close()))
	}
	return err
}

// Name implements driver.Factory.
func (f *Factory) Name() string { return string(rack.IntegrationLink) }

// InitialTasks implements driver.Factory.
func (f *Factory) InitialTasks() []task.Task { return nil }

// ConfigureTask implements driver.Factory.
func (f *Factory) ConfigureTask(
	ctx context.Context,
	t task.Task,
	cmdKey string,
) (driver.Task, error) {
	if t.Type != taskType {
		return nil, driver.ErrTaskNotHandled
	}
	var cfg Config
	if err := t.Config.Unmarshal(&cfg); err != nil {
		driver.ConfigReporter{
			DB:              f.cfg.DB,
			Status:          f.cfg.Status,
			Instrumentation: f.cfg.Instrumentation,
		}.Report(ctx, t, cmdKey, err)
		return nil, err
	}
	ct, err := newCopyTask(f.cfg, t, cfg, f.progress, f.ranges)
	if err != nil {
		return nil, err
	}
	if cfg.AutoStart && cmdKey == driver.NoCommand {
		if err := ct.Start(ctx, cmdKey); err != nil {
			return nil, err
		}
	}
	return ct, nil
}

// Plan returns where the start of a task with cfg puts copies on the other Core. It
// changes nothing. It returns an error that wraps link.ErrDown when the link is down,
// query.ErrNotFound when it does not exist, and validate.ErrValidation when a task
// cannot copy with cfg. It does not tell when another task already copies to that Core,
// which refuses the start.
func (f *Factory) Plan(ctx context.Context, cfg Config) (Plan, error) {
	if err := cfg.Validate(); err != nil {
		return Plan{}, err
	}
	if len(cfg.Sources) == 0 {
		return Plan{}, errNoSources
	}
	var l link.Link
	if err := f.cfg.Link.NewRetrieve().
		Where(link.MatchKeys(cfg.Link)).
		Entry(&l).
		Exec(ctx, f.cfg.DB); err != nil {
		return Plan{}, err
	}
	there := &there{
		Core: remote.NewCore(f.cfg.Link, cfg.Link), here: f.cfg.ClusterKey,
	}
	defer there.Close()
	id, err := there.Identity(ctx)
	if err != nil {
		return Plan{}, err
	}
	if id.ClusterKey == there.here {
		return Plan{}, errSelf
	}
	held, err := there.holdings(ctx, id.StoreKey)
	if err != nil {
		return Plan{}, err
	}
	p, err := f.cfg.newPlacement(ctx, cfg, l.Name)
	if err != nil {
		return Plan{}, err
	}
	if err = p.validate(); err != nil {
		return Plan{}, err
	}
	if f.progress.unread != nil {
		return Plan{}, f.progress.unread
	}
	unknown := p.here
	if known, ok := f.progress.find(id.ClusterKey); ok {
		if p.paired, unknown, err = known.next(
			ctx, cfg.Link, p.here, held,
		); err != nil {
			return Plan{}, err
		}
	}
	if err = there.plan(ctx, p, held, unknown); err != nil {
		return Plan{}, err
	}
	return p.plan(), nil
}

// Unsent is a time of a channel that a task still copies from storage.
type Unsent struct {
	// Task is the name of the task.
	Task string
	// Channel is the channel that the task copies.
	Channel channel.Key
	// TimeRange holds every stored sample that the other Core has not stored.
	TimeRange telem.TimeRange
}

// Unsent returns what each task still copies, whether or not it works. A task that
// never reached the other Core copies nothing yet.
func (f *Factory) Unsent(ctx context.Context) ([]Unsent, error) {
	var unsent []Unsent
	for _, p := range f.progress.all() {
		found, err := p.unsent(ctx)
		if err != nil {
			return nil, err
		}
		unsent = append(unsent, found...)
	}
	return unsent, nil
}
