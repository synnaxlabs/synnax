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
	"github.com/synnaxlabs/x/validate"
)

// Writer creates, rotates, and deletes API keys in one transaction. It makes no
// identity check and ends no sessions: the caller authorizes the change and revokes the
// sessions of deleted keys.
type Writer struct {
	svc     *Service
	tx      gorp.Tx
	creator *resource.ID
}

// By returns a Writer that records creator, the user or rack that asks for them, on the
// keys it creates. The keys of a Writer with no creator are those of the Core itself.
func (w Writer) By(creator resource.ID) Writer {
	w.creator = &creator
	return w
}

// Create stores a new API key for subject and returns it with the full key, which is
// the only copy of its secret. A lifetime counts from the key's Created time, and an
// expiry with no variant is the longest the service allows. It returns a validation
// error when name is empty or has whitespace at an end, subject is invalid, a lifetime
// is not positive, a time is not in the future, or either is past the maximum lifetime.
func (w Writer) Create(
	ctx context.Context,
	subject resource.ID,
	name string,
	expiry Expiry,
) (APIKey, string, error) {
	created := w.svc.now()
	expires, err := w.svc.expires(created, expiry)
	if err != nil {
		return APIKey{}, "", err
	}
	k := APIKey{
		Key:       uuid.New(),
		Subject:   subject,
		Name:      name,
		Created:   created,
		Rotated:   created,
		Expires:   expires,
		CreatedBy: w.creator,
	}
	token, hash, err := auth.NewToken(prefix, k.Key)
	if err != nil {
		return APIKey{}, "", err
	}
	k.Hash = hash
	if err := w.write(ctx, &k); err != nil {
		return APIKey{}, "", err
	}
	return k, token, nil
}

// write stores k. Every write of a key goes through it, so each stored key is valid
// and expires after its secret was set.
func (w Writer) write(ctx context.Context, k *APIKey) error {
	if err := k.Validate(); err != nil {
		return err
	}
	v := validate.New()
	v.Ternary("expires", k.Expires <= k.Rotated, "must be in the future")
	if err := v.Error(); err != nil {
		return err
	}
	return w.svc.table.NewCreate().Entry(k).Exec(ctx, w.tx)
}

// Rotate gives the API key a new secret and expiry, sets Rotated to now or, when now is
// not after the old Rotated, to one tick after it, and returns the key with its new
// token. token must hold the key's current or previous secret. The secret in token logs
// in until a newer secret logs in, so a caller that loses the new token can rotate
// again with it. The key keeps its key, subject, and name, so a delete of the key still
// ends it. The key lasts as long as before, at most the maximum lifetime, so a key that
// never expires lasts the maximum lifetime or still never expires. Rotate removes the
// token that a keyed create of the key sealed, so a replay of that create cannot return
// it. Rotate returns [auth.ErrInvalidCredentials] when token does not hold a secret of
// the key or the key has expired.
func (w Writer) Rotate(
	ctx context.Context,
	key Key,
	token string,
) (APIKey, string, error) {
	p, err := w.svc.verify(ctx, w.tx, token)
	if err != nil {
		return APIKey{}, "", err
	}
	k := p.APIKey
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
	if !p.previous {
		k.PreviousHash = k.Hash
	}
	rotated := auth.NextVersion(k.Rotated, w.svc.now())
	k.Expires = w.svc.renewedExpiry(k, rotated)
	k.Hash, k.Rotated = hash, rotated
	if err = w.write(ctx, &k); err != nil {
		return APIKey{}, "", err
	}
	if err = w.svc.table.Idempotency().
		ClearData(ctx, w.tx, []Key{k.Key}); err != nil {
		return APIKey{}, "", err
	}
	return k, newToken, nil
}

// dropPrevious clears the previous secret of the key when token holds its current
// secret.
func (w Writer) dropPrevious(ctx context.Context, token string) error {
	p, err := w.svc.verify(ctx, w.tx, token)
	if err != nil || p.previous || len(p.PreviousHash) == 0 {
		return err
	}
	p.PreviousHash = nil
	return w.write(ctx, &p.APIKey)
}

// Delete removes the API keys with the given keys, and the sealed tokens that a keyed
// create of each stored to replay it. Unknown keys are ignored.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	return w.svc.table.NewDelete().
		Where(gorp.MatchKeys[Key, *APIKey](keys...)).
		Exec(ctx, w.tx)
}
