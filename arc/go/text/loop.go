// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/set"
)

// contextEnd ends the name of each scope in the context of a node.
const contextEnd = "\x00"

// loopGraph is the dataflow graph of a program with a vertex for each channel. A node
// leads to each channel it writes, and a channel leads to each `on` node that reads it.
type loopGraph struct {
	nodes ir.Nodes
	// channels holds the name of each channel vertex.
	channels []string
	next     [][]int
	// contexts holds the scopes around each node, outermost first.
	contexts []string
}

func newLoopGraph(i *ir.IR) *loopGraph {
	var (
		g = &loopGraph{
			nodes:    i.Nodes,
			contexts: make([]string, len(i.Nodes)),
		}
		nodes    = make(map[string]int, len(i.Nodes))
		contexts = make(map[string]string, len(i.Nodes))
		ends     []ir.Transition
		names    = channelNames(i)
		channels = make(map[uint32]int, len(names))
	)
	collectContexts(i.Root, "", contexts, &ends)
	for n, node := range i.Nodes {
		nodes[node.Key] = n
		g.contexts[n] = contexts[node.Key]
	}
	for _, key := range slices.Sorted(maps.Keys(names)) {
		channels[key] = len(i.Nodes) + len(g.channels)
		g.channels = append(g.channels, names[key])
	}
	g.next = make([][]int, len(i.Nodes)+len(g.channels))
	for _, e := range i.Edges {
		source, ok := nodes[e.Source.Node]
		if !ok {
			continue
		}
		target, ok := nodes[e.Target.Node]
		if !ok {
			continue
		}
		// A channel input names its channel and never runs its node.
		p, ok := i.Nodes[target].Inputs.Get(e.Target.Param)
		if ok && p.Type.Kind == types.KindChan {
			continue
		}
		g.next[source] = append(g.next[source], target)
	}
	for n, node := range i.Nodes {
		if node.Type == "on" {
			for key := range node.Channels.Read {
				g.next[channels[key]] = append(g.next[channels[key]], n)
			}
		}
		// set_authority takes control of its channel and writes no value to it.
		if node.Type == "set_authority" || node.Type == "control.set_authority" {
			continue
		}
		for key := range node.Channels.Write {
			g.next[n] = append(g.next[n], channels[key])
		}
	}
	for _, t := range ends {
		n, ok := nodes[t.On.Node]
		// A node that ends its step with each value runs one time, so no loop holds it.
		if ok && (t.Kind == ir.EdgeKindContinuous || i.Nodes[n].Type == "write") {
			g.next[n] = nil
		}
	}
	for v := range g.next {
		slices.Sort(g.next[v])
		g.next[v] = slices.Compact(g.next[v])
	}
	return g
}

// channelNames maps the key of each channel vertex to its name, or else to an alias.
func channelNames(i *ir.IR) map[uint32]string {
	var (
		aliases = make(set.Set[string])
		names   = make(map[uint32]string)
	)
	collectAliases(i.Symbols, aliases)
	name := func(channels map[uint32]string) {
		for key, name := range channels {
			if _, ok := names[key]; !ok || !aliases.Contains(name) {
				names[key] = name
			}
		}
	}
	for _, node := range i.Nodes {
		if node.Type == "on" {
			name(node.Channels.Read)
		}
		name(node.Channels.Write)
	}
	return names
}

// collectAliases adds the name of each channel alias under scope to aliases.
func collectAliases(scope *symbol.Symbol, aliases set.Set[string]) {
	if scope == nil {
		return
	}
	for _, child := range scope.Children() {
		if child.Type.Kind == types.KindChan && child.SourceID != nil {
			aliases.Add(child.Name)
		}
		collectAliases(child, aliases)
	}
}

