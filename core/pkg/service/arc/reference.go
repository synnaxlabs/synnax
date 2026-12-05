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

// nodeKeys returns list and the channel that each node of g sets on a channel param in
// direction, sorted with no repeats, in one allocation.
func (c channelParams) nodeKeys(
	list []channel.Key,
	g graph.Graph,
	direction types.ChanDirection,
) []channel.Key {
	keys := make([]channel.Key, len(list), len(list)+len(g.Nodes))
	copy(keys, list)
	c.eachNodeKey(g, direction, func(_ msgpack.EncodedJSON, _ string, k channel.Key) {
		keys = append(keys, k)
	})
	slices.Sort(keys)
	return slices.Compact(keys)
}

// eachNodeKey calls f with the inputs, param name, and channel of each channel param in
// direction that a node of g sets. A param with no direction reads. A function of g
// shadows a flow function of the same name, and a value that is no channel key counts
// for nothing.
func (c channelParams) eachNodeKey(
	g graph.Graph,
	direction types.ChanDirection,
	f func(inputs msgpack.EncodedJSON, param string, k channel.Key),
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
			d := p.Type.ChanDirection
			if d == types.ChanDirectionNone {
				d = types.ChanDirectionRead
			}
			if !set || p.Type.Kind != types.KindChan || d&direction == 0 {
				continue
			}
			// The zero key names no channel.
			if k, ok := graph.ChannelKey(v); ok && k != 0 {
				f(inputs, p.Name, channel.Key(k))
			}
		}
	}
}

// newChannelReference returns the reference from each Arc to the channels it uses in
// direction: the keys that read returns from its Base, and the channels that its graph
// nodes set on channel params in direction. A deleted channel stays in the Arc, and a
// detach removes the target from the list that field names and clears each node input
// that holds it. When retargets is true, a retarget moves each mapped key in that list
// and in each node input, and never changes the text. Else it cannot retarget.
func newChannelReference(
	name string,
	direction types.ChanDirection,
	tag uint8,
	read func(Base) []channel.Key,
	field func(*Base) *[]channel.Key,
	params func() channelParams,
	retargets bool,
) *gorp.KeyReference[Key, Arc, channel.Key] {
	held := heldChannels{direction: direction, field: field, params: params}
	cfg := gorp.KeyReferenceConfig[Key, Arc, channel.Key]{
		Name:     name,
		Table:    string(resource.TypeChannel),
		OnDelete: gorp.Weak,
		Kind:     gorp.Use,
		Tag:      tag,
		Targets: func(a *Arc) []channel.Key {
			b := a.Base()
			src, ok := b.Source.Variant.(GraphSource)
			if !ok {
				return read(b)
			}
			return params().nodeKeys(read(b), src.Graph, direction)
		},
		Detach: held.detach,
	}
	if retargets {
		cfg.Retarget = held.retarget
	}
	return gorp.NewKeyReference(cfg)
}

// heldChannels names the channels that an Arc holds in one direction: the list that
// field names, and the channels that its graph nodes set on channel params.
type heldChannels struct {
	direction types.ChanDirection
	field     func(*Base) *[]channel.Key
	params    func() channelParams
}

// detach removes t from the list of a and clears each node input of a that holds it.
func (h heldChannels) detach(a *Arc, t channel.Key) {
	h.edit(
		a,
		func(keys []channel.Key) []channel.Key {
			return slices.DeleteFunc(keys, func(k channel.Key) bool { return k == t })
		},
		func(inputs msgpack.EncodedJSON, param string, k channel.Key) {
			if k == t {
				delete(inputs, param)
			}
		},
	)
}

// retarget moves each key that to maps in the list of a and in its node inputs. The
// list stays sorted.
func (h heldChannels) retarget(
	_ context.Context,
	_ gorp.Tx,
	a *Arc,
	to map[channel.Key]channel.Key,
) error {
	h.edit(
		a,
		func(keys []channel.Key) []channel.Key {
			keys = gorp.RetargetEach(
				keys,
				to,
				func(k channel.Key) channel.Key { return k },
				func(k *channel.Key, t channel.Key) { *k = t },
			)
			slices.Sort(keys)
			return keys
		},
		func(inputs msgpack.EncodedJSON, param string, k channel.Key) {
			if t, ok := to[k]; ok {
				inputs[param] = float64(t)
			}
		},
	)
	return nil
}

// edit replaces the list of a with list of it, then calls node with each graph node
// input of a that holds a channel.
func (h heldChannels) edit(
	a *Arc,
	list func([]channel.Key) []channel.Key,
	node func(inputs msgpack.EncodedJSON, param string, k channel.Key),
) {
	b := a.Base()
	keys := h.field(&b)
	*keys = list(*keys)
	a.SetBase(b)
	if src, ok := b.Source.Variant.(GraphSource); ok {
		h.params().eachNodeKey(src.Graph, h.direction, node)
	}
}

// newChannelReferences returns the references from each Arc to the channels it reads
// and writes. params returns the channel params of the flow functions that a graph node
// can be. Only the reads can retarget, so no heal moves the output of an Arc.
func newChannelReferences(params func() channelParams) []gorp.Reference[Key, Arc] {
	return []gorp.Reference[Key, Arc]{
		newChannelReference(
			"reads",
			types.ChanDirectionRead,
			channel.DirectionRead.Tag(),
			func(b Base) []channel.Key { return b.Reads },
			func(b *Base) *[]channel.Key { return &b.Reads },
			params,
			true,
		),
		newChannelReference(
			"writes",
			types.ChanDirectionWrite,
			channel.DirectionWrite.Tag(),
			func(b Base) []channel.Key { return b.Writes },
			func(b *Base) *[]channel.Key { return &b.Writes },
			params,
			false,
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
