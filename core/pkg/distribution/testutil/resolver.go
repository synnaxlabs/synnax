// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"context"
	"sync"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
)

// records holds the channels that a Node creates, so that distribution-layer tests can
// write to free and virtual channels without a service layer. It is safe for concurrent
// use.
type records struct {
	byKey map[channel.Key]channel.Channel
	mu    sync.RWMutex
}

// add records channels, and names each stored index channel recorded to ts, so that a
// writer never picks one as the clock of a group with no index.
func (r *records) add(ts *cesium.DB, channels []channel.Channel) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, ch := range channels {
		r.byKey[ch.Key()] = ch
	}
	clocks := make([]cesium.ChannelKey, 0, len(r.byKey))
	for key, ch := range r.byKey {
		if ch.IsIndex && !ch.Virtual && !key.Free() {
			clocks = append(clocks, cesium.ChannelKey(key))
		}
	}
	ts.SetRecordedClocks(clocks)
}

// Resolve implements channel.Resolver.
func (r *records) Resolve(
	_ context.Context,
	keys channel.Keys,
) (map[channel.Key]channel.Channel, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	found := make(map[channel.Key]channel.Channel, len(keys))
	for _, k := range keys {
		if ch, ok := r.byKey[k]; ok {
			found[k] = ch
		}
	}
	return found, nil
}

// Unheld implements deleter.Clocks.
func (r *records) Unheld(
	_ context.Context,
	clocks []cesium.ChannelKey,
) ([]cesium.ChannelKey, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return lo.Reject(clocks, func(k cesium.ChannelKey, _ int) bool {
		_, ok := r.byKey[channel.Key(k)]
		return ok
	}), nil
}
