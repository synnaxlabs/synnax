// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package driver runs tasks inside the Core, on the rack of the Core. Integrations such
// as Sift, PagerDuty, and files give it factories that build their tasks.
package driver

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"runtime/pprof"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/confluence/plumber"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/fault"
	"github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/lifetime"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/stringer"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"
)

// Driver is the Go task executor that handles task lifecycle and command processing.
type Driver struct {
	cfg    Config
	closer io.MultiCloser
	rack   rack.Rack
	// deleted wakes Run to stop the instances of deleted tasks.
	deleted chan struct{}
	// ready closes once Run takes commands.
	ready chan struct{}
	// starts hands each built task to RunTasks.
	starts chan taskStart
	// tasksEnded closes once RunTasks takes no more tasks.
	tasksEnded chan struct{}
	// guard orders Run against Close, and tasksGuard orders RunTasks against Close.
	guard, tasksGuard lifetime.Guard
	mu                struct {
		instances map[task.Key]instance
		// runs holds each task until it stopped and its Run returned. It outlives the
		// instance of a replaced or deleted task.
		runs set.Set[*taskRun]
		// failures holds the error of each task that this Driver failed to deploy.
		failures map[task.Key]error
		// stopping holds a channel for each task whose deleted instance is stopping.
		// The channel closes when the stop returns. A deploy of the task waits for it.
		stopping map[task.Key]chan struct{}
		// booting holds a channel for each stored task that Run configures at boot. The
		// channel closes when that configure returns. A command for the task waits for
		// it.
		booting map[task.Key]chan struct{}
		sync.RWMutex
	}
}

// instance is a live task and the config hash it was built from. Start commands
// compare the hash against the stored task to decide whether to rebuild.
type instance struct {
	task Task
	hash string
	// deleted is true once a commit deletes the task. A deleted instance takes no
	// commands, a start deploys a new one, and stopDeleted stops it.
	deleted bool
	run     *taskRun
}

// taskRun is a task that RunTasks runs. RunTasks also runs its stop, so the end of a
// deploy or of Driver.Run never cuts a stop short.
type taskRun struct {
	key task.Key
	// requestStop asks RunTasks to stop the task. Calls after the first do nothing.
	requestStop func()
	// cancel ends the ctx of the Run and of the Stop of the task.
	cancel context.CancelCauseFunc
	// done closes when the task stopped and its Run returned.
	done chan struct{}
}

// wait reports whether r is done before ctx ends.
func (r *taskRun) wait(ctx context.Context) bool {
	select {
	case <-r.done:
		return true
	default:
	}
	select {
	case <-r.done:
		return true
	case <-ctx.Done():
		return false
	}
}

// stop asks RunTasks to stop the task and reports whether it is done before ctx ends.
// When ctx ends first, the stop goes on, and StopTasks waits for it.
func (r *taskRun) stop(ctx context.Context) bool {
	r.requestStop()
	return r.wait(ctx)
}

// taskStart asks RunTasks to start the Run of task.
type taskStart struct {
	task Task
	key  task.Key
	// run receives the started Run. It has a buffer of one.
	run chan<- *taskRun
}

var (
	// errTaskStopped is the cause of a task Run that the Driver stops.
	errTaskStopped = errors.New("task stopped")
	// errTasksEnded is the error of a deploy after RunTasks ended.
	errTasksEnded = errors.New("the Driver runs no more tasks")
	// errStopTimeout is the cause of the stop of a task that takes longer than
	// StopTimeout.
	errStopTimeout = errors.New("the stop limit of the tasks ended")
)

// commandSink is a confluence sink that processes incoming command frames.
type commandSink struct {
	confluence.UnarySink[framer.StreamerResponse]
	driver *Driver
	// open is closed on the streamer's open acknowledgment.
	open chan<- struct{}
}

// Open registers the rack of the Driver. It returns the error of ctx when ctx ends
// before Open returns. The Driver configures the stored tasks of the rack and takes
// commands only while Run runs.
func Open(ctx context.Context, cfgs ...Config) (d *Driver, err error) {
	cfg, err := config.New(DefaultConfig, cfgs...)
	if err != nil {
		return nil, err
	}
	d = &Driver{
		cfg:        cfg,
		deleted:    make(chan struct{}, 1),
		ready:      make(chan struct{}),
		starts:     make(chan taskStart),
		tasksEnded: make(chan struct{}),
	}
	d.mu.instances = make(map[task.Key]instance)
	d.mu.runs = set.New[*taskRun]()
	d.mu.failures = make(map[task.Key]error)
	d.mu.stopping = make(map[task.Key]chan struct{})
	d.mu.booting = make(map[task.Key]chan struct{})
	cleanup, ok := service.NewOpener(ctx, &d.closer)
	defer func() { err = cleanup(err) }()

	if err = d.registerRack(ctx); !ok(err, nil) {
		return nil, err
	}

	if err = d.createInitialTasks(ctx); !ok(err, nil) {
		return nil, err
	}
	ok(nil, d.watchDeleted())
	if err = ctx.Err(); !ok(err, nil) {
		return nil, err
	}
	return d, nil
}

