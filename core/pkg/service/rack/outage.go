// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package rack

import (
	"context"
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/observe"
)

// CopyOutages copies the outage of each rack that stops reporting onto the status of
// each record of types that the rack holds, until the returned function removes the
// copy. The copy keeps the details of the status, sets its connected detail to false,
// and leaves a status that the Driver reported after the outage. A record with no
// status keeps none.
func (s *Service) CopyOutages(types ...resource.Type) observe.Disconnect {
	return s.OnSuspect(func(ctx context.Context, outage Outage) error {
		key, err := KeyFromResourceID(*outage.Owner)
		if err != nil {
			return err
		}
		// The read and the write share one transaction, so no status written after the
		// read is overwritten.
		return s.DB.WithTx(ctx, func(tx gorp.Tx) error {
			ids, err := placedIn(ctx, tx, key, types)
			if err != nil {
				return errors.Wrap(
					err,
					"failed to retrieve the records on a suspect rack",
				)
			}
			prev, err := s.Status.Join[any](ctx, tx, ids)
			if err != nil {
				return errors.Wrap(
					err,
					"failed to retrieve the statuses on a suspect rack",
				)
			}
			var next []status.Status[any]
			for _, p := range prev {
				if p != nil && !outage.Reported(p.Key, p.Time) {
					next = append(next, s.outageStatus(*p, outage))
				}
			}
			if len(next) == 0 {
				return nil
			}
			return s.Status.NewWriter(tx).SetMany(ctx, &next)
		})
	})
}

// placedIn returns the IDs of the records of types that the rack with key holds.
func placedIn(
	ctx context.Context,
	tx gorp.Tx,
	key Key,
	types []resource.Type,
) ([]resource.ID, error) {
	placed, err := gorp.PlacedIn(ctx, tx, gorp.Target{
		Table: tableName,
		Key:   gorp.FormatKey(key),
	})
	if err != nil {
		return nil, err
	}
	var ids []resource.ID
	for _, t := range placed {
		if typ := resource.Type(t.Table); slices.Contains(types, typ) {
			ids = append(ids, resource.ID{Type: typ, Key: t.Key})
		}
	}
	return ids, nil
}

// outageStatus returns prev with the variant, message, and description of outage.
func (s *Service) outageStatus(
	prev status.Status[any],
	outage Outage,
) status.Status[any] {
	prev.Variant = outage.Variant
	prev.Message = outage.Message
	prev.Description = outage.Description
	prev.Time = s.Now()
	if details, ok := prev.Details.(map[string]any); ok {
		if _, ok = details["connected"]; ok {
			details["connected"] = false
		}
	}
	return prev
}
