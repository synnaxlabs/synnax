// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer

import (
	"context"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	taskconfig "github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// isCommand reports whether use sends each sample of its channel to hardware, or is a
// command of a person. A task that sends to another system, such as an MQTT broker,
// also sends plain data, so its use is not one.
func isCommand(use channel.Use) bool {
	if use.Direction == channel.DirectionWrite {
		return use.Holder.Table == string(resource.TypeSchematic)
	}
	switch use.Holder.Table {
	case taskconfig.TableName("ni_analog_write"),
		taskconfig.TableName("ni_digital_write"),
		taskconfig.TableName("labjack_write"),
		taskconfig.TableName("modbus_write"),
		taskconfig.TableName("opc_write"),
		taskconfig.TableName("ethercat_write"),
		string(resource.TypeCANBus),
		string(resource.TypeSerialPort),
		string(resource.TypeTCPServer),
		string(resource.TypeUDPSocket):
		return true
	default:
		return false
	}
}

// commands returns the channels of keys that carry commands, as snap sees them: those
// with a use that isCommand accepts, and those that a calculation reads whose output is
// such a channel.
func (s *Service) commands(
	ctx context.Context,
	snap gorp.Snapshot,
	keys channel.Keys,
) (channel.Keys, error) {
	var (
		seen = set.New(keys...)
		// found holds the commands that readBy has not followed back yet.
		found channel.Keys
		// readBy holds the channels that the calculation of each output reads.
		readBy = make(map[channel.Key]channel.Keys)
	)
	for level := keys; len(level) > 0; {
		uses, err := s.cfg.Channel.Uses(ctx, snap, level)
		if err != nil {
			return nil, err
		}
		reads := make(map[calculation.Key]channel.Keys)
		for i, key := range level {
			for _, use := range uses[i] {
				switch {
				case isCommand(use):
					found = append(found, key)
				case use.Direction == channel.DirectionRead &&
					use.Holder.Table == string(resource.TypeCalculation):
					calc, err := uuid.Parse(use.Holder.Key)
					if err != nil {
						return nil, errors.Wrapf(err, "calculation of channel %d", key)
					}
					reads[calc] = append(reads[calc], key)
				}
			}
		}
		if level = nil; len(reads) == 0 || s.cfg.Calculation == nil {
			continue
		}
		var calcs []calculation.Calculation
		if err = s.cfg.Calculation.NewRetrieve().
			Where(calculation.MatchKeys(lo.Keys(reads)...)).
			Entries(&calcs).
			Exec(ctx, snap); err != nil {
			return nil, err
		}
		for _, c := range calcs {
			readBy[c.Output] = append(readBy[c.Output], reads[c.Key]...)
			if !seen.Contains(c.Output) {
				seen.Add(c.Output)
				level = append(level, c.Output)
			}
		}
	}
	commands := make(set.Set[channel.Key], len(found))
	for len(found) > 0 {
		key := found[len(found)-1]
		found = found[:len(found)-1]
		if !commands.Contains(key) {
			commands.Add(key)
			found = append(found, readBy[key]...)
		}
	}
	return lo.Filter(keys, func(k channel.Key, _ int) bool {
		return commands.Contains(k)
	}), nil
}
