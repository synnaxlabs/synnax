// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package modbus

import (
	"cmp"
	"context"
	"strconv"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// slotServer retrieves the server that names the channels of one config.
func (s *Service) slotServer(
	ctx context.Context,
	snap gorp.Snapshot,
	key *server.Key,
) (server.Server, error) {
	if key == nil {
		return server.Server{}, validate.PathedError(
			errors.Wrap(validate.ErrValidation, "choose a server"), "device",
		)
	}
	var srv server.Server
	err := s.Servers.NewRetrieve().
		Where(server.MatchKeys(*key)).
		Entry(&srv).
		Exec(ctx, snap)
	return srv, err
}

// slot returns the slot of the channel of entry i of a config on srv. address names loc
// in an error.
func slot(
	srv server.Server,
	i int,
	key, name, address string,
	held channel.Key,
	loc location,
	disabled bool,
) config.Slot {
	return config.Slot{
		Path:         []string{"channels", key, "channel"},
		Position:     []string{"channels", strconv.Itoa(i), "channel"},
		Channel:      held,
		Entry:        address + " of " + srv.Name,
		Name:         cmp.Or(name, channel.EscapeName(srv.Name)+"_"+loc.name()),
		NamePosition: []string{"channels", strconv.Itoa(i), "name"},
		DataType:     loc.newDataType(),
		Accepts:      loc.channelTypes(),
		Converts:     loc.form != stringForm,
		Disabled:     disabled,
	}
}

// readSlots returns the channel of each input of c, and after it the channel of its raw
// readings when the input saves them.
func (s *Service) readSlots(
	ctx context.Context,
	snap gorp.Snapshot,
	c *ReadConfig,
) ([]config.Slot, error) {
	srv, err := s.slotServer(ctx, snap, c.Device)
	if err != nil {
		return nil, err
	}
	slots := make([]config.Slot, 0, len(c.Channels))
	for i, ch := range c.Channels {
		loc, ok := readLocation(ch)
		if !ok {
			continue
		}
		base := ch.Base()
		in := slot(
			srv,
			i,
			base.Key,
			base.Name,
			readAddress(ch),
			base.Channel,
			loc,
			base.Disabled,
		)
		in.Exclusive = true
		var (
			scaled *scale.Key
			raw    *scale.RawReadings
		)
		switch v := ch.Variant.(type) {
		case HoldingRegisterReadChannel:
			scaled, raw = v.Scale, v.Raw
		case InputRegisterReadChannel:
			scaled, raw = v.Scale, v.Raw
		}
		if scaled != nil {
			in = in.Scaled()
		}
		in = in.Decimals()
		slots = append(slots, in)
		if raw != nil {
			slots = append(slots, in.Raw(raw.Channel))
		}
	}
	return slots, nil
}

// writeSlots returns the command channel of each output of c. Outputs may share one.
func (s *Service) writeSlots(
	ctx context.Context,
	snap gorp.Snapshot,
	c *WriteConfig,
) ([]config.Slot, error) {
	srv, err := s.slotServer(ctx, snap, c.Device)
	if err != nil {
		return nil, err
	}
	slots := make([]config.Slot, 0, len(c.Channels))
	for i, ch := range c.Channels {
		loc, ok := writeLocation(ch)
		if !ok {
			continue
		}
		base := ch.Base()
		out := slot(
			srv,
			i,
			base.Key,
			base.Name,
			writeAddress(ch),
			base.Channel,
			loc,
			base.Disabled,
		)
		if base.Name == "" {
			out.Name += "_cmd"
		}
		// The Driver skips a command that it cannot convert.
		out.Misfit = config.MisfitKeep
		slots = append(slots, out)
	}
	return slots, nil
}
