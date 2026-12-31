// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package task

import (
	"slices"

	"github.com/synnaxlabs/synnax/pkg/service/channel"
)

// UnitsOf returns the unit that t states for each of keys, for the config of a writer.
// It leaves out a channel for which t states none, which keeps the unit it has. The
// caller must have set ChannelSlots.
func UnitsOf(t Task, keys channel.Keys) map[channel.Key]string {
	units := make(map[channel.Key]string)
	for _, slot := range t.ChannelSlots {
		if slot.Channel == nil || slot.Unit == "" {
			continue
		}
		if slices.Contains(keys, *slot.Channel) {
			units[*slot.Channel] = slot.Unit
		}
	}
	return units
}
