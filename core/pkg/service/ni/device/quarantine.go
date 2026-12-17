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
	"cmp"
	"context"
	"encoding/json/v2"
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	v2 "github.com/synnaxlabs/synnax/pkg/service/ni/device/versions/v2"
	ontology "github.com/synnaxlabs/synnax/pkg/service/ontology/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// quarantinePrefix is the KV key prefix under which the serial migration stages the
// devices it removes. The rest of the key is the device's key, and the value is the
// JSON encoding of the device.
const quarantinePrefix = "sy_ni_device_quarantine/"

// newSerialMigration returns the migration that makes serials unique before the
// serial index is built. Of the devices that share a serial, it keeps a configured
// device over an unconfigured one, then the one whose status has the newest time, then
// the lowest key. It stages each other device under quarantinePrefix and removes it
// with its status.
func newSerialMigration(statuses *status.Service) gorp.Migration {
	return migrate.New(
		"v63_ni_device_unique_serial",
		func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
			return quarantineDuplicateSerials(ctx, tx, ins, statuses)
		},
	)
}

func quarantineDuplicateSerials(
	ctx context.Context,
	tx gorp.Tx,
	ins alamos.Instrumentation,
	statuses *status.Service,
) error {
	var devices []v2.Device
	if err := gorp.BindValues(gorp.NewRetrieve[v2.Key, *v2.Device](), &devices).
		Exec(ctx, tx); err != nil {
		return err
	}
	bySerial := lo.GroupBy(
		lo.Filter(devices, func(d v2.Device, _ int) bool { return d.Serial != nil }),
		func(d v2.Device) string { return *d.Serial },
	)
	var duplicates []v2.Device
	for _, group := range bySerial {
		if len(group) > 1 {
			duplicates = append(duplicates, group...)
		}
	}
	if len(duplicates) == 0 {
		return nil
	}
	reported, err := reportedTimes(ctx, tx, statuses, duplicates)
	if err != nil {
		return err
	}
	var removed []resource.ID
	for _, group := range bySerial {
		if len(group) < 2 {
			continue
		}
		slices.SortFunc(group, func(a, b v2.Device) int {
			return cmp.Or(
				cmp.Compare(configured(b), configured(a)),
				cmp.Compare(reported[b.Key], reported[a.Key]),
				strings.Compare(a.Key.String(), b.Key.String()),
			)
		})
		for _, d := range group[1:] {
			if err := quarantineDevice(ctx, tx, statuses, d); err != nil {
				return err
			}
			ins.L.Warn(
				"quarantined an NI device whose serial another device holds",
				zap.Stringer("key", d.Key),
				zap.String("name", d.Name),
				zap.String("serial", *d.Serial),
				zap.Stringer("kept", group[0].Key),
			)
			removed = append(removed, ResourceID(d.Key))
		}
	}
	return ontology.DeleteResources(ctx, tx, removed...)
}

// configured returns 1 when d has an identifier, and 0 when it has none.
func configured(d v2.Device) int { return lo.Ternary(d.Identifier != nil, 1, 0) }

// reportedTimes returns the time of the status of each device that has one.
func reportedTimes(
	ctx context.Context,
	tx gorp.Tx,
	statuses *status.Service,
	devices []v2.Device,
) (map[Key]telem.TimeStamp, error) {
	var found []Status
	if err := statuses.NewRetrieve[StatusDetails]().
		Where(status.MatchOwners[StatusDetails](
			lo.Map(devices, func(d v2.Device, _ int) resource.ID {
				return ResourceID(d.Key)
			})...,
		)).
		Entries(&found).
		Exec(ctx, tx); err != nil {
		return nil, err
	}
	times := make(map[Key]telem.TimeStamp, len(found))
	for _, s := range found {
		times[s.Details.Device] = max(times[s.Details.Device], s.Time)
	}
	return times, nil
}

func quarantineDevice(
	ctx context.Context,
	tx gorp.Tx,
	statuses *status.Service,
	d v2.Device,
) error {
	b, err := json.Marshal(d, json.Deterministic(true))
	if err != nil {
		return err
	}
	if err := tx.Set(ctx, []byte(quarantinePrefix+d.Key.String()), b); err != nil {
		return err
	}
	if err := gorp.WrapWriter[v2.Key, *v2.Device](tx).Delete(ctx, d.Key); err != nil {
		return err
	}
	return statuses.NewWriter(tx).DeleteOwned(ctx, ResourceID(d.Key))
}
