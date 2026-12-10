// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer

import (
	"context"
	"sync"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/x/errors"
)

// claims counts the writers that hold each stored or leased virtual channel and holds
// the delete claims on them. It is safe for concurrent use.
type claims struct {
	// writers counts the writers that hold each channel.
	writers  map[channel.Key]int
	deleting map[channel.Key]*deleteClaims
	mu       sync.Mutex
}

// deleteClaims are the delete claims on one channel.
type deleteClaims struct {
	// released closes when the last claim releases.
	released chan struct{}
	count    int
}

func newClaims() *claims {
	return &claims{
		writers:  make(map[channel.Key]int),
		deleting: make(map[channel.Key]*deleteClaims),
	}
}

// hold records a writer on keys and returns the function that releases it, which the
// caller calls once. It waits while a delete claims one of keys, and returns the error
// of ctx when ctx ends first.
func (c *claims) hold(ctx context.Context, keys channel.Keys) (func(), error) {
	for {
		released := c.tryHold(keys)
		if released == nil {
			return c.releaser(keys), nil
		}
		select {
		case <-released:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// tryHold records a writer on keys and returns nil, or records nothing and returns the
// channel that closes when a claim on one of keys releases.
func (c *claims) tryHold(keys channel.Keys) <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, k := range keys {
		if d, ok := c.deleting[k]; ok {
			return d.released
		}
	}
	for _, k := range keys {
		c.writers[k]++
	}
	return nil
}

func (c *claims) releaser(keys channel.Keys) func() {
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, k := range keys {
			if c.writers[k]--; c.writers[k] == 0 {
				delete(c.writers, k)
			}
		}
	}
}

// claim claims keys for a delete and returns the function that releases the claim,
// which the caller calls once. It fails with an error that wraps cesium.ErrOpen when a
// writer holds one of keys.
func (c *claims) claim(keys channel.Keys) (func(), error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, k := range keys {
		if n := c.writers[k]; n > 0 {
			return nil, channel.Error{Key: k, Err: errors.Wrapf(
				cesium.ErrOpen,
				"there are %d unclosed writers/iterators accessing it",
				n,
			)}
		}
	}
	for _, k := range keys {
		d, ok := c.deleting[k]
		if !ok {
			d = &deleteClaims{released: make(chan struct{})}
			c.deleting[k] = d
		}
		d.count++
	}
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, k := range keys {
			d := c.deleting[k]
			if d.count--; d.count == 0 {
				delete(c.deleting, k)
				close(d.released)
			}
		}
	}, nil
}
