// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package labjack

import (
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
)

// readPoints returns the port that c reads each channel from.
func readPoints(c *ReadConfig) []config.Point {
	dev := config.DeviceID(c.Device, device.ResourceID)
	return lo.FlatMap(c.Channels, func(ch ReadChannel, _ int) []config.Point {
		if ch.Variant == nil {
			return nil
		}
		var (
			raw   *scale.RawReadings
			needs []string
		)
		switch v := ch.Variant.(type) {
		case AnalogReadChannel:
			raw = v.Raw
		case ThermocoupleReadChannel:
			raw = v.Raw
			if strings.HasPrefix(v.CJCSource, string(portKindAnalogInput)) {
				needs = []string{v.CJCSource}
			}
		case DigitalReadChannel:
		}
		base := ch.Base()
		return config.InputPoints(base.Channel, raw, config.Point{
			Entry:    base.Key,
			Device:   dev,
			Address:  base.Port,
			Names:    namesOf(base.Port),
			Needs:    needs,
			Disabled: base.Disabled,
		})
	})
}

// writePoints returns the port that c drives with the command channel of each entry and
// reports on its state channel.
func writePoints(c *WriteConfig) []config.Point {
	dev := config.DeviceID(c.Device, device.ResourceID)
	return lo.FlatMap(c.Channels, func(ch WriteChannel, _ int) []config.Point {
		if ch.Variant == nil {
			return nil
		}
		base := ch.Base()
		return config.CommandPoints(base.CmdChannel, base.StateChannel, config.Point{
			Entry:    base.Key,
			Device:   dev,
			Address:  base.Port,
			Names:    namesOf(base.Port),
			Disabled: base.Disabled,
		})
	})
}
