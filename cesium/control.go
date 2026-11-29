// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium

import (
	"sync"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/control"
	xcontrol "github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/set"
)

type (
	// ControlState is the state of control over a single channel: the subject holding
	// authority over it, and the level of that authority.
	ControlState = control.State
	// ControlTransfer is a transition of control over a single channel. A nil From is
	// an acquire; a nil To is a release.
	ControlTransfer = control.Transfer
)

type ControlUpdate struct {
	Transfers []ControlTransfer `json:"transfers"`
}

// OnControlUpdate registers handler to receive every control transfer the DB
// arbitrates, in the order the DB applies them. Handlers run inline while the DB holds
// its read lock, so a handler must hand the update off: blocking on it stalls every
// writer, and calling back into the DB deadlocks it, since the second read lock cannot
// be taken while a writer waits. The returned function unregisters the handler.
func (db *DB) OnControlUpdate(handler func(ControlUpdate)) observe.Disconnect {
	return db.controlUpdates.onChange(handler)
}

// controlObserver notifies handlers of control updates. A Disconnect from it blocks
// until every running notify returns.
type controlObserver struct {
	mu       sync.RWMutex
	handlers set.Set[*func(ControlUpdate)]
}

func (o *controlObserver) onChange(handler func(ControlUpdate)) observe.Disconnect {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.handlers == nil {
		o.handlers = set.New[*func(ControlUpdate)]()
	}
	p := &handler
	o.handlers.Add(p)
	return func() {
		o.mu.Lock()
		defer o.mu.Unlock()
		o.handlers.Remove(p)
	}
}

func (o *controlObserver) notify(u ControlUpdate) {
	o.mu.RLock()
	defer o.mu.RUnlock()
	for h := range o.handlers {
		(*h)(u)
	}
}

// authorizeEndDomain returns control.ErrUnauthorized if another writer controls a data
// channel of index outside of own. That channel's domain would outlive the index's.
func (db *DB) authorizeEndDomain(
	index ChannelKey,
	own map[ChannelKey]*unaryWriterState,
) error {
	db.mu.RLock()
	defer db.mu.RUnlock()
	for key, d := range db.mu.dbs.unary {
		if _, ok := own[key]; ok || d.Channel().Index != index {
			continue
		}
		if s := d.LeadingControlState(); s != nil {
			return channel.Wrap(index, errors.Wrap(
				channel.Wrap(key, errors.Wrapf(
					xcontrol.ErrUnauthorized,
					"writer %v holds the channel",
					s.Subject,
				)),
				"cannot end the domain of the index",
			))
		}
	}
	return nil
}

// ControlStates returns the leading control resource in each unary and virtual channel
// in the Cesium database at the snapshot at which ControlStates is called: the
// controlState may change during the call.
func (db *DB) ControlStates() (u ControlUpdate) {
	db.mu.RLock()
	defer db.mu.RUnlock()
	u.Transfers = make(
		[]control.Transfer,
		0,
		len(db.mu.dbs.unary)+len(db.mu.dbs.virtual),
	)
	for _, d := range db.mu.dbs.unary {
		if s := d.LeadingControlState(); s != nil {
			u.Transfers = append(u.Transfers, control.Transfer{To: s})
		}
	}
	for _, d := range db.mu.dbs.virtual {
		if s := d.LeadingControlState(); s != nil {
			u.Transfers = append(u.Transfers, control.Transfer{To: s})
		}
	}
	return u
}
