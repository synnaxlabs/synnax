// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package resolver

import (
	"context"

	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
)

// WithChanges returns r with the units and the data types that the channels of changes
// have after them. units are the ones that the program of r then names for its
// channels.
func WithChanges(
	r symbol.Resolver,
	changes channel.Changes,
	units ...channel.UnitUse,
) symbol.Resolver {
	if len(changes) == 0 {
		return r
	}
	return changed{Resolver: r, changes: changes, units: units}
}

type changed struct {
	symbol.Resolver
	changes channel.Changes
	units   []channel.UnitUse
}

// Resolve implements symbol.Resolver.
func (r changed) Resolve(ctx context.Context, name string) (*symbol.Symbol, error) {
	sym, err := r.Resolver.Resolve(ctx, name)
	return r.change(sym), err
}

// ResolveKey implements symbol.Resolver.
func (r changed) ResolveKey(ctx context.Context, key uint32) (*symbol.Symbol, error) {
	sym, err := r.Resolver.ResolveKey(ctx, key)
	return r.change(sym), err
}

func (r changed) change(sym *symbol.Symbol) *symbol.Symbol {
	if sym == nil || sym.Kind != symbol.KindChannel {
		return sym
	}
	change, ok := r.changes.Of(channel.Key(sym.ID))
	if !ok {
		return sym
	}
	c := *sym
	c.Type = types.Chan(valueType(change.Next, r.units))
	return &c
}