// RunTasks runs the Run of each task that Run deploys until ctx ends, and returns nil
// once each of them returns. ctx must outlive the ctx of Run and the call of StopTasks,
// so that each task stops before its Run ends. A second RunTasks, or a RunTasks after
// Close, returns an error.
func (d *Driver) RunTasks(ctx context.Context) error {
	if err := d.tasksGuard.Begin(); err != nil {
		return err
	}
	defer d.tasksGuard.End()
	var runs sync.WaitGroup
	defer runs.Wait()
	defer close(d.tasksEnded)
	for {
		select {
		case <-ctx.Done():
			return nil
		case s := <-d.starts:
			taskCtx, cancel := context.WithCancelCause(ctx)
			stopping := make(chan struct{})
			run := &taskRun{
				key:         s.key,
				requestStop: sync.OnceFunc(func() { close(stopping) }),
				cancel:      cancel,
				done:        make(chan struct{}),
			}
			d.mu.Lock()
			d.mu.runs.Add(run)
			d.mu.Unlock()
			runs.Go(func() {
				d.runTask(taskCtx, s.task, run, stopping)
				d.mu.Lock()
				d.mu.runs.Remove(run)
				d.mu.Unlock()
				close(run.done)
			})
			s.run <- run
		}
	}
}

// runTask runs t until stopping closes or ctx ends, stops it, and waits for its Run to
// return. It logs the error of each.
func (d *Driver) runTask(
	ctx context.Context,
	t Task,
	run *taskRun,
	stopping <-chan struct{},
) {
	var wg sync.WaitGroup
	defer wg.Wait()
	defer run.cancel(errTaskStopped)
	wg.Go(func() {
		if err := t.Run(ctx); err != nil {
			d.cfg.L.Error(
				"task run failed", zap.Stringer("task", run.key), zap.Error(err),
			)
		}
	})
	select {
	case <-stopping:
	case <-ctx.Done():
	}
	if err := t.Stop(ctx); err != nil {
		d.cfg.L.Error(
			"failed to stop task", zap.Stringer("task", run.key), zap.Error(err),
		)
	}
}

// Run configures the stored tasks of the rack, takes task commands, and stops the
// instances of deleted tasks until ctx ends. RunTasks must run, since it runs the tasks
// that Run deploys. The live tasks run on when Run returns, until StopTasks. Once Run
// takes commands, it reports the Driver as running on each HeartbeatInterval. It
// returns the error of a failed command stream, else nil. A second Run, or a Run after
// Close, returns an error.
func (d *Driver) Run(ctx context.Context) (err error) {
	if err := d.guard.Begin(); err != nil {
		return err
	}
	defer d.guard.End()
	pprof.Do(ctx, pprof.Labels("routine", "driver"), func(ctx context.Context) {
		err = d.run(ctx)
	})
	return err
}

// Ready returns a channel that closes once Run takes commands. The framer drops a
// command sent before then.
func (d *Driver) Ready() <-chan struct{} { return d.ready }

func (d *Driver) run(ctx context.Context) error {
	g, gCtx := errgroup.WithContext(ctx)
	// The stored tasks configure while the Driver beats, so a slow factory does not
	// make the rack look down. A start that writes a status must come after the
	// replace.
	tasks := d.existingTasks(gCtx)
	g.Go(func() error {
		d.configureExistingTasks(gCtx, tasks)
		return nil
	})
	g.Go(func() error { return d.streamCommands(gCtx) })
	g.Go(func() error {
		d.beat(gCtx)
		return nil
	})
	g.Go(func() error {
		// A reader of a commit must not wait for a task to stop, so markDeleted only
		// marks the instances of deleted tasks, and this loop stops them.
		for {
			select {
			case <-gCtx.Done():
				return nil
			case <-d.deleted:
			}
			d.stopDeleted(gCtx)
		}
	})
	if err := g.Wait(); err != nil && ctx.Err() == nil {
		return err
	}
	return nil
}

