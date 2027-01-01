// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc

import (
	"context"
	"slices"

	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc/drift"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/encoding/msgpack"
)

// channelParams maps the name of each flow function to the channel params that a graph
// node sets in its inputs.
type channelParams map[string]types.Params

// newChannelParams returns the channel params of each flow function in syms, module
// members by their qualified name.
func newChannelParams(syms []*symbol.Symbol) channelParams {
	params := make(channelParams)
	var add func(name string, sym *symbol.Symbol)
	add = func(name string, sym *symbol.Symbol) {
		if sym.Kind == symbol.KindModule {
			for _, member := range sym.Children() {
				add(name+"."+member.Name, member)
			}
			return
		}
		if sym.Kind != symbol.KindFunction {
			return
		}
		if p := channelInputs(sym.Type.Inputs); len(p) > 0 {
			params[name] = p
		}
	}
	for _, sym := range syms {
		add(sym.Name, sym)
	}
	return params
}

// channelInputs returns the params in inputs that take a channel.
func channelInputs(inputs types.Params) types.Params {
	return slices.DeleteFunc(slices.Clone(inputs), func(p types.Param) bool {
		return p.Type.Kind != types.KindChan
	})
}

// canWrite reports whether a node can write the channel that it sets on p. A param with
// no direction can write.
func canWrite(p types.Param) bool {
	return p.Type.ChanDirection != types.ChanDirectionRead
}

// nodeKeys returns list and the channel k that each node of g sets on each channel
// param p for which holds(p, k) is true, sorted with no repeats, in one allocation.
func (c channelParams) nodeKeys(
	list []channel.Key,
	g graph.Graph,
	holds func(p types.Param, k channel.Key) bool,
) []channel.Key {
	keys := make([]channel.Key, len(list), len(list)+len(g.Nodes))
	copy(keys, list)
	c.eachNodeKey(g, func(_ msgpack.EncodedJSON, p types.Param, k channel.Key) {
		if holds(p, k) {
			keys = append(keys, k)
		}
	})
	slices.Sort(keys)
	return slices.Compact(keys)
}

// written returns the channels that the nodes of g set on params that can write, sorted
// with no repeats.
func (c channelParams) written(g graph.Graph) []channel.Key {
	return c.nodeKeys(nil, g, func(p types.Param, _ channel.Key) bool {
		return canWrite(p)
	})
}

// eachNodeKey calls f with the inputs, param, and channel of each channel param that a
// node of g sets, as eachNodeParam finds them. A value that is no channel key counts
// for nothing.
func (c channelParams) eachNodeKey(
	g graph.Graph,
	f func(inputs msgpack.EncodedJSON, p types.Param, k channel.Key),
) {
	c.eachNodeParam(g, func(_ string, inputs msgpack.EncodedJSON, p types.Param) {
		// The zero key names no channel.
		if k, ok := graph.ChannelKey(inputs[p.Name]); ok && k != 0 {
			f(inputs, p, channel.Key(k))
		}
	})
}

// eachNodeParam calls f with the key and inputs of a node of g and each channel param
// that the node sets, whatever its value. A function of g shadows a flow function of
// the same name.
func (c channelParams) eachNodeParam(
	g graph.Graph,
	f func(node string, inputs msgpack.EncodedJSON, p types.Param),
) {
	for _, n := range g.Nodes {
		inputs := g.Inputs[n.Key]
		name, _ := inputs["type"].(string)
		params, ok := c[name]
		if i := slices.IndexFunc(g.Functions, func(f ir.Function) bool {
			return f.Key == name
		}); i >= 0 {
			params, ok = g.Functions[i].Inputs, true
		}
		if !ok {
			continue
		}
		for _, p := range params {
			if _, set := inputs[p.Name]; set && p.Type.Kind == types.KindChan {
				f(n.Key, inputs, p)
			}
		}
	}
}

// NodeInput is an input of a graph node that holds a channel.
type NodeInput struct {
	// Type is the function that the node calls.
	Type string
	// Param is the name of the input.
	Param string
	// Channel is the channel that the input holds.
	Channel channel.Key
}

