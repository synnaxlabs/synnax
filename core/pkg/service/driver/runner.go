// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package driver

import (
	"context"
	"sync"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/fault"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"
)

// RunnerConfig is the configuration for a Runner.
type RunnerConfig struct {
	// DB opens the transactions that status writes run in.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Status writes the statuses of the task.
	//
	// [REQUIRED]
	Status *status.Service
	// Channel names the channels in the errors that the statuses of the task show.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
	// Task is the stored task this instance runs.
	//
	// [REQUIRED]
	Task task.Task
	// Open acquires what a run needs and returns the run, which owns it. The run blocks
	// until ctx is cancelled or the run fails, and releases what Open acquired before
	// it returns. The error of Open answers the start command.
	//
	// [REQUIRED]
	Open func(ctx context.Context) (run func(ctx context.Context) error, err error)
	// Exec runs a command other than start and stop, as Exec of CommanderConfig does,
	// whether or not the task runs.
	//
	// [OPTIONAL] - By default, the Runner supports no other command.
	Exec func(ctx context.Context, cmd task.Command) (msgpack.EncodedJSON, error)
	// EndRun asks the current run to finish its work and return. A stop calls it and
	// leaves the ctx of the run live. It must not block, and never runs during Open.
	//
	// [OPTIONAL] - By default, a stop ends the ctx of the run.
	EndRun func()
	// FaultGuard checks each panic that the runner recovers from a run.
	//
	// [OPTIONAL]
	FaultGuard fault.Guard
}

var _ config.Config[RunnerConfig] = RunnerConfig{}

// Override implements config.Config.
func (c RunnerConfig) Override(other RunnerConfig) RunnerConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Status = override.Nil(c.Status, other.Status)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Open = override.Nil(c.Open, other.Open)
	c.Exec = override.Nil(c.Exec, other.Exec)
	c.EndRun = override.Nil(c.EndRun, other.EndRun)
	c.FaultGuard.OS = override.String(c.FaultGuard.OS, other.FaultGuard.OS)
	c.FaultGuard.Exit = override.Nil(c.FaultGuard.Exit, other.FaultGuard.Exit)
	if other.Task.Key != uuid.Nil() {
		c.Task = other.Task
	}
	return c
}

// Validate implements config.Config.
func (c RunnerConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("status", c.Status)
	v.NotNil("channel", c.Channel)
	v.NotNil("open", c.Open)
	v.Ternary("task", c.Task.Key == uuid.Nil(), "must have a key")
	return v.Error()
}

// Runner is the start and stop lifecycle of a task. Run runs each run between a start
// and the stop that follows it. The Runner answers both commands and reports a run
// that ends on its own. ReadTask, WriteTask, and ScanTask are built on it; a task that
// streams no channels uses it directly. Safe for concurrent use.
type Runner struct {
	status *StatusHandler
	cfg    RunnerConfig
	// commands runs the commands of cfg.Exec, and is nil without one.
	commands *Commander
	// lifecycle holds a token while a start or a stop runs, so Open never runs while
	// the previous run still releases its resources.
	lifecycle chan struct{}
	// started wakes Run when a start hands it a run.
	started chan struct{}
	// mu guards active. The end of a run and the answer to a repeat start each hold
	// mu until their status is written, so their writes land in the order of the
	// transitions. Take mu before the lock of status.
	mu struct {
		// active is the current run. It is nil when the task is stopped.
		active *activeRun
		sync.Mutex
	}
	// handoff guards pending, closed, and the stop fields of each run. Run can claim a
	// run while mu is held.
	handoff struct {
		// pending is the run that a start handed to Run and Run did not claim yet.
		pending *activeRun
		// closed is true once Run returns. A start then runs its run on an ended ctx.
		closed bool
		sync.Mutex
	}
}

var _ Task = (*Runner)(nil)

// activeRun is a run that a start opened.
type activeRun struct {
	run func(ctx context.Context) error
	// stopped is true once a stop ends the run.
	stopped bool
	// cancel cancels the ctx of run once Run claims it.
	cancel context.CancelCauseFunc
	// done closes when run returns, and err is then its error.
	done chan struct{}
	err  error
}

var (
	// errRunStopped is the cause of a run that a stop ends.
	errRunStopped = errors.New("run stopped")
	// errRunnerClosed is the error of a start after Run returned.
	errRunnerClosed = errors.New("the task is stopping")
)

