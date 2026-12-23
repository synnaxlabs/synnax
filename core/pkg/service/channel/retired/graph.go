// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package retired

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
)

const (
	// typeKey is the input of a graph node that names its function.
	typeKey = "type"
	// channelInput is the input of a read, a write, and a time.of node that holds the
	// channel.
	channelInput = "channel"
	readNode     = "on"
	// controlSetAuthority is the qualified name of set_authority.
	controlSetAuthority = "control." + setAuthority
	// nodeGap is the distance between a node and its copy.
	nodeGap    = 100
	timeOfNode = timeModule + ".of"
)

// nodeUse is an input of a graph node that holds a channel.
type nodeUse struct {
	node, function, param string
	key                   channel.Key
	role                  role
	// value and trigger are those of the call that a set_authority node makes.
	value, trigger string
}

// nodes returns the uses of channels by the nodes of g, in the order of the nodes.
func (c converter) nodes(g *graph.Graph) []nodeUse {
	if g == nil {
		return nil
	}
	params := make(map[string]types.Params)
	for _, sym := range c.facts.Ambient {
		if sym.Kind == symbol.KindModule {
			for _, member := range sym.Children() {
				params[sym.Name+"."+member.Name] = member.Type.Inputs
			}
			continue
		}
		params[sym.Name] = sym.Type.Inputs
	}
	// A function of the graph shadows a global one of the same name.
	for _, f := range g.Functions {
		params[f.Key] = f.Inputs
	}
	var uses []nodeUse
	for _, n := range g.Nodes {
		inputs := g.Inputs[n.Key]
		function, _ := inputs[typeKey].(string)
		for _, p := range params[function] {
			if p.Type.Kind != types.KindChan {
				continue
			}
			sets := function == setAuthority || function == controlSetAuthority
			key, ok := graph.ChannelKey(inputs[p.Name])
			if (!ok || key == 0) && !sets {
				continue
			}
			u := nodeUse{
				node:     n.Key,
				function: function,
				param:    p.Name,
				key:      channel.Key(key),
			}
			switch {
			case sets:
				u.role = roleCommand
				u.value, u.trigger = levelOn(g, n.Key)
			case function == timeOfNode:
				u.role = roleTimeOf
			case p.Type.ChanDirection != types.ChanDirectionRead:
				u.role = roleWrite
			}
			uses = append(uses, u)
		}
	}
	return uses
}

// convertGraph returns g with the changes that plans make to uses, and adds to res what
// it changed and what stays.
func convertGraph(
	g graph.Graph,
	uses []nodeUse,
	plans map[channel.Key]plan,
	levels authority,
	res *Result,
) graph.Graph {
	g.Functions = slices.Clone(g.Functions)
	g.Inputs = maps.Clone(g.Inputs)
	for _, u := range uses {
		p, ok := plans[u.key]
		if u.role == roleCommand {
			site := Site{Source: -1, Node: u.node}
			if levels.report(res, plans, u.key, site, false) {
				continue
			}
			to, _, changes := levels.settings(plans, levels.node(u.node))
			if changes {
				g = settleNode(g, u.node, to)
			}
			continue
		}
		if !ok {
			continue
		}
		site := Site{Source: -1, Node: u.node}
		switch {
		case p.stays(u.role != roleWrite):
			if u.role != roleWrite {
				res.Stays = append(res.Stays, Stop{Site: site, Channel: p.channel})
			}
		case p.extra && u.role == roleWrite:
			// Retarget moves the node once the new channel has a key.
		case u.role == roleWrite:
			res.Stops = append(res.Stops, Stop{
				Site: site, Channel: p.channel, Writes: p.writes, Source: p.source,
			})
		case u.function == readNode || u.role == roleTimeOf:
			inputs := maps.Clone(g.Inputs[u.node])
			inputs[typeKey] = timeOfNode
			inputs[channelInput] = float64(p.source.Key)
			g.Inputs[u.node] = inputs
			res.Reads = append(res.Reads, Read{
				Site: site, Channel: p.channel, Source: p.source,
			})
		default:
			res.Stops = append(res.Stops, Stop{
				Site: site, Channel: p.channel, Input: true, Source: p.source,
			})
		}
	}
	for _, u := range uses {
		if slices.ContainsFunc(res.Stops, func(s Stop) bool {
			return s.Node == u.node && s.Channel.Key == u.key
		}) {
			// The key of a deleted channel compiles, and so does null after an export
			// and an import. A number that is no channel key never does.
			inputs := maps.Clone(g.Inputs[u.node])
			inputs[u.param] = float64(-1)
			g.Inputs[u.node] = inputs
		}
	}
	return g
}

