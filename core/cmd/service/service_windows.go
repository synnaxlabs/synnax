// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows

package service

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/service/internal/firewall"
	"github.com/synnaxlabs/synnax/cmd/service/internal/goback"
	"github.com/synnaxlabs/synnax/cmd/service/internal/launch"
	"github.com/synnaxlabs/synnax/cmd/service/internal/move"
	"github.com/synnaxlabs/synnax/cmd/service/internal/older"
	"github.com/synnaxlabs/synnax/cmd/service/internal/scm"
	"github.com/synnaxlabs/synnax/cmd/service/internal/session"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/manager"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
)

const (
	name             = "SynnaxCore"
	system           = "Windows"
	flagAutoStart    = "auto-start"
	flagDelayedStart = "delayed-start"
)

const moveExample = `synnax service move "D:\Synnax Core"`

func core() scm.Service { return scm.Service{Name: name} }

// ConfigDir returns the directory where the service config file is stored.
func ConfigDir() string {
	programData := os.Getenv("ProgramData")
	if programData == "" {
		programData = "C:\\ProgramData"
	}
	return filepath.Join(programData, "Synnax")
}

// ConfigPath returns the full path to the service config file.
func ConfigPath() string { return filepath.Join(ConfigDir(), "config.yaml") }

// prepareConfig makes the folder of the config file at path, and closes it to other
// accounts. The service has the rights of SYSTEM and trusts what is in the folder, so
// prepareConfig first checks who could write there. When that check fails, nothing
// changes.
func prepareConfig(out io.Writer, path string) error {
	if err := checkConfig(path); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	restriction, err := xfs.RestrictDir(dir)
	if err != nil {
		return err
	}
	if restriction.Foreign != "" {
		if _, err = fmt.Fprintf(
			out,
			"Warning: another account owns %s and can change the access to it. Check "+
				"all files in %s, then make the Administrators group their owner.\n",
			restriction.Foreign,
			dir,
		); err != nil {
			return err
		}
	}
	// Another account could add a file until the folder closed.
	return checkConfig(path)
}

// checkConfig returns an error when an account outside xfs.TrustedSIDs owns the folder
// of the config file at path or something directly in it, or can change that file. The
// error says how to go on, for a person who does not use a terminal.
func checkConfig(path string) error {
	trusted, err := xfs.TrustedSIDs()
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err = checkOwner(dir, dir, trusted); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return errors.Skip(err, os.ErrNotExist)
	}
	for _, entry := range entries {
		if err = checkOwner(
			dir,
			filepath.Join(dir, entry.Name()),
			trusted,
		); err != nil {
			return err
		}
	}
	writable, err := xfs.WritableByOthers(path, trusted)
	if err != nil {
		return errors.Skip(err, os.ErrNotExist)
	}
	if !writable {
		return nil
	}
	return errors.Newf(
		"accounts that are not administrators can change %s, so its settings are not "+
			"safe to use. In File Explorer, rename the file, then install again to get "+
			"a new one. Then copy the settings that you trust into the new file",
		path,
	)
}

// checkOwner returns an error when an account outside trusted owns what is at path,
// which is the folder dir or something in it.
func checkOwner(dir, path string, trusted []string) error {
	owner, err := xfs.OwnerSID(path)
	if err != nil {
		return errors.Skip(err, os.ErrNotExist)
	}
	if slices.Contains(trusted, owner.String()) {
		return nil
	}
	return errors.Newf(
		"the account %s owns %s, so the files in %s are not safe to use. In File "+
			"Explorer, rename that folder, then install again. The old folder keeps its "+
			"files. Or, if you trust all files in it, make administrators the owner: "+
			"open its Properties, select Security, then Advanced, change the owner to "+
			`Administrators, select "Replace owner on subcontainers and objects", and `+
			"install again",
		accountName(owner),
		path,
		dir,
	)
}

