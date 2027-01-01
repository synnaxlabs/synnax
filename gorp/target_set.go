// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package gorp

import (
	"context"

	"github.com/synnaxlabs/x/set"
)

// heldHook is a target hook that waits for the end of HoldTargetHooks.
type heldHook struct {
	// table holds the entry that gets the hook.
	table registeredTable
	// key is the text key of the entry.
	key string
	// target is the table of the entries whose sets cause the hook.
	target string
}

// heldHooks holds each waiting hook once, in the order of its first cause.
type heldHooks struct {
	order []heldHook
	seen  set.Set[heldHook]
}

func (h *heldHooks) add(hook heldHook) {
	if h.seen.Contains(hook) {
		return
	}
	h.seen.Add(hook)
	h.order = append(h.order, hook)
}

// HoldTargetHooks runs f, and after it each TableConfig.OnTargetSet hook that the
// writes of f through tx cause, once for each entry, however many of its targets f
// sets. An entry that f deletes gets no hook, and no hook runs when f fails. A call
// inside f leaves its hooks to the outer call. Call it on the goroutine that writes
// through tx. It panics when tx is a DB.
func HoldTargetHooks(ctx context.Context, tx Tx, f func() error) error {
	state := tx.txIdentity()
	if state == nil {
		panic("[gorp] - HoldTargetHooks needs a transaction, not a DB")
	}
	if state.held != nil {
		return f()
	}
	held := &heldHooks{seen: set.New[heldHook]()}
	state.held = held
	err := f()
	state.held = nil
	if err != nil {
		return err
	}
	for _, h := range held.order {
		if err = h.table.targetSet(ctx, tx, h.key, h.target); err != nil {
			return err
		}
	}
	return nil
}
