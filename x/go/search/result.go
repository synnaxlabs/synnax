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

// merge ranks the keys of every result together, or only the keys that match every word
// when full is true, and keeps the closest limit of them.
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

// Tiers holds the matches of a search before the full-match check, each closest match
// first. The full tier holds the entries that match every word of the term, and the
// partial tier holds every other key that matches, so a write made after Match moves no
// entry out of both tiers.
type Tiers[K comparable] struct {
	full, partial Result[K]
	// matchPartial returns the partial tier when the tiers hold a full match, and is
	// nil otherwise. A search that keeps a full match never ranks the partial matches.
	matchPartial func() Result[K]
}

// partials returns the partial tier.
func (t Tiers[K]) partials() Result[K] {
	if t.matchPartial != nil {
		return t.matchPartial()
	}
	return t.partial
}

// MergeTiers combines the tiers of one term matched in several indexes, and returns the
// tiers that one index holding every entry would. Equal matches keep the order of
// tiers.
func MergeTiers[K comparable](tiers ...Tiers[K]) Tiers[K] {
	full := make([]Result[K], len(tiers))
	for i, t := range tiers {
		full[i] = t.full
	}
	var merged Tiers[K]
	merged.full.Keys, merged.full.ranks = merge(0, full, false)
	partials := func() Result[K] {
		partial := make([]Result[K], len(tiers))
		for i, t := range tiers {
			partial[i] = t.partials()
		}
		keys, ranks := merge(0, partial, false)
		return Result[K]{Keys: keys, ranks: ranks}
	}
	if len(merged.full.Keys) > 0 {
		merged.matchPartial = partials
	} else {
		merged.partial = partials()
	}
	return merged
}

// Gate returns the keys of the full matches when kept accepts one of them, and the keys
// of the partial matches otherwise, closest match first. It returns at most limit keys,
// or every key when limit is 0. Gate calls kept on the full matches in rank order and
// stops at the first that kept accepts. It leaves out the full matches that kept
// refuses, and keeps the full matches after the first accepted one unchecked: they
// count toward limit. A nil kept accepts every key. Gate returns the error of kept.
// When kept refuses every full match, Gate matches the partial tier then, so it can
// hold writes made after Match. Gate then takes the read lock of each index, so a
// caller must not hold one.
func (t Tiers[K]) Gate(limit int, kept func(K) (bool, error)) ([]K, error) {
	for i, k := range t.full.Keys {
		if kept != nil {
			ok, err := kept(k)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
		}
		keys := t.full.Keys[i:]
		return keys[:limited(len(keys), limit)], nil
	}
	keys := t.partials().Keys
	return keys[:limited(len(keys), limit)], nil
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
