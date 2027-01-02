// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package engine

import (
	"maps"
	"slices"
	"sync"

	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/x/set"
)

// Asked holds the channels here whose old samples on the other Core a person asked to
// replace. It is safe for concurrent use.
type Asked struct {
	mu   sync.Mutex
	keys set.Set[channel.Key]
}

// NewAsked returns Asked that holds keys.
func NewAsked(keys ...channel.Key) *Asked { return &Asked{keys: set.New(keys...)} }

// Add adds keys.
func (a *Asked) Add(keys ...channel.Key) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.keys.Add(keys...)
}

// Keep drops each channel for which keeps returns false, and returns those left, in
// order.
func (a *Asked) Keep(keeps func(channel.Key) bool) channel.Keys {
	a.mu.Lock()
	defer a.mu.Unlock()
	maps.DeleteFunc(a.keys, func(key channel.Key, _ struct{}) bool {
		return !keeps(key)
	})
	return slices.Sorted(maps.Keys(a.keys))
}

// contains reports whether a person asked to replace the channel with key.
func (a *Asked) contains(key channel.Key) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.keys.Contains(key)
}
