// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package remote

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/validate"
)

// Writer creates, changes, and deletes the remote in the transaction given to
// Service.NewWriter.
type Writer struct {
	tx         gorp.Tx
	git        git.Writer
	certs      *certificate.Service
	table      *gorp.Table[Key, *Remote]
	dispatcher actions.Dispatcher[Key, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// Create stores r. A remote with a nil key gets a new one. Create returns a validation
// error when the Core has a remote already, when a field of r cannot work, or when r
// names a secret or a certificate that the Core cannot read. After the transaction
// commits, Create broadcasts a create action that carries the stored remote.
func (w Writer) Create(ctx context.Context, r *Remote) error {
	if r.Key == uuid.Nil() {
		r.Key = uuid.New()
	}
	if err := w.check(ctx, *r); err != nil {
		return err
	}
	exists, err := w.table.NewRetrieve().Exists(ctx, w.tx)
	if err != nil {
		return err
	}
	if exists {
		return validate.Errorf(
			"the Core has a Git remote already. Change that one, or delete it first.",
		)
	}
	if err := w.table.NewCreate().Entry(r).Exec(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, r.Key, NewCreateAction(CreatePayload{Remote: *r}))
	return nil
}

// Apply applies the actions to the remote stored under key and attaches them to the
// transaction of w, so its commit broadcasts them with the dispatch key of w. With
// another URL, the Core forgets the branches of the old repository, except one with a
// commit that is not on that repository. Apply returns an error wrapping
// query.ErrNotFound when no remote is stored under key, and a validation error when an
// action is a create or fails, or when the result fails the checks of Create.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) error {
	var moved bool
	if err := w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Remote](key)).
		ChangeErr(func(_ gorp.Context, r *Remote) (*Remote, error) {
			updated, err := Reduce(*r, acts...)
			if err != nil {
				return nil, err
			}
			updated.Key = key
			if err = w.check(ctx, updated); err != nil {
				return nil, err
			}
			moved = updated.URL != r.URL
			return &updated, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	if moved {
		if err := w.git.Forget(ctx); err != nil {
			return err
		}
	}
	w.dispatcher.Attach(w.tx, key, acts...)
	return nil
}

func (w Writer) check(ctx context.Context, r Remote) error {
	if err := check(r); err != nil {
		return err
	}
	t, ok := transport(r)
	if !ok {
		return nil
	}
	return validate.PathedError(tls.Validate(ctx, w.tx, w.certs, t), "auth")
}

// Delete removes the remotes stored under keys with their statuses. The Core forgets
// their branches, except one with a commit that is not on the remote. Delete is
// idempotent.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	exists, err := w.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Remote](keys...)).
		Exists(ctx, w.tx)
	if err != nil || !exists {
		return err
	}
	if err := w.git.Forget(ctx); err != nil {
		return err
	}
	return w.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Remote](keys...)).
		Exec(ctx, w.tx)
}

// transport returns the TLS settings of r, and false for a remote over SSH.
func transport(r Remote) (tls.TLS, bool) {
	switch auth := r.Auth.Variant.(type) {
	case GithubAppAuth:
		return auth.TLS, true
	case GitlabTokenAuth:
		return auth.TLS, true
	case TokenAuth:
		return auth.TLS, true
	default:
		return tls.TLS{}, false
	}
}
