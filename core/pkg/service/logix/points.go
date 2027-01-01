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
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/logix/controller"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
)

// readPoints returns the tag that c reads each channel from.
func readPoints(c *ReadConfig) []config.Point {
	dev := config.DeviceID(c.Device, controller.ResourceID)
	return lo.FlatMap(c.Channels, func(ch ReadChannel, _ int) []config.Point {
		return config.InputPoints(ch.Channel, ch.Raw, config.Point{
			Entry:    ch.Key,
			Device:   dev,
			Address:  ch.Tag,
			Disabled: ch.Disabled,
		})
	})
}

// writePoints returns the tag that c writes the commands of each channel to.
func writePoints(c *WriteConfig) []config.Point {
	dev := config.DeviceID(c.Device, controller.ResourceID)
	return lo.Map(c.Channels, func(ch WriteChannel, _ int) config.Point {
		return config.Point{
			Entry:    ch.Key,
			Channel:  ch.CmdChannel,
			Device:   dev,
			Address:  ch.Tag,
			Disabled: ch.Disabled,
		}
	})
}