// accountName returns the name of the account with sid, such as PC\guest, or the text
// of sid when Windows finds no name for it.
func accountName(sid *windows.SID) string {
	account, domain, _, err := sid.LookupAccount("")
	if err != nil {
		return sid.String()
	}
	return domain + `\` + account
}

// Is reports whether Windows started this process as the Core service. The process of
// moveJob is a service too, but it does a command.
func Is() (bool, error) {
	if slices.Equal(os.Args[1:], moveArgs) {
		return false, nil
	}
	return svc.IsWindowsService()
}

// Run runs the Core as a Windows service.
func Run() error {
	return svc.Run(name, scm.Handler{Session: session.Config{
		Path:     ConfigPath(),
		StateDir: installation.StateDir(),
		// After an update, the new Core can fail before it is ready, such as when
		// another program holds the port.
		Starting: core().RestartAfterError,
		Ready: func(ctx context.Context) error {
			err := errors.Combine(core().Configure(), listVersion(version.Get()))
			tool, toolErr := tool()
			if toolErr == nil {
				toolErr = tool.Update(ctx)
			}
			return errors.Combine(err, toolErr)
		},
		GoBack:   findGoBack,
		Resume:   resumeUpdate,
		Describe: describeStatus,
		Restart:  restartFromCore,
		Updater: updaterForClients(
			func(to string, whenIdle bool) (uint32, error) {
				args, err := launch.UpdateArgs(to, whenIdle)
				if err != nil {
					return 0, err
				}
				return detach(args...)
			},
			func() (uint32, error) { return detach(launch.ResumeArgs(false)...) },
		),
	}})
}

// findGoBack returns how an undo of the last update of data can put back its Core.
func findGoBack(ctx context.Context, data string) (*installation.GoBack, error) {
	binary, err := core().Binary()
	if err != nil {
		return nil, err
	}
	return goback.Find(
		ctx,
		installation.Installation{Binary: binary, Data: data},
		func(v string) bool { return !manager.InVersion(v) },
	)
}

func resumeUpdate(context.Context) error {
	_, err := detach(launch.ResumeArgs(true)...)
	return err
}

// detach starts the installed Core with args in a process of its own, because an update
// stops this one. It returns the ID of that process.
func detach(args ...string) (uint32, error) {
	binary, err := core().Binary()
	if err != nil {
		return 0, err
	}
	return scm.Detach(binary, args...)
}

// restartFromCore restarts the service from the process of the Core, which ends before
// the restart does. So a process of its own does it.
func restartFromCore() error {
	// The service can log on as another account.
	if err := requireAdministrator(); err != nil {
		return errors.Wrap(err, "the account of the Core service cannot restart it")
	}
	// The new process refuses too, but the client then gets no error.
	if err := launch.CheckRestart(installation.StateDir(), core()); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	_, err = scm.Detach(exe, "service", "restart")
	return err
}

// moveJob does the move that waits. Windows ends the programs of a person who logs out,
// but not a service.
var moveJob = scm.Job{
	Name:        "SynnaxCoreMove",
	DisplayName: "Synnax Core data move",
	Description: "Moves the data of Synnax Core to another folder, then removes itself",
}

// startMove starts the process that does the move that waits.
func startMove() error {
	binary, err := core().Binary()
	if err != nil {
		return err
	}
	return moveJob.Start(binary, moveArgs...)
}

// resumeMove does the move that waits, in the process of startMove.
func resumeMove(ctx context.Context) error {
	return moveJob.Run(func() error { return move.Run(ctx, moveConfig()) })
}

// requestRestart asks the Core for a restart, and waits until it serves again. It
// writes each step of the start to w.
func requestRestart(ctx context.Context, w io.Writer) error {
	return launch.RequestRestart(ctx, w, core().RequestRestart, launchConfig())
}

// tool returns the management tool beside the binary of the service.
func tool() (manager.Tool, error) {
	binary, err := core().Binary()
	if err != nil {
		return manager.Tool{}, err
	}
	return manager.System(filepath.Dir(binary)), nil
}

// listVersion makes Windows list the installed Core as version v. Only an installer
// does that by itself, and an update or an undo has none. A Core with no installer has
// no entry, and gets none.
func listVersion(v string) (err error) {
	defer func() {
		err = errors.Wrap(err, "failed to change the list of installed programs")
	}()
	entry, err := openListed()
	if err != nil {
		return errors.Skip(err, registry.ErrNotExist)
	}
	defer func() { err = errors.Combine(err, entry.Close()) }()
	return entry.SetStringValue("DisplayVersion", v)
}

// openListed opens the entry of the Core in the list of installed programs, which the
// installer makes. After an update with no installer, a Core from 0.62 still has the
// entry "Synnax". It keeps that name, because the uninstaller on the computer deletes
// no other one.
func openListed() (registry.Key, error) {
	const programs = `Software\Microsoft\Windows\CurrentVersion\Uninstall\`
	// The installer is a 32-bit program.
	const access = registry.SET_VALUE | registry.WOW64_32KEY
	entry, err := registry.OpenKey(
		registry.LOCAL_MACHINE,
		programs+"Synnax Core",
		access,
	)
	if errors.Is(err, registry.ErrNotExist) {
		return registry.OpenKey(registry.LOCAL_MACHINE, programs+"Synnax", access)
	}
	return entry, err
}

// customize adds the flags that only Windows has. The management tool can start each
// command of changes through UAC and get its result.
func customize(group, installCmd *cobra.Command, changes ...*cobra.Command) {
	group.AddCommand(newInterruptCmd())
	installCmd.Flags().Bool(
		flagAutoStart,
		true,
		"Start the service automatically when Windows starts",
	)
	installCmd.Flags().Bool(
		flagDelayedStart,
		false,
		"Delay service start until after Windows startup completes",
	)
	for _, change := range changes {
		execute := change.RunE
		AnswerTool(change, func(c *cobra.Command, args []string, _ io.Reader) error {
			return execute(c, args)
		})
	}
}

// newInterruptCmd returns the command that older.Interrupt starts.
func newInterruptCmd() *cobra.Command {
	return &cobra.Command{
		Use:    older.InterruptCommand + " <process>",
		Short:  "Press Ctrl+C in the window of a Core that a person started by hand",
		Args:   cobra.ExactArgs(1),
		Hidden: true,
		RunE: func(c *cobra.Command, args []string) error {
			c.SilenceUsage, c.SilenceErrors = true, true
			process, err := strconv.ParseUint(args[0], 10, 32)
			if err == nil {
				err = older.InterruptWindow(uint32(process))
			}
			if err != nil {
				c.PrintErrln(err)
			}
			return err
		},
	}
}

// networksNote says what the setting networks does on Windows only.
const networksNote = " Windows Firewall then lets them in."

// firewallRules returns the rules that let other computers reach the program binary.
// The uninstaller removes them by their names when Windows cannot start the program.
func firewallRules(binary string) firewall.Rules {
	return firewall.Rules{Name: "Synnax Core", Program: binary}
}

// firewallSetter returns the function that adds the firewall rules of the Core, or
// removes them, as setting.Config calls it.
func firewallSetter() func(context.Context, bool) (undo func() error, err error) {
	return func(ctx context.Context, open bool) (func() error, error) {
		binary, err := core().Binary()
		if err != nil {
			return nil, err
		}
		return firewallRules(binary).Set(ctx, open)
	}
}

// trustEnvironment sets the ProgramData variable to the folder that Windows has. A user
// can set the variable for each process that Windows starts for them, also for one with
// the rights of an administrator, and that process must not follow it.
func trustEnvironment() error {
	dir, err := windows.KnownFolderPath(
		windows.FOLDERID_ProgramData,
		windows.KF_FLAG_DEFAULT,
	)
	if err != nil {
		return err
	}
	return os.Setenv("ProgramData", dir)
}

func install(ctx context.Context, out io.Writer) error {
	if err := requireAdministrator(); err != nil {
		return err
	}
	exePath, err := os.Executable()
	if err != nil {
		return errors.Wrap(err, "failed to get executable path")
	}
	if exePath, err = filepath.Abs(exePath); err != nil {
		return errors.Wrap(err, "failed to get absolute executable path")
	}
	if err = resolvePaths(); err != nil {
		return errors.Wrap(err, "failed to resolve the service paths")
	}
	if err = WriteConfig(out, ConfigPath()); err != nil {
		return errors.Wrap(err, "failed to write config")
	}
	startType := installation.StartTypeManual
	if viper.GetBool(flagDelayedStart) {
		startType = installation.StartTypeDelayed
	} else if viper.GetBool(flagAutoStart) {
		startType = installation.StartTypeAutomatic
	}
	if err = core().Install(exePath, startType); err != nil {
		return err
	}
	return installTool(ctx, out, manager.System(filepath.Dir(exePath)))
}

// requireAdministrator returns an error for a process without the rights of an
// administrator, which cannot change the service.
func requireAdministrator() error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return errors.New("run this command as an administrator")
	}
	return nil
}

func uninstall(ctx context.Context, out io.Writer) error {
	if err := requireAdministrator(); err != nil {
		return err
	}
	binary, err := core().Binary()
	if errors.Is(err, scm.ErrNotInstalled) {
		// An uninstall that failed can have deleted the service, and Windows forgets
		// the path of the binary with it. That uninstall was a command of the same
		// binary.
		binary, err = os.Executable()
	}
	if err != nil {
		return err
	}
	if err = endMove(ctx); err != nil {
		return err
	}
	return core().Uninstall(
		ctx,
		out,
		installation.Installation{Binary: binary},
		installation.StateDir(),
		func(ctx context.Context) error {
			// A power cut during a move leaves its service.
			return errors.Combine(moveJob.Remove(), firewallRules(binary).Close(ctx))
		},
		manager.System(filepath.Dir(binary)),
	)
}

// FinishUndo makes this computer fit Core version v, which an undo of an update put
// back. A Core from before the management tool keeps none of these up to date: the
// tool, the state folder, and its version in the list of installed programs. So for
// such a version FinishUndo removes the tool and the folder, says so on w first, and
// sets the version. It does nothing without a Core service.
func FinishUndo(ctx context.Context, w io.Writer, v string) error {
	if manager.InVersion(v) {
		return nil
	}
	tool, err := tool()
	if err != nil {
		return errors.Skip(err, scm.ErrNotInstalled)
	}
	if _, err = fmt.Fprintf(
		w,
		"Core %s has no management tool, so this undo removes the tool.\n",
		v,
	); err != nil {
		return err
	}
	return errors.Combine(
		errors.Wrapf(
			tool.Remove(ctx, w),
			"failed to remove the management tool. Fix the cause, then delete %s and "+
				"%s",
			tool.Dir,
			tool.Staging,
		),
		errors.Combine(
			xfs.Remove(xfs.Default, installation.StateDir()),
			listVersion(v),
		),
	)
}

// start starts the Core service. It returns at the launch, before the Core serves.
func start() error { return core().Start() }

// Stop stops the Core service and waits until the Core exits. It does nothing when the
// service is not running.
func Stop() error { return core().Stop() }

func installedBinary() (string, bool, error) {
	binary, err := core().Binary()
	if errors.Is(err, scm.ErrNotInstalled) {
		return "", false, nil
	}
	return binary, err == nil, err
}

func status() (StatusInfo, error) {
	info := StatusInfo{configInfo: readConfigInfo(ConfigPath())}
	if st, err := core().Status(); err == nil {
		info.Installed = true
		info.State = st.State
		info.ProcessID = st.Process
		info.Exit = st.Exit
	} else if !errors.Is(err, scm.ErrNotInstalled) {
		return StatusInfo{}, err
	}
	var err error
	if info.Copies, err = installation.FindCopies(StateDir()); err != nil {
		return StatusInfo{}, err
	}
	if err = info.readState(StateDir()); err != nil {
		return StatusInfo{}, err
	}
	return info, nil
}
