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
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

// MigrationConfig is the configuration for NewMigration.
type MigrationConfig struct {
	// Role holds the stored built-in roles and the ones at their fixed keys.
	Role *role.Service
	// Policy holds the policies of the stored built-in roles.
	Policy *policy.Service
}

// formerNames maps the name of a built-in role or policy to the names that it was
// stored under before a rename.
var formerNames = map[string][]string{
	"Driver":                     {"Host"},
	"Driver Edit Access":         {"Host Edit Access"},
	"Driver Channel View Access": {"Host Channel View Access"},
	"Driver Framer Access":       {"Host Framer Access"},
}

// NewMigration returns the migration that replaces each internal role stored under a
// built-in role's name with the built-in role at its fixed key. Every user, rack, and
// custom policy that held the stored role moves to the fixed one, and the stored role
// and its internal policies are deleted. Each policy object that names the stored role,
// or one of its internal policies, names the fixed record with the same name. The
// built-in roles and policies must exist at their fixed keys before it runs.
//
// The fixed records hold the shipped values. A stored built-in held shipped values too,
// because earlier Cores reset them on each start and refused edits to them.
func NewMigration(cfg MigrationConfig) gorp.Migration {
	return migrate.New(
		"v2.builtin_keys",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			moves := make(map[resource.ID]resource.ID)
			for _, b := range builtin.Roles() {
				if err := replace(ctx, tx, cfg, b, moves); err != nil {
					return err
				}
			}
			return renameObjects(ctx, tx, cfg.Policy, moves)
		},
	)
}

func replace(
	ctx context.Context,
	tx gorp.Tx,
	cfg MigrationConfig,
	fixed builtin.Role,
	moves map[resource.ID]resource.ID,
) error {
	var stored []role.Role
	if err := cfg.Role.NewRetrieve().
		Where(role.MatchNames(names(fixed.Role.Name)...)).
		Where(role.MatchInternal(true)).
		Entries(&stored).
		Exec(ctx, tx); err != nil {
		return err
	}
	roles := cfg.Role.NewWriter(tx, true)
	policies := cfg.Policy.NewWriter(tx, true)
	for _, r := range stored {
		if r.Key == fixed.Role.Key {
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
		if err := policies.Delete(
			ctx,
			lo.Map(
				internal,
				func(p policy.Policy, _ int) policy.Key { return p.Key },
			)...,
		); err != nil {
			return err
		}
		if err := roles.Replace(ctx, r.Key, fixed.Role.Key); err != nil {
			return err
		}
		moves[role.ResourceID(r.Key)] = role.ResourceID(fixed.Role.Key)
		for _, old := range internal {
			if p, ok := lo.Find(fixed.Policies, func(p policy.Policy) bool {
				return lo.Contains(names(p.Name), old.Name)
			}); ok {
				moves[policy.ResourceID(old.Key)] = policy.ResourceID(p.Key)
			}
		}
	}
	return nil
}

func names(name string) []string {
	return append([]string{name}, formerNames[name]...)
}

// renameObjects points each policy object that names a moved role or policy at the
// record that it moved to.
func renameObjects(
	ctx context.Context,
	tx gorp.Tx,
	policies *policy.Service,
	moves map[resource.ID]resource.ID,
) error {
	if len(moves) == 0 {
		return nil
	}
	var all []policy.Policy
	if err := policies.NewRetrieve().Entries(&all).Exec(ctx, tx); err != nil {
		return err
	}
	w := policies.NewWriter(tx, true)
	for _, p := range all {
		objects := make([]resource.ID, len(p.Objects))
		changed := false
		for i, o := range p.Objects {
			to, ok := moves[o]
			changed = changed || ok
			objects[i] = lo.Ternary(ok, to, o)
		}
		if !changed {
			continue
		}
		if err := w.Apply(ctx, p.Key, policy.NewSetAction(policy.SetPayload{
			Path:  []string{"objects"},
			Value: objects,
		})); err != nil {
			return err
		}
	}
	return nil
}
