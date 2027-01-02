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
	"time"

	"github.com/synnaxlabs/synnax/cmd/exit"
	"github.com/synnaxlabs/x/errors"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// deleteTimeout is how long Windows can take to forget a service whose process ends.
const deleteTimeout = 15 * time.Second

// Job is work that a process of its own does one time, in the background. The process
// is a Windows service that exists only for the work, so it goes on after the person
// who started it logs out.
type Job struct {
	// Name is the name of the service, such as SynnaxCoreMove.
	Name string
	// DisplayName is the name that the list of services shows.
	DisplayName string
	// Description says what the job does, in the list of services.
	Description string
}

func (j Job) service() Service { return Service{Name: j.Name} }

// Start starts the program at binary with args, which must call Run. It returns when
// the work begins, not when it ends. Only an administrator can start a job.
func (j Job) Start(binary string, args ...string) (err error) {
	// A power cut leaves the service of the job that it ended.
	if err = j.Remove(); err != nil {
		return err
	}
	m, err := mgr.Connect()
	if err != nil {
		return errors.Wrap(err, "failed to connect to service manager")
	}
	defer func() {
		err = errors.Combine(
			err,
			errors.Wrap(m.Disconnect(), "failed to disconnect from service manager"),
		)
	}()
	service, err := j.create(m, binary, args)
	if err != nil {
		return errors.Wrapf(err, "failed to create %s", j.Name)
	}
	defer func() {
		err = errors.Combine(
			err,
			errors.Wrapf(service.Close(), "failed to close %s handle", j.Name),
		)
	}()
	if err = service.Start(); err != nil {
		return errors.Combine(
			errors.Wrapf(err, "failed to start %s", j.Name),
			j.Remove(),
		)
	}
	return nil
}

func (j Job) create(m *mgr.Mgr, binary string, args []string) (*mgr.Service, error) {
	cfg := mgr.Config{
		StartType:    mgr.StartManual,
		ErrorControl: mgr.ErrorNormal,
		DisplayName:  j.DisplayName,
		Description:  j.Description,
	}
	deadline := time.Now().Add(deleteTimeout)
	for {
		service, err := m.CreateService(j.Name, binary, cfg, args...)
		if !errors.Is(err, windows.ERROR_SERVICE_MARKED_FOR_DELETE) ||
			time.Now().After(deadline) {
			return service, err
		}
		time.Sleep(stopPollInterval)
	}
}

// Run calls work in this process, which Start started, and removes the service. It
// returns the error of work.
func (j Job) Run(work func() error) error {
	h := jobHandler{work: work, results: make(chan error, 1)}
	err := svc.Run(j.Name, h)
	select {
	case workErr := <-h.results:
		err = errors.Combine(workErr, err)
	default:
		// Windows did not start this process for the job.
	}
	return errors.Combine(err, j.Remove())
}

// Remove removes the service of a job that did not end. It does nothing when there is
// none.
func (j Job) Remove() error { return errors.Skip(j.service().delete(), ErrNotInstalled) }

type jobHandler struct {
	work func() error
	// results gets the error of work.
	results chan error
}

var _ svc.Handler = jobHandler{}

// Execute implements svc.Handler. Windows can only end the process, as a power cut
// does, because the status accepts no command.
func (h jobHandler) Execute(
	_ []string,
	requests <-chan svc.ChangeRequest,
	changes chan<- svc.Status,
) (bool, uint32) {
	status := svc.Status{State: svc.Running}
	changes <- status
	result := make(chan error, 1)
	go func() { result <- h.work() }()
	for {
		select {
		case <-requests:
			changes <- status
		case err := <-result:
			h.results <- err
			code := exit.Code(err)
			return code != 0, uint32(code)
		}
	}
}