// NodeInputs returns each input of a graph node in src that holds a channel, in the
// order of the nodes. A text source has none.
func (s *Service) NodeInputs(src Source) []NodeInput {
	g, ok := src.Variant.(GraphSource)
	if !ok {
		return nil
	}
	var inputs []NodeInput
	s.params().eachNodeKey(
		g.Graph,
		func(values msgpack.EncodedJSON, p types.Param, k channel.Key) {
			called, _ := values["type"].(string)
			inputs = append(inputs, NodeInput{Type: called, Param: p.Name, Channel: k})
		},
	)
	return inputs
}

// heldChannels reads and edits the channels that an Arc holds: its reads and writes
// lists, which cache the channels that its text or the functions of its graph name at
// each compile, and the channel inputs of its graph nodes. params returns the channel
// params of the flow functions that a graph node can be.
type heldChannels struct{ params func() channelParams }

// reads returns the reads list of a and, in a graph Arc, the channel of each node input
// whose param only reads and that no input which can write holds.
func (c heldChannels) reads(a *Arc) []channel.Key {
	b := a.Base()
	src, ok := b.Source.Variant.(GraphSource)
	if !ok {
		return b.Reads
	}
	params := c.params()
	written := params.written(src.Graph)
	return params.nodeKeys(b.Reads, src.Graph, func(p types.Param, k channel.Key) bool {
		_, w := slices.BinarySearch(written, k)
		return !canWrite(p) && !w
	})
}

func (heldChannels) writes(a *Arc) []channel.Key { return a.Base().Writes }

// all returns every channel that an Arc with base b holds: its lists and, in a graph
// Arc, the channel of each node input.
func (c heldChannels) all(b Base) []channel.Key {
	lists := slices.Concat(b.Reads, b.Writes)
	src, ok := b.Source.Variant.(GraphSource)
	if !ok {
		return lists
	}
	return c.params().nodeKeys(lists, src.Graph, func(types.Param, channel.Key) bool {
		return true
	})
}

// writeInputs returns the channel of each node input of a graph Arc whose param can
// write.
func (c heldChannels) writeInputs(a *Arc) []channel.Key {
	src, ok := a.Base().Source.Variant.(GraphSource)
	if !ok {
		return nil
	}
	return c.params().written(src.Graph)
}

// detach removes t from both lists of a and clears each node input that holds it. All
// the references share it, as no one of them holds every place where a holds t.
func (c heldChannels) detach(a *Arc, t channel.Key) {
	b := a.Base()
	held := func(k channel.Key) bool { return k == t }
	b.Reads = slices.DeleteFunc(b.Reads, held)
	b.Writes = slices.DeleteFunc(b.Writes, held)
	a.SetBase(b)
	if src, ok := b.Source.Variant.(GraphSource); ok {
		c.params().eachNodeKey(
			src.Graph,
			func(inputs msgpack.EncodedJSON, p types.Param, k channel.Key) {
				if k == t {
					delete(inputs, p.Name)
				}
			},
		)
	}
}

// retargetReads moves each key that to maps in the reads list of a and in each node
// input whose param only reads, except a key that an input which can write holds. The
// list stays sorted.
func (c heldChannels) retargetReads(
	_ context.Context,
	_ gorp.Tx,
	a *Arc,
	to map[channel.Key]channel.Key,
) error {
	b := a.Base()
	b.Reads = retargetList(b.Reads, to)
	a.SetBase(b)
	src, ok := b.Source.Variant.(GraphSource)
	if !ok {
		return nil
	}
	params := c.params()
	written := params.written(src.Graph)
	params.eachNodeKey(
		src.Graph,
		func(inputs msgpack.EncodedJSON, p types.Param, k channel.Key) {
			if _, w := slices.BinarySearch(written, k); w {
				return
			}
			if t, ok := to[k]; ok {
				inputs[p.Name] = float64(t)
			}
		},
	)
	return nil
}