// NewRunner validates the configuration and returns a stopped Runner.
func NewRunner(cfgs ...RunnerConfig) (*Runner, error) {
	cfg, err := config.New(RunnerConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	r := &Runner{
		cfg:       cfg,
		status:    NewStatusHandler(cfg.DB, cfg.Status, cfg.Task),
		lifecycle: make(chan struct{}, 1),
		started:   make(chan struct{}, 1),
	}
	if cfg.Exec == nil {
		return r, nil
	}
	if r.commands, err = NewCommander(CommanderConfig{
		Instrumentation: cfg.Instrumentation,
		Status:          r.status,
		Exec:            cfg.Exec,
		Message:         "Command executed successfully",
		FaultGuard:      cfg.FaultGuard,
	}); err != nil {
		return nil, err
	}
	return r, nil
}

// Exec implements Task. Start and stop answer the command with a status, failures
// included, so Exec returns an error only when that status was not written. A stop
// waits for Run to end the run. Any other command goes to Exec of the configuration in
// the background, and Exec returns at once. Those commands run in the order that Exec
// gets them, each within the time limit of ctx, which starts when the command gets its
// turn.
func (r *Runner) Exec(ctx context.Context, cmd task.Command) error {
	var err, answerErr error
	switch cmd.Type {
	case startCommandType:
		err, answerErr = r.start(ctx, cmd.Key)
	case stopCommandType:
		err, answerErr = r.stop(ctx, cmd.Key)
	default:
		if r.commands == nil {
			return ErrUnsupportedCommand
		}
		return r.commands.Exec(ctx, cmd)
	}
	if answerErr != nil {
		return errors.Combine(err, answerErr)
	}
	if err != nil {
		r.cfg.L.Error("failed to execute command",
			zap.Stringer("command", cmd),
			zap.Error(err),
		)
	}
	return nil
}

// Run implements Task. It runs each run that a start opens, one at a time, until ctx
// ends. A run that ends on its own gets an error status, written on ctx. When ctx ends,
// the current run ends with no status, and a run that Run did not reach runs on the
// ended ctx, so that it releases what Open acquired. Run also runs the commands of Exec
// of the configuration until ctx ends.
func (r *Runner) Run(ctx context.Context) error {
	if r.commands == nil {
		r.runAll(ctx)
		return nil
	}
	var g errgroup.Group
	g.Go(func() error {
		r.runAll(ctx)
		return nil
	})
	g.Go(func() error { return r.commands.Run(ctx) })
	return g.Wait()
}

func (r *Runner) runAll(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			r.handoff.Lock()
			r.handoff.closed = true
			r.handoff.Unlock()
			if a, runCtx := r.claim(ctx); a != nil {
				r.execute(runCtx, a)
			}
			return
		case <-r.started:
		}
		a, runCtx := r.claim(ctx)
		if a == nil {
			continue
		}
		r.execute(runCtx, a)
		if ctx.Err() == nil {
			r.end(ctx, a)
		}
	}
}

// claim takes the pending run with a child of ctx that a stop cancels. It returns nil
// when no run is pending.
func (r *Runner) claim(ctx context.Context) (*activeRun, context.Context) {
	r.handoff.Lock()
	defer r.handoff.Unlock()
	a := r.handoff.pending
	if a == nil {
		return nil, nil
	}
	r.handoff.pending = nil
	runCtx, cancel := context.WithCancelCause(ctx)
	a.cancel = cancel
	if a.stopped {
		cancel(errRunStopped)
	}
	return a, runCtx
}

// execute runs a on ctx and records its error. A run that ctx cancels returns no
// error.
func (r *Runner) execute(ctx context.Context, a *activeRun) {
	err := r.RunRecovered(ctx, a.run)
	if ctx.Err() != nil {
		err = errors.Skip(err, context.Canceled)
	}
	a.err = err
	a.cancel(nil)
	close(a.done)
}

// Stop implements Task. It waits for a start in progress, ends the current run, waits
// for it, and returns its error. It writes no status. Run must be running, or must have
// returned, unless ctx already ended. When ctx ends during a start, the run of that
// start ends with the ctx of Run. Stop also cancels the commands of Exec of the
// configuration and waits for them to return.
func (r *Runner) Stop(ctx context.Context) error {
	err := r.stopRun(ctx)
	if r.commands != nil {
		err = errors.Combine(err, r.commands.Stop(ctx))
	}
	return err
}

