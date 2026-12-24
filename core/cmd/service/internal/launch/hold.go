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
	"os"
	"os/user"
	"time"

	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// Gate turns the start of the service off and on in the operating system.
type Gate interface {
	// StartType returns when the operating system starts the service, or
	// installation.StartTypeManual when its start is off.
	StartType() (installation.StartType, error)
	// TurnOff blocks each start of the service. It does not stop the service.
	TurnOff() error
	// TurnOn ends TurnOff, and sets when the operating system starts the service.
	TurnOn(startType installation.StartType) error
}

// Hold blocks each start of the service until Launch ends the hold, and records in the
// state folder dir that the person who runs the command did it. It keeps the record of
// a hold that exists. The caller stops the service after it.
func Hold(dir string, g Gate) error {
	name, err := administrator()
	if err != nil {
		return err
	}
	return HoldAs(dir, name, g)
}

// HoldAs is Hold for the administrator with the given name.
func HoldAs(dir, name string, g Gate) error {
	held, err := installation.ReadHold(dir)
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
		User:      name,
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

// endHold removes the hold in the state folder dir and lets the service start again. It
// does nothing when there is no hold.
func endHold(dir string, g Gate) error {
	held, err := installation.ReadHold(dir)
	if err != nil || held == nil {
		return err
	}
	if err = g.TurnOn(held.StartType); err != nil {
		return err
	}
	return installation.RemoveHold(dir)
}

// CheckHold returns an error that names the administrator while the state folder dir
// has a hold.
func CheckHold(dir string) error {
	held, err := installation.ReadHold(dir)
	if err != nil || held == nil {
		return err
	}
	return errors.Newf(
		"%s stopped the Core on %s and blocks its start. Run `synnax service start` as "+
			"an administrator to start it",
		held.User,
		held.Created.Time().Local().Format(time.DateTime),
	)
}

// administrator returns the name of the person who runs the command, also under sudo.
func administrator() (string, error) {
	if name := os.Getenv("SUDO_USER"); name != "" && os.Geteuid() == 0 {
		return name, nil
	}
	u, err := user.Current()
	if err != nil {
		return "", errors.Wrap(err, "failed to read the name of the user")
	}
	return u.Username, nil
}
