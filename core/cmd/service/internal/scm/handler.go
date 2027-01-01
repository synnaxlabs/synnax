// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows

package scm

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/synnaxlabs/synnax/cmd/exit"
	"github.com/synnaxlabs/synnax/cmd/service/internal/session"
	"golang.org/x/sys/windows/svc"
)

const (
	// startCheckpointInterval is how often a starting Core tells the service manager
	// that its start makes progress. The start has no time limit, because the first
	// start of a new version migrates the data.
	startCheckpointInterval = 5 * time.Second
	shutdownTimeout         = 30 * time.Second
	// restartCode is the control code that asks the Core for a restart. Windows lets
	// each user who is logged in send a code from 128 to 255, and gives the service
	// neither their name nor a way to answer.
	restartCode svc.Cmd = 128
)

// stopCommands are the commands of Windows that stop the Core.
var stopCommands = []svc.Cmd{svc.Stop, svc.Shutdown}

// Handler is the work of a service that Windows started. Pass it to svc.Run.
type Handler func(
	requests <-chan svc.ChangeRequest,
	changes chan<- svc.Status,
) (specific bool, code uint32)

var _ svc.Handler = Handler(nil)

// Execute implements svc.Handler.
func (h Handler) Execute(
	_ []string,
	requests <-chan svc.ChangeRequest,
	changes chan<- svc.Status,
) (specific bool, code uint32) {
	return h(requests, changes)
}

// NewHandler returns the Handler that runs the Core of cfg in this process on ctx. The
// Handler sets the Stop, the StopTimeout, and the Restarts of cfg.
func NewHandler(ctx context.Context, cfg session.Config) Handler {
	return func(
		requests <-chan svc.ChangeRequest,
		changes chan<- svc.Status,
	) (bool, uint32) {
		return serve(ctx, cfg, requests, changes)
	}
}

// serve runs the Core of cfg until Windows asks for a stop in requests, or until the
// Core ends, and sends each new state to changes. The caller reports the stop to
// Windows with the result, so serve must not report svc.Stopped itself: Windows keeps
// only the exit code of the first report.
func serve(
	ctx context.Context,
	cfg session.Config,
	requests <-chan svc.ChangeRequest,
	changes chan<- svc.Status,
) (bool, uint32) {
	const accepts = svc.AcceptStop | svc.AcceptShutdown
	status := svc.Status{
		State:    svc.StartPending,
		Accepts:  accepts,
		WaitHint: uint32((3 * startCheckpointInterval).Milliseconds()),
	}
	changes <- status
	stopping := make(chan struct{})
	stop := sync.OnceFunc(func() { close(stopping) })
	cfg.Stop = stopping
	ready, configure := make(chan struct{}), cfg.Ready
	cfg.StopTimeout = shutdownTimeout
	// One request that waits is enough.
	restarts := make(chan struct{}, 1)
	cfg.Restarts = restarts
	cfg.Ready = func(ctx context.Context) error {
		close(ready)
		return configure(ctx)
	}
	result := make(chan error, 1)
	go func() { result <- session.Run(ctx, cfg) }()
	checkpoints := time.NewTicker(startCheckpointInterval)
	defer checkpoints.Stop()
	checkpoint, served := checkpoints.C, (<-chan struct{})(ready)
	for {
		select {
		case <-served:
			served, checkpoint = nil, nil
			status = svc.Status{State: svc.Running, Accepts: accepts}
			changes <- status
		case <-checkpoint:
			status.CheckPoint++
			changes <- status
		case request := <-requests:
			// Windows sends only the commands in Accepts, svc.Interrogate, and the
			// control codes that a program makes up.
			if request.Cmd == restartCode {
				select {
				case restarts <- struct{}{}:
				default:
				}
			} else if slices.Contains(stopCommands, request.Cmd) {
				served, checkpoint = nil, nil
				status = svc.Status{State: svc.StopPending}
				stop()
			}
			changes <- status
		case err := <-result:
			code := exit.Code(err)
			return code != 0, uint32(code)
		}
	}
}