func (r *Runner) stopRun(ctx context.Context) error {
	select {
	case r.lifecycle <- struct{}{}:
	case <-ctx.Done():
		return context.Cause(ctx)
	}
	defer func() { <-r.lifecycle }()
	a := r.current()
	if !r.release(a) {
		return nil
	}
	r.halt(a)
	select {
	case <-a.done:
		return a.err
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

// halt ends a, which the caller released. Run then closes the done of a.
func (r *Runner) halt(a *activeRun) {
	r.handoff.Lock()
	defer r.handoff.Unlock()
	a.stopped = true
	switch {
	case a.cancel == nil:
		// The claim of a ends its ctx.
	case r.cfg.EndRun != nil:
		r.cfg.EndRun()
	default:
		a.cancel(errRunStopped)
	}
}

// release forgets active and reports whether it was still the current run. The
// caller that gets true owns the terminal status of the run.
func (r *Runner) release(active *activeRun) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if active == nil || r.mu.active != active {
		return false
	}
	r.mu.active = nil
	return true
}

// end releases a, which ended on its own, and writes its error status. It does
// nothing when a stop already released a.
func (r *Runner) end(ctx context.Context, a *activeRun) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.mu.active != a {
		return
	}
	r.mu.active = nil
	message, description := "Task stopped", ""
	if a.err != nil {
		message, description = "Failed to run task", r.describe(ctx, a.err)
	}
	if err := r.status.Send(
		ctx, NoCommand, status.VariantError, false, message, description,
	); err != nil {
		r.cfg.L.Error("failed to write error status", zap.Error(err))
	}
}

func (r *Runner) current() *activeRun {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.mu.active
}

// Start opens a run, hands it to Run, and answers cmdKey. A factory that starts a task
// on its own passes the cmdKey of its ConfigureTask, and the run starts once the Driver
// calls Run. It returns an error when the run did not open or its status was not
// written.
func (r *Runner) Start(ctx context.Context, cmdKey string) error {
	return errors.Combine(r.start(ctx, cmdKey))
}

// start returns the error that kept the run from starting, and the error of the status
// write that answers cmdKey.
func (r *Runner) start(ctx context.Context, cmdKey string) (err, answerErr error) {
	r.lifecycle <- struct{}{}
	defer func() { <-r.lifecycle }()
	r.mu.Lock()
	if r.mu.active != nil {
		defer r.mu.Unlock()
		return nil, r.status.Ack(ctx, cmdKey, true)
	}
	r.mu.Unlock()
	run, err := r.cfg.Open(ctx)
	if err != nil {
		return err, r.status.Send(
			ctx,
			cmdKey,
			status.VariantError,
			false,
			"Failed to start task",
			r.describe(ctx, err),
		)
	}
	// The handoff lock holds off Run's return until Run has the run, so the run never
	// waits for a Run that will not come. The running status goes out before Run gets
	// the run, so a run that fails at once cannot have its error status overwritten.
	r.handoff.Lock()
	if r.handoff.closed {
		r.handoff.Unlock()
		return errors.Combine(errRunnerClosed, r.runEnded(ctx, run)), r.status.Send(
			ctx,
			cmdKey,
			status.VariantError,
			false,
			"Failed to start task",
			errRunnerClosed.Error(),
		)
	}
	if answerErr = r.status.Send(
		ctx,
		cmdKey,
		status.VariantSuccess,
		true,
		"Started task",
		"",
	); answerErr != nil {
		r.handoff.Unlock()
		// The caller sees the start fail, so the run only releases what Open acquired.
		return r.runEnded(ctx, run), answerErr
	}
	a := &activeRun{run: run, done: make(chan struct{})}
	r.mu.Lock()
	r.mu.active = a
	r.mu.Unlock()
	r.handoff.pending = a
	r.handoff.Unlock()
	select {
	case r.started <- struct{}{}:
	default:
	}
	return nil, nil
}

