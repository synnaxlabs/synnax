// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package read

import (
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/store"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// End returns the time after the newest visible sample of key, as DB.End does.
func End(e *store.Engine, key channel.Key) telem.TimeStamp {
	// The registered count keeps each part that the read of parts uses.
	count := e.Register()
	defer e.Unregister(count)
	ch := e.LoadChannel(key)
	if ch == nil {
		return 0
	}
	r, ok, err := newest(e, ch)
	if err != nil {
		e.ErrorHandler(err)
		return ch.Last() + 1
	}
	if !ok {
		return 0
	}
	return r.Pointer.Last + 1
}

// newest returns the pointer of the newest visible sample of ch, in memory or in parts,
// and false when ch has none. The caller holds a registered count.
func newest(e *store.Engine, ch *state.Channel) (state.Ref, bool, error) {
	var last state.Ref
	held, ok := ch.At(ch.After(telem.TimeStampMax) - 1)
	if ok {
		last = state.Ref{Segment: *held.Segment, Pointer: held.Pointer}
	}
	if ch.Oldest == 0 || (ok && last.Pointer.Last >= ch.PartedLast) {
		return last, ok, nil
	}
	// PartedLast can be past each sample, so the newest one can still be in memory.
	parted, found, err := e.Ckpt.Cache().Newest(ch)
	if err != nil {
		return state.Ref{}, false, errors.Wrapf(
			err, "failed to read the newest sample of channel %d in parts", ch.Key,
		)
	}
	if found && (!ok || last.Pointer.Last < parted.Pointer.Last) {
		return parted, true, nil
	}
	return last, ok, nil
}
