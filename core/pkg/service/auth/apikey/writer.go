// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package apikey

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Writer creates, rotates, and deletes API keys in one transaction. It makes no
// identity check and ends no sessions: the caller authorizes the change and revokes the
// sessions of deleted keys.
type Writer struct {
	svc *Service
	tx  gorp.Tx
}

// Create stores a new API key for subject and returns it with the full key, which is
// the only copy of its secret. A zero expires becomes [telem.TimeStampMax], which
// never expires. It returns a validation error when name is empty, subject is invalid,
// or expires is not in the future.
func (w Writer) Create(
	ctx context.Context,
	subject resource.ID,
	name string,
	expires telem.TimeStamp,
) (APIKey, string, error) {
	if expires == 0 {
		expires = telem.TimeStampMax
	}
	k := APIKey{
		Key:     uuid.New(),
		Subject: subject,
		Name:    name,
		Created: w.svc.now(),
		Expires: expires,
	}
	token, hash, err := auth.NewToken(prefix, k.Key)
	if err != nil {
		return APIKey{}, "", err
	}
	k.Hash = hash
	if err = w.write(ctx, &k); err != nil {
		return APIKey{}, "", err
	}
	return k, token, nil
}

// write stores k. Every write of a key goes through it, so each stored key is valid
// and expires after it was created.
func (w Writer) write(ctx context.Context, k *APIKey) error {
	if err := k.Validate(); err != nil {
		return err
	}
	v := validate.New("api_key")
	v.Ternary("expires", k.Expires <= k.Created, "must be in the future")
	if err := v.Error(); err != nil {
		return err
	}
	return w.svc.table.NewCreate().Entry(k).Exec(ctx, w.tx)
}

// Rotate gives the API key a new secret and expiry, sets Created to now, and returns
// the key with its new token. token must hold the key's current or previous secret, and
// that secret becomes the previous secret. It logs in until the new secret logs in or
// the pending session handles a request, so a caller that loses the new token can
// rotate again. The key keeps its key, subject, and name, so a delete of the key still
// ends it. The key lasts as long as before, at most the maximum lifetime, so a key that
// never expires lasts the maximum lifetime or still never expires. Rotate returns
// [auth.ErrInvalidCredentials] when token does not hold a secret of the key or the key
// has expired.
func (w Writer) Rotate(
	ctx context.Context,
	key Key,
	token string,
) (APIKey, string, error) {
	k, previous, err := w.svc.verify(ctx, w.tx, token)
	if err != nil {
		return APIKey{}, "", err
	}
	if k.Key != key {
		return APIKey{}, "", errors.Wrap(
			auth.ErrInvalidCredentials,
			"the token is not a token of the API key",
		)
	}
	newToken, hash, err := auth.NewToken(prefix, k.Key)
	if err != nil {
		return APIKey{}, "", err
	}
	if !previous {
		k.PreviousHash = k.Hash
	}
	now := w.svc.now()
	k.Expires = w.svc.renewedExpiry(k, now)
	k.Hash, k.Created = hash, now
	if err = w.write(ctx, &k); err != nil {
		return APIKey{}, "", err
	}
	return k, newToken, nil
}

// SetPendingSession keeps the previous secret of the key until session handles a
// request or the current secret logs in. It returns an error wrapping
// query.ErrNotFound when the key does not exist.
func (w Writer) SetPendingSession(
	ctx context.Context,
	key Key,
	session uuid.UUID,
) error {
	var k APIKey
	if err := w.svc.NewRetrieve().
		Where(MatchKeys(key)).
		Entry(&k).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	k.PendingSession = session
	return w.write(ctx, &k)
}

// Delete removes the API keys with the given keys. Unknown keys are ignored.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	return w.svc.table.NewDelete().
		Where(gorp.MatchKeys[Key, APIKey](keys...)).
		Exec(ctx, w.tx)
}
