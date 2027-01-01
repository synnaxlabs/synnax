// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package store

import (
	"slices"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/state"
)

// preload is the Preload of the state. It reads no part when the part cache holds every
// record that the preloads need. Otherwise it registers a count, so cover keeps the
// parts that it reads, and loads the Channels of keys again under it.
func (e *Engine) preload(
	pre []state.Preload,
	needs state.Needs,
) ([]state.Preload, error) {
	pre = slices.Grow(pre[:0], len(needs.Keys))[:len(needs.Keys)]
	cached := true
	for i, key := range needs.Keys {
		ok, err := e.preloadKey(&pre[i], key, e.State.Channel(key), needs, true)
		if err != nil {
			return nil, err
		}
		if !ok {
			cached = false
			break
		}
	}
	if !cached {
		count := e.Register()
		defer e.Unregister(count)
		chs := make([]*state.Channel, len(needs.Keys))
		e.State.Load(needs.Keys, chs)
		for i, key := range needs.Keys {
			if _, err := e.preloadKey(&pre[i], key, chs[i], needs, false); err != nil {
				return nil, err
			}
		}
	}
	return pre, nil
}

// preloadKey sets p to the preload of key, one of the keys of needs, from ch, the
// published Channel of key or nil, and returns true. With cachedOnly, it reads no part,
// and returns false when the part cache lacks records that p needs.
func (e *Engine) preloadKey(
	p *state.Preload,
	key channel.Key,
	ch *state.Channel,
	needs state.Needs,
	cachedOnly bool,
) (bool, error) {
	p.Key, p.Parts, p.Kills, p.Segments = key, nil, nil, p.Segments[:0]
	p.UserParts, p.Users = nil, p.Users[:0]
	_, p.Neighbors = slices.BinarySearch(needs.Neighbors, key)
	_, previous := slices.BinarySearch(needs.Previous, key)
	p.AfterOnly = p.Neighbors && !previous
	p.Earlier, p.Later = false, false
	p.Before, p.After = state.Pointer{}, state.Pointer{}
	if ch == nil {
		return true, nil
	}
	p.Parts, p.Kills = ch.Parts, ch.Kills
	var (
		ok  bool
		err error
	)
	if _, used := slices.BinarySearch(needs.Users, key); used {
		p.UserParts = e.State.Parts()
		if p.Users, ok, err = e.Ckpt.Cache().Users(
			key,
			p.UserParts,
			needs.First,
			needs.Last,
			p.Users,
			cachedOnly,
		); err != nil || !ok {
			return false, err
		}
	}
	if ch.Oldest == 0 {
		return true, nil
	}
	return e.Ckpt.Cache().Reaching(p, ch, needs.First, needs.Last, cachedOnly)
}