// retargetWrites moves each key that to maps in the writes list of a, which stays
// sorted.
func (heldChannels) retargetWrites(
	_ context.Context,
	_ gorp.Tx,
	a *Arc,
	to map[channel.Key]channel.Key,
) error {
	b := a.Base()
	b.Writes = retargetList(b.Writes, to)
	a.SetBase(b)
	return nil
}

// retargetList returns keys with each key that to maps moved to its target, sorted.
func retargetList(keys []channel.Key, to map[channel.Key]channel.Key) []channel.Key {
	keys = gorp.RetargetEach(
		keys,
		to,
		func(k channel.Key) channel.Key { return k },
		func(k *channel.Key, t channel.Key) { *k = t },
	)
	slices.Sort(keys)
	return keys
}

// newChannelReference returns the reference name, with tag, from each Arc to the
// channels that targets returns. A deleted channel stays in the Arc. A nil retarget
// makes a reference that cannot retarget, and no retarget changes the text.
func newChannelReference(
	name string,
	tag uint8,
	targets func(*Arc) []channel.Key,
	detach func(*Arc, channel.Key),
	retarget func(context.Context, gorp.Tx, *Arc, map[channel.Key]channel.Key) error,
) *gorp.KeyReference[Key, *Arc, channel.Key] {
	return gorp.NewKeyReference(gorp.KeyReferenceConfig[Key, *Arc, channel.Key]{
		Name:     name,
		Table:    string(resource.TypeChannel),
		OnDelete: gorp.Weak,
		Kind:     gorp.Use,
		Tag:      tag,
		Targets:  targets,
		Detach:   detach,
		Retarget: retarget,
	})
}

// channelReferences are the references from each Arc to the channels it uses.
type channelReferences struct {
	reads, writes, writeInputs *gorp.KeyReference[Key, *Arc, channel.Key]
}

func (r channelReferences) all() []gorp.Reference[Key, *Arc] {
	return []gorp.Reference[Key, *Arc]{r.reads, r.writes, r.writeInputs}
}

// newChannelReferences returns the references from each Arc to the channels it uses:
// reads, its reads list and the graph inputs that only read; writes, its writes list;
// and write_inputs, the graph inputs that can write. The lists only cache the channels
// that the text or functions name, so they follow a heal, as the inputs that only read
// do. write_inputs cannot retarget, so no heal moves the output of a node. params
// returns the channel params of the flow functions that a graph node can be.
func newChannelReferences(params func() channelParams) channelReferences {
	c := heldChannels{params: params}
	read, write := channel.DirectionRead.Tag(), channel.DirectionWrite.Tag()
	return channelReferences{
		reads: newChannelReference(
			"reads", read, c.reads, c.detach, c.retargetReads,
		),
		writes: newChannelReference(
			"writes", write, c.writes, c.detach, c.retargetWrites,
		),
		writeInputs: newChannelReference(
			"write_inputs", write, c.writeInputs, c.detach, nil,
		),
	}
}

// newDeployedReferences returns the references from each drift record to the channels
// that the program its task last ran reads and writes. A deleted channel stays in the
// record.
func newDeployedReferences() []gorp.Reference[drift.Key, *drift.Record] {
	deployed := func(
		name string,
		tag uint8,
		list func(*drift.Record) []channel.Key,
	) gorp.Reference[drift.Key, *drift.Record] {
		return gorp.NewKeyReference(
			gorp.KeyReferenceConfig[drift.Key, *drift.Record, channel.Key]{
				Name:     name,
				Table:    string(resource.TypeChannel),
				OnDelete: gorp.Weak,
				Kind:     gorp.Use,
				Tag:      tag,
				Targets:  list,
			},
		)
	}
	return []gorp.Reference[drift.Key, *drift.Record]{
		deployed(
			"reads",
			channel.DirectionRead.Tag(),
			func(r *drift.Record) []channel.Key { return r.Reads },
		),
		deployed(
			"writes",
			channel.DirectionWrite.Tag(),
			func(r *drift.Record) []channel.Key { return r.Writes },
		),
	}
}
