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

	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/signal"
)

// SwitchFunc resolves the address of the input value. If ok is false, the value is not
// written to any output stream. If error is non-nil, the switch terminates and returns
// the error as fatal to the context.
type SwitchFunc[V Value] func(context.Context, V) (address.Address, bool, error)

// BatchSwitchFunc resolves the address of the input value. The caller should bind
// output addresses and values to the provided out map. If error is non-nil, the switch
// terminates and returns the error as fatal to the context.
type BatchSwitchFunc[I, O Value] func(context.Context, I, map[address.Address]O) error

// BatchSwitch is a Segment that reads a batch of values from an inlet, resolves the
// addresses of its values into a map, and then sends them to their resolved addresses.
// BatchSwitch should be used in cases where certain parts of a value may need to be
// routed to different locations.
type BatchSwitch[I, O Value] struct {
	AbstractUnarySink[I]
	Switch  BatchSwitchFunc[I, O]
	addrMap map[address.Address]O
	AbstractAddressableSource[O]
}

// Flow implements the Flow interface, reading batches from the Outlet, resolving their
// address, and sending them to the correct Inlet. If an address cannot be found, the
// BatchSwitch will exit with an address.ErrNotFound error.
func (bsw *BatchSwitch[I, O]) Flow(ctx signal.Context, opts ...Option) {
	fo := NewOptions(opts)
	fo.AttachClosables(InletMapToClosables(bsw.Out)...)
	bsw.addrMap = make(map[address.Address]O)
	bsw.GoRange(ctx, bsw._switch, fo.Signal...)
}

// Run routes each batch of its input until the input closes, Switch fails, or ctx ends.
// It closes its outputs on return. An address with no output fails with
// address.ErrNotFound.
func (bsw *BatchSwitch[I, O]) Run(ctx context.Context) error {
	defer bsw.CloseInlets()
	bsw.addrMap = make(map[address.Address]O)
	return rangeOutlet(ctx, bsw.In.Outlet(), bsw._switch)
}

func (bsw *BatchSwitch[I, O]) _switch(ctx context.Context, v I) error {
	if err := bsw.Switch(ctx, v, bsw.addrMap); err != nil {
		return err
	}
	for target, batch := range bsw.addrMap {
		if err := bsw.Send(ctx, target, batch); err != nil {
			return err
		}
		delete(bsw.addrMap, target)
	}
	return nil
}
