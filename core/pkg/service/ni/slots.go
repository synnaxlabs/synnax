// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ni

import (
	"context"
	"fmt"
	"strconv"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// slotDevices retrieves the devices that name the channels of one config.
type slotDevices struct {
	svc   *Service
	snap  gorp.Snapshot
	found map[device.Key]device.Device
}

func (s *Service) slotDevices(snap gorp.Snapshot) slotDevices {
	return slotDevices{svc: s, snap: snap, found: make(map[device.Key]device.Device)}
}

// retrieve returns the device with key, which entry i of a config uses. It returns a
// path error on the device of the entry when key is nil.
func (d slotDevices) retrieve(
	ctx context.Context,
	i int,
	key *device.Key,
) (device.Device, error) {
	if key == nil {
		return device.Device{}, validate.PathedError(
			errors.Wrap(validate.ErrValidation, "choose a device"),
			"channels", strconv.Itoa(i), "device",
		)
	}
	if dev, ok := d.found[*key]; ok {
		return dev, nil
	}
	var dev device.Device
	if err := d.svc.Devices.NewRetrieve().
		Where(device.MatchKeys(*key)).
		Entry(&dev).
		Exec(ctx, d.snap); err != nil {
		return device.Device{}, err
	}
	d.found[*key] = dev
	return dev, nil
}

// entry is what a slot takes from an entry of an NI config.
type entry struct {
	key      string
	index    int
	device   *device.Key
	disabled bool
	// address names the port in an error, such as ai0.
	address string
	// port names the port in the default name of its channel, such as ai_0.
	port      string
	dataType  telem.DataType
	dataTypes []telem.DataType
	// scaled is whether an input has a scale.
	scaled bool
	// counts is whether an input sends whole numbers, although dataType is a float.
	counts bool
}

// slot returns the slot of the channel key ch in field of e. A deploy calls its channel
// name, or when name is empty, the identifier of the device, the port, and suffix. The
// slot is unnamed when the device then has no identifier.
func (d slotDevices) slot(
	ctx context.Context,
	e entry,
	field string,
	ch channel.Key,
	name, suffix string,
) (config.Slot, error) {
	s := config.Slot{
		Path:     []string{"channels", e.key, field},
		Position: []string{"channels", strconv.Itoa(e.index), field},
		Channel:  ch,
		Name:     name,
		NamePosition: []string{
			"channels",
			strconv.Itoa(e.index),
			config.NameField(field),
		},
		DataType: e.dataType,
		Accepts:  e.dataTypes,
		Converts: true,
		Disabled: e.disabled,
	}
	// A deploy makes nothing for a disabled entry, so its device can be missing.
	if e.disabled {
		return s, nil
	}
	dev, err := d.retrieve(ctx, e.index, e.device)
	if err != nil {
		return config.Slot{}, err
	}
	s.Entry = e.address + " of " + dev.Name
	if name != "" {
		return s, nil
	}
	if dev.Identifier == nil {
		s.Unnamed = validate.PathedError(
			errors.Wrapf(validate.ErrValidation, "configure device %q first", dev.Name),
			"channels", strconv.Itoa(e.index), "device",
		)
		return s, nil
	}
	s.Name = *dev.Identifier + "_" + e.port + suffix
	return s, nil
}

// input returns the slot of an input, and after it the slot of its raw readings when
// the input saves them.
func (d slotDevices) input(
	ctx context.Context,
	e entry,
	ch channel.Key,
	name string,
	raw *scale.RawReadings,
) ([]config.Slot, error) {
	s, err := d.slot(ctx, e, "channel", ch, name, "")
	if err != nil {
		return nil, err
	}
	s.Exclusive = true
	if e.scaled {
		s = s.Scaled()
	} else if !e.counts {
		s = s.Decimals()
	}
	if raw == nil {
		return []config.Slot{s}, nil
	}
	return []config.Slot{s, s.Raw(raw.Channel)}, nil
}

// output returns the slots of the command and the state of an output.
func (d slotDevices) output(
	ctx context.Context,
	e entry,
	command, state channel.Key,
	commandName, stateName string,
) ([]config.Slot, error) {
	cmd, err := d.slot(ctx, e, "cmd_channel", command, commandName, "_cmd")
	if err != nil {
		return nil, err
	}
	st, err := d.slot(ctx, e, "state_channel", state, stateName, "_state")
	if err != nil {
		return nil, err
	}
	cmd.Exclusive, st.Exclusive = true, true
	// The Driver skips a command that it cannot convert, and casts a state to the type
	// of its channel.
	cmd.Misfit, st.Misfit = config.MisfitKeep, config.MisfitKeep
	return []config.Slot{cmd, st}, nil
}

func (s *Service) analogReadSlots(
	ctx context.Context,
	snap gorp.Snapshot,
	c *AnalogReadConfig,
) ([]config.Slot, error) {
	devices := s.slotDevices(snap)
	slots := make([]config.Slot, 0, len(c.Channels))
	for i, ch := range c.Channels {
		if ch.Variant == nil {
			continue
		}
		e := entry{
			key:       aiField[string](ch, "Key"),
			index:     i,
			device:    aiDevice(ch),
			disabled:  aiDisabled(ch),
			address:   "the built-in temperature",
			port:      "ai_temp",
			dataType:  telem.Float32T,
			dataTypes: config.AnalogTypes(),
			scaled:    aiField[*scale.Key](ch, "Scale") != nil,
		}
		if address := analogReadAddress(ch); address != "" {
			e.address = address
			e.port = fmt.Sprintf("ai_%d", aiField[uint16](ch, "Port"))
		}
		in, err := devices.input(
			ctx,
			e,
			aiField[channel.Key](ch, "Channel"),
			aiField[string](ch, "Name"),
			aiField[*scale.RawReadings](ch, "Raw"),
		)
		if err != nil {
			return nil, err
		}
		slots = append(slots, in...)
	}
	return slots, nil
}

func (s *Service) counterReadSlots(
	ctx context.Context,
	snap gorp.Snapshot,
	c *CounterReadConfig,
) ([]config.Slot, error) {
	devices := s.slotDevices(snap)
	slots := make([]config.Slot, 0, len(c.Channels))
	for i, ch := range c.Channels {
		if ch.Variant == nil {
			continue
		}
		base := ch.Base()
		_, counts := ch.Variant.(CIEdgeCountChannel)
		in, err := devices.input(ctx, entry{
			key:       base.Key,
			index:     i,
			device:    base.Device,
			disabled:  base.Disabled,
			address:   fmt.Sprintf("ctr%d", base.Port),
			port:      fmt.Sprintf("ctr_%d", base.Port),
			dataType:  telem.Float64T,
			dataTypes: config.AnalogTypes(),
			scaled:    base.Scale != nil,
			counts:    counts,
		}, base.Channel, base.Name, base.Raw)
		if err != nil {
			return nil, err
		}
		slots = append(slots, in...)
	}
	return slots, nil
}

func (s *Service) digitalReadSlots(
	ctx context.Context,
	snap gorp.Snapshot,
	c *DigitalReadConfig,
) ([]config.Slot, error) {
	devices := s.slotDevices(snap)
	slots := make([]config.Slot, 0, len(c.Channels))
	for i, ch := range c.Channels {
		in, err := devices.input(ctx, entry{
			key:       ch.Key,
			index:     i,
			device:    ch.Device,
			disabled:  ch.Disabled,
			address:   lineAddress(ch.Port, ch.Line),
			port:      fmt.Sprintf("di_%d_%d", ch.Port, ch.Line),
			dataType:  telem.Uint8T,
			dataTypes: config.DigitalTypes(),
		}, ch.Channel, ch.Name, nil)
		if err != nil {
			return nil, err
		}
		slots = append(slots, in...)
	}
	return slots, nil
}

// analogWriteSlots returns no slot for an output that generates its own signal, since
// it has no channel.
func (s *Service) analogWriteSlots(
	ctx context.Context,
	snap gorp.Snapshot,
	c *AnalogWriteConfig,
) ([]config.Slot, error) {
	devices := s.slotDevices(snap)
	slots := make([]config.Slot, 0, 2*len(c.Channels))
	for i, ch := range c.Channels {
		commanded, ok := commandedOf(ch)
		if !ok {
			continue
		}
		base := ch.Base()
		dataType := telem.Float32T
		if commanded.Scale != nil {
			dataType = telem.Float64T
		}
		out, err := devices.output(ctx, entry{
			key:       base.Key,
			index:     i,
			device:    base.Device,
			disabled:  base.Disabled,
			address:   fmt.Sprintf("ao%d", base.Port),
			port:      fmt.Sprintf("ao_%d", base.Port),
			dataType:  dataType,
			dataTypes: config.AnalogTypes(),
		},
			commanded.CmdChannel, commanded.StateChannel,
			commanded.CmdChannelName, commanded.StateChannelName,
		)
		if err != nil {
			return nil, err
		}
		slots = append(slots, out...)
	}
	return slots, nil
}

func (s *Service) digitalWriteSlots(
	ctx context.Context,
	snap gorp.Snapshot,
	c *DigitalWriteConfig,
) ([]config.Slot, error) {
	devices := s.slotDevices(snap)
	slots := make([]config.Slot, 0, 2*len(c.Channels))
	for i, ch := range c.Channels {
		out, err := devices.output(ctx, entry{
			key:       ch.Key,
			index:     i,
			device:    ch.Device,
			disabled:  ch.Disabled,
			address:   lineAddress(ch.Port, ch.Line),
			port:      fmt.Sprintf("do_%d_%d", ch.Port, ch.Line),
			dataType:  telem.Uint8T,
			dataTypes: config.SwitchTypes(),
		}, ch.CmdChannel, ch.StateChannel, ch.CmdChannelName, ch.StateChannelName)
		if err != nil {
			return nil, err
		}
		slots = append(slots, out...)
	}
	return slots, nil
}
