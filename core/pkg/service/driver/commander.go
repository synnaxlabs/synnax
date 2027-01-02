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
	"encoding/json/v2"
	"fmt"
	"sync"
	"time"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/fault"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/stringer"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// CommanderConfig is the configuration for creating a Commander.
type CommanderConfig struct {
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
	// Status answers the commands.
	//
	// [REQUIRED]
	Status *StatusHandler
	// Exec runs a command and returns the data that answers it. The data answers the
	// command even when the error is not nil. A Failure gives the message and the
	// description of the answer. The text of any other error is the description. It
	// returns ErrUnsupportedCommand for a command it does not know. The Commander runs
	// one Exec at a time, and cancels ctx when it stops.
	//
	// [REQUIRED]
	Exec func(ctx context.Context, cmd task.Command) (msgpack.EncodedJSON, error)
	// Message is the message of an answer that succeeds.
	//
	// [REQUIRED]
	Message string
	// FaultGuard checks each panic that the Commander recovers from Exec. A recovered
	// panic answers its command with an error.
	//
	// [OPTIONAL]
	FaultGuard fault.Guard
}

var _ config.Config[CommanderConfig] = CommanderConfig{}

// Override implements config.Config.
func (c CommanderConfig) Override(other CommanderConfig) CommanderConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.Status = override.Nil(c.Status, other.Status)
	c.Exec = override.Nil(c.Exec, other.Exec)
	c.Message = override.String(c.Message, other.Message)
	c.FaultGuard.OS = override.String(c.FaultGuard.OS, other.FaultGuard.OS)
	c.FaultGuard.Exit = override.Nil(c.FaultGuard.Exit, other.FaultGuard.Exit)
	return c
}

// Validate implements config.Config.
func (c CommanderConfig) Validate() error {
	v := validate.New()
	v.NotNil("status", c.Status)
	v.NotNil("exec", c.Exec)
	v.NotEmptyString("message", c.Message)
	return v.Error()
}

// Commander answers the commands of a task apart from the command loop of the Driver,
// so a slow command does not hold up the commands of other tasks. Run runs the
// commands, one at a time. Safe for concurrent use.
type Commander struct {
	cfg CommanderConfig
	// queued wakes Run when Exec queues a command.
	queued chan struct{}
	mu     struct {
		// queue holds the commands that Run has not started.
		queue []queuedCommand
		// cancel ends the command that runs, and done closes when its turn ends. Both
		// are nil between turns.
		cancel context.CancelFunc
		done   chan struct{}
		sync.Mutex
	}
}

// queuedCommand is a command and the time limit of the ctx that Exec got it with.
type queuedCommand struct {
	cmd     task.Command
	limit   time.Duration
	limited bool
}

// result is the outcome of a command that Run ran.
type result struct {
	cmd  task.Command
	data msgpack.EncodedJSON
	err  error
	// canceled is true when a stop or the end of the ctx of Run ended the command.
	canceled bool
}

var _ Task = (*Commander)(nil)

