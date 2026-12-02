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
	"crypto/subtle"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Writer creates and deletes API keys in one transaction. It makes no identity check
// and ends no sessions: the caller authorizes the change and revokes the sessions of
// deleted keys.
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
	k := APIKey{Key: uuid.New(), Subject: subject}
	token, hash, err := auth.NewToken(prefix, k.Key)
	if err != nil {
		return APIKey{}, "", err
	}
	k.Hash = hash
	return w.store(ctx, k, token, name, expires)
}

// CreateWithSecret is Create with a secret the caller chose, which must be
// [auth.SecretLen] bytes. When a key of subject already holds the secret, it creates
// nothing and returns that key with the same token, so a retry after a lost response
// leaves one key. It returns a validation error when that key expired.
func (w Writer) CreateWithSecret(
	ctx context.Context,
	subject resource.ID,
	name string,
	expires telem.TimeStamp,
	secret []byte,
) (APIKey, string, error) {
	if len(secret) != auth.SecretLen {
		return APIKey{}, "", errors.Wrapf(
			validate.ErrValidation,
			"secret must be %d bytes",
			auth.SecretLen,
		)
	}
	var held []APIKey
	if err := w.svc.NewRetrieve().
		Where(MatchSubjects(subject)).
		Entries(&held).
		Exec(ctx, w.tx); err != nil && !errors.Is(err, query.ErrNotFound) {
		return APIKey{}, "", err
	}
	for _, k := range held {
		token, hash := auth.SecretToken(prefix, k.Key, secret)
		if subtle.ConstantTimeCompare(k.Hash, hash) != 1 {
			continue
		}
		if w.svc.expired(k) {
			return APIKey{}, "", errors.Wrapf(
				validate.ErrValidation,
				"API key %s with this secret expired",
				k.Key,
			)
		}
		return k, token, nil
	}
	k := APIKey{Key: uuid.New(), Subject: subject}
	token, hash := auth.SecretToken(prefix, k.Key, secret)
	k.Hash = hash
	return w.store(ctx, k, token, name, expires)
}

// store sets the name, creation time, and expiry of k, stores it, and returns it with
// token. A zero expires becomes [telem.TimeStampMax].
func (w Writer) store(
	ctx context.Context,
	k APIKey,
	token string,
	name string,
	expires telem.TimeStamp,
) (APIKey, string, error) {
	if expires == 0 {
		expires = telem.TimeStampMax
	}
	k.Name, k.Created, k.Expires = name, w.svc.now(), expires
	if err := w.write(ctx, &k); err != nil {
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

// Delete removes the API keys with the given keys. Unknown keys are ignored.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	return w.svc.table.NewDelete().
		Where(gorp.MatchKeys[Key, APIKey](keys...)).
		Exec(ctx, w.tx)
}
