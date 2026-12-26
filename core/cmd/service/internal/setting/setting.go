// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package setting changes the settings of the Core that a user can change without an
// editor, in the config file of the service.
package setting

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"

	"github.com/samber/lo"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/alamos"
	cmdcert "github.com/synnaxlabs/synnax/cmd/cert"
	"github.com/synnaxlabs/synnax/cmd/listener"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/security/cert/auto"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

const (
	// portName is the name of the setting that holds the port of the Core.
	portName = "port"
	// encryptionName is the name of the setting that turns on TLS.
	encryptionName = "encryption"
	// otherComputersName is the name of the setting that lets other computers connect.
	otherComputersName = "other-computers"
	// consoleUpdatesName is the name of the setting that lets an administrator update
	// the Core from the Console.
	consoleUpdatesName = installation.ConsoleUpdatesKey

	on  = "on"
	off = "off"
)

// Change is a new value for one setting.
type Change struct {
	name, value string
	// edit makes the change in f, and returns the value that the setting had.
	edit func(ctx context.Context, f *file) (string, error)
}

// Parse returns the change of the setting name to value. It returns an error that wraps
// validate.ErrValidation for another name, and for a value that the setting cannot
// have. The error does not repeat the name or the value.
func Parse(name, value string) (Change, error) {
	switch name {
	case portName:
		port, err := strconv.ParseUint(value, 10, 16)
		if err != nil || port == 0 {
			return Change{}, invalid("a port is a number from 1 to 65535")
		}
		return Change{
			name:  portName,
			value: format(uint16(port)),
			edit:  setPort(uint16(port)),
		}, nil
	case encryptionName:
		return parseSwitch(encryptionName, value, setEncryption)
	case otherComputersName:
		return parseSwitch(otherComputersName, value, setOtherComputers)
	case consoleUpdatesName:
		return parseSwitch(consoleUpdatesName, value, setConsoleUpdates)
	default:
		return Change{}, invalid(
			"the setting is not known. The settings are " + portName + ", " +
				encryptionName + ", " + otherComputersName + ", and " +
				consoleUpdatesName,
		)
	}
}

func parseSwitch(
	name, value string,
	set func(bool) func(context.Context, *file) (string, error),
) (Change, error) {
	if value != on && value != off {
		return Change{}, invalid(name + " is " + on + " or " + off)
	}
	return Change{name: name, value: value, edit: set(value == on)}, nil
}

// Restarts reports whether the Core needs a restart to use the change. The Core reads
// the setting console-updates again for each request.
func (c Change) Restarts() bool { return c.name != consoleUpdatesName }

func switchValue(isOn bool) string {
	if isOn {
		return on
	}
	return off
}

func invalid(message string) error {
	return errors.Mark(errors.New(message), validate.ErrValidation)
}

// Config is how a Change reaches the Core.
type Config struct {
	// Path is the path of the config file.
	//
	// [REQUIRED]
	Path string
	// OpenFirewall lets other computers reach the Core through the firewall of this
	// computer, or ends that. The function that it returns puts the firewall back as it
	// was.
	//
	// [OPTIONAL] - Defaults to no change of a firewall.
	OpenFirewall func(ctx context.Context, open bool) (undo func() error, err error)
	// Save replaces the config file with data.
	//
	// [REQUIRED]
	Save func(data []byte) error
	// Restart restarts the Core, and returns nil once it serves.
	//
	// [REQUIRED]
	Restart func() error
	// Follow waits until a Core that serves shows its config file again, after a change
	// with no restart.
	//
	// [REQUIRED]
	Follow func()
}

