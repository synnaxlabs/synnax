// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package unary

import (
	"context"

	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/x/telem"
)

// maxReloads is the count of times that a move loads its domain again, or that the
// lookup of the group size of a read runs again, when deletes race it.
const maxReloads = 3

// cursor moves over the domains of the channel. Each move that loads a domain takes a
// snapshot of the index, so a read of the domain finds the stamps of the version of the
// index that the domain goes with after a later delete.
type cursor struct {
	domain.Cursor
	// data is the DB of the domains, or nil when the source of the cursor is not a
	// *domain.DB.
	data *domain.DB
	idx  *index.Domain
	// snap is the count of deletes of the index at the move that loaded the domain,
	// which names the index as the move found it.
	snap uint64
	// held is true while the cursor holds snap in the index.
	held bool
	// loaded is the count of deletes of data at which the move loaded the domain.
	loaded deleteCount
	// torn is true when deletes changed both the index and the domains during each load
	// of the move, so a read cannot tell which version of the index the domain goes
	// with.
	torn bool
}

// SeekFirst moves to the first domain in the bounds.
func (c *cursor) SeekFirst(ctx context.Context) bool {
	clock, data := c.counts()
	return c.load(ctx, clock, data, c.Cursor.SeekFirst(ctx))
}

// SeekLast moves to the last domain in the bounds.
func (c *cursor) SeekLast(ctx context.Context) bool {
	clock, data := c.counts()
	return c.load(ctx, clock, data, c.Cursor.SeekLast(ctx))
}

// SeekLE moves to the domain that holds stamp, or else to the last domain before it.
func (c *cursor) SeekLE(ctx context.Context, stamp telem.TimeStamp) bool {
	clock, data := c.counts()
	return c.load(ctx, clock, data, c.Cursor.SeekLE(ctx, stamp))
}

// SeekGE moves to the domain that holds stamp, or else to the first domain after it.
func (c *cursor) SeekGE(ctx context.Context, stamp telem.TimeStamp) bool {
	clock, data := c.counts()
	return c.load(ctx, clock, data, c.Cursor.SeekGE(ctx, stamp))
}

// stale reports whether Next and Prev would move in a state older than the newest
// state of the channel, as on the pointer log after a commit since the last seek, so
// they would miss a domain that the commit added or grew. A cursor of a *domain.DB
// steps in the live index.
func (c *cursor) stale() bool { return c.data == nil && !c.Current() }

// Next moves to the next domain.
func (c *cursor) Next(ctx context.Context) bool {
	clock, data := c.counts()
	return c.load(ctx, clock, data, c.Cursor.Next())
}

// Prev moves to the previous domain.
func (c *cursor) Prev(ctx context.Context) bool {
	clock, data := c.counts()
	return c.load(ctx, clock, data, c.Cursor.Prev())
}

// Close releases the count of deletes of the index that the cursor holds, and closes
// the cursor.
func (c *cursor) Close() error {
	if c.held {
		c.idx.ReleaseSnapshot(c.snap)
		c.held = false
	}
	return c.Cursor.Close()
}

// counts returns the counts of deletes of the index and of the domains.
func (c *cursor) counts() (clock, data uint64) {
	return c.idx.Deletes(), c.dataDeletes()
}

// dataDeletes returns the count of deletes of the domains, or zero when the cursor has
// no DB.
func (c *cursor) dataDeletes() uint64 {
	if c.data == nil {
		return 0
	}
	return c.data.Deletes()
}

// load takes a snapshot of the index for the domain that a move loaded when ok is true.
// clock and data are the counts of deletes of the index and of the domains before the
// move. When deletes changed both during the move, the domain may not go with the
// snapshot, so load repeats the move against the DB as it is now, at most maxReloads
// times.
func (c *cursor) load(ctx context.Context, clock, data uint64, ok bool) bool {
	for reloads := 0; ok; reloads++ {
		snap, pinned := c.idx.Snapshot(c.snap, c.held)
		c.snap, c.held = snap, pinned
		after := c.dataDeletes()
		c.loaded = deleteCount{n: data, known: after == data}
		c.torn = pinned && snap != clock && !c.loaded.known
		if !c.torn || reloads == maxReloads {
			return true
		}
		clock, data = c.idx.Deletes(), after
		ok = c.Reload(ctx)
	}
	return false
}
