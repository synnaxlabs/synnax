// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build darwin

// Package macos installs the Core as a job of launchd, the service manager of macOS,
// and controls it.
package macos

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/synnaxlabs/synnax/cmd/service/internal/launch"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/manager"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
)

const (
	// coreLabel names the job of the Core.
	coreLabel = "com.synnaxlabs.core"
	domain    = "system"
	// ExitTimeout is how long launchd waits for the Core to save its data and exit
	// before it kills it.
	ExitTimeout      = 2 * time.Minute
	stopPollInterval = 100 * time.Millisecond
)

// coreJob is the job file of the Core. launchd starts the Core when the computer
// starts, and again after a crash or an error. Without a ProcessType, launchd slows the
// CPU and the disk of a job down. The folder in HOME holds the files that the Core
// unpacks.
const coreJob = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN"
    "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    <string>%s</string>
    <key>ProgramArguments</key>
    <array>
        <string>%s</string>
        <string>service</string>
        <string>run</string>
    </array>
    <key>WorkingDirectory</key>
    <string>%s</string>
    <key>EnvironmentVariables</key>
    <dict>
        <key>HOME</key>
        <string>%s</string>
    </dict>
    <key>RunAtLoad</key>
    <true/>
    <key>KeepAlive</key>
    <dict>
        <key>SuccessfulExit</key>
        <false/>
    </dict>
    <key>ExitTimeOut</key>
    <integer>%d</integer>
    <key>ProcessType</key>
    <string>Interactive</string>
    <key>SoftResourceLimits</key>
    <dict>
        <key>NumberOfFiles</key>
        <integer>65536</integer>
    </dict>
    <key>Umask</key>
    <integer>63</integer>