// registerRack writes the Driver's integrations and version to its rack and reads the
// rack back.
func (d *Driver) registerRack(ctx context.Context) error {
	integrations := make([]string, len(d.cfg.Factories))
	for i, f := range d.cfg.Factories {
		integrations[i] = f.Name()
	}
	return d.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		if err := d.cfg.Rack.NewWriter(tx).Apply(
			ctx,
			d.cfg.RackKey,
			rack.NewSetAction(rack.SetPayload{
				Path:  []string{"integrations"},
				Value: integrations,
			}),
			rack.NewSetAction(rack.SetPayload{
				Path:  []string{"version"},
				Value: version.Get(),
			}),
		); err != nil {
			return err
		}
		return d.cfg.Rack.NewRetrieve().
			Where(rack.MatchKeys(d.cfg.RackKey)).
			Entry(&d.rack).
			Exec(ctx, tx)
	})
}

// watchDeleted marks the instances of deleted tasks and wakes Run to stop them. Closing
// the returned closer stops watching task changes.
func (d *Driver) watchDeleted() io.NoFailCloserFunc {
	return io.NoFailCloserFunc(d.cfg.Task.Observe().OnChange(func(
		_ context.Context,
		r gorp.TxReader[task.Key, *task.Task],
	) {
		if d.markDeleted(r) {
			select {
			case d.deleted <- struct{}{}:
			default:
			}
		}
	}))
}

func (d *Driver) createInitialTasks(ctx context.Context) error {
	return d.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		w := d.cfg.Task.NewWriter(tx)
		for _, f := range d.cfg.Factories {
			for _, t := range f.InitialTasks() {
				exists, err := d.cfg.Task.NewRetrieve().
					Where(task.And(task.MatchRacks(d.rack.Key), task.MatchTypes(t.Type))).
					Exists(ctx, tx)
				if err != nil {
					return err
				}
				if exists {
					continue
				}
				t.Rack = new(d.rack.Key)
				t.Internal = true
				if err = w.Create(ctx, &t); err != nil {
					return errors.Wrapf(err, "failed to create initial %s task", t.Type)
				}
			}
		}
		return nil
	})
}

// beat reports the Driver as running once it is ready, and then on each
// HeartbeatInterval, until ctx ends.
func (d *Driver) beat(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-d.ready:
	}
	ticker := time.NewTicker(d.cfg.HeartbeatInterval)
	defer ticker.Stop()
	for {
		// An error from a stop in the middle of a beat is not a failure.
		if err := d.reportRunning(ctx); err != nil && ctx.Err() == nil {
			d.cfg.L.Error("failed to update rack status", zap.Error(err))
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (d *Driver) reportRunning(ctx context.Context) error {
	return d.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		// Reading the rack each beat means a rename that races a beat is overwritten
		// for at most that one beat.
		var r rack.Rack
		if err := d.cfg.Rack.NewRetrieve().
			Where(rack.MatchKeys(d.rack.Key)).
			Entry(&r).
			Exec(ctx, tx); err != nil {
			return err
		}
		return d.cfg.Status.NewWriter(tx).Set(ctx, &rack.Status{
			Owner:   new(d.rack.Key.ResourceID()),
			Name:    r.Name,
			Time:    telem.Now(),
			Variant: status.VariantSuccess,
			Message: "Driver is running",
			Details: rack.StatusDetails{Running: true},
		})
	})
}

// streamCommands runs each command on the command channel of the tasks until ctx ends.
// It closes ready once the stream takes commands.
func (d *Driver) streamCommands(ctx context.Context) error {
	sCtx, cancel := signal.WithCancel(
		ctx,
		signal.WithInstrumentation(d.cfg.Instrumentation),
	)
	defer cancel()
	streamer, err := d.cfg.Framer.NewStreamer(sCtx, framer.StreamerConfig{
		Keys:        channel.Keys{d.cfg.Task.CommandChannelKey()},
		SendOpenAck: true,
	})
	if err != nil {
		return err
	}
	p := plumber.New()
	p.SetSegment[framer.StreamerRequest, framer.StreamerResponse]("streamer", streamer)
	sink := &commandSink{driver: d, open: d.ready}
	sink.Sink = sink.process
	p.SetSink[framer.StreamerResponse]("driver", sink)
	p.MustConnect[framer.StreamerResponse]("streamer", "driver", 10)
	requests := confluence.NewStream[framer.StreamerRequest]()
	streamer.InFrom(requests)
	p.Flow(
		sCtx,
		confluence.CloseOutputInletsOnExit(),
		confluence.RecoverWithErrOnPanic(),
	)
	select {
	case <-ctx.Done():
	case <-sCtx.Stopped():
	}
	requests.Close()
	if err = sCtx.Wait(); err == nil {
		err = errors.New("command stream closed unexpectedly")
	}
	return err
}

