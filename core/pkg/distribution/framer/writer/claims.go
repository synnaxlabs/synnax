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
	writers  map[channel.Key]holders
	deleting map[channel.Key]*deleteClaims
	mu       sync.Mutex
}

// holders are the writers that hold one channel.
type holders struct {
	count int
	// stored is true when Cesium stores the channel, which sets the text of a refusal.
	stored bool
}

// deleteClaims are the delete claims on one channel.
type deleteClaims struct {
	// released closes when the last claim releases.
	released chan struct{}
	count    int
}

func newClaims() *claims {
	return &claims{
		writers:  make(map[channel.Key]holders),
		deleting: make(map[channel.Key]*deleteClaims),
	}
}

// hold records a writer on keys, which Cesium stores when stored is true, and returns
// the function that releases it, which the caller calls once. It waits while a delete
// claims one of keys, and returns the error of ctx when ctx ends first.
func (c *claims) hold(
	ctx context.Context,
	keys channel.Keys,
	stored bool,
) (func(), error) {
	for {
		released := c.tryHold(keys, stored)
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
func (c *claims) tryHold(keys channel.Keys, stored bool) <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, k := range keys {
		if d, ok := c.deleting[k]; ok {
			return d.released
		}
	}
	for _, k := range keys {
		h := c.writers[k]
		c.writers[k] = holders{count: h.count + 1, stored: stored}
	}
	return nil
}

func (c *claims) releaser(keys channel.Keys) func() {
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, k := range keys {
			h := c.writers[k]
			if h.count--; h.count == 0 {
				delete(c.writers, k)
			} else {
				c.writers[k] = h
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
		if h := c.writers[k]; h.count > 0 {
			return nil, channel.Error{Key: k, Err: h.refusal()}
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

// refusal returns the error of a delete that h refuses.
func (h holders) refusal() error {
	if h.stored {
		return errors.Wrapf(
			cesium.ErrOpen,
			"there are %d unclosed writers/iterators accessing it",
			h.count,
		)
	}
	return errors.Wrapf(
		cesium.ErrOpen,
		"cannot close channel because there are %d unclosed writers accessing it",
		h.count,
	)
}