// Apply saves the change and restarts the Core with it, unless Restarts is false. It
// changes nothing when the Core cannot use the new value. When the Core does not start
// with the new value, Apply puts the old file back, restarts the Core with that, and
// returns an error.
//
// When other computers can connect already, Apply still opens the firewall for them,
// without a restart. A Core from before 0.63 did not do that.
func (c Change) Apply(ctx context.Context, cfg Config) error {
	old, err := os.ReadFile(filepath.Clean(cfg.Path))
	if err != nil {
		return err
	}
	f, err := parse(old)
	if err != nil {
		return errors.Wrapf(err, "failed to read %s", cfg.Path)
	}
	before, err := c.edit(ctx, f)
	if err != nil {
		return errors.Wrapf(
			err,
			"failed to change the setting %s in %s",
			c.name,
			cfg.Path,
		)
	}
	if before == c.value {
		return c.applyAgain(ctx, cfg)
	}
	data, err := f.bytes()
	if err != nil {
		return errors.Wrapf(
			err,
			"failed to change the setting %s in %s",
			c.name,
			cfg.Path,
		)
	}
	if c.name == encryptionName && c.value == on {
		if err = certify(data); err != nil {
			return errors.Wrap(err, "failed to make the certificates")
		}
	}
	closeFirewall, err := c.openFirewall(ctx, cfg)
	if err != nil {
		return err
	}
	if err = cfg.Save(data); err != nil {
		return errors.Combine(
			errors.Wrapf(err, "failed to save %s %s", c.name, c.value),
			closeFirewall(),
		)
	}
	if !c.Restarts() {
		cfg.Follow()
		return nil
	}
	if err = cfg.Restart(); err == nil {
		return nil
	}
	return errors.Combine(c.goBack(cfg, before, old, err), closeFirewall())
}

// applyAgain handles a change to the value that the setting has.
func (c Change) applyAgain(ctx context.Context, cfg Config) error {
	if c.name == otherComputersName && c.value == on && cfg.OpenFirewall != nil {
		_, err := cfg.OpenFirewall(ctx, true)
		return errors.Wrap(err, "failed to open the firewall")
	}
	return invalid("the Core has " + c.name + " " + c.value + " already")
}

// openFirewall makes the firewall fit the change, and returns how to put it back.
func (c Change) openFirewall(ctx context.Context, cfg Config) (func() error, error) {
	if c.name != otherComputersName || cfg.OpenFirewall == nil {
		return func() error { return nil }, nil
	}
	undo, err := cfg.OpenFirewall(ctx, c.value == on)
	if err != nil {
		return nil, errors.Wrap(err, "failed to change the firewall")
	}
	return func() error {
		return errors.Wrap(undo(), "failed to put the firewall back")
	}, nil
}

// goBack puts the content old of the config file back after the restart with the change
// failed with cause, and returns an error that says what the Core has now.
func (c Change) goBack(cfg Config, before string, old []byte, cause error) error {
	err := errors.Wrapf(cause, "the restart with %s %s failed", c.name, c.value)
	if saveErr := cfg.Save(old); saveErr != nil {
		return errors.Wrapf(
			err,
			"failed to put %s %s back in %s: %s. Before that",
			c.name,
			before,
			cfg.Path,
			saveErr.Error(),
		)
	}
	if backErr := cfg.Restart(); backErr != nil {
		return errors.Wrapf(
			err,
			"%s %s is back, but the Core does not start with it: %s. Before that",
			c.name,
			before,
			backErr.Error(),
		)
	}
	return errors.Wrapf(err, "the Core has %s %s again", c.name, before)
}

// certify makes the CA and the node certificate of the Core with the config data, where
// they are missing. A Core from before 0.63 does not start without them, and an undo of
// an update can put one back. The files that exist can belong to the operator, so
// certify never changes one.
func certify(data []byte) error {
	v, err := readConfig(data)
	if err != nil {
		return err
	}
	cfg := cmdcert.BuildCertFactoryConfig(v, alamos.Instrumentation{}, "localhost")
	if err = cmdcert.CheckDir(cfg.LoaderConfig); err != nil {
		return err
	}
	factory, err := cert.NewFactory(cfg)
	if err != nil {
		return err
	}
	listeners, err := listener.Parse(v)
	if err != nil {
		return err
	}
	// Only a certificate that the Core makes needs the key of the CA.
	signs := lo.SomeBy(listeners, func(c listener.Config) bool {
		return c.Cert.Source == auto.SourceType
	})
	if _, err = factory.Loader.LoadNodeTLS(); err == nil && !signs {
		return nil
	}
	return factory.CreateMissing()
}

func readConfig(data []byte) (*viper.Viper, error) {
	v := viper.New()
	v.SetConfigType("yaml")
	return v, v.ReadConfig(bytes.NewReader(data))
}
