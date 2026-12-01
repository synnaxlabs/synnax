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

// claims counts the writers that hold each leased virtual channel and holds the delete
// claims on them. It is safe for concurrent use.
type claims struct {
	writers map[channel.Key]int
	// deleting holds, for each claimed channel, a channel that closes when the claim
	// releases.
	deleting map[channel.Key]chan struct{}
	mu       sync.Mutex
}

func newClaims() *claims {
	return &claims{
		writers:  make(map[channel.Key]int),
		deleting: make(map[channel.Key]chan struct{}),
	}
}

// hold records a writer on keys and returns the function that releases it. It waits
// while a delete claims one of keys, and returns the error of ctx when ctx ends first.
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
		if released, ok := c.deleting[k]; ok {
			return released
		}
	}
	for _, k := range keys {
		c.writers[k]++
	}
	return nil
}

func (c *claims) releaser(keys channel.Keys) func() {
	return sync.OnceFunc(func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, k := range keys {
			if c.writers[k]--; c.writers[k] == 0 {
				delete(c.writers, k)
			}
		}
	})
}

// claim claims keys for a delete and returns the function that releases the claim. It
// fails with an error that wraps cesium.ErrOpen when a writer holds one of keys.
func (c *claims) claim(keys channel.Keys) (func(), error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, k := range keys {
		if open := c.writers[k]; open > 0 {
			return nil, channel.Error{Key: k, Err: errors.Wrapf(
				cesium.ErrOpen,
				"cannot close channel because there are %d unclosed writers "+
					"accessing it",
				open,
			)}
		}
	}
	released := make(chan struct{})
	for _, k := range keys {
		c.deleting[k] = released
	}
	return sync.OnceFunc(func() {
		c.mu.Lock()
		for _, k := range keys {
			if c.deleting[k] == released {
				delete(c.deleting, k)
			}
		}
		c.mu.Unlock()
		close(released)
	}), nil
}
