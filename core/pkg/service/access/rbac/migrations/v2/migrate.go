// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v2 moves each stored built-in role to its fixed key.
package v2

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/builtin"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
)

// MigrationConfig is the configuration for NewMigration.
type MigrationConfig struct {
	// Role holds the stored built-in roles and the ones at their fixed keys.
	Role *role.Service
	// Policy holds the policies of the stored built-in roles.
	Policy *policy.Service
}

// formerNames maps the name of a built-in role to the names that it was stored under
// before a rename.
var formerNames = map[string][]string{"Driver": {"Host"}}

// NewMigration returns the migration that replaces each internal role stored under a
// built-in role's name with the built-in role at its fixed key. Every user, rack, and
// custom policy that held the stored role moves to the fixed one, and the stored role
// and its internal policies are deleted. The built-in roles and policies must exist at
// their fixed keys before it runs.
//
// The fixed records hold the shipped values. A stored built-in held shipped values too,
// because earlier Cores reset them on each start and refused edits to them.
func NewMigration(cfg MigrationConfig) gorp.Migration {
	return migrate.New(
		"v2.builtin_keys",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			for _, b := range builtin.Roles() {
				if err := replace(ctx, tx, cfg, b.Role); err != nil {
					return err
				}
			}
			return nil
		},
	)
}

func replace(
	ctx context.Context,
	tx gorp.Tx,
	cfg MigrationConfig,
	fixed role.Role,
) error {
	var (
		names  = append([]string{fixed.Name}, formerNames[fixed.Name]...)
		stored []role.Role
	)
	if err := cfg.Role.NewRetrieve().
		Where(role.MatchNames(names...)).
		Where(role.MatchInternal(true)).
		Entries(&stored).
		Exec(ctx, tx); err != nil {
		return err
	}
	roles := cfg.Role.NewWriter(tx, true)
	for _, r := range stored {
		if r.Key == fixed.Key {
			continue
		}
		var internal []policy.Policy
		if err := cfg.Policy.NewRetrieve().
			Where(policy.MatchRoles(r.Key)).
			Where(policy.MatchInternal(true)).
			Entries(&internal).
			Exec(ctx, tx); err != nil {
			return err
		}
		if err := cfg.Policy.NewWriter(tx, true).Delete(
			ctx,
			lo.Map(internal, func(p policy.Policy, _ int) policy.Key { return p.Key })...,
		); err != nil {
			return err
		}
		if err := roles.Replace(ctx, r.Key, fixed.Key); err != nil {
			return err
		}
	}
	return nil
}
