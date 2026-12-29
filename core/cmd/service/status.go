// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows || darwin

package service

import (
	"cmp"
	"io/fs"
	"os"
	"time"

	"github.com/samber/lo"
	"github.com/spf13/cobra"
	"github.com/synnaxlabs/synnax/cmd/service/internal/launch"
	"github.com/synnaxlabs/synnax/pkg/installation"
	certificate "github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
)

// StatusInfo is the state and the configuration of the service.
type StatusInfo struct {
	// Installed is true when the operating system has the service.
	Installed bool
	// State is the state of the service in the operating system, such as "Running".
	State string
	// ProcessID is the ID of the process of the Core, or 0 when it does not run.
	ProcessID uint32
	// Exit says how the last process of the Core ended, or is empty when the operating
	// system does not tell.
	Exit string
	// Core is the last state that the Core wrote. It is nil when there is none, and
	// when the service runs another process than the one that wrote it.
	Core *installation.State
	// Move is the last move of the data, or nil when there is none.
	Move *installation.Move
	// Moving is whether a process does Move now.
	Moving bool
	// CoreError is the error from reading Core, Update, or Move, if any. Another
	// version of the Core can have written them.
	CoreError error
	// Hold is the hold of an administrator, or nil when there is none.
	Hold *installation.Hold
	// Update is the last update that `synnax update` wrote, or nil when there is none.
	Update *installation.Update
	// Copies are the paths of the copies that each user can read. They are empty where
	// the Core makes none.
	Copies installation.CopyPaths
	configInfo
}

// readableConfig returns what the config file sets. For a user who cannot read that
// file, it reads the copy.
func (i *StatusInfo) readableConfig() configInfo {
	if i.Copies.Config == "" || !errors.Is(i.ConfigError, fs.ErrPermission) {
		return i.configInfo
	}
	config := readConfigInfo(i.Copies.Config)
	if config.ConfigError != nil {
		return i.configInfo
	}
	config.ConfigPath = i.ConfigPath
	return config
}

// readState sets the fields that come from the state folder dir. The caller sets
// ProcessID first.
func (i *StatusInfo) readState(dir string) (err error) {
	if i.Hold, err = launch.Held(dir, core()); err != nil {
		return err
	}
	var updateErr, moveErr, liveErr error
	i.Core, i.CoreError = installation.ReadState(dir)
	i.Update, updateErr = installation.ReadUpdate(dir)
	if i.Move, moveErr = installation.ReadMove(dir); i.Move != nil {
		i.Moving, liveErr = i.Move.Live()
	}
	i.CoreError = errors.Join(i.CoreError, updateErr, moveErr, liveErr)
	if i.Core == nil || i.ProcessID == 0 {
		return nil
	}
	live, err := i.Core.Live()
	i.CoreError = errors.Combine(i.CoreError, err)
	if !live || i.Core.Process != i.ProcessID {
		i.Core = nil
	}
	return nil
}

// FormatStatus prints the status of the service.
func FormatStatus(c *cobra.Command, info StatusInfo) {
	c.Printf("Service: %s\n", name)
	c.Printf("Version: %s\n", version.Get())
	switch {
	case !info.Installed:
		c.Println("Status:  Not installed")
	case info.ProcessID > 0:
		c.Printf("Status:  %s (PID: %d)\n", info.State, info.ProcessID)
	default:
		c.Printf("Status:  %s\n", info.State)
	}
	if info.Exit != "" {
		c.Printf("Exit:    %s\n", info.Exit)
	}
	if info.Installed {
		formatHold(c, info.Hold)
		formatUpdate(c, info.Update)
		formatMove(c, info)
		if info.CoreError != nil {
			c.Printf("Details: Not available: %v\n", info.CoreError)
		} else if info.Core != nil {
			formatCore(c, *info.Core, info.ProcessID > 0)
		}
	}
	formatConfig(c, info.readableConfig())
	// The last errors help to find why the Core does not run.
	if info.Installed && info.ProcessID == 0 {
		lines, err := readRecentLogs(cmp.Or(info.Copies.Log, info.LogFile), 10)
		if err == nil && len(lines) > 0 {
			c.Println()
			c.Println("Recent warnings/errors:")
			for _, line := range lines {
				c.Printf("  %s\n", line)
			}
		}
	}
}

func formatHold(c *cobra.Command, hold *installation.Hold) {
	if hold == nil {
		return
	}
	c.Printf(
		"Hold:    %s stopped the Core on %s. Only an administrator can start it.\n",
		hold.User,
		formatTime(hold.Created),
	)
}

