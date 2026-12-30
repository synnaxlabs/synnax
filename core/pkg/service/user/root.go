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
	"strings"

	"github.com/samber/lo"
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
// and reports whether that write replaced a stored password. An empty creds.Password
// keeps the stored password, and then
// ProvisionRoot returns query.ErrNotFound when no password holds creds.Username. It
// runs in one transaction and returns a validation error when creds.Username is empty,
// or when creds.Password must be written and is not a valid new password.
func ProvisionRoot(
	ctx context.Context,
	users *Service,
	passwords *password.Service,
	creds auth.Credentials,
	rootRole role.Key,
) (User, bool, error) {
	changed, rotated, err := passwordChanged(ctx, users.cfg.DB, passwords, creds)
	if err != nil {
		return User{}, false, err
	}
	var hash password.Hash
	if changed {
		if hash, err = passwords.Hash(creds.Password); err != nil {
			return User{}, false, errors.Wrap(err, "set the password of the root user")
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
	return root, rotated, nil
}

// passwordChanged reports whether creds.Password must be written, and whether that
// write replaces a stored password. An empty password is not changed, and its username
// must hold a password in any letter case.
func passwordChanged(
	ctx context.Context,
	db *gorp.DB,
	passwords *password.Service,
	creds auth.Credentials,
) (changed, rotated bool, err error) {
	v := validate.New()
	v.NotEmptyString("username", creds.Username)
	if err = v.Error(); err != nil {
		return false, false, err
	}
	_, err = passwords.Find(ctx, db, creds.Username)
	exists := err == nil
	if err != nil && !errors.Is(err, query.ErrNotFound) {
		return false, false, err
	}
	if creds.Password == "" {
		if exists {
			return false, false, nil
		}
		return false, false, errors.Wrapf(
			query.ErrNotFound,
			"password of %q",
			creds.Username,
		)
	}
	if !exists {
		return true, false, nil
	}
	if _, err = passwords.Authenticate(ctx, auth.Proof{
		Variant: auth.PasswordProof{Credentials: creds},
	}); err == nil {
		return false, false, nil
	}
	if errors.Is(err, auth.ErrInvalidCredentials) {
		return true, true, nil
	}
	return false, false, err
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

// resolveRoot returns the user whose password holds username in any letter case,
// creating a root user with rootRole when no password holds it.
func (s *Service) resolveRoot(
	ctx context.Context,
	tx gorp.Tx,
	passwords *password.Service,
	roots []User,
	username string,
	rootRole role.Key,
) (User, error) {
	p, err := passwords.Find(ctx, tx, username)
	if errors.Is(err, query.ErrNotFound) {
		created, err := s.NewWriter(tx).create(ctx, User{
			Name:     lo.CoalesceOrEmpty(strings.TrimSpace(username), "Unnamed user"),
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
