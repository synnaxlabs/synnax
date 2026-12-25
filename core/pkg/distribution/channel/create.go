// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel

import (
	"context"
	"slices"

	"github.com/samber/lo"
)

// Allocate gives a key to each of channels whose key is not Assigned, and returns the
// channels in the same order. A channel with FreeKey gets the key of a free channel.
// Every other key comes from the counter that also gives the clock keys, so no key is
// both a channel and a clock. It creates no storage channels.
func (s *Service) Allocate(ctx context.Context, channels []Channel) ([]Channel, error) {
	out := slices.Clone(channels)
	if err := assignKeys(ctx, s.keyCounter, 0, 0, out); err != nil {
		return nil, err
	}
	if err := assignKeys(ctx, s.freeCounter, FreeKey, FreeKey, out); err != nil {
		return nil, err
	}
	return out, nil
}

// assignKeys gives each of channels with the key asked the next key of c, counted from
// base.
func assignKeys(
	ctx context.Context,
	c *counter,
	asked, base Key,
	channels []Channel,
) error {
	n := lo.CountBy(channels, func(ch Channel) bool { return ch.RawKey == asked })
	if n == 0 {
		return nil
	}
	last, err := c.add(ctx, int64(n))
	if err != nil {
		return err
	}
	next := base + Key(last) - Key(n)
	for i := range channels {
		if channels[i].RawKey == asked {
			next++
			channels[i].RawKey = next
		}
	}
	return nil
}

// Reserve raises the counters, so that no later Allocate or ClockLease gives a key at
// or under any key in keys that is not free. A free key raises nothing. Call it before
// the first Allocate on a storage: the first call sets the keys of another node that
// IssuedAtFirstOpen counts.
func (s *Service) Reserve(ctx context.Context, keys Keys) error {
	var (
		highestLocal LocalKey
		highest      Key
	)
	for _, k := range keys {
		if k.Free() {
			continue
		}
		highest = max(highest, k)
		if k.Lease() == s.cfg.HostKey {
			highestLocal = max(highestLocal, k.LocalKey())
		}
	}
	if err := s.leasedCounter.raise(ctx, int64(highestLocal)); err != nil {
		return err
	}
	if err := s.keyCounter.raise(ctx, int64(highest)); err != nil {
		return err
	}
	return s.keyCounter.recordFirstOpen(ctx, s.cfg.KV, keyCounterKey(s.cfg.HostKey))
}

// Issued reports whether the Core gave key k to a channel or a clock, so that no later
// Allocate returns it. A key counts once storage holds its counter at or past it, and a
// key of a deleted channel counts. A key with lease 0 never counts, since node keys
// start at 1.
func (s *Service) Issued(k Key) bool {
	switch {
	case k.Free():
		return s.freeCounter.issued(int64(k.LocalKey()))
	case k.Lease() == s.cfg.HostKey:
		return s.leasedCounter.issued(int64(k.LocalKey()))
	}
	return k.Lease() != 0 && s.keyCounter.issued(int64(k))
}

// IssuedAtFirstOpen reports whether the Core had given key k to a channel at the first
// open of the service on its storage, before any Allocate. A key that another node of
// an old cluster leases counts when the first Reserve had a key at or past it: a new
// channel can take each later one. Later opens keep the answer, so a start that stops
// before it finishes does not change it.
func (s *Service) IssuedAtFirstOpen(k Key) bool {
	switch {
	case k.Free():
		return s.freeCounter.issuedAtFirstOpen(int64(k.LocalKey()))
	case k.Lease() == s.cfg.HostKey:
		return s.leasedCounter.issuedAtFirstOpen(int64(k.LocalKey()))
	}
	return k.Lease() != 0 && s.keyCounter.issuedAtFirstOpen(int64(k))
}
