// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package launch starts the Core service and waits until the Core serves, and blocks
// its start with a hold. It works on the state folder of the service, and reaches the
// service manager of the operating system through a Gate and the fields of a Config.
package launch

import (
	"fmt"
	"io"
	"os"
	"os/user"
	"time"

	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// Gate turns the start of the service off and on in the operating system.
type Gate interface {
	// Off reports whether the start of the service is off. It returns false when the
	// service is not installed.
	Off() (bool, error)
	// StartType returns when the operating system starts the service, or
	// installation.StartTypeManual when its start is off.
	StartType() (installation.StartType, error)
	// TurnOff blocks each start of the service. It does not stop the service.
	TurnOff() error
	// TurnOn ends TurnOff, and sets when the operating system starts the service.
	TurnOn(startType installation.StartType) error
}

// Held returns the hold of an administrator, or nil when there is none. The start that
// is off makes the hold, and the record in the state folder dir only tells who turned
// it off and when. So a record that could not be removed does not count.
func Held(dir string, g Gate) (*installation.Hold, error) {
	off, err := g.Off()
	if err != nil || !off {
		return nil, err
	}
	return installation.ReadHold(dir)
}

// Hold blocks each start of the service until Launch or Relaunch ends the hold, and
// records in the state folder dir that the given administrator did it. It keeps the
// record of a hold that exists. The caller stops the service after it.
func Hold(dir, administrator string, g Gate) error {
	held, err := Held(dir, g)
	if err != nil {
		return err
	}
	if held != nil {
		return g.TurnOff()
	}
	startType, err := g.StartType()
	if err != nil {
		return err
	}
	if err = installation.WriteHold(dir, installation.Hold{
		User:      administrator,
		Created:   telem.NewTimeStamp(time.Now()),
		StartType: startType,
	}); err != nil {
		return err
	}
	if err = g.TurnOff(); err != nil {
		return errors.Combine(err, installation.RemoveHold(dir))
	}
	return nil
}

var errDisabled = errors.New(
	"the Core service is disabled, but not by `synnax service stop --hold`. An " +
		"administrator can set its startup type to Automatic in the Services " +
		"program of Windows. Then start the Core again",
)

// endHold ends the hold in the state folder dir and lets the service start again. It
// does nothing when the start is on. When the record of the hold stays but the start is
// on, endHold only writes a warning to w.
func endHold(w io.Writer, dir string, g Gate) error {
	off, err := g.Off()
	if err != nil || !off {
		return err
	}
	held, err := installation.ReadHold(dir)
	if err != nil {
		return err
	}
	if held == nil {
		return errDisabled
	}
	if err = g.TurnOn(held.StartType); err != nil {
		return err
	}
	recordErr := installation.RemoveHold(dir)
	if recordErr == nil {
		return nil
	}
	if off, err = g.Off(); err != nil || off {
		return errors.Combine(recordErr, err)
	}
	_, err = fmt.Fprintf(
		w,
		"Warning: the hold ended, but its record is still there: %v\n",
		recordErr,
	)
	return err
}

// CheckHold returns an error that names the administrator while there is a hold.
func CheckHold(dir string, g Gate) error {
	held, err := Held(dir, g)
	if err != nil || held == nil {
		return err
	}
	return holdError(*held)
}

// CheckStart returns why the operating system does not start the service now: the error
// of CheckHold, or that someone disabled the service with another program.
func CheckStart(dir string, g Gate) error {
	off, err := g.Off()
	if err != nil || !off {
		return err
	}
	held, err := installation.ReadHold(dir)
	if err != nil {
		return err
	}
	if held == nil {
		return errDisabled
	}
	return holdError(*held)
}

// CheckRestart returns why the service must not stop and start now: the error of
// CheckStart, that an update or an undo changes the version of the Core, or that a move
// copies its data.
func CheckRestart(dir string, g Gate) error {
	if err := CheckStart(dir, g); err != nil {
		return err
	}
	return checkUnchanged(dir)
}

// CheckRelaunch is CheckRestart for an administrator, who can end a hold. It returns
// the hold for Relaunch to end, or nil when there is none.
func CheckRelaunch(dir string, g Gate) (*installation.Hold, error) {
	held, err := Held(dir, g)
	if err != nil {
		return nil, err
	}
	if held == nil {
		return nil, CheckRestart(dir, g)
	}
	if err = checkUnchanged(dir); err != nil {
		return nil, err
	}
	return held, nil
}

func checkUnchanged(dir string) error {
	if err := installation.CheckUpdate(dir); err != nil {
		return err
	}
	return installation.CheckMove(dir)
}

func holdError(held installation.Hold) error {
	return errors.Newf(
		"%s stopped the Core on %s and blocks its start. Run `synnax service start` as "+
			"an administrator to start it",
		held.User,
		held.Created.Time().Local().Format(time.DateTime),
	)
}

// Administrator returns the name of the person who runs the command, also under sudo.
func Administrator() (string, error) {
	if name := os.Getenv("SUDO_USER"); name != "" && os.Geteuid() == 0 {
		return name, nil
	}
	u, err := user.Current()
	if err != nil {
		return "", errors.Wrap(err, "failed to read the name of the user")
	}
	return u.Username, nil
}
