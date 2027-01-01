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

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// typed returns s with the data types of a digital or an analog port.
func typed(s config.Slot, digital bool) config.Slot {
	s.Converts = true
	s.DataType, s.Accepts = telem.Float32T, config.AnalogTypes()
	if digital {
		s.DataType, s.Accepts = telem.Uint8T, config.DigitalTypes()
	}
	return s
}

// slotDevice returns the device with key. A nil key gives a path error on the device.
func (s *Service) slotDevice(
	ctx context.Context,
	snap gorp.Snapshot,
	key *device.Key,
) (device.Device, error) {
	if err := config.CheckChosen(key, "device"); err != nil {
		return device.Device{}, err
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
			scaled  *scale.Key
			port    string
			digital bool
		)
		switch v := ch.Variant.(type) {
		case AnalogReadChannel:
			scaled, raw, port = v.Scale, v.Raw, analogUnit
		case ThermocoupleReadChannel:
			scaled, raw, port = v.Scale, v.Raw, temperatureUnit(v.Units)
		case DigitalReadChannel:
			digital = true
		}
		base := ch.Base()
		slot := config.EntrySlot(base.Key, i, "channel", "name")
		slot.Channel, slot.Entry = base.Channel, base.Port
		slot.Disabled = base.Disabled
		slot.Scale, slot.Unit = scaled, port
		slot = named(typed(slot, digital), base.Name, dev, "").Input()
		slots = append(slots, slot)
		if raw != nil {
			slots = append(slots, slot.Raw(raw.Channel))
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
		analog, _ := ch.Variant.(AnalogWriteChannel)
		base := ch.Base()
		slot := func(field, name, suffix string) config.Slot {
			s := config.EntrySlot(base.Key, i, field, config.NameField(field))
			s.Entry, s.Disabled = base.Port, base.Disabled
			s = named(typed(s, digital), name, dev, suffix)
			// The Driver skips a command that it cannot convert.
			s.Misfit = config.MisfitKeep
			if digital {
				s.Accepts = config.SwitchTypes()
			} else {
				s.Scale, s.Unit = analog.Scale, analogUnit
			}
			if analog.Scale != nil {
				s.DataType = telem.Float64T
			}
			return s
		}
		command := slot("cmd_channel", base.CmdChannelName, "_cmd")
		command.Channel, command.Exclusive = base.CmdChannel, true
		command.Command = true
		state := slot("state_channel", base.StateChannelName, "_state")
		state.Channel, state.Exclusive = base.StateChannel, true
		slots = append(slots, command, state)
	}
	return slots, nil
}
