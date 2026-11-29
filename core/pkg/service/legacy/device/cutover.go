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
	"encoding/json/v2"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"go.uber.org/zap"
)

const (
	successorKVPrefix  = "sy_device_successor/"
	quarantineKVPrefix = "sy_device_quarantine/"
)

// SetSuccessor records id as the typed resource that replaces the device with key.
func SetSuccessor(ctx context.Context, tx gorp.Tx, key Key, id resource.ID) error {
	return tx.Set(ctx, []byte(successorKVPrefix+key), []byte(id.String()))
}

// RetrieveSuccessor returns the typed resource that replaces the device with key. It
// returns query.ErrNotFound when no typed resource replaces the device.
func RetrieveSuccessor(tx gorp.Tx, key Key) (id resource.ID, err error) {
	b, closer, err := tx.Get([]byte(successorKVPrefix + key))
	if err != nil {
		if errors.Is(err, query.ErrNotFound) {
			return id, errors.Wrapf(err, "device %s has no successor", key)
		}
		return id, err
	}
	defer func() { err = errors.Combine(err, closer.Close()) }()
	return resource.ParseID(string(b))
}

// Quarantine stages the JSON encoding of d under the KV key
// sy_device_quarantine/<key> and logs a warning with reason. It leaves d in place.
func Quarantine(
	ctx context.Context,
	tx gorp.Tx,
	ins alamos.Instrumentation,
	d Device,
	reason string,
) error {
	b, err := json.Marshal(d, json.Deterministic(true))
	if err != nil {
		return err
	}
	if err = tx.Set(ctx, []byte(quarantineKVPrefix+d.Key), b); err != nil {
		return err
	}
	ins.L.Warn(
		"quarantined device that cannot move to its typed table",
		zap.String("key", d.Key),
		zap.String("name", d.Name),
		zap.String("make", d.Make),
		zap.String("reason", reason),
	)
	return nil
}

// CarryStatus copies the variant, message, description, and time of the status of the
// device with key onto the status that owner holds. It does nothing when the device
// holds no status, and returns query.ErrNotFound when owner holds none.
func CarryStatus[D any](
	ctx context.Context,
	tx gorp.Tx,
	statuses *status.Service,
	key Key,
	owner resource.ID,
) error {
	var prev Status
	if err := statuses.NewRetrieve[StatusDetails]().
		Where(status.MatchOwners[StatusDetails](ResourceID(key))).
		Entry(&prev).
		Exec(ctx, tx); err != nil {
		return errors.Skip(err, query.ErrNotFound)
	}
	var next status.Status[D]
	if err := statuses.NewRetrieve[D]().
		Where(status.MatchOwners[D](owner)).
		Entry(&next).
		Exec(ctx, tx); err != nil {
		return err
	}
	next.Variant = prev.Variant
	next.Message = prev.Message
	next.Description = prev.Description
	next.Time = prev.Time
	return statuses.NewWriter(tx).Set(ctx, &next)
}
