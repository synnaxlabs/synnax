// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ethercat

import (
	"fmt"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
)

// entryAddress names the object dictionary entry at index and subIndex.
func entryAddress(index uint16, subIndex uint8) string {
	return fmt.Sprintf("0x%04X:%02X", index, subIndex)
}

// readPoints returns the process data entry that c reads each channel from.
func readPoints(c *ReadConfig) []config.Point {
	return lo.FlatMap(c.Channels, func(ch ReadChannel, _ int) []config.Point {
		if ch.Variant == nil {
			return nil
		}
		base := ch.Base()
		p := config.Point{
			Entry:    base.Key,
			Device:   config.DeviceID(base.Device, slave.ResourceID),
			Disabled: base.Disabled,
		}
		var raw *scale.RawReadings
		switch v := ch.Variant.(type) {
		case EntryReadChannel:
			p.Address, raw = entryAddress(v.Index, v.SubIndex), v.Raw
		case UnresolvedReadChannel:
			p.Address = v.PDO
		}
		return config.InputPoints(base.Channel, raw, p)
	})
}

// writePoints returns the process data entry that c drives with the command channel of
// each entry and reports on its state channel.
func writePoints(c *WriteConfig) []config.Point {
	return lo.FlatMap(c.Channels, func(ch WriteChannel, _ int) []config.Point {
		if ch.Variant == nil {
			return nil
		}
		base := ch.Base()
		p := config.Point{
			Entry:    base.Key,
			Device:   config.DeviceID(base.Device, slave.ResourceID),
			Disabled: base.Disabled,
		}
		switch v := ch.Variant.(type) {
		case EntryWriteChannel:
			p.Address = entryAddress(v.Index, v.SubIndex)
		case UnresolvedWriteChannel:
			p.Address = v.PDO
		}
		return config.CommandPoints(base.CmdChannel, base.StateChannel, p)
	})
}
