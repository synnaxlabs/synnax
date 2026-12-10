// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package labjack

import (
	"context"
	"encoding/json/v2"
	"regexp"
	"strconv"
	"strings"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	legacy "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// legacyMigration moves each LabJack device of the legacy device table into the device
// table, under legacy.TypedKey of its key. Each moved device keeps its status. A device
// whose properties do not decode or whose typed row is invalid is quarantined. Every
// LabJack device leaves the legacy table.
func (s *Service) legacyMigration(
	devices *legacy.Service,
	statuses *status.Service,
	channels *channel.Service,
) gorp.Migration {
	return migrate.New(
		"v63_labjack_typed_devices",
		func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
			var rows []legacy.Device
			if err := devices.NewRetrieve().
				Where(legacy.Match(func(
					_ gorp.Context,
					_ legacy.Retrieve,
					d *legacy.Device,
				) (bool, error) {
					return strings.EqualFold(d.Make, "LabJack"), nil
				})).
				Entries(&rows).
				Exec(ctx, tx); err != nil {
				return err
			}
			w := devices.NewWriter(tx)
			for _, d := range rows {
				if err := s.move(ctx, tx, ins, statuses, channels, d); err != nil {
					return err
				}
				if err := w.Delete(ctx, d.Key); err != nil {
					return err
				}
			}
			return nil
		},
	)
}