func (s *commandSink) process(ctx context.Context, res framer.StreamerResponse) error {
	if s.open != nil {
		close(s.open)
		s.open = nil
		return nil
	}
	s.driver.processCommand(ctx, res.Frame)
	return nil
}

func (d *Driver) processCommand(ctx context.Context, frame framer.Frame) {
	for series := range frame.Series() {
		for s := range series.Samples() {
			var cmd task.Command
			if err := json.Unmarshal(s, &cmd); err != nil {
				d.cfg.L.Error("failed to unmarshal command", zap.Error(err))
				continue
			}
			d.mu.RLock()
			booting := d.mu.booting[cmd.Task]
			d.mu.RUnlock()
			if booting != nil {
				select {
				case <-booting:
				case <-ctx.Done():
					return
				}
			}
			if cmd.Type == startCommandType {
				d.handleStart(ctx, cmd)
				continue
			}
			// Non-start commands go to whichever driver holds the live
			// instance, even when the stored row has moved to another rack.
			d.mu.RLock()
			inst, ok := d.mu.instances[cmd.Task]
			deployErr := d.mu.failures[cmd.Task]
			d.mu.RUnlock()
			if ok && !inst.deleted {
				d.exec(ctx, inst.task, cmd)
				continue
			}
			if cmd.Key != NoCommand {
				d.refuseCommand(ctx, cmd, deployErr)
			}
		}
	}
}

const (
	// startCommandType deploys the stored task row before running it.
	startCommandType = "start"
	stopCommandType  = "stop"
)

// handleStart deploys the latest stored config before running the task: when no live
// instance exists or the stored config differs from the one the instance was built
// from, the task is rebuilt first, then the start command executes. A pinned start
// whose hash differs from the stored config's is refused.
func (d *Driver) handleStart(ctx context.Context, cmd task.Command) {
	var tsk task.Task
	if err := d.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return d.cfg.Task.NewRetrieve().
			Where(task.MatchKeys(cmd.Task)).
			Entry(&tsk).
			Exec(ctx, snap)
	}); err != nil {
		// A not-found task was deleted: a status written now would recreate the
		// one the delete removed. Other errors answer the start so the sender
		// does not wait forever.
		if !errors.Is(err, query.ErrNotFound) {
			d.cfg.L.Error("failed to retrieve task for start",
				zap.Stringer("task", cmd.Task),
				zap.Error(err),
			)
			d.ackFailure(
				ctx, task.Task{Key: cmd.Task}, cmd, "Failed to start task",
				stringer.Sentences(err.Error()),
			)
		}
		return
	}
	if tsk.Rack == nil || *tsk.Rack != d.rack.Key {
		// The task moved racks: the start deploys it on the new rack, and doubles
		// as the teardown signal for the instance this Driver still holds. The
		// teardown is silent: the new rack's Driver owns status reporting.
		if d.release(ctx, cmd.Task) {
			d.cfg.L.Info("stopped task moved to another rack",
				zap.Stringer("task", cmd.Task),
			)
		}
		return
	}
	if cmd.Pinned && cmd.ConfigHash != tsk.ConfigHash {
		d.refusePinnedStart(ctx, tsk, cmd)
		return
	}
	d.mu.RLock()
	inst, ok := d.mu.instances[cmd.Task]
	d.mu.RUnlock()
	if !ok || inst.deleted || inst.hash != tsk.ConfigHash {
		if err := d.configure(ctx, tsk, cmd.Key); err != nil {
			// A stop cancels the configure. The Driver is not running, so it answers
			// nothing.
			if ctx.Err() != nil {
				return
			}
			d.reportConfigureFailure(ctx, tsk, cmd, err)
			return
		}
		d.mu.RLock()
		inst, ok = d.mu.instances[cmd.Task]
		d.mu.RUnlock()
		if !ok {
			return
		}
	}
	d.exec(ctx, inst.task, cmd)
}

