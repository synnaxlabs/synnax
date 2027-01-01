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

// UnitsOf returns the unit in which t writes each of keys, for the Units and UnitKeys
// of a writer config: the text of the unit that t states, else the key of the one that
// the channel had when ChannelSlots was set. A writer that opens after a deploy gave
// the channel another unit then still writes the same one. A channel with no unit is in
// neither map. The caller must have set ChannelSlots.
func UnitsOf(
	t Task,
	keys channel.Keys,
) (texts map[channel.Key]string, unitKeys map[channel.Key]uint16) {
	texts, unitKeys = make(map[channel.Key]string), make(map[channel.Key]uint16)
	for _, slot := range t.ChannelSlots {
		if slot.Channel == nil || !slices.Contains(keys, *slot.Channel) {
			continue
		}
		if slot.Unit != "" {
			texts[*slot.Channel] = slot.Unit
		} else if slot.UnitKey != nil {
			unitKeys[*slot.Channel] = uint16(*slot.UnitKey)
		}
	}
	return texts, unitKeys
}
