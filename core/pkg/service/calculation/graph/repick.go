// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package graph

import (
	"context"
	"fmt"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// takeRepick removes and returns the Repick that the Graph holds for output, or nil
// when it holds none.
func (g *Graph) takeRepick(output channel.Key) *calculation.Repick {
	g.outputs.Lock()
	defer g.outputs.Unlock()
	r, ok := g.outputs.repicks[output]
	if !ok {
		return nil
	}
	delete(g.outputs.repicks, output)
	return &r
}

// announceRepick sets a status of variant info on c, which writes ch, that names the
// primary input that r replaced and the one it picked. It sets none when c no longer
// holds the primary that r picked, when c reads the replaced primary again and it has a
// clock, or when a channel that the status names no longer exists.
func (g *Graph) announceRepick(
	ctx context.Context,
	tx gorp.Tx,
	ch channel.Channel,
	c calculation.Calculation,
	r calculation.Repick,
) {
	to := lo.FromPtr(r.To)
	if to != lo.FromPtr(c.Primary) || to == r.From {
		return
	}
	from, ok := g.repickChannel(ctx, tx, c, r.From)
	if !ok {
		return
	}
	read := slices.Contains(c.Reads, r.From)
	if read && g.hasClock(ctx, tx, c, from) {
		return
	}
	description := fmt.Sprintf(
		"The expression no longer reads %s, and it reads no other channel, so the "+
			"calculation has no primary input.",
		from.Name,
	)
	if r.To != nil {
		picked, ok := g.repickChannel(ctx, tx, c, to)
		if !ok {
			return
		}
		description = fmt.Sprintf(
			"The expression no longer reads %s, so %s is the primary input now.",
			from.Name,
			picked.Name,
		)
		if read {
			description = fmt.Sprintf(
				"Channel %s has no stored timestamps while another input has them, so "+
					"%s is the primary input now.",
				from.Name,
				picked.Name,
			)
		}
	}
	g.setNodeStatus(ctx, tx, &calculation.Status{
		Owner:       new(calculation.ResourceID(c.Key)),
		Name:        ch.Name,
		Variant:     status.VariantInfo,
		Message:     "Primary input changed",
		Description: description,
		Time:        telem.Now(),
	})
}

// hasClock returns true when ch, a read of c, has a clock: it has an index, and it is
// not a calculation whose reads reach no stored channel. A failed read of ch's inputs
// logs a warning and returns true, so no status names ch.
func (g *Graph) hasClock(
	ctx context.Context,
	tx gorp.Tx,
	c calculation.Calculation,
	ch channel.Channel,
) bool {
	if ch.Index() == 0 {
		return false
	}
	unclocked, err := g.calculations.Unclocked(ctx, tx, channel.Keys{ch.Key()})
	if err != nil {
		g.L.Warn(
			"failed to read the inputs of a replaced primary input",
			zap.Stringer("output", c.Output),
			zap.Stringer("channel", ch.Key()),
			zap.Error(err),
		)
		return true
	}
	return !unclocked.Contains(ch.Key())
}

// holdsRepick reports whether the stored status of c is the one that announceRepick
// sets: the only status of variant info that a calculation gets.
func (g *Graph) holdsRepick(
	ctx context.Context,
	snap gorp.Snapshot,
	c calculation.Calculation,
) (bool, error) {
	stored, found, err := g.statusOf(ctx, snap, c)
	return found && stored.Variant == status.VariantInfo, err
}

// clearExceptRepick deletes the status of c unless announceRepick set it. That status
// describes the definition of c, so a start of the runtime or of the Graph keeps it.
func (g *Graph) clearExceptRepick(
	ctx context.Context,
	tx gorp.Tx,
	c calculation.Calculation,
) error {
	repicked, err := g.holdsRepick(ctx, tx, c)
	if err != nil || repicked {
		return err
	}
	return g.status.NewWriter(tx).DeleteOwned(ctx, calculation.ResourceID(c.Key))
}

// clearRepick deletes the status that announceRepick set on c when held, the
// calculation that the Graph held for c, has another primary: the status names a
// primary that c no longer holds. It keeps any other status.
func (g *Graph) clearRepick(
	ctx context.Context,
	tx gorp.Tx,
	c calculation.Calculation,
	held calculation.Calculation,
) {
	if lo.FromPtr(held.Primary) == lo.FromPtr(c.Primary) {
		return
	}
	repicked, err := g.holdsRepick(ctx, tx, c)
	if err == nil && repicked {
		err = g.status.NewWriter(tx).DeleteOwned(ctx, calculation.ResourceID(c.Key))
	}
	if err != nil {
		g.L.Warn(
			"failed to clear the primary input status of a calculation",
			zap.Stringer("channel", c.Output),
			zap.Error(err),
		)
	}
}

// repickChannel returns the channel with key that the Repick of c names, and false when
// it no longer exists or fails to read, which it logs.
func (g *Graph) repickChannel(
	ctx context.Context,
	tx gorp.Tx,
	c calculation.Calculation,
	key channel.Key,
) (channel.Channel, bool) {
	ch, found, err := g.fetchChannel(ctx, tx, key)
	if err != nil {
		g.L.Warn(
			"failed to read a channel that a new primary input status names",
			zap.Stringer("output", c.Output),
			zap.Stringer("channel", key),
			zap.Error(err),
		)
	}
	return ch, found
}
