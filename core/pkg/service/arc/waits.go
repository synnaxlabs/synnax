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

	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/x/set"
)

// WaitsFor returns the channels that the program of the automation with key reads, and
// whether the program does nothing but set variables until a channel of on has a
// sample. It builds the Arc as snap holds it. It returns no channels and false for a
// module and for an Arc that does not compile, and query.ErrNotFound when snap holds no
// Arc with key.
func (s *Service) WaitsFor(
	ctx context.Context,
	snap gorp.Snapshot,
	key Key,
	on set.Set[channel.Key],
) (reads []channel.Key, waits bool, err error) {
	b, err := s.buildIn(ctx, snap, &resolver.Lookups{}, key)
	if err != nil || b.err != nil {
		return nil, false, err
	}
	if _, ok := b.entry.Variant.(AutomationArc); !ok {
		return nil, false, nil
	}
	// The channels of the nodes count for a graph too.
	reads, _ = channelKeys(programChannels(b.program.IR, false))
	w := waiting{IR: b.program.IR, on: on}
	return reads, slices.ContainsFunc(reads, on.Contains) && !w.acts(), nil
}

// waiting finds what a program does while no channel of on has a sample.
type waiting struct {
	ir.IR
	on set.Set[channel.Key]
	// fired holds the key of each node that fires.
	fired set.Set[string]
}

// acts reports whether a node fires that does more than set variables, such as a
// function that writes a channel.
func (w *waiting) acts() bool {
	w.fired = set.New[string]()
	for before := -1; before != len(w.fired); {
		before = len(w.fired)
		w.fire(&w.Root)
	}
	return slices.ContainsFunc(w.Nodes, func(n ir.Node) bool {
		if !w.fired.Contains(n.Key) || isVariable(n) {
			return false
		}
		if len(n.Channels.Write) > 0 {
			return true
		}
		targets := 0
		for _, e := range w.Edges {
			if e.Source.Node != n.Key {
				continue
			}
			targets++
			to, _ := w.Nodes.Find(e.Target.Node)
			// A constant only gives its value to a node that waits.
			if !isVariable(to) && (n.Type != "constant" || w.fired.Contains(to.Key)) {
				return true
			}
		}
		return targets == 0
	})
}

// fire adds to w.fired each node that fires in s, an active scope, and in the scopes
// that are active with it, as the scheduler activates them. A step is active when it is
// the first one, or when a transition that fires leads to it.
func (w *waiting) fire(s *ir.Scope) {
	for _, m := range slices.Concat(s.Strata...) {
		if m.Scope == nil || m.Scope.Liveness == ir.LivenessAlways ||
			slices.ContainsFunc(m.Scope.Activations, func(a ir.Activation) bool {
				return w.fired.Contains(a.On.Node)
			}) {
			w.fireMember(m)
		}
	}
	for i, m := range s.Steps {
		if i == 0 || slices.ContainsFunc(s.Transitions, func(t ir.Transition) bool {
			to, ok := t.Target.Variant.(ir.StepTarget)
			return ok && to.Key == m.Key() && w.fired.Contains(t.On.Node)
		}) {
			w.fireMember(m)
		}
	}
}

func (w *waiting) fireMember(m ir.Member) {
	if m.Scope != nil {
		w.fire(m.Scope)
	} else if n, ok := w.Nodes.Find(m.Key()); ok && w.fires(n) {
		w.fired.Add(n.Key)
	}
}

// fires reports whether n, a node of an active scope, fires. A variable has a value of
// its own, or takes any that it is fed. Another node needs all that it is fed, and a
// sample of a channel when it reads channels.
func (w *waiting) fires(n ir.Node) bool {
	inputs := w.Edges.GetInputs(n.Key)
	fed := func(e ir.Edge) bool { return w.fired.Contains(e.Source.Node) }
	if isVariable(n) {
		return len(inputs) == 0 || slices.ContainsFunc(inputs, fed) ||
			len(n.Inputs) > 0 && n.Inputs[0].Value != nil
	}
	if slices.ContainsFunc(inputs, func(e ir.Edge) bool { return !fed(e) }) {
		return false
	}
	reads, _ := channelKeys([]types.Channels{n.Channels})
	return len(reads) == 0 || slices.ContainsFunc(reads, func(k channel.Key) bool {
		return !w.on.Contains(k)
	})
}

func isVariable(n ir.Node) bool {
	return n.Type == "variable" || n.Type == "stateful_variable"
}
