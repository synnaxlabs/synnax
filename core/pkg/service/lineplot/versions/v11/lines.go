// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v11

import (
	"github.com/samber/lo"
	channel "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v0"
	v8 "github.com/synnaxlabs/synnax/pkg/service/lineplot/versions/v8"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

var yAxisKeys = []YAxisKey{YAxisKeyY1, YAxisKeyY2, YAxisKeyY3, YAxisKeyY4}

// LineKey returns the key of the line of the plot that draws yChannel on yAxis against
// the x1 channel x, which is nil when the line plots against time.
func LineKey(plot Key, yAxis YAxisKey, yChannel channel.Key, x *channel.Key) string {
	return v8.LineKey(plot, yAxis, yChannel, lo.FromPtr(x))
}

// ReconcileLines returns the plot's line set: one line per y-channel bound to a
// y-axis. A line styles its channel across every range and x channel, so the set
// depends only on the y-axes. An existing line with the same y-axis and channel keeps
// its styling and gets the key for the plot and x1 channel. Missing lines get default
// styling, with label and color nil so they resolve from the channel name and palette.
func ReconcileLines(plot Key, channels Channels, existing []Line) []Line {
	type identity struct {
		yAxis    YAxisKey
		yChannel channel.Key
	}
	byIdentity := make(map[identity]Line, len(existing))
	for _, l := range existing {
		id := identity{l.YAxis, l.YChannel}
		if _, ok := byIdentity[id]; !ok {
			byIdentity[id] = l
		}
	}
	kept := make(set.Set[identity], len(existing))
	lines := make([]Line, 0, len(existing))
	for _, yAxis := range yAxisKeys {
		for _, yChannel := range yAxisChannels(channels, yAxis) {
			id := identity{yAxis, yChannel}
			if kept.Contains(id) {
				continue
			}
			kept.Add(id)
			l, ok := byIdentity[id]
			if !ok {
				l = Line{}
				l.SetDefaults()
				l.YAxis, l.YChannel = yAxis, yChannel
			}
			l.Key = LineKey(plot, yAxis, yChannel, channels.X1)
			lines = append(lines, l)
		}
	}
	return lines
}

func yAxisChannels(c Channels, k YAxisKey) []channel.Key {
	switch k {
	case YAxisKeyY1:
		return c.Y1
	case YAxisKeyY2:
		return c.Y2
	case YAxisKeyY3:
		return c.Y3
	case YAxisKeyY4:
		return c.Y4
	default:
		panic(errors.Newf("lineplot: unknown y-axis %q", k))
	}
}
