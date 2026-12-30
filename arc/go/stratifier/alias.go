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
	// switches holds the key of each node that points the alias at a channel.
	switches set.Set[string]
	// uses holds the key of each node that reads or writes through the alias.
	uses set.Set[string]
}

// collectAliases returns the channel aliases of prog that a node switches.
func collectAliases(prog *ir.IR) []alias {
	holders := set.New[string]()
	for _, n := range prog.Nodes {
		if n.HoldsChannel() {
			holders.Add(n.Key)
		}
	}
	if len(holders) == 0 {
		return nil
	}
	targets := make(map[string][]string, len(holders))
	switches := make(map[string]set.Set[string], len(holders))
	for _, e := range prog.Edges {
		src, tgt := e.Source.Node, e.Target.Node
		if holders.Contains(src) {
			targets[src] = append(targets[src], tgt)
		} else if holders.Contains(tgt) {
			if switches[tgt] == nil {
				switches[tgt] = set.New[string]()
			}
			switches[tgt].Add(src)
		}
	}
	aliases := make([]alias, 0, len(switches))
	for holder, s := range switches {
		uses, seen := set.New[string](), set.New(holder)
		// A parameter that takes the alias follows it, so its uses count too.
		for pending := []string{holder}; len(pending) > 0; pending = pending[1:] {
			for _, t := range targets[pending[0]] {
				if !holders.Contains(t) {
					uses.Add(t)
				} else if !seen.Contains(t) {
					seen.Add(t)
					pending = append(pending, t)
				}
			}
		}
		aliases = append(aliases, alias{switches: s, uses: uses})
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
