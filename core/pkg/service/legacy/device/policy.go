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
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/patch"
)

// PolicyMigration returns the migration that points the policies at the typed devices
// that replace legacy devices. An object that names a legacy device becomes the typed
// device stored in one of types under its TypedKey, or under its own key when that key
// is a UUID. The object stays when no typed device is found. A policy on every device
// also gets every type in types. It must run after every device move.
func PolicyMigration(
	policies *policy.Service,
	resources *resource.Service,
	types []resource.Type,
) gorp.Migration {
	return migrate.New(
		"v63_typed_device_policies",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			var all []policy.Policy
			if err := policies.NewRetrieve().Entries(&all).Exec(ctx, tx); err != nil {
				return err
			}
			w := policies.NewWriter(tx, true)
			for _, p := range all {
				objects, changed, err := typedObjects(
					ctx,
					tx,
					resources,
					types,
					p.Objects,
				)
				if err != nil {
					return err
				}
				if !changed {
					continue
				}
				if err := w.Apply(ctx, p.Key, policy.NewSetAction(policy.SetPayload(
					patch.Set{Path: []string{"objects"}, Value: objects},
				))); err != nil {
					return err
				}
			}
			return nil
		},
	)
}

func typedObjects(
	ctx context.Context,
	tx gorp.Tx,
	resources *resource.Service,
	types []resource.Type,
	objects []resource.ID,
) ([]resource.ID, bool, error) {
	out := make([]resource.ID, 0, len(objects))
	for _, o := range objects {
		if o.Type != resource.TypeDevice {
			out = append(out, o)
			continue
		}
		if o.Key == "" {
			out = append(out, o)
			for _, t := range types {
				out = append(out, resource.ID{Type: t})
			}
			continue
		}
		// A cutover keys a record by TypedKey, or by the legacy key when that key is
		// already a UUID.
		keys := []string{TypedKey(o.Key).String()}
		if raw, err := uuid.Parse(o.Key); err == nil {
			keys = append(keys, raw.String())
		}
		ids := make([]resource.ID, 0, len(types)*len(keys))
		for _, key := range keys {
			for _, t := range types {
				ids = append(ids, resource.ID{Type: t, Key: key})
			}
		}
		// A migration has no subject, so it reads every record.
		found, err := resources.Retrieve(
			ctx,
			tx,
			func(resource.ID) bool { return true },
			ids...,
		)
		if err != nil {
			return nil, false, err
		}
		if len(found) == 0 {
			out = append(out, o)
			continue
		}
		out = append(out, found[0].ID)
	}
	out = lo.Uniq(out)
	return out, !slices.Equal(out, objects), nil
}
