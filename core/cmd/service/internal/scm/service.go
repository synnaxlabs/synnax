// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows

// Package scm installs the Core as a Windows service and controls it through the
// service control manager (SCM) of Windows.
package scm

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"
	"unsafe"

	"github.com/synnaxlabs/synnax/cmd/service/internal/launch"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/manager"
	"github.com/synnaxlabs/x/errors"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const (
	stopTimeout      = shutdownTimeout + 15*time.Second
	stopPollInterval = 250 * time.Millisecond
)

// ErrNotInstalled is returned when Windows has no service with the name.
var ErrNotInstalled = errors.New("the Core service is not installed")

// Service is the Windows service with a name. Each method asks Windows only for the
// access that it needs, so a user can call each one that the service gives them the
// right to.
type Service struct {
	// Name is the name of the service, such as SynnaxCore.
	Name string
}

var _ launch.Gate = Service{}

// Install creates the service, which runs the program at binary with args. It does not
// start the service.
func (s Service) Install(
	binary string,
	startType installation.StartType,
	args ...string,
) (err error) {
	m, err := mgr.Connect()
	if err != nil {
		return errors.Wrap(
			err,
			"failed to connect to service manager (are you running as administrator?)",
		)
	}
	defer func() {
		err = errors.Combine(
			err,
			errors.Wrap(m.Disconnect(), "failed to disconnect from service manager"),
		)
	}()
	cfg := mgr.Config{
		StartType:        mgr.StartAutomatic,
		ErrorControl:     mgr.ErrorNormal,
		DisplayName:      "Synnax Core",
		Description:      "Synnax telemetry engine for hardware systems",
		DelayedAutoStart: startType == installation.StartTypeDelayed,
	}
	if startType == installation.StartTypeManual {
		cfg.StartType = mgr.StartManual
	}
	service, err := m.CreateService(s.Name, binary, cfg, args...)
	if err != nil {
		return errors.Wrap(err, "failed to create service")
	}
	defer func() {
		err = errors.Combine(
			err,
			errors.Wrap(service.Close(), "failed to close service handle"),
		)
	}()
	if err = service.SetRecoveryActions([]mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 30 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 60 * time.Second},
	}, 86400); err != nil {
		return errors.Wrap(err, "failed to set recovery actions")
	}
	return s.Configure()
}

// Configure makes the settings of the service match this version of the Core, and lets
// each user who is logged in to the computer start the service.
func (s Service) Configure() error {
	return errors.Combine(s.RestartAfterError(), s.grantStart())
}

// RestartAfterError makes Windows start the Core again after it exits with an error,
// and not only after a crash. Before Core 0.63, the service did not have this setting.
func (s Service) RestartAfterError() error {
	return s.open(windows.SERVICE_CHANGE_CONFIG, func(service *mgr.Service) error {
		return errors.Wrap(
			service.SetRecoveryActionsOnNonCrashFailures(true),
			"failed to turn on the restart after an error",
		)
	})
}

// Uninstall removes the service, the management tool, and from the state folder
// stateDir a hold and the last update of inst. cleanUp removes what else the service
// has on this computer, and comes only when the service is gone, so a service that
// stays keeps it. Windows keeps a service that runs until it stops. Uninstall writes
// each warning to out. After a failure, another Uninstall finishes the work, because it
// also removes a tool whose service is gone. It returns ErrNotInstalled when there is
// neither.
func (s Service) Uninstall(
	ctx context.Context,
	out io.Writer,
	inst installation.Installation,
	stateDir string,
	cleanUp func(context.Context) error,
	tool manager.Tool,
) error {
	err := s.uninstall(ctx, out, inst, stateDir, cleanUp, tool)
	if errors.Is(err, ErrNotInstalled) {
		return err
	}
	return errors.Wrap(
		err,
		"the uninstall did not finish. Fix the cause, then uninstall again",
	)
}

func (s Service) uninstall(
	ctx context.Context,
	out io.Writer,
	inst installation.Installation,
	stateDir string,
	cleanUp func(context.Context) error,
	tool manager.Tool,
) error {
	// No user can start the Core again without the service.
	if err := s.delete(); errors.Is(err, ErrNotInstalled) {
		left, toolErr := tool.Installed()
		if toolErr != nil {
			return toolErr
		}
		if !left {
			return err
		}
	} else if err != nil {
		return err
	}
	if err := installation.RemoveHold(stateDir); err != nil {
		// A record with no service holds nothing.
		if _, err = fmt.Fprintf(
			out,
			"Warning: the record of a hold is still there: %v\n",
			err,
		); err != nil {
			return err
		}
	}
	if err := inst.RemoveUpdate(stateDir); err != nil {
		return err
	}
	if err := installation.RemoveMove(stateDir); err != nil {
		return err
	}
	if err := cleanUp(ctx); err != nil {
		return err
	}
	// The tool goes last, because it tells the next try that something is left.
	return tool.Remove(ctx, out)
}