// reportConfigureFailure logs err, the failure to configure tsk for cmd, and answers
// cmd when no factory did.
func (d *Driver) reportConfigureFailure(
	ctx context.Context,
	tsk task.Task,
	cmd task.Command,
	err error,
) {
	d.cfg.L.Error("failed to configure task",
		zap.Stringer("task", tsk),
		zap.Error(err),
	)
	// Factories answer their own failures. Neither of these reaches one: an unhandled
	// type never gets to a factory, and a factory that ran out of time has no live
	// context to write with.
	switch {
	case errors.Is(err, ErrTaskNotHandled):
		d.ackFailure(ctx, tsk, cmd, "Failed to configure task", fmt.Sprintf(
			"No integration on this Core runs '%s' tasks. Move the task to a "+
				"Driver that has the integration. %s",
			tsk.Type, stringer.Sentence(err.Error()),
		))
	case errors.Is(err, context.DeadlineExceeded):
		ConfigReporter{
			DB:              d.cfg.DB,
			Status:          d.cfg.Status,
			Instrumentation: d.cfg.Instrumentation,
		}.Report(ctx, tsk, cmd.Key, err)
	}
}

// startRun hands t, the task of key, to RunTasks, and returns its started Run. When ctx
// or RunTasks ends first, it discards t and returns the cause.
func (d *Driver) startRun(
	ctx context.Context,
	key task.Key,
	t Task,
) (*taskRun, error) {
	run := make(chan *taskRun, 1)
	select {
	case d.starts <- taskStart{task: t, key: key, run: run}:
		return <-run, nil
	case <-d.tasksEnded:
		return nil, errors.Combine(errTasksEnded, discard(ctx, t))
	case <-ctx.Done():
		return nil, errors.Combine(ctx.Err(), discard(ctx, t))
	}
}

// discard stops t, whose Run never started, then runs it. Both get an ended ctx, so
// that t releases what it holds, and Run waits for the work that Stop leaves.
func discard(ctx context.Context, t Task) error {
	endedCtx, cancel := context.WithCancelCause(ctx)
	cancel(errTaskStopped)
	return errors.Combine(
		errors.Skip(t.Stop(endedCtx), context.Cause(endedCtx)),
		t.Run(endedCtx),
	)
}

// ackFailure acknowledges a start command whose deploy failed without a factory
// reporting it, with an error status of message and description.
func (d *Driver) ackFailure(
	ctx context.Context,
	t task.Task,
	cmd task.Command,
	message, description string,
) {
	// No instance runs, so the status carries no config hash.
	t.ConfigHash = ""
	if sErr := NewStatusHandler(d.cfg.DB, d.cfg.Status, t).Send(
		ctx,
		cmd.Key,
		status.VariantError,
		false,
		message,
		description,
	); sErr != nil {
		d.cfg.L.Error("failed to write start failure status", zap.Error(sErr))
	}
}

// refusePinnedStart answers a pinned start whose config changed after the sender saw
// it. The live instance runs on as it was.
func (d *Driver) refusePinnedStart(ctx context.Context, t task.Task, cmd task.Command) {
	if err := d.answer(ctx, t, cmd.Key, func(stat *task.Status) bool {
		stat.Variant = status.VariantWarning
		stat.Message = "Config changed"
		stat.Description = "The task config changed after you saw it. Review the " +
			"task, then start it again."
		return true
	}); err != nil {
		d.cfg.L.Error("failed to write refused start status", zap.Error(err))
	}
}

// refuseCommand answers cmd for a task with no live instance here. deployErr is the
// error of a failed deploy here, or nil. It leaves cmd to other drivers when the task
// is on another rack, or when the task moved here while another driver still runs it.
func (d *Driver) refuseCommand(
	ctx context.Context,
	cmd task.Command,
	deployErr error,
) {
	var tsk task.Task
	if err := d.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return d.cfg.Task.NewRetrieve().
			Where(task.MatchKeys(cmd.Task)).
			Entry(&tsk).
			Exec(ctx, snap)
	}); err != nil {
		// A status written for a deleted task would recreate the one the delete
		// removed. A stop cancels the retrieve.
		if !errors.Is(err, query.ErrNotFound) && ctx.Err() == nil {
			d.cfg.L.Error("failed to retrieve task for refused command", zap.Error(err))
		}
		return
	}
	if tsk.Rack == nil || *tsk.Rack != d.rack.Key {
		return
	}
	description := "The task is not running on this Driver. Start the task first."
	if deployErr != nil {
		description = stringer.Sentences(task.ErrorText(deployErr))
	}
	if err := d.answer(ctx, tsk, cmd.Key, func(stat *task.Status) bool {
		// The task moved here while another driver still runs it.
		if deployErr == nil && stat.Details.Running {
			return false
		}
		stat.Variant = status.VariantError
		stat.Message = "Task is not running"
		stat.Description = description
		stat.Details.Running = false
		return true
	}); err != nil {
		d.cfg.L.Error("failed to write refused command status", zap.Error(err))
	}
}

