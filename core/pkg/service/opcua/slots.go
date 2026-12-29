// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package opcua

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// nodeTypes returns the data types that the channel of a node of type dt may have. The
// Driver converts between numbers. A uint8 or a boolean channel fits only a node of one
// of these types, since it loses the numbers of any other.
func nodeTypes(dt telem.DataType) []telem.DataType {
	switch {
	case dt == telem.TimestampT:
		return []telem.DataType{dt, telem.Int64T}
	case dt == telem.UUIDT:
		return []telem.DataType{dt, telem.StringT}
	case dt == telem.BooleanT || dt == telem.Uint8T:
		return config.SwitchTypes()
	case config.IsNumber(dt):
		return config.AnalogTypes()
	default:
		return []telem.DataType{dt}
	}
}

// entryType returns the data type of an entry that stores dt and holds a channel of
// type
// held, which is empty when it holds none. The Driver reads and writes in the type of
// the channel, and a client stores float32 for a script that names no type, so a
// channel
// that dt does not accept gives the type.
func entryType(dt, held telem.DataType) telem.DataType {
	if held == "" || slices.Contains(nodeTypes(dt), held) {
		return dt
	}
	return held
}

func checkServer(key *server.Key) error {
	if key != nil {
		return nil
	}
	return validate.PathedError(
		errors.Wrap(validate.ErrValidation, "choose a server"), "device",
	)
}

// slot returns the slot of the channel key held in field of ch, the entry i of a
// config. dataType is the type of the entry.
func slot(
	ch BaseChannel,
	i int,
	field string,
	held channel.Key,
	dataType telem.DataType,
	name string,
) config.Slot {
	entry := ch.NodeID
	if ch.NodeName != "" {
		entry = fmt.Sprintf("%s (%s)", ch.NodeName, ch.NodeID)
	}
	s := config.Slot{
		Path:     []string{"channels", ch.Key, field},
		Position: []string{"channels", strconv.Itoa(i), field},
		Channel:  held,
		Entry:    entry,
		Name:     cmp.Or(ch.Name, name),
		DataType: dataType,
		Accepts:  nodeTypes(dataType),
		Converts: config.IsNumber(dataType),
		Disabled: ch.Disabled,
	}
	if ch.Name == "" && ch.NodeName == "" {
		s.Name = ""
		s.Unnamed = validate.PathedError(
			errors.Wrapf(
				validate.ErrValidation,
				"enter a name for the channel of node %q", ch.NodeID,
			),
			"channels", strconv.Itoa(i), "name",
		)
	}
	return s
}

// readSlots returns a function that returns the channel of each input of a config, and
// after it the channel of its raw readings when the input saves them.
func readSlots(channels *channel.Service) config.SlotsFunc[*ReadConfig] {
	return func(
		ctx context.Context,
		snap gorp.Snapshot,
		c *ReadConfig,
	) ([]config.Slot, error) {
		if err := checkServer(c.Device); err != nil {
			return nil, err
		}
		keys := make(set.Set[channel.Key], len(c.Channels))
		for _, ch := range c.Channels {
			keys.Add(ch.Channel)
		}
		held, err := config.ChannelTypes(ctx, snap, channels, keys)
		if err != nil {
			return nil, err
		}
		slots := make([]config.Slot, 0, len(c.Channels))
		for i, ch := range c.Channels {
			dataType := ch.DataType
			scaled := ch.Scale != nil && config.IsNumber(dataType)
			if scaled {
				dataType = telem.Float64T
			} else {
				dataType = entryType(dataType, held[ch.Channel])
			}
			s := slot(
				ch.BaseChannel, i, "channel", ch.Channel, dataType,
				channel.EscapeName(ch.NodeName),
			)
			if scaled {
				s = s.Scaled()
			}
			if ch.Field != "" {
				s.Entry = ch.Field + " of " + s.Entry
			}
			s.Exclusive = true
			slots = append(slots, s)
			if ch.Raw != nil {
				slots = append(slots, s.Raw(ch.Raw.Channel))
			}
		}
		return slots, nil
	}
}

// writeSlots returns a function that returns the command channel of each output of a
// config.
func writeSlots(channels *channel.Service) config.SlotsFunc[*WriteConfig] {
	return func(
		ctx context.Context,
		snap gorp.Snapshot,
		c *WriteConfig,
	) ([]config.Slot, error) {
		if err := checkServer(c.Device); err != nil {
			return nil, err
		}
		keys := make(set.Set[channel.Key], len(c.Channels))
		for _, ch := range c.Channels {
			keys.Add(ch.CmdChannel)
		}
		held, err := config.ChannelTypes(ctx, snap, channels, keys)
		if err != nil {
			return nil, err
		}
		slots := make([]config.Slot, len(c.Channels))
		for i, ch := range c.Channels {
			slots[i] = slot(
				ch.BaseChannel, i, "cmd_channel", ch.CmdChannel,
				entryType(ch.DataType, held[ch.CmdChannel]),
				channel.EscapeName(ch.NodeName)+"_cmd",
			)
			slots[i].Exclusive = true
		}
		return slots, nil
	}
}
