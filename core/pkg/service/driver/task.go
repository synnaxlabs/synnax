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

	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/errors"
)

// Task is the interface that all executable tasks must implement.
type Task interface {
	// Exec handles commands (start, stop, etc.)
	Exec(ctx context.Context, cmd task.Command) error
	// Run does the long-lived work of the task until ctx ends, then returns nil. The
	// Driver calls Run once, after it builds the task. To stop a running task, the
	// Driver calls Stop while ctx is live, then cancels ctx. When the Driver itself
	// stops, ctx ends first and Stop comes after Run returns.
	Run(ctx context.Context) error
	// Stop shuts down the task. It writes no status: a successor instance owns status
	// reporting.
	Stop() error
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
