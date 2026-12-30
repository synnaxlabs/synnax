// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package older

import (
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"github.com/shirou/gopsutil/v4/process"
	"github.com/synnaxlabs/x/errors"
	"golang.org/x/sys/windows"
)

// shells are the programs in whose window a person starts a Core. They go on after
// Ctrl+C.
var shells = []string{"cmd.exe", "powershell.exe", "pwsh.exe", "bash.exe"}

// InterruptCommand is the service command that calls InterruptWindow for a process.
const InterruptCommand = "interrupt-core"

// Interrupt asks the Core in the process to stop, as Ctrl+C in its window does. It
// returns nil for a process that is gone, and an error that says what to do when it
// cannot reach the window or when the key would stop another program too.
//
// Windows sends the key only to the window of the sender, so Interrupt starts this
// program again with InterruptCommand.
func Interrupt(process uint32) error {
	program, err := os.Executable()
	if err != nil {
		return err
	}
	id := strconv.FormatUint(uint64(process), 10)
	cmd := exec.Command(program, "service", InterruptCommand, id)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS}
	out, err := cmd.CombinedOutput()
	if text := strings.TrimSpace(string(out)); err != nil && text != "" {
		return errors.New(text)
	}
	return errors.Wrap(err, "failed to stop the older Core")
}

var (
	kernel32           = windows.NewLazySystemDLL("kernel32.dll")
	attachConsole      = kernel32.NewProc("AttachConsole")
	consoleProcessList = kernel32.NewProc("GetConsoleProcessList")
	setCtrlHandler     = kernel32.NewProc("SetConsoleCtrlHandler")
)

// InterruptWindow presses Ctrl+C in the window of the given process. This process must
// have no window of its own.
func InterruptWindow(id uint32) error {
	if ok, _, cause := attachConsole.Call(uintptr(id)); ok == 0 {
		if exists, err := process.PidExists(int32(id)); err != nil || !exists {
			return err
		}
		return errors.Combine(errors.New(
			"the older Core has no window that this user can reach. Stop that Core "+
				"the way it was started, and try again",
		), cause)
	}
	// The key also reaches this process, which must live to report the result. A window
	// that a process attaches to removes its handlers, those of Go included.
	if ok, _, err := setCtrlHandler.Call(0, 1); ok == 0 {
		return errors.Wrap(err, "failed to stop the older Core")
	}
	attached, err := attachedProcesses()
	if err != nil {
		return err
	}
	for _, other := range attached {
		if other == id || other == windows.GetCurrentProcessId() {
			continue
		}
		name, stops, err := isStopped(other, id)
		if err != nil {
			return err
		}
		if stops {
			return errors.Newf(
				"%s runs in the window of the older Core, and would stop too. Press "+
					"Ctrl+C in that window to stop the Core, and try again",
				name,
			)
		}
	}
	return errors.Wrap(
		windows.GenerateConsoleCtrlEvent(windows.CTRL_C_EVENT, 0),
		"failed to stop the older Core",
	)
}

// attachedProcesses returns the processes in the window of this process.
func attachedProcesses() ([]uint32, error) {
	ids := make([]uint32, 64)
	for {
		count, _, err := consoleProcessList.Call(
			uintptr(unsafe.Pointer(&ids[0])), uintptr(len(ids)),
		)
		if count == 0 {
			return nil, errors.Wrap(
				err,
				"failed to look at the window of the older Core",
			)
		}
		if int(count) <= len(ids) {
			return ids[:count], nil
		}
		ids = make([]uint32, count)
	}
}

// isStopped returns the name of a process, and whether Ctrl+C would stop a program in
// it that is neither a shell nor started by the Core in the process core.
func isStopped(id, core uint32) (string, bool, error) {
	p, err := process.NewProcess(int32(id))
	if errors.Is(err, process.ErrorProcessNotRunning) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	name, err := p.Name()
	if err != nil {
		return "", false, err
	}
	parent, err := p.Ppid()
	if err != nil {
		return "", false, err
	}
	shell := slices.Contains(shells, strings.ToLower(name))
	return name, !shell && uint32(parent) != core, nil
}