// answer writes a status for t that answers cmdKey. It starts from the stored status,
// so the name, running state, and config hash stay as they were, and edit sets the
// rest. It writes nothing when edit returns false.
func (d *Driver) answer(
	ctx context.Context,
	t task.Task,
	cmdKey string,
	edit func(*task.Status) bool,
) error {
	return d.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		stat := task.Status{Owner: new(t.ResourceID()), Name: t.Name}
		if err := d.cfg.Status.NewRetrieve[task.StatusDetails]().
			Where(status.MatchOwners[task.StatusDetails](*stat.Owner)).
			Entry(&stat).
			Exec(ctx, tx); err != nil && !errors.Is(err, query.ErrNotFound) {
			return err
		}
		if !edit(&stat) {
			return nil
		}
		stat.Details.Rack = t.Rack
		stat.Details.Cmd = cmdKey
		stat.Details.Data = nil
		stat.Time = telem.Now()
		return d.cfg.Status.NewWriter(tx).Set(ctx, &stat)
	})
}

// exec runs cmd on t. A task answers the commands it runs, so an error from t means no
// one answered cmd, and exec answers it.
func (d *Driver) exec(ctx context.Context, t Task, cmd task.Command) {
	err := d.runLimited(ctx, func(ctx context.Context) error {
		return t.Exec(ctx, cmd)
	})
	// A stop cancels the command. The Driver is not running, so it answers nothing.
	if err == nil || ctx.Err() != nil {
		return
	}
	description := stringer.Sentences(task.ErrorText(err))
	switch {
	case errors.Is(err, ErrUnsupportedCommand):
		d.cfg.L.Warn(
			"unsupported command",
			zap.Stringer("command", cmd),
			zap.Stringer("task", cmd.Task),
		)
		description = unsupportedDescription(cmd.Type)
	case errors.Is(err, context.DeadlineExceeded):
		d.cfg.L.Error("command timed out", zap.Stringer("command", cmd))
		description = fmt.Sprintf(
			"The task did not finish the command within %s.",
			d.cfg.TaskTimeout,
		)
	default:
		d.cfg.L.Error("failed to execute command",
			zap.Stringer("command", cmd),
			zap.Error(err),
		)
	}
	var tsk task.Task
	if err = d.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return d.cfg.Task.NewRetrieve().
			Where(task.MatchKeys(cmd.Task)).
			Entry(&tsk).
			Exec(ctx, snap)
	}); err != nil {
		// A status written for a deleted task would recreate the one the delete
		// removed.
		if !errors.Is(err, query.ErrNotFound) {
			d.cfg.L.Error("failed to retrieve task for command failure", zap.Error(err))
		}
		return
	}
	if err = d.answer(ctx, tsk, cmd.Key, func(stat *task.Status) bool {
		stat.Variant = status.VariantError
		stat.Message = failureMessage(cmd.Type)
		stat.Description = description
		return true
	}); err != nil {
		d.cfg.L.Error("failed to write command failure status", zap.Error(err))
	}
}

// runLimited runs f under TaskTimeout, and returns its error, or an error for its
// panic.
func (d *Driver) runLimited(
	ctx context.Context,
	f func(context.Context) error,
) (err error) {
	ctx, cancel := context.WithTimeout(ctx, d.cfg.TaskTimeout)
	defer cancel()
	defer func() {
		p := recover()
		if p == nil {
			return
		}
		d.cfg.L.Error("task panicked", zap.Any("panic", p), zap.Stack("stack"))
		fault.Guard{}.Check(p)
		if pErr, ok := p.(error); ok {
			err = errors.Wrap(pErr, "task panicked")
		} else {
			err = errors.Newf("%v", p)
		}
	}()
	return f(ctx)
}

// failureMessage returns the message of an error status that answers a command of
// cmdType.
func failureMessage(cmdType string) string {
	switch cmdType {
	case startCommandType:
		return "Failed to start task"
	case stopCommandType:
		return "Failed to stop task"
	default:
		return "Failed to execute command"
	}
}

// unsupportedDescription returns the description of an error status that answers a
// command of cmdType, which the task does not support.
func unsupportedDescription(cmdType string) string {
	return fmt.Sprintf("The task does not accept the '%s' command.", cmdType)
}

