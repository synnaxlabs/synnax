// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package environment

import (
	"context"
	"slices"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Integration is the name that a rack lists in its integrations when it runs Sift.
const Integration = "sift"

// The status text of an environment with no API key.
const (
	keylessMessage     = "API key not set"
	keylessDescription = "Set an API key on this environment to connect to Sift."
)

// Writer creates, changes, and deletes Sift environments in the transaction given to
// Service.NewWriter.
type Writer struct {
	tx         gorp.Tx
	status     status.Writer
	statuses   *status.Service
	certs      *certificate.Service
	racks      *rack.Service
	table      *gorp.Table[Key, Environment]
	dispatcher actions.Dispatcher[Key, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// Create stores e and writes its pending status, or an error status when e has no API
// key. An environment with a nil key gets a new one. Create returns a validation error
// when an environment is stored under the key of e, when e fails Validate, or when e
// names a rack that does not run Sift, a client certificate with no private key, or a
// file certificate or secret of another rack. After the transaction commits, Create
// broadcasts a create action that carries the stored environment.
func (w Writer) Create(ctx context.Context, e *Environment) error {
	if e.Key == uuid.Nil() {
		e.Key = uuid.New()
	}
	if err := w.prepare(ctx, *e); err != nil {
		return err
	}
	if err := w.checkGroup(ctx, *e); err != nil {
		return err
	}
	if err := w.table.NewCreate().Exclusive().Entry(e).Exec(ctx, w.tx); err != nil {
		return err
	}
	if err := w.setStatus(ctx, *e, false); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, e.Key, NewCreateAction(CreatePayload{Environment: *e}))
	return nil
}

// Apply applies the actions to the environment stored under key and attaches them to
// the transaction of w, so its commit broadcasts them with the dispatch key of w. Each
// action edits only its path, so edits to other paths that committed before it
// survive. A rename or rack move updates the status. Removing the API key sets an error
// status, and setting it again sets a pending one. Apply returns an error wrapping
// query.ErrNotFound when no environment is stored under key, and a validation error
// when an action is a create or fails, or when the result fails the checks of Create.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) error {
	var prev, next Environment
	var left bool
	if err := w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, Environment](key)).
		ChangeErr(func(_ gorp.Context, e Environment) (Environment, error) {
			prev = e
			updated, err := Reduce(e, acts...)
			if err != nil {
				return Environment{}, err
			}
			if group.KeptOnMove(
				e.Rack.ResourceID(),
				updated.Rack.ResourceID(),
				e.Group,
				updated.Group,
			) {
				updated.Group, left = nil, true
			}
			updated.Key = key
			if err = w.prepare(ctx, updated); err != nil {
				return Environment{}, err
			}
			next = updated
			return updated, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	if left {
		w.leaveGroup(key)
	}
	if err := w.checkGroup(ctx, next); err != nil {
		return err
	}
	keyed := (next.APIKey == nil) != (prev.APIKey == nil)
	if keyed || next.Name != prev.Name || next.Rack != prev.Rack {
		if err := w.setStatus(ctx, next, keyed); err != nil {
			return err
		}
	}
	w.dispatcher.Attach(w.tx, key, acts...)
	return nil
}

func (w Writer) prepare(ctx context.Context, e Environment) error {
	if err := e.Validate(); err != nil {
		return err
	}
	if err := w.checkRack(ctx, e); err != nil {
		return err
	}
	return w.checkTLS(ctx, e)
}

// setStatus writes the status of e with the name and rack of e. The status is pending
// when e has none or when reset is true, and an error when e has no API key.
func (w Writer) setStatus(ctx context.Context, e Environment, reset bool) error {
	var st Status
	err := w.statuses.NewRetrieve[StatusDetails]().
		Where(status.MatchOwners[StatusDetails](e.ResourceID())).
		Entry(&st).
		Exec(ctx, w.tx)
	switch {
	case errors.Is(err, query.ErrNotFound):
		st = status.Pending(e.ResourceID(), StatusDetails{Environment: e.Key})
	case err != nil:
		return err
	case reset:
		pending := status.Pending(e.ResourceID(), st.Details)
		st.Time, st.Variant, st.Message, st.Description =
			pending.Time, pending.Variant, pending.Message, pending.Description
	}
	if e.APIKey == nil {
		st.Time = telem.Now()
		st.Variant = status.VariantError
		st.Message = keylessMessage
		st.Description = keylessDescription
		st.Details.Connected = false
	}
	st.Name = e.Name
	st.Details.Rack = e.Rack
	return w.status.Set(ctx, &st)
}

// Delete removes the environments stored under keys with their statuses. Delete is
// idempotent.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	return w.table.NewDelete().
		Where(gorp.MatchKeys[Key, Environment](keys...)).
		Exec(ctx, w.tx)
}

func (w Writer) checkRack(ctx context.Context, e Environment) error {
	var r rack.Rack
	err := w.racks.NewRetrieve().
		Where(rack.MatchKeys(e.Rack)).
		Entry(&r).
		Exec(ctx, w.tx)
	if errors.Is(err, query.ErrNotFound) {
		return errors.Wrapf(
			validate.ErrValidation,
			"rack: rack %d does not exist",
			e.Rack,
		)
	}
	if err != nil {
		return err
	}
	if !slices.Contains(r.Integrations, Integration) {
		return errors.Wrapf(
			validate.ErrValidation,
			"rack: %s does not run the %s integration",
			r.Name,
			Integration,
		)
	}
	return nil
}

func (w Writer) checkTLS(ctx context.Context, e Environment) error {
	t, ok := e.Transport.Variant.(TLSTransport)
	if !ok {
		return nil
	}
	err := tls.Validate(ctx, w.tx, w.certs, t.TLS)
	if errors.Is(err, query.ErrNotFound) {
		return errors.Wrapf(
			validate.ErrValidation,
			"transport.client_certificate: certificate %s does not exist",
			*t.ClientCertificate,
		)
	}
	if errors.Is(err, validate.ErrValidation) {
		return validate.PathedError(err, "transport")
	}
	return err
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

func (w Writer) checkGroup(ctx context.Context, e Environment) error {
	return group.CheckMember(
		ctx,
		w.tx,
		e.Group,
		resource.TypeSiftEnvironment,
		new(e.Rack.ResourceID()),
	)
}
