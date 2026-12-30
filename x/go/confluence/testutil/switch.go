// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"context"

	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/signal"
)

// Switch is a Segment that reads a value from Inlet(sink), resolves its address, and
// writes the value to the matching Outlet.
type Switch[V confluence.Value] struct {
	Switch confluence.SwitchFunc[V]
	confluence.AbstractUnarySink[V]
	confluence.AbstractAddressableSource[V]
}

// Flow implements the Flow interface, reading values from the Outlet, resolving their
// address, and sending them to the correct Inlet. If an address cannot be found, the
// switch will exit with an address.ErrNotFound error.
func (sw *Switch[V]) Flow(ctx signal.Context, opts ...confluence.Option) {
	fo := confluence.NewOptions(opts)
	fo.AttachClosables(confluence.InletMapToClosables(sw.Out)...)
	sw.GoRange(ctx, sw._switch, fo.Signal...)
}

func (sw *Switch[V]) _switch(ctx context.Context, v V) error {
	target, ok, err := sw.Switch(ctx, v)
	if !ok || err != nil {
		return err
	}
	return sw.Send(ctx, target, v)
}
