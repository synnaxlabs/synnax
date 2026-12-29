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
	"strconv"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// isNumber returns whether samples of dt are numbers that a scale can take.
func isNumber(dt telem.DataType) bool {
	return telem.Reducible(dt) && dt != telem.TimestampT && dt != telem.BooleanT
}

// nodeTypes returns the data types that the channel of a node of type dt may have. The
// Driver converts between numbers. A uint8 or a boolean channel fits only a node of one
// of these types with no scale, since it loses the numbers of any other.
func nodeTypes(dt telem.DataType, scaled bool) []telem.DataType {
	switch {
	case dt == telem.TimestampT:
		return []telem.DataType{dt, telem.Int64T}
	case dt == telem.UUIDT:
		return []telem.DataType{dt, telem.StringT}
	case dt == telem.BooleanT || dt == telem.Uint8T && !scaled:
		return append(config.DigitalTypes(), telem.BooleanT)
	case isNumber(dt):
		return config.AnalogTypes()
	default:
		return []telem.DataType{dt}
	}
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
// config. dataType is the type of a new channel.
func slot(
	ch BaseChannel,
	i int,
	field string,
	held channel.Key,
	dataType telem.DataType,
	name string,
	scaled bool,
) config.Slot {
	entry := ch.NodeID
	if ch.NodeName != "" {
		entry = fmt.Sprintf("%s (%s)", ch.NodeName, ch.NodeID)
	}
	return config.Slot{
		Path:     []string{"channels", ch.Key, field},
		Position: []string{"channels", strconv.Itoa(i), field},
		Channel:  held,
		Entry:    entry,
		Name:     cmp.Or(ch.Name, name),
		DataType: dataType,
		Accepts:  nodeTypes(ch.DataType, scaled),
		Disabled: ch.Disabled,
	}
}

// readSlots returns the channel of each input of c, and after it the channel of its raw
// readings when the input saves them.
func readSlots(
	_ context.Context,
	_ gorp.Snapshot,
	c *ReadConfig,
) ([]config.Slot, error) {
	if err := checkServer(c.Device); err != nil {
		return nil, err
	}
	slots := make([]config.Slot, 0, len(c.Channels))
	for i, ch := range c.Channels {
		dataType := ch.DataType
		// A scaled number keeps its fraction only in a float.
		scaled := ch.Scale != nil && isNumber(dataType)
		if scaled {
			dataType = telem.Float64T
		}
		s := slot(
			ch.BaseChannel, i, "channel", ch.Channel, dataType,
			channel.EscapeName(ch.NodeName), scaled,
		)
		if ch.Field != "" {
			s.Entry = ch.Field + " of " + s.Entry
		}
		s.Exclusive = true
		slots = append(slots, s)
		if ch.Raw != nil {
			slots = append(slots, config.Slot{
				Path:      []string{"channels", ch.Key, "raw", "channel"},
				Position:  []string{"channels", strconv.Itoa(i), "raw", "channel"},
				Channel:   ch.Raw.Channel,
				Entry:     "the raw reading of " + s.Entry,
				Disabled:  ch.Disabled,
				Exclusive: true,
				RawOf:     true,
			})
		}
	}
	return slots, nil
}

// writeSlots returns the command channel of each output of c.
func writeSlots(
	_ context.Context,
	_ gorp.Snapshot,
	c *WriteConfig,
) ([]config.Slot, error) {
	if err := checkServer(c.Device); err != nil {
		return nil, err
	}
	slots := make([]config.Slot, len(c.Channels))
	for i, ch := range c.Channels {
		slots[i] = slot(
			ch.BaseChannel, i, "cmd_channel", ch.CmdChannel, ch.DataType,
			channel.EscapeName(ch.NodeName)+"_cmd", false,
		)
	}
	return slots, nil
}
