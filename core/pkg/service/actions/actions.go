// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package actions provides shared runtime primitives for action-based dispatch on
// stateful services in Synnax. Each such service implements the same shape: a
// discriminated union of actions reduced atomically against a stored entry, then
// attached to the transaction that applied them, so the commit delivers them to the
// change channels. This package hosts the pieces of that shape that are independent of
// the per-service action variant set: the Scoped envelope that a commit delivers, the
// DispatchRequest wire body accepted by the API layer, the State that owns the
// attachment, and the Dispatcher that attaches each batch.
package actions

import (
	"context"
	"sync/atomic"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// CoreOnlyError returns the validation error that rejects a client dispatch of an
// action only the Core emits. what names the action, such as "a log create".
func CoreOnlyError(what string) error {
	return errors.Wrapf(validate.ErrValidation, "only the Core dispatches %s", what)
}

// Scoped wraps an action sequence with the targeted entry key, the dispatch-batch
// identifier supplied by the originating client, and the number of its commit.
// Subscribers compare Seq against the Seq of a retrieve response to skip a batch that
// the response already holds. DispatchKey is carried verbatim so the originating client
// can match the echo against the set of outstanding local replays it registered before
// sending, and skip a redundant reduce when no foreign action interleaved.
type Scoped[K comparable, A any] struct {
	// Key identifies the entry the action sequence targets.
	Key K `json:"key"`
	// DispatchKey is the client-generated batch identifier carried verbatim
	// from the originating dispatch onto every echo.
	DispatchKey string `json:"dispatch_key"`
	// Seq is the gorp.Commit.Seq of the commit that applied the batch. The batches of
	// one commit share it.
	Seq uint64 `json:"seq"`
	// ID is the number that Attach returned for the batch, unique among the batches of
	// its State. It stays in the Core: no client or stored record receives it.
	ID uint64 `json:"-"`
	// Actions is the action sequence applied in order. Subscribers receive the
	// sequence verbatim; reducing it is the consumer's responsibility.
	Actions []A `json:"actions"`
}

// DispatchRequest is the wire-format request body for the per-service dispatch
// endpoint. The API layer decodes it and forwards Key, DispatchKey, and Actions to the
// service-level Writer.Apply. The shape matches Scoped on the fields a client controls:
// the Seq is server-assigned and therefore not part of the request.
type DispatchRequest[K comparable, A any] struct {
	// Key identifies the entry the action sequence targets.
	Key K `json:"key"`
	// DispatchKey is a client-generated batch identifier. It is carried
	// verbatim onto the resulting Scoped envelope so the originator can
	// recognize its own echo.
	DispatchKey string `json:"dispatch_key"`
	// Actions is the action sequence to apply.
	Actions []A `json:"actions"`
}

// DispatchResponse is the wire-format response body for a dispatch endpoint whose
// service adds actions to a dispatch, such as a set of a field that only the Core
// computes.
type DispatchResponse[A any] struct {
	// Actions are the actions the Core added after the dispatched ones.
	Actions []A `json:"actions"`
}

// NoneAdded returns the response to a dispatch to which the Core added no actions. It
// returns a zero response and err when err is not nil.
func NoneAdded[A any](err error) (DispatchResponse[A], error) {
	if err != nil {
		return DispatchResponse[A]{}, err
	}
	return DispatchResponse[A]{Actions: []A{}}, nil
}

// Added returns the response to a dispatch to which the Core added the actions added.
// It returns a zero response and err when err is not nil.
func Added[A any](added []A, err error) (DispatchResponse[A], error) {
	if err != nil {
		return DispatchResponse[A]{}, err
	}
	return DispatchResponse[A]{Actions: added}, nil
}

// State attaches the action batches of one service to the transactions that apply
// them. Construct it once in OpenService and hand Dispatcher() to each Writer.
type State[K comparable, A any] struct {
	db       *gorp.DB
	attached *gorp.Attachment[Scoped[K, A]]
	// dropped holds the keys whose batches a commit leaves out.
	dropped *gorp.Attachment[K]
	// id is the ID of the last batch attached.
	id atomic.Uint64
}

// NewState constructs a State on db.
func NewState[K comparable, A any](db *gorp.DB) *State[K, A] {
	return &State[K, A]{
		db:       db,
		attached: gorp.NewAttachment[Scoped[K, A]](),
		dropped:  gorp.NewAttachment[K](),
	}
}

// Of returns the action batches that the transaction of c attached, in the order that
// it attached them, without the batches on the keys that it dropped. Each batch carries
// the Seq of c. The batches share their actions with the other readers of c, so a
// reader must not modify the actions.
func (s *State[K, A]) Of(c gorp.Commit) []Scoped[K, A] {
	attached := s.attached.Of(c)
	if len(attached) == 0 {
		return nil
	}
	gone := set.New(s.dropped.Of(c)...)
	batches := make([]Scoped[K, A], 0, len(attached))
	for _, b := range attached {
		if !gone.Contains(b.Key) {
			b.Seq = c.Seq
			batches = append(batches, b)
		}
	}
	return batches
}

// OnChange calls handler with each batch that Of returns for each commit of the DB. The
// handler runs on the committing goroutine, as the readers of gorp.DB.Observe do. The
// returned Disconnect removes the handler.
func (s *State[K, A]) OnChange(
	handler func(context.Context, Scoped[K, A]),
) observe.Disconnect {
	return s.db.Observe().OnChange(func(ctx context.Context, c gorp.Commit) {
		for _, batch := range s.Of(c) {
			handler(ctx, batch)
		}
	})
}

// Dispatcher returns a Dispatcher that attaches batches for the State.
func (s *State[K, A]) Dispatcher() Dispatcher[K, A] {
	return Dispatcher[K, A]{state: s}
}

// Dispatcher attaches action batches to transactions. Construct it via
// State.Dispatcher; the zero value is not usable.
type Dispatcher[K comparable, A any] struct {
	state       *State[K, A]
	dispatchKey string
}

// WithDispatchKey returns a copy of the Dispatcher that stamps dispatchKey onto each
// batch it attaches, so the client that sent the write recognizes its own echo.
func (d Dispatcher[K, A]) WithDispatchKey(dispatchKey string) Dispatcher[K, A] {
	d.dispatchKey = dispatchKey
	return d
}

// Attach attaches actions on the entry with key to tx as one batch, after the batches
// attached to tx before, and returns the ID of the batch. The commit of tx delivers
// them. It panics when tx is a DB.
func (d Dispatcher[K, A]) Attach(tx gorp.Tx, key K, actions ...A) uint64 {
	id := d.state.id.Add(1)
	d.state.attached.Add(tx, Scoped[K, A]{
		Key:         key,
		DispatchKey: d.dispatchKey,
		ID:          id,
		Actions:     actions,
	})
	return id
}

// Drop leaves out of the commit of tx each batch on the entries with keys, including
// the batches that tx attaches after the call. Call it when tx deletes the entries, so
// that no reader applies an action to an entry that the commit removes. It panics when
// tx is a DB.
func (d Dispatcher[K, A]) Drop(tx gorp.Tx, keys ...K) {
	d.state.dropped.Add(tx, keys...)
}