// NewCommander validates the configuration and returns a Commander.
func NewCommander(cfgs ...CommanderConfig) (*Commander, error) {
	cfg, err := config.New(CommanderConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Commander{cfg: cfg, queued: make(chan struct{}, 1)}, nil
}

// Exec implements Task. It queues the command for Run and returns nil at once. Run
// runs the commands in the order that Exec gets them. The result answers the command,
// within the time limit of ctx, which starts when Run starts the command. A command
// that Exec of the configuration does not support gets an error.
func (c *Commander) Exec(ctx context.Context, cmd task.Command) error {
	deadline, limited := ctx.Deadline()
	c.mu.Lock()
	c.mu.queue = append(c.mu.queue, queuedCommand{
		cmd:     cmd,
		limit:   time.Until(deadline),
		limited: limited,
	})
	c.mu.Unlock()
	select {
	case c.queued <- struct{}{}:
	default:
	}
	return nil
}

// Run implements Task. It runs the queued commands one at a time until ctx ends, and
// answers each on ctx. When ctx ends, the command that runs ends with no answer, and
// Run returns when that command returns.
func (c *Commander) Run(ctx context.Context) error {
	for ctx.Err() == nil {
		res, ok := c.exec(ctx)
		if !ok {
			select {
			case <-ctx.Done():
			case <-c.queued:
			}
			continue
		}
		if !res.canceled {
			c.answer(ctx, res)
		}
		c.endTurn()
	}
	return nil
}

// exec starts the turn of the next queued command, and runs the command on a child of
// ctx that Stop and the time limit of the command end. It reports false when no command
// waits.
func (c *Commander) exec(ctx context.Context) (result, bool) {
	c.mu.Lock()
	if len(c.mu.queue) == 0 {
		c.mu.Unlock()
		return result{}, false
	}
	q := c.mu.queue[0]
	c.mu.queue = c.mu.queue[1:]
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c.mu.cancel, c.mu.done = cancel, make(chan struct{})
	c.mu.Unlock()
	if q.limited {
		var cancelLimit context.CancelFunc
		ctx, cancelLimit = context.WithTimeout(ctx, q.limit)
		defer cancelLimit()
	}
	data, err := c.execRecovered(ctx, q.cmd)
	return result{
		cmd:      q.cmd,
		data:     data,
		err:      err,
		canceled: errors.Is(ctx.Err(), context.Canceled),
	}, true
}

// execRecovered returns the result of Exec of the configuration, or an error for its
// panic.
func (c *Commander) execRecovered(
	ctx context.Context,
	cmd task.Command,
) (data msgpack.EncodedJSON, err error) {
	defer func() {
		p := recover()
		if p == nil {
			return
		}
		c.cfg.L.Error(
			"command panicked",
			zap.Stringer("command", cmd),
			zap.Any("panic", p),
			zap.Stack("stack"),
		)
		c.cfg.FaultGuard.Check(p)
		data = nil
		if pErr, ok := p.(error); ok {
			err = errors.Wrap(pErr, "command panicked")
		} else {
			err = errors.Newf("command panicked: %v", p)
		}
	}()
	return c.cfg.Exec(ctx, cmd)
}

// endTurn ends the turn of the command that exec started.
func (c *Commander) endTurn() {
	c.mu.Lock()
	defer c.mu.Unlock()
	close(c.mu.done)
	c.mu.cancel, c.mu.done = nil, nil
}

// answer writes the status that answers the command of res on ctx.
func (c *Commander) answer(ctx context.Context, res result) {
	data, err, cmd := res.data, res.err, res.cmd
	if sErr := checkSize(data); sErr != nil {
		data, err = nil, sErr
	}
	var (
		variant     = status.VariantSuccess
		message     = c.cfg.Message
		description string
		f           Failure
	)
	switch {
	case errors.Is(err, ErrUnsupportedCommand):
		c.cfg.L.Warn(
			"unsupported command",
			zap.Stringer("command", cmd),
			zap.Stringer("task", cmd.Task),
		)
		variant = status.VariantError
		message = failureMessage(cmd.Type)
		description = unsupportedDescription(cmd.Type)
	case errors.As(err, &f):
		variant, message, description = status.VariantError, f.Message, f.Description
	case err != nil:
		variant = status.VariantError
		message = failureMessage(cmd.Type)
		description = stringer.Sentences(task.ErrorText(err))
	}
	if rErr := c.cfg.Status.Reply(
		ctx, cmd.Key, variant, message, description, data,
	); rErr != nil {
		c.cfg.L.Error("failed to answer command", zap.Error(rErr))
	}
}

// checkSize returns a Failure when data holds more than replyLimit bytes of JSON.
func checkSize(data msgpack.EncodedJSON) error {
	encoded, err := json.Marshal(data)
	if err != nil || len(encoded) <= replyLimit {
		return err
	}
	return Failure{
		Message: "Answer too large",
		Description: fmt.Sprintf(
			"The answer holds %.1f MiB of JSON, and a command answers with at most "+
				"1 MiB. Ask for less data, such as fewer topics.",
			float64(len(encoded))/replyLimit,
		),
	}
}

// Stop implements Task. It drops the queued commands, cancels the command that runs,
// and waits for its turn to end, until ctx ends. It writes no status. Run runs the
// commands that Exec queues after Stop.
func (c *Commander) Stop(ctx context.Context) error {
	c.mu.Lock()
	c.mu.queue = nil
	cancel, done := c.mu.cancel, c.mu.done
	c.mu.Unlock()
	if cancel == nil {
		return nil
	}
	cancel()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}
