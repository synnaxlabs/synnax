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
	"maps"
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
	"github.com/synnaxlabs/x/set"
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
func canWrite(
	p types.Param,
) bool {
	return p.Type.ChanDirection != types.ChanDirectionRead
}

// nodeKeys returns list and the channel that each node of g sets on a channel param
// that can write when writes is true, else on one that only reads, sorted with no
// repeats, in one allocation.
func (c channelParams) nodeKeys(
	list []channel.Key,
	g graph.Graph,
	writes bool,
) []channel.Key {
	keys := make([]channel.Key, len(list), len(list)+len(g.Nodes))
	copy(keys, list)
	c.eachNodeKey(g, func(_ msgpack.EncodedJSON, p types.Param, k channel.Key) {
		if canWrite(p) == writes {
			keys = append(keys, k)
		}
	})
	slices.Sort(keys)
	return slices.Compact(keys)
}

// eachNodeKey calls f with the inputs, param, and channel of each channel param that a
// node of g sets. A function of g shadows a flow function of the same name, and a value
// that is no channel key counts for nothing.
func (c channelParams) eachNodeKey(
	g graph.Graph,
	f func(inputs msgpack.EncodedJSON, p types.Param, k channel.Key),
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
			v, set := inputs[p.Name]
			if !set || p.Type.Kind != types.KindChan {
				continue
			}
			// The zero key names no channel.
			if k, ok := graph.ChannelKey(v); ok && k != 0 {
				f(inputs, p, channel.Key(k))
			}
		}
	}
}

// heldChannels names the channels that an Arc holds through one reference: the list
// that field names and, in a graph Arc, the channels that its nodes set on the params
// that can write when writes is true, else on the params that only read. A key that a
// graph Arc can write is never among its reads, so no heal moves it.
type heldChannels struct {
	field  func(*Base) *[]channel.Key
	params func() channelParams
	writes bool
	// source reports whether the reference holds the channels of an Arc with a source
	// of that variant.
	source func(SourceVariant) bool
}

// targets returns the channels that a holds through the reference.
func (h heldChannels) targets(a *Arc) []channel.Key {
	b := a.Base()
	if !h.source(b.Source.Variant) {
		return nil
	}
	list := *h.field(&b)
	src, ok := b.Source.Variant.(GraphSource)
	if !ok {
		return list
	}
	keys := h.params().nodeKeys(list, src.Graph, h.writes)
	if h.writes {
		return keys
	}
	written := set.New(h.params().nodeKeys(nil, src.Graph, true)...)
	return slices.DeleteFunc(keys, written.Contains)
}

// detach removes t from both lists of a and clears each node input that holds it, as a
// key that a graph Arc can write and read is held through one reference alone.
func (h heldChannels) detach(a *Arc, t channel.Key) {
	b := a.Base()
	held := func(k channel.Key) bool { return k == t }
	b.Reads = slices.DeleteFunc(b.Reads, held)
	b.Writes = slices.DeleteFunc(b.Writes, held)
	a.SetBase(b)
	if src, ok := b.Source.Variant.(GraphSource); ok {
		h.params().eachNodeKey(
			src.Graph,
			func(inputs msgpack.EncodedJSON, p types.Param, k channel.Key) {
				if k == t {
					delete(inputs, p.Name)
				}
			},
		)
	}
}

// retarget moves each key that to maps in the list of a and in its node inputs, except
// a key that a graph Arc can write. The list stays sorted.
func (h heldChannels) retarget(
	_ context.Context,
	_ gorp.Tx,
	a *Arc,
	to map[channel.Key]channel.Key,
) error {
	b := a.Base()
	if src, ok := b.Source.Variant.(GraphSource); ok {
		to = maps.Clone(to)
		for _, k := range h.params().nodeKeys(nil, src.Graph, true) {
			delete(to, k)
		}
		h.params().eachNodeKey(
			src.Graph,
			func(inputs msgpack.EncodedJSON, p types.Param, k channel.Key) {
				if t, ok := to[k]; ok {
					inputs[p.Name] = float64(t)
				}
			},
		)
	}
	keys := h.field(&b)
	*keys = gorp.RetargetEach(
		*keys,
		to,
		func(k channel.Key) channel.Key { return k },
		func(k *channel.Key, t channel.Key) { *k = t },
	)
	slices.Sort(*keys)
	a.SetBase(b)
	return nil
}

// newChannelReference returns the reference name from each Arc to the channels that
// held names, with tag. A deleted channel stays in the Arc. When retargets is true, a
// retarget moves each mapped key and never changes the text. Else it cannot retarget.
func newChannelReference(
	name string,
	tag uint8,
	held heldChannels,
	retargets bool,
) gorp.Reference[Key, Arc] {
	cfg := gorp.KeyReferenceConfig[Key, Arc, channel.Key]{
		Name:     name,
		Table:    string(resource.TypeChannel),
		OnDelete: gorp.Weak,
		Kind:     gorp.Use,
		Tag:      tag,
		Targets:  held.targets,
		Detach:   held.detach,
	}
	if retargets {
		cfg.Retarget = held.retarget
	}
	return gorp.NewKeyReference(cfg)
}

// newChannelReferences returns the references from each Arc to the channels it uses:
// reads, the channels it reads; graph_writes, the channels that a graph Arc can write;
// and text_writes, the writes list of a text Arc. Only reads and text_writes can
// retarget, so no heal moves the output of a graph Arc, while the lists of a text Arc
// only cache the channels that its text binds. params returns the channel params of
// the flow functions that a graph node can be.
func newChannelReferences(params func() channelParams) []gorp.Reference[Key, Arc] {
	reads := func(b *Base) *[]channel.Key { return &b.Reads }
	writes := func(b *Base) *[]channel.Key { return &b.Writes }
	anySource := func(SourceVariant) bool { return true }
	graphSource := func(v SourceVariant) bool {
		_, ok := v.(GraphSource)
		return ok
	}
	textSource := func(v SourceVariant) bool {
		_, ok := v.(TextSource)
		return ok
	}
	readTag, writeTag := channel.DirectionRead.Tag(), channel.DirectionWrite.Tag()
	return []gorp.Reference[Key, Arc]{
		newChannelReference(
			"reads",
			readTag,
			heldChannels{field: reads, params: params, source: anySource},
			true,
		),
		newChannelReference(
			"graph_writes",
			writeTag,
			heldChannels{
				field:  writes,
				params: params,
				writes: true,
				source: graphSource,
			},
			false,
		),
		newChannelReference(
			"text_writes",
			writeTag,
			heldChannels{
				field:  writes,
				params: params,
				writes: true,
				source: textSource,
			},
			true,
		),
	}
}

// newDeployedReferences returns the references from each drift record to the channels
// that the program its task last ran reads and writes. A deleted channel stays in the
// record.
func newDeployedReferences() []gorp.Reference[drift.Key, drift.Record] {
	deployed := func(
		name string,
		tag uint8,
		list func(*drift.Record) []channel.Key,
	) gorp.Reference[drift.Key, drift.Record] {
		return gorp.NewKeyReference(
			gorp.KeyReferenceConfig[drift.Key, drift.Record, channel.Key]{
				Name:     name,
				Table:    string(resource.TypeChannel),
				OnDelete: gorp.Weak,
				Kind:     gorp.Use,
				Tag:      tag,
				Targets:  list,
			},
		)
	}
	return []gorp.Reference[drift.Key, drift.Record]{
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
