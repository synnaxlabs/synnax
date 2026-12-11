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

// cursor moves over the domains of the channel. Each move that loads a domain takes a
// snapshot of the index around the domain, so a read of the domain finds the stamps of
// the version of the index that the domain goes with after a later delete.
type cursor struct {
	domain.Cursor
	idx *index.Domain
	// snap is the index around the loaded domain, at the move that loaded it.
	snap index.Snapshot
	// torn is true when a delete changed the index between the move that loaded the
	// domain and its snapshot, so a read cannot tell which version the domain goes
	// with.
	torn bool
}

// SeekFirst moves to the first domain in the bounds.
func (c *cursor) SeekFirst(ctx context.Context) bool {
	deletes := c.idx.Deletes()
	return c.load(deletes, c.Cursor.SeekFirst(ctx))
}

// SeekLast moves to the last domain in the bounds.
func (c *cursor) SeekLast(ctx context.Context) bool {
	deletes := c.idx.Deletes()
	return c.load(deletes, c.Cursor.SeekLast(ctx))
}

// SeekLE moves to the domain that holds stamp, or else to the last domain before it.
func (c *cursor) SeekLE(ctx context.Context, stamp telem.TimeStamp) bool {
	deletes := c.idx.Deletes()
	return c.load(deletes, c.Cursor.SeekLE(ctx, stamp))
}

// SeekGE moves to the domain that holds stamp, or else to the first domain after it.
func (c *cursor) SeekGE(ctx context.Context, stamp telem.TimeStamp) bool {
	deletes := c.idx.Deletes()
	return c.load(deletes, c.Cursor.SeekGE(ctx, stamp))
}

// Next moves to the next domain.
func (c *cursor) Next() bool {
	deletes := c.idx.Deletes()
	return c.load(deletes, c.Cursor.Next())
}

// Prev moves to the previous domain.
func (c *cursor) Prev() bool {
	deletes := c.idx.Deletes()
	return c.load(deletes, c.Cursor.Prev())
}

// load takes the snapshot of the domain that a move loaded when ok is true. deletes is
// the count of deletes of the index before the move.
func (c *cursor) load(deletes uint64, ok bool) bool {
	if ok && c.idx.Snapshot(&c.snap, c.TimeRange()) {
		c.torn = c.snap.Deletes() != deletes
	}
	return ok
}
