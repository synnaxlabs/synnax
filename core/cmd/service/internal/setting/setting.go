// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package setting reads and changes the settings of the Core that a user can change
// without an editor, in the config file of the service.
package setting

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/samber/lo"
	"github.com/spf13/viper"
	"github.com/synnaxlabs/alamos"
	cmdcert "github.com/synnaxlabs/synnax/cmd/cert"
	"github.com/synnaxlabs/synnax/cmd/instrumentation"
	"github.com/synnaxlabs/synnax/cmd/listener"
	"github.com/synnaxlabs/synnax/cmd/start"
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
	// networksName is the name of the setting that says which computers can connect.
	networksName = "networks"
	// reserveName is the name of the setting that holds the free space, in megabytes,
	// at which the Core stops saving.
	reserveName = start.FlagDiskReserve
	// compressionName is the name of the setting that compresses stored telemetry.
	compressionName = "compression"
	// rateName is the name of the setting that holds the most megabytes a second that
	// the background work on stored telemetry reads.
	rateName = start.FlagBackgroundDiskRate
	// driverName is the name of the setting that starts the built-in Driver.
	driverName = "driver"
	// verboseName is the name of the setting that writes more to the log.
	verboseName = instrumentation.FlagVerbose
	// consoleUpdatesName is the name of the setting that lets an administrator update
	// the Core from the Console.
	consoleUpdatesName = installation.ConsoleUpdatesKey

	on  = "on"
	off = "off"

	// noNetworks lets only programs on this computer connect.
	noNetworks = "none"
	// allNetworks lets each computer connect.
	allNetworks = "all"

	// defaultNumber lets the Core pick the number of a setting.
	defaultNumber = "default"
)

// Changes are new values for one or more settings.
type Changes []change

type change struct {
	name, value string
	// before is the value that the setting had.
	before string
	// edit makes the change in f, and returns the value that the setting had.
	edit func(f *file) (string, error)
}

func (c change) isTo(name, value string) bool {
	return c.name == name && c.value == value
}

// Parse returns the changes in words, which hold the name of each setting before its
// new value. It returns an error that wraps validate.ErrValidation for no words, a name
// with no value, an unknown name, a name that is there twice, and a value that the
// setting cannot have. The error repeats no word that is not the name of a setting.
func Parse(words []string) (Changes, error) {
	if len(words) == 0 {
		return nil, validate.Errorf("no setting is given")
	}
	if len(words)%2 != 0 {
		return nil, validate.Errorf("a setting has no value")
	}
	changes := make(Changes, 0, len(words)/2)
	for pair := range slices.Chunk(words, 2) {
		c, err := parseChange(pair[0], pair[1])
		if err != nil {
			return nil, err
		}
		if changes.has(c.name) {
			return nil, validate.Errorf("the setting %s is there twice", c.name)
		}
		changes = append(changes, c)
	}
	return changes, nil
}

func (c Changes) has(name string) bool {
	return slices.ContainsFunc(c, func(c change) bool { return c.name == name })
}

// String returns the name and the new value of each setting.
func (c Changes) String() string {
	return c.describe(func(c change) string { return c.value })
}

func (c Changes) describe(value func(change) string) string {
	return strings.Join(lo.Map(c, func(c change, _ int) string {
		return c.name + " " + value(c)
	}), ", ")
}

// Restarts reports whether the Core needs a restart to use the changes. The Core reads
// the setting console-updates again for each request.
func (c Changes) Restarts() bool {
	return slices.ContainsFunc(c, func(c change) bool {
		return c.name != consoleUpdatesName
	})
}

