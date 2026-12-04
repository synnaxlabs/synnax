// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package search

import (
	"math"
	"slices"

	xmath "github.com/synnaxlabs/x/math"
)

// Result is the outcome of a search.
type Result[K comparable] struct {
	// Keys holds the key of each matching entry, closest match first.
	Keys []K
	// ranks holds the rank of each key. A lower rank is a closer match.
	ranks []uint32
	// complete is true when the primary text of some entry matches every word of the
	// term. Every key then matches every word.
	complete bool
	// fullKeys holds the keys of an incomplete result that match every word with their
	// primary and secondary text together, closest match first, cut to the limit of
	// Keys. fullRanks holds their ranks. Merge keeps them beside a complete result.
	fullKeys  []K
	fullRanks []uint32
}

// newRank packs a match score and a token count into a rank that sorts higher scores
// first, then fewer tokens.
func newRank(score int32, tokens int) uint32 {
	const maxScore = 1<<24 - 1
	inverse := xmath.MustNarrow[uint32](maxScore - min(score, maxScore))
	return inverse<<8 | xmath.MustNarrow[uint32](min(tokens, 255))
}

// Merge combines the results of one term searched in several indexes, closest match
// first, and returns what one index holding every entry would: when some result is
// complete, it keeps only the keys that match every word. Equal matches keep the order
// of results. Merge returns at most limit keys, or every key when limit is 0. Searching
// each index with the same limit does not change the result.
func Merge[K comparable](limit int, results ...Result[K]) Result[K] {
	complete := slices.ContainsFunc(results, func(r Result[K]) bool {
		return r.complete && len(r.Keys) > 0
	})
	if complete {
		keys, ranks := merge(limit, results, true)
		return Result[K]{Keys: keys, ranks: ranks, complete: true}
	}
	keys, ranks := merge(limit, results, false)
	fullKeys, fullRanks := merge(limit, results, true)
	return Result[K]{Keys: keys, ranks: ranks, fullKeys: fullKeys, fullRanks: fullRanks}
}

// merge ranks the keys of every result together, or only the keys that match every
// word when full is true, and keeps the closest limit of them.
func merge[K comparable](limit int, results []Result[K], full bool) ([]K, []uint32) {
	total := 0
	for _, r := range results {
		keys, _ := r.matches(full)
		total += len(keys)
	}
	packed := make([]uint64, 0, total)
	for _, r := range results {
		_, ranks := r.matches(full)
		for _, rank := range ranks {
			packed = append(packed, uint64(rank)<<32|uint64(len(packed)))
		}
	}
	slices.Sort(packed)
	packed = packed[:limited(len(packed), limit)]
	all := make([]K, 0, total)
	for _, r := range results {
		keys, _ := r.matches(full)
		all = append(all, keys...)
	}
	keys, ranks := make([]K, len(packed)), make([]uint32, len(packed))
	for i, p := range packed {
		keys[i] = all[uint32(p&math.MaxUint32)]
		ranks[i] = uint32(p >> 32)
	}
	return keys, ranks
}

// matches returns the keys of r and their ranks, or, when full is true, only the keys
// that match every word.
func (r Result[K]) matches(full bool) ([]K, []uint32) {
	if full && !r.complete {
		return r.fullKeys, r.fullRanks
	}
	return r.Keys, r.ranks
}

// limited returns n cut to limit, or n when limit is 0.
func limited(n, limit int) int {
	if limit > 0 {
		return min(n, limit)
	}
	return n
}

// MapKeys returns r with each key replaced by f of the key.
func MapKeys[K, L comparable](r Result[K], f func(K) L) Result[L] {
	return Result[L]{
		Keys:      mapKeys(r.Keys, f),
		ranks:     r.ranks,
		complete:  r.complete,
		fullKeys:  mapKeys(r.fullKeys, f),
		fullRanks: r.fullRanks,
	}
}

func mapKeys[K, L comparable](keys []K, f func(K) L) []L {
	mapped := make([]L, len(keys))
	for i, k := range keys {
		mapped[i] = f(k)
	}
	return mapped
}
