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
	"fmt"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
)

func deviceID(key *device.Key) resource.ID {
	return config.DeviceID(key, device.ResourceID)
}

func lineAddress(port uint16, line uint8) string {
	return fmt.Sprintf("port%d/line%d", port, line)
}

// analogReadAddress names the port that ch reads. The built-in temperature sensor of a
// device has none.
func analogReadAddress(ch AIChannel) string {
	if _, ok := ch.Variant.(AITempBuiltinChannel); ok {
		return ""
	}
	return fmt.Sprintf("ai%d", aiField[uint16](ch, "Port"))
}

func analogReadPoints(c *AnalogReadConfig) []config.Point {
	return lo.FilterMap(c.Channels, func(ch AIChannel, _ int) (config.Point, bool) {
		return config.Point{
			Channel:  aiField[channel.Key](ch, "Channel"),
			Device:   deviceID(aiDevice(ch)),
			Address:  analogReadAddress(ch),
			Disabled: aiDisabled(ch),
		}, ch.Variant != nil
	})
}

func analogWritePoints(c *AnalogWriteConfig) []config.Point {
	return lo.FlatMap(c.Channels, func(ch AOChannel, _ int) []config.Point {
		var commanded CommandedAOChannel
		switch v := ch.Variant.(type) {
		case AOCurrentChannel:
			commanded = v.CommandedAOChannel
		case AOVoltageChannel:
			commanded = v.CommandedAOChannel
		default:
			return nil
		}
		base := ch.Base()
		return config.CommandPoints(
			commanded.CmdChannel,
			commanded.StateChannel,
			config.Point{
				Device:   deviceID(base.Device),
				Address:  fmt.Sprintf("ao%d", base.Port),
				Disabled: base.Disabled,
			},
		)
	})
}

func counterReadPoints(c *CounterReadConfig) []config.Point {
	return lo.FilterMap(c.Channels, func(ch CIChannel, _ int) (config.Point, bool) {
		if ch.Variant == nil {
			return config.Point{}, false
		}
		base := ch.Base()
		return config.Point{
			Channel:  base.Channel,
			Device:   deviceID(base.Device),
			Address:  fmt.Sprintf("ctr%d", base.Port),
			Disabled: base.Disabled,
		}, true
	})
}

func digitalReadPoints(c *DigitalReadConfig) []config.Point {
	return lo.Map(c.Channels, func(ch DIChannel, _ int) config.Point {
		return config.Point{
			Channel:  ch.Channel,
			Device:   deviceID(ch.Device),
			Address:  lineAddress(ch.Port, ch.Line),
			Disabled: ch.Disabled,
		}
	})
}

func digitalWritePoints(c *DigitalWriteConfig) []config.Point {
	return lo.FlatMap(c.Channels, func(ch DOChannel, _ int) []config.Point {
		return config.CommandPoints(ch.CmdChannel, ch.StateChannel, config.Point{
			Device:   deviceID(ch.Device),
			Address:  lineAddress(ch.Port, ch.Line),
			Disabled: ch.Disabled,
		})
	})
}
