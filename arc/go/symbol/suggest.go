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
// when it or its last segment starts with name or is a few edits from it: 2, or a third
// of the length of name when that is more. A path is also close when name is the end of
// it that Arc reads without quotes. Used to power "did you mean" hints for
// undefined-symbol diagnostics.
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
	lower := strings.ToLower(name)
	for _, r := range results {
		if r.Name == name {
			continue
		}
		candidate := strings.ToLower(r.Name)
		distance := compare.LevenshteinDistance(lower, candidate)
		if !isClose(lower, candidate, distance) {
			continue
		}
		suggestions = append(suggestions, suggestion{sym: r, distance: distance})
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

// isClose reports whether candidate, which is distance edits from name, is close enough
// to name to suggest. Both are in lower case. A resolver searches by word, so it can
// match a long name that shares only one word with name.
func isClose(name, candidate string, distance int) bool {
	limit := max(2, len(name)/3)
	if distance <= limit || strings.HasPrefix(candidate, name) ||
		isUnquotedEnd(name, candidate) {
		return true
	}
	leaf := candidate[strings.LastIndexByte(candidate, '.')+1:]
	return strings.HasPrefix(leaf, name) ||
		compare.LevenshteinDistance(name, leaf) <= limit
}

// isUnquotedEnd reports whether name is the end of path that Arc reads when path has no
// quotes: the part after a character that no identifier holds, such as a space. Both
// are in lower case.
func isUnquotedEnd(name, path string) bool {
	before, ok := strings.CutSuffix(path, name)
	if !ok || before == "" {
		return false
	}
	c := before[len(before)-1]
	return c != '_' && (c < 'a' || c > 'z') && (c < '0' || c > '9')
}
