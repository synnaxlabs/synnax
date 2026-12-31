// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v0 holds the frozen version 0 format of a policy, which names its subjects.
// Its migration saves the legacy user permissions for the RBAC migrations and deletes
// the legacy policies.
package v0

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
)

var legacyMappingKVKey = []byte("sy_rbac_legacy_permission_mapping")

// LegacyUserMapping stores the legacy permission data for a single user, persisted to
// KV between Phase 1 (extraction) and Phase 2 (role assignment).
type LegacyUserMapping struct {
	UserResourceID resource.ID `json:"user_ontology_id"`
	Policies       []Policy    `json:"policies"`
}

// Migration (Phase 1) reads legacy policies with Subjects from the Policy table,
// persists the user-to-policy mapping in KV, and deletes the legacy entries. This runs
// before any Oracle schema migrations that could re-encode entries and lose the
// Subjects field.
var Migration = migrate.New(
	"v0.policy_conversion",
	func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
		migrated, err := AlreadyMigrated(ctx, tx)
		if migrated || err != nil {
			return err
		}
		var legacyPolicies []Policy
		reader := gorp.WrapReader[uuid.UUID, *Policy](tx)
		iter, err := reader.OpenIterator(gorp.IterOptions{})
		if err != nil {
			return err
		}
		defer func() { err = errors.Combine(err, iter.Close()) }()
		for iter.First(); iter.Valid(); iter.Next() {
			v := iter.Value()
			if v == nil {
				if err = iter.Error(); err != nil {
					return err
				}
				continue
			}
			if len(v.Subjects) > 0 {
				legacyPolicies = append(legacyPolicies, *v)
			}
		}
		if len(legacyPolicies) == 0 {
			return nil
		}

		userMappings := buildUserMappings(legacyPolicies)
		mappingBytes, err := json.Marshal(userMappings)
		if err != nil {
			return errors.Wrap(err, "failed to marshal legacy permission mapping")
		}
		if err = tx.Set(ctx, legacyMappingKVKey, mappingBytes); err != nil {
			return err
		}

		legacyKeys := lo.Map(legacyPolicies, func(p Policy, _ int) uuid.UUID {
			return p.Key
		})
		writer := gorp.WrapWriter[uuid.UUID, *Policy](tx)
		return writer.Delete(ctx, legacyKeys...)
	},
)

// AlreadyMigrated reports whether a Core up to v0.53 already converted the store's
// legacy permissions to roles.
func AlreadyMigrated(ctx context.Context, tx gorp.Tx) (bool, error) {
	performed, closer, err := tx.Get([]byte("sy_rbac_migration_performed"))
	if err != nil {
		return false, errors.Skip(err, query.ErrNotFound)
	}
	migrated := bytes.Equal(performed, []byte{1})
	if err := closer.Close(); err != nil {
		return false, err
	}
	return migrated, nil
}

func buildUserMappings(legacyPolicies []Policy) []LegacyUserMapping {
	byUser := make(map[string][]Policy)
	for _, p := range legacyPolicies {
		for _, subject := range p.Subjects {
			key := subject.String()
			byUser[key] = append(byUser[key], p)
		}
	}
	mappings := make([]LegacyUserMapping, 0, len(byUser))
	for key, policies := range byUser {
		id, err := resource.ParseID(key)
		if err != nil {
			continue
		}
		mappings = append(mappings, LegacyUserMapping{
			UserResourceID: id,
			Policies:       policies,
		})
	}
	return mappings
}

// ReadLegacyMappings reads the persisted legacy permission mapping from KV. Returns nil
// if no mapping exists.
func ReadLegacyMappings(ctx context.Context, tx gorp.Tx) ([]LegacyUserMapping, error) {
	mappingBytes, closer, err := tx.Get(legacyMappingKVKey)
	if err != nil {
		if errors.Is(err, query.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	if len(mappingBytes) == 0 {
		return nil, closer.Close()
	}
	var mappings []LegacyUserMapping
	if err = json.Unmarshal(mappingBytes, &mappings); err != nil {
		err = errors.Wrap(err, "failed to unmarshal legacy permission mapping")
		return nil, errors.Combine(err, closer.Close())
	}
	if err := closer.Close(); err != nil {
		return nil, err
	}
	return mappings, nil
}

// DeleteLegacyMappings removes the persisted legacy permission mapping from KV.
func DeleteLegacyMappings(ctx context.Context, tx gorp.Tx) error {
	return tx.Delete(ctx, legacyMappingKVKey)
}

// NormalizeKeys re-keys Policy rows stored under the pre-v0.54 key format.
var NormalizeKeys = migrate.NormalizeKeys[Key, Policy]("Policy")