// formatUpdate prints an update that waits. Every other update tells its result itself.
func formatUpdate(c *cobra.Command, update *installation.Update) {
	if update == nil || update.Phase != installation.UpdatePhaseWaiting ||
		update.To == nil {
		return
	}
	c.Printf(
		"Update:  Core %s waits until nothing records. `synnax update cancel` ends "+
			"the wait.\n",
		installation.Printable(*update.To),
	)
}

// formatMove prints a move of the data that goes on or that failed, and where the old
// folder is after one that is done.
func formatMove(c *cobra.Command, info StatusInfo) {
	move := info.Move
	if move == nil {
		return
	}
	stopped := !move.Ended() && !info.Moving
	switch {
	case move.Phase == installation.MovePhaseDone,
		// The process of the move ended after the Core got the new folder.
		stopped && info.readableConfig().DataDir == move.To:
		text := "Move:    The data moved to %s. Delete the old folder %s when you no " +
			"longer need it.\n"
		if move.Older {
			text = "Move:    The Core has the data of an older Core, in %s. The data " +
				"that it had before is in %s.\n"
		}
		// A person who deleted the old folder does not need its path.
		if _, err := os.Lstat(move.From); err == nil {
			c.Printf(text, move.To, move.From)
		}
	case move.Phase == installation.MovePhaseFailed && move.Error == nil:
		c.Println(
			"Move:    An administrator canceled the copy of the data of an older Core.",
		)
	case move.Phase == installation.MovePhaseFailed:
		text := "Move:    The data did not move to %s: %s\n"
		if move.Older {
			text = "Move:    The data of an older Core did not get to %s: %s\n"
		}
		c.Printf(text, move.To, installation.Printable(*move.Error))
	case stopped:
		c.Printf("Move:    The move of the data to %s did not end.\n", move.To)
	case move.Phase == installation.MovePhaseSwitching:
		c.Printf("Move:    The Core changes to the data in %s.\n", move.To)
	case move.Total == 0:
		c.Printf("Move:    Getting ready to copy the data to %s.\n", move.To)
	default:
		c.Printf(
			"Move:    Copied %s of %s to %s. `synnax service move --cancel` ends it.\n",
			move.Copied, move.Total, move.To,
		)
	}
}

// formatCore prints what the Core wrote about itself. running is whether it still runs.
func formatCore(c *cobra.Command, core installation.State, running bool) {
	switch {
	case !running && (core.Phase == installation.PhaseStarting ||
		core.Phase == installation.PhaseRunning):
		c.Printf("Stopped: By itself, after %s\n", formatTime(core.Updated))
	case !running:
		c.Printf("Stopped: %s\n", formatTime(core.Updated))
	case core.Phase == installation.PhaseStarting:
		c.Printf("Step:    %s\n", launch.StepText(core.Step))
	}
	if core.Cause != nil {
		c.Printf("Cause:   %s\n", installation.Printable(core.Cause.Base().Message))
	}
	if !running {
		return
	}
	for _, address := range core.Addresses {
		encrypted := "not encrypted"
		if address.Secure {
			encrypted = "encrypted"
		}
		hostPort := net.HostPort(
			net.Address{
				Host: lo.FromPtrOr(address.NetworkHost, address.Host),
				Port: &address.Port,
			},
			0,
		)
		c.Printf("Address: %s (%s)\n", hostPort, encrypted)
	}
	formatAuthority(c, core.Ca)
	if core.Phase == installation.PhaseRunning {
		formatActivities(c, core)
	}
}

// formatActivities prints what the Core records, and whether it saves that.
func formatActivities(c *cobra.Command, core installation.State) {
	title := "Recording:"
	if core.DiskFull {
		title = "Not saved:"
		c.Printf(
			"Disk:    Full. Data is not being saved. Free space on the disk that holds "+
				"%s.\n",
			core.Data,
		)
	}
	if len(core.Activities) == 0 {
		c.Println("Recording: Nothing")
		return
	}
	c.Println(title)
	for _, activity := range core.Activities {
		kind := "Client"
		if activity.Type() == installation.TaskActivityType {
			kind = "Task  "
		}
		c.Printf("  %s  %s\n", kind, installation.Printable(activity.Base().Name))
	}
}

// formatAuthority prints the code of the certificate authority, and what is wrong with
// its dates.
func formatAuthority(c *cobra.Command, ca *installation.Authority) {
	if ca == nil {
		return
	}
	code, err := certificate.Code(ca.Fingerprint)
	if err != nil {
		code = "Not available: " + err.Error()
	}
	c.Printf("Certificate code: %s\n", code)
	if warning := ca.Warning(time.Now()); warning != "" {
		c.Println("Warning: " + warning)
	}
}

func formatTime(t telem.TimeStamp) string {
	return t.Time().Local().Format(time.DateTime)
}
