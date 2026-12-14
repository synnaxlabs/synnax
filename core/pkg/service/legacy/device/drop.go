// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package device

import (
	"context"
	"slices"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/patch"
	"go.uber.org/zap"
)

const quarantineKVPrefix = "sy_device_quarantine/"

// DropMigration returns the migration that deletes every device left in the legacy
// device table, with the statuses they own. It logs a warning with the key, name, and
// make of each device it deletes. It also removes each policy object that names one
// legacy device, and each device copy that an earlier build staged under
// sy_device_quarantine/. It must run after every migration that moves legacy devices
// and after PolicyMigration.
func (s *Service) DropMigration(policies *policy.Service) gorp.Migration {
	return migrate.New(
		"v63_drop_legacy_devices",
		func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
			var rows []Device
			if err := gorp.BindValues(s.table.NewRetrieve(), &rows).
				Exec(ctx, tx); err != nil {
				return err
			}
			keys := make([]Key, 0, len(rows))
			for _, d := range rows {
				keys = append(keys, d.Key)
				ins.L.Warn(
					"dropped a legacy device that has no typed table",
					zap.String("key", d.Key),
					zap.String("name", d.Name),
					zap.String("make", d.Make),
				)
			}
			if len(keys) > 0 {
				if err := s.table.NewDelete().
					Where(gorp.MatchKeys[Key, *Device](keys...)).
					Exec(ctx, tx); err != nil {
					return err
				}
			}
			if err := dropPolicyObjects(ctx, tx, policies); err != nil {
				return err
			}
			return deletePrefix(ctx, tx, []byte(quarantineKVPrefix))
		},
	)
}

// dropPolicyObjects removes each object that names one legacy device from every
// policy. An object on every device stays, since the device group scope keeps the
// type.
func dropPolicyObjects(
	ctx context.Context,
	tx gorp.Tx,
	policies *policy.Service,
) error {
	var all []policy.Policy
	if err := policies.NewRetrieve().Entries(&all).Exec(ctx, tx); err != nil {
		return err
	}
	w := policies.NewWriter(tx, true)
	for _, p := range all {
		objects := slices.DeleteFunc(slices.Clone(p.Objects), func(o resource.ID) bool {
			return o.Type == resource.TypeDevice && o.Key != ""
		})
		if len(objects) == len(p.Objects) {
			continue
		}
		if err := w.Apply(ctx, p.Key, policy.NewSetAction(policy.SetPayload(
			patch.Set{Path: []string{"objects"}, Value: objects},
		))); err != nil {
			return err
		}
	}
	return nil
}

func deletePrefix(ctx context.Context, tx gorp.Tx, prefix []byte) (err error) {
	itr, err := tx.OpenIterator(kv.IterPrefix(prefix))
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, itr.Close()) }()
	for itr.First(); itr.Valid(); itr.Next() {
		if err = tx.Delete(ctx, itr.Key()); err != nil {
			return err
		}
	}
	return nil
}
