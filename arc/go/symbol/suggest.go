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

	"github.com/synnaxlabs/x/compare"
)

// SuggestSimilar returns up to maxSuggestions names whose Levenshtein distance
// to name is small, drawn from the symbols visible via Search. Used to power
// "did you mean" hints for undefined-symbol diagnostics.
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
	results, err := s.search(ctx, name, keep)
	if err != nil || len(results) == 0 {
		return nil
	}

	type suggestion struct {
		sym      *Symbol
		distance int
	}

	var suggestions []suggestion
	for _, r := range results {
		if r.Name == name {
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
