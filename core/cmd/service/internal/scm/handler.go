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
	// moveCode is the control code that asks the Core to start the move of its data
	// that waits.
	moveCode svc.Cmd = 129
)

// stopCommands are the commands of Windows that stop the Core.
var stopCommands = []svc.Cmd{svc.Stop, svc.Shutdown}

// Handler runs the Core in this process, which Windows started as the service. Pass it
// to svc.Run.
type Handler struct {
	// Session is the Core to run. The Handler sets its StopTimeout, Restarts, and
	// Moves.
	Session session.Config
}

var _ svc.Handler = Handler{}

// Execute implements svc.Handler. The caller reports the stop to Windows with the
// result, so Execute must not report svc.Stopped itself: Windows keeps only the exit
// code of the first report.
func (h Handler) Execute(
	_ []string,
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
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	ready := make(chan struct{})
	cfg := h.Session
	cfg.StopTimeout = shutdownTimeout
	// One request of each kind that waits is enough.
	restarts, moves := make(chan struct{}, 1), make(chan struct{}, 1)
	cfg.Restarts, cfg.Moves = restarts, moves
	cfg.Ready = func(ctx context.Context) error {
		close(ready)
		return h.Session.Ready(ctx)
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
			switch {
			case request.Cmd == restartCode:
				ask(restarts)
			case request.Cmd == moveCode:
				ask(moves)
			case slices.Contains(stopCommands, request.Cmd):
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

// ask puts a request in requests, unless one waits there already.
func ask(requests chan<- struct{}) {
	select {
	case requests <- struct{}{}:
	default:
	}
}
