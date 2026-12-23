// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package sift

import (
	"context"
	"sync"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/service/sift/ingest"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/breaker"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/lifetime"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// ScanTaskType is the type of the internal task that checks Sift devices and answers
// their commands.
const ScanTaskType = "sift_scan"

const scanTaskName = "Sift Scanner"

// FactoryConfig is the configuration for the Sift driver factory.
type FactoryConfig struct {
	alamos.Instrumentation
	// DB opens the transactions that status writes run in.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Status writes the statuses of tasks and devices.
	//
	// [REQUIRED]
	Status *status.Service
	// Secret reads the API keys of Sift environments.
	//
	// [REQUIRED]
	Secret *secret.Service
	// Environments holds the Sift environments that tasks and uploads send to.
	//
	// [REQUIRED]
	Environments *environment.Service
	// Certificate reads the TLS certificates of typed environments.
	//
	// [REQUIRED]
	Certificate *certificate.Service
	// Ranger retrieves the ranges that uploads send and that streams make runs of.
	//
	// [REQUIRED]
	Ranger *ranger.Service
	// Channel retrieves the channels that uploads and streams send.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Framer reads the samples that uploads and streams send.
	//
	// [REQUIRED]
	Framer *framer.Service
	// Label reads the labels of ranges, which become the tags of Sift runs.
	//
	// [REQUIRED]
	Label *label.Service
	// Task follows the deletes and renames of stream tasks, which their progress
	// statuses follow.
	//
	// [REQUIRED]
	Task *task.Service
	// Timeout bounds one call to Sift from a check or a command.
	//
	// [OPTIONAL] - Defaults to 10 s.
	Timeout telem.TimeSpan
	// CheckpointInterval is how long uploads and streams send before they wait for
	// Sift to confirm what they sent and save their progress.
	//
	// [OPTIONAL] - Defaults to 10 s.
	CheckpointInterval telem.TimeSpan
	// Retry sets the wait between the attempts of an upload or a stream after a
	// temporary Sift failure. Each field it leaves zero keeps the value of
	// ingest.DefaultConfig.
	//
	// [OPTIONAL]
	Retry breaker.Config
}

var _ config.Config[FactoryConfig] = FactoryConfig{}

// DefaultFactoryConfig is the default configuration for the Sift driver factory.
var DefaultFactoryConfig = FactoryConfig{
	Timeout:            10 * telem.Second,
	CheckpointInterval: 10 * telem.Second,
}

// Override implements config.Config.
func (c FactoryConfig) Override(other FactoryConfig) FactoryConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Status = override.Nil(c.Status, other.Status)
	c.Secret = override.Nil(c.Secret, other.Secret)
	c.Environments = override.Nil(c.Environments, other.Environments)
	c.Certificate = override.Nil(c.Certificate, other.Certificate)
	c.Ranger = override.Nil(c.Ranger, other.Ranger)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Framer = override.Nil(c.Framer, other.Framer)
	c.Label = override.Nil(c.Label, other.Label)
	c.Task = override.Nil(c.Task, other.Task)
	c.Timeout = override.Numeric(c.Timeout, other.Timeout)
	c.CheckpointInterval = override.Numeric(
		c.CheckpointInterval,
		other.CheckpointInterval,
	)
	c.Retry = c.Retry.Override(other.Retry)
	return c
}

// Validate implements config.Config.
func (c FactoryConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("status", c.Status)
	v.NotNil("secret", c.Secret)
	v.NotNil("environments", c.Environments)
	v.NotNil("certificate", c.Certificate)
	v.NotNil("ranger", c.Ranger)
	v.NotNil("channel", c.Channel)
	v.NotNil("framer", c.Framer)
	v.NotNil("label", c.Label)
	v.NotNil("task", c.Task)
	v.Positive("timeout", c.Timeout)
	v.Positive("checkpoint_interval", c.CheckpointInterval)
	v.Exec(func() error {
		return validate.PathedError(
			ingest.DefaultConfig.Retry.Override(c.Retry).Validate(),
			"retry",
		)
	})
	return v.Error()
}

// Factory configures the Sift task types. It also deletes and renames the progress
// status of each stream task as the task is deleted or renamed, whether or not the task
// runs, and repairs the changes it missed when Run starts. From open to close, it adds
// the data that storage gets late to the progress of each stream task, also of a
// stopped one. Run runs the uploads of each rack that a scan task claims. Safe for
// concurrent use.
type Factory struct {
	cfg FactoryConfig
	// guard orders Run against Close.
	guard   lifetime.Guard
	mu      sync.Mutex
	uploads map[rack.Key]*rackUploads
	// stopping holds, for each rack whose scan task stops, a channel that closes when
	// the task releases the rack.
	stopping map[rack.Key]chan struct{}
	// added holds the uploaders that claim opened and Run has not started.
	added []*uploader
	// ended is true once Run returns or Close is called, so that no uploader starts.
	ended  bool
	closed bool
	// stop ends the ctx of a running Run.
	stop context.CancelCauseFunc
	// running counts the Run that Close waits for.
	running sync.WaitGroup
	// wake signals that a task was deleted or a stream task was set.
	wake chan struct{}
	// opened signals that claim added an uploader.
	opened     chan struct{}
	disconnect observe.Disconnect
	// progress holds the progress of each stream task.
	progress *progressRegistry
	// disconnectHistory ends the notices of late data to progress.
	disconnectHistory observe.Disconnect
}