</dict>
</plist>
`

// Host is a Mac that can hold the Core service. Every change needs root.
type Host struct {
	// Root is the folder that stands for the system disk.
	Root string
	// Launchctl is the path of the launchctl program.
	Launchctl string
	// Security is the path of the security program, which reads and changes the
	// authorization rights of macOS.
	Security string
	// StopTimeout is how long Stop waits for the Core to exit.
	StopTimeout time.Duration
}

var _ launch.Gate = Host{}

// System returns this computer.
func System() Host {
	return Host{
		Root:      "/",
		Launchctl: "/bin/launchctl",
		Security:  "/usr/bin/security",
		// launchd kills the Core first.
		StopTimeout: ExitTimeout + 15*time.Second,
	}
}

// Dir returns the folder of the service, which holds its binary, config, data, and
// logs.
func (h Host) Dir() string {
	return filepath.Join(h.Root, "Library", "Application Support", "synnax-core")
}

// StateDir returns the state folder of the service.
func (h Host) StateDir() string { return filepath.Join(h.Dir(), "state") }

// ConfigPath returns the path of the config file of the service.
func (h Host) ConfigPath() string { return filepath.Join(h.Dir(), "config.yaml") }

// Binary returns the path of the Core that the service runs. Only root can write it,
// unlike a program in /usr/local/bin.
func (h Host) Binary() string { return filepath.Join(h.Dir(), "synnax") }

// linkPath returns the path of the link to Binary, which puts the synnax command on the
// PATH of each user.
func (h Host) linkPath() string {
	return filepath.Join(h.Root, "usr", "local", "bin", "synnax")
}

func (h Host) jobPath(label string) string {
	return filepath.Join(h.Root, "Library", "LaunchDaemons", label+".plist")
}

// Install copies the Core at binary into the folder of the service and installs its
// job, which does not start before Start or the next start of the computer. An
// installed service keeps running its old binary and job until its next start.
//
// Install also puts the synnax command on the PATH of each user. It keeps another
// program with that name, and then writes a warning to out.
func (h Host) Install(out io.Writer, binary string) error {
	if err := makeDir(h.Dir()); err != nil {
		return err
	}
	if err := h.copyBinary(binary); err != nil {
		return err
	}
	if err := h.link(out, binary); err != nil {
		return err
	}
	return h.Configure()
}

// Configure makes the job files of the service match this version of the Core. launchd
// reads the one of the Core at the next start of the service.
func (h Host) Configure() error {
	if _, err := h.writeJob(coreLabel, h.coreJob()); err != nil {
		return err
	}
	return h.updateControl()
}

// Uninstall stops the Core and removes the service, its management tool, its binaries,
// a hold, the last update, and the last move of the data. It keeps the config, the
// data, and the logs. It writes each warning to out. After a failure, another Uninstall
// finishes the work. The tool can ask for it as long as its files are there, and the
// synnax command always can.
func (h Host) Uninstall(ctx context.Context, out io.Writer, tool manager.Tool) error {
	if left, err := h.anythingLeft(tool); err != nil {
		return err
	} else if !left {
		return errNotInstalled
	}
	// No user can start the Core again after the stop.
	err := h.removeControl()
	if err == nil {
		err = h.removeCore(ctx, out, tool)
	}
	if err == nil {
		return nil
	}
	// The tool needs the control job to ask again.
	return errors.Wrap(
		errors.Combine(err, h.updateControl()),
		"the uninstall did not finish. Fix the cause, then uninstall again",
	)
}

// anythingLeft reports whether Uninstall has something to remove.
func (h Host) anythingLeft(tool manager.Tool) (bool, error) {
	for _, path := range []string{h.jobPath(coreLabel), h.Binary()} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			return err == nil, err
		}
	}
	return tool.Installed()
}

// removeCore does the part of Uninstall after the control job. Each step also works
// when an earlier try did it already. The tool goes after each step that can keep it
// open for another try. A hold goes after the job of the Core, because each user can
// start a Core that has a job and no hold. The binary goes last, because each try
// starts it.
func (h Host) removeCore(ctx context.Context, out io.Writer, tool manager.Tool) error {
	if err := h.Stop(); err != nil {
		return err
	}
	if err := h.removeUpdate(); err != nil {
		return err
	}
	if err := installation.RemoveMove(h.StateDir()); err != nil {
		return err
	}
	if err := tool.Remove(ctx, out); err != nil {
		return err
	}
	if err := os.Remove(h.jobPath(coreLabel)); errors.Skip(err, os.ErrNotExist) != nil {
		return err
	}
	// launchd keeps the label off after its job file is gone.
	if err := h.TurnOn(installation.StartTypeAutomatic); err != nil {
		return err
	}
	if err := installation.RemoveHold(h.StateDir()); err != nil {
		return err
	}
	return h.removeBinary()
}

// removeBinary removes the binary of the service and the link to it.
func (h Host) removeBinary() error {
	target, err := os.Readlink(h.linkPath())
	linked := err == nil && target == h.Binary()
	if linked {
		if err = os.Remove(h.linkPath()); err != nil {
			return err
		}
	}
	err = errors.Skip(os.Remove(h.Binary()), os.ErrNotExist)
	if err != nil && linked {
		// A person tries again with the synnax command.
		return errors.Combine(err, os.Symlink(h.Binary(), h.linkPath()))
	}
	return err
}

// removeUpdate removes the last update, and each binary that an update keeps beside the
// one of the service.
func (h Host) removeUpdate() error {
	inst := installation.Installation{Binary: h.Binary()}
	err := inst.RemoveUpdate(h.StateDir())
	for _, path := range []string{inst.Old(), inst.New()} {
		err = errors.Combine(err, errors.Skip(os.Remove(path), os.ErrNotExist))
	}
	return err
}

var errNotInstalled = errors.New(
	"the Core service is not installed. Run `sudo synnax service install`",
)

// Installed reports whether this computer has the service.
func (h Host) Installed() (bool, error) {
	_, err := os.Stat(h.jobPath(coreLabel))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// Start starts the Core and returns at the launch, before the Core serves. It does
// nothing when the Core runs.
func (h Host) Start() error {
	if installed, err := h.Installed(); err != nil {
		return err
	} else if !installed {
		return errNotInstalled
	}
	return h.start(coreLabel)
}

func (h Host) start(label string) error {
	loaded, err := h.loaded(label)
	if err != nil {
		return err
	}
	if loaded {
		return h.launchctl("kickstart", target(label))
	}
	err = h.launchctl("bootstrap", domain, h.jobPath(label))
	if err == nil {
		return nil
	}
	// launchd refuses a job that another start loaded after the check.
	if loaded, loadedErr := h.loaded(label); loadedErr != nil || !loaded {
		return errors.Combine(err, loadedErr)
	}
	return nil
}

// Stop stops the Core and waits until it exits. It does nothing when the Core does not
// run. The Core starts again when the computer starts.
func (h Host) Stop() error {
	loaded, err := h.loaded(coreLabel)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(h.StopTimeout)
	if loaded {
		err = h.launchctl("bootout", target(coreLabel))
		// launchctl returns this code when the Core has not exited yet.
		const inProgress = 36
		if exit, ok := errors.AsType[*exec.ExitError](err); err != nil &&
			(!ok || exit.ExitCode() != inProgress) {
			return err
		}
	}
	for {
		running, err := h.running()
		if err != nil || !running {
			return err
		}
		if time.Now().After(deadline) {
			return errors.Newf("the Core did not stop within %s", h.StopTimeout)
		}
		time.Sleep(stopPollInterval)
	}
}

// running reports whether launchd has the job of the Core or its process still runs.
func (h Host) running() (bool, error) {
	if loaded, err := h.loaded(coreLabel); err != nil || loaded {
		return loaded, err
	}
	if state, err := installation.ReadState(h.StateDir()); err == nil && state != nil {
		return state.Live()
	}
	// launchd has no job, and no state names a process that still exits.
	return false, nil
}

// Look returns a function for launch.Config.Look. It reads the progress from the state
// that the start wrote, because launchd does not tell how a start goes on.
func (h Host) Look() func(*installation.State) (launch.Progress, error) {
	return func(state *installation.State) (launch.Progress, error) {
		if state == nil {
			return launch.ProgressNone, nil
		}
		live, err := state.Live()
		switch {
		case err != nil:
			return launch.ProgressNone, err
		case !live,
			state.Phase == installation.PhaseFailed,
			state.Phase == installation.PhaseStopped:
			return launch.ProgressStopped, nil
		case state.Phase == installation.PhaseRunning:
			return launch.ProgressServes, nil
		default:
			return launch.ProgressMoves, nil
		}
	}
}

// Off implements launch.Gate. macOS gives a program no way to ask launchd, so the start
// is off while the state folder, which only root can write, holds a hold.
func (h Host) Off() (bool, error) {
	held, err := installation.ReadHold(h.StateDir())
	return held != nil, err
}

// StartType implements launch.Gate. An installed service always starts with the
// computer.
func (h Host) StartType() (installation.StartType, error) {
	if installed, err := h.Installed(); err != nil {
		return "", err
	} else if !installed {
		return "", errNotInstalled
	}
	return installation.StartTypeAutomatic, nil
}

// TurnOff implements launch.Gate. It holds after the computer starts again.
func (h Host) TurnOff() error { return h.launchctl("disable", target(coreLabel)) }

// TurnOn implements launch.Gate.
func (h Host) TurnOn(installation.StartType) error {
	err := h.launchctl("enable", target(coreLabel))
	// launchctl exits with the error number of the system.
	if exit, ok := errors.AsType[*exec.ExitError](err); ok &&
		exit.ExitCode() == int(syscall.EPERM) {
		return errors.Mark(err, fs.ErrPermission)
	}
	return err
}

func target(label string) string { return domain + "/" + label }

// loaded reports whether launchd has the job label. The man page of launchctl forbids a
// program to read the output, so only the exit code counts.
func (h Host) loaded(label string) (bool, error) {
	err := exec.Command(h.Launchctl, "print", target(label)).Run()
	if _, ok := errors.AsType[*exec.ExitError](err); ok {
		return false, nil
	}
	return err == nil, err
}

func (h Host) launchctl(args ...string) error {
	out, err := exec.Command(h.Launchctl, args...).CombinedOutput()
	if err == nil {
		return nil
	}
	return errors.Wrapf(
		err,
		"launchctl %s failed: %s",
		args[0],
		strings.TrimSpace(string(out)),
	)
}

func (h Host) coreJob() string {
	return fmt.Sprintf(
		coreJob,
		coreLabel,
		escape(h.Binary()),
		escape(h.Dir()),
		escape(h.Dir()),
		int(ExitTimeout.Seconds()),
	)
}

func escape(s string) string {
	var b bytes.Buffer
	// A write to a bytes.Buffer does not fail.
	if err := xml.EscapeText(&b, []byte(s)); err != nil {
		panic(err)
	}
	return b.String()
}

const (
	dirMode    = 0o755
	binaryMode = 0o755
	jobMode    = 0o644
)

// writeJob writes the job file of label, and reports whether its content differed.
// launchd refuses a file that a user other than root can write.
func (h Host) writeJob(label, job string) (bool, error) {
	path := h.jobPath(label)
	old, err := os.ReadFile(filepath.Clean(path))
	if errors.Skip(err, os.ErrNotExist) != nil {
		return false, err
	}
	if string(old) == job {
		return false, nil
	}
	return true, xfs.ReplaceFile(path, strings.NewReader(job), jobMode)
}

// copyBinary copies the Core at src to Binary. The copy has no quarantine flag, which
// would make launchd refuse to start it.
func (h Host) copyBinary(src string) (err error) {
	if info, err := os.Stat(src); err != nil || sameFile(info, h.Binary()) {
		return err
	}
	in, err := os.Open(filepath.Clean(src))
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, in.Close()) }()
	return xfs.ReplaceFile(h.Binary(), in, binaryMode)
}

// link makes linkPath point to Binary. It replaces an old link and the Core at binary,
// which Install copied. It keeps any other program: a script of a person can start it.
func (h Host) link(out io.Writer, binary string) error {
	path := h.linkPath()
	if info, err := os.Stat(path); err == nil {
		if !sameFile(info, binary) && !sameFile(info, h.Binary()) {
			_, err = fmt.Fprintf(
				out,
				"Warning: %s is another program, so it stays as it is. It is not the "+
					"Core that the service runs. For a command of that Core, use the "+
					"full path \"%s\".\n",
				path,
				h.Binary(),
			)
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		return err
	}
	if err := os.Remove(path); errors.Skip(err, os.ErrNotExist) != nil {
		return err
	}
	return os.Symlink(h.Binary(), path)
}

func sameFile(info os.FileInfo, path string) bool {
	other, err := os.Stat(path)
	return err == nil && os.SameFile(info, other)
}

func makeDir(path string) error {
	if err := os.MkdirAll(path, dirMode); err != nil {
		return err
	}
	// The permission mask of the user can remove the access of other users.
	return os.Chmod(path, dirMode)
}
