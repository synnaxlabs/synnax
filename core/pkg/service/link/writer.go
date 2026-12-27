// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package link

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Writer creates, changes, and deletes links in the transaction given to
// Service.NewWriter.
type Writer struct {
	tx         gorp.Tx
	svc        *Service
	status     status.Writer
	named      group.NamedTable[Key, *Link]
	dispatcher actions.Dispatcher[Key, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// Create stores l and sets its status to not connected. A link with a nil key gets a
// new one. Create returns a validation error when this Core has no name, when a link is
// stored
// under the key or the name of l, when another link has the user of l, or when l fails
// Validate. It also refuses a secret or a certificate that is a file of a rack, a
// client certificate with no private key, and a link over plain TCP that serves the API
// of a Core that uses TLS. After the transaction commits, Create broadcasts a create
// action that carries the stored link.
func (w Writer) Create(ctx context.Context, l *Link) error {
	if l.Key == uuid.Nil() {
		l.Key = uuid.New()
	}
	if err := w.check(ctx, *l); err != nil {
		return err
	}
	if err := w.named.Create(ctx, w.tx, l); err != nil {
		return err
	}
	if err := w.status.Set(ctx, &Status{
		Owner:   new(l.ResourceID()),
		Name:    l.Name,
		Time:    telem.Now(),
		Variant: status.VariantInfo,
		Message: messageDown,
		Details: StatusDetails{Link: l.Key},
	}); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, l.Key, NewCreateAction(CreatePayload{Link: *l}))
	return nil
}

// Apply applies the actions to the link stored under key and attaches them to the
// transaction of w, so its commit broadcasts them with the dispatch key of w. Each
// action edits only its path, so edits to other paths that committed before it survive.
// A rename also renames the status. Apply returns an error wrapping query.ErrNotFound
// when no link is stored under key, and a validation error when an action is a create
// or
// fails, or when the result fails the checks of Create.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) error {
	var prev, next Link
	if err := w.svc.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Link](key)).
		ChangeErr(func(_ gorp.Context, l *Link) (*Link, error) {
			updated, err := Reduce(*l, acts...)
			if err != nil {
				return nil, err
			}
			updated.Key = key
			if err := w.check(ctx, updated); err != nil {
				return nil, err
			}
			prev, next = *l, updated
			return &updated, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return group.SiblingError(err)
	}
	if next.Name != prev.Name {
		if err := w.status.RenameOwned(ctx, next.ResourceID(), next.Name); err != nil {
			return err
		}
	}
	w.dispatcher.Attach(w.tx, key, acts...)
	return nil
}

// Delete removes the links stored under keys with their statuses. Delete is idempotent.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	return w.svc.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Link](keys...)).
		Exec(ctx, w.tx)
}

func (w Writer) check(ctx context.Context, l Link) error {
	if err := l.Validate(); err != nil {
		return err
	}
	_, isNamed, err := w.svc.cfg.Core.Name(ctx, w.tx)
	if err != nil {
		return err
	}
	v := validate.New()
	v.Ternary("core.name", !isNamed, "must be set, because the other Core shows it")
	if err := v.Error(); err != nil {
		return err
	}
	if err := w.checkSecret(ctx, l.Secret); err != nil {
		return err
	}
	d, ok := l.Route.Variant.(DialRoute)
	if !ok {
		return nil
	}
	t, ok := d.Transport.Variant.(tls.TLSTransport)
	if !ok {
		v.Ternary(
			"route.serve",
			d.Serve && !*w.svc.cfg.PlaintextServed,
			"must be false over plain TCP, because this Core serves only TLS",
		)
		return v.Error()
	}
	for _, key := range tls.Certificates(t.TLS) {
		if err := w.checkCertificate(ctx, key); err != nil {
			return err
		}
	}
	return validate.PathedError(
		hardware.CheckClientCertificate(ctx, w.tx, w.svc.cfg.Certificate, t.TLS),
		"route",
	)
}

func (w Writer) checkSecret(ctx context.Context, key secret.Key) error {
	var s secret.Secret
	err := w.svc.cfg.Secret.NewRetrieve().
		Where(secret.MatchKeys(key)).
		Entry(&s).
		Exec(ctx, w.tx)
	v := validate.New()
	_, isFile := s.Variant.(secret.FileSecret)
	v.Ternaryf(
		"secret",
		errors.Is(err, query.ErrNotFound),
		"secret %s does not exist",
		key,
	)
	v.Ternary("secret", isFile, "must be stored in the Core, not in a file of a rack")
	return errors.Combine(v.Error(), errors.Skip(err, query.ErrNotFound))
}

func (w Writer) checkCertificate(ctx context.Context, key certificate.Key) error {
	var c certificate.Certificate
	err := w.svc.cfg.Certificate.NewRetrieve().
		Where(certificate.MatchKeys(key)).
		Entry(&c).
		Exec(ctx, w.tx)
	v := validate.New()
	_, isFile := c.Variant.(certificate.FileCertificate)
	v.Ternaryf(
		"route.transport",
		errors.Is(err, query.ErrNotFound),
		"certificate %s does not exist",
		key,
	)
	v.Ternary(
		"route.transport",
		isFile,
		"must use certificates that the Core stores, not files of a rack",
	)
	return errors.Combine(v.Error(), errors.Skip(err, query.ErrNotFound))
}