func (s Service) delete() error {
	return s.open(windows.DELETE, func(service *mgr.Service) error {
		// An earlier try can have deleted a service that still runs.
		err := errors.Skip(service.Delete(), windows.ERROR_SERVICE_MARKED_FOR_DELETE)
		return errors.Wrapf(err, "failed to delete %s", s.Name)
	})
}

// Start starts the service and returns at the launch, before the Core serves. It does
// nothing when the service runs, because after an error Windows can start it first.
func (s Service) Start() error {
	return s.open(windows.SERVICE_START, func(service *mgr.Service) error {
		err := errors.Skip(service.Start(), windows.ERROR_SERVICE_ALREADY_RUNNING)
		return errors.Wrapf(err, "failed to start %s", s.Name)
	})
}

// RequestRestart asks the Core for a restart, which each user who is logged in may do.
// It returns before the Core stops, and does not learn when the Core refuses. A service
// that does not run starts instead.
func (s Service) RequestRestart() error {
	err := s.send(restartCode)
	switch {
	case errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE):
		return s.Start()
	case errors.Is(err, windows.ERROR_SERVICE_CANNOT_ACCEPT_CTRL):
		return errors.Wrap(
			err,
			"the Core starts or stops now. Only an administrator can restart it",
		)
	default:
		return errors.Wrapf(err, "failed to ask %s for a restart", s.Name)
	}
}

// RequestMove asks the Core to start the move of its data that waits, in a process that
// goes on after the person logs out. It returns false when the Core does not run, or
// starts or stops now, and so cannot do that.
func (s Service) RequestMove() (bool, error) {
	err := s.send(moveCode)
	if errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) ||
		errors.Is(err, windows.ERROR_SERVICE_CANNOT_ACCEPT_CTRL) {
		return false, nil
	}
	return err == nil, errors.Wrapf(err, "failed to ask %s for the move", s.Name)
}

func (s Service) send(code svc.Cmd) error {
	const access = windows.SERVICE_USER_DEFINED_CONTROL
	return s.open(access, func(service *mgr.Service) error {
		_, err := service.Control(code)
		return err
	})
}

// Stop stops the service and waits until the Core exits. It does nothing when the
// service does not run.
func (s Service) Stop() error {
	const access = windows.SERVICE_STOP | windows.SERVICE_QUERY_STATUS
	return s.open(access, func(service *mgr.Service) error {
		deadline := time.Now().Add(stopTimeout)
		for {
			st, err := service.Query()
			if err != nil {
				return errors.Wrap(err, "failed to query service status")
			}
			if st.State == svc.Stopped {
				return nil
			}
			if time.Now().After(deadline) {
				return errors.Newf("%s did not stop within %s", s.Name, stopTimeout)
			}
			if st.State != svc.StopPending {
				// The Core takes a stop once its process answers Windows, so the loop
				// tries again.
				if _, err = service.Control(svc.Stop); errors.Skip(
					err,
					windows.ERROR_INVALID_SERVICE_CONTROL,
					windows.ERROR_SERVICE_CANNOT_ACCEPT_CTRL,
					windows.ERROR_SERVICE_NOT_ACTIVE,
				) != nil {
					return errors.Wrap(err, "failed to stop service")
				}
			}
			time.Sleep(stopPollInterval)
		}
	})
}

// Status is what Windows knows about the service.
type Status struct {
	// State is the state of the service, such as "Running".
	State string
	// Exit says how the Core exited. It is empty when the Core runs, never ran, or
	// exited with no error.
	Exit string
	// Process is the ID of the process of the Core, or 0 when it does not run.
	Process uint32
}

// Status returns what Windows knows about the service.
func (s Service) Status() (Status, error) {
	st, err := s.query()
	if err != nil {
		return Status{}, err
	}
	status := Status{State: stateText(st.State), Process: st.ProcessId}
	switch {
	case st.State != svc.Stopped,
		st.Win32ExitCode == uint32(windows.ERROR_SERVICE_NEVER_STARTED):
	case st.ServiceSpecificExitCode != 0:
		status.Exit = fmt.Sprintf("Core error code %d", st.ServiceSpecificExitCode)
	case st.Win32ExitCode != 0:
		status.Exit = fmt.Sprintf("Windows error code %d", st.Win32ExitCode)
	}
	return status, nil
}

func stateText(state svc.State) string {
	switch state {
	case svc.Stopped:
		return "Stopped"
	case svc.StartPending:
		return "Starting"
	case svc.StopPending:
		return "Stopping"
	case svc.Running:
		return "Running"
	case svc.ContinuePending:
		return "Continuing"
	case svc.PausePending:
		return "Pausing"
	case svc.Paused:
		return "Paused"
	default:
		return "Unknown"
	}
}

