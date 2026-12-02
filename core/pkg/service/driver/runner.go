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
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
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
}

var _ config.Config[RunnerConfig] = RunnerConfig{}

// Override implements config.Config.
func (c RunnerConfig) Override(other RunnerConfig) RunnerConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Status = override.Nil(c.Status, other.Status)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Open = override.Nil(c.Open, other.Open)
	if other.Task.Key != uuid.Nil() {
		c.Task = other.Task
	}
	return c
}

// Validate implements config.Config.
func (c RunnerConfig) Validate() error {
	v := validate.New("driver.runner")
	v.NotNil("db", c.DB)
	v.NotNil("status", c.Status)
	v.NotNil("channel", c.Channel)
	v.NotNil("open", c.Open)
	v.Ternary("task", c.Task.Key == uuid.Nil(), "must have a key")
	return v.Error()
}

// Runner is the start and stop lifecycle of a task. It runs one goroutine between a
// start and the stop that follows it, answers both commands, and reports a run that
// ends on its own. ReadTask, WriteTask, and ScanTask are built on it; a task that
// streams no channels uses it directly. Safe for concurrent use.
type Runner struct {
	status *StatusHandler
	cfg    RunnerConfig
	// lifecycle serializes start and stop, so Open never runs while the previous run
	// still releases its resources.
	lifecycle sync.Mutex
	// mu guards active. The end of a run and the answer to a repeat start each hold
	// mu until their status is written, so their writes land in the order of the
	// transitions. Take mu before the lock of status.
	mu struct {
		// active is the current run. It is nil when the task is stopped.
		active *activeRun
		sync.Mutex
	}
}

var _ Task = (*Runner)(nil)

type activeRun struct {
	sCtx   signal.Context
	cancel context.CancelFunc
}

// NewRunner validates the configuration and returns a stopped Runner.
func NewRunner(cfgs ...RunnerConfig) (*Runner, error) {
	cfg, err := config.New(RunnerConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Runner{
		cfg:    cfg,
		status: NewStatusHandler(cfg.DB, cfg.Status, cfg.Task),
	}, nil
}

// Exec implements Task. Start and stop answer the command with a status, failures
// included, so Exec returns an error only when that status was not written.
func (r *Runner) Exec(ctx context.Context, cmd task.Command) error {
	var err, answerErr error
	switch cmd.Type {
	case startCommandType:
		err, answerErr = r.start(ctx, cmd.Key)
	case stopCommandType:
		err, answerErr = r.stop(ctx, cmd.Key)
	default:
		return ErrUnsupportedCommand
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

// Run implements Task. It returns nil at once: a start command starts each run.
func (r *Runner) Run(context.Context) error { return nil }

// Stop implements Task.
func (r *Runner) Stop() error {
	r.lifecycle.Lock()
	defer r.lifecycle.Unlock()
	active := r.current()
	if !r.release(active) {
		return nil
	}
	return halt(active)
}

// halt cancels active, which the caller released, and returns the error that ended it.
func halt(active *activeRun) error {
	active.cancel()
	return errors.Skip(active.sCtx.Wait(), context.Canceled)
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

// end releases active, which ended on its own with err, and writes its error status.
// It returns false when a stop already released active.
func (r *Runner) end(active *activeRun, err error) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.mu.active != active {
		return false
	}
	r.mu.active = nil
	active.cancel()
	message, description := "Task stopped", ""
	if err != nil {
		message, description = "Failed to run task", r.describe(context.TODO(), err)
	}
	if sErr := r.status.Send(
		context.TODO(), NoCommand, status.VariantError, false, message, description,
	); sErr != nil {
		r.cfg.L.Error("failed to write error status", zap.Error(sErr))
	}
	return true
}

func (r *Runner) current() *activeRun {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.mu.active
}

// Start opens and starts a run, and answers cmdKey. A factory that starts a task on its
// own passes the cmdKey of its ConfigureTask. It returns an error when the run did not
// start or its status was not written.
func (r *Runner) Start(ctx context.Context, cmdKey string) error {
	return errors.Combine(r.start(ctx, cmdKey))
}

// start returns the error that kept the run from starting, and the error of the status
// write that answers cmdKey.
func (r *Runner) start(ctx context.Context, cmdKey string) (err, answerErr error) {
	r.lifecycle.Lock()
	defer r.lifecycle.Unlock()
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
	active := &activeRun{}
	active.sCtx, active.cancel = signal.Isolated(
		signal.WithInstrumentation(r.cfg.Instrumentation),
	)
	r.mu.Lock()
	r.mu.active = active
	r.mu.Unlock()
	// The running status goes out before the run starts, so a run that fails at once
	// cannot have its error status overwritten.
	answerErr = r.status.Send(
		ctx,
		cmdKey,
		status.VariantSuccess,
		true,
		"Started task",
		"",
	)
	active.sCtx.Go(func(ctx context.Context) error {
		err := r.runRecovered(ctx, run)
		// A stop that already released the run waits on this error and reports it.
		if !r.end(active, err) {
			return err
		}
		return nil
	})
	if answerErr == nil {
		return nil, nil
	}
	// The caller sees the start fail, so the run must not outlive it.
	if r.release(active) {
		active.cancel()
	}
	if err = active.sCtx.Wait(); errors.Is(err, context.Canceled) {
		err = nil
	}
	return err, answerErr
}

// runRecovered returns the error of run, or an error for its panic.
func (r *Runner) runRecovered(
	ctx context.Context,
	run func(context.Context) error,
) (err error) {
	defer func() {
		p := recover()
		if p == nil {
			return
		}
		r.cfg.L.Error("task panicked", zap.Any("panic", p), zap.Stack("stack"))
		if pErr, ok := p.(error); ok {
			err = errors.Wrap(pErr, "task panicked")
		} else {
			err = errors.Newf("task panicked: %v", p)
		}
	}()
	return run(ctx)
}

// stop returns the error that ended the run, and the error of the status write that
// answers cmdKey.
func (r *Runner) stop(ctx context.Context, cmdKey string) (err, answerErr error) {
	r.lifecycle.Lock()
	defer r.lifecycle.Unlock()
	active := r.current()
	if !r.release(active) {
		return nil, r.status.Ack(ctx, cmdKey, false)
	}
	if err := halt(active); err != nil {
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

// describe returns the text of err for a status, with the channels of err named.
func (r *Runner) describe(ctx context.Context, err error) string {
	return r.cfg.Channel.NameErrors(ctx, err, nil).Error()
}

// ReportError writes an error status for a run that keeps running. The status stays
// until the next start or stop: Report does not clear it.
func (r *Runner) ReportError(ctx context.Context, message, description string) {
	if err := r.status.Send(
		ctx, NoCommand, status.VariantError, true, message, description,
	); err != nil {
		r.cfg.L.Error("failed to write task error status", zap.Error(err))
	}
}