// legacyIdentifier is a frozen copy of the pattern that a 0.62 Core accepts for the
// identifier of a LabJack device.
var legacyIdentifier = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{1,11}$`)

// legacyModels maps each LJM device type that a 0.62 Core stores to its model.
var legacyModels = map[string]device.Model{
	"LJM_dtT4": device.ModelT4,
	"LJM_dtT7": device.ModelT7,
	"LJM_dtT8": device.ModelT8,
}

type legacyPair struct {
	Command channel.Key `json:"command"`
	State   channel.Key `json:"state"`
}

// legacyProperties is a frozen copy of the properties of a LabJack device in the legacy
// device table, as the Console of a 0.59 to 0.62 Core writes them.
type legacyProperties struct {
	Identifier      string      `json:"identifier"`
	ReadIndex       channel.Key `json:"readIndex"`
	WriteStateIndex channel.Key `json:"writeStateIndex"`
	AI              struct {
		Channels map[string]channel.Key `json:"channels"`
	} `json:"AI"`
	AO struct {
		Channels map[string]legacyPair `json:"channels"`
	} `json:"AO"`
	DI struct {
		Channels map[string]channel.Key `json:"channels"`
	} `json:"DI"`
	DO struct {
		Channels map[string]legacyPair `json:"channels"`
	} `json:"DO"`
}

// dropChannels removes the channels of next that no longer exist, with a warning.
func (s *Service) dropChannels(
	ctx context.Context,
	tx gorp.Tx,
	ins alamos.Instrumentation,
	channels *channel.Service,
	d legacy.Device,
	next *device.Device,
) error {
	dropped, err := s.Devices.DropDangling(ctx, tx, next)
	if err != nil {
		return err
	}
	exists := func(k channel.Key) (bool, error) {
		return channels.NewRetrieve().Where(channel.MatchKeys(k)).Exists(ctx, tx)
	}
	missing, err := dropMissing(next, exists)
	if err != nil {
		return err
	}
	if dropped || missing {
		ins.L.Warn(
			"dropped channels that no longer exist from a LabJack device",
			zap.String("key", d.Key),
			zap.String("name", d.Name),
		)
	}
	return nil
}

func (s *Service) move(
	ctx context.Context,
	tx gorp.Tx,
	ins alamos.Instrumentation,
	statuses *status.Service,
	channels *channel.Service,
	d legacy.Device,
) error {
	next, err := typedDevice(d)
	if err != nil {
		return legacy.Quarantine(ctx, tx, ins, d, err.Error())
	}
	if err = s.dropChannels(ctx, tx, ins, channels, d, &next); err != nil {
		return err
	}
	if shared := resolvePins(&next); len(shared) > 0 {
		ins.L.Warn(
			"dropped LabJack ports whose pin has another role",
			zap.String("key", d.Key),
			zap.String("name", d.Name),
			zap.Strings("ports", shared),
		)
	}
	var found []device.Device
	if err = s.Devices.NewRetrieve().
		Where(device.MatchSerials(next.Serial)).
		Entries(&found).
		Exec(ctx, tx); err != nil {
		return err
	}
	w := s.Devices.NewWriter(tx)
	next.Key = legacy.TypedKey(d.Key)
	if err = w.Create(ctx, &next); err != nil {
		if errors.Is(err, validate.ErrValidation) {
			return legacy.Quarantine(ctx, tx, ins, d, err.Error())
		}
		return err
	}
	if len(found) > 0 && found[0].Key != next.Key {
		if err = w.Delete(ctx, found[0].Key); err != nil {
			return err
		}
	}
	if d.Group != nil {
		ins.L.Warn(
			"a LabJack device left its group because typed devices have no groups",
			zap.String("key", d.Key),
			zap.String("name", d.Name),
		)
	}
	return legacy.CarryStatus[device.StatusDetails](
		ctx, tx, statuses, d.Key, next.ResourceID(),
	)
}

func optional(k channel.Key) *channel.Key {
	if k == 0 {
		return nil
	}
	return &k
}

func inputs[P ~string](channels map[string]channel.Key) map[P]channel.Key {
	out := make(map[P]channel.Key, len(channels))
	for port, ch := range channels {
		out[P(port)] = ch
	}
	return out
}

// outputs converts legacy command and state pairs. A pair with no command channel is
// not configured, so it is left out.
func outputs[P ~string](pairs map[string]legacyPair) map[P]channel.CommandStatePair {
	out := make(map[P]channel.CommandStatePair, len(pairs))
	for port, p := range pairs {
		if p.Command != 0 {
			out[P(port)] = channel.CommandStatePair{
				Command: p.Command,
				State:   optional(p.State),
			}
		}
	}
	return out
}

// connection maps the LJM connection type that a 0.62 Driver stores as the location of
// a LabJack device.
func connection(location string) device.Connection {
	switch {
	case strings.Contains(location, "WIFI"):
		return device.ConnectionWifi
	case strings.Contains(location, "TCP"),
		strings.Contains(location, "ETHERNET"),
		strings.Contains(location, "NETWORK"):
		return device.ConnectionEthernet
	default:
		return device.ConnectionUSB
	}
}

// mux80 reports whether a T7 reads a port that only a Mux80 provides.
func mux80[P ~string](channels map[P]channel.Key) bool {
	for port := range channels {
		n, err := strconv.Atoi(strings.TrimPrefix(string(port), "AIN"))
		if err == nil && n >= 48 && n <= 127 {
			return true
		}
	}
	return false
}

// typedDevice converts the legacy device d into a LabJack device with no key. An
// identifier that a 0.62 Core would refuse is cleared.
func typedDevice(d legacy.Device) (device.Device, error) {
	var p legacyProperties
	b, err := json.Marshal(d.Properties)
	if err != nil {
		return device.Device{}, err
	}
	if err = json.Unmarshal(b, &p); err != nil {
		return device.Device{}, errors.Wrap(err, "properties do not decode")
	}
	serial, err := strconv.ParseUint(d.Key, 10, 32)
	if err != nil {
		return device.Device{}, errors.Wrapf(
			validate.ErrValidation, "key %q is not a serial number", d.Key,
		)
	}
	model, ok := legacyModels[d.Model]
	if !ok {
		return device.Device{}, errors.Wrapf(
			validate.ErrValidation, "unknown model %q", d.Model,
		)
	}
	next := device.Device{
		Rack:            d.Rack,
		Name:            d.Name,
		Serial:          uint32(serial),
		Connection:      connection(d.Location),
		Model:           model,
		ReadIndex:       optional(p.ReadIndex),
		WriteStateIndex: optional(p.WriteStateIndex),
	}
	if legacyIdentifier.MatchString(p.Identifier) {
		next.Identifier = p.Identifier
	}
	switch model {
	case device.ModelT4:
		next.Ports.Variant = device.T4Ports{
			AnalogInput:   inputs[device.T4AnalogInputPort](p.AI.Channels),
			AnalogOutput:  outputs[device.AnalogOutputPort](p.AO.Channels),
			DigitalInput:  inputs[device.T4DigitalPort](p.DI.Channels),
			DigitalOutput: outputs[device.T4DigitalPort](p.DO.Channels),
		}
	case device.ModelT7:
		next.Ports.Variant = device.T7Ports{
			AnalogInput:   inputs[device.T7AnalogInputPort](p.AI.Channels),
			AnalogOutput:  outputs[device.AnalogOutputPort](p.AO.Channels),
			DigitalInput:  inputs[device.T7DigitalPort](p.DI.Channels),
			DigitalOutput: outputs[device.T7DigitalPort](p.DO.Channels),
		}
	case device.ModelT8:
		next.Ports.Variant = device.T8Ports{
			AnalogInput:   inputs[device.T8AnalogInputPort](p.AI.Channels),
			AnalogOutput:  outputs[device.AnalogOutputPort](p.AO.Channels),
			DigitalInput:  inputs[device.T8DigitalPort](p.DI.Channels),
			DigitalOutput: outputs[device.T8DigitalPort](p.DO.Channels),
		}
	default:
		panic(errors.Newf("labjack: unknown model %q", model))
	}
	return next, nil
}

// resolvePins removes the ports that a 0.62 Console leaves behind when a pin takes
// another role: an input on a pin that is also an output, a T4 analog input on a pin
// that is also digital, and a T7 digital port that addresses an attached Mux80. A T7
// has a Mux80 when it reads a port that only a Mux80 provides. It returns the ports it
// removed.
func resolvePins(d *device.Device) []string {
	switch p := d.Ports.Variant.(type) {
	case device.T4Ports:
		shared := dropInputs(p.DigitalInput, p.DigitalOutput)
		for port := range p.AnalogInput {
			dio := device.T4DigitalPort("DIO" + strings.TrimPrefix(string(port), "AIN"))
			_, in := p.DigitalInput[dio]
			_, out := p.DigitalOutput[dio]
			if in || out {
				delete(p.AnalogInput, port)
				shared = append(shared, string(port))
			}
		}
		return shared
	case device.T7Ports:
		shared := dropInputs(p.DigitalInput, p.DigitalOutput)
		p.Mux80Attached = mux80(p.AnalogInput)
		d.Ports.Variant = p
		if !p.Mux80Attached {
			return shared
		}
		for _, port := range []device.T7DigitalPort{
			device.T7DigitalPortDio20,
			device.T7DigitalPortDio21,
			device.T7DigitalPortDio22,
		} {
			_, in := p.DigitalInput[port]
			_, out := p.DigitalOutput[port]
			if in || out {
				delete(p.DigitalInput, port)
				delete(p.DigitalOutput, port)
				shared = append(shared, string(port))
			}
		}
		return shared
	case device.T8Ports:
		return dropInputs(p.DigitalInput, p.DigitalOutput)
	}
	return nil
}

func dropInputs[P ~string](
	inputs map[P]channel.Key,
	outputs map[P]channel.CommandStatePair,
) []string {
	var shared []string
	for port := range inputs {
		if _, ok := outputs[port]; ok {
			delete(inputs, port)
			shared = append(shared, string(port))
		}
	}
	return shared
}

// dropMissing clears each index of d whose channel does not exist and removes each
// output whose command channel does not exist. DropDangling cannot remove these. It
// reports whether it removed one.
func dropMissing(
	d *device.Device,
	exists func(channel.Key) (bool, error),
) (bool, error) {
	dropped := false
	for _, index := range []**channel.Key{&d.ReadIndex, &d.WriteStateIndex} {
		if *index == nil {
			continue
		}
		ok, err := exists(**index)
		if err != nil {
			return false, err
		}
		if !ok {
			*index = nil
			dropped = true
		}
	}
	var results [2]bool
	var err error
	switch p := d.Ports.Variant.(type) {
	case device.T4Ports:
		if results[0], err = dropCommands(p.AnalogOutput, exists); err != nil {
			return false, err
		}
		results[1], err = dropCommands(p.DigitalOutput, exists)
	case device.T7Ports:
		if results[0], err = dropCommands(p.AnalogOutput, exists); err != nil {
			return false, err
		}
		results[1], err = dropCommands(p.DigitalOutput, exists)
	case device.T8Ports:
		if results[0], err = dropCommands(p.AnalogOutput, exists); err != nil {
			return false, err
		}
		results[1], err = dropCommands(p.DigitalOutput, exists)
	}
	if err != nil {
		return false, err
	}
	return dropped || results[0] || results[1], nil
}

func dropCommands[P comparable](
	outputs map[P]channel.CommandStatePair,
	exists func(channel.Key) (bool, error),
) (bool, error) {
	dropped := false
	for port, pair := range outputs {
		ok, err := exists(pair.Command)
		if err != nil {
			return false, err
		}
		if !ok {
			delete(outputs, port)
			dropped = true
		}
	}
	return dropped, nil
}
