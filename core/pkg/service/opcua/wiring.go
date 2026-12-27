// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package opcua

import (
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/common/wiring"
	"github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
)

// readSlots leaves out a channel whose node names its namespace by an index.
func readSlots(c *ReadConfig) []wiring.Slot {
	dev := config.DeviceID(c.Device, server.ResourceID)
	slots := make([]wiring.Slot, 0, len(c.Channels))
	for i := range c.Channels {
		ch := &c.Channels[i]
		place, ok := server.ReadPlace(ch.NodeID, ch.Field)
		if !ok {
			continue
		}
		slots = append(slots, wiring.Slot{
			Device:  dev,
			Place:   place,
			Path:    wiring.EntryPath(i, "channel"),
			Channel: ch.Channel,
			Set:     func(key channel.Key) { ch.Channel = key },
		})
	}
	return slots
}

// writeSlots leaves out a channel whose node names its namespace by an index.
func writeSlots(c *WriteConfig) []wiring.Slot {
	dev := config.DeviceID(c.Device, server.ResourceID)
	slots := make([]wiring.Slot, 0, len(c.Channels))
	for i := range c.Channels {
		ch := &c.Channels[i]
		place, ok := server.WritePlace(ch.NodeID)
		if !ok {
			continue
		}
		slots = append(slots, wiring.Slot{
			Device:  dev,
			Place:   place,
			Path:    wiring.EntryPath(i, "cmd_channel"),
			Channel: ch.CmdChannel,
			Set:     func(key channel.Key) { ch.CmdChannel = key },
		})
	}
	return slots
}
