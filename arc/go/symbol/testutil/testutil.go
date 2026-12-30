// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil provides helpers for the specs of the symbol package and its users.
package testutil

import (
	"context"
	"slices"
	"strings"

	"github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/x/compare"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

// NewRoot builds a root with all STL symbols plus extras in the ambient prelude.
func NewRoot(resolver symbol.Resolver, extras ...symbol.Symbol) *symbol.Symbol {
	return newRoot(resolver, stl.NewSymbols(), extras)
}

// NewStoredRoot is NewRoot for text that a release before v0.63 stored
// (stl.NewStoredSymbols).
func NewStoredRoot(resolver symbol.Resolver, extras ...symbol.Symbol) *symbol.Symbol {
	return newRoot(resolver, stl.NewStoredSymbols(), extras)
}

func newRoot(
	resolver symbol.Resolver,
	stlSyms []*symbol.Symbol,
	extras []symbol.Symbol,
) *symbol.Symbol {
	syms := make([]*symbol.Symbol, 0, len(stlSyms)+len(extras))
	syms = append(syms, stlSyms...)
	for i := range extras {
		s := extras[i]
		syms = append(syms, &s)
	}
	return symbol.NewRoot(resolver, syms)
}

// BeAValidationPathError matches a validate.PathError wrapping validate.ErrValidation,
// which PathError has no Unwrap for, so MatchError(validate.ErrValidation) misses it.
func BeAValidationPathError() types.GomegaMatcher {
	return gomega.MatchError(func(err error) bool {
		pathErr, ok := errors.AsType[validate.PathError](err)
		return ok && errors.Is(pathErr.Err, validate.ErrValidation)
	}, "be a validation path error")
}

// NewGraphRoot is NewRoot plus symbol.AutoImportModules. Graph-mode tests
// use this to install KindModuleAlias children on the root so qualified
// names like "math.avg" resolve without an explicit import.
func NewGraphRoot(resolver symbol.Resolver, extras ...symbol.Symbol) *symbol.Symbol {
	root := NewRoot(resolver, extras...)
	symbol.AutoImportModules(root)
	return root
}

// FirstChildOfKind returns the first direct child of s with the given kind.
// Returns query.ErrNotFound when no matching child exists. Used by tests
// that need to drill into a known scope shape (e.g. a function's block
// child); production code resolves by name or kind-filter instead.
func FirstChildOfKind(s *symbol.Symbol, kind symbol.Kind) (*symbol.Symbol, error) {
	for _, child := range s.Children() {
		if child.Kind == kind {
			return child, nil
		}
	}
	return nil, errors.Wrap(query.ErrNotFound, "undefined symbol")
}

// StaticResolver is a symbol.Resolver over a fixed slice of symbols. It stands in for
// the resolver of the channels of a cluster. Production code must not import it.
type StaticResolver []symbol.Symbol

var _ symbol.Resolver = StaticResolver(nil)

// With returns a copy of the resolver with s appended. It does not change r.
func (r StaticResolver) With(s symbol.Symbol) StaticResolver {
	return append(slices.Clip(r), s)
}

// Without returns a copy of the resolver without the first entry whose Name matches
// name. It returns r when no entry matches, and it does not change r.
func (r StaticResolver) Without(name string) StaticResolver {
	i := slices.IndexFunc(r, func(s symbol.Symbol) bool { return s.Name == name })
	if i < 0 {
		return r
	}
	return slices.Concat(r[:i], r[i+1:])
}

// Resolve looks up name by scanning the slice. Returns query.ErrNotFound
// (wrapped) when the name is absent.
func (r StaticResolver) Resolve(
	_ context.Context,
	name string,
) (*symbol.Symbol, error) {
	for i := range r {
		if r[i].Name == name {
			sym := r[i]
			return &sym, nil
		}
	}
	return nil, errors.Wrapf(query.ErrNotFound, "symbol %s not found", name)
}

// ResolveKey looks up the entry whose ID is key by scanning the slice. It returns
// query.ErrNotFound (wrapped) when no entry has the key.
func (r StaticResolver) ResolveKey(
	_ context.Context,
	key uint32,
) (*symbol.Symbol, error) {
	for i := range r {
		if uint32(r[i].ID) == key {
			sym := r[i]
			return &sym, nil
		}
	}
	return nil, errors.Wrapf(query.ErrNotFound, "symbol with key %d not found", key)
}

// Search returns entries whose name, or the last segment of whose path, has the given
// prefix, as a search of channels by name does, or whose name is within a Levenshtein
// distance of 2 from the term.
func (r StaticResolver) Search(
	_ context.Context,
	term string,
) ([]*symbol.Symbol, error) {
	var results []*symbol.Symbol
	for i := range r {
		name := r[i].Name
		last := name[strings.LastIndexByte(name, '.')+1:]
		if strings.HasPrefix(name, term) ||
			strings.HasPrefix(last, term) ||
			(len(term) > 2 && compare.LevenshteinDistance(name, term) <= 2) {
			s := r[i]
			results = append(results, &s)
		}
	}
	return results, nil
}