// levelOn returns the text of the level that the set_authority node of key sets, which
// is empty when an edge gives it, and the sources that trigger the node.
func levelOn(g *graph.Graph, key string) (value, trigger string) {
	if v, ok := g.Inputs[key]["value"]; ok {
		value = fmt.Sprint(v)
	}
	var sources []string
	for _, e := range g.Edges {
		if e.Target.Node != key {
			continue
		}
		if e.Target.Param == "value" {
			value = ""
		}
		sources = append(sources, fmt.Sprintf(
			"%s %s %s", e.Source.Node, e.Source.Param, e.Target.Param,
		))
	}
	slices.Sort(sources)
	return value, strings.Join(sources, "\n")
}

// settleNode returns g with one node for each of to in the place of the set_authority
// node of key.
func settleNode(g graph.Graph, key string, to []setting) graph.Graph {
	i := slices.IndexFunc(g.Nodes, func(n graph.Node) bool { return n.Key == key })
	node, inputs, edges := g.Nodes[i], g.Inputs[key], g.Edges
	g = removeNode(g, key)
	for n, t := range to {
		own := node
		if n > 0 {
			own.Key = fmt.Sprintf("%s-%d", key, t.user.Key)
			own.Position.Y += float64(n) * nodeGap
		}
		g.Nodes = append(g.Nodes, own)
		set := maps.Clone(inputs)
		if t.user.Key != 0 {
			set[channelInput] = float64(t.user.Key)
		}
		if v := levelOf(t.value); t.value != "" && v.constant() {
			set["value"] = float64(v.lo)
		}
		g.Inputs[own.Key] = set
		for _, e := range edges {
			if e.Target.Node != key {
				continue
			}
			if n > 0 {
				e.Key = fmt.Sprintf("%s-%d", e.Key, t.user.Key)
				e.Target.Node = own.Key
			}
			g.Edges = append(g.Edges, e)
		}
	}
	return g
}

// removeNode returns g with no node of key, and none of its edges.
func removeNode(g graph.Graph, key string) graph.Graph {
	g.Nodes = slices.DeleteFunc(slices.Clone(g.Nodes), func(n graph.Node) bool {
		return n.Key == key
	})
	g.Edges = slices.DeleteFunc(slices.Clone(g.Edges), func(e graph.Edge) bool {
		return e.Source.Node == key || e.Target.Node == key
	})
	delete(g.Inputs, key)
	return g
}

// Retarget returns program with each graph node that holds a key of to in an input on
// that key's value. Call it with the key of the channel at Channel.Extra for each
// channel in Result.Extra.
func Retarget(
	program Program,
	facts Facts,
	to map[channel.Key]channel.Key,
) Program {
	if program.Graph == nil {
		return program
	}
	g := *program.Graph
	g.Inputs = maps.Clone(g.Inputs)
	for _, u := range (converter{facts: facts}).nodes(&g) {
		next, ok := to[u.key]
		if !ok {
			continue
		}
		inputs := maps.Clone(g.Inputs[u.node])
		inputs[u.param] = float64(next)
		g.Inputs[u.node] = inputs
	}
	program.Graph = &g
	return program
}
