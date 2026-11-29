// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package successor maps the key of each device in the legacy device table to the typed
// resource that replaced it. The task config migrations read the map, so it outlives the
// legacy device table.
package successor

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
)

const kvPrefix = "sy_device_successor/"

// Set records id as the typed resource that replaces the legacy device with key.
func Set(ctx context.Context, tx gorp.Tx, key string, id resource.ID) error {
	return tx.Set(ctx, []byte(kvPrefix+key), []byte(id.String()))
}

// Retrieve returns the typed resource that replaces the legacy device with key. It
// returns an error wrapping query.ErrNotFound when no typed resource replaces it.
func Retrieve(tx gorp.Tx, key string) (id resource.ID, err error) {
	b, closer, err := tx.Get([]byte(kvPrefix + key))
	if err != nil {
		if errors.Is(err, query.ErrNotFound) {
			return id, errors.Wrapf(err, "device %s has no successor", key)
		}
		return id, err
	}
	defer func() { err = errors.Combine(err, closer.Close()) }()
	return resource.ParseID(string(b))
}
