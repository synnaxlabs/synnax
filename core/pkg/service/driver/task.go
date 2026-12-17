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

	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/errors"
)

// Task is the interface that all executable tasks must implement.
type Task interface {
	// Exec handles commands (start, stop, etc.)
	Exec(ctx context.Context, cmd task.Command) error
	// Run does the long-lived work of the task until ctx ends, then returns nil. The
	// Driver calls Run once, after it builds the task. Run also waits for the work of a
	// Stop that returned early.
	Run(ctx context.Context) error
	// Stop shuts down the task, and waits until the task ends or ctx ends. When ctx
	// ends first, Stop returns its cause, and the task still ends. Stop writes no
	// status: a successor instance owns status reporting. The Driver calls Stop once,
	// before it ends the ctx of Run, whether or not Run already returned. It calls Stop
	// before Run, each with an ended ctx, for a task that it discards.
	Stop(ctx context.Context) error
}

// StopIn runs stop in g and returns its error, or the cause of ctx when ctx ends first.
// The Run of the task must wait for g, so that a slow stop has an owner.
func StopIn(ctx context.Context, g *sync.WaitGroup, stop func() error) error {
	stopped := make(chan error, 1)
	g.Go(func() { stopped <- stop() })
	select {
	case err := <-stopped:
		return err
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

var (
	// ErrUnsupportedCommand is returned when a command is not supported by a task.
	ErrUnsupportedCommand = errors.New("unsupported command")
	// ErrTemporary marks an error that a task recovers from by trying again, such as a
	// lost connection. A task reports it as a warning and keeps running. Mark an error
	// with errors.Mark, so that the status shows the message of the error alone.
	ErrTemporary = errors.New("temporary error")
	// ErrDegraded marks a condition that loses data while the task keeps up its work,
	// such as a full queue. A task reports it as a warning and continues at once. Mark
	// an error with errors.Mark, so that the status shows the message of the error
	// alone.
	ErrDegraded = errors.New("degraded")
)
