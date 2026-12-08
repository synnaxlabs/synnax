// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package segment

import (
	"sync"

	"github.com/synnaxlabs/cesium/internal/lru"
)

// Cache holds full blocks of the segments of one database that passed their check, up
// to a byte budget, for the readers of the database to share. It drops the least
// recently used block that no reader holds first, within each shard of the budget. A
// committed full block never changes, so a cached block needs no check and no
// invalidation. A Cache is safe for concurrent use.
type Cache struct {
	// shards each hold the blocks whose key hashes to them, so that readers of
	// different blocks seldom wait for one lock.
	shards []shard
}

// shard holds the blocks of a part of the budget under its own lock.
type shard struct {
	mu struct {
		sync.Mutex
		blocks *lru.Cache[blockKey, *block]
		// spare is the block that the last eviction took out, which the next put uses.
		spare *block
	}
}

const (
	// maxShards caps the shards of a cache.
	maxShards = 32
	// shardBlocks is the fewest blocks that a shard holds.
	shardBlocks = 8
)

// blockKey names the block at stream offset start of segment id.
type blockKey struct {
	id    uint64
	start int64
}

// block is a checked full block, with its trailer, the shard that holds it, and the
// number of readers that hold it. A held block stays in the cache, and its bytes never
// change.
type block struct {
	data  []byte
	shard *shard
	// refs is guarded by the lock of shard.
	refs int
}

func held(b *block) bool { return b.refs > 0 }

// NewCache returns an empty cache with a budget of budget bytes, which the blocks that
// readers hold can pass. It splits the budget into as many shards, up to maxShards, as
// hold shardBlocks blocks each.
func NewCache(budget int) *Cache {
	n := 1
	for n < maxShards && budget/(2*n) >= shardBlocks*(BlockSize+variableTrailer) {
		n *= 2
	}
	c := &Cache{shards: make([]shard, n)}
	for i := range c.shards {
		c.shards[i].mu.blocks = lru.New[blockKey, *block](budget / n)
	}
	return c
}

// shardOf returns the shard of the block at k.
func (c *Cache) shardOf(k blockKey) *shard {
	h := k.id*0x9E3779B97F4A7C15 ^ uint64(k.start/BlockSize)*0xC2B2AE3D27D4EB4F
	return &c.shards[(h>>32)%uint64(len(c.shards))]
}

// get holds the block at k for a reader, and releases prev, which the reader held.
func (c *Cache) get(k blockKey, prev *block) (*block, bool) {
	c.release(prev)
	s := c.shardOf(k)
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.mu.blocks.Get(k)
	if ok {
		b.refs++
	}
	return b, ok
}

// put adds data, a block that passed its check, at k, and holds it for the reader. A
// block that another reader added at k first stays. put returns the held block and a
// buffer that no reader holds for the next read of the reader, or nil.
func (c *Cache) put(k blockKey, data []byte) (*block, []byte) {
	s := c.shardOf(k)
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.mu.spare
	if b == nil {
		b = &block{shard: s}
	}
	b.data, b.refs = data, 1
	if !s.mu.blocks.Put(k, b, len(data)) {
		s.mu.spare = b
		b, _ = s.mu.blocks.Get(k)
		b.refs++
		return b, data
	}
	s.mu.spare = nil
	var spare []byte
	for {
		old, ok := s.mu.blocks.Evict(held)
		if !ok {
			return b, spare
		}
		if spare == nil {
			spare, s.mu.spare = old.data, old
		}
	}
}

// release drops the hold of a reader on b, or nothing for a nil b.
func (c *Cache) release(b *block) {
	if b == nil {
		return
	}
	b.shard.mu.Lock()
	defer b.shard.mu.Unlock()
	b.refs--
}
