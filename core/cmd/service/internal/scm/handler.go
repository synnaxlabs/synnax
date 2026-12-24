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
)

// Handler runs the Core in this process, which Windows started as the service. Pass it
// to svc.Run.
type Handler struct {
	// Ready is called once the Core serves. The Handler logs its error.
	Ready func(context.Context) error
	// ConfigPath is the path of the config file of the Core.
	ConfigPath string
	// StateDir is the state folder.
	StateDir string
	// Describe returns the state of the service in Windows, as text.
	Describe func() (string, error)
	// Restart starts a program that restarts the service, and does not wait for it.
	Restart func() error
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
	result := make(chan error, 1)
	go func() {
		result <- session.Run(ctx, session.Config{
			Path:        h.ConfigPath,
			StateDir:    h.StateDir,
			StopTimeout: shutdownTimeout,
			Ready: func(ctx context.Context) error {
				close(ready)
				return h.Ready(ctx)
			},
			Describe: h.Describe,
			Restart:  h.Restart,
		})
	}()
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
			// control codes that a program makes up, which mean nothing to the Core.
			if request.Cmd == svc.Stop || request.Cmd == svc.Shutdown {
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