func parseChange(name, value string) (change, error) {
	switch name {
	case portName:
		port, err := strconv.ParseUint(value, 10, 16)
		if err != nil || port == 0 {
			return change{}, validate.Errorf("a port is a number from 1 to 65535")
		}
		if isBlocked(port) {
			return change{}, validate.Errorf(
				"web browsers block port %d, so the Console cannot connect to it. "+
					"Use another port, such as 9090",
				port,
			)
		}
		return change{
			name:  portName,
			value: format(uint16(port)),
			edit:  setPort(uint16(port)),
		}, nil
	case encryptionName:
		return parseSwitch(encryptionName, value, setEncryption)
	case networksName:
		return parseNetworks(value)
	case reserveName:
		return parseMegabytes(reserveName, value, 0)
	case compressionName:
		return parseSwitch(compressionName, value, func(isOn bool) editor {
			return setInverted(start.FlagNoCompression, isOn)
		})
	case rateName:
		return parseMegabytes(rateName, value, 1)
	case driverName:
		return parseSwitch(driverName, value, func(isOn bool) editor {
			return setInverted(start.FlagNoDriver, isOn)
		})
	case verboseName:
		return parseSwitch(verboseName, value, setVerbose)
	case consoleUpdatesName:
		return parseSwitch(consoleUpdatesName, value, setConsoleUpdates)
	default:
		return change{}, validate.Errorf(
			"the setting is not known. The settings are %s",
			strings.Join([]string{
				portName, encryptionName, networksName, reserveName, compressionName,
				rateName, driverName, verboseName, "and " + consoleUpdatesName,
			}, ", "),
		)
	}
}

// isBlocked reports whether web browsers refuse to connect to the port. The Console
// runs
// in the engine of one. The ports are the bad ports of the Fetch standard.
func isBlocked(port uint64) bool {
	switch port {
	case 1, 7, 9, 11, 13, 15, 17, 19, 20, 21, 22, 23, 25, 37, 42, 43, 53, 69, 77, 79,
		87, 95, 101, 102, 103, 104, 109, 110, 111, 113, 115, 117, 119, 123, 135, 137,
		139, 143, 161, 179, 389, 427, 465, 512, 513, 514, 515, 526, 530, 531, 532, 540,
		548, 554, 556, 563, 587, 601, 636, 989, 990, 993, 995, 1719, 1720, 1723, 2049,
		3659, 4045, 4190, 5060, 5061, 6000, 6566, 6665, 6666, 6667, 6668, 6669, 6679,
		6697, 10080:
		return true
	default:
		return false
	}
}

func parseSwitch(name, value string, set func(isOn bool) editor) (change, error) {
	if value != on && value != off {
		return change{}, validate.Errorf("%s is %s or %s", name, on, off)
	}
	return change{name: name, value: value, edit: set(value == on)}, nil
}

func parseNetworks(value string) (change, error) {
	if value != noNetworks && value != allNetworks {
		network, err := listener.ParseNetwork(value)
		if err != nil {
			return change{}, validate.Errorf(
				networksName + " is " + noNetworks + ", " + allNetworks +
					", or one network such as 192.168.1.0/24",
			)
		}
		value = network.String()
	}
	return change{name: networksName, value: value, edit: setNetworks(value)}, nil
}

// parseMegabytes returns the change of name, a key of the config file, to value: a
// number of megabytes that is least or more, or defaultNumber.
func parseMegabytes(name, value string, least uint64) (change, error) {
	if value != defaultNumber {
		// 32 bits keep the number of bytes in the range of a telem.Size.
		size, err := strconv.ParseUint(value, 10, 32)
		if err != nil || size < least {
			return change{}, validate.Errorf(
				"%s is a number of megabytes from %d, or %s",
				name,
				least,
				defaultNumber,
			)
		}
		value = strconv.FormatUint(size, 10)
	}
	return change{name: name, value: value, edit: setNumber(name, value)}, nil
}

func switchValue(isOn bool) string {
	if isOn {
		return on
	}
	return off
}

// Config is how Changes reach the Core.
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
	Follow func() error
}