// runEnded runs run on an ended child of ctx, so that it releases what Open acquired,
// and returns its error.
func (r *Runner) runEnded(ctx context.Context, run func(context.Context) error) error {
	runCtx, cancel := context.WithCancelCause(ctx)
	cancel(errRunStopped)
	return errors.Skip(r.RunRecovered(runCtx, run), context.Canceled)
}

// RunRecovered returns the error of run, or an error for its panic. Use it for each
// goroutine that a run starts, since only the goroutine of the run itself recovers.
func (r *Runner) RunRecovered(
	ctx context.Context,
	run func(context.Context) error,
) (err error) {
	defer func() {
		p := recover()
		if p == nil {
			return
		}
		r.cfg.L.Error("task panicked", zap.Any("panic", p), zap.Stack("stack"))
		r.cfg.FaultGuard.Check(p)
		if pErr, ok := p.(error); ok {
			err = errors.Wrap(pErr, "task panicked")
		} else {
			err = errors.Newf("task panicked: %v", p)
		}
	}()
	return run(ctx)
}

// stop ends the current run and returns its error, and the error of the status write
// that answers cmdKey.
func (r *Runner) stop(ctx context.Context, cmdKey string) (err, answerErr error) {
	r.lifecycle <- struct{}{}
	defer func() { <-r.lifecycle }()
	a := r.current()
	if !r.release(a) {
		return nil, r.status.Ack(ctx, cmdKey, false)
	}
	r.halt(a)
	<-a.done
	if err := a.err; err != nil {
		return err, r.status.Send(
			ctx,
			cmdKey,
			status.VariantError,
			false,
			"Failed to stop task",
			r.describe(ctx, err),
		)
	}
	return nil, r.status.Send(
		ctx, cmdKey, status.VariantSuccess, false, "Stopped task", "",
	)
}

// Report writes the health of a run to the task status: the warning of an err from
// Warning.Degraded, a warning with message and the text of any other non-nil err, and
// the status that the warning replaced for a nil err.
func (r *Runner) Report(ctx context.Context, message string, err error) {
	var (
		sErr error
		w    warningError
	)
	switch {
	case err == nil:
		sErr = r.status.clearWarning(ctx)
	case errors.As(err, &w):
		sErr = r.status.Warn(ctx, w.warning)
	default:
		sErr = r.status.Warn(
			ctx,
			Warning{Message: message, Description: r.describe(ctx, err)},
		)
	}
	if sErr != nil {
		r.cfg.L.Error("failed to write task health status", zap.Error(sErr))
	}
}

// SetBackground sets the background warning of source to w, which shows while the task
// runs with no warning or error of its own and no source before it has one. An empty w
// clears it, and so does a stop. Any goroutine of a run can call it.
func (r *Runner) SetBackground(ctx context.Context, source Background, w Warning) {
	if err := r.status.SetBackground(ctx, source, w); err != nil {
		r.cfg.L.Error("failed to write task background warning", zap.Error(err))
	}
}

// ShowScaling sets the background warning of the values that scaler converted. Any
// goroutine of a run can call it.
func (r *Runner) ShowScaling(ctx context.Context, scaler *scale.Scaler) {
	message, description := scaler.Warning()
	r.SetBackground(
		ctx, BackgroundScaling, Warning{Message: message, Description: description},
	)
}

// describe returns the text of err for a status: the description of a Failure, or err
// with its channels named.
func (r *Runner) describe(ctx context.Context, err error) string {
	if f, ok := errors.AsType[Failure](err); ok {
		return f.Description
	}
	return task.ErrorText(r.cfg.Channel.NameErrors(ctx, err, nil))
}

// ReportError writes an error status for a run that keeps running. The status stays
// until the next start, stop, or ReportState: Report does not clear it.
func (r *Runner) ReportError(ctx context.Context, message, description string) {
	if err := r.status.Send(
		ctx, NoCommand, status.VariantError, true, message, description,
	); err != nil {
		r.cfg.L.Error("failed to write task error status", zap.Error(err))
	}
}

// ReportState writes the status of a run that keeps running, over any warning or error
// before it. The same status again writes nothing.
func (r *Runner) ReportState(
	ctx context.Context,
	variant status.Variant,
	message string,
	description string,
	data msgpack.EncodedJSON,
) {
	if err := r.status.sendState(
		ctx, variant, message, description, data,
	); err != nil {
		r.cfg.L.Error("failed to write task status", zap.Error(err))
	}
}
