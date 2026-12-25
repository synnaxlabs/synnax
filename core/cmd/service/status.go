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
	"io/fs"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/synnax/cmd/cert"
	cmdinst "github.com/synnaxlabs/synnax/cmd/instrumentation"
	"github.com/synnaxlabs/synnax/cmd/service/internal/launch"
	cmdstart "github.com/synnaxlabs/synnax/cmd/start"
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
	// CoreError is the error from reading Core or Update, if any. Another version of
	// the Core can have written them.
	CoreError error
	// Hold is the hold of an administrator, or nil when there is none.
	Hold *installation.Hold
	// Update is the last update that `synnax update` wrote, or nil when there is none.
	Update *installation.Update
	// ConfigPath is the path of the config file of the service.
	ConfigPath string
	// DataDir is the data directory in the config file.
	DataDir string
	// LogFile is the log file in the config file.
	LogFile string
	// CertsDir is the certificate directory in the config file.
	CertsDir string
	// Listen is the listen address in the config file.
	Listen string
	// Insecure is true when the config file turns off TLS.
	Insecure bool
	// ConfigError is the error from reading the config file, if any.
	ConfigError error
}

// readFiles sets the fields that come from the config file and the state folder dir.
// The caller sets ConfigPath and ProcessID first.
func (i *StatusInfo) readFiles(dir string) (err error) {
	v := viper.New()
	v.SetConfigFile(i.ConfigPath)
	if i.ConfigError = cmdstart.ReadConfigFile(v); i.ConfigError == nil {
		i.DataDir = v.GetString(cmdstart.FlagData)
		i.LogFile = v.GetString(cmdinst.FlagLogFilePath)
		i.CertsDir = v.GetString(cert.FlagCertsDir)
		i.Listen = listenAddress(v)
		i.Insecure = v.GetBool(cmdstart.FlagInsecure)
	}
	if i.Hold, err = launch.Held(dir, core()); err != nil {
		return err
	}
	var updateErr error
	i.Core, i.CoreError = installation.ReadState(dir)
	i.Update, updateErr = installation.ReadUpdate(dir)
	i.CoreError = errors.Combine(i.CoreError, updateErr)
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
		if info.CoreError != nil {
			c.Printf("Details: Not available: %v\n", info.CoreError)
		} else if info.Core != nil {
			formatCore(c, *info.Core, info.ProcessID > 0)
		}
	}
	formatConfig(c, info)
	// The last errors help to find why the Core does not run.
	if info.Installed && info.ProcessID == 0 && info.LogFile != "" {
		lines, err := readRecentLogs(info.LogFile, 10)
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
			net.Address{Host: address.Host, Port: &address.Port},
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

// formatAuthority prints the code of the certificate authority, and what to do when it
// ends soon.
func formatAuthority(c *cobra.Command, ca *installation.Authority) {
	if ca == nil {
		return
	}
	code, err := certificate.Code(ca.Fingerprint)
	if err != nil {
		code = "Not available: " + err.Error()
	}
	c.Printf("Certificate code: %s\n", code)
	now := time.Now()
	if !ca.EndsSoon(now) {
		return
	}
	text := "ends on %s. After that, no client can connect with TLS"
	if now.After(ca.Expires.Time()) {
		text = "ended on %s, so no client can connect with TLS"
	}
	c.Printf(
		"Warning: The CA certificate "+text+". To make a new one, stop the Core, "+
			"delete ca.crt and ca.key in the certificate folder, and start the Core. "+
			"Then trust the new certificate on each computer.\n",
		ca.Expires.Time().Local().Format(time.DateOnly),
	)
}

func formatConfig(c *cobra.Command, info StatusInfo) {
	c.Println()
	c.Println("Configuration:")
	c.Printf("  Config file:  %s\n", info.ConfigPath)
	switch {
	case errors.Is(info.ConfigError, fs.ErrPermission):
		c.Println("  (Only an administrator can read it)")
	case errors.Is(info.ConfigError, fs.ErrNotExist):
		c.Println("  (No config file found)")
	case info.ConfigError != nil:
		c.Printf("  (Error reading config: %v)\n", info.ConfigError)
	case info.DataDir == "" && info.LogFile == "":
		c.Println("  (No settings found)")
	default:
		if info.DataDir != "" {
			c.Printf("  Data dir:     %s\n", info.DataDir)
		}
		if info.LogFile != "" {
			c.Printf("  Log file:     %s\n", info.LogFile)
		}
		if info.CertsDir != "" {
			c.Printf("  Certs dir:    %s\n", info.CertsDir)
		}
		if info.Listen != "" {
			c.Printf("  Listen:       %s\n", info.Listen)
		}
		c.Printf("  Insecure:     %t\n", info.Insecure)
	}
}

func formatTime(t telem.TimeStamp) string {
	return t.Time().Local().Format(time.DateTime)
}
