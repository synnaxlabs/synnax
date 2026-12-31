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
	"fmt"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
)

// readAddress names the coil, input, or register that ch reads.
func readAddress(ch ReadChannel) string {
	address := ch.Base().Address
	switch v := ch.Variant.(type) {
	case CoilReadChannel:
		return fmt.Sprintf("Coil %d", address)
	case DiscreteInputReadChannel:
		return fmt.Sprintf("Discrete input %d", address)
	case InputRegisterReadChannel, InputRegisterStringReadChannel:
		return fmt.Sprintf("Input register %d", address)
	case HoldingRegisterBitReadChannel:
		return fmt.Sprintf("Holding register %d, bit %d", address, v.Bit)
	case InputRegisterBitReadChannel:
		return fmt.Sprintf("Input register %d, bit %d", address, v.Bit)
	default:
		return fmt.Sprintf("Holding register %d", address)
	}
}

// writeAddress names the coil or register that ch writes.
func writeAddress(ch WriteChannel) string {
	address := ch.Base().Address
	switch v := ch.Variant.(type) {
	case CoilWriteChannel:
		return fmt.Sprintf("Coil %d", address)
	case HoldingRegisterBitWriteChannel:
		return fmt.Sprintf("Holding register %d, bit %d", address, v.Bit)
	default:
		return fmt.Sprintf("Holding register %d", address)
	}
}

// readPoints returns the address that c reads each channel from.
func readPoints(c *ReadConfig) []config.Point {
	dev := config.DeviceID(c.Device, server.ResourceID)
	return lo.FlatMap(c.Channels, func(ch ReadChannel, _ int) []config.Point {
		if ch.Variant == nil {
			return nil
		}
		var raw *scale.RawReadings
		switch v := ch.Variant.(type) {
		case HoldingRegisterReadChannel:
			raw = v.Raw
		case InputRegisterReadChannel:
			raw = v.Raw
		}
		base := ch.Base()
		return config.InputPoints(base.Channel, raw, config.Point{
			Entry:    base.Key,
			Device:   dev,
			Address:  readAddress(ch),
			Disabled: base.Disabled,
		})
	})
}

// writePoints returns the address that c writes the commands of each channel to.
func writePoints(c *WriteConfig) []config.Point {
	dev := config.DeviceID(c.Device, server.ResourceID)
	return lo.FilterMap(c.Channels, func(ch WriteChannel, _ int) (config.Point, bool) {
		if ch.Variant == nil {
			return config.Point{}, false
		}
		base := ch.Base()
		return config.Point{
			Entry:    base.Key,
			Channel:  base.Channel,
			Device:   dev,
			Address:  writeAddress(ch),
			Disabled: base.Disabled,
		}, true
	})
}
