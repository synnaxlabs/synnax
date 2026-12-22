// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package symbol

import (
	"context"
	"sort"
	"strings"

	"github.com/synnaxlabs/x/compare"
)

// SuggestSimilar returns up to maxSuggestions names that are close to name, closest
// first, drawn from the symbols visible via Search. In any letter case, a name is close
// when it ends with name, or when it or its last segment starts with name or is a few
// edits from it: 2, or a third of the length of name when that is more. Used to power
// "did you mean" hints for undefined-symbol
// diagnostics.
func (s *Symbol) SuggestSimilar(
	ctx context.Context,
	name string,
	maxSuggestions int,
) []string {
	syms := s.suggestSimilar(ctx, name, maxSuggestions, keepAll)
	names := make([]string, len(syms))
	for i, sym := range syms {
		names[i] = sym.Name
	}
	return names
}

// suggestSimilar is SuggestSimilar over the symbols that keep accepts. It returns the
// symbols, closest first.
func (s *Symbol) suggestSimilar(
	ctx context.Context,
	name string,
	maxSuggestions int,
	keep func(*Symbol) bool,
) []*Symbol {
	results := s.search(ctx, name, keep)
	if len(results) == 0 {
		return nil
	}

	type suggestion struct {
		sym      *Symbol
		distance int
	}

	var suggestions []suggestion
	for _, r := range results {
		if r.Name == name || !isClose(name, r.Name) {
			continue
		}
		suggestions = append(suggestions, suggestion{
			sym:      r,
			distance: compare.LevenshteinDistance(name, r.Name),
		})
	}

	sort.Slice(suggestions, func(i, j int) bool {
		if suggestions[i].distance != suggestions[j].distance {
			return suggestions[i].distance < suggestions[j].distance
		}
		return suggestions[i].sym.Name < suggestions[j].sym.Name
	})

	result := make([]*Symbol, 0, maxSuggestions)
	for i := 0; i < len(suggestions) && i < maxSuggestions; i++ {
		result = append(result, suggestions[i].sym)
	}
	return result
}

// isClose reports whether candidate is close enough to name to suggest, in any letter
// case. A resolver searches by word, so it can match a long name that shares only one
// word with name. A candidate that ends with name is close, because Arc reads only the
// end of an unquoted path that has a space.
func isClose(name, candidate string) bool {
	name, candidate = strings.ToLower(name), strings.ToLower(candidate)
	if strings.HasSuffix(candidate, name) {
		return true
	}
	limit := max(2, len(name)/3)
	near := func(s string) bool {
		return strings.HasPrefix(s, name) ||
			compare.LevenshteinDistance(name, s) <= limit
	}
	return near(candidate) || near(candidate[strings.LastIndexByte(candidate, '.')+1:])
}
