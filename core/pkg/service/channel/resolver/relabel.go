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

// Relabeled returns r with the units that ch has in place of those that its channel has
// in the store. units are the ones that the program of r names for its channels.
func Relabeled(
	r symbol.Resolver,
	ch channel.Channel,
	units ...channel.UnitUse,
) symbol.Resolver {
	return relabeled{Resolver: r, key: ch.Key(), valueType: valueType(ch, units)}
}

type relabeled struct {
	symbol.Resolver
	key       channel.Key
	valueType types.Type
}

// Resolve implements symbol.Resolver.
func (r relabeled) Resolve(ctx context.Context, name string) (*symbol.Symbol, error) {
	sym, err := r.Resolver.Resolve(ctx, name)
	return r.relabel(sym), err
}

// ResolveKey implements symbol.Resolver.
func (r relabeled) ResolveKey(ctx context.Context, key uint32) (*symbol.Symbol, error) {
	sym, err := r.Resolver.ResolveKey(ctx, key)
	return r.relabel(sym), err
}

func (r relabeled) relabel(sym *symbol.Symbol) *symbol.Symbol {
	if sym == nil || sym.Kind != symbol.KindChannel || channel.Key(sym.ID) != r.key {
		return sym
	}
	c := *sym
	c.Type = types.Chan(r.valueType)
	return &c
}