// Apply saves the changes together and restarts the Core with them once, unless
// Restarts is false. It leaves out each setting that has its new value already, and
// changes nothing when the Core cannot use one of the others. When the Core does not
// start with the new values, Apply puts the old file back, restarts the Core with that,
// and returns an error.
//
// When other computers can connect already, a change of networks to that value still
// opens the firewall for them, without a restart. A Core from before 0.63 did not do
// that.
func (c Changes) Apply(ctx context.Context, cfg Config) error {
	old, err := os.ReadFile(filepath.Clean(cfg.Path))
	if err != nil {
		return err
	}
	f, err := parse(old)
	if err != nil {
		return errors.Wrapf(err, "failed to read %s", cfg.Path)
	}
	news, err := c.edit(f)
	if err != nil {
		return errors.Wrapf(err, "failed to change %s", cfg.Path)
	}
	if len(news) == 0 {
		return c.applyAgain(ctx, cfg)
	}
	data, err := f.bytes()
	if err != nil {
		return errors.Wrapf(err, "failed to change %s to %s", cfg.Path, news)
	}
	if news.has(portName) {
		if err = f.checkPort(ctx); err != nil {
			return err
		}
	}
	if slices.ContainsFunc(news, func(c change) bool {
		return c.isTo(encryptionName, on)
	}) {
		if err = certify(data); err != nil {
			return errors.Wrap(err, "failed to make the certificates")
		}
	}
	undoFirewall, err := c.fitFirewall(ctx, cfg)
	if err != nil {
		return err
	}
	if err = cfg.Save(data); err != nil {
		return errors.Combine(
			errors.Wrapf(err, "failed to save %s", news),
			undoFirewall(),
		)
	}
	if !news.Restarts() {
		return errors.Wrapf(
			cfg.Follow(),
			"saved %s, but the last state of the Core has the old value",
			news,
		)
	}
	if err = cfg.Restart(); err == nil {
		return nil
	}
	return errors.Combine(news.goBack(cfg, old, err), undoFirewall())
}

// edit makes the changes in f, and returns the ones that gave a setting a new value.
func (c Changes) edit(f *file) (Changes, error) {
	var news Changes
	for _, change := range c {
		var err error
		if change.before, err = change.edit(f); err != nil {
			return nil, errors.Wrapf(err, "the setting %s", change.name)
		}
		if change.before != change.value {
			news = append(news, change)
		}
	}
	return news, nil
}

// applyAgain handles changes to the values that the settings have.
func (c Changes) applyAgain(ctx context.Context, cfg Config) error {
	opens := slices.ContainsFunc(c, func(c change) bool {
		return c.name == networksName && c.value != noNetworks
	})
	if opens && cfg.OpenFirewall != nil {
		_, err := c.fitFirewall(ctx, cfg)
		return err
	}
	return validate.Errorf("the Core has %s already", c)
}

// fitFirewall makes the firewall fit the new networks, and returns how to put it back.
func (c Changes) fitFirewall(ctx context.Context, cfg Config) (func() error, error) {
	networks, ok := lo.Find(c, func(c change) bool { return c.name == networksName })
	if !ok || cfg.OpenFirewall == nil {
		return func() error { return nil }, nil
	}
	undo, err := cfg.OpenFirewall(ctx, networks.value != noNetworks)
	if err != nil {
		return nil, errors.Wrap(err, "failed to change the firewall")
	}
	return func() error {
		return errors.Wrap(undo(), "failed to put the firewall back")
	}, nil
}

// goBack puts the content old of the config file back after the restart with the
// changes failed with cause, and returns an error that says what the Core has now.
func (c Changes) goBack(cfg Config, old []byte, cause error) error {
	before := c.describe(func(c change) string { return c.before })
	err := errors.Wrapf(cause, "the restart with %s failed", c)
	if saveErr := cfg.Save(old); saveErr != nil {
		return errors.Wrapf(
			err,
			"failed to put %s back in %s: %s. Before that",
			before,
			cfg.Path,
			saveErr.Error(),
		)
	}
	if backErr := cfg.Restart(); backErr != nil {
		return errors.Wrapf(
			err,
			"the config file has %s again, but the Core does not start with it: %s. "+
				"Before that",
			before,
			backErr.Error(),
		)
	}
	return errors.Wrapf(err, "the Core has %s again", before)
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
