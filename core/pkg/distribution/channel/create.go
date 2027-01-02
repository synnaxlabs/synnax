// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel

import "context"

// Allocate returns the keys of n new channels, in rising order. When free is true, they
// are keys of free channels. Otherwise they come from the counter that also gives the
// clock keys, so no key is both a channel and a clock. It creates no storage channels.
func (s *Service) Allocate(ctx context.Context, n int, free bool) (Keys, error) {
	if n == 0 {
		return nil, nil
	}
	c, base := s.keyCounter, Key(0)
	if free {
		c, base = s.freeCounter, FreeKey
	}
	values, err := c.take(ctx, n)
	if err != nil {
		return nil, err
	}
	keys := make(Keys, n)
	for i, value := range values {
		keys[i] = base + Key(value)
	}
	return keys, nil
}

// Release takes back keys that Allocate returned for channels that no commit stored, so
// that a later Allocate returns them first. The caller must make sure that no record,
// no storage channel, and no link holds one of them. A restart drops the released keys,
// and then nothing gets them.
func (s *Service) Release(keys Keys) {
	var values, freeValues []int64
	for _, k := range keys {
		if k.Free() {
			freeValues = append(freeValues, int64(k.LocalKey()))
		} else {
			values = append(values, int64(k))
		}
	}
	s.keyCounter.release(values)
	s.freeCounter.release(freeValues)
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
// key of a deleted channel counts. A released key does not count until Allocate returns
// it again. A key with lease 0 never counts, since node keys start at 1.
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
