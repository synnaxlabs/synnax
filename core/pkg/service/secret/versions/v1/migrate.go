// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v1 holds the version 1 format of a secret, which is the current format. Its
// migration upgrades version 0 secrets and moves each file secret to a rack.
package v1

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	rack "github.com/synnaxlabs/synnax/pkg/service/rack/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	v0 "github.com/synnaxlabs/synnax/pkg/service/secret/versions/v0"
)

// MigrateBase lifts the base of a v0 secret to v1, which has the same fields.
func MigrateBase(ctx context.Context, old v0.Base) (Base, error) {
	return autoMigrateBase(ctx, old)
}

// NewMigration returns the migration that lifts stored secrets from v0 to v1. Each v0
// file secret moves to rk.
func NewMigration(rk rack.Key) gorp.Migration {
	return migrate.NewEntry(
		"v63_file_rack",
		func(ctx context.Context, old v0.Secret) (Secret, error) {
			s, err := autoMigrateSecret(ctx, old)
			if err != nil {
				return Secret{}, err
			}
			if file, ok := old.Variant.(v0.FileSecret); ok {
				s.Variant = FileSecret{
					Base:     s.Base(),
					Filename: file.FileName,
					Rack:     rk,
				}
			}
			return s, nil
		},
	)
}

// NameMigration corrects the name of each stored secret that breaks the rule of
// resource.Name.
var NameMigration = resource.NewNameMigration[Key](
	"Secret",
	func(s *Secret) string { return s.Base().Name },
	func(s *Secret, name string) {
		base := s.Base()
		base.Name = name
		s.SetBase(base)
	},
)
