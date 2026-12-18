// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package log

import (
	"context"
	"slices"
	"strconv"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

const channelTable = string(resource.TypeChannel)

// channelsReference returns the reference from a log to the channels of its entries. A
// deleted channel keeps its entry. It is written by hand because a log holds one entry
// per channel, so a retarget drops an entry whose new channel already has one.
func channelsReference() *gorp.KeyReference[Key, *Log, channel.Key] {
	return gorp.NewKeyReference(gorp.KeyReferenceConfig[Key, *Log, channel.Key]{
		Name:     "channels.channel",
		Table:    channelTable,
		OnDelete: gorp.Weak,
		Kind:     gorp.Use,
		Tag:      channel.DirectionRead.Tag(),
		Targets: func(l *Log) []channel.Key {
			keys := make([]channel.Key, len(l.Channels))
			for i, e := range l.Channels {
				keys[i] = e.Channel
			}
			return keys
		},
		Locate: func(l *Log, t channel.Key) []string {
			if i := channelEntryIndex(l.Channels, t); i != -1 {
				return []string{"channels", strconv.Itoa(i), "channel"}
			}
			return nil
		},
		Detach: func(l *Log, t channel.Key) {
			l.Channels = slices.DeleteFunc(l.Channels, func(e ChannelEntry) bool {
				return e.Channel == t
			})
		},
		Retarget: func(
			_ context.Context,
			_ gorp.Tx,
			l *Log,
			to map[channel.Key]channel.Key,
		) error {
			l.Channels = gorp.RetargetEach(
				l.Channels,
				to,
				func(e ChannelEntry) channel.Key { return e.Channel },
				func(e *ChannelEntry, t channel.Key) { e.Channel = t },
			)
			return nil
		},
	})
}
