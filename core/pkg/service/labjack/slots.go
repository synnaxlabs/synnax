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
	"slices"
	"strconv"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

var (
	digitalTypes = append(slices.Clone(analogTypes), telem.Uint8T)
	// A uint8 channel comes from a port that was digital, so an analog port changes it.
	analogTypes = []telem.DataType{
		telem.Float32T, telem.Float64T,
		telem.Int8T, telem.Int16T, telem.Int32T, telem.Int64T,
		telem.Uint16T, telem.Uint32T, telem.Uint64T,
	}
	digitalOutputTypes = append(slices.Clone(digitalTypes), telem.BooleanT)
)

// typed returns s with the data types of a digital or an analog port.
func typed(s config.Slot, digital bool) config.Slot {
	s.Converts = true
	s.DataType, s.Accepts = telem.Float32T, analogTypes
	if digital {
		s.DataType, s.Accepts = telem.Uint8T, digitalTypes
	}
	return s
}

// slotDevice returns the device with key. A nil key gives a path error on the device.
func (s *Service) slotDevice(
	ctx context.Context,
	snap gorp.Snapshot,
	key *device.Key,
) (device.Device, error) {
	if key == nil {
		return device.Device{}, validate.PathedError(
			errors.Wrap(validate.ErrValidation, "choose a device"), "device",
		)
	}
	var dev device.Device
	if err := s.Devices.NewRetrieve().
		Where(device.MatchKeys(*key)).
		Entry(&dev).
		Exec(ctx, snap); err != nil {
		return device.Device{}, err
	}
	return dev, nil
}

// named returns s with the name that the user typed, or else one of the identifier of
// dev, the port, and suffix. A device with no identifier leaves s unnamed.
func named(s config.Slot, name string, dev device.Device, suffix string) config.Slot {
	switch {
	case name != "":
		s.Name = name
	case dev.Identifier != "":
		s.Name = dev.Identifier + "_" + s.Entry + suffix
	default:
		s.Unnamed = validate.PathedError(errors.Wrapf(
			validate.ErrValidation, "configure device %q first", dev.Name,
		), "device")
	}
	return s
}

// readSlots returns the channel of each input of c, and after it the channel of its raw
// readings when the input saves them.
func (s *Service) readSlots(
	ctx context.Context,
	snap gorp.Snapshot,
	c *ReadConfig,
) ([]config.Slot, error) {
	dev, err := s.slotDevice(ctx, snap, c.Device)
	if err != nil {
		return nil, err
	}
	slots := make([]config.Slot, 0, len(c.Channels))
	for i, ch := range c.Channels {
		if ch.Variant == nil {
			continue
		}
		var (
			raw     *scale.RawReadings
			digital bool
		)
		switch v := ch.Variant.(type) {
		case AnalogReadChannel:
			raw = v.Raw
		case ThermocoupleReadChannel:
			raw = v.Raw
		case DigitalReadChannel:
			digital = true
		}
		base := ch.Base()
		slots = append(slots, named(typed(config.Slot{
			Path:      []string{"channels", base.Key, "channel"},
			Position:  []string{"channels", strconv.Itoa(i), "channel"},
			Channel:   base.Channel,
			Entry:     base.Port,
			Disabled:  base.Disabled,
			Exclusive: true,
		}, digital), base.Name, dev, ""))
		if raw != nil {
			slots = append(slots, config.Slot{
				Path:      []string{"channels", base.Key, "raw", "channel"},
				Position:  []string{"channels", strconv.Itoa(i), "raw", "channel"},
				Channel:   raw.Channel,
				Entry:     "the raw reading of " + base.Port,
				Disabled:  base.Disabled,
				Exclusive: true,
				RawOf:     true,
			})
		}
	}
	return slots, nil
}

// writeSlots returns the command channel and the state channel of each output of c.
func (s *Service) writeSlots(
	ctx context.Context,
	snap gorp.Snapshot,
	c *WriteConfig,
) ([]config.Slot, error) {
	dev, err := s.slotDevice(ctx, snap, c.Device)
	if err != nil {
		return nil, err
	}
	slots := make([]config.Slot, 0, 2*len(c.Channels))
	for i, ch := range c.Channels {
		if ch.Variant == nil {
			continue
		}
		_, digital := ch.Variant.(DigitalWriteChannel)
		base := ch.Base()
		slot := func(field, name, suffix string) config.Slot {
			s := named(typed(config.Slot{
				Path:     []string{"channels", base.Key, field},
				Position: []string{"channels", strconv.Itoa(i), field},
				Entry:    base.Port,
				Disabled: base.Disabled,
			}, digital), name, dev, suffix)
			// The Driver skips a command that it cannot convert.
			s.AnyKind = true
			if digital {
				s.Accepts = digitalOutputTypes
			}
			return s
		}
		command := slot("cmd_channel", base.CmdChannelName, "_cmd")
		command.Channel = base.CmdChannel
		state := slot("state_channel", base.StateChannelName, "_state")
		state.Channel, state.Exclusive = base.StateChannel, true
		slots = append(slots, command, state)
	}
	return slots, nil
}