func (s Service) query() (st svc.Status, err error) {
	err = s.open(windows.SERVICE_QUERY_STATUS, func(service *mgr.Service) error {
		st, err = service.Query()
		return errors.Wrap(err, "failed to query service status")
	})
	return st, err
}

// Look returns a function for launch.Config.Look. It asks Windows, not the state that
// the Core wrote.
func (s Service) Look() func(*installation.State) (launch.Progress, error) {
	var last svc.Status
	return func(*installation.State) (launch.Progress, error) {
		st, err := s.query()
		if err != nil {
			return launch.ProgressNone, err
		}
		moved := st != last
		last = st
		switch {
		case st.State == svc.Running:
			return launch.ProgressServes, nil
		case st.State == svc.Stopped:
			return launch.ProgressStopped, nil
		case moved:
			return launch.ProgressMoves, nil
		default:
			return launch.ProgressNone, nil
		}
	}
}

// Binary returns the path of the program that the service runs.
func (s Service) Binary() (string, error) {
	cfg, err := s.config()
	return binaryPath(cfg.BinaryPathName), err
}

// binaryPath returns the executable of a service command line, which quotes a path with
// spaces.
func binaryPath(command string) string {
	if rest, ok := strings.CutPrefix(command, `"`); ok {
		path, _, _ := strings.Cut(rest, `"`)
		return path
	}
	path, _, _ := strings.Cut(command, " ")
	return path
}

func (s Service) config() (cfg mgr.Config, err error) {
	err = s.open(windows.SERVICE_QUERY_CONFIG, func(service *mgr.Service) error {
		cfg, err = service.Config()
		return errors.Wrapf(err, "failed to read %s", s.Name)
	})
	return cfg, err
}

// Off implements launch.Gate. Windows lets each user who is logged in read it.
func (s Service) Off() (bool, error) {
	cfg, err := s.config()
	if errors.Is(err, ErrNotInstalled) {
		return false, nil
	}
	return cfg.StartType == mgr.StartDisabled, err
}

// StartType implements launch.Gate.
func (s Service) StartType() (installation.StartType, error) {
	cfg, err := s.config()
	switch {
	case err != nil:
		return "", err
	case cfg.StartType != mgr.StartAutomatic:
		return installation.StartTypeManual, nil
	case cfg.DelayedAutoStart:
		return installation.StartTypeDelayed, nil
	default:
		return installation.StartTypeAutomatic, nil
	}
}

// TurnOff implements launch.Gate. Windows starts no disabled service, also not after an
// error of the Core.
func (s Service) TurnOff() error { return s.setStartType(windows.SERVICE_DISABLED) }

// TurnOn implements launch.Gate.
func (s Service) TurnOn(t installation.StartType) error {
	if t == installation.StartTypeManual {
		return s.setStartType(windows.SERVICE_DEMAND_START)
	}
	if err := s.setStartType(windows.SERVICE_AUTO_START); err != nil {
		return err
	}
	return s.open(windows.SERVICE_CHANGE_CONFIG, func(service *mgr.Service) error {
		var info windows.SERVICE_DELAYED_AUTO_START_INFO
		if t == installation.StartTypeDelayed {
			info.IsDelayedAutoStartUp = 1
		}
		return errors.Wrap(windows.ChangeServiceConfig2(
			service.Handle,
			windows.SERVICE_CONFIG_DELAYED_AUTO_START_INFO,
			(*byte)(unsafe.Pointer(&info)),
		), "failed to set the delayed start")
	})
}

// setStartType changes the start type and no other setting of the service.
func (s Service) setStartType(startType uint32) error {
	return s.open(windows.SERVICE_CHANGE_CONFIG, func(service *mgr.Service) error {
		return errors.Wrap(windows.ChangeServiceConfig(
			service.Handle,
			windows.SERVICE_NO_CHANGE,
			startType,
			windows.SERVICE_NO_CHANGE,
			nil, nil, nil, nil, nil, nil, nil,
		), "failed to set the start type")
	})
}

// open calls f with a handle to the service that has the given access.
func (s Service) open(access uint32, f func(*mgr.Service) error) (err error) {
	manager, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return errors.Wrap(err, "failed to connect to service manager")
	}
	defer func() {
		err = errors.Combine(err, errors.Wrap(
			windows.CloseServiceHandle(manager),
			"failed to disconnect from service manager",
		))
	}()
	name, err := windows.UTF16PtrFromString(s.Name)
	if err != nil {
		return err
	}
	handle, err := windows.OpenService(manager, name, access)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return ErrNotInstalled
	}
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return errors.Wrap(err, "run this command as an administrator")
	}
	if err != nil {
		return errors.Wrapf(err, "failed to open %s", s.Name)
	}
	service := &mgr.Service{Name: s.Name, Handle: handle}
	defer func() {
		err = errors.Combine(
			err,
			errors.Wrapf(service.Close(), "failed to close %s handle", s.Name),
		)
	}()
	return f(service)
}
