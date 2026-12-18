// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package lineplot

import (
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	v11 "github.com/synnaxlabs/synnax/pkg/service/lineplot/versions/v11"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

const channelTable = string(resource.TypeChannel)

// channelsReference returns the reference from a line plot to the channels on its axes.
// Deleting a channel removes it from every axis and drops its lines. Deleting the x1
// channel plots the lines against absolute time with auto bounds and keeps their
// styles.
func channelsReference() *gorp.KeyReference[Key, *LinePlot, channel.Key] {
	return gorp.NewKeyReference(gorp.KeyReferenceConfig[Key, *LinePlot, channel.Key]{
		Name:     "channels",
		Table:    channelTable,
		OnDelete: gorp.Detach,
		Kind:     gorp.Use,
		Tag:      channel.DirectionRead.Tag(),
		Targets: func(p *LinePlot) []channel.Key {
			c := p.Channels
			keys := slices.Concat(c.Y1, c.Y2, c.Y3, c.Y4)
			if c.X1 != nil {
				keys = append(keys, *c.X1)
			}
			return slices.DeleteFunc(keys, func(k channel.Key) bool { return k == 0 })
		},
		Detach: detachChannel,
	})
}

// detachChannel removes t from the axes of p and from the lines that plot it.
func detachChannel(p *LinePlot, t channel.Key) {
	held := func(k channel.Key) bool { return k == t }
	c := &p.Channels
	if c.X1 != nil && held(*c.X1) {
		c.X1 = nil
		x := &p.Axes.X1
		x.Kind = absoluteTime()
		x.Bounds = nil
		x.ManualBounds = ManualBounds{}
	}
	for _, y := range []*[]channel.Key{&c.Y1, &c.Y2, &c.Y3, &c.Y4} {
		*y = slices.DeleteFunc(*y, held)
	}
	p.Lines = v11.ReconcileLines(p.Key, p.Channels, p.Lines)
}
