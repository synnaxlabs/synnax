// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package broker

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/query"
)

// Integration is the name that a rack lists in its integrations when it runs MQTT.
const Integration = "mqtt"

// Writer creates, updates, and deletes MQTT brokers in the transaction given to
// Service.NewWriter.
type Writer struct {
	tx         gorp.Tx
	status     status.Writer
	statuses   *status.Service
	certs      *certificate.Service
	racks      *rack.Service
	table      *gorp.Table[Key, *Broker]
	named      group.NamedTable[Key, *Broker]
	handled    group.HandledTable[Key, *Broker]
	dispatcher actions.Dispatcher[Key, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// WithRenameIfTaken returns a copy of the writer. When rename is true, its creates give
// a free name, such as "PLC (1)", to a broker whose name is taken.
func (w Writer) WithRenameIfTaken(rename bool) Writer {
	w.named.RenameIfTaken = rename
	return w
}

// WithHandlesLater returns a copy of the writer whose creates leave an empty handle
// empty. An upgrade uses it, and then calls Service.FillHandles, which orders the
// records before they choose.
func (w Writer) WithHandlesLater() Writer {
	w.handled.FillLater = true
	return w
}

// prepare validates b and refuses a rack that does not run MQTT and a client
// certificate with no private key.
func (w Writer) prepare(ctx context.Context, b Broker) error {
	if err := b.ValidateWrite(); err != nil {
		return err
	}
	if err := hardware.CheckRack(
		ctx,
		w.tx,
		w.racks,
		b.Rack,
		Integration,
	); err != nil {
		return err
	}
	t, ok := b.Transport.Variant.(tls.TLSTransport)
	if !ok {
		return nil
	}
	return hardware.CheckClientCertificate(ctx, w.tx, w.certs, t.TLS)
}

func (w Writer) setStatus(ctx context.Context, b Broker) error {
	var st Status
	err := w.statuses.NewRetrieve[StatusDetails]().
		Where(status.MatchOwners[StatusDetails](b.ResourceID())).
		Entry(&st).
		Exec(ctx, w.tx)
	if errors.Is(err, query.ErrNotFound) {
		st = status.Pending(b.ResourceID(), StatusDetails{Broker: b.Key})
	} else if err != nil {
		return err
	}
	st.Name = b.Name
	st.Details.Rack = b.Rack
	return w.status.Set(ctx, &st)
}

// Create stores b and writes its pending status. A broker with a nil key gets a new
// one. It returns a validation error when a broker is stored under the key of b, when
// its name is taken, when b fails ValidateWrite, or when b names a rack that does not
// run MQTT, a missing client certificate or one with no private key, or a file
// certificate or secret of another rack. After the transaction commits, Create
// broadcasts a create action that carries the stored broker.
func (w Writer) Create(ctx context.Context, b *Broker) error {
	if b.Key == uuid.Nil() {
		b.Key = uuid.New()
	}
	if err := w.prepare(ctx, *b); err != nil {
		return err
	}
	if err := w.checkGroup(ctx, *b); err != nil {
		return err
	}
	if err := w.handled.Take(ctx, w.tx, b, w.named.RenameIfTaken); err != nil {
		return err
	}
	if err := w.named.Create(ctx, w.tx, b); err != nil {
		return err
	}
	if err := w.setStatus(ctx, *b); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, b.Key, NewCreateAction(CreatePayload{Broker: *b}))
	return nil
}

// Apply applies the actions to the broker stored under key and attaches them to the
// transaction of w, so its commit broadcasts them with the dispatch key of w. Each
// action edits only its path of the broker that the transaction reads, so edits to
// other paths that committed before it survive. An empty action list does nothing.
// Apply returns an error wrapping validate.ErrValidation when an action is a create or
// the result is invalid or has a taken name, and an error wrapping query.ErrNotFound
// when no broker is stored under key.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) error {
	if len(acts) == 0 {
		return nil
	}
	return w.update(ctx, key, func(b Broker) (Broker, error) {
		return Reduce(b, acts...)
	}, acts...)
}

// update applies change to the broker stored under key and broadcasts acts, the actions
// that change applies. A rename or rack move updates the status, or writes a pending
// one when it is missing. With no acts, a new name keeps the handle.
func (w Writer) update(
	ctx context.Context,
	key Key,
	change func(Broker) (Broker, error),
	acts ...Action,
) error {
	var prev, next Broker
	var left bool
	var followed handle.Handle
	if err := w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Broker](key)).
		ChangeErr(func(_ gorp.Context, b *Broker) (*Broker, error) {
			prev = *b
			updated, err := change(*b)
			if err == nil && len(acts) > 0 {
				followed, err = w.handled.Follow(ctx, w.tx, b, &updated)
			}
			if err != nil {
				return nil, err
			}
			if group.KeptOnMove(
				b.Rack.ResourceID(),
				updated.Rack.ResourceID(),
				b.Group,
				updated.Group,
			) {
				updated.Group, left = nil, true
			}
			updated.Key = key
			if err := w.prepare(ctx, updated); err != nil {
				return nil, err
			}
			next = updated
			return &updated, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return group.SiblingError(err)
	}
	if len(acts) > 0 {
		w.dispatcher.Attach(w.tx, key, acts...)
	}
	group.AttachFollowed(w.dispatcher, w.tx, key, followed, NewSetAction)
	if left {
		w.leaveGroup(key)
	}
	if err := w.checkGroup(ctx, next); err != nil {
		return err
	}
	if next.Name != prev.Name || next.Rack != prev.Rack {
		return w.setStatus(ctx, next)
	}
	return nil
}

// replace stores b, read from a file, over the broker that id names, and fills b with
// the stored broker. After the transaction commits, replace broadcasts a create action
// that carries it.
func (w Writer) replace(ctx context.Context, id resource.ID, b *Broker) error {
	key, err := resource.ParseUUIDKey(id)
	if err != nil {
		return err
	}
	if err = w.update(ctx, key, func(stored Broker) (Broker, error) {
		b.Handle = stored.Handle
		return *b, nil
	}); err != nil {
		return err
	}
	if err = gorp.BindValue(w.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Broker](key)), b).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, key, NewCreateAction(CreatePayload{Broker: *b}))
	return nil
}

// Delete removes the brokers stored under keys with their statuses. Delete is
// idempotent.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	return w.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Broker](keys...)).
		Exec(ctx, w.tx)
}

// leaveGroup broadcasts that the record with key left its group. It carries no
// dispatch key, so the client that moved the record applies it too.
func (w Writer) leaveGroup(key Key) {
	w.dispatcher.WithDispatchKey("").Attach(
		w.tx,
		key,
		NewSetAction(SetPayload{Path: []string{"group"}}),
	)
}

func (w Writer) checkGroup(ctx context.Context, b Broker) error {
	return group.CheckMember(
		ctx,
		w.tx,
		b.Group,
		resource.TypeMqttBroker,
		new(b.Rack.ResourceID()),
	)
}
