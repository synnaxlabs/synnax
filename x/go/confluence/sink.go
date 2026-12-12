// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package confluence

import (
	"context"

	"github.com/synnaxlabs/x/signal"
)

// UnarySink is a basic implementation of Sink that can receive values from a single
// Inlet.
type UnarySink[V Value] struct {
	// Sink is called whenever a value is received from the Outlet.
	Sink func(context.Context, V) error
	AbstractUnarySink[V]
}

// Flow implements the Flow interface.
func (us *UnarySink[V]) Flow(ctx signal.Context, opts ...Option) {
	us.GoRange(ctx, us.Sink, NewOptions(opts).Signal...)
}

// Run calls Sink for each value of its input until the input closes or ctx ends.
func (us *UnarySink[V]) Run(ctx context.Context) error {
	return rangeOutlet(ctx, us.In.Outlet(), us.Sink)
}

type AbstractUnarySink[V Value] struct{ In Outlet[V] }

// GoRange calls f for each value of the input in a routine of ctx.
func (as *AbstractUnarySink[V]) GoRange(
	ctx signal.Context,
	f func(context.Context, V) error,
	opts ...signal.RoutineOption,
) {
	signal.GoRange(ctx, as.In.Outlet(), f, opts...)
}

// InFrom implements the Sink interface.
func (as *AbstractUnarySink[V]) InFrom(outlets ...Outlet[V]) {
	if len(outlets) != 1 {
		panic("[confluence.UnarySink] - must have exactly one outlet")
	}
	as.In = outlets[0]
}
