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
	"slices"
	"sync"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/unit"
)

// claims counts the writers that hold each stored or leased virtual channel and holds
// the claims on them of deletes and unit changes. It is safe for concurrent use.
type claims struct {
	// writers counts the writers that hold each channel.
	writers map[channel.Key]int
	// holds are the holds that writers counts.
	holds   set.Set[*hold]
	claimed map[channel.Key]*channelClaims
	mu      sync.Mutex
}

// hold is what one writer holds.
type hold struct {
	subject control.Subject
	keys    channel.Keys
	// units holds the channels of keys whose unit the writer names.
	units set.Set[channel.Key]
}

// holdOf returns what a writer with cfg holds.
func holdOf(cfg Config) hold {
	h := hold{subject: cfg.ControlSubject, keys: cfg.Keys}
	if n := len(cfg.Units) + len(cfg.UnitKeys); n > 0 {
		h.units = make(set.Set[channel.Key], n)
	}
	for k, text := range cfg.Units {
		if unit.Normalize(text) != "" {
			h.units.Add(k)
		}
	}
	for k := range cfg.UnitKeys {
		h.units.Add(k)
	}
	return h
}

// channelClaims are the claims on one channel.
type channelClaims struct {
	// released closes when the last claim releases.
	released chan struct{}
	count    int
}

func newClaims() *claims {
	return &claims{
		writers: make(map[channel.Key]int),
		holds:   make(set.Set[*hold]),
		claimed: make(map[channel.Key]*channelClaims),
	}
}

// hold records h and returns the function that releases it, which the caller calls
// once. It waits while a claim holds one of the keys of h, and returns the error of ctx
// when ctx ends first.
func (c *claims) hold(ctx context.Context, h hold) (func(), error) {
	for {
		released := c.tryHold(&h)
		if released == nil {
			return c.releaser(&h), nil
		}
		select {
		case <-released:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// tryHold records h and returns nil, or records nothing and returns the channel that
// closes when a claim on one of the keys of h releases.
func (c *claims) tryHold(h *hold) <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, k := range h.keys {
		if d, ok := c.claimed[k]; ok {
			return d.released
		}
	}
	for _, k := range h.keys {
		c.writers[k]++
	}
	c.holds.Add(h)
	return nil
}

func (c *claims) releaser(h *hold) func() {
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.holds.Remove(h)
		for _, k := range h.keys {
			if c.writers[k]--; c.writers[k] == 0 {
				delete(c.writers, k)
			}
		}
	}
}

// claim claims keys and returns the function that releases the claim, which the caller
// calls once. It fails with an error that wraps cesium.ErrOpen when a writer holds one
// of keys.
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
	return c.add(keys), nil
}

// claimUnit claims key as claim does, for a change of its unit. A writer that names the
// unit of key does not stand in the way. When another writer holds key, claimUnit
// claims nothing and returns a nil function and the subject of that writer.
func (c *claims) claimUnit(key channel.Key) (func(), control.Subject) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for h := range c.holds {
		if slices.Contains(h.keys, key) && !h.units.Contains(key) {
			return nil, h.subject
		}
	}
	return c.add(channel.Keys{key}), control.Subject{}
}

// add claims keys and returns the function that releases the claim. The caller holds
// c.mu.
func (c *claims) add(keys channel.Keys) func() {
	for _, k := range keys {
		d, ok := c.claimed[k]
		if !ok {
			d = &channelClaims{released: make(chan struct{})}
			c.claimed[k] = d
		}
		d.count++
	}
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, k := range keys {
			d := c.claimed[k]
			if d.count--; d.count == 0 {
				delete(c.claimed, k)
				close(d.released)
			}
		}
	}
}