var _ driver.Factory = (*Factory)(nil)

// OpenFactory opens the factory for the Sift task types. Open it before anything writes
// samples, so that it misses no late data. The caller must Close it after the last of
// its tasks stops.
func OpenFactory(ctx context.Context, cfgs ...FactoryConfig) (*Factory, error) {
	cfg, err := config.New(DefaultFactoryConfig, cfgs...)
	if err != nil {
		return nil, err
	}
	progress, err := openProgressRegistry(ctx, cfg)
	if err != nil {
		return nil, err
	}
	f := &Factory{
		cfg:      cfg,
		progress: progress,
		uploads:  make(map[rack.Key]*rackUploads),
		stopping: make(map[rack.Key]chan struct{}),
		wake:     make(chan struct{}, 1),
		opened:   make(chan struct{}, 1),
	}
	f.disconnect = cfg.Task.Observe().OnChange(f.onTaskChange)
	f.disconnectHistory = cfg.Framer.OnHistoryChange(progress.onHistoryChange)
	return f, nil
}

// Run follows the deletes and renames of stream tasks, and runs the uploads of each
// rack that a scan task claims, also of a claim made before Run starts. Run returns
// nil when ctx ends or Close is called, after each upload ends. The uploads of a claim
// made after that do not run, and stay pending. A second Run, or a Run after Close,
// returns an error.
func (f *Factory) Run(ctx context.Context) error {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	if err := f.begin(stop); err != nil {
		return err
	}
	defer f.end()
	var wg sync.WaitGroup
	wg.Go(func() { f.followTasks(ctx) })
	wg.Go(func() { f.progress.follow(ctx) })
	for {
		for _, u := range f.takeAdded() {
			wg.Go(func() { u.run(ctx) })
		}
		select {
		case <-ctx.Done():
			f.mu.Lock()
			f.endAddedLocked()
			f.mu.Unlock()
			wg.Wait()
			return nil
		case <-f.opened:
		}
	}
}

// begin marks the Factory running, and stores stop for Close to call. When it returns
// no error, the caller must call end.
func (f *Factory) begin(stop context.CancelCauseFunc) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return errors.New("run called after close")
	}
	if err := f.guard.Begin(); err != nil {
		return err
	}
	f.stop = stop
	f.running.Add(1)
	return nil
}

func (f *Factory) end() {
	f.guard.End()
	f.running.Done()
}

// addLocked gives u to Run to start. f.mu must be held.
func (f *Factory) addLocked(u *uploader) {
	if f.ended {
		u.abandon()
		return
	}
	f.added = append(f.added, u)
	select {
	case f.opened <- struct{}{}:
	default:
	}
}

// takeAdded returns the uploaders that Run has not started.
func (f *Factory) takeAdded() []*uploader {
	f.mu.Lock()
	defer f.mu.Unlock()
	added := f.added
	f.added = nil
	return added
}

// endAddedLocked makes each uploader that Run has not started, and each later one,
// never start. f.mu must be held.
func (f *Factory) endAddedLocked() {
	f.ended = true
	for _, u := range f.added {
		u.abandon()
	}
	f.added = nil
}

// Close ends a running Run and waits for it, stops following the deletes and renames of
// stream tasks, and saves the late data that no save holds yet. Close is safe to call
// concurrently with Run.
func (f *Factory) Close() error {
	f.mu.Lock()
	f.closed = true
	f.endAddedLocked()
	if f.stop != nil {
		f.stop(errors.New("sift factory closed"))
	}
	f.mu.Unlock()
	f.running.Wait()
	first, err := f.guard.Close()
	if first {
		f.disconnect()
		f.disconnectHistory()
		// The ctx of Run has ended, and the late data must still be saved.
		f.progress.save(context.Background())
	}
	return err
}

