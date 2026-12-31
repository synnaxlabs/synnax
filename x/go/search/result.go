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
	"github.com/synnaxlabs/x/set"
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

// Ranks returns the rank of each of Keys, in the same order. A lower rank is a closer
// match, and the ranks of one term compare between indexes.
func (r Result[K]) Ranks() []uint32 { return r.ranks }

// Partial returns, for each of Keys in the same order, whether its entry lacks a word
// of
// the term in its primary and secondary text together.
func (r Result[K]) Partial() []bool {
	partial := make([]bool, len(r.Keys))
	if r.complete {
		return partial
	}
	full := set.New(r.fullKeys...)
	for i, k := range r.Keys {
		partial[i] = !full.Contains(k)
	}
	return partial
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
	return unpack(pack(limit, results, full))
}

// pack returns the closest limit ranks of results, closest first, each packed with the
// position of its key in all: the keys of results joined in order. Equal ranks keep the
// order of results. When full is true, only the keys that match every word count.
func pack[K comparable](
	limit int,
	results []Result[K],
	full bool,
) (packed []uint64, all []K) {
	total := 0
	for _, r := range results {
		keys, _ := r.matches(full)
		total += len(keys)
	}
	packed, all = make([]uint64, 0, total), make([]K, 0, total)
	for _, r := range results {
		keys, ranks := r.matches(full)
		for _, rank := range ranks {
			packed = append(packed, uint64(rank)<<32|uint64(len(packed)))
		}
		all = append(all, keys...)
	}
	slices.Sort(packed)
	return packed[:limited(len(packed), limit)], all
}

// unpack returns the keys and ranks of packed, whose positions index all.
func unpack[K comparable](packed []uint64, all []K) ([]K, []uint32) {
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

func (r Result[K]) without(refused set.Set[K]) Result[K] {
	if len(refused) == 0 {
		return r
	}
	kept := Result[K]{
		Keys:  make([]K, 0, len(r.Keys)),
		ranks: make([]uint32, 0, len(r.ranks)),
	}
	for i, k := range r.Keys {
		if !refused.Contains(k) {
			kept.Keys = append(kept.Keys, k)
			kept.ranks = append(kept.ranks, r.ranks[i])
		}
	}
	return kept
}

// Tiers holds the matches of a search before the full-match check. The full tier holds
// the entries that match every word of the term, closest match first.
type Tiers[K comparable] struct {
	full Result[K]
	// primary marks the full matches whose primary text matches every word, in the
	// order of full. A nil primary marks every full match.
	primary []bool
	// rest holds every match, closest first, when matchRest is nil.
	rest Result[K]
	// matchRest returns every match when it is called, closest first, except the keys
	// in refused. It is nil when the tiers hold no full match whose primary text
	// matches every word, since Gate then always reads the other matches.
	matchRest func(refused set.Set[K]) Result[K]
}

// others returns every match, closest first, except the keys in refused.
func (t Tiers[K]) others(refused set.Set[K]) Result[K] {
	if t.matchRest != nil {
		return t.matchRest(refused)
	}
	return t.rest.without(refused)
}

// MergeTiers combines the tiers of one term matched in several indexes, and returns the
// tiers that one index holding every entry would. Equal matches keep the order of
// tiers.
func MergeTiers[K comparable](tiers ...Tiers[K]) Tiers[K] {
	fulls := make([]Result[K], len(tiers))
	weighted, lazy := false, false
	for i, t := range tiers {
		fulls[i] = t.full
		weighted = weighted || t.primary != nil
		lazy = lazy || t.matchRest != nil
	}
	packed, all := pack(0, fulls, false)
	var merged Tiers[K]
	merged.full.Keys, merged.full.ranks = unpack(packed, all)
	if weighted {
		marks := make([]bool, 0, len(all))
		for _, t := range tiers {
			if t.primary != nil {
				marks = append(marks, t.primary...)
				continue
			}
			for range t.full.Keys {
				marks = append(marks, true)
			}
		}
		merged.primary = make([]bool, len(packed))
		for i, p := range packed {
			merged.primary[i] = marks[uint32(p&math.MaxUint32)]
		}
	}
	others := func(refused set.Set[K]) Result[K] {
		parts := make([]Result[K], len(tiers))
		for i, t := range tiers {
			parts[i] = t.others(refused)
		}
		keys, ranks := merge(0, parts, false)
		return Result[K]{Keys: keys, ranks: ranks}
	}
	if lazy {
		merged.matchRest = others
	} else {
		merged.rest = others(nil)
	}
	return merged
}

// Gate returns the keys of the full matches when kept accepts one whose primary text
// matches every word, and every match otherwise, closest match first. It returns at
// most limit keys, or every key when limit is 0. Gate calls kept on the full matches in
// rank order and stops at the first such match that kept accepts. It leaves out the
// full matches that kept refuses, and keeps the full matches after the stop unchecked:
// they count toward limit. With no stop, Gate returns what Search returns with the
// refused full matches in Except. A nil kept accepts every key. Gate returns the error
// of kept. It can take the read lock of each index, so a caller must not hold one.
func (t Tiers[K]) Gate(limit int, kept func(K) (bool, error)) ([]K, error) {
	var accepted []K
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
		if t.primary != nil && !t.primary[i] {
			accepted = append(accepted, k)
			continue
		}
		keys := t.full.Keys[i:]
		if len(accepted) > 0 {
			keys = slices.Concat(accepted, keys)
		}
		return keys[:limited(len(keys), limit)], nil
	}
	var refused set.Set[K]
	if len(accepted) < len(t.full.Keys) {
		refused = set.New(t.full.Keys...).Remove(accepted...)
	}
	keys := t.others(refused).Keys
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
