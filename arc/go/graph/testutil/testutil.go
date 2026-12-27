// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil compares the programs that a graph and its text compile to.
package testutil

import (
	"cmp"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/set"
)

// Diff returns how the programs of a and b differ, or "" when they are the same. It
// counts only what the runtime runs:
//   - Node keys do not count. A node is named by its function, params, channels, and
//     the nodes that feed it.
//   - A node with no edges that reads a channel, holds a constant, or writes a
//     channel does not count. Nodes that read one channel or hold one constant, and
//     that no edge enters, count as one.
//   - A node type that names a deprecated function of root counts as that function.
//   - An edge with no kind counts as continuous. An edge into a param that its node
//     does not declare counts as a trigger edge, whatever the param name.
//   - Function bodies compare without whitespace, which text analysis drops.
//
// Diff does not hold for text in which graph.ToText inlined a constant or declared a
// function for a not: compare what those programs write.
func Diff(root *symbol.Symbol, a, b ir.IR) string {
	a, b = active(root, a), active(root, b)
	la, lb := labels(a), labels(b)
	if d := diffLists("nodes", nodeLabels(a, la), nodeLabels(b, lb)); d != "" {
		return d
	}
	if d := diffLists("edges", edgeLabels(a, la), edgeLabels(b, lb)); d != "" {
		return d
	}
	if d := diffLists("functions", functions(a), functions(b)); d != "" {
		return d
	}
	return diffLists("root", scope(a.Root, la), scope(b.Root, lb))
}

// active returns p with canonical node types, and without its nodes that have no edges
// and do nothing.
func active(root *symbol.Symbol, p ir.IR) ir.IR {
	p.Nodes = slices.Clone(p.Nodes)
	for i, n := range p.Nodes {
		if sym := root.Parent.FindChild(n.Type); sym != nil && sym.Deprecated != nil {
			p.Nodes[i].Type = sym.Deprecated.QualifiedName()
		}
	}
	p = mergeSources(p)
	p.Edges = triggers(p)
	joined := make(set.Set[string])
	for _, e := range p.Edges {
		joined.Add(e.Source.Node, e.Target.Node)
	}
	p.Nodes = slices.DeleteFunc(p.Nodes, func(n ir.Node) bool {
		return !joined.Contains(n.Key) && inert(n.Type)
	})
	p.Root = prune(p.Root, keys(p.Nodes))
	return p
}

func inert(typ string) bool {
	return typ == "on" || typ == "constant" || typ == "write"
}

// triggerParam names each edge target that its node does not declare. The runtime
// only gates the node on such an edge, whatever its name.
const triggerParam = "<trigger>"

func triggers(p ir.IR) ir.Edges {
	inputs := make(map[string]types.Params, len(p.Nodes))
	for _, n := range p.Nodes {
		inputs[n.Key] = n.Inputs
	}
	edges := slices.Clone(p.Edges)
	for i, e := range edges {
		if !inputs[e.Target.Node].Has(e.Target.Param) {
			edges[i].Target.Param = triggerParam
		}
	}
	return edges
}

// mergeSources merges the nodes that read one channel or hold one constant, and that
// no edge enters, into the first of them. Each emits the same values at the same time.
func mergeSources(p ir.IR) ir.IR {
	fed := make(set.Set[string])
	for _, e := range p.Edges {
		fed.Add(e.Target.Node)
	}
	first := make(map[string]string)
	merged := make(map[string]string)
	for _, n := range p.Nodes {
		if fed.Contains(n.Key) || (n.Type != "on" && n.Type != "constant") {
			continue
		}
		l := node(n)
		if key, ok := first[l]; ok {
			merged[n.Key] = key
		} else {
			first[l] = n.Key
		}
	}
	if len(merged) == 0 {
		return p
	}
	p.Nodes = slices.DeleteFunc(p.Nodes, func(n ir.Node) bool {
		_, ok := merged[n.Key]
		return ok
	})
	p.Edges = slices.Clone(p.Edges)
	for i, e := range p.Edges {
		if key, ok := merged[e.Source.Node]; ok {
			p.Edges[i].Source.Node = key
		}
	}
	p.Root = prune(p.Root, keys(p.Nodes))
	return p
}

func keys(nodes ir.Nodes) set.Set[string] {
	out := make(set.Set[string], len(nodes))
	for _, n := range nodes {
		out.Add(n.Key)
	}
	return out
}

func prune(s ir.Scope, keep set.Set[string]) ir.Scope {
	filter := func(ms ir.Members) ir.Members {
		var out ir.Members
		for _, m := range ms {
			if m.NodeKey != nil && !keep.Contains(*m.NodeKey) {
				continue
			}
			if m.Scope != nil {
				pruned := prune(*m.Scope, keep)
				m.Scope = &pruned
			}
			out = append(out, m)
		}
		return out
	}
	strata := make([]ir.Members, 0, len(s.Strata))
	for _, stratum := range s.Strata {
		if f := filter(stratum); len(f) > 0 {
			strata = append(strata, f)
		}
	}
	s.Strata = strata
	s.Steps = filter(s.Steps)
	return s
}

func diffLists(what string, a, b []string) string {
	slices.Sort(a)
	slices.Sort(b)
	if slices.Equal(a, b) {
		return ""
	}
	return fmt.Sprintf(
		"%s differ:\n  graph: %s\n  text:  %s",
		what,
		strings.Join(a, "\n         "),
		strings.Join(b, "\n         "),
	)
}

