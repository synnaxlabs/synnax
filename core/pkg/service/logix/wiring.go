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
	"context"
	"strings"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/common/wiring"
	"github.com/synnaxlabs/synnax/pkg/service/logix/controller"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
)

// The controller ignores the case of a tag name.
func readPlace(tag string) string { return "read of " + strings.ToLower(tag) }

func writePlace(tag string) string { return "write of " + strings.ToLower(tag) }

// places returns a wiring.Reader of the Logix controllers that controllers holds.
func places(controllers *controller.Service) wiring.Reader {
	return func(
		ctx context.Context,
		snap gorp.Snapshot,
		key controller.Key,
	) (wiring.Places, error) {
		var c controller.Controller
		if err := controllers.NewRetrieve().
			Where(controller.MatchKeys(key)).
			Entry(&c).
			Exec(ctx, snap); err != nil {
			return nil, err
		}
		places := make(wiring.Places)
		for _, r := range c.Reads {
			places.Add(readPlace(r.Tag), r.Channel)
		}
		for _, w := range c.Writes {
			places.Add(writePlace(w.Tag), w.Channel)
		}
		return places, nil
	}
}

func readSlots(c *ReadConfig) []wiring.Slot {
	dev := config.DeviceID(c.Device, controller.ResourceID)
	slots := make([]wiring.Slot, len(c.Channels))
	for i := range c.Channels {
		ch := &c.Channels[i]
		slots[i] = wiring.Slot{
			Device:  dev,
			Place:   readPlace(ch.Tag),
			Path:    wiring.EntryPath(i, "channel"),
			Channel: ch.Channel,
			Set:     func(key channel.Key) { ch.Channel = key },
		}
	}
	return slots
}

func writeSlots(c *WriteConfig) []wiring.Slot {
	dev := config.DeviceID(c.Device, controller.ResourceID)
	slots := make([]wiring.Slot, len(c.Channels))
	for i := range c.Channels {
		ch := &c.Channels[i]
		slots[i] = wiring.Slot{
			Device:  dev,
			Place:   writePlace(ch.Tag),
			Path:    wiring.EntryPath(i, "cmd_channel"),
			Channel: ch.CmdChannel,
			Set:     func(key channel.Key) { ch.CmdChannel = key },
		}
	}
	return slots
}
