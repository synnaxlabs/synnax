// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v2

import (
	"context"

	channel "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	v1 "github.com/synnaxlabs/synnax/pkg/service/ni/device/versions/v1"
)

// presentKey returns nil for the 0 that v1 stored for an unset channel.
func presentKey(key channel.Key) *channel.Key {
	if key == 0 {
		return nil
	}
	return &key
}

// MigrateAnalogInputPorts migrates v1 analog input ports, leaving unset channels
// absent.
func MigrateAnalogInputPorts(
	ctx context.Context,
	old v1.AnalogInputPorts,
) (AnalogInputPorts, error) {
	ports, err := autoMigrateAnalogInputPorts(ctx, old)
	if err != nil {
		return AnalogInputPorts{}, err
	}
	ports.Temperature = presentKey(old.Temperature)
	return ports, nil
}

// MigrateAnalogOutputChannels migrates the channels of a v1 analog output port,
// leaving unset channels absent.
func MigrateAnalogOutputChannels(
	ctx context.Context,
	old v1.AnalogOutputChannels,
) (AnalogOutputChannels, error) {
	channels, err := autoMigrateAnalogOutputChannels(ctx, old)
	if err != nil {
		return AnalogOutputChannels{}, err
	}
	channels.Command = presentKey(old.Command)
	channels.State = presentKey(old.State)
	return channels, nil
}

// MigrateCounterInputChannels migrates the channels of a v1 counter input, leaving
// unset channels absent.
func MigrateCounterInputChannels(
	ctx context.Context,
	old v1.CounterInputChannels,
) (CounterInputChannels, error) {
	channels, err := autoMigrateCounterInputChannels(ctx, old)
	if err != nil {
		return CounterInputChannels{}, err
	}
	channels.Channel = presentKey(old.Channel)
	return channels, nil
}

// MigrateDigitalInputChannels migrates the channels of a v1 digital input port.
func MigrateDigitalInputChannels(
	ctx context.Context,
	old v1.DigitalInputChannels,
) (DigitalInputChannels, error) {
	return autoMigrateDigitalInputChannels(ctx, old)
}

// MigrateDigitalOutputChannels migrates the channels of a v1 digital output port.
func MigrateDigitalOutputChannels(
	ctx context.Context,
	old v1.DigitalOutputChannels,
) (DigitalOutputChannels, error) {
	return autoMigrateDigitalOutputChannels(ctx, old)
}

// migrateDigitalOutputChannelsLines migrates the lines of a v1 digital output port. It
// leaves an unset state channel absent and drops a line with no command channel, since
// no write reaches such a line.
func migrateDigitalOutputChannelsLines(
	_ context.Context,
	old map[uint8]v1.CommandStatePair,
) map[uint8]channel.CommandStatePair {
	lines := make(map[uint8]channel.CommandStatePair, len(old))
	for line, pair := range old {
		if pair.Command == 0 {
			continue
		}
		lines[line] = channel.CommandStatePair{
			Command: pair.Command,
			State:   presentKey(pair.State),
		}
	}
	return lines
}
