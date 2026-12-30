// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v0 holds the version 0 format of a stored password, which is the current
// format. Its migration moves each legacy credential to the user with its username.
package v0

import (
	"context"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	authv1 "github.com/synnaxlabs/synnax/pkg/service/auth/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	userv0 "github.com/synnaxlabs/synnax/pkg/service/user/versions/v0"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	xuuid "github.com/synnaxlabs/x/uuid"
	"go.uber.org/zap"
)

var keyNamespace = uuid.MustParse("3f3a1b0e-7c2e-4a8f-9d6b-2a1c5e8f0b41")

// migratedKey is a name-based UUID of the subject, so a migration that runs twice
// writes one record.
func migratedKey(subject resource.ID) Key {
	return xuuid.NewV5(keyNamespace, subject.String())
}

// NewMove returns the migration that moves each stored credential to the user with its
// username, keeping the bcrypt hash. A credential no user holds is dropped with a
// warning. It reads users in their v0 shape, so it runs after the user v0 migrations.
func NewMove() gorp.Migration {
	return migrate.New("v0.move_credentials_to_passwords", move)
}

func subjectsByUsername(tx gorp.Tx) (_ map[string]resource.ID, err error) {
	iter, err := gorp.WrapReader[userv0.Key, *userv0.User](tx).
		OpenIterator(gorp.IterOptions{})
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Combine(err, iter.Close()) }()
	subjects := make(map[string]resource.ID)
	for iter.First(); iter.Valid(); iter.Next() {
		u := iter.Value()
		if err := iter.Error(); err != nil {
			return nil, err
		}
		subjects[u.Username] = u.ResourceID()
	}
	return subjects, nil
}

func move(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) (err error) {
	subjects, err := subjectsByUsername(tx)
	if err != nil {
		return err
	}
	reader := gorp.WrapReader[string, *authv1.SecureCredentials](tx)
	iter, err := reader.OpenIterator(gorp.IterOptions{})
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, iter.Close()) }()
	var (
		passwords []Password
		usernames []string
	)
	for iter.First(); iter.Valid(); iter.Next() {
		old := iter.Value()
		if err := iter.Error(); err != nil {
			return err
		}
		usernames = append(usernames, old.Username)
		subject, ok := subjects[old.Username]
		if !ok {
			ins.L.Warn(
				"dropping stored credential with no user",
				zap.String("username", old.Username),
			)
			continue
		}
		passwords = append(passwords, Password{
			Key:      migratedKey(subject),
			Subject:  subject,
			Username: old.Username,
			Hash:     old.Password,
			Created:  telem.Now(),
		})
	}
	if len(usernames) == 0 {
		return nil
	}
	if err := gorp.WrapWriter[Key, *Password](
		tx,
	).Set(ctx, lo.ToSlicePtr(passwords)...); err != nil {
		return err
	}
	return gorp.WrapWriter[string, *authv1.SecureCredentials](tx).
		Delete(ctx, usernames...)
}