// labels returns the label of each node of p by key.
func labels(p ir.IR) map[string]string {
	in := make(map[string][]ir.Edge)
	for _, e := range p.Edges {
		in[e.Target.Node] = append(in[e.Target.Node], e)
	}
	nodes := make(map[string]ir.Node, len(p.Nodes))
	for _, n := range p.Nodes {
		nodes[n.Key] = n
	}
	out := make(map[string]string, len(p.Nodes))
	var label func(key string, depth int) string
	label = func(key string, depth int) string {
		if l, ok := out[key]; ok {
			return l
		}
		if depth > len(p.Nodes) {
			return "<cycle>"
		}
		n := nodes[key]
		feeds := make([]string, len(in[key]))
		for i, e := range in[key] {
			feeds[i] = fmt.Sprintf(
				"%s.%s %s %s",
				label(e.Source.Node, depth+1),
				e.Source.Param,
				kind(e.Kind),
				e.Target.Param,
			)
		}
		slices.Sort(feeds)
		l := node(n)
		if len(feeds) > 0 {
			l += " <- [" + strings.Join(feeds, ", ") + "]"
		}
		out[key] = l
		return l
	}
	for _, n := range p.Nodes {
		label(n.Key, 0)
	}
	return out
}

func node(n ir.Node) string {
	return fmt.Sprintf(
		"%s(%s) -> (%s) %s",
		n.Type,
		params(n.Inputs),
		params(n.Outputs),
		channels(n.Channels),
	)
}

func params(ps types.Params) string {
	parts := make([]string, len(ps))
	for i, p := range ps {
		parts[i] = p.Name + " " + p.Type.String()
		if p.Value != nil {
			parts[i] += " = " + value(p.Value, p.Type)
		}
	}
	return strings.Join(parts, ", ")
}

// value prints v so that the numbers the runtime casts to one value print alike.
func value(v any, t types.Type) string {
	switch x := types.DecodeValue(v, t).(type) {
	case string, bool:
		return fmt.Sprintf("%q", fmt.Sprint(x))
	default:
		return fmt.Sprintf("%v", toFloat(x))
	}
}

func toFloat(v any) any {
	r := reflect.ValueOf(v)
	switch {
	case r.CanInt():
		return float64(r.Int())
	case r.CanUint():
		return float64(r.Uint())
	case r.CanFloat():
		return r.Float()
	}
	return v
}

func channels(c types.Channels) string {
	return fmt.Sprintf("read%v write%v", sortedMap(c.Read), sortedMap(c.Write))
}

func sortedMap(m map[uint32]string) []string {
	keys := slices.Sorted(maps.Keys(m))
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = fmt.Sprintf("%d:%s", k, m[k])
	}
	return out
}

func kind(k ir.EdgeKind) string {
	if k == ir.EdgeKindConditional {
		return "=>"
	}
	return "->"
}

func nodeLabels(p ir.IR, l map[string]string) []string {
	out := make([]string, len(p.Nodes))
	for i, n := range p.Nodes {
		out[i] = l[n.Key]
	}
	return out
}

func edgeLabels(p ir.IR, l map[string]string) []string {
	out := make([]string, len(p.Edges))
	for i, e := range p.Edges {
		out[i] = fmt.Sprintf(
			"%s.%s %s %s.%s",
			l[e.Source.Node],
			e.Source.Param,
			kind(e.Kind),
			l[e.Target.Node],
			e.Target.Param,
		)
	}
	return out
}

func functions(p ir.IR) []string {
	out := make([]string, len(p.Functions))
	for i, f := range p.Functions {
		out[i] = fmt.Sprintf(
			"%s(%s) -> (%s) %s %q",
			f.Key,
			params(f.Inputs),
			params(f.Outputs),
			channels(f.Channels),
			strings.Join(strings.Fields(f.Body.Raw), ""),
		)
	}
	return out
}

// scope returns one line for each stratum, step, transition, and activation of s,
// with node keys replaced by labels.
func scope(s ir.Scope, l map[string]string) []string {
	out := make([]string, 0, 1+len(s.Transitions)+len(s.Activations))
	out = append(out, fmt.Sprintf("scope %s %s %s", s.Key, s.Mode, s.Liveness))
	for i, stratum := range s.Strata {
		prefix := fmt.Sprintf("%s stratum %d", s.Key, i)
		out = append(out, members(prefix, stratum, l)...)
	}
	out = append(out, members(s.Key+" steps", s.Steps, l)...)
	for _, t := range s.Transitions {
		out = append(out, fmt.Sprintf("%s transition %v", s.Key, t))
	}
	for _, a := range s.Activations {
		out = append(out, fmt.Sprintf("%s activation %v", s.Key, a))
	}
	return out
}

func members(prefix string, ms ir.Members, l map[string]string) []string {
	var out []string
	for _, m := range ms {
		if m.NodeKey != nil {
			out = append(out, prefix+" "+l[*m.NodeKey])
		}
		if m.Scope != nil {
			out = append(out, scope(*m.Scope, l)...)
		}
	}
	return slices.SortedFunc(slices.Values(out), cmp.Compare[string])
}
