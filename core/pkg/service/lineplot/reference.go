// Copyright 2027 Synnax Labs, Inc.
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
	v11 "github.com/synnaxlabs/synnax/pkg/service/lineplot/versions/v11"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

const channelTable = string(resource.TypeChannel)

// channelsReference returns the reference from a line plot to the channels on its axes.
// A deleted channel stays on its axes. A retarget keeps the style of each line and
// matches the x1 kind to the new x1 channel.
func (s *Service) channelsReference() *gorp.KeyReference[Key, *LinePlot, channel.Key] {
	return gorp.NewKeyReference(gorp.KeyReferenceConfig[Key, *LinePlot, channel.Key]{
		Name:     "channels",
		Table:    channelTable,
		OnDelete: gorp.Weak,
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
		Detach:   detachChannel,
		Retarget: s.retargetChannels,
	})
}

// detachChannel removes t from the axes of p and drops its lines. When t is the x1
// channel, the lines plot against absolute time with auto bounds and keep their styles.
func detachChannel(p *LinePlot, t channel.Key) {
	held := func(k channel.Key) bool { return k == t }
	c := &p.Channels
	if c.X1 != nil && held(*c.X1) {
		c.X1 = nil
		x := &p.Axes.X1
		setXKind(x, absoluteTime())
		x.Bounds = nil
		x.ManualBounds = ManualBounds{}
	}
	for _, y := range []*[]channel.Key{&c.Y1, &c.Y2, &c.Y3, &c.Y4} {
		*y = slices.DeleteFunc(*y, held)
	}
	p.Lines = v11.ReconcileLines(p.Key, p.Channels, p.Lines)
}

// retargetChannels moves the axes and lines of p from each channel that to holds to the
// channel it maps to. When an axis already plots the new channel, its line stays and
// the moved line is dropped. A new x1 channel of another kind resets the x1 bounds.
func (s *Service) retargetChannels(
	ctx context.Context,
	tx gorp.Tx,
	p *LinePlot,
	to map[channel.Key]channel.Key,
) error {
	c := &p.Channels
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
		if t, ok := to[l.YChannel]; ok {
			l.YChannel = t
			moved = append(moved, l)
		} else {
			lines = append(lines, l)
		}
	}
	xMoved := false
	if c.X1 != nil {
		if t, ok := to[*c.X1]; ok {
			c.X1, xMoved = &t, true
		}
	}
	p.Lines = v11.ReconcileLines(p.Key, p.Channels, append(lines, moved...))
	if !xMoved {
		return nil
	}
	var err error
	*p, _, err = s.NewWriter(tx).synced(ctx, *p, true)
	return err
}
