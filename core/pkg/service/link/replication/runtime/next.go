// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package runtime

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/engine"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/writer"
	"github.com/synnaxlabs/x/telem"
)

// next is what the start of a copy needs from the other Core. The copy before it gets
// that while it still sends, so that live samples wait only for the change of writers.
type next struct {
	target
	held holdings
	// adopted holds the times of the copies from before the progress.
	adopted map[channel.Key][]telem.TimeRange
	streams *writer.Dialed
	// copies are those of held, with the units of mirrored, and refusedUnits says why
	// the other Core refused the units of some.
	copies       map[channel.Key]engine.Copy
	mirrored     map[channel.Key]channel.Channel
	refusedUnits map[channel.Key]string
	// isTaken is true once an engine has the copies.
	isTaken bool
}

// ahead makes what the next start needs on the other Core, and changes nothing of the
// progress, which the copy to to still uses. It returns errChanged when the next start
// must do that on its own.
func (w *worker) ahead(ctx context.Context, there *there, to target) (*next, error) {
	if err := to.check(ctx, there); err != nil {
		return nil, err
	}
	p, err := w.cfg.newPlacement(ctx, w.link)
	if err != nil {
		return nil, err
	}
	held, err := there.holdings(ctx, to.id.StoreKey)
	if err != nil {
		return nil, err
	}
	for _, c := range p.here {
		// The other Core refuses these changes while the copy has a writer.
		if ch, ok := held.copies[c.Key()]; ok &&
			(ch.DataType != c.DataType || c.isReduced() && !ch.Reduced) {
			return nil, errChanged
		}
	}
	var unknown []copied
	p.paired, unknown = to.progress.next(p.here, held)
	adopted, err := there.timesOf(ctx, held.copies, to.progress.older(p.here, held))
	if err != nil {
		return nil, err
	}
	if err = there.makeCopies(ctx, p, held, unknown); err != nil {
		return nil, err
	}
	if held.copies, err = to.held(ctx, there); err != nil {
		return nil, err
	}
	n := &next{
		id: to.id, progress: to.progress, placement: p,
		held:    held,
		adopted: adopted,
		streams: writer.NewDialed(there.Stream),
	}
	if n.copies, n.mirrored, n.refusedUnits, err = w.mirrorCopies(
		ctx, there, p.here, held.copies,
	); err != nil {
		return nil, err
	}
	if lo.SomeBy(lo.Values(n.copies), engine.Copy.HoldsSamples) {
		err = n.streams.Dial(ctx)
	}
	if err != nil {
		return nil, err
	}
	return n, nil
}

// adopt makes the progress that of the start in n. The copy before it must have ended.
func (w *worker) adopt(ctx context.Context, n *next) (target, error) {
	progress, err := w.progress.claim(
		ctx, n.id.ClusterKey, w.link, n.destination,
	)
	if err != nil {
		return target{}, err
	}
	n.progress = progress
	progress.cover(n.placement)
	unknown := progress.know(n.here, n.stored, n.held, n.adopted)
	progress.begin(n.pairs(), lo.Filter(unknown, func(c copied, _ int) bool {
		return lo.HasKey(n.held.copies, c.Key())
	}), n.adopted)
	n.layout = nil
	return n.target, nil
}

// dialed returns the open streams of n, if any.
func (n *next) dialed() *writer.Dialed {
	if n == nil {
		return nil
	}
	return n.streams
}

// take returns n once, for the first copies of an engine, and then nil.
func (n *next) take() *next {
	if n == nil || n.isTaken {
		return nil
	}
	n.isTaken = true
	return n
}

// close ends the streams that no writer took.
func (n *next) close() {
	if n != nil {
		n.streams.Close()
	}
}