// existingTasks returns the stored tasks of the rack, marks them booting, and replaces
// the statuses that show them running since before the Core restarted.
func (d *Driver) existingTasks(ctx context.Context) []task.Task {
	var tasks []task.Task
	if err := d.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return d.cfg.Task.NewRetrieve().
			Where(task.MatchRacks(d.rack.Key)).
			Entries(&tasks).
			Exec(ctx, snap)
	}); err != nil {
		d.cfg.L.Error("failed to retrieve existing tasks", zap.Error(err))
		return nil
	}
	if err := d.replaceInterrupted(ctx, tasks); err != nil {
		d.cfg.L.Error("failed to replace interrupted task statuses", zap.Error(err))
	}
	d.mu.Lock()
	for _, t := range tasks {
		d.mu.booting[t.Key] = make(chan struct{})
	}
	d.mu.Unlock()
	return tasks
}

func (d *Driver) configureExistingTasks(ctx context.Context, tasks []task.Task) {
	d.cfg.L.Info("configuring existing tasks", zap.Int("count", len(tasks)))
	var wg sync.WaitGroup
	for _, t := range tasks {
		wg.Go(func() {
			err := d.configure(ctx, t, NoCommand)
			d.mu.Lock()
			close(d.mu.booting[t.Key])
			delete(d.mu.booting, t.Key)
			d.mu.Unlock()
			canceled := ctx.Err() != nil && errors.Is(err, context.Canceled)
			if err != nil && !canceled {
				d.cfg.L.Error("failed to configure task",
					zap.Stringer("task", t),
					zap.Error(err),
				)
			}
		})
	}
	wg.Wait()
	d.cfg.L.Info("configured existing tasks", zap.Int("count", len(tasks)))
}

// replaceInterrupted replaces the stored status of each of tasks that shows the task
// running on this rack, since the Core stopped while the task ran.
func (d *Driver) replaceInterrupted(ctx context.Context, tasks []task.Task) error {
	return d.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		var stats []task.Status
		if err := d.cfg.Status.NewRetrieve[task.StatusDetails]().
			Where(status.MatchOwners[task.StatusDetails](
				task.ResourceIDsFromTasks(tasks)...,
			)).
			Entries(&stats).
			Exec(ctx, tx); err != nil {
			return err
		}
		// A task moved here runs on its old rack until a start arrives.
		stats = lo.Filter(stats, func(s task.Status, _ int) bool {
			return s.Details.Running && s.Details.Rack != nil &&
				*s.Details.Rack == d.rack.Key
		})
		if len(stats) == 0 {
			return nil
		}
		for i := range stats {
			stats[i].Time = telem.Now()
			stats[i].Variant = status.VariantWarning
			stats[i].Message = "Task stopped"
			stats[i].Description = "The Core restarted while the task was running. " +
				"Start the task again."
			stats[i].Details.Running = false
		}
		return d.cfg.Status.NewWriter(tx).SetMany(ctx, &stats)
	})
}

// configure builds t within TaskTimeout and replaces the live instance of t with it.
// The live instance runs until the build succeeds, and runs on when it fails.
func (d *Driver) configure(ctx context.Context, t task.Task, cmdKey string) error {
	d.mu.Lock()
	delete(d.mu.failures, t.Key)
	stopping := d.mu.stopping[t.Key]
	d.mu.Unlock()
	if stopping != nil {
		select {
		case <-stopping:
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	var old *taskRun
	err := d.runLimited(ctx, func(ctx context.Context) (err error) {
		old, err = d.deploy(ctx, t, cmdKey)
		return err
	})
	// TaskTimeout limits only the build. The new instance takes no command while the
	// old one still holds its resources.
	if old != nil {
		old.stop(ctx)
	}
	if err != nil {
		d.mu.Lock()
		d.mu.failures[t.Key] = err
		d.mu.Unlock()
	}
	return err
}

// deploy builds t with the first factory that handles it, hands it to RunTasks, and
// stores the instance. The caller must stop the run that deploy returns, even with an
// error: the run that the instance replaces, or the new run when the task no longer
// exists or the check for it fails.
func (d *Driver) deploy(
	ctx context.Context,
	t task.Task,
	cmdKey string,
) (*taskRun, error) {
	// A factory can start the task, and a canceled Run stops no task.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if d.cfg.Slots != nil {
		if err := d.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
			t.ChannelSlots, err = d.cfg.Slots(ctx, snap, t)
			return err
		}); err != nil {
			return nil, err
		}
	}
	for _, f := range d.cfg.Factories {
		newTask, err := f.ConfigureTask(ctx, t, cmdKey)
		if errors.Is(err, ErrTaskNotHandled) {
			continue
		}
		if err != nil {
			return nil, err
		}
		run, err := d.startRun(ctx, t.Key, newTask)
		if err != nil {
			return nil, err
		}
		// A commit that deleted the task during the deploy marked no instance. The lock
		// orders this check before markDeleted of any later delete.
		d.mu.Lock()
		exists, err := d.cfg.Task.NewRetrieve().
			Where(task.MatchKeys(t.Key)).
			Exists(ctx, d.cfg.DB)
		old := d.mu.instances[t.Key].run
		if exists {
			d.mu.instances[t.Key] = instance{
				task: newTask,
				hash: t.ConfigHash,
				run:  run,
			}
		}
		d.mu.Unlock()
		if err != nil || !exists {
			return run, err
		}
		d.cfg.L.Info("configured task", zap.Stringer("task", t))
		return old, nil
	}
	return nil, errors.Wrapf(ErrTaskNotHandled, "task type '%s'", t.Type)
}

