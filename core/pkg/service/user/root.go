// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package user

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// ProvisionRoot makes the user whose password holds creds.Username the only root user,
// promoting or creating it with the role rootRole, and demotes every other root user
// without changing its role. It writes the password only when creds does not verify,
// and reports that write. An empty creds.Password keeps the stored password, and then
// ProvisionRoot returns query.ErrNotFound when no password holds creds.Username. It
// runs in one transaction and returns a validation error when creds.Username is empty.
func ProvisionRoot(
	ctx context.Context,
	users *Service,
	passwords *password.Service,
	creds auth.Credentials,
	rootRole role.Key,
) (User, bool, error) {
	changed, err := passwordChanged(ctx, users.cfg.DB, passwords, creds)
	if err != nil {
		return User{}, false, err
	}
	var hash password.Hash
	if changed {
		if hash, err = passwords.Hash(creds.Password); err != nil {
			return User{}, false, err
		}
	}
	var root User
	if err := users.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		roots, err := users.loadRootUsers(ctx, tx)
		if err != nil {
			return err
		}
		if root, err = users.resolveRoot(
			ctx,
			tx,
			passwords,
			roots,
			creds.Username,
			rootRole,
		); err != nil {
			return err
		}
		for _, r := range roots {
			if r.Key != root.Key {
				if err := users.demote(ctx, tx, r); err != nil {
					return err
				}
			}
		}
		if !changed {
			return nil
		}
		return passwords.NewWriter(tx).
			Set(ctx, root.ResourceID(), creds.Username, hash)
	}); err != nil {
		return User{}, false, err
	}
	return root, changed, nil
}

// passwordChanged counts a missing record as changed. An empty password is not changed,
// and its username must hold a password.
func passwordChanged(
	ctx context.Context,
	db *gorp.DB,
	passwords *password.Service,
	creds auth.Credentials,
) (bool, error) {
	if creds.Password == "" {
		v := validate.New()
		v.NotEmptyString("username", creds.Username)
		if err := v.Error(); err != nil {
			return false, err
		}
		exists, err := passwords.NewRetrieve().
			Where(password.MatchUsernames(creds.Username)).
			Exists(ctx, db)
		if err != nil || exists {
			return false, err
		}
		return false, errors.Wrapf(query.ErrNotFound, "password of %q", creds.Username)
	}
	if err := creds.Validate(); err != nil {
		return false, err
	}
	_, err := passwords.Authenticate(ctx, auth.Proof{
		Variant: auth.PasswordProof{Credentials: creds},
	})
	if err == nil {
		return false, nil
	}
	if errors.Is(err, auth.ErrInvalidCredentials) {
		return true, nil
	}
	return false, err
}

// loadRootUsers returns every user record with RootUser=true.
func (s *Service) loadRootUsers(ctx context.Context, tx gorp.Tx) ([]User, error) {
	var roots []User
	if err := s.NewRetrieve().
		Where(MatchRootUser(true)).
		Entries(&roots).
		Exec(ctx, tx); err != nil {
		return nil, errors.Wrap(err, "load root users")
	}
	return roots, nil
}

// resolveRoot returns the user whose password holds username, creating a root user with
// rootRole when no password holds it.
func (s *Service) resolveRoot(
	ctx context.Context,
	tx gorp.Tx,
	passwords *password.Service,
	roots []User,
	username string,
	rootRole role.Key,
) (User, error) {
	var p password.Password
	err := passwords.NewRetrieve().
		Where(password.MatchUsernames(username)).
		Entry(&p).
		Exec(ctx, tx)
	if errors.Is(err, query.ErrNotFound) {
		created, err := s.NewWriter(tx).create(ctx, User{
			Name:     username,
			RootUser: true,
			Role:     rootRole,
		})
		if err != nil {
			return User{}, errors.Wrap(err, "create root user record")
		}
		s.cfg.L.Info("created root user record", zap.String("username", username))
		return created, nil
	}
	if err != nil {
		return User{}, errors.Wrap(err, "look up configured root username")
	}
	for _, r := range roots {
		if r.ResourceID() == p.Subject {
			return r, nil
		}
	}
	key, err := KeyFromResourceID(p.Subject)
	if err != nil {
		return User{}, err
	}
	var existing User
	if err = s.NewRetrieve().
		Where(MatchKeys(key)).
		Entry(&existing).
		Exec(ctx, tx); err != nil {
		return User{}, errors.Wrapf(err, "look up user holding %q", username)
	}
	if err := s.NewWriter(tx).promoteRoot(ctx, existing.Key, rootRole); err != nil {
		return User{}, errors.Wrapf(err, "promote existing user %q to root", username)
	}
	existing.RootUser = true
	existing.Role = rootRole
	s.cfg.L.Info("promoted existing user to root", zap.String("username", username))
	return existing, nil
}

func (s *Service) demote(ctx context.Context, tx gorp.Tx, u User) error {
	if err := s.NewWriter(tx).demoteRoot(ctx, u.Key); err != nil {
		return errors.Wrapf(err, "demote root user %q", u.Name)
	}
	s.cfg.L.Warn("demoted root user", zap.String("name", u.Name))
	return nil
}
