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
	"github.com/synnaxlabs/synnax/pkg/service/scale"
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

// analogReadNeeds names the port of the cold junction that ch reads, if it reads one.
func analogReadNeeds(ch AIChannel) []string {
	tc, ok := ch.Variant.(AIThermocoupleChannel)
	if !ok {
		return nil
	}
	cjc, ok := tc.CJC.Variant.(ChanCJC)
	if !ok {
		return nil
	}
	return []string{fmt.Sprintf("ai%d", cjc.Port)}
}

func analogReadPoints(c *AnalogReadConfig) []config.Point {
	return lo.FlatMap(c.Channels, func(ch AIChannel, _ int) []config.Point {
		if ch.Variant == nil {
			return nil
		}
		return config.InputPoints(
			aiField[channel.Key](ch, "Channel"),
			aiField[*scale.RawReadings](ch, "Raw"),
			config.Point{
				Entry:    aiField[string](ch, "Key"),
				Device:   deviceID(aiDevice(ch)),
				Address:  analogReadAddress(ch),
				Needs:    analogReadNeeds(ch),
				Disabled: aiDisabled(ch),
			},
		)
	})
}

func analogWritePoints(c *AnalogWriteConfig) []config.Point {
	return lo.FlatMap(c.Channels, func(ch AOChannel, _ int) []config.Point {
		commanded, ok := commandedOf(ch)
		if !ok {
			return nil
		}
		base := ch.Base()
		return config.CommandPoints(
			commanded.CmdChannel,
			commanded.StateChannel,
			config.Point{
				Entry:    base.Key,
				Device:   deviceID(base.Device),
				Address:  fmt.Sprintf("ao%d", base.Port),
				Disabled: base.Disabled,
			},
		)
	})
}

// counterReadNeeds names the terminals that ch sets. DAQmx picks the other ones by the
// counter.
func counterReadNeeds(ch CIChannel) []string {
	var terminals []string
	switch v := ch.Variant.(type) {
	case CIFrequencyChannel:
		terminals = []string{v.Terminal}
	case CIEdgeCountChannel:
		terminals = []string{v.Terminal}
	case CIPeriodChannel:
		terminals = []string{v.Terminal}
	case CIPulseWidthChannel:
		terminals = []string{v.Terminal}
	case CISemiPeriodChannel:
		terminals = []string{v.Terminal}
	case CIDutyCycleChannel:
		terminals = []string{v.Terminal}
	case CITwoEdgeSepChannel:
		terminals = []string{v.FirstTerminal, v.SecondTerminal}
	case CIVelocityLinearChannel:
		terminals = []string{v.TerminalA, v.TerminalB}
	case CIVelocityAngularChannel:
		terminals = []string{v.TerminalA, v.TerminalB}
	case CIPositionLinearChannel:
		terminals = []string{v.TerminalA, v.TerminalB, v.TerminalZ}
	case CIPositionAngularChannel:
		terminals = []string{v.TerminalA, v.TerminalB, v.TerminalZ}
	}
	if terminals = lo.Compact(terminals); len(terminals) == 0 {
		return nil
	}
	return terminals
}

func counterReadPoints(c *CounterReadConfig) []config.Point {
	return lo.FlatMap(c.Channels, func(ch CIChannel, _ int) []config.Point {
		if ch.Variant == nil {
			return nil
		}
		base := ch.Base()
		return config.InputPoints(base.Channel, base.Raw, config.Point{
			Entry:    base.Key,
			Device:   deviceID(base.Device),
			Address:  fmt.Sprintf("ctr%d", base.Port),
			Needs:    counterReadNeeds(ch),
			Disabled: base.Disabled,
		})
	})
}

func digitalReadPoints(c *DigitalReadConfig) []config.Point {
	return lo.Map(c.Channels, func(ch DIChannel, _ int) config.Point {
		return config.Point{
			Entry:    ch.Key,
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
			Entry:    ch.Key,
			Device:   deviceID(ch.Device),
			Address:  lineAddress(ch.Port, ch.Line),
			Disabled: ch.Disabled,
		})
	})
}