// collectContexts maps the key of each node under s to its context. A step of a
// sequence that is a single node gets a context of its own. ends gets each transition
// that a node in a step fires, which stops that step.
func collectContexts(
	s ir.Scope,
	context string,
	contexts map[string]string,
	ends *[]ir.Transition,
) {
	visit := func(m ir.Member, own string) {
		if m.Scope != nil {
			collectContexts(*m.Scope, context+m.Scope.Key+contextEnd, contexts, ends)
		} else if m.NodeKey != nil {
			contexts[*m.NodeKey] = own
		}
	}
	for _, stratum := range s.Strata {
		for _, m := range stratum {
			visit(m, context)
		}
	}
	for i, m := range s.Steps {
		visit(m, context+"#"+strconv.Itoa(i)+contextEnd)
	}
	for _, t := range s.Transitions {
		// A node in the strata of s is in no step, so no transition stops it.
		if c := contexts[t.On.Node]; c != context && strings.HasPrefix(c, context) {
			*ends = append(*ends, t)
		}
	}
}

func (g *loopGraph) channel(v int) bool { return v >= len(g.nodes) }

// loops returns each set of two or more vertices that keep accepts, that reach each
// other, and that hold a channel. Each set is in ascending order.
func (g *loopGraph) loops(keep func(v int) bool) [][]int {
	var (
		index   = make([]int, len(g.next))
		low     = make([]int, len(g.next))
		stacked = make([]bool, len(g.next))
		stack   []int
		count   int
		loops   [][]int
		visit   func(v int)
	)
	visit = func(v int) {
		count++
		index[v], low[v] = count, count
		stack = append(stack, v)
		stacked[v] = true
		for _, w := range g.next[v] {
			if !keep(w) {
				continue
			}
			if index[w] == 0 {
				visit(w)
				low[v] = min(low[v], low[w])
			} else if stacked[w] {
				low[v] = min(low[v], index[w])
			}
		}
		if low[v] != index[v] {
			return
		}
		at := len(stack) - 1
		for stack[at] != v {
			at--
		}
		group := slices.Clone(stack[at:])
		stack = stack[:at]
		for _, w := range group {
			stacked[w] = false
		}
		if len(group) > 1 && slices.ContainsFunc(group, g.channel) {
			slices.Sort(group)
			loops = append(loops, group)
		}
	}
	for v := range g.next {
		if keep(v) && index[v] == 0 {
			visit(v)
		}
	}
	return loops
}

// loopThrough returns the shortest loop through one of starts that stays in group and
// holds a channel, from its start on. It returns nil when no start has such a loop.
func (g *loopGraph) loopThrough(starts, group []int) []int {
	for _, start := range starts {
		if loop := g.shortestLoop(start, group); slices.ContainsFunc(loop, g.channel) {
			return loop
		}
	}
	return nil
}

func (g *loopGraph) shortestLoop(start int, group []int) []int {
	var (
		previous = map[int]int{start: start}
		queue    = []int{start}
	)
	for len(queue) > 0 {
		v := queue[0]
		queue = queue[1:]
		for _, w := range g.next[v] {
			if w == start {
				loop := []int{v}
				for v != start {
					v = previous[v]
					loop = append(loop, v)
				}
				slices.Reverse(loop)
				return loop
			}
			if _, found := slices.BinarySearch(group, w); !found {
				continue
			}
			if _, seen := previous[w]; seen {
				continue
			}
			previous[w] = v
			queue = append(queue, w)
		}
	}
	return nil
}

// checkChannelLoops reports each channel loop of i that holds a node with a statement.
// sources maps the key of a node to the statement that made the node. uses maps the key
// of a node of a copy to a note with the line that makes the copy.
func checkChannelLoops(
	i *ir.IR,
	sources map[string]antlr.ParserRuleContext,
	uses map[string]string,
	diag *diagnostics.Diagnostics,
) {
	g := newLoopGraph(i)
	r := loopReporter{g: g, sources: sources, uses: uses, diag: diag}
	for _, group := range g.loops(func(int) bool { return true }) {
		if g.source(group, sources) == nil {
			continue
		}
		looped := r.reportChains(group)
		// The other nodes loop with nodes that can run at different times.
		rest := slices.DeleteFunc(slices.Clone(group), func(v int) bool {
			return g.channel(v) || looped.Contains(v)
		})
		if loop := g.loopThrough(rest, group); loop != nil {
			r.report(
				codes.PossibleFlowLoop,
				"%s: if these flows run at the same time, each write triggers the "+
					"next one, with no end",
				loop,
			)
		}
	}
}

