// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cluster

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
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/query"
)

// Writer creates, updates, and deletes Kafka clusters in the transaction given to
// Service.NewWriter.
type Writer struct {
	tx         gorp.Tx
	status     status.Writer
	statuses   *status.Service
	certs      *certificate.Service
	racks      *rack.Service
	table      *gorp.Table[Key, *Cluster]
	named      group.NamedTable[Key, *Cluster]
	handled    group.HandledTable[Key, *Cluster]
	dispatcher actions.Dispatcher[Key, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// WithRenameIfTaken returns a copy of the writer. When rename is true, its creates give
// a free name, such as "PLC (1)", to a cluster whose name is taken.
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

// prepare validates c and refuses a rack that does not run Kafka and a client
// certificate with no private key.
func (w Writer) prepare(ctx context.Context, c Cluster) error {
	if err := validateFields(&c); err != nil {
		return err
	}
	if err := hardware.CheckRack(
		ctx,
		w.tx,
		w.racks,
		c.Rack,
		Integration,
	); err != nil {
		return err
	}
	t, ok := c.Transport.Variant.(TLSTransport)
	if !ok {
		return nil
	}
	return hardware.CheckClientCertificate(ctx, w.tx, w.certs, t.TLS)
}

func (w Writer) setStatus(ctx context.Context, c Cluster) error {
	var st Status
	err := w.statuses.NewRetrieve[StatusDetails]().
		Where(status.MatchOwners[StatusDetails](c.ResourceID())).
		Entry(&st).
		Exec(ctx, w.tx)
	if errors.Is(err, query.ErrNotFound) {
		st = status.Pending(c.ResourceID(), StatusDetails{Cluster: c.Key})
	} else if err != nil {
		return err
	}
	st.Name = c.Name
	st.Details.Rack = c.Rack
	return w.status.Set(ctx, &st)
}

// Create stores c and writes a pending status when it has none. An existing status
// takes the name and rack of c. A cluster with a nil key gets a new one. It returns a
// validation error when a cluster is stored under the key of c, when its name is taken,
// when c is invalid, has no brokers, holds a duplicate broker, or names a rack that
// does not run Kafka, a client certificate with no private key, or a file certificate
// or secret of another rack. After the transaction commits, Create broadcasts a create
// action that carries the stored cluster.
func (w Writer) Create(ctx context.Context, c *Cluster) error {
	if c.Key == uuid.Nil() {
		c.Key = uuid.New()
	}
	if err := w.prepare(ctx, *c); err != nil {
		return err
	}
	if err := w.checkGroup(ctx, *c); err != nil {
		return err
	}
	if err := w.handled.Take(ctx, w.tx, c, w.named.RenameIfTaken); err != nil {
		return err
	}
	if err := w.named.Create(ctx, w.tx, c); err != nil {
		return err
	}
	if err := w.setStatus(ctx, *c); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, c.Key, NewCreateAction(CreatePayload{Cluster: *c}))
	return nil
}

// Apply applies the actions to the cluster stored under key and attaches them to the
// transaction of w, so its commit broadcasts them with the dispatch key of w. Each
// action edits only its path of the cluster that the transaction reads, so edits to
// other paths that committed before it survive. An empty action list does nothing.
// Apply returns an error wrapping validate.ErrValidation when an action is a create or
// the result is invalid or has a taken name, and an error wrapping query.ErrNotFound
// when no cluster is stored under key.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) error {
	if len(acts) == 0 {
		return nil
	}
	return w.update(ctx, key, func(c Cluster) (Cluster, error) {
		return Reduce(c, acts...)
	}, acts...)
}

// update applies change to the cluster stored under key and broadcasts acts, the
// actions that change applies. A rename or rack move updates the status, or writes a
// pending one when it is missing. With no acts, a new name keeps the handle.
func (w Writer) update(
	ctx context.Context,
	key Key,
	change func(Cluster) (Cluster, error),
	acts ...Action,
) error {
	var prev, next Cluster
	var left bool
	var followed handle.Handle
	if err := w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Cluster](key)).
		ChangeErr(func(_ gorp.Context, c *Cluster) (*Cluster, error) {
			prev = *c
			updated, err := change(*c)
			if err == nil && len(acts) > 0 {
				followed, err = w.handled.Follow(ctx, w.tx, c, &updated)
			}
			if err != nil {
				return nil, err
			}
			if group.KeptOnMove(
				c.Rack.ResourceID(),
				updated.Rack.ResourceID(),
				c.Group,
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

// replace stores c, read from a file, over the cluster that id names, and fills c with
// the stored cluster. After the transaction commits, replace broadcasts a create action
// that carries it.
func (w Writer) replace(ctx context.Context, id resource.ID, c *Cluster) error {
	key, err := resource.ParseUUIDKey(id)
	if err != nil {
		return err
	}
	if err = w.update(ctx, key, func(stored Cluster) (Cluster, error) {
		c.Handle = stored.Handle
		return *c, nil
	}); err != nil {
		return err
	}
	if err = gorp.BindValue(w.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Cluster](key)), c).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, key, NewCreateAction(CreatePayload{Cluster: *c}))
	return nil
}

// Delete removes the clusters stored under keys with their statuses. Delete is
// idempotent.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	return w.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Cluster](keys...)).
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

func (w Writer) checkGroup(ctx context.Context, c Cluster) error {
	return group.CheckMember(
		ctx,
		w.tx,
		c.Group,
		resource.TypeKafkaCluster,
		new(c.Rack.ResourceID()),
	)
}
