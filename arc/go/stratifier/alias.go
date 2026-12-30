// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package stratifier

import (
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/x/set"
)

// alias holds the nodes that depend on which channel a channel alias names.
type alias struct {
	// switches holds the key of each node that points the alias at another channel.
	switches set.Set[string]
	// uses holds the key of each node that takes the channel of the alias. An "on" node
	// is not one: it gives only samples that come after its scope starts.
	uses set.Set[string]
}

// collectAliases returns the channel aliases of prog that a node switches.
func collectAliases(prog *ir.IR) []alias {
	// initial maps the key of each node that holds a channel to its input for the
	// first channel, which is not a switch.
	initial := make(map[string]string)
	readers := set.New[string]()
	for _, n := range prog.Nodes {
		if n.HoldsChannel() && len(n.Inputs) > 0 {
			initial[n.Key] = n.Inputs[0].Name
		} else if n.Type == "on" {
			readers.Add(n.Key)
		}
	}
	if len(initial) == 0 {
		return nil
	}
	uses := make(map[string]set.Set[string], len(initial))
	switches := make(map[string]set.Set[string], len(initial))
	add := func(to map[string]set.Set[string], holder, node string) {
		if to[holder] == nil {
			to[holder] = set.New[string]()
		}
		to[holder].Add(node)
	}
	for _, e := range prog.Edges {
		src, tgt := e.Source.Node, e.Target.Node
		if _, ok := initial[src]; ok && !readers.Contains(tgt) {
			add(uses, src, tgt)
		}
		if first, ok := initial[tgt]; ok && e.Target.Param != first {
			add(switches, tgt, src)
		}
	}
	aliases := make([]alias, 0, len(switches))
	for holder, s := range switches {
		aliases = append(aliases, alias{switches: s, uses: uses[holder]})
	}
	return aliases
}

// linePair holds the indices of two members that take effect in line order.
type linePair struct{ above, below int }

// lineOrder returns the pairs that keep each switch of an alias between the uses above
// it and the uses below it. ownership maps the key of a node to the index of its
// member.
func lineOrder(aliases []alias, ownership map[string]int) []linePair {
	var pairs []linePair
	for _, a := range aliases {
		switches, uses := owners(a.switches, ownership), owners(a.uses, ownership)
		for s := range switches {
			for u := range uses {
				if u < s {
					pairs = append(pairs, linePair{above: u, below: s})
				} else if s < u {
					pairs = append(pairs, linePair{above: s, below: u})
				}
			}
			for o := range switches {
				if o < s {
					pairs = append(pairs, linePair{above: o, below: s})
				}
			}
		}
	}
	return pairs
}

func owners(keys set.Set[string], ownership map[string]int) set.Set[int] {
	out := set.New[int]()
	for k := range keys {
		if i, ok := ownership[k]; ok {
			out.Add(i)
		}
	}
	return out
}
