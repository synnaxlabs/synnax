// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package password

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
)

// Writer sets and changes passwords in one transaction. It makes no identity check: the
// caller authorizes the change.
type Writer struct {
	svc *Service
	tx  gorp.Tx
}

// Set stores h as the password of the subject under username, replacing any password
// it holds. A new or changed username must pass the username rule and differ, in more
// than case, from the username of every other subject. Set returns
// [auth.ErrRepeatedUsername] when another subject holds username, a validation error
// that names the rule username breaks, and the errors of a write of h.
func (w Writer) Set(
	ctx context.Context,
	subject resource.ID,
	username string,
	h Hash,
) error {
	p, err := w.retrieve(ctx, subject)
	found := err == nil
	if !found && !errors.Is(err, query.ErrNotFound) {
		return err
	}
	if !found || username != p.Username {
		if username, err = enforceUsername(username); err != nil {
			return err
		}
		if err = w.assertUsernameFree(ctx, subject, username); err != nil {
			return err
		}
	}
	if !found {
		key := uuid.New()
		return w.svc.table.NewCreate().Entry(&Password{
			Key:      key,
			Subject:  subject,
			Username: username,
			Hash:     w.svc.seal(key, h.value),
			Created:  telem.Now(),
		}).Exec(ctx, w.tx)
	}
	if err := h.check(p); err != nil {
		return err
	}
	return w.svc.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Password](p.Key)).
		Change(func(_ gorp.Context, p *Password) *Password {
			p.Username = username
			p.Hash = w.svc.seal(p.Key, h.value)
			p.Created = auth.NextVersion(p.Created, telem.Now())
			return p
		}).
		Exec(ctx, w.tx)
}

// SetHash stores h as the password of the subject and keeps its username. It returns
// [auth.ErrInvalidCredentials] when h was proven against a password the subject no
// longer holds, and an error wrapping query.ErrNotFound when the subject has no
// password.
func (w Writer) SetHash(ctx context.Context, subject resource.ID, h Hash) error {
	p, err := w.retrieve(ctx, subject)
	if err != nil {
		return err
	}
	if err := h.check(p); err != nil {
		return err
	}
	return w.svc.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Password](p.Key)).
		Change(func(_ gorp.Context, p *Password) *Password {
			p.Hash = w.svc.seal(p.Key, h.value)
			p.Created = auth.NextVersion(p.Created, telem.Now())
			return p
		}).
		Exec(ctx, w.tx)
}

// ClearHashes clears the hash of each password and keeps its record, so no password
// logs in until it is set again. Each password gets a new version, so the sessions
// that it opened end.
func (w Writer) ClearHashes(ctx context.Context) error {
	now := telem.Now()
	return w.svc.table.NewUpdate().
		Change(func(_ gorp.Context, p *Password) *Password {
			p.Hash = nil
			p.Created = auth.NextVersion(p.Created, now)
			return p
		}).
		Exec(ctx, w.tx)
}

// Apply applies the actions in order to the password with the given key. It returns
// [auth.ErrRepeatedUsername] when another subject holds a username that differs from
// the one the actions set only in case, the errors of Reduce, and an error wrapping
// query.ErrNotFound when no password has the key.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) error {
	var p Password
	if err := w.svc.NewRetrieve().
		Where(MatchKeys(key)).
		Entry(&p).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	changed, err := Reduce(p, acts...)
	if err != nil {
		return err
	}
	if changed.Username != p.Username {
		if err := w.assertUsernameFree(ctx, p.Subject, changed.Username); err != nil {
			return err
		}
	}
	return w.svc.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Password](key)).
		Change(func(gorp.Context, *Password) *Password { return &changed }).
		Exec(ctx, w.tx)
}

func (w Writer) retrieve(ctx context.Context, subject resource.ID) (Password, error) {
	var p Password
	err := w.svc.NewRetrieve().
		Where(MatchSubjects(subject)).
		Entry(&p).
		Exec(ctx, w.tx)
	return p, err
}

// assertUsernameFree compares usernames without case.
func (w Writer) assertUsernameFree(
	ctx context.Context,
	subject resource.ID,
	username string,
) error {
	var holders []Password
	if err := w.svc.NewRetrieve().
		Where(w.svc.matchFolded(foldUsername(username))).
		Entries(&holders).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	for _, h := range holders {
		if h.Subject != subject {
			return errors.Wrapf(
				auth.ErrRepeatedUsername,
				"username %s already exists",
				username,
			)
		}
	}
	return nil
}
