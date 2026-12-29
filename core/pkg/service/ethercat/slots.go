// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ethercat

import (
	"context"
	"fmt"
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// entryName returns the default name of a channel for the entry of s at index and
// subIndex. The name of the entry tells it apart when no other entry of entries has it.
// Else the name of the PDO does, or the address when the entry has no PDO name.
func entryName(
	s slave.Slave,
	entries []slave.PDOEntry,
	index uint16,
	subIndex uint8,
) string {
	address := fmt.Sprintf("%04X_%02X", index, subIndex)
	entries = lo.UniqBy(entries, func(e slave.PDOEntry) [2]int {
		return [2]int{int(e.Index), int(e.SubIndex)}
	})
	e, ok := lo.Find(entries, func(e slave.PDOEntry) bool {
		return e.Index == index && e.SubIndex == subIndex
	})
	part := e.Name
	switch {
	case !ok:
		part = address
	case lo.CountBy(entries, func(o slave.PDOEntry) bool { return o.Name == e.Name }) == 1:
	case lo.FromPtr(e.PDOName) != "":
		part = *e.PDOName + "_" + e.Name
	default:
		part = e.Name + "_" + address
	}
	return channel.EscapeName(s.Identifier + "_" + part)
}

// slotEntry is what a slot takes from an entry of an EtherCAT config.
type slotEntry struct {
	key       string
	position  int
	slave     *slave.Key
	disabled  bool
	index     uint16
	subIndex  uint8
	dataType  *telem.DataType
	dataTypes []telem.DataType
}

// slotSlaves retrieves the slaves that name the channels of one config.
type slotSlaves struct {
	svc   *Service
	snap  gorp.Snapshot
	found map[slave.Key]slave.Slave
}

func (s *Service) slotSlaves(snap gorp.Snapshot) slotSlaves {
	return slotSlaves{svc: s, snap: snap, found: make(map[slave.Key]slave.Slave)}
}

// retrieve returns the slave of e. It returns a path error when e names no slave or no
// PDO entry.
func (r slotSlaves) retrieve(ctx context.Context, e slotEntry) (slave.Slave, error) {
	fail := func(field, message string) (slave.Slave, error) {
		return slave.Slave{}, validate.PathedError(
			errors.Wrap(validate.ErrValidation, message),
			"channels", strconv.Itoa(e.position), field,
		)
	}
	if e.slave == nil {
		return fail("device", "choose a slave")
	}
	if e.index == 0 || e.dataType == nil {
		return fail("index", "choose a PDO entry")
	}
	s, ok := r.found[*e.slave]
	if !ok {
		if err := r.svc.Slaves.NewRetrieve().
			Where(slave.MatchKeys(*e.slave)).
			Entry(&s).
			Exec(ctx, r.snap); err != nil {
			return slave.Slave{}, err
		}
		r.found[*e.slave] = s
	}
	return s, nil
}

// slot returns the slot of the channel key held in field of e. A deploy calls its
// channel name, or when name is empty, what defaultName returns for the slave. The slot
// is unnamed when the slave then has no identifier.
func (r slotSlaves) slot(
	ctx context.Context,
	e slotEntry,
	field string,
	held channel.Key,
	name string,
	defaultName func(slave.Slave) string,
) (config.Slot, error) {
	s := config.Slot{
		Path:     []string{"channels", e.key, field},
		Position: []string{"channels", strconv.Itoa(e.position), field},
		Channel:  held,
		Name:     name,
		DataType: lo.FromPtr(e.dataType),
		Accepts:  e.dataTypes,
		Converts: true,
		Disabled: e.disabled,
	}
	// A deploy makes nothing for a disabled entry, so its slave can be missing.
	if e.disabled {
		return s, nil
	}
	sl, err := r.retrieve(ctx, e)
	if err != nil {
		return config.Slot{}, err
	}
	s.Entry = entryAddress(e.index, e.subIndex) + " of " + sl.Name
	if name != "" {
		return s, nil
	}
	if sl.Identifier == "" {
		s.Unnamed = validate.PathedError(
			errors.Wrapf(validate.ErrValidation, "configure slave %q first", sl.Name),
			"channels", strconv.Itoa(e.position), "device",
		)
		return s, nil
	}
	s.Name = defaultName(sl)
	return s, nil
}

// readSlots returns the channel of each input of c, and after it the channel of its raw
// readings when the input saves them.
func (s *Service) readSlots(
	ctx context.Context,
	snap gorp.Snapshot,
	c *ReadConfig,
) ([]config.Slot, error) {
	slaves := s.slotSlaves(snap)
	slots := make([]config.Slot, 0, len(c.Channels))
	for i, ch := range c.Channels {
		if ch.Variant == nil {
			continue
		}
		base := ch.Base()
		// An unresolved channel names no PDO entry.
		v, _ := ch.Variant.(EntryReadChannel)
		e := slotEntry{
			key: base.Key, position: i, slave: base.Device, disabled: base.Disabled,
			index: v.Index, subIndex: v.SubIndex, dataType: v.DataType,
			dataTypes: config.NumberTypes(lo.FromPtr(v.DataType)),
		}
		suffix := ""
		if v.DataType != nil && (v.Scale != nil || v.Calibrated) {
			e.dataType = new(telem.Float64T)
			e.dataTypes = config.AnalogTypes()
		}
		if v.Scale != nil {
			suffix = "_scaled"
		} else if v.Calibrated {
			e.dataTypes = []telem.DataType{telem.Float64T, telem.Float32T}
		}
		slot, err := slaves.slot(
			ctx, e, "channel", base.Channel, base.Name,
			func(s slave.Slave) string {
				return entryName(
					s,
					lo.Map(
						s.PDOs.Inputs,
						func(e slave.InputEntry, _ int) slave.PDOEntry {
							return e.PDOEntry
						},
					),
					v.Index,
					v.SubIndex,
				) + suffix
			},
		)
		if err != nil {
			return nil, err
		}
		slot.Exclusive = true
		// The Driver refuses a calibrated channel that is no float.
		slot.Converts = !v.Calibrated || v.Scale != nil
		slots = append(slots, slot)
		if v.Raw != nil {
			slots = append(slots, slot.Raw(v.Raw.Channel))
		}
	}
	return slots, nil
}

// outputTypes returns the data types that the channels of an output of type dt may
// have. An output of a few bits is a uint8.
func outputTypes(dt telem.DataType) []telem.DataType {
	if dt == telem.Uint8T {
		return config.SwitchTypes()
	}
	return config.NumberTypes(dt)
}

// writeSlots returns the command and the state channel of each output of c. Outputs may
// share either one.
func (s *Service) writeSlots(
	ctx context.Context,
	snap gorp.Snapshot,
	c *WriteConfig,
) ([]config.Slot, error) {
	slaves := s.slotSlaves(snap)
	slots := make([]config.Slot, 0, 2*len(c.Channels))
	for i, ch := range c.Channels {
		if ch.Variant == nil {
			continue
		}
		base := ch.Base()
		// An unresolved channel names no PDO entry.
		v, _ := ch.Variant.(EntryWriteChannel)
		e := slotEntry{
			key: base.Key, position: i, slave: base.Device, disabled: base.Disabled,
			index: v.Index, subIndex: v.SubIndex, dataType: v.DataType,
			dataTypes: outputTypes(lo.FromPtr(v.DataType)),
		}
		named := func(suffix string) func(slave.Slave) string {
			return func(s slave.Slave) string {
				return entryName(
					s,
					lo.Map(
						s.PDOs.Outputs,
						func(e slave.OutputEntry, _ int) slave.PDOEntry {
							return e.PDOEntry
						},
					),
					v.Index,
					v.SubIndex,
				) + suffix
			}
		}
		cmd, err := slaves.slot(
			ctx, e, "cmd_channel", base.CmdChannel, base.CmdChannelName, named("_cmd"),
		)
		if err != nil {
			return nil, err
		}
		state, err := slaves.slot(
			ctx, e, "state_channel", base.StateChannel, base.StateChannelName,
			named("_state"),
		)
		if err != nil {
			return nil, err
		}
		// The Driver skips a command that it cannot convert, and casts a state to the
		// type of its channel.
		cmd.AnyKind, state.AnyKind = true, true
		slots = append(slots, cmd, state)
	}
	return slots, nil
}