// markDeleted marks the instance of each task that r deletes and forgets a failed
// deploy of it. It reports whether it marked an instance.
func (d *Driver) markDeleted(r gorp.TxReader[task.Key, *task.Task]) bool {
	marked := false
	for ch := range r {
		if ch.Kind != gorp.ChangeDelete {
			continue
		}
		d.mu.Lock()
		if inst, ok := d.mu.instances[ch.Key]; ok {
			inst.deleted = true
			d.mu.instances[ch.Key] = inst
			marked = true
		}
		delete(d.mu.failures, ch.Key)
		d.mu.Unlock()
	}
	return marked
}

// stopDeleted stops and forgets every instance that markDeleted marked. The stop is
// silent: a terminal status written for a deleted task would recreate its status.
func (d *Driver) stopDeleted(ctx context.Context) {
	stops := make(map[task.Key]instance)
	d.mu.Lock()
	for key, inst := range d.mu.instances {
		if inst.deleted {
			stops[key] = inst
			delete(d.mu.instances, key)
			d.mu.stopping[key] = make(chan struct{})
		}
	}
	d.mu.Unlock()
	for key, inst := range stops {
		stopped := inst.run.stop(ctx)
		d.mu.Lock()
		close(d.mu.stopping[key])
		delete(d.mu.stopping, key)
		d.mu.Unlock()
		if stopped {
			d.cfg.L.Info("deleted task", zap.Stringer("task", key))
		}
	}
}

// release stops and forgets the live instance for key, reporting whether one existed.
// It also forgets a failed deploy of key.
func (d *Driver) release(ctx context.Context, key task.Key) bool {
	d.mu.Lock()
	inst, ok := d.mu.instances[key]
	delete(d.mu.instances, key)
	delete(d.mu.failures, key)
	d.mu.Unlock()
	if !ok {
		return false
	}
	inst.run.stop(ctx)
	return true
}

// StopTasks stops the live tasks in parallel, and waits for them and for each stop that
// Run began. The stops write no status: the next boot reports each task that was
// running. When ctx ends first, it cancels the tasks that did not stop and returns an
// error that names them. Call it after Run returns, while RunTasks runs.
func (d *Driver) StopTasks(ctx context.Context) error {
	ctx, cancel := context.WithTimeoutCause(ctx, d.cfg.StopTimeout, errStopTimeout)
	defer cancel()
	d.mu.Lock()
	runs := d.mu.runs.Slice()
	d.mu.instances = make(map[task.Key]instance)
	d.mu.Unlock()
	for _, run := range runs {
		run.requestStop()
	}
	var late []string
	for _, run := range runs {
		if !run.wait(ctx) {
			run.cancel(context.Cause(ctx))
			late = append(late, run.key.String())
		}
	}
	if len(late) == 0 {
		return nil
	}
	slices.Sort(late)
	return errors.Wrapf(
		context.Cause(ctx), "tasks did not stop: %s", strings.Join(late, ", "),
	)
}

// Close stops watching the tasks. Call StopTasks first. While Run or RunTasks runs,
// Close returns an error and releases nothing.
func (d *Driver) Close() error {
	if _, err := d.guard.Close(); err != nil {
		return err
	}
	if first, err := d.tasksGuard.Close(); !first || err != nil {
		return err
	}
	return d.closer.Close()
}