// onTaskChange runs in the commit of a task change, so it wakes followTasks, forgets
// the progress of each deleted task, and never waits.
func (f *Factory) onTaskChange(
	_ context.Context,
	r gorp.TxReader[task.Key, *task.Task],
) {
	wake := false
	for ch := range r {
		if ch.Kind == gorp.ChangeDelete {
			f.progress.drop(ch.Key)
			wake = true
		} else if ch.Value.Type == StreamTaskType {
			wake = true
		}
	}
	if !wake {
		return
	}
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

// followTasks repairs the progress statuses at once and after each wake until ctx is
// cancelled.
func (f *Factory) followTasks(ctx context.Context) {
	for {
		f.repairProgress(ctx)
		select {
		case <-ctx.Done():
			return
		case <-f.wake:
		}
	}
}

// repairProgress deletes each progress status that no stream task has, and gives each
// other one the name of its task. It logs each status it fails to repair, which the
// next repair tries again.
func (f *Factory) repairProgress(ctx context.Context) {
	var (
		statuses []status.Status[any]
		tasks    []task.Task
	)
	if err := f.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		if err := f.cfg.Status.NewRetrieve[any]().
			WherePrefix(streamKeyPrefix).
			Entries(&statuses).
			Exec(ctx, snap); err != nil {
			return err
		}
		return f.cfg.Task.NewRetrieve().
			Where(task.MatchTypes(StreamTaskType)).
			Entries(&tasks).
			Exec(ctx, snap)
	}); err != nil {
		f.cfg.L.Error("failed to read stream progress", zap.Error(err))
		return
	}
	names := make(map[status.Key]string, len(tasks))
	for _, t := range tasks {
		names[ProgressKey(t.Key)] = t.Name
	}
	for _, s := range statuses {
		name, ok := names[s.Key]
		if ok && name == s.Name {
			continue
		}
		err := f.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
			w := f.cfg.Status.NewWriter(tx)
			if !ok {
				return w.Delete(ctx, s.Key)
			}
			return w.Rename(ctx, s.Key, name)
		})
		// A user can delete the progress status of a task that still exists.
		if errors.Skip(err, query.ErrNotFound) != nil {
			f.cfg.L.Error(
				"failed to repair stream progress",
				zap.String("key", s.Key),
				zap.Error(err),
			)
		}
	}
}

// Name implements driver.Factory.
func (f *Factory) Name() string { return environment.Integration }

// InitialTasks implements driver.Factory.
func (f *Factory) InitialTasks() []task.Task {
	return []task.Task{{
		Name:   scanTaskName,
		Type:   ScanTaskType,
		Config: msgpack.EncodedJSON{},
	}}
}

// ConfigureTask implements driver.Factory.
func (f *Factory) ConfigureTask(
	ctx context.Context,
	t task.Task,
	cmdKey string,
) (driver.Task, error) {
	switch t.Type {
	case ScanTaskType:
		return f.configureScanTask(ctx, t, cmdKey)
	case StreamTaskType:
		return f.configureStreamTask(ctx, t, cmdKey)
	default:
		return nil, driver.ErrTaskNotHandled
	}
}

func (f *Factory) reporter() driver.ConfigReporter {
	return driver.ConfigReporter{
		DB:              f.cfg.DB,
		Status:          f.cfg.Status,
		Instrumentation: f.cfg.Instrumentation,
	}
}

func (f *Factory) configureStreamTask(
	ctx context.Context,
	t task.Task,
	cmdKey string,
) (driver.Task, error) {
	var cfg StreamConfig
	if err := t.Config.Unmarshal(&cfg); err != nil {
		f.reporter().Report(ctx, t, cmdKey, err)
		return nil, err
	}
	if err := validateStreamConfig(cfg); err != nil {
		f.reporter().Report(ctx, t, cmdKey, err)
		return nil, err
	}
	p, err := f.progress.track(ctx, t.Key, cfg.Channels)
	if err != nil {
		f.reporter().Report(ctx, t, cmdKey, err)
		return nil, err
	}
	st, err := newStreamTask(f.cfg, t, cfg, p)
	if err != nil {
		return nil, err
	}
	if cfg.AutoStart && cmdKey == driver.NoCommand {
		if err := st.Start(ctx, cmdKey); err != nil {
			return nil, err
		}
	}
	return st, nil
}

func (f *Factory) configureScanTask(
	ctx context.Context,
	t task.Task,
	cmdKey string,
) (driver.Task, error) {
	st, autoStart, err := f.configureScan(t)
	if err == nil {
		err = f.claim(ctx, t)
	}
	if err != nil {
		f.reporter().Report(ctx, t, cmdKey, err)
		return nil, err
	}
	if autoStart && cmdKey == driver.NoCommand {
		if err = st.Start(ctx, cmdKey); err != nil {
			f.release(t)
			return nil, err
		}
	}
	return &scanTask{
		ScanTask:  st,
		releasing: func() { f.releasing(t) },
		release:   func() { f.release(t) },
		scanned:   make(chan struct{}),
	}, nil
}

