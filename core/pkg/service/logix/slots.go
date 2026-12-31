// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package logix

import (
	"context"
	"regexp"
	"slices"
	"strconv"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// programPrefix starts the tag of a program, before the name of the program.
var programPrefix = regexp.MustCompile(`(?i)^Program:`)

// slot returns the slot of the channel key held in field of ch, the entry i of a
// config. An entry with no data type takes heldType, the type of that channel, which is
// empty when unknown. The default name of the channel is the tag and suffix.
func slot(
	ch BaseChannel,
	i int,
	field string,
	held channel.Key,
	heldType telem.DataType,
	suffix string,
) config.Slot {
	accepts := config.SwitchTypes()
	// No tag holds text, so the error for such a channel asks for a number.
	if !slices.Contains(accepts, heldType) {
		heldType = ""
	}
	s := config.EntrySlot(ch.Key, i, field, "name")
	s.Channel, s.Entry, s.Disabled = held, ch.Tag, ch.Disabled
	s.Name = ch.Name
	if ch.Tag == "" {
		s.NotReady = validate.PathedError(
			errors.Wrap(validate.ErrValidation, "choose a tag"),
			"channels", strconv.Itoa(i), "tag",
		)
	} else if s.Name == "" {
		tag := programPrefix.ReplaceAllString(ch.Tag, "")
		s.Name = channel.EscapeName(tag) + suffix
	}
	s.DataType = config.EntryType(ch.DataType, heldType)
	s.Accepts, s.Converts = accepts, true
	return s
}

// readSlots returns the channel of each input of c, and after it the channel of its raw
// readings when the input saves them.
func readSlots(channels *channel.Service) config.SlotsFunc[*ReadConfig] {
	return func(
		ctx context.Context,
		snap gorp.Snapshot,
		c *ReadConfig,
	) ([]config.Slot, error) {
		if err := config.CheckChosen(c.Device, "controller"); err != nil {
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
			s := slot(ch.BaseChannel, i, "channel", ch.Channel, held[ch.Channel], "")
			s.Scale = ch.Scale
			if ch.Scale != nil {
				// The Driver scales a boolean tag too when its channel is a float.
				s.DataType = telem.Float64T
			}
			s = s.Input()
			slots = append(slots, s)
			if ch.Raw != nil {
				slots = append(slots, s.Raw(ch.Raw.Channel))
			}
		}
		return slots, nil
	}
}

// writeSlots returns the command channel of each output of c.
func writeSlots(
	_ context.Context,
	_ gorp.Snapshot,
	c *WriteConfig,
) ([]config.Slot, error) {
	if err := config.CheckChosen(c.Device, "controller"); err != nil {
		return nil, err
	}
	slots := make([]config.Slot, len(c.Channels))
	for i, ch := range c.Channels {
		slots[i] = slot(ch.BaseChannel, i, "cmd_channel", ch.CmdChannel, "", "_cmd")
		slots[i].Exclusive, slots[i].Command = true, true
	}
	return slots, nil
}