// loopReporter reports loops of g to diag. sources and uses are those of
// checkChannelLoops.
type loopReporter struct {
	g       *loopGraph
	sources map[string]antlr.ParserRuleContext
	uses    map[string]string
	diag    *diagnostics.Diagnostics
}

func (r loopReporter) report(kind diagnostics.Kind, format string, loop []int) {
	at := r.g.source(loop, r.sources)
	d := kind.Atf(at, format, r.g.describe(loop, at, r.sources))
	for _, v := range loop {
		if r.g.channel(v) || r.sources[r.g.nodes[v].Key] != at {
			continue
		}
		if note, ok := r.uses[r.g.nodes[v].Key]; ok {
			d = d.WithNote(note)
			break
		}
	}
	r.diag.Add(d)
}

// reportChains reports each loop of group whose nodes are in one chain of nested
// scopes,
// so they always run together. It returns the nodes of those loops.
func (r loopReporter) reportChains(group []int) set.Set[int] {
	g, looped := r.g, make(set.Set[int], len(group))
	for _, context := range g.contextsOf(group) {
		chain := g.loops(func(v int) bool {
			if _, found := slices.BinarySearch(group, v); !found {
				return false
			}
			return g.channel(v) || strings.HasPrefix(context, g.contexts[v])
		})
		for _, together := range chain {
			var starts []int
			for _, v := range together {
				looped.Add(v)
				if !g.channel(v) && g.contexts[v] == context {
					starts = append(starts, v)
				}
			}
			if loop := g.loopThrough(starts, together); loop != nil {
				r.report(
					codes.FlowLoop,
					"%s: each write triggers the next one, with no end",
					loop,
				)
			}
		}
	}
	return looped
}

// contextsOf returns each context of a node in group, outermost first.
func (g *loopGraph) contextsOf(group []int) []string {
	var contexts []string
	for _, v := range group {
		if !g.channel(v) {
			contexts = append(contexts, g.contexts[v])
		}
	}
	slices.Sort(contexts)
	return slices.Compact(contexts)
}

// source returns the statement of the first node of loop that writes a channel, or of
// its first node with a statement.
func (g *loopGraph) source(
	loop []int,
	sources map[string]antlr.ParserRuleContext,
) antlr.ParserRuleContext {
	var first antlr.ParserRuleContext
	for _, v := range loop {
		if g.channel(v) {
			continue
		}
		at, ok := sources[g.nodes[v].Key]
		if !ok {
			continue
		}
		if len(g.nodes[v].Channels.Write) > 0 {
			return at
		}
		if first == nil {
			first = at
		}
	}
	return first
}

// describe names the channels of loop in order, such as 'a' -> 'b' -> 'a'. It starts
// with the channel that triggers the statement at.
func (g *loopGraph) describe(
	loop []int,
	at antlr.ParserRuleContext,
	sources map[string]antlr.ParserRuleContext,
) string {
	// The writer of the statement comes after its trigger channel, so the names start
	// at the last channel before that writer.
	start := 0
	for i, v := range loop {
		if g.channel(v) {
			continue
		}
		if at != nil && sources[g.nodes[v].Key] == at &&
			len(g.nodes[v].Channels.Write) > 0 {
			start = i
			break
		}
	}
	var names []string
	for i := range loop {
		v := loop[(start+i)%len(loop)]
		if g.channel(v) {
			names = append(names, "'"+g.channels[v-len(g.nodes)]+"'")
		}
	}
	// The trigger channel of the writer is the last channel of the loop from it.
	names = append([]string{names[len(names)-1]}, names...)
	return strings.Join(names, " -> ")
}