// rackUploads is the uploader of a rack and the scan task that runs it. Each instance
// of the task holds a reference, so an instance built while another still runs shares
// its uploader.
type rackUploads struct {
	task     task.Key
	uploader *uploader
	refs     int
}

// claim makes t the scan task that runs the uploads of its rack, and opens the uploader
// of the rack when no instance of t holds it. It waits for a scan task that stops to
// release the rack, and fails when another scan task runs the uploads, since two would
// send each upload twice.
func (f *Factory) claim(ctx context.Context, t task.Task) error {
	for {
		f.mu.Lock()
		u, held := f.uploads[*t.Rack]
		released := f.stopping[*t.Rack]
		switch {
		case !held:
			u := openUploader(f.cfg, *t.Rack)
			f.uploads[*t.Rack] = &rackUploads{task: t.Key, uploader: u, refs: 1}
			f.addLocked(u)
			f.mu.Unlock()
			return nil
		case u.task == t.Key && u.refs > 0:
			u.refs++
			f.mu.Unlock()
			return nil
		}
		f.mu.Unlock()
		if released == nil {
			return validate.Errorf("the rack already has a Sift scan task")
		}
		select {
		case <-released:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// releasing makes claim wait for the last instance of t to release its rack instead of
// failing.
func (f *Factory) releasing(t task.Task) {
	f.mu.Lock()
	defer f.mu.Unlock()
	u, ok := f.uploads[*t.Rack]
	if ok && u.task == t.Key && u.refs == 1 && f.stopping[*t.Rack] == nil {
		f.stopping[*t.Rack] = make(chan struct{})
	}
}

// release drops the reference of an instance of t to the uploads of its rack. The last
// one closes the uploader before it releases the rack, so a waiting claim opens its
// uploader only after the old one saves its progress.
func (f *Factory) release(t task.Task) {
	f.mu.Lock()
	u, ok := f.uploads[*t.Rack]
	if !ok || u.task != t.Key {
		f.mu.Unlock()
		return
	}
	u.refs--
	if u.refs > 0 {
		f.unblock(*t.Rack)
		f.mu.Unlock()
		return
	}
	if f.stopping[*t.Rack] == nil {
		f.stopping[*t.Rack] = make(chan struct{})
	}
	f.mu.Unlock()
	// Close waits for Sift to confirm each upload in flight.
	u.uploader.Close()
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.uploads, *t.Rack)
	f.unblock(*t.Rack)
}

// unblock wakes each claim that waits for the rack rk. f.mu must be held.
func (f *Factory) unblock(rk rack.Key) {
	if released, ok := f.stopping[rk]; ok {
		close(released)
		delete(f.stopping, rk)
	}
}

// scanTask is the sift_scan task. Besides checking devices, it runs the uploads of
// its rack whether or not scanning is on.
type scanTask struct {
	*driver.ScanTask
	releasing func()
	release   func()
	// stops tracks the work of Stop. Run waits for it.
	stops sync.WaitGroup
	// scanned closes when the Run of ScanTask returns.
	scanned chan struct{}
}

// Run implements driver.Task.
func (t *scanTask) Run(ctx context.Context) error {
	err := t.ScanTask.Run(ctx)
	close(t.scanned)
	t.stops.Wait()
	return err
}

// Stop implements driver.Task.
func (t *scanTask) Stop(ctx context.Context) error {
	t.releasing()
	return driver.StopIn(ctx, &t.stops, func() error {
		err := t.ScanTask.Stop(ctx)
		// The scan can still run when ctx ended first, and it then ends with its Run.
		if ctx.Err() != nil {
			<-t.scanned
		}
		t.release()
		return err
	})
}

// configureScan returns the scan task of t, and whether the factory starts it.
func (f *Factory) configureScan(t task.Task) (*driver.ScanTask, bool, error) {
	var cfg ScanConfig
	if err := t.Config.Unmarshal(&cfg); err != nil {
		return nil, false, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, false, err
	}
	st, err := driver.NewScanTask(driver.ScanTaskConfig[
		environment.Key,
		environment.Environment,
		*environment.Environment,
		environment.StatusDetails,
	]{
		Instrumentation:    f.cfg.Child("scan"),
		Scanner:            scanner{cfg: f.cfg, rack: *t.Rack},
		DB:                 f.cfg.DB,
		Status:             f.cfg.Status,
		Channel:            f.cfg.Channel,
		Resources:          environmentResources(f.cfg.Environments, *t.Rack),
		ReachableMessage:   "Connected to Sift",
		UnreachableMessage: "Failed to connect to Sift",
		Task:               t,
		Interval:           cfg.Rate.Period().Duration(),
		CheckTimeout:       f.cfg.Timeout.Duration(),
	})
	if err != nil {
		return nil, false, err
	}
	return st, !cfg.Disabled, nil
}
