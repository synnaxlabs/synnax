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
	"github.com/synnaxlabs/x/telem"
)

// cursor moves over the domains of the channel.
type cursor struct{ domain.Cursor }

// SeekFirst moves to the first domain in the bounds.
func (c *cursor) SeekFirst(ctx context.Context) bool { return c.Cursor.SeekFirst(ctx) }

// SeekLast moves to the last domain in the bounds.
func (c *cursor) SeekLast(ctx context.Context) bool { return c.Cursor.SeekLast(ctx) }

// SeekLE moves to the domain that holds stamp, or else to the last domain before it.
func (c *cursor) SeekLE(ctx context.Context, stamp telem.TimeStamp) bool {
	return c.Cursor.SeekLE(ctx, stamp)
}

// SeekGE moves to the domain that holds stamp, or else to the first domain after it.
func (c *cursor) SeekGE(ctx context.Context, stamp telem.TimeStamp) bool {
	return c.Cursor.SeekGE(ctx, stamp)
}

// stale reports whether Next and Prev would move in a state older than the newest
// state of the channel, as after a commit since the last seek, so they would miss a
// domain that the commit added or grew.
func (c *cursor) stale() bool { return !c.Current() }

// Next moves to the next domain.
func (c *cursor) Next(context.Context) bool { return c.Cursor.Next() }

// Prev moves to the previous domain.
func (c *cursor) Prev(context.Context) bool { return c.Cursor.Prev() }
