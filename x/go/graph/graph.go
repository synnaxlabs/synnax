// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package graph finds the strongly connected components of a directed graph. Callers
// use them to find cycles among dependencies.
package graph

import (
	"cmp"
	"maps"
	"slices"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// TarjanSCC returns all strongly connected components of the directed graph represented
// by the adjacency list adj. Each SCC is a slice of nodes. Singleton nodes that do not
// participate in a cycle are still returned as single-element SCCs. The order of SCCs
// is reverse topological. Node visitation order and SCC member order are sorted for
// deterministic output. O(V log V + E) time, O(V + E) space.
func TarjanSCC[T cmp.Ordered](adj map[T][]T) [][]T {
	var (
		idx      int
		stack    []T
		onStack  = make(set.Set[T])
		indices  = make(map[T]int)
		lowlinks = make(map[T]int)
		defined  = make(set.Set[T])
		sccs     [][]T
	)
	var strongconnect func(v T)
	strongconnect = func(v T) {
		indices[v] = idx
		lowlinks[v] = idx
		idx++
		defined.Add(v)
		stack = append(stack, v)
		onStack.Add(v)
		for _, w := range slices.Sorted(slices.Values(adj[v])) {
			if !defined.Contains(w) {
				strongconnect(w)
				lowlinks[v] = min(lowlinks[v], lowlinks[w])
			} else if onStack.Contains(w) {
				lowlinks[v] = min(lowlinks[v], indices[w])
			}
		}
		if lowlinks[v] == indices[v] {
			var scc []T
			for {
				w := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				onStack.Remove(w)
				scc = append(scc, w)
				if w == v {
					break
				}
			}
			sccs = append(sccs, scc)
		}
	}
	for _, v := range slices.Sorted(maps.Keys(adj)) {
		if !defined.Contains(v) {
			strongconnect(v)
		}
	}
	for _, scc := range sccs {
		slices.Sort(scc)
	}
	return sccs
}

// ErrCyclicDependency reports that a graph contains a cycle.
var ErrCyclicDependency = errors.New("cyclic dependency detected")
