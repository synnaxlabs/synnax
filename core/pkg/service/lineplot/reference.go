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
	"context"
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	v10 "github.com/synnaxlabs/synnax/pkg/service/lineplot/versions/v10"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

const channelTable = string(resource.TypeChannel)

// channelsReference returns the reference from a line plot to the channels on its axes.
// A deleted channel stays on its axes. A retarget keeps the style of each line.
func channelsReference() *gorp.KeyReference[Key, *LinePlot, channel.Key] {
	return gorp.NewKeyReference(gorp.KeyReferenceConfig[Key, *LinePlot, channel.Key]{
		Name:     "channels",
		Table:    channelTable,
		OnDelete: gorp.Weak,
		Kind:     gorp.Use,
		Tag:      channel.DirectionRead.Tag(),
		Targets: func(p *LinePlot) []channel.Key {
			c := p.Channels
			keys := slices.Concat([]channel.Key{c.X1, c.X2}, c.Y1, c.Y2, c.Y3, c.Y4)
			return slices.DeleteFunc(keys, func(k channel.Key) bool { return k == 0 })
		},
		Detach:   detachChannel,
		Retarget: retargetChannels,
	})
}

// detachChannel removes t from the axes of p and from the lines that plot it. Lines
// against t plot against time and keep their styles.
func detachChannel(p *LinePlot, t channel.Key) {
	held := func(k channel.Key) bool { return k == t }
	c := &p.Channels
	if held(c.X1) {
		c.X1 = 0
		for i := range p.Lines {
			if held(p.Lines[i].XChannel) {
				p.Lines[i].XChannel = 0
			}
		}
	}
	if held(c.X2) {
		c.X2 = 0
	}
	for _, y := range []*[]channel.Key{&c.Y1, &c.Y2, &c.Y3, &c.Y4} {
		*y = slices.DeleteFunc(*y, held)
	}
	p.Lines = v10.ReconcileLines(p.Key, p.Channels, p.Lines)
}

// retargetChannels moves the axes and lines of p from each channel that to holds to the
// channel it maps to. When an axis already plots the new channel, its line stays and
// the moved line is dropped.
func retargetChannels(
	_ context.Context,
	_ gorp.Tx,
	p *LinePlot,
	to map[channel.Key]channel.Key,
) error {
	move := func(k *channel.Key) bool {
		t, ok := to[*k]
		if ok {
			*k = t
		}
		return ok
	}
	c := &p.Channels
	move(&c.X1)
	move(&c.X2)
	for _, y := range []*[]channel.Key{&c.Y1, &c.Y2, &c.Y3, &c.Y4} {
		*y = gorp.RetargetEach(
			*y,
			to,
			func(k channel.Key) channel.Key { return k },
			func(k *channel.Key, t channel.Key) { *k = t },
		)
	}
	// ReconcileLines keeps the first line of a channel, so the moved lines go last.
	lines, moved := make([]Line, 0, len(p.Lines)), make([]Line, 0, len(p.Lines))
	for _, l := range p.Lines {
		move(&l.XChannel)
		if move(&l.YChannel) {
			moved = append(moved, l)
		} else {
			lines = append(lines, l)
		}
	}
	p.Lines = v10.ReconcileLines(p.Key, p.Channels, append(lines, moved...))
	return nil
}
