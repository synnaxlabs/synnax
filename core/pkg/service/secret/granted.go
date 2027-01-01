// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package secret

import (
	"context"
	"slices"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret/grant"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// Lookup returns the plain text value of the secret with a key.
type Lookup func(Key) ([]byte, error)

// Lookup returns a Lookup that reads any secret in snap, as Reveal does.
func (s *Service) Lookup(ctx context.Context, snap gorp.Snapshot) Lookup {
	return func(key Key) ([]byte, error) {
		values, err := s.Reveal(ctx, snap, key)
		return values[key], err
	}
}

// Granted holds what a command may read: the secrets and the certificates of the grant
// that came with it. The zero value holds none.
type Granted struct {
	grant  grant.Grant
	values map[Key][]byte
}

// Lookup is a Lookup of the secrets that g holds. It returns access.ErrDenied for any
// other secret, and a validation error for a secret that the Core cannot read.
func (g Granted) Lookup(key Key) ([]byte, error) {
	if !g.HoldsSecret(key) {
		return nil, errors.Wrapf(
			access.ErrDenied, "grant does not hold secret %s", key,
		)
	}
	value, ok := g.values[key]
	if !ok {
		return nil, errors.Wrapf(
			validate.ErrValidation, "the Core cannot read secret %s", key,
		)
	}
	return value, nil
}

// HoldsSecret reports whether g holds the secret with key.
func (g Granted) HoldsSecret(key Key) bool {
	return slices.Contains(g.grant.Secrets, key)
}

// HoldsCertificate reports whether g holds the file certificate with key.
func (g Granted) HoldsCertificate(key uuid.UUID) bool {
	return slices.Contains(g.grant.Certificates, key)
}

// UnmarshalArgs decodes the arguments of cmd into args, for reader to run it, and
// returns what cmd may read. A command whose arguments hold only the key of a grant, in
// the field "grant", takes the arguments that the grant stores, and spends the grant.
// It returns a validation error for arguments that do not decode, and the errors of
// Resolve. As with Resolve, the caller must not hold a snapshot or a transaction.
func (s *Service) UnmarshalArgs(
	ctx context.Context,
	reader resource.ID,
	cmd task.Command,
	args any,
) (Granted, error) {
	var (
		carried struct {
			Grant *grant.Key `json:"grant"`
		}
		granted Granted
	)
	if err := cmd.Args.Unmarshal(&carried); err != nil {
		return Granted{}, invalidArgs(err)
	}
	source := cmd.Args
	if carried.Grant != nil {
		var err error
		granted.grant, granted.values, err = s.Resolve(
			ctx, reader, cmd.Task, *carried.Grant,
		)
		if err != nil {
			return Granted{}, err
		}
		source = granted.grant.Command.Args
	}
	if err := source.Unmarshal(args); err != nil {
		return Granted{}, invalidArgs(err)
	}
	return granted, nil
}

func invalidArgs(err error) error {
	return errors.Wrapf(validate.ErrValidation, "invalid arguments: %s", err)
}
